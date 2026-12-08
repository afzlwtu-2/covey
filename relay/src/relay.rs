//! Connection handling: authentication, presence, parked connections and stream splicing.

use crate::proto::{self, Hello, Policy, Role};
use crate::push::{self, Push};
use base64::Engine;
use futures_util::{SinkExt, StreamExt};
use serde_json::json;
use std::collections::{HashMap, HashSet, VecDeque};
use std::net::{IpAddr, SocketAddr};
use std::path::PathBuf;
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};
use tokio::net::TcpStream;
use tokio::sync::{mpsc, oneshot};
use tokio::time::{MissedTickBehavior, interval, timeout};
use tokio_tungstenite::WebSocketStream;
use tokio_tungstenite::tungstenite::Message;
use tokio_tungstenite::tungstenite::handshake::server::{ErrorResponse, Request, Response};
use tokio_tungstenite::tungstenite::http::StatusCode;
use tokio_tungstenite::tungstenite::protocol::WebSocketConfig;

pub type Ws = WebSocketStream<TcpStream>;

/// Ping interval (default 15 s; `COVEY_RELAY_PING_MS` for tests). A connection silent for
/// three intervals is closed.
pub fn ping_every() -> Duration {
    static PING: std::sync::OnceLock<Duration> = std::sync::OnceLock::new();
    *PING.get_or_init(|| {
        let ms = std::env::var("COVEY_RELAY_PING_MS")
            .ok()
            .and_then(|v| v.parse::<u64>().ok());
        Duration::from_millis(ms.filter(|m| (100..=60_000).contains(m)).unwrap_or(15_000))
    })
}

pub fn idle_limit() -> Duration {
    ping_every() * 3
}
const HELLO_WAIT: Duration = Duration::from_secs(10);
const ACCEPT_WAIT: Duration = Duration::from_secs(8);
const PARK_HANDOVER: Duration = Duration::from_secs(2);
const PARK_FRESH: Duration = Duration::from_secs(20);
const MAX_PARKED: usize = 4;
const MAX_STREAMS_PER_DEVICE: usize = 128;
const MAX_MESSAGE: usize = 1 << 20;
const FAIL_WINDOW: Duration = Duration::from_secs(60);
const FAIL_LIMIT: u32 = 30;
const NONCE_TTL_MS: i64 = 5 * 60_000;

type Give = oneshot::Sender<oneshot::Sender<Ws>>;

struct Parked {
    conn: u64,
    give: Give,
    seen: Arc<Mutex<Instant>>,
}

#[derive(Default)]
struct Device {
    control: Option<(u64, mpsc::Sender<String>)>,
    parked: VecDeque<Parked>,
    streams: usize,
}

struct Pending {
    fleet: String,
    target: String,
    from: String,
    tx: oneshot::Sender<Ws>,
}

#[derive(Default)]
struct Inner {
    policies: HashMap<String, Arc<Policy>>,
    /// Keys of owner devices that have connected, by fleet then device ID, for join passes.
    owner_keys: HashMap<String, HashMap<String, [u8; 32]>>,
    devices: HashMap<(String, String), Device>,
    pending: HashMap<String, Pending>,
    nonces: HashMap<String, i64>,
    fails: HashMap<IpAddr, (Instant, u32)>,
    seq: u64,
    /// Push tokens by fleet, then device ID, so a dozing device can be woken.
    tokens: HashMap<String, HashMap<String, String>>,
    wake_limits: push::Limits,
}

pub struct Relay {
    pub name: String,
    fleets: HashSet<String>,
    state_dir: Option<PathBuf>,
    push: Option<Push>,
    inner: Mutex<Inner>,
}

pub fn now_ms() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

fn random_hex16() -> String {
    hex::encode(rand::random::<[u8; 16]>())
}

pub fn ws_config() -> WebSocketConfig {
    WebSocketConfig::default()
        .max_message_size(Some(MAX_MESSAGE))
        .max_frame_size(Some(MAX_MESSAGE))
}

#[derive(serde::Serialize, serde::Deserialize)]
struct SavedPolicy {
    doc: String,
    sig: String,
    key: String,
}

impl Relay {
    pub fn new(
        name: String,
        fleets: HashSet<String>,
        state_dir: Option<PathBuf>,
        push: Option<Push>,
    ) -> Arc<Self> {
        let relay = Relay {
            name,
            fleets,
            state_dir,
            push,
            inner: Mutex::new(Inner::default()),
        };
        relay.load_policies();
        relay.load_tokens();
        Arc::new(relay)
    }

