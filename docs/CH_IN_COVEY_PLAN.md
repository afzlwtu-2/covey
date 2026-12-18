# Plan: the `ch` spare-laptop sign-in for every Covey device (draft, 2026-12-18)

Status: planned, nothing built. Supersedes the "`ch` bridge migration" section of `docs/AGENTS_SEATS_PLAN.md` once the owner answers the questions at the end.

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

## Target: a "routed seat"

Every device runs `ch`'s loopback proxy idea inside Covey. Chats and terminals on the spare's profile talk to a Covey loopback route and never hold the token. Covey chooses the route for each request, so a takeover never restarts a chat.

1. **Spare online:** proxy through the spare.
   - The request goes over Covey's peer proxy, which tries direct LAN, then Tailscale or WireGuard, then the relay, and moves back to direct when it can.
   - It is a new `netgw` feature, `model-route`, so the per-device rules and traffic counts apply.
   - "Booking" is a 35 s renewable route lease on the spare. The spare's own VS Code is never blocked.
2. **Spare offline:** one device takes an exclusive direct lease from the coordinator, unseals the snapshot and adds the token itself. Server Agents (dubai, sin) are always refused.
3. **Neither:** wait up to about 5 minutes, then fail with a plain message.

Spare side (`route_spare.go`):
- It forwards only the allowed paths, replacing the client bearer with the seat token.
- It refreshes the token under a lock and reports usage limits.
- It passes the `anthropic-ratelimit-*` headers through, so Covey's limits still work.
- It adopts `ch`'s profile folder in place.

Coordinator (`route_lease.go`, in the custody-only seat Hub): `ch`'s mailbox, generalised to N devices.
- It keeps a revision, a digest and a fenced lease.
- It grants a direct lease only after the spare has been silent for its grace period, and to one device at a time.
- When the spare returns, the holder's next renewal is refused. The holder then:
  1. stops adding the token 7 s before its lease expires;
  2. checks in its copy;
  3. releases the lease.
- The snapshot is sealed to each eligible device's key. The Hub stores only ciphertext and never calls the provider.
- Seat handover, mirroring and assignment skip routed seats.

Access: a new narrow per-device grant, "Agent sign-in route". It opens only the route paths, never Terminal and commands.

Scripts: `covey claude-route run|vscode|status`, registered as a login command in `logins.go`. At cutover, the fish `claude` function and `ch-vscode` point to it.

## Agents tab (every device)

- One card, "Claude · spare", shows the shared limits ("read 4 min ago by spare").
- Its seat chip is the status: "via spare", "direct here", "direct on POCO" or "waiting · spare off".
- The card has no "Own here" and no "+ Seat". The seat sheet shows the route (for example "LAN · 42 ms").
- Advanced choices go under Agent settings → Spare sign-in: priority hours, direct use on this device, and relay allowed.
- Document the route in the in-app Wiki. It works the same on Root, Shizuku and Standard.

## Phases

- **R0:** correct `AGENTS_SEATS_PLAN.md`, then add tests that seat handover skips `ch` folders.
- **R1:** every device reaches the sign-in through the ProBook, with no change on the spare.
  - The ProBook's agent runs `ch vscode -- covey-core claude-route upstream`, so `ch` keeps its leases and refreshes. Covey never reads `ch`'s keys.
  - Other devices forward to the ProBook over the peer proxy.
  - Needs the owner's OK to run `ch` from a daemon.
- **R2:** Covey on the spare, plus the coordinator.
  - Install a headless `covey-core` agent over SSH port 52333 and pair it with the narrow grant.
  - Add the sealed snapshot and exclude routed seats in `seat_hub.go`, `seat_assignment.go`, `seat_chats.go` and `hub_custody.go`.
- **R3:** cutover.
  - Disable the `ch` units, keeping their configuration, and point the wrappers to Covey.
  - Keep `ch` as rollback for one release, with a guard so Covey and the Singapore mailbox never coordinate at the same time.
- **R4:** other agents. Codex (`chatgpt_base_url`) and Qwen (`OPENAI_BASE_URL`) may use the same proxy, which needs checking. Antigravity has no base-URL override, so it keeps seat assignment.

Tests:
- Go tests with an `httptest` upstream and fake `claude` scripts. They cover:
  - streaming and rate-limit headers;
  - the client bearer never forwarded, the path allowlist and size limits;
  - two clients racing for one direct lease;
  - the spare returning: drain, check-in, and a stale revision refused;
  - a holder that crashes after a refresh;
  - Server Agents refused;
  - the route grant cannot open a terminal;
  - an open chat does not block the spare;
  - metered and relay rules;
  - the `ch` coexistence guard.
- Waydroid with three instances: spare, Hub and client. Check direct LAN and the relay, the spare's `eth0` going down (the client takes the direct lease) and coming back (the client drains without restarting its chat), and screenshot the card in portrait.
- Real devices:
  - a POCO chat runs through the spare on LAN;
  - with the spare closed, the POCO takes the direct lease and the Vivo waits;
  - when the spare reopens, the chat continues through it;
  - the spare's VS Code never shows "not logged in";
  - dubai never calls the provider.

## Questions for the owner

1. May Covey be installed on the spare (a friend's laptop), with a grant limited to the route? Until then, only R1 is possible.
2. While the spare is off, may the device holding the direct lease refresh the token? The alternative is to use the access token until it expires, which is safer against two devices signing each other out.
3. Direct use from a different public IP (a phone on mobile data): allow it, limit it to the spare's network, or allow it only on chosen devices?
4. Where should the coordinator run: the custody-only Hub (dubai), which only ever holds sealed copies, or `sin` once it is paired?
5. Keep the ProBook's 13:00–04:30 UTC priority?
6. If the spare starts without reaching the Hub, should it wait or use its own copy?
7. Through the proxy, features that need the OAuth login itself (claude.ai connectors, `/usage` inside the CLI) do not work, the same as `ch day` today.
