# covey-relay

`covey-relay` lets paired Covey devices reach each other when no direct LAN, Tailscale or
WireGuard path works, for example a phone on mobile data and a laptop behind a home router.
It is a small Rust server, deployed on more than one host (currently Dubai and Singapore), and
it only joins byte streams. Every Covey feature (SSH terminal, remote desktop, files, transfers)
already runs over Covey's own mutually authenticated TLS between the two devices, so it works
over the relay unchanged and the relay can read none of it.

## Why WebSocket through Caddy

Measured trouble on 2026-12-02: Termux SSH over Tailscale from mobile data in Pakistan to the home
laptop took minutes per keystroke. The home router uses endpoint-dependent NAT with no port mapping
and no IPv6 (`tailscale netcheck`), so Tailscale fell back to shared DERP relays 212–306 ms away,
and SSH's TCP inside DERP's TCP backed off for minutes on a lossy link. offdesk's WebSocket relay
behind Caddy on the user's own Dubai server worked at once. Ordinary HTTP/WebSocket traffic
passes the local firewalls and carrier middleboxes that degrade VPN-looking UDP.

So the relay speaks WebSocket only, behind the existing Caddy on each host
(`/.covey-relay/` path, loopback upstream).

## One layer of encryption

Covey's mutually authenticated TLS between the two devices is the only encryption that matters:
it already hides and authenticates everything the relay carries. Wrapping it again in the relay's
own TLS (TLS-in-TLS) would only add a handshake and CPU work. So each relay has:

- a **primary plain `ws://` URL on port 80**: the stream carries only the peers' end-to-end TLS;
- a **`wss://` fallback on 443** for networks whose middleboxes break plain WebSocket. After a
  transport failure on the primary, a client uses the fallback first for 10 minutes.

What an on-path observer of the plain leg can see: the relay path, device and fleet IDs in
hellos, and `list` results. It cannot read or alter stream contents, forge hellos (Ed25519,
bound to the relay name, nonce replay cache) or roll back the owner-signed policy (epochs only
increase). Disrupting traffic was always possible on path. Caddy's `http://` site for each host
proxies only `/.covey-relay/*` and still redirects everything else to HTTPS.

Other places with two layers, for later: Covey's terminal runs SSH inside the peers' mTLS
stream, and the Tailscale/WireGuard transports carry mTLS inside WireGuard.

## Trust model and where ACLs live

- **The owner device (the laptop, the "master peer") is the source of policy.** Its Covey
  identity key is the *fleet key*; the fleet ID is its device ID.
- The owner signs a **relay policy** (Ed25519 over the exact JSON bytes) listing which devices
  may use the relay and, per device, which others it may *see* (learn are online) and *dial*.
- **The relay enforces that policy** before it reveals anything: a device that may not see
  another gets the same `unreachable` answer whether that device exists, is offline or is
  denied. A device not in the policy cannot even authenticate. The relay keeps only the latest
  signed policy (higher epoch wins) and never learns device names.
- **The target device still decides.** A relayed stream ends in the target's normal mTLS
  agent, which applies its paired-peer check and per-service ACL (`internal/storage/acl.go`).
  A compromised relay can drop or delay traffic but cannot grant access or read data.

Relay classes chosen on the owner:

| Class | sees | may dial |
| --- | --- | --- |
| `trusted` | every relay-approved device | every relay-approved device |
| `limited` | only the owner | only the owner |
| not approved | — (cannot connect) | — |

The owner itself is always `trusted`. Using the relay is an explicit per-device approval, as
required by the project policy for relayed or internet routes.

## Device identity on the relay

A Covey device ID is `sha256(SubjectPublicKeyInfo)` of its Ed25519 certificate key. For Ed25519
the SPKI is the fixed prefix `302a300506032b6570032100` followed by the 32-byte key, so the relay
derives the ID from the key the device proves it holds. No certificates or names are needed.

## Wire protocol v1

One endpoint: `GET /.covey-relay/v1/ws` (WebSocket). The first client message is a text JSON
`hello`; afterwards control messages are text JSON and stream payload is binary messages.

```
hello = {"v":1,"role":R,"relay":NAME,"fleet":FLEET,"key":HEX32,"ts":UNIX_MS,"nonce":HEX16,
         "to":DEVICE?, "stream":ID?, "sig":HEX64}
signed bytes = "covey-relay/1\n" + role + "\n" + relay + "\n" + fleet + "\n" + ts + "\n" +
               nonce + "\n" + (to or "") + "\n" + (stream or "")
```

The signature binds the relay name, so a hello cannot be replayed to another relay. The relay
accepts `ts` within ±120 s and rejects a repeated `(key, nonce)` for 5 minutes. No challenge
round trip is needed, so a stream starts in one message.

