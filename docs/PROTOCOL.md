# Wire protocol v1

Typed JSON over TLS 1.3 with client certificates; every request and successful response requires `X-Covey-Version: 1`. Unsupported versions receive 426. Errors are `{code,message}` with HTTP status. The protocol has no shell, sync administration or credential export endpoint. Future additive fields are allowed; incompatible changes require version negotiation/update rather than implicit use.

| Method/path | Authorization | Result |
| --- | --- | --- |
| POST `/v1/pair` | valid certificate + single-use invitation token | pending request; identity/name only, no roots |
| GET `/v1/pair` | certificate belonging to that request | pending/paired status |
| GET `/v1/device` | paired key | stable ID, name, version, feature IDs |
| GET `/v1/files/roots` | paired key | only browse-authorized root IDs; never local absolute paths |
| GET `/v1/files/list` | browse(root) | lazy metadata page, opaque numeric page token |
| GET `/v1/files/stat` | browse(root) | metadata only |
| GET `/v1/files/manifest` | read(root) | bounded recursive SHA-256 manifest, no file contents |
| GET `/v1/files/range` | read(root), expiry, quota | up to 1 MiB, `X-Chunk-SHA256` |
| GET `/v1/files/preview` | read(root), expiry, quota | up to 64 KiB, same range/checksum schema |

Filesystem query fields: `root`, `path` relative to the export; lists also accept `limit` (1–500), `page`; ranges/previews require decimal `offset`, `length`. All requests authenticate independently, including on persistent TLS connections. Root IDs cannot be substituted for local paths.

The app shares invitations as `db1-` followed by unpadded base64url. The payload is a 32-byte SHA-256 fingerprint of the certificate's DER SubjectPublicKeyInfo, a 32-byte random one-time secret and a 4-byte big-endian Unix expiry. The optional footer is a 4-byte Tailscale IPv4 address, a 4-byte private LAN IPv4 address plus a 2-byte big-endian port, or the LAN address and port followed by the Tailscale address. Tailscale uses port 8731. The complete code is 95–108 characters. The verified peer supplies its display name in the TLS-protected response to a valid pairing request.

The issuer stores a hash of the secret. Share the invitation out of band and verify the fingerprint before sending a pairing request. The owner approves the requesting device and grants access separately. The recipient then finishes pairing. The CLI accepts compact and earlier JSON invitations, prints JSON by default for existing scripts, and generates a compact code through `invite --code`.

DNS-SD: PTR `_covey._tcp.local.`, SRV port, TXT `v=1,id=<key-id>`, local A record. Advertised names/addresses are untrusted. The browser uses the on-link datagram source and verifies the pinned key during the TLS handshake. No remote peer IP is needed for ordinary `pair`, `resolve`, `list` or `pull` operations.

## Services that are off, monitoring and packages

- A request for a service the owner turned off gets `404 service_unavailable`; its feature ID is absent from `GET /v1/device`. Earlier clients need no change.
- `GET /v1/monitor` returns CPU, memory and GPU readings when `monitor.host` is on and the peer was allowed (`covey-core monitor-access PEER on`).
- `GET /v1/addons/server` lists a Server Agent's services (`id`, `name`, `about`, `on`, `used_by`); `POST` changes them with `wants` (the caller's complete list of add-ons, replacing its earlier one) or the owner's own `on` and `off`. Advertised as `server-addons-v1`. 403 `server_addons_denied` without Terminal and commands, 404 `not_a_server_agent` on any other device.
- `GET /v1/addons/packages` lists the signed packages a device has; `GET /v1/addons/packages/{id}` streams the original signed file. The receiver checks the publisher signature itself, so the sender is not trusted.
