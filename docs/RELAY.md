# covey-relay

`covey-relay` lets paired Covey devices reach each other when no direct LAN, Tailscale or
WireGuard path works, for example a phone on mobile data and a laptop behind a home router.
It runs inside covey-core as `covey-core relay-serve` (`internal/relayserver`), and the
original Rust server in `relay/` speaks the same protocol, reads the same state files and stays
as a fallback until the Go relay has soaked. It is deployed on more than one host (currently
Dubai and Singapore), and it only joins byte streams. Every Covey feature (SSH terminal, remote desktop, files, transfers)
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

## Owners

The fleet ID is the first owner's device ID and never changes; it is what each relay is started
with (`--fleet`). The signed policy also lists **owners**: devices that may sign the next policy,
and that always see and dial every device on the relay.

- Any owner can make another device an owner or remove one (`covey-core relay owner add|remove
  DEVICE_ID`, or Networks → Relays → Owners). The new policy is signed by an owner of the policy
  now in force. A policy cannot remove its own signer, so a fleet is never left without an owner.
- The device is named by its ID, shown on its own Relays screen. **Owners never pair with each
  other**: adding a device that is paired with this one is refused, and two owners refuse to pair.
  Owners co-administer the relay only; they cannot reach each other's files, terminals or desktops.
- Before changing anything an owner reads the policy in force (`policy_get`), applies its edit
  and signs the result, so one owner's approvals are never discarded by another's push.
- A relay without a saved policy (epoch 0) starts from the owner's saved approvals.
- If every owner is lost, restart the relay with `--fleet NEW_OWNER_ID`.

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

### Push wakes (wake on demand)

A relay started with `--push-gateway 127.0.0.1:4318 --push-client FILE` wakes dozing devices.
`FILE` holds the Firebase client options (`project_id`, `sender_id`, `app_id`, `api_key`, and
optionally `app_ids`, a map from Android package name to Firebase app ID that the app prefers
over `app_id`), which the relay announces in `ready` so the app configures Firebase at runtime.
The owner's relays use Firebase project `gymfi-app` with apps for `com.termux` and
`com.afzaltahir.covey`. The sender is
`covey-core push-gateway --key SERVICE_ACCOUNT.json` (loopback only; the key file must be
0600) as a second user service on the same host. Devices register their FCM token with
`{"t":"push_register","token":…}` on their control connection; the relay keeps tokens in
`push-FLEET.json` (0600) and drops them when a device leaves the policy or FCM reports the
token unregistered. A dial to a device with no connection but a token triggers one push (per
dialer and target per 30 s, 200 per target per day) and waits up to 20 s for the device to
connect. The push carries only `{"w":"1","n":nonce}`.

### Server Agent (headless agent that can relay)

A Server Agent is a ghost install (agent only, no app): a full Covey agent that the owner's
devices pair with and list as "Server Agent". Terminal, files, Projects and Agents work on it;
its 5-hour warm-ups stay off until the owner turns them on per account (`role: cloud` in its
agent-chat settings, kept from the earlier hold-only server). On the server itself:

```
covey-core --state ~/.local/share/covey server setup --relay dxb --fleet OWNER_DEVICE_ID \
  [--listen 127.0.0.1:4317]   # loopback behind Caddy; 0.0.0.0:4317 for a plain public port
covey-core --state ~/.local/share/covey server status | off | relay off
```

`server setup` writes `covey-agent.service` (the agent, port 8731) when no install over SSH
wrote one, and with `--relay` `covey-relay.service` running `covey-core relay-serve` with the flags
above, state in `~/.local/state/covey-relay/`, and, when `~/.config/covey-relay/fcm-sa.json`
and `push-client.json` exist, `covey-push-gateway.service` for wakes. A different earlier unit
(the Rust relay's) is kept as `covey-relay.service.pre-covey-core-<UTC>` for rollback. From
the app, Add device → install over SSH → Ghost mode → Server Agent → Also relay for my devices
does the same, pairs the Server Agent and adds the relay to the installing device's relays (TCP 4317, opened in the
firewall). The relay tests in `internal/transport/relay` run against the Go relay in process;
set `COVEY_RELAY_BIN` to test another relay program (for example `relay/target/debug/covey-relay`).