    fn tokens_path(&self, fleet: &str) -> Option<PathBuf> {
        self.state_dir
            .as_ref()
            .map(|d| d.join(format!("push-{fleet}.json")))
    }

    fn load_tokens(&self) {
        let mut inner = self.inner.lock().unwrap();
        for fleet in &self.fleets {
            let Some(raw) = self.tokens_path(fleet).and_then(|p| std::fs::read(p).ok()) else {
                continue;
            };
            let Ok(saved) = serde_json::from_slice::<HashMap<String, String>>(&raw) else {
                continue;
            };
            let policy = inner.policies.get(fleet).cloned();
            let kept: HashMap<_, _> = saved
                .into_iter()
                .filter(|(id, t)| {
                    proto::is_device_id(id)
                        && push::valid_token(t)
                        && policy.as_ref().is_some_and(|p| p.member(id))
                })
                .collect();
            inner.tokens.insert(fleet.clone(), kept);
        }
    }

    /// Writes one fleet's tokens (0600; they let the gateway wake a device, nothing more).
    fn save_tokens(&self, fleet: &str, tokens: &HashMap<String, String>) {
        let Some(path) = self.tokens_path(fleet) else {
            return;
        };
        let tmp = path.with_extension("tmp");
        let data = serde_json::to_vec(tokens).unwrap();
        let write = || -> std::io::Result<()> {
            use std::io::Write;
            use std::os::unix::fs::OpenOptionsExt;
            let mut f = std::fs::OpenOptions::new()
                .write(true)
                .create(true)
                .truncate(true)
                .mode(0o600)
                .open(&tmp)?;
            f.write_all(&data)?;
            std::fs::rename(&tmp, &path)
        };
        if let Err(e) = write() {
            tracing::warn!(error = %e, "could not persist push tokens");
        }
    }

    /// Records (or with an empty token, forgets) a device's push token.
    fn set_token(&self, fleet: &str, id: &str, token: &str) {
        let snapshot = {
            let mut inner = self.inner.lock().unwrap();
            let map = inner.tokens.entry(fleet.into()).or_default();
            let changed = if token.is_empty() {
                map.remove(id).is_some()
            } else {
                map.insert(id.into(), token.into()).as_deref() != Some(token)
            };
            if !changed {
                return;
            }
            map.clone()
        };
        self.save_tokens(fleet, &snapshot);
    }

    fn token_of(&self, fleet: &str, id: &str) -> Option<String> {
        let inner = self.inner.lock().unwrap();
        inner.tokens.get(fleet)?.get(id).cloned()
    }

    /// True when the device has a control or fresh parked connection here.
    fn reachable(&self, fleet: &str, id: &str) -> bool {
        let inner = self.inner.lock().unwrap();
        inner
            .devices
            .get(&(fleet.to_string(), id.to_string()))
            .is_some_and(|d| {
                d.control.is_some()
                    || d.parked.iter().any(|p| {
                        !p.give.is_closed() && p.seen.lock().unwrap().elapsed() < PARK_FRESH
                    })
            })
    }

    /// Wakes a device that has no connection here through its push token, then waits for it
    /// to connect. Returns true once it is reachable.
    async fn wake_and_wait(self: &Arc<Self>, fleet: &str, from: &str, to: &str) -> bool {
        let Some(push) = &self.push else {
            return false;
        };
        let Some(token) = self.token_of(fleet, to) else {
            return false;
        };
        let decision =
            self.inner
                .lock()
                .unwrap()
                .wake_limits
                .decide(fleet, from, to, Instant::now());
        match decision {
            push::Decision::Limited => {
                tracing::info!(to = &to[..12], "wake refused: daily limit");
                return false;
            }
            push::Decision::Recent => {}
            push::Decision::Send => match push::send_wake(&push.gateway, &token, &random_hex16())
                .await
            {
                push::Sent::Ok => tracing::info!(from = &from[..12], to = &to[..12], "wake sent"),
                push::Sent::Unregistered => {
                    tracing::info!(to = &to[..12], "push token unregistered; forgotten");
                    self.set_token(fleet, to, "");
                    return false;
                }
                push::Sent::Failed => {
                    tracing::warn!(to = &to[..12], "wake failed at the push gateway");
                    return false;
                }
            },
        }
        let started = Instant::now();
        while started.elapsed() < push::WAKE_WAIT {
            if self.reachable(fleet, to) {
                tracing::info!(
                    to = &to[..12],
                    ms = started.elapsed().as_millis() as u64,
                    "woken device connected"
                );
                return true;
            }
            tokio::time::sleep(Duration::from_millis(200)).await;
        }
        false
    }

