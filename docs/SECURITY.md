# Security boundaries and current limits

## Enforced

- Stable Ed25519 identities, self-signed certificates and TLS 1.3 mutual certificate possession. Client checks the exact SHA-256 public-key pin from the out-of-band invitation; IPs and mDNS names never establish trust. The server validates client certificates at TLS and authorizes their key IDs on every operation.
- Five-minute, 256-bit, single-use invitation. Recipient explicitly accepts the fingerprint and submits its identity; owner must separately approve the pending identity and roots. Pending requests expire. There is no unauthenticated file access and no automatic grant for a new feature.
- Per-root browse/read grants, expiry, cumulative read quotas, revocation, private local audit events. Continuous file reads charge and recheck authorization in windows of up to 4 MiB. A window queued by the sender before an interruption counts toward the read quota. No write/upload/root capability is advertised or granted.
- Explicit approved LAN interface and local private IPv4/CIDR. Internet, relay or cellular bulk fallback requires explicit per-device approval. Peer requests disallow proxy and redirects. DNS-SD packets are bounded, on-link hints and authenticated before use. Cached endpoints expire after 30 seconds and are scoped to source address/subnet/interface.
- Scoped descriptor-based filesystem access; no default exports; bounded paging, previews, ranges and manifest scans; no unsafe path/archive extraction. Data stages privately and requires final hashes and atomic no-overwrite publication.
- SQLite/keys are inside a private state directory. Android disables app backup. API responses/audits contain no private keys, invitation tokens or Syncthing credentials.
- Phone safety: no root commands, system files/partitions, boot/AVB/verity changes, root modules or SELinux changes. Temporary root never grants authorization.

## Limits to retain visibly

- No external security review yet. `govulncheck` reported no known Go vulnerabilities on 2026-11-18; this is not a security audit. Release APKs are signed with the persistent release key (certificate SHA-256 `4791cf75…aa42c3c9`, pinned in `scripts/verify_release_apks.py`). On the maintainer machine, debug builds use the same key through `app/android/key.properties`, so a debug build installs over a release install; builds without that file fall back to the Android debug key.
- Route cost is an explicit user declaration, not independent OS-proven metering on Linux/Termux. The current direct provider binds its source IP and denies off-subnet endpoints. OS routing/VPN interference is not yet independently attested; do not claim protection against hostile routes or same-UID local compromise. Android observes Wi-Fi loss and address changes. Installed-app foreground transfer and normal-UID operation passed; background/doze/hotspot acceptance remains pending.
- IPv4 DNS-SD only; multicast filtering can still make a new peer unavailable. Bounded retries and short authenticated caches do not bypass network approval. No public registry or silent remote fallback.
- Certificate rotation, renewal UX, rejection/removal/re-pair UX, audit retention, per-peer rate limits and transfer-history persistence are unfinished. Server concurrency, body/header sizes, transfer sizes and manifest time are bounded.
- Root exports bind at agent startup; changing an export requires an explicit restart. Uploads and SAF-backed serving are not implemented. SAF export copies verified app-private downloads into a user-chosen destination; partial export failure leaves the private verified copy intact.
- Directory source consistency is per manifest/per file, not an atomic snapshot. A changed/corrupt resumed file blocks publication and retains staging; the user must choose a fresh destination after inspection. Maximum 20,000 entries, depth 128, 100 GiB/manifest in this first slice. No tar/zstd yet.
- Registered Sync is off until explicitly prepared and approved. A dedicated Syncthing profile uses a private authenticated REST socket, fixed LAN endpoints and managed projections. Project approval follows a signed revision chain. See [Registered Sync and project handoff](PROJECT_SYNC.md).
- Agent actions grant one named diagnostic to one authenticated peer within a short window. Guest SSH verifies the pinned host key and uses temporary file and terminal grants. See [Remote actions and guest access](GUEST_ACCESS.md).

Implementation references checked: [Go os.Root](https://pkg.go.dev/os#Root), [Go TLS configuration](https://pkg.go.dev/crypto/tls#Config), [Android foreground-service types](https://developer.android.com/develop/background-work/services/fgs/service-types), [Android Storage Access Framework](https://developer.android.com/guide/topics/providers/document-provider).

## Access control (ACL) semantics

- **Per-device access.** When the owner has set a device's access on its page (`covey-core access PEER [set LIST|none|reset|start]`), that list alone decides for that device, ahead of ACL rules, tags and Tailscale trust. Terminal (`ssh`) includes running commands. Scopes: files:browse, files:read, ssh, desktop:view, desktop:control, agents, share:text, share:file, sync, termux, actions, link, notify. `reset` hands the device back to rules and tags.
- **Off (default).** Each feature uses its own per-device consent: file grants per folder, the Quick Share, Sync, Termux and SSH toggles, and the remote desktop level (`none`, `view`, `control`; `covey-core desktop-access PEER LEVEL`). Remote desktop is never allowed merely because the ACL is off.
- **On.** Rules are evaluated for each request. Any matching `deny` wins; otherwise any matching `accept` allows; otherwise the request is denied by default. Sources: `*`, `tag:NAME`, `peer:ID`. Destinations: `*`, `files` (`files:browse`, `files:read`), `ssh`, `share` (`share:text`, `share:file`), `sync`, `termux`, `actions`, `link`, `desktop` (`desktop:view`, `desktop:control`). Accepting `desktop:control` includes viewing; denying it leaves viewing to the other rules.
- **What an accept replaces.** For share, Sync, Termux and SSH, an accept replaces the per-device toggle. Files still need a folder grant, so the ACL limits which granted folders a device may use rather than exporting new ones. Remote or cellular bulk Sync keeps its separate per-device approval.
- **Verified Tailscale trust.** A device whose Tailscale `tag:trusted` was verified at pairing gets full access unless a rule matches it, while the policy keeps `tag:trusted` in its Tailscale pairing tags.
- **Integrity.** Unnamed rules are numbered uniquely, rules naming a device group are rejected (old groups become tags on their members when the policy is first read), and revoking or removing a device deletes its tags, trust, toggles, desktop level and per-device access.

## Root screen capture helper (Linux)

- `linux-kms-v1` runs only when the agent can already become root without a password (`sudo -n true` succeeds) or runs as root, so it adds no new privilege. It is turned off with `COVEY_DESKTOP_NO_ROOT=1`.
- The helper is always the `covey-core` binary (the running one, a sibling, or `COVEY_KMS_HELPER`) with the fixed `desktop-kms-helper` subcommand. It handles one session and exits when the agent's socket closes.
- The agent listens on a `unixpacket` socket in a fresh 0700 directory under `XDG_RUNTIME_DIR`. It accepts one peer, requires peer UID 0 (SO_PEERCRED), and removes the socket path once connected. The helper sends only framebuffer descriptors and metadata. It accepts only frame credits, a frame rate, and covey-rd/1 input already authorized by the session's `desktop:control` check.
- Remote desktop clipboard sync runs only in sessions with `desktop:control` (or the Control level); view-only viewers never receive or change the clipboard.
