//! covey-relay: joins authenticated Covey device streams over WebSocket (docs/RELAY.md).

mod proto;
mod relay;

use std::collections::HashSet;
use std::path::PathBuf;
use std::sync::Arc;
use tokio::net::TcpListener;
use tokio::sync::Semaphore;

const MAX_CONNECTIONS: usize = 8192;

struct Args {
    listen: String,
    name: String,
    fleets: HashSet<String>,
    state: Option<PathBuf>,
}

fn usage() -> ! {
    eprintln!(
        "usage: covey-relay --name NAME --fleet OWNER_DEVICE_ID [--fleet ...] \
         [--listen 127.0.0.1:4317] [--state DIR]\n       covey-relay --version"
    );
    std::process::exit(2)
}

fn parse_args() -> Args {
    let mut args = Args {
        listen: "127.0.0.1:4317".into(),
        name: String::new(),
        fleets: HashSet::new(),
        state: None,
    };
    let mut it = std::env::args().skip(1);
    while let Some(a) = it.next() {
        let mut val = || it.next().unwrap_or_else(|| usage());
        match a.as_str() {
            "--listen" => args.listen = val(),
            "--name" => args.name = val(),
            "--fleet" => {
                let f = val();
                if !proto::is_device_id(&f) {
                    eprintln!("--fleet must be a 64-character lowercase hex device ID");
                    std::process::exit(2);
                }
                args.fleets.insert(f);
            }
            "--state" => args.state = Some(PathBuf::from(val())),
            "--version" => {
                println!("covey-relay {}", env!("CARGO_PKG_VERSION"));
                std::process::exit(0);
            }
            _ => usage(),
        }
    }
    if args.name.is_empty() || args.name.len() > 32 || args.fleets.is_empty() {
        usage();
    }
    args
}

#[tokio::main]
async fn main() {
    tracing_subscriber::fmt()
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_env("COVEY_RELAY_LOG")
                .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info")),
        )
        .with_target(false)
        .with_ansi(std::io::IsTerminal::is_terminal(&std::io::stderr()))
        .init();
    let args = parse_args();
    if let Some(dir) = &args.state
        && let Err(e) = std::fs::create_dir_all(dir)
    {
        eprintln!("state directory: {e}");
        std::process::exit(1);
    }
    let relay = relay::Relay::new(args.name.clone(), args.fleets, args.state);
    let listener = match TcpListener::bind(&args.listen).await {
        Ok(l) => l,
        Err(e) => {
            eprintln!("listen {}: {e}", args.listen);
            std::process::exit(1);
        }
    };
    tracing::info!(name = %args.name, listen = %args.listen, version = env!("CARGO_PKG_VERSION"), "covey-relay started");
    let limit = Arc::new(Semaphore::new(MAX_CONNECTIONS));
    let serve = async {
        loop {
            let Ok((tcp, peer)) = listener.accept().await else {
                continue;
            };
            let Ok(permit) = limit.clone().try_acquire_owned() else {
                continue;
            };
            let relay = relay.clone();
            tokio::spawn(async move {
                relay::handle(relay, tcp, peer).await;
                drop(permit);
            });
        }
    };
    let mut term =
        tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate()).expect("signal");
    tokio::select! {
        _ = serve => {}
        _ = tokio::signal::ctrl_c() => {}
        _ = term.recv() => {}
    }
    tracing::info!("covey-relay stopping");
}
