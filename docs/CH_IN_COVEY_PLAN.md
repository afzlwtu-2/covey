# Plan: the `ch` spare-laptop sign-in for every Covey device (draft, 2026-12-18)

Status: planned, nothing built. Revised 2026-12-18 with the owner's answers. Supersedes the "`ch` bridge migration" section of `docs/AGENTS_SEATS_PLAN.md`.

## How `ch` works today (ProBook only)

- Program: `~/.local/bin/ch` (Python; `claude-handoff` links to it), `~/.local/bin/ch-vscode`, and the fish function `~/.config/fish/functions/claude.fish`, which runs `ch launch --if-automatic --`. System units: `claude-handoff-automatic@.service` (`ch automatic-sync`) and `claude-handoff-websocket-client@.service`, a WebSocket tunnel to the Singapore edge that carries the mailbox and the spare's gateway.
- Configuration and keys are in `~/.config/claude-handoff/`. The sign-in is in `~/.local/state/claude-handoff/profile/.credentials.json`, with `automatic-*.json`, `lock` and `native-refresh.lock` beside it. Never copy these values.
- Coordination: a mailbox record on Singapore holds one owner lease shared by the main and spare roles (35 s, renewed every 5 s). It also holds a gpg-sealed credential snapshot, which Singapore cannot read, and a revision and digest so an older copy never wins.
  - The spare has priority while its VS Code is open. Its grace is 15 s while its token is fresh, 300 s otherwise.
  - The ProBook has priority from 13:00 to 04:30 UTC (outside the "quiet hours").
  - Whoever holds the lease refreshes the token and checks the new copy in.
- Running Claude: `ch launch/run/day` starts a loopback proxy (`DaySession`) with a random bearer and starts Claude with `ANTHROPIC_BASE_URL` and `ANTHROPIC_AUTH_TOKEN` pointing at it, plus an empty `CLAUDE_SECURESTORAGE_CONFIG_DIR`, so the CLI never holds the token. Each request goes one of three ways:
  1. With the lease: the ProBook's own token, straight to `api.anthropic.com`.
  2. Same public IP as the spare: a shared access token, sent directly.
  3. Otherwise: the spare's `ClaudeGateway`, over LAN HTTPS first and the Singapore tunnel second. Only `/v1/messages`, `count_tokens` and `models` go this way.

  With no route ready, the proxy waits up to 335 s.
- Covey today: `internal/agentchat/logins.go` detects `claude/ch` (`ch run --`, `ch usage --json`). `borrow_providers.go` (`chControlsLoanDir`) keeps that sign-in from being lent or moved. The spare and `sin` are not paired with Covey.

## Owner decisions (2026-12-18)

- Every rule `ch` applies to the ProBook applies to every Covey device:
  - the spare's priority while its VS Code is open, with its 15 s and 300 s grace;
  - the 13:00–04:30 UTC main priority;
  - the lease holder refreshes and checks in;
  - shared access on the same public IP even while the spare is online and in use, for as long as the access token has more than 15 minutes left (`AUTO_FAST_REFRESH_MARGIN`); after that, requests go through the spare's gateway.
- The coordinator runs on dubai.
- Covey is **not** installed on the spare. The spare keeps its `ch` helper, which keeps reporting to Singapore unchanged, so the friend's VS Code and Claude extension are never touched. If an install ever becomes necessary, it is a ghost-mode headless `covey-core`: no UI, alerts or tray, and never touching VS Code or the extension.
- Covey's side is plugin-based, because GitHub users do not have this setup.

## Design: a sign-in route provider

### Covey core (generic, for everyone)

A compiled-in, versioned registry of **sign-in route providers**. AGENTS.md forbids runtime Go plugins, so the extension point is a provider entry, and the outside world is reached through the `exec` provider.

- `seat`: today's behaviour, and the default.
- `exec`: Covey runs a configured helper program that speaks a small JSON line protocol over stdio:
  - `sync {wanted, sealed?, digest?, lan[], public_ip}` → `{owner, lease, ready, remaining, sealed?, digest, revision, shared_remaining?, shared_sealed?, gateway_lan?}`
  - `release {lease}`
  - `gateway {request}` (the tunnel fallback)

  The helper never sees which Covey device asks, only the fields above.