To move an existing relay host (dxb, sin) from the Rust relay to a Server Agent, run
`scripts/deploy_covey_server.sh ubuntu@dubai dxb` from the laptop: the server builds the
committed tree with its own Go and gcc (covey-core needs cgo for SQLite, so a `CGO_ENABLED=0`
cross-build fails at `init`), installs it with a `covey-core.pre-server-<UTC>` backup, runs
`server setup`, restarts an existing `covey-agent.service` on the new binary, links
`~/.local/share/covey/bin/covey-core` so a later install over SSH reuses this build, and waits
for this laptop to reconnect. It does not pair: pair afterwards from the app (install over SSH
→ Ghost mode → Server Agent, relay off). `--rollback ubuntu@dubai` restores the previous relay
units and removes an agent service the deploy created. dxb runs the Go relay since 2026-12-16; sin stays on Rust as the fallback.

## Adding relays and enrolling devices

- **By host or IP.** `covey-core relay add relay-dxb.example.com` (also an IP, `host:port` or a `ws://` URL).
  The device opens the relay's WebSocket path, sends `{"t":"info"}` and learns the relay's name
  and owner device ID; a bare host gets `ws://` on 80 with a `wss://` fallback on 443.
- **At install time.** `covey-core init NAME --relay relay-dxb.example.com --relay relay-sin.example.com`
  saves the relays with the identity, so the agent connects to them as soon as it starts.
- **Owner's SSH setup.** When the owner installs Covey on a machine over SSH, the target joins
  the owner's relays and is approved as `trusted` (the owner set it up with its credentials).
- **Invitation.** A JSON invitation from an owner with relays carries the relay list and an
  owner-signed join pass (valid until 15 minutes after the 5-minute invitation). A new device
  with no direct route pairs through the relay (`covey-core pair FILE`, or
  `--transport relay pair FILE`): the pass lets it dial only the owner, and the owner's agent
  still requires the one-time invitation token. The device then joins the relays. The
  invitation's class (`relay invite-class`, default `limited`) applies once the owner approves
  the pairing. Short QR/code invitations have no room for relays.
- **Offered by the owner.** A device paired another way (a short code, Nearby, an
  introduction, or before relays existed) has no relays even after the owner approves it.
  Devices report their relay owner (`relay_fleet`) in `/v1/device`. When the owner connects to
  an approved (`trusted`/`limited`) device that reports none, it posts its relays to
  `/v1/relay/offer` over the authenticated connection; choosing a relay class in the device's
  access card sends the same offer, and `covey-core relay-offer PEER` sends it by hand. The
  device accepts only from the owner device itself (the fleet ID is the sender), keeps another
  owner's relays, and a later offer only adds relays without turning them back on.
- **Approval.** Until the owner approves, a device's agent reports "waiting for owner
  approval" and retries every 8–16 s. The owner's agent pushes the signed policy within 10 s
  of an approval, pairing, revocation or a relay reconnecting with an older policy.

Unknown devices get `not_approved`; a device that may not see a target still gets
`unreachable`, whatever the reason.

## Reliability (automated tests against the real relay binary)

| Case | Result |
| --- | --- |
| Relay restart | streams end; the listener is back 0.93 s after the relay restarts; saved policy reloaded |
| One of two relays dies | next dial succeeds in 11 ms through the other relay |
| Idle stream, relay pinging every 200 ms | survives (no false closes) |
| Path freezes without RST (dead mobile link) | dialer drops it in 0.6 s, relay closes the far side in 0.8 s (test timings: 200 ms pings) |
| 50 parallel streams × 256 KiB echo | all intact |
| 8 MiB transfer, HTTP keep-alive, fallback URL, revocation | pass |