    fn policy_path(&self, fleet: &str) -> Option<PathBuf> {
        self.state_dir
            .as_ref()
            .map(|d| d.join(format!("policy-{fleet}.json")))
    }

    fn load_policies(&self) {
        let mut inner = self.inner.lock().unwrap();
        for fleet in &self.fleets {
            let Some(path) = self.policy_path(fleet) else {
                continue;
            };
            let Ok(raw) = std::fs::read(&path) else {
                continue;
            };
            let parsed = serde_json::from_slice::<SavedPolicy>(&raw)
                .ok()
                .and_then(|s| {
                    let doc = base64::engine::general_purpose::STANDARD
                        .decode(s.doc)
                        .ok()?;
                    let mut key = [0u8; 32];
                    hex::decode_to_slice(&s.key, &mut key).ok()?;
                    let p = proto::verify_policy(&doc, &s.sig, &key, fleet).ok()?;
                    Some((p, key))
                });
            match parsed {
                Some((p, key)) => {
                    tracing::info!(fleet = &fleet[..12], epoch = p.epoch, "loaded policy");
                    inner
                        .owner_keys
                        .entry(fleet.clone())
                        .or_default()
                        .insert(proto::device_id(&key), key);
                    inner.policies.insert(fleet.clone(), Arc::new(p));
                }
                None => tracing::warn!(path = %path.display(), "ignoring invalid saved policy"),
            }
        }
    }

    fn policy(&self, fleet: &str) -> Arc<Policy> {
        let inner = self.inner.lock().unwrap();
        inner
            .policies
            .get(fleet)
            .cloned()
            .unwrap_or_else(|| Arc::new(Policy::empty(fleet)))
    }

    fn fail(&self, ip: IpAddr) {
        let mut inner = self.inner.lock().unwrap();
        let e = inner.fails.entry(ip).or_insert((Instant::now(), 0));
        if e.0.elapsed() > FAIL_WINDOW {
            *e = (Instant::now(), 0);
        }
        e.1 += 1;
    }

    fn throttled(&self, ip: IpAddr) -> bool {
        let mut inner = self.inner.lock().unwrap();
        if inner.fails.len() > 10_000 {
            inner.fails.retain(|_, (t, _)| t.elapsed() <= FAIL_WINDOW);
        }
        inner
            .fails
            .get(&ip)
            .is_some_and(|(t, n)| t.elapsed() <= FAIL_WINDOW && *n >= FAIL_LIMIT)
    }

    /// Records a nonce; false if it was already used.
    fn fresh_nonce(&self, key: &str, nonce: &str, now: i64) -> bool {
        let mut inner = self.inner.lock().unwrap();
        if inner.nonces.len() > 50_000 {
            inner.nonces.retain(|_, t| now - *t <= NONCE_TTL_MS);
        }
        let k = format!("{key}:{nonce}");
        match inner.nonces.get(&k) {
            Some(t) if now - *t <= NONCE_TTL_MS => false,
            _ => {
                inner.nonces.insert(k, now);
                true
            }
        }
    }

    fn next_seq(inner: &mut Inner) -> u64 {
        inner.seq += 1;
        inner.seq
    }

    fn set_control(&self, fleet: &str, id: &str, tx: mpsc::Sender<String>) -> u64 {
        let mut inner = self.inner.lock().unwrap();
        let conn = Self::next_seq(&mut inner);
        let dev = inner.devices.entry((fleet.into(), id.into())).or_default();
        dev.control = Some((conn, tx));
        conn
    }

    fn clear_control(&self, fleet: &str, id: &str, conn: u64) {
        let mut inner = self.inner.lock().unwrap();
        let key = (fleet.to_string(), id.to_string());
        if let Some(dev) = inner.devices.get_mut(&key) {
            if dev.control.as_ref().is_some_and(|(c, _)| *c == conn) {
                dev.control = None;
            }
            if dev.control.is_none() && dev.parked.is_empty() && dev.streams == 0 {
                inner.devices.remove(&key);
            }
        }
    }

