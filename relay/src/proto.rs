//! Wire format, device identity and signed fleet policy (docs/RELAY.md).

use ed25519_dalek::{Signature, VerifyingKey};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::HashMap;

pub const PATH: &str = "/.covey-relay/v1/ws";
pub const CLOCK_SKEW_MS: i64 = 120_000;
pub const MAX_HELLO: usize = 8 << 10;
pub const MAX_POLICY: usize = 256 << 10;

/// Ed25519 SubjectPublicKeyInfo prefix; Covey device IDs hash the whole SPKI.
const SPKI_PREFIX: [u8; 12] = [
    0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00,
];

pub fn device_id(key: &[u8; 32]) -> String {
    let mut h = Sha256::new();
    h.update(SPKI_PREFIX);
    h.update(key);
    hex::encode(&h.finalize()[..])
}

pub fn is_device_id(s: &str) -> bool {
    s.len() == 64
        && s.bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Role {
    Control,
    /// Like control (list, policy) but does not register the device as listening.
    Query,
    Park,
    Dial,
    Accept,
}

#[derive(Deserialize, Debug)]
pub struct Hello {
    pub v: u32,
    pub role: String,
    pub relay: String,
    pub fleet: String,
    pub key: String,
    pub ts: i64,
    pub nonce: String,
    #[serde(default)]
    pub to: String,
    #[serde(default)]
    pub stream: String,
    pub sig: String,
    /// Optional owner-signed join pass (base64 JSON) for a device the owner invited but has
    /// not approved yet: it may dial only the owner, until the pass expires.
    #[serde(default)]
    pub grant: String,
    #[serde(default)]
    pub grant_sig: String,
}

#[derive(Deserialize)]
struct Grant {
    v: u32,
    kind: String,
    fleet: String,
    expires: i64,
}

pub const MAX_GRANT_MS: i64 = 24 * 3600 * 1000;

/// Checks an owner-signed join pass: `{"v":1,"kind":"join","fleet":F,"expires":UNIX_MS}`.
pub fn verify_grant(
    doc_b64: &str,
    sig_hex: &str,
    owner_key: &[u8; 32],
    fleet: &str,
    now_ms: i64,
) -> bool {
    use base64::Engine;
    let Ok(doc) = base64::engine::general_purpose::STANDARD.decode(doc_b64) else {
        return false;
    };
    let (Some(sig), Ok(vk)) = (
        hex_array::<64>(sig_hex),
        VerifyingKey::from_bytes(owner_key),
    ) else {
        return false;
    };
    if doc.len() > 1024
        || vk
            .verify_strict(&doc, &Signature::from_bytes(&sig))
            .is_err()
    {
        return false;
    }
    match serde_json::from_slice::<Grant>(&doc) {
        Ok(g) => {
            g.v == 1
                && g.kind == "join"
                && g.fleet == fleet
                && g.expires > now_ms
                && g.expires - now_ms <= MAX_GRANT_MS
        }
        Err(_) => false,
    }
}

pub fn signed_bytes(h: &Hello) -> String {
    format!(
        "covey-relay/1\n{}\n{}\n{}\n{}\n{}\n{}\n{}",
        h.role, h.relay, h.fleet, h.ts, h.nonce, h.to, h.stream
    )
}

#[derive(Debug)]
pub struct Verified {
    pub role: Role,
    pub id: String,
    pub key: [u8; 32],
}

fn hex_array<const N: usize>(s: &str) -> Option<[u8; N]> {
    if s.len() != N * 2 {
        return None;
    }
    let mut out = [0u8; N];
    hex::decode_to_slice(s, &mut out).ok()?;
    Some(out)
}

/// Checks the hello's form, freshness and signature. Replay and policy are checked by the caller.
pub fn verify_hello(h: &Hello, relay: &str, now_ms: i64) -> Result<Verified, &'static str> {
    if h.v != 1 || h.relay != relay || !is_device_id(&h.fleet) {
        return Err("bad_request");
    }
    let role = match h.role.as_str() {
        "control" => Role::Control,
        "query" => Role::Query,
        "park" => Role::Park,
        "dial" if is_device_id(&h.to) => Role::Dial,
        "accept" if is_stream_id(&h.stream) => Role::Accept,
        _ => return Err("bad_request"),
    };
    if (h.ts - now_ms).abs() > CLOCK_SKEW_MS || hex_array::<16>(&h.nonce).is_none() {
        return Err("auth");
    }
    let key = hex_array::<32>(&h.key).ok_or("auth")?;
    let sig = hex_array::<64>(&h.sig).ok_or("auth")?;
    let vk = VerifyingKey::from_bytes(&key).map_err(|_| "auth")?;
    vk.verify_strict(signed_bytes(h).as_bytes(), &Signature::from_bytes(&sig))
        .map_err(|_| "auth")?;
    Ok(Verified {
        role,
        id: device_id(&key),
        key,
    })
}