- The route loop runs on each device:
  - a loopback proxy, so the CLI never holds the token;
  - a per-request choice between direct lease, shared access, gateway over LAN, and gateway over relay;
  - waiting up to 335 s;
  - the "Agent sign-in route" grant.

  It knows nothing about `ch`. With no provider configured, nothing changes and no UI appears.

### `ch` adapter (ours only, off by default)

A helper in `contrib/ch-route/`, shipped as a script, not compiled into the app. It runs on dubai under the coordinator.

- It talks to Singapore's mailbox as the `main` role, with `ch`'s existing mailbox and gateway keys. These are moved into the Agent Hub, sealed, and never put in Git.
- It sub-leases `main` to one Covey device at a time, so Singapore still sees exactly one main.
- dubai handles only sealed snapshots. It never unseals them, never refreshes and never calls Anthropic, which keeps the rule against agent CLIs on dubai.
- Devices unseal with `ch`'s snapshot key, which the Hub delivers sealed to each eligible device. Server Agents are never eligible.
- It reports up to 8 Covey device LAN addresses as `lan_addresses`, so the spare's gateway admits them on the office LAN. That uses `ch`'s existing `MAX_LAN_ADDRESSES`.

### One change on Singapore

Shared access compares the public IP Singapore sees for `main` with the spare's. With dubai in between, Singapore would see dubai's IP, so shared access would never start.

- **Fix:** an authenticated `main` sync may carry `for_public_ip`, which is the public IP dubai saw from the asking device. Singapore uses it for the comparison instead of the connection's address.
- That is about 5 lines in `automatic_mailbox` on sin.
- The spare is unchanged.

### Cutover

At cutover, the ProBook's `claude-handoff-automatic@` unit stops (two mains would fight) and the ProBook becomes an ordinary Covey device. `ch` stays installed for rollback, with a guard that refuses to start it while the adapter holds `main`.

## Why not Covey on the spare

It would duplicate what `ch` already does well (lease, sealed snapshot, refresh, gateway, LAN address). It would also add a second agent on a laptop that is not ours, plus a risk to the friend's VS Code sign-in, and it would buy nothing the adapter cannot do from dubai. The only gain would be Covey's direct peer transport to the spare, and the gateway's LAN and Singapore tunnel already cover that.

## Agents tab (every device)

- One card, "Claude · spare", shows the shared limits ("read 4 min ago by spare").
- Its seat chip is the status: "via spare · LAN", "via spare · relay", "shared", "direct here", "direct on POCO" or "waiting · spare in use".
- The card has no "Own here" and no "+ Seat".
- Advanced settings go under Agent settings → Spare sign-in: direct use on this device and relay allowed.
- The Wiki documents it. It works the same on Root, Shizuku and Standard.

## Phases

- **R0:** tests that seat handover, mirroring and assignment skip routed seats. Also mark `AGENTS_SEATS_PLAN.md` as superseded.
- **R1:** the generic route loop, the `exec` provider and the grant, tested against a fake helper.
- **R2:**
  - the `ch` adapter on dubai;
  - the `for_public_ip` change on sin;
  - the keys moved into the Hub;
  - a shadow run on dubai that reports what it would decide, without holding `main`.
- **R3:** cutover on the ProBook. Rollback means re-enabling the unit.
- **R4:** Codex (`chatgpt_base_url`) and Qwen (`OPENAI_BASE_URL`) through the same loop, which needs checking. Antigravity has no base URL and keeps seat assignment.

## Tests

- Go tests with an `httptest` upstream and a fake helper:
  - streaming and rate-limit headers;
  - the client bearer never forwarded, the path allowlist;
  - two devices racing for one direct lease;
  - the spare returning: drain, check-in, and a stale revision refused;
  - shared access on the same IP ending 15 minutes before the token expires;
  - quiet hours;
  - Server Agents refused;
  - the grant cannot open a terminal;
  - the `ch` coexistence guard.
- Waydroid with three instances (fake spare, dubai-like Hub, client): LAN and relay routes, and the takeover and drain without a chat restart.
- Real devices:
  - a POCO chat through the spare on LAN;
  - shared access in the office;
  - direct use while the spare is off;
  - the spare's VS Code never shows "not logged in";
  - dubai never calls the provider.

## Still open

- Through the proxy, features that need the OAuth login itself (claude.ai connectors, `/usage` inside the CLI) do not work, the same as `ch day` today.