With production timings a dead path is dropped within about 15 s by the client (10 s ping,
5 s timeout) and 45 s by the relay.

## Latency

- **Relay's own cost** (release build, loopback, 2000 × 32-byte echoes through the relay
  twice): p50 0.073 ms, p99 0.31 ms, max 1.2 ms; 298 MiB/s each way.
- **Real servers** (`covey-core relay bench --samples 150`, 2026-12-02T06:32Z, laptop on Wi-Fi
  `T3-Floor-2`, echo laptop → relay → laptop so the link is crossed twice per round trip):

  | Relay | ping to relay p50 / p95 | echo through relay p50 / p95 | new stream p50 | echo throughput |
  | --- | --- | --- | --- | --- |
  | `dxb` | 271 / 601 ms | 395 / 740 ms | 387 ms | 0.47 MiB/s |
  | `sin` | 297 / 910 ms | 605 / 1010 ms | 1045 ms | 0.33 MiB/s |

  No failures. On the same link at 06:37Z: ICMP to Dubai 66–617 ms (avg 177 ms), `scp`
  4 MiB up 0.80 MiB/s and down 0.22 MiB/s. The relay adds well under a millisecond; latency and
  throughput here are the Wi-Fi uplink's. Dubai is the better relay from Pakistan.

## Android (Waydroid) end to end, 2026-12-02T06:42–07:23Z

The x86_64 Android build of `covey-core` (bionic resolver, app-style state) ran in a disposable
Waydroid instance behind the laptop, which was on Wi-Fi `T3-Floor-2`. Mobile-like conditions were
emulated on the instance's link only (`netem` 60 ± 30 ms and 1 % loss each way; `ifb` for upload).

- **Enrollment.** A real laptop invitation → `--transport relay pair` through `dxb` (pending) →
  laptop approval → its agent pushed the policy and the Android agent was connected 15 s later
  with no manual step → `finish` through the relay. The limited device saw only the laptop.
- **Round trips** (authenticated `GET /v1/device` on an open stream, 40 per row, 0 failures):

  | Condition | laptop → Android p50 / p95 | Android → laptop p50 / p95 |
  | --- | --- | --- |
  | as is | 329 / 771 ms | 597 / 935 ms |
  | + emulated mobile | 594 / 921 ms | 670 / 1146 ms |

- **40 s total outage, then mobile-like again:** reachable again after 15.1 s (one failed attempt
  on the way). This run exposed a DNS failure for `relay-dxb.example.com` that outlived the outage; relays
  now fall back to their last good addresses (unit-tested, not re-run on Waydroid).
- **App:** Settings → Relays on Android: `relay-dxb.example.com` added by domain, shown as "waiting for owner
  approval", removed again → "No relay · Covey is local-only".

## Earlier measurement (2026-12-02T06:03Z)

A temporary paired identity on the laptop dialed the laptop's own agent through the relays
(laptop → Dubai → laptop, both legs over the same link). Baseline on that link: ping to Dubai
49–239 ms, plain HTTPS first byte 0.39–0.61 s.

- Stream joined through a parked connection: 0.24–1.2 s with `ws://`
  (0.37–1.7 s with `wss://`); peer mTLS complete 0.45–2.0 s after the dial started.
- Request round trips on an open stream (two legs): 90–1035 ms, median about 210 ms.

These are dominated by the jittery home link. Phone-on-mobile-data numbers need the phone paired.

## Not in v1

Stream resume after a network change (sequence/ack replay), QUIC, presence push, the Flutter
settings UI (relay is CLI-only), automatic relay routes for the app's file actions (terminal and
remote desktop already race the relay), and Windows: `covey-core` does not build for Windows
yet (Unix-only locking, PTY and Termux code), although the relay client package is portable.
Terminal sessions already survive reconnects through tmux on the target.