pub fn is_stream_id(s: &str) -> bool {
    s.len() == 32 && s.bytes().all(|b| b.is_ascii_hexdigit())
}

#[derive(Deserialize, Serialize, Clone, Debug, Default, PartialEq)]
pub struct DevicePolicy {
    #[serde(default)]
    pub listen: bool,
    #[serde(default)]
    pub see: Vec<String>,
    #[serde(default)]
    pub dial: Vec<String>,
}

#[derive(Deserialize, Serialize, Clone, Debug, PartialEq)]
pub struct Policy {
    pub v: u32,
    pub fleet: String,
    pub epoch: u64,
    #[serde(default)]
    pub devices: HashMap<String, DevicePolicy>,
}

fn matches(list: &[String], target: &str) -> bool {
    list.iter().any(|e| e == "*" || e == target)
}

impl Policy {
    /// Before the owner pushes a policy only the owner may connect.
    pub fn empty(fleet: &str) -> Self {
        Policy {
            v: 1,
            fleet: fleet.to_string(),
            epoch: 0,
            devices: HashMap::new(),
        }
    }

    pub fn rights(&self, id: &str) -> Option<DevicePolicy> {
        match self.devices.get(id) {
            Some(p) => Some(p.clone()),
            None if id == self.fleet => Some(DevicePolicy {
                listen: true,
                see: vec!["*".into()],
                dial: vec!["*".into()],
            }),
            None => None,
        }
    }

    pub fn member(&self, id: &str) -> bool {
        id == self.fleet || self.devices.contains_key(id)
    }

    pub fn can_see(&self, from: &str, to: &str) -> bool {
        from != to && self.member(to) && self.rights(from).is_some_and(|r| matches(&r.see, to))
    }

    pub fn can_dial(&self, from: &str, to: &str) -> bool {
        from != to
            && self.rights(to).is_some_and(|r| r.listen)
            && self.rights(from).is_some_and(|r| matches(&r.dial, to))
    }
}

/// Verifies an owner-signed policy document. `key` must be the fleet owner's key.
pub fn verify_policy(
    doc: &[u8],
    sig_hex: &str,
    key: &[u8; 32],
    fleet: &str,
) -> Result<Policy, &'static str> {
    if doc.len() > MAX_POLICY || device_id(key) != fleet {
        return Err("policy");
    }
    let sig = hex_array::<64>(sig_hex).ok_or("policy")?;
    let vk = VerifyingKey::from_bytes(key).map_err(|_| "policy")?;
    vk.verify_strict(doc, &Signature::from_bytes(&sig))
        .map_err(|_| "policy")?;
    let p: Policy = serde_json::from_slice(doc).map_err(|_| "policy")?;
    if p.v != 1 || p.fleet != fleet || p.devices.len() > 4096 {
        return Err("policy");
    }
    for (id, d) in &p.devices {
        let ok_list =
            |l: &Vec<String>| l.len() <= 4096 && l.iter().all(|e| e == "*" || is_device_id(e));
        if !is_device_id(id) || !ok_list(&d.see) || !ok_list(&d.dial) {
            return Err("policy");
        }
    }
    Ok(p)
}

#[cfg(test)]
mod tests {
    use super::*;
    use ed25519_dalek::{Signer, SigningKey};

    fn key(seed: u8) -> SigningKey {
        SigningKey::from_bytes(&[seed; 32])
    }

    #[test]
    fn device_id_matches_go_fingerprint_layout() {
        // sha256 over the 44-byte SPKI; same value Go computes from x509 RawSubjectPublicKeyInfo.
        let k = key(1);
        let mut spki = SPKI_PREFIX.to_vec();
        spki.extend_from_slice(k.verifying_key().as_bytes());
        assert_eq!(spki.len(), 44);
        assert_eq!(
            device_id(k.verifying_key().as_bytes()),
            hex::encode(&Sha256::digest(&spki)[..])
        );
    }

    fn hello(k: &SigningKey, role: &str, to: &str, ts: i64) -> Hello {
        let mut h = Hello {
            v: 1,
            role: role.into(),
            relay: "dxb".into(),
            fleet: device_id(key(9).verifying_key().as_bytes()),
            key: hex::encode(k.verifying_key().as_bytes()),
            ts,
            nonce: "00112233445566778899aabbccddeeff".into(),
            to: to.into(),
            stream: String::new(),
            sig: String::new(),
            grant: String::new(),
            grant_sig: String::new(),
        };
        h.sig = hex::encode(k.sign(signed_bytes(&h).as_bytes()).to_bytes());
        h
    }