    fn add_parked(
        &self,
        fleet: &str,
        id: &str,
        give: Give,
        seen: Arc<Mutex<Instant>>,
    ) -> Option<u64> {
        let mut inner = self.inner.lock().unwrap();
        let conn = Self::next_seq(&mut inner);
        let dev = inner.devices.entry((fleet.into(), id.into())).or_default();
        dev.parked.retain(|p| !p.give.is_closed());
        if dev.parked.len() >= MAX_PARKED {
            return None;
        }
        dev.parked.push_back(Parked { conn, give, seen });
        Some(conn)
    }

    fn remove_parked(&self, fleet: &str, id: &str, conn: u64) {
        let mut inner = self.inner.lock().unwrap();
        let key = (fleet.to_string(), id.to_string());
        if let Some(dev) = inner.devices.get_mut(&key) {
            dev.parked.retain(|p| p.conn != conn);
            if dev.control.is_none() && dev.parked.is_empty() && dev.streams == 0 {
                inner.devices.remove(&key);
            }
        }
    }

    /// Newest fresh parked connection first: the most recently opened one is the most likely alive.
    fn pop_parked(&self, fleet: &str, id: &str) -> Option<Give> {
        let mut inner = self.inner.lock().unwrap();
        let dev = inner
            .devices
            .get_mut(&(fleet.to_string(), id.to_string()))?;
        while let Some(p) = dev.parked.pop_back() {
            let fresh = p.seen.lock().unwrap().elapsed() < PARK_FRESH;
            if fresh && !p.give.is_closed() {
                return Some(p.give);
            }
        }
        None
    }

    fn control_of(&self, fleet: &str, id: &str) -> Option<mpsc::Sender<String>> {
        let inner = self.inner.lock().unwrap();
        inner
            .devices
            .get(&(fleet.to_string(), id.to_string()))?
            .control
            .as_ref()
            .map(|(_, tx)| tx.clone())
    }

    fn online(&self, fleet: &str) -> Vec<String> {
        let inner = self.inner.lock().unwrap();
        inner
            .devices
            .iter()
            .filter(|((f, _), d)| f == fleet && (d.control.is_some() || !d.parked.is_empty()))
            .map(|((_, id), _)| id.clone())
            .collect()
    }

    fn stream_guard(self: &Arc<Self>, fleet: &str, ids: [&str; 2]) -> Option<StreamGuard> {
        let mut inner = self.inner.lock().unwrap();
        for id in ids {
            let dev = inner.devices.entry((fleet.into(), id.into())).or_default();
            if dev.streams >= MAX_STREAMS_PER_DEVICE {
                return None;
            }
        }
        for id in ids {
            inner
                .devices
                .get_mut(&(fleet.into(), id.into()))
                .unwrap()
                .streams += 1;
        }
        Some(StreamGuard {
            relay: self.clone(),
            fleet: fleet.into(),
            ids: [ids[0].into(), ids[1].into()],
        })
    }

