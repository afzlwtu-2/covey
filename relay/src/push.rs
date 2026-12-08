//! Wake on demand: device push tokens, wake rate limits and the loopback push gateway
//! (`covey-core push-gateway`), which alone holds the Firebase sender key.

use serde_json::{Value, json};
use std::collections::HashMap;
use std::path::Path;
use std::time::{Duration, Instant};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;
use tokio::time::timeout;

/// How long a dialer waits for a woken device to connect.
pub const WAKE_WAIT: Duration = Duration::from_secs(20);
/// One push per dialer and target within this gap; later dials wait for the same wake.
pub const PAIR_GAP: Duration = Duration::from_secs(30);
/// Pushes one device may receive per day, across all dialers.
pub const DAILY_LIMIT: u32 = 200;
const DAY: Duration = Duration::from_secs(24 * 3600);

pub struct Push {
    pub gateway: String,
    /// Firebase client options the relay hands to devices: project_id, sender_id, app_id
    /// and api_key. They are public app settings, not the sender's secret.
    pub client: Value,
}

/// Reads and checks the Firebase client options file.
pub fn load_client(path: &Path) -> Result<Value, String> {
    let raw = std::fs::read(path).map_err(|e| e.to_string())?;
    let v: Value = serde_json::from_slice(&raw).map_err(|e| e.to_string())?;
    let mut out = serde_json::Map::new();
    for k in ["project_id", "sender_id", "app_id", "api_key"] {
        match v.get(k).and_then(|x| x.as_str()) {
            Some(s) if !s.is_empty() && s.len() <= 256 => {
                out.insert(k.into(), json!(s));
            }
            _ => return Err(format!("missing or invalid {k}")),
        }
    }
    Ok(Value::Object(out))
}

/// FCM registration tokens are URL-safe text of a few hundred characters.
pub fn valid_token(t: &str) -> bool {
    (20..=4096).contains(&t.len())
        && t.bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b':' | b'-' | b'.'))
}

#[derive(Debug, PartialEq)]
pub enum Decision {
    /// Send a push now.
    Send,
    /// A push for this pair went out moments ago; wait for it without sending another.
    Recent,
    /// The target's daily allowance is used up.
    Limited,
}

#[derive(Default)]
pub struct Limits {
    pairs: HashMap<(String, String, String), Instant>,
    daily: HashMap<(String, String), (Instant, u32)>,
}

impl Limits {
    pub fn decide(&mut self, fleet: &str, from: &str, to: &str, now: Instant) -> Decision {
        if self.pairs.len() > 10_000 {
            self.pairs.retain(|_, t| now.duration_since(*t) < PAIR_GAP);
        }
        if self.daily.len() > 10_000 {
            self.daily.retain(|_, (t, _)| now.duration_since(*t) < DAY);
        }
        let pair = (fleet.to_string(), from.to_string(), to.to_string());
        if self
            .pairs
            .get(&pair)
            .is_some_and(|t| now.duration_since(*t) < PAIR_GAP)
        {
            return Decision::Recent;
        }
        let day = self
            .daily
            .entry((fleet.to_string(), to.to_string()))
            .or_insert((now, 0));
        if now.duration_since(day.0) >= DAY {
            *day = (now, 0);
        }
        if day.1 >= DAILY_LIMIT {
            return Decision::Limited;
        }
        day.1 += 1;
        self.pairs.insert(pair, now);
        Decision::Send
    }
}

#[derive(Debug, PartialEq)]
pub enum Sent {
    Ok,
    /// FCM no longer knows the token; forget it.
    Unregistered,
    Failed,
}

/// Asks the gateway to send one wake. Plain HTTP/1.1 on loopback, so the relay needs no
/// HTTP or TLS client of its own.
pub async fn send_wake(gateway: &str, token: &str, nonce: &str) -> Sent {
    let body = json!({"token": token, "data": {"w": "1", "n": nonce}}).to_string();
    let req = format!(
        "POST /v1/send HTTP/1.1\r\nHost: covey-push\r\nContent-Type: application/json\r\n\
         Content-Length: {}\r\nConnection: close\r\n\r\n{body}",
        body.len()
    );
    let exchange = async {
        let mut tcp = TcpStream::connect(gateway).await.ok()?;
        tcp.write_all(req.as_bytes()).await.ok()?;
        let mut buf = Vec::with_capacity(512);
        let _ = (&mut tcp).take(4096).read_to_end(&mut buf).await;
        let line = buf.split(|b| *b == b'\n').next()?;
        let line = std::str::from_utf8(line).ok()?;
        line.split_whitespace().nth(1)?.parse::<u16>().ok()
    };
    match timeout(Duration::from_secs(20), exchange).await {
        Ok(Some(200)) => Sent::Ok,
        Ok(Some(410)) => Sent::Unregistered,
        _ => Sent::Failed,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn limits_one_push_per_pair_and_a_daily_cap() {
        let mut l = Limits::default();
        let t0 = Instant::now();
        assert_eq!(l.decide("f", "a", "p", t0), Decision::Send);
        assert_eq!(
            l.decide("f", "a", "p", t0 + Duration::from_secs(5)),
            Decision::Recent
        );
        // Another dialer may wake the same phone at once.
        assert_eq!(
            l.decide("f", "b", "p", t0 + Duration::from_secs(5)),
            Decision::Send
        );
        assert_eq!(l.decide("f", "a", "p", t0 + PAIR_GAP), Decision::Send);
        let mut l = Limits::default();
        for i in 0..DAILY_LIMIT {
            let t = t0 + PAIR_GAP * (i + 1);
            assert_eq!(l.decide("f", "a", "p", t), Decision::Send);
        }
        let later = t0 + PAIR_GAP * (DAILY_LIMIT + 2);
        assert_eq!(l.decide("f", "a", "p", later), Decision::Limited);
        assert_eq!(l.decide("f", "a", "p", t0 + DAY + PAIR_GAP), Decision::Send);
    }

    #[test]
    fn token_shape() {
        assert!(valid_token("dA1b2C3d4E5f6G7h8I9j0:APA91b_-x.y"));
        assert!(!valid_token("short"));
        assert!(!valid_token("has space in it 0123456789"));
        assert!(!valid_token(&"a".repeat(4097)));
    }

    #[tokio::test]
    async fn gateway_status_codes() {
        use tokio::net::TcpListener;
        for (status, want) in [
            ("200 OK", Sent::Ok),
            ("410 Gone", Sent::Unregistered),
            ("502 Bad Gateway", Sent::Failed),
        ] {
            let ln = TcpListener::bind("127.0.0.1:0").await.unwrap();
            let addr = ln.local_addr().unwrap().to_string();
            let srv = tokio::spawn(async move {
                let (mut s, _) = ln.accept().await.unwrap();
                let mut buf = vec![0u8; 4096];
                let n = s.read(&mut buf).await.unwrap();
                let req = String::from_utf8_lossy(&buf[..n]).to_string();
                s.write_all(format!("HTTP/1.1 {status}\r\nContent-Length: 0\r\n\r\n").as_bytes())
                    .await
                    .unwrap();
                req
            });
            assert_eq!(
                send_wake(&addr, "tok_0123456789abcdefghij", "n1").await,
                want
            );
            let req = srv.await.unwrap();
            assert!(req.starts_with("POST /v1/send HTTP/1.1"));
            assert!(req.contains(r#""token":"tok_0123456789abcdefghij""#));
            assert!(req.contains(r#""w":"1""#));
        }
        assert_eq!(
            send_wake("127.0.0.1:1", "tok_0123456789abcdefghij", "n").await,
            Sent::Failed
        );
    }
}