Roles (`query` is `control` without registering as listening, for one-off list or policy push):

- `control` — a listening device's long-lived connection. The relay may send
  `{"t":"incoming","stream":ID,"from":DEVICE}`. The client may send `{"t":"list"}` (answer
  `{"t":"peers","peers":[{"id":...}]}`, filtered by *see*) and, for the owner,
  `{"t":"policy","doc":B64,"sig":HEX}` (answer `{"t":"policy_ok","epoch":N}`).
- `park` — an idle, pre-authenticated data connection held by a listening device (up to 4 per
  device per relay). A dial is joined to a parked connection immediately: the relay sends
  `{"t":"incoming",...}` on it and starts forwarding, so stream setup costs no extra round trip
  and no TLS handshake. The listener opens a new parked connection to replace it.
- `dial` — `to` names the target. On success the relay sends `{"t":"connected","stream":ID}`
  and forwards binary messages in both directions.
- `accept` — fallback when the target had nothing parked: the relay sends `incoming` on the
  target's control connection and waits up to 8 s for an `accept` hello with that `stream`.

Errors are `{"t":"error","code":C}` followed by a close. Codes: `auth`, `policy`,
`unreachable`, `busy`, `bad_request`.

The relay sends a WebSocket ping every 15 s on every connection and closes one that has been
silent for 45 s. Messages are limited to 1 MiB. Clients send 15 s pings too, so carrier NAT
mappings stay open and a dead path is noticed in seconds rather than minutes.

## High availability

Relays share no state. A listening device keeps a control connection and parked connections on
**every** configured relay. A dialing device races its dial across all relays and keeps the first
stream that connects; the others are cancelled. If a relay dies, listeners reconnect with
jittered backoff and dials use the remaining relay. The owner pushes the same signed policy to
every relay.

## Mobile-data behaviour

- One WebSocket connection per stream to the first relay that answers, no UDP and no NAT traversal.
- Parked connections give zero-round-trip stream setup; a terminal does not wait for relay handshakes
  after a reconnect.
- Separate WebSocket connections per stream avoid head-of-line blocking between a file transfer
  and terminal keystrokes.
- `TCP_NODELAY` on every hop (Go and Caddy default; set explicitly in the relay).
- Keepalive: active streams ping every 10 s (5 s timeout, dead path dropped within ~15 s);
  idle control and parked connections every 25 s to spare the phone radio; the relay pings
  every 15 s and closes a side silent for 45 s. Immediate redial on
  failure.

## Deployment

| Relay | Primary | Fallback | Host |
| --- | --- | --- | --- |
| `dxb` | `ws://relay-dxb.example.com/.covey-relay/v1/ws` | `wss://relay-dxb.example.com/.covey-relay/v1/ws` | Dubai, Caddy in Docker (host network) |
| `sin` | `ws://relay-sin.example.com/.covey-relay/v1/ws` | `wss://relay-sin.example.com/.covey-relay/v1/ws` | Singapore, Caddy in Docker (host network) |

Build: `cargo build --release --locked` inside the `rust:1-bookworm` container on Dubai
(aarch64, about 1.5 MB), copied to Singapore. Owner setup on the laptop:

```
covey-core relay setup \
  --relay dxb=ws://relay-dxb.example.com/.covey-relay/v1/ws,wss://relay-dxb.example.com/.covey-relay/v1/ws \
  --relay sin=ws://relay-sin.example.com/.covey-relay/v1/ws,wss://relay-sin.example.com/.covey-relay/v1/ws
covey-core relay approve PEER trusted|limited|off
```

`setup` prints the `relay join …` command for other devices.

Each runs as a user systemd service bound to `127.0.0.1:4317` with state in
`~/.local/state/covey-relay/` (only the latest signed policy). Caddy needs
`stream_close_delay` so reloads for unrelated sites do not drop relay streams. Dedicated
hostnames (for example `relay-dxb.` / `relay-sin.`) can replace the shared ones later; clients
only store URLs.

## Measured (2026-12-02, laptop on home Wi-Fi in Pakistan)

A temporary paired identity on the laptop dialed the laptop's own agent through the relays
(laptop → Dubai → laptop, both legs over the same link). Baseline on that link: ping to Dubai
49–239 ms, plain HTTPS first byte 0.39–0.61 s.

- Stream joined through a parked connection: 0.24–1.2 s with `ws://`
  (0.37–1.7 s with `wss://`); peer mTLS complete 0.45–2.0 s after the dial started.
- Request round trips on an open stream (two legs): 90–1035 ms, median about 210 ms.

These are dominated by the jittery home link. Phone-on-mobile-data numbers need the phone paired.

## Not in v1

Stream resume after a network change (sequence/ack replay), QUIC, presence push, and the
Flutter settings UI. Terminal sessions already survive reconnects through tmux on the target.