    fn store_policy(
        &self,
        fleet: &str,
        key: &[u8; 32],
        doc: &[u8],
        sig: &str,
    ) -> Result<u64, &'static str> {
        let p = proto::verify_policy(doc, sig, key, fleet)?;
        let epoch = p.epoch;
        let mut forgot = None;
        {
            let mut inner = self.inner.lock().unwrap();
            let current = inner.policies.get(fleet).cloned();
            // Only an owner under the policy now in force may replace it. A policy that
            // names no owners would drop the others, so it cannot replace one that does.
            if !Policy::may_replace(current.as_deref(), fleet, &proto::device_id(key))
                || current
                    .as_ref()
                    .is_some_and(|c| !c.owners.is_empty() && p.owners.is_empty())
            {
                return Err("policy");
            }
            if current.as_ref().is_some_and(|cur| cur.epoch >= epoch) {
                return Err("stale");
            }
            // Devices removed from the policy lose their connections at once.
            let removed: Vec<_> = inner
                .devices
                .keys()
                .filter(|(f, id)| f == fleet && !p.member(id))
                .cloned()
                .collect();
            for k in removed {
                if let Some(dev) = inner.devices.get_mut(&k) {
                    dev.control = None;
                    dev.parked.clear();
                }
            }
            // Removed devices can no longer be woken either.
            if let Some(map) = inner.tokens.get_mut(fleet) {
                let before = map.len();
                map.retain(|id, _| p.member(id));
                if map.len() != before {
                    forgot = Some(map.clone());
                }
            }
            inner.policies.insert(fleet.into(), Arc::new(p));
            inner
                .owner_keys
                .entry(fleet.into())
                .or_default()
                .insert(proto::device_id(key), *key);
        }
        if let Some(map) = forgot {
            self.save_tokens(fleet, &map);
        }
        if let Some(path) = self.policy_path(fleet) {
            let saved = SavedPolicy {
                doc: base64::engine::general_purpose::STANDARD.encode(doc),
                sig: sig.into(),
                key: hex::encode(key),
            };
            let tmp = path.with_extension("tmp");
            let data = serde_json::to_vec(&saved).unwrap();
            if let Err(e) = std::fs::write(&tmp, data).and_then(|_| std::fs::rename(&tmp, &path)) {
                tracing::warn!(error = %e, "could not persist policy");
            }
        }
        Ok(epoch)
    }

    fn note_owner_key(&self, fleet: &str, id: &str, key: [u8; 32]) {
        let mut inner = self.inner.lock().unwrap();
        inner
            .owner_keys
            .entry(fleet.into())
            .or_default()
            .insert(id.into(), key);
    }

    fn grant_ok(&self, fleet: &str, h: &Hello, now: i64) -> bool {
        if h.grant.is_empty() {
            return false;
        }
        let keys: Vec<[u8; 32]> = self
            .inner
            .lock()
            .unwrap()
            .owner_keys
            .get(fleet)
            .map(|m| m.values().copied().collect())
            .unwrap_or_default();
        keys.iter()
            .any(|k| proto::verify_grant(&h.grant, &h.grant_sig, k, fleet, now))
    }

    fn take_pending(&self, stream: &str, fleet: &str, id: &str) -> Option<Pending> {
        let mut inner = self.inner.lock().unwrap();
        match inner.pending.get(stream) {
            Some(p) if p.fleet == fleet && p.target == id => inner.pending.remove(stream),
            _ => None,
        }
    }
}

struct StreamGuard {
    relay: Arc<Relay>,
    fleet: String,
    ids: [String; 2],
}

impl Drop for StreamGuard {
    fn drop(&mut self) {
        let mut inner = self.relay.inner.lock().unwrap();
        for id in &self.ids {
            let key = (self.fleet.clone(), id.clone());
            if let Some(dev) = inner.devices.get_mut(&key) {
                dev.streams = dev.streams.saturating_sub(1);
                if dev.control.is_none() && dev.parked.is_empty() && dev.streams == 0 {
                    inner.devices.remove(&key);
                }
            }
        }
    }
}

async fn send_json(ws: &mut Ws, v: serde_json::Value) -> bool {
    ws.send(Message::text(v.to_string())).await.is_ok()
}

async fn reject(mut ws: Ws, code: &str) {
    let _ = send_json(&mut ws, json!({"t": "error", "code": code})).await;
    let _ = timeout(Duration::from_secs(2), ws.close(None)).await;
}

fn client_ip(peer: SocketAddr, forwarded: &str) -> IpAddr {
    // Caddy appends the real client; the relay listens on loopback only.
    if peer.ip().is_loopback()
        && let Some(ip) = forwarded
            .split(',')
            .next_back()
            .and_then(|s| s.trim().parse().ok())
    {
        return ip;
    }
    peer.ip()
}