    #[test]
    fn hello_signature_binds_relay_and_time() {
        let k = key(2);
        let h = hello(&k, "control", "", 1_000_000);
        assert!(verify_hello(&h, "dxb", 1_000_000).is_ok());
        assert_eq!(
            verify_hello(&h, "sin", 1_000_000).unwrap_err(),
            "bad_request"
        );
        assert_eq!(
            verify_hello(&h, "dxb", 1_000_000 + CLOCK_SKEW_MS + 1).unwrap_err(),
            "auth"
        );
        let mut forged = hello(&k, "control", "", 1_000_000);
        forged.role = "park".into();
        assert_eq!(verify_hello(&forged, "dxb", 1_000_000).unwrap_err(), "auth");
        let dial = hello(&k, "dial", "nothex", 1_000_000);
        assert_eq!(
            verify_hello(&dial, "dxb", 1_000_000).unwrap_err(),
            "bad_request"
        );
    }

    #[test]
    fn policy_visibility_and_dial_rules() {
        let owner = device_id(key(9).verifying_key().as_bytes());
        let trusted = device_id(key(3).verifying_key().as_bytes());
        let limited = device_id(key(4).verifying_key().as_bytes());
        let mut p = Policy::empty(&owner);
        p.devices.insert(
            owner.clone(),
            DevicePolicy {
                listen: true,
                see: vec!["*".into()],
                dial: vec!["*".into()],
            },
        );
        p.devices.insert(
            trusted.clone(),
            DevicePolicy {
                listen: true,
                see: vec!["*".into()],
                dial: vec!["*".into()],
            },
        );
        p.devices.insert(
            limited.clone(),
            DevicePolicy {
                listen: true,
                see: vec![owner.clone()],
                dial: vec![owner.clone()],
            },
        );
        assert!(p.can_see(&trusted, &limited));
        assert!(!p.can_see(&limited, &trusted));
        assert!(p.can_dial(&limited, &owner));
        assert!(!p.can_dial(&limited, &trusted));
        assert!(p.can_dial(&owner, &limited));
        let stranger = device_id(key(5).verifying_key().as_bytes());
        assert!(
            !p.member(&stranger) && !p.can_dial(&stranger, &owner) && !p.can_see(&owner, &stranger)
        );
    }

    #[test]
    fn join_grant_is_owner_signed_scoped_and_short_lived() {
        use base64::Engine;
        let owner = key(9);
        let fleet = device_id(owner.verifying_key().as_bytes());
        let pk = *owner.verifying_key().as_bytes();
        let mk = |k: &SigningKey, fleet: &str, expires: i64| {
            let doc = format!(r#"{{"v":1,"kind":"join","fleet":"{fleet}","expires":{expires}}}"#);
            let sig = hex::encode(k.sign(doc.as_bytes()).to_bytes());
            (base64::engine::general_purpose::STANDARD.encode(doc), sig)
        };
        let (d, s) = mk(&owner, &fleet, 2_000);
        assert!(verify_grant(&d, &s, &pk, &fleet, 1_000));
        assert!(!verify_grant(&d, &s, &pk, &fleet, 2_000), "expired");
        let (d, s) = mk(&key(8), &fleet, 2_000);
        assert!(!verify_grant(&d, &s, &pk, &fleet, 1_000), "not the owner");
        let (d, s) = mk(&owner, &"0".repeat(64), 2_000);
        assert!(!verify_grant(&d, &s, &pk, &fleet, 1_000), "other fleet");
        let (d, s) = mk(&owner, &fleet, 1_000 + MAX_GRANT_MS + 1);
        assert!(!verify_grant(&d, &s, &pk, &fleet, 1_000), "too long");
    }

    #[test]
    fn policy_must_be_signed_by_fleet_owner() {
        let owner = key(9);
        let fleet = device_id(owner.verifying_key().as_bytes());
        let doc = format!(r#"{{"v":1,"fleet":"{fleet}","epoch":7,"devices":{{}}}}"#);
        let sig = hex::encode(owner.sign(doc.as_bytes()).to_bytes());
        let p = verify_policy(
            doc.as_bytes(),
            &sig,
            owner.verifying_key().as_bytes(),
            &fleet,
        )
        .unwrap();
        assert_eq!(p.epoch, 7);
        let other = key(8);
        let bad = hex::encode(other.sign(doc.as_bytes()).to_bytes());
        assert!(
            verify_policy(
                doc.as_bytes(),
                &bad,
                other.verifying_key().as_bytes(),
                &fleet
            )
            .is_err()
        );
        assert!(
            verify_policy(
                doc.as_bytes(),
                &bad,
                owner.verifying_key().as_bytes(),
                &fleet
            )
            .is_err()
        );
    }
}