pub async fn handle(relay: Arc<Relay>, tcp: TcpStream, peer: SocketAddr) {
    let _ = tcp.set_nodelay(true);
    let mut forwarded = String::new();
    let callback = |req: &Request, resp: Response| -> Result<Response, ErrorResponse> {
        if req.uri().path() != proto::PATH {
            let mut r = ErrorResponse::new(Some("not found".into()));
            *r.status_mut() = StatusCode::NOT_FOUND;
            return Err(r);
        }
        if let Some(v) = req
            .headers()
            .get("x-forwarded-for")
            .and_then(|v| v.to_str().ok())
        {
            forwarded = v.to_string();
        }
        Ok(resp)
    };
    let accepted = timeout(
        HELLO_WAIT,
        tokio_tungstenite::accept_hdr_async_with_config(tcp, callback, Some(ws_config())),
    )
    .await;
    let Ok(Ok(mut ws)) = accepted else { return };
    let ip = client_ip(peer, &forwarded);
    if relay.throttled(ip) {
        return reject(ws, "busy").await;
    }
    let first = match timeout(HELLO_WAIT, ws.next()).await {
        Ok(Some(Ok(Message::Text(t)))) if t.len() <= proto::MAX_HELLO => t,
        _ => return,
    };
    if first.as_str() == r#"{"t":"info"}"# {
        // Public description so a device can add this relay from a host name or IP.
        let mut fleets: Vec<_> = relay.fleets.iter().cloned().collect();
        fleets.sort();
        let info = json!({"t": "info", "v": 1, "name": relay.name, "fleets": fleets,
            "version": env!("CARGO_PKG_VERSION")});
        let _ = send_json(&mut ws, info).await;
        let _ = timeout(Duration::from_secs(2), ws.close(None)).await;
        return;
    }
    let Ok(hello) = serde_json::from_str::<Hello>(first.as_str()) else {
        relay.fail(ip);
        return reject(ws, "bad_request").await;
    };
    let now = now_ms();
    let verified = match proto::verify_hello(&hello, &relay.name, now) {
        Ok(v) => v,
        Err(code) => {
            relay.fail(ip);
            tracing::info!(%ip, code, "rejected hello");
            return reject(ws, code).await;
        }
    };
    if !relay.fleets.contains(&hello.fleet) || !relay.fresh_nonce(&hello.key, &hello.nonce, now) {
        relay.fail(ip);
        return reject(ws, "auth").await;
    }
    let fleet = hello.fleet.clone();
    let id = verified.id.clone();
    let policy = relay.policy(&fleet);
    let mut guest = false;
    if !policy.member(&id) {
        // An invited, not yet approved device may dial only the owner with a valid pass.
        if verified.role == Role::Dial
            && policy.is_owner(&hello.to)
            && relay.grant_ok(&fleet, &hello, now)
        {
            guest = true;
            tracing::info!(%ip, device = &id[..12], "invited device dialing owner");
        } else {
            relay.fail(ip);
            tracing::info!(%ip, device = &id[..12], "device not in policy");
            return reject(ws, "not_approved").await;
        }
    }
    if policy.is_owner(&id) {
        relay.note_owner_key(&fleet, &id, verified.key);
    }
    tracing::debug!(%ip, device = &id[..12], role = ?verified.role, "authenticated");
    match verified.role {
        Role::Control => run_control(relay, ws, fleet, id, verified.key, true).await,
        Role::Query => run_control(relay, ws, fleet, id, verified.key, false).await,
        Role::Park => run_park(relay, ws, fleet, id).await,
        Role::Dial => run_dial(relay, ws, fleet, id, hello.to, guest).await,
        Role::Accept => run_accept(relay, ws, fleet, id, hello.stream).await,
    }
}

async fn run_control(
    relay: Arc<Relay>,
    mut ws: Ws,
    fleet: String,
    id: String,
    key: [u8; 32],
    listen: bool,
) {
    let (tx, mut rx) = mpsc::channel::<String>(64);
    let conn = if listen {
        relay.set_control(&fleet, &id, tx)
    } else {
        0
    };
    let epoch = relay.policy(&fleet).epoch;
    if send_json(&mut ws, ready_message(&relay, &fleet, epoch)).await {
        let mut ping = interval(ping_every());
        ping.set_missed_tick_behavior(MissedTickBehavior::Delay);
        let mut last = Instant::now();
        loop {
            tokio::select! {
                out = rx.recv() => match out {
                    Some(s) => if ws.send(Message::text(s)).await.is_err() { break },
                    None => break,
                },
                _ = ping.tick() => {
                    if last.elapsed() > idle_limit() || ws.send(Message::Ping(Default::default())).await.is_err() {
                        break;
                    }
                }
                msg = ws.next() => match msg {
                    Some(Ok(Message::Text(t))) => {
                        last = Instant::now();
                        if let Some(reply) = control_message(&relay, &fleet, &id, &key, t.as_str())
                            && ws.send(Message::text(reply.to_string())).await.is_err() { break }
                    }
                    Some(Ok(Message::Close(_))) | None | Some(Err(_)) => break,
                    Some(Ok(_)) => last = Instant::now(),
                },
            }
        }
    }
    if listen {
        relay.clear_control(&fleet, &id, conn);
    }
}

/// The control greeting. A relay with a push gateway also hands out the Firebase client
/// options, so the app needs no build-time Firebase configuration.
fn ready_message(relay: &Relay, fleet: &str, epoch: u64) -> serde_json::Value {
    let mut ready = json!({"t": "ready", "relay": relay.name, "policy_epoch": epoch,
        "owners": owners_of(&relay.policy(fleet))});
    if let Some(push) = &relay.push {
        ready["push"] = push.client.clone();
    }
    ready
}

/// The owners a policy names, or just the fleet's first owner for older policies.
fn owners_of(p: &Policy) -> Vec<String> {
    if p.owners.is_empty() {
        vec![p.fleet.clone()]
    } else {
        p.owners.clone()
    }
}

fn control_message(
    relay: &Relay,
    fleet: &str,
    id: &str,
    key: &[u8; 32],
    text: &str,
) -> Option<serde_json::Value> {
    let Ok(v) = serde_json::from_str::<serde_json::Value>(text) else {
        return Some(json!({"t": "error", "code": "bad_request"}));
    };
    match v.get("t").and_then(|t| t.as_str()) {
        Some("list") => {
            let policy = relay.policy(fleet);
            let peers: Vec<_> = relay
                .online(fleet)
                .into_iter()
                .filter(|other| policy.can_see(id, other))
                .map(|other| json!({"id": other}))
                .collect();
            Some(json!({"t": "peers", "peers": peers}))
        }
        Some("policy_get") if relay.policy(fleet).is_owner(id) => {
            // Owners read the policy in force before changing it, so one owner's edit
            // never discards another's.
            let p = relay.policy(fleet);
            Some(
                json!({"t": "policy_state", "epoch": p.epoch, "owners": owners_of(&p),
                "devices": p.devices}),
            )
        }
        Some("policy") if relay.policy(fleet).is_owner(id) => {
            let doc = v.get("doc").and_then(|d| d.as_str()).unwrap_or_default();
            let sig = v.get("sig").and_then(|d| d.as_str()).unwrap_or_default();
            let Ok(doc) = base64::engine::general_purpose::STANDARD.decode(doc) else {
                return Some(json!({"t": "error", "code": "policy"}));
            };
            match relay.store_policy(fleet, key, &doc, sig) {
                Ok(epoch) => {
                    tracing::info!(fleet = &fleet[..12], epoch, "policy updated");
                    Some(json!({"t": "policy_ok", "epoch": epoch}))
                }
                Err(code) => Some(json!({"t": "error", "code": code})),
            }
        }
        Some("push_register") => {
            // A device registers (or with "" clears) the token that can wake it. Only the
            // device itself can, since the connection is signed by its key.
            let token = v.get("token").and_then(|t| t.as_str()).unwrap_or_default();
            if !token.is_empty() && !push::valid_token(token) {
                return Some(json!({"t": "error", "code": "bad_request"}));
            }
            relay.set_token(fleet, id, token);
            Some(json!({"t": "push_ok", "wake": relay.push.is_some() && !token.is_empty()}))
        }
        Some("ping") => Some(json!({"t": "pong"})),
        _ => Some(json!({"t": "error", "code": "bad_request"})),
    }
}

async fn run_park(relay: Arc<Relay>, mut ws: Ws, fleet: String, id: String) {
    let (give, mut asked) = oneshot::channel::<oneshot::Sender<Ws>>();
    let seen = Arc::new(Mutex::new(Instant::now()));
    let Some(conn) = relay.add_parked(&fleet, &id, give, seen.clone()) else {
        return reject(ws, "busy").await;
    };
    if send_json(&mut ws, json!({"t": "parked"})).await {
        let mut ping = interval(ping_every());
        ping.set_missed_tick_behavior(MissedTickBehavior::Delay);
        loop {
            tokio::select! {
                req = &mut asked => {
                    if let Ok(back) = req {
                        // Handed to a dialer; the dialer's task owns the socket from here.
                        let _ = back.send(ws);
                        relay.remove_parked(&fleet, &id, conn);
                        return;
                    }
                    break;
                }
                _ = ping.tick() => {
                    let idle = seen.lock().unwrap().elapsed() > idle_limit();
                    if idle || ws.send(Message::Ping(Default::default())).await.is_err() { break }
                }
                msg = ws.next() => match msg {
                    Some(Ok(Message::Close(_))) | None | Some(Err(_)) => break,
                    Some(Ok(_)) => *seen.lock().unwrap() = Instant::now(),
                },
            }
        }
    }
    relay.remove_parked(&fleet, &id, conn);
}

async fn run_dial(
    relay: Arc<Relay>,
    mut ws: Ws,
    fleet: String,
    id: String,
    to: String,
    guest: bool,
) {
    let policy = relay.policy(&fleet);
    // Same answer for unknown, hidden, offline and denied targets.
    let allowed = if guest {
        policy.rights(&to).is_some_and(|r| r.listen)
    } else {
        policy.can_dial(&id, &to)
    };
    if !allowed {
        return reject(ws, "unreachable").await;
    }
    let Some(guard) = relay.stream_guard(&fleet, [&id, &to]) else {
        return reject(ws, "busy").await;
    };
    let stream = random_hex16();
    let incoming = json!({"t": "incoming", "stream": stream, "from": id});
    let mut woken = false;
    let control = loop {
        while let Some(give) = relay.pop_parked(&fleet, &to) {
            let (back, got) = oneshot::channel();
            if give.send(back).is_err() {
                continue;
            }
            let Ok(Ok(mut target)) = timeout(PARK_HANDOVER, got).await else {
                continue;
            };
            if !send_json(&mut target, incoming.clone()).await {
                continue;
            }
            if !send_json(
                &mut ws,
                json!({"t": "connected", "stream": stream, "via": "park"}),
            )
            .await
            {
                return;
            }
            tracing::debug!(
                from = &id[..12],
                to = &to[..12],
                "stream via parked connection"
            );
            return splice(ws, target, guard).await;
        }
        if let Some(control) = relay.control_of(&fleet, &to) {
            break control;
        }
        // Nothing here: a dozing device with a push token is woken, once per dial.
        if woken || guest || !relay.wake_and_wait(&fleet, &id, &to).await {
            return reject(ws, "unreachable").await;
        }
        woken = true;
    };
    let (tx, rx) = oneshot::channel();
    relay.inner.lock().unwrap().pending.insert(
        stream.clone(),
        Pending {
            fleet: fleet.clone(),
            target: to.clone(),
            from: id.clone(),
            tx,
        },
    );
    if control.try_send(incoming.to_string()).is_err() {
        relay.inner.lock().unwrap().pending.remove(&stream);
        return reject(ws, "unreachable").await;
    }
    match timeout(ACCEPT_WAIT, rx).await {
        Ok(Ok(target)) => {
            if send_json(
                &mut ws,
                json!({"t": "connected", "stream": stream, "via": "accept"}),
            )
            .await
            {
                splice(ws, target, guard).await;
            }
        }
        _ => {
            relay.inner.lock().unwrap().pending.remove(&stream);
            reject(ws, "unreachable").await;
        }
    }
}

async fn run_accept(relay: Arc<Relay>, mut ws: Ws, fleet: String, id: String, stream: String) {
    let Some(p) = relay.take_pending(&stream, &fleet, &id) else {
        return reject(ws, "unreachable").await;
    };
    if send_json(
        &mut ws,
        json!({"t": "incoming", "stream": stream, "from": p.from}),
    )
    .await
    {
        let _ = p.tx.send(ws);
    }
}

/// Forwards binary messages both ways until either side closes or goes silent.
async fn splice(a: Ws, b: Ws, _guard: StreamGuard) {
    let (a_tx, a_rx) = a.split();
    let (b_tx, b_rx) = b.split();
    tokio::select! {
        _ = pipe(a_rx, b_tx) => {}
        _ = pipe(b_rx, a_tx) => {}
    }
}

async fn pipe(
    mut rx: futures_util::stream::SplitStream<Ws>,
    mut tx: futures_util::stream::SplitSink<Ws, Message>,
) {
    let mut ping = interval(ping_every());
    ping.set_missed_tick_behavior(MissedTickBehavior::Delay);
    let mut last = Instant::now();
    loop {
        tokio::select! {
            msg = rx.next() => match msg {
                Some(Ok(Message::Binary(b))) => {
                    last = Instant::now();
                    if tx.send(Message::Binary(b)).await.is_err() { return }
                }
                Some(Ok(Message::Close(_))) | None | Some(Err(_)) => break,
                Some(Ok(_)) => last = Instant::now(),
            },
            _ = ping.tick() => {
                if last.elapsed() > idle_limit() || tx.send(Message::Ping(Default::default())).await.is_err() {
                    break;
                }
            }
        }
    }
    let _ = timeout(Duration::from_secs(2), tx.send(Message::Close(None))).await;
}
