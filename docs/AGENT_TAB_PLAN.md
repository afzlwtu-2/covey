# Agent tab: feasibility, architecture and milestones

Status: **§0 approved and built (2026-12-02T08:49:51Z); see docs/IMPLEMENTATION_STATUS.md**, written 2026-12-02T07:35:07Z. Nothing here is built. The file paths below are the plan, not existing code.

Scope: a native "Agents" destination in the Covey app. It shows status and quota for `claude` (Claude Code), `codex` (Codex CLI), `agy` (Antigravity CLI) and `qwen` (Qwen Code, added after the original request) on the local Covey Termux and on paired devices. It lists live and resumable sessions, launches new sessions, and runs a mobile-first session screen.

Precedence: the user's request supersedes v4 §"Do not build in MVP" (no agent manager, no Agents tab) and §10A. The line in `docs/ARCHITECTURE.md` saying "No shell execution endpoint" is already out of date (`POST /v1/ssh`, `/v1/desktop`). If the plan is approved, record the decision in `DECISSIONS.md`.

---

## 0. Revised direction (2026-12-02T07:50Z, after the user's review)

The user wants the agents inside a **Covey tab**, not another app, and does not want Covey to
chase three CLIs' changing JSON. Revised plan: **T3 Code is the agent daemon; Covey provides
the UI and the transport.** Sections 1–6 below remain as background; where they conflict with
this section, this section wins (the own `internal/agents` daemon and per-CLI drivers are dropped).

Why it holds up (checked 2026-12-02 on GitHub):
- T3 Code's server (`t3 serve`, Node ≥ 22.16, `node-pty`, MIT) already drives Claude Code, Codex,
  Antigravity and any ACP agent, ships several nightlies a day and absorbs CLI changes for us.
  It has its own usage-limit contracts (`providerUsageLimits`), so the quota card comes from it.
- Its client–server wire protocol is **explicitly versioned**: `ORCHESTRATION_PROTOCOL_VERSION = 2`
  (`packages/contracts/src/environment.ts`), exact-match check plus capability flags
  (`packages/client-runtime/src/connection/compatibility.ts`). It has been bumped once. The
  schemas themselves change constantly (93 commits to `packages/contracts` in 7 days), mostly
  additively, so a Covey client must decode tolerantly and pin the protocol version, the same
  deal T3's own Android app has.

Shape:
- **Hosts.** `t3 serve` bound to loopback on every laptop (official support) and, if it runs, in
  Covey's Termux on the phone (Node + `node-pty` under bionic: **unverified**, first spike).
  Covey's SSH setup can install it as an option, next to the relay and tag choices.
- **Transport.** No T3 Connect and no public listener. A new mTLS agent endpoint (`/v1/t3`,
  `Upgrade`) forwards to the host's loopback T3 port, so it rides direct, Tailscale, WireGuard and
  covey-relay routes with Covey's pairing, ACL (new `agents` grant) and revocation. T3's own pairing
  token is created on the host (`t3 pair`) and kept in Covey's private storage.
- **UI.** A native Flutter "Agents" tab implementing T3's client protocol (WebSocket RPC, protocol
  v2) with tolerant decoding: unknown fields ignored, unknown events shown as a generic card, a
  newer protocol shows "update Covey" and offers the fallback below. No T3 name or logo in Covey's
  UI (T3 trademark policy); MIT attribution for any ported code.
- **Fallback, also the first milestone.** Show the host's own T3 web UI (served by the same
  server, so always version-matched) in a WebView inside the Covey tab through the same tunnel.

Milestones (replacing §6):
1. **Spike** (days): forward `/v1/t3` over Covey routes including the relay; T3 web UI in a Covey
   WebView on Waydroid; test `t3 serve` in Covey's Termux on Waydroid and on the phone.
2. **Native tab**: device switcher, status and quota card, thread list with resume, new-session
   launcher (device, agent, folder, model, effort), session screen (streaming markdown, tool cards,
   diffs, approve/reject), notifications for pending approvals.
3. **Install and policy**: optional T3 install in SSH setup and Termux, `agents` grant per device,
   Wiki section for all three privilege tiers.

Not chosen: **Open WebUI + open-terminal.** open-terminal (open-webui/open-terminal, Python, MIT) is
a REST "computer for your AI agents" that Open WebUI's chat models use to run commands and files.
It is a chat UI for API models with tools, not a controller for Claude Code/Codex/Antigravity
subscription sessions, so it has no session resume or 5h/weekly quotas, and it overlaps Covey's own
remote files, terminal and desktop. It could be a later, separate integration.

## 1. Verdict

**Build it, but only as a thin structured bridge on top of tmux.** Do not replace the terminal, and do not adopt T3 Code as Covey's engine.

- **Worth it for multi-device and away-from-keyboard use.** You can watch and steer laptop agents from the phone over direct, Tailscale, WireGuard or covey-relay paths. You can approve or reject tool calls with one tap, read diffs and tool calls as cards instead of 80-column TUI reflow, see quota for all agents in one place, and resume with the native ID so no cached context is lost. A phone keyboard on a TUI does none of this well.
- **Not worth it for keyboard-first work on one device.** The existing Termux tab (xterm, tmux `main` session, SSH windows) already covers that, and it always sees each CLI's newest features first. The Agent tab must never block the "Open in terminal" escape hatch.
- **The largest risk is the Android local runtime, not the UI.** Covey's Termux is an app-private bionic prefix (`files/terminal/files/usr`, app UID). Whether current `claude` (native Bun build), `agy` (glibc/musl Linux builds) and upstream `codex` (static musl; DNS through `/etc/resolv.conf`, which Android lacks) run there is **unverified** (§7). If they don't, local Android agents will lag behind, while the remote path (phone → laptop) still delivers most of the value. M1 therefore ends in a hard runtime gate on the phone.
- **What tmux already gives, and what it doesn't.** tmux already gives process survival when the Activity dies, the task is removed or the network drops (verified on Waydroid, `IMPLEMENTATION_STATUS.md` 2026-11-30), reattach from any terminal, and a human view. It does not give structured events, permission prompts as data, native resume IDs, quota, or cheap mobile rendering. Screen-scraping TUIs for these is fragile and token-blind. The bridge adds exactly the missing parts and runs *inside* tmux to keep its strengths.

## 2. Constraints

### Android
- **Process lifetime.** Agent processes are children of the app-private tmux server (app UID). They survive while `TerminalService` (FGS `specialUse`, already declared) or `BackgroundService` keeps the process group out of the cached state. `TerminalService` already polls `terminal-workspace running`, so agent windows in the same tmux server keep it alive with no change. Android 15's `dataSync` 6 h cap rules out `dataSync` for agents. Stay on `specialUse`.
- **CPU and network when the screen is off.** A foreground service does not stop CPU suspend. Long turns with the screen off need a **partial wake lock held only while a turn is running**, released at turn end, on cancel or after a cap (default 30 min). This conflicts with the current "no wake lock" line in `ARCHITECTURE.md` and needs a recorded decision plus `android.permission.WAKE_LOCK`. Network access in Doze for an FGS process and HyperOS background killing on the POCO X6 Pro are **unverified** and must be measured on the device.
- **Battery exemption by tier.** Standard: ask through the already-declared `REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`. Shizuku: `cmd deviceidle whitelist +com.afzaltahir.covey` through the shell UID (reversible; verify the shell UID has `DEVICE_POWER`). Root: same command, plus the existing `DetachedTerminal` su-relaunch in the *app's own UID, groups and SELinux label*, so the session supervisor survives app process death. **Agents are never run as root.** No system or partition changes (AGENTS.md).
- **Sandbox and UID separation.** Agents and their credentials (`~/.claude`, `~/.codex`, `~/.gemini`, `~/.qwen`) live in Covey's app-private `$HOME` and are invisible to other apps, including the standalone Termux app (different UID). Covey must not read or copy another app's credentials. Each device logs in to each CLI on that device (CLI login flows run in a terminal tab).
- **All three tiers get the same feature set.** The bridge runs entirely as the app UID, so Root and Shizuku only add longevity (battery exemption, supervisor survival). The Wiki must say so (AGENTS.md duty).

### Linux and macOS peers
- Uses tmux on the existing `-L devicebridge` socket (`tmuxRemoteWindow` pattern) when present. Without tmux it falls back to a `setsid` shim; with systemd it falls back to `systemd-run --user --scope`. The agent runs as the unprivileged service account (the agent SSH path already refuses to run as root, see `agentSSHEnabled`). macOS is untested by Covey today; treat it as unverified.

### Security
- A session is remote code execution. Add a new per-peer grant `agents` (`none` default, `view`, `operate`, `approve`), separate from agent-SSH. Re-check it every second on hijacked streams, exactly like `internal/server/ssh.go`. Guests and relay-`limited` peers other than the owner never get `operate`. Audit start, prompt, approve and stop (without prompt text by default).
- Never auto-approve on behalf of the user. Expose only the permission modes the CLI enforces natively; T3 Code's rule, which we adopt, is "never emulate missing permission modes".
- Quota sources that read OAuth tokens (Claude `/api/oauth/usage`) are opt-in only (§5).

## 3. T3 Code vs other orchestrators vs our own daemon

Surveyed 2026-12-02 (GitHub API):

| Project | Stars | License | Stack | Agents | Fit for Covey |
| --- | --- | --- | --- | --- | --- |
| **pingdotgg/t3code** | 86.6k | MIT (code only; name and logos trademarked) | Node + Effect server, SQLite event-sourced, WebSocket RPC, React/RN clients | Claude, Codex, Antigravity, Cursor, OpenCode, Kiro, Pi, any ACP (so Qwen via `qwen --acp`) | Best-in-class reference; wrong runtime for the phone and duplicates our auth and relay |
| iOfficeAI/AionUi | 34.6k | Apache-2.0 | Electron/TS | Claude, Codex, Qwen, Gemini, ACP | Desktop-first |
| BloopAI/vibe-kanban | 28.9k | Apache-2.0 | Rust | Claude, Codex, others | Kanban/worktree task focus |
| slopus/happy | 24.9k | MIT | TS + own E2E relay; mobile apps | Claude, Codex, Antigravity, ACP | Mobile control, but its own relay and accounts |
| winfunc/opcode, siteboon/claudecodeui | 22.5k / 14.9k | AGPL-3.0 | TS | Claude-centric | License and scope mismatch |
| agentclientprotocol/claude-agent-acp, codex-acp | 2.8k / 0.6k | Apache-2.0 | TS (Node) | ACP adapters | Optional ACP shims, need Node |

**Recommendation: our own small Go daemon (`internal/agents`), with T3 Code as the design reference and an optional interop add-on.**
- T3 Code is the most popular and best-engineered choice (provider capability model, replay-fixture testing, honest permissions, usage-limit classification). Read and port its rules with MIT attribution where code is copied.
- Reasons not to embed it: (1) a Node + Effect + native SQLite server inside a bionic app-private prefix is unproven and heavy (its managed Antigravity runtime alone needs 1.25 GiB and lists no Android target); (2) its clients are React Native/web, so Covey's Flutter UI would need a client for fast-moving internal Effect Schema contracts (16k commits, no stability promise); (3) it has its own pairing tokens, scopes and "T3 Connect" relay, which duplicate Covey's mTLS identity, ACL and covey-relay; (4) the Covey stack is Go + Flutter + Kotlin, and one more runtime costs every release.
- Optional **M4 interop** (not required): on Linux peers that already run `t3 serve`, forward its localhost port through a Covey mTLS stream, so the official T3 Android app reaches the laptop through Covey routes and the relay with nothing exposed publicly. That is cheap and keeps the user free to choose T3 Code.

**Protocol choice inside the daemon: native drivers for first-party protocols, generic ACP for the rest** (the same split T3 Code uses):

| Agent | Driver | Verified locally (`--help` / schema, this laptop) |
| --- | --- | --- |
| claude 2.1.334 | `claude -p --input-format stream-json --output-format stream-json --include-partial-messages --permission-prompts host --session-id <uuid>` (new) or `--resume <id>`; control protocol `control_request{subtype:"can_use_tool"}` for approvals | flags verified; `can_use_tool` and `rate_limit_event` strings present in the binary |
| codex 0.172.0 | `codex app-server --listen unix://PATH` (JSON-RPC): `thread/start`, `thread/resume` (rejoins a *running* thread), `turn/start`, `turn/steer`, `turn/interrupt`; server requests `item/commandExecution/requestApproval`, `item/fileChange/requestApproval`; `account/rateLimits/read` and `account/rateLimits/updated` | full schema generated (`codex app-server generate-json-schema`), 110 client methods, 87 notifications, 10 server requests |
| agy 1.5.21 | `agy acp` (ACP stdio, `--process-per-session` available); resume via ACP `session/resume`/`session/load` if advertised, otherwise `--conversation <id>` | subcommand and flags verified; advertised ACP capabilities **unverified** |
| qwen | `qwen --acp`; also `--input-format/--output-format stream-json`, `--resume <id>` | flags verified |

ACP (agentclientprotocol.com) has stable `session/list` (stabilized 2026-03-09) and `session/resume` (2026-04-22, reconnect without replaying history). We use whichever the agent advertises at `initialize` and never assume one it doesn't advertise. Claude and Codex could also go through the ACP adapters, but those need Node on the phone and drop the native quota and resume data, so we don't.

## 4. Architecture

```
 Flutter Agents tab (one UI)                      device switcher: This phone | Laptop | ...
   AgentsClient ── JSON-RPC "covey-agents/1" ──┐  (all calls carry device=<peer|local>)
                                               │
 Android: Kotlin AgentBridge (LocalSocket,     │  Linux app: dart:io Unix socket
   SO_PEERCRED uid check, background thread,   │
   per-session binary EventChannel)            │
                                               ▼
 ┌──────────── covey-core agent (local daemon, already long-lived) ────────────┐
 │ internal/agents.Manager    sessions, journals, quota cache, probes          │
 │   ├─ local sessions ──► shim sockets  STATE/agents/s/<id>.sock              │
 │   └─ remote device  ──► dialAgentStream (direct → tailnet/WG → relay race)  │
 │                          POST /v1/agents  Upgrade: devicebridge-agents      │
 └─────────────────────────────────────────────────────────────────────────────┘
          │ (same code on the remote end: internal/server/agents.go → Manager)
          ▼
 tmux server (-L devicebridge on Linux; app-private socket on Android)
   session "agents": one window per Covey session
     window = covey-core agents shim --id S -- <cli in structured mode>
              ├─ owns CLI stdin/stdout pipes (or codex unix socket)
              ├─ normalizes events → journal STATE/agents/s/<id>.jsonl (seq, ring cap 8 MiB)
              ├─ serves <id>.sock (attach since=seq, prompt, approve, interrupt)
              └─ prints a readable transcript to its tty → visible via `tmux attach`
```

Why the shim lives in tmux: the tmux server already survives APK updates, Activity death and agent daemon restarts. A `covey-core agent` restart or update therefore never kills a running turn; the daemon re-discovers shims from `STATE/agents/s/*.sock`, using the `ServeDetachedTerminal` socket, flock and replay pattern from `internal/bootstrap/detached_terminal.go`. The user can still look at any session in the Termux tab.

**Foreign sessions.** Agents the user started by hand in tmux are discovered read-only (`tmux list-panes -a -F '#{pane_pid} #{pane_current_path}'` plus `/proc/<pid>/cmdline`, together with `claude agents --json`, `codex resume` metadata in `~/.codex/sessions`, and `agy conversations list`). They show as "Terminal session" with two actions: **Open in terminal** (attach the existing xterm tab to that pane) and **Continue here**, which is offered only after that process exits and resumes by native ID, so two writers never share one conversation.

### Prompt caches and state across backgrounding and drops
- Prompt/KV caches are provider-side. They hit when the next request repeats the same prefix within the TTL (about 5 min on the API; about 1 h on Claude subscriptions according to T3 Code docs, **unverified**). The bridge keeps them warm by keeping **one long-lived CLI process per session** (stream-json input / app-server thread / ACP session) across app backgrounding. Navigating away, losing the network or killing the Activity only detaches a *client*; the CLI never restarts.
- After a CLI or device restart, resume with the native ID and the **same model, flags, tools and MCP set**, so the prefix stays identical. Verify cache reuse from `cache_read_input_tokens` (Claude `result.usage`) and `cachedInputTokens` (Codex `thread/tokenUsage/updated`). Never "resume" by re-sending a transcript.
- On reconnect the client sends `session.attach{sinceSeq}`. The journal replays the gap, then the stream continues live. Pending approvals live in the journal until answered or cancelled. When no client is attached, the local daemon posts an Android notification ("claude on Laptop wants to run `go test ./...`") whose tap opens the prompt.

### Contract `covey-agents/1` (newline-delimited JSON-RPC 2.0)

Requests (client → daemon). Every request carries `device` (`"local"` or a 64-hex peer ID), and the daemon routes it:

| Method | Params → result |
| --- | --- |
| `agents.probe` | → `[{agent, installed, version, path, auth:"ok/needs-login/unknown", running:[sessionIds], protocols}]` (passive: `--version`, file checks; never opens a session) |
| `agents.quota` | `{agent?}` → `[{agent, windows:{"5h"/"weekly"/"monthly":{usedPercent, resetsAt}}, source, observedAt, confidence:"live/cached/estimated", tokens:{today, session}}]` |
| `agents.models` | `{agent}` → models and effort levels (codex `model/list`, agy `models`, claude/qwen static plus `--model`) |
| `dirs.list` | `{path}` → child directories only (for the cwd picker; confined to `$HOME`, plus exported roots when granted) |
| `session.list` | `{includeHistory}` → `[{id, agent, cwd, title, state:"running/waiting-approval/idle/exited", nativeId, startedAt, lastEventAt, host:"covey/terminal"}]` |
| `session.start` | `{agent, cwd, model, effort, permissionMode, prompt?}` → `{id, nativeId}` |
| `session.resume` | `{agent, nativeId, cwd}` → `{id}` (re-attaches if running, otherwise relaunches with the resume flag) |
| `session.attach` | `{id, sinceSeq}` → stream of `event` notifications on this connection |
| `session.prompt` / `session.steer` | `{id, text, attachments?}` |
| `session.approve` | `{id, requestId, decision:"allow/allow-session/deny", note?}` (native option IDs passed through unchanged) |
| `session.interrupt` / `session.stop` | `{id}` (interrupt only after the native turn-started signal) |
| `session.openTerminal` | `{id}` → tmux target for the xterm tab |

Events (`{"method":"event","params":{id, seq, ts, type, ...}}`), normalized from all drivers:
`turn.started` · `message.delta{text}` · `message.done{markdown}` · `reasoning.delta` · `tool.started{toolId, kind:"shell/edit/read/search/mcp/web", title, input}` · `tool.output{toolId, chunk}` · `tool.done{toolId, status, diff?}` · `diff.updated{unifiedDiff}` · `plan.updated{items}` · `approval.requested{requestId, toolId, summary, options[]}` · `approval.resolved` · `usage{input, cachedInput, output}` · `quota{windows}` · `turn.done{stopReason}` · `error{class:"usage_limit/auth/crash", resetsAt?}` · `session.exited{code}`.

Transport rules, which fix the terminal-path problem noted earlier:
- Remote: `POST /v1/agents` with `Upgrade: devicebridge-agents`, mTLS with the same peer checks as `/v1/ssh`, `Cache-Control: no-store`, and a 1 s revocation watcher. It rides every existing provider automatically, because `dialAgentStream` already races direct, tailnet and WireGuard against covey-relay (`docs/RELAY.md`). One stream per device, multiplexing all subscribed sessions.
- The daemon coalesces `*.delta` events into 50 ms batches and sends only events for sessions the client subscribed to. Kotlin reads on a background thread and forwards **raw UTF-8 bytes** (`ByteArray`) on a per-session sink, with no `JSONObject` re-serialization and no base64. Dart decodes each frame once; large `tool.done`/`diff` payloads are decoded with `compute()`/an isolate.

## 5. Quota and status data sources

| Agent | Primary (live) | Secondary | Fallback | Verified? |
| --- | --- | --- | --- | --- |
| codex | app-server `account/rateLimits/read` → `rateLimitsByLimitId.codex.primary/secondary{usedPercent, windowDurationMins (300/10080), resetsAt}`, `ordinaryUsageAllowed`, `rateLimitReachedType`; push via `account/rateLimits/updated` | rollout JSONL `~/.codex/sessions/**/*.jsonl` `event_msg/token_count.rate_limits.primary/secondary{used_percent, window_minutes, resets_at}` | `account/usage/read` daily tokens; `thread/tokenUsage/updated` | **Yes**: schema generated locally; `agentsmcp` reads both in production |
| claude | stream-json `{"type":"rate_limit_event","rate_limit_info":{…}}` emitted during turns (from the `anthropic-ratelimit-unified-5h/7d-*` headers) | statusLine JSON `rate_limits.five_hour/seven_day{used_percentage, resets_at}` (TUI sessions only) | local tokens from `result.usage` and `~/.claude/projects/**.jsonl`; opt-in `GET api.anthropic.com/api/oauth/usage` with the OAuth token (undocumented; what `claude-handoff usage` does) | Partly: event name and header names found in the 2.1.334 binary; exact `rate_limit_info` fields **unverified**. The statusLine fields are verified (`agentsmcp` reads them live; this session shows weekly 6 %, reset 2026-12-09T05:00:00Z) |
| agy | statusline payload `quota{gemini-5h, gemini-weekly, 3p-5h, 3p-weekly, gemini-argon-wtu-weekly}{remaining_fraction, reset_time / reset_in_seconds}` (TUI statusline hook) | — | tokens from local conversation history (what T3 Code shows; it "does not read your Google account's Antigravity allowances") | Statusline buckets verified through `agentsmcp record_agy`; **ACP-mode quota unverified** |
| qwen | `qwencloud subscription tokenplan status --format json` → `monthlyCredits{usedPct, resetTime}` (if that CLI is installed) | user snapshot `~/.config/agentsmcp/qwencloud-quota.json` | tokens from stream-json/ACP usage | Verified only as `agentsmcp` code on this laptop; not on the phone |

On a peer where `~/.local/bin/agentsmcp` exists (this laptop), the daemon may run `agentsmcp status` (JSON, read-only) as an extra source labelled with its own `source`/`observed_at`. The card always shows source and age, shows "unknown" instead of guessing, and never infers recovery from a reset time (Codex schema rule).

## 6. Milestones

Test rules for every milestone: focused tests per change, `scripts/check.sh` once at each milestone gate, Flutter via MCP debug launch (`--verbose`, no `flutter build apk`/`adb install`), Waydroid through `waydroid_claim`, physical phone as a separate evidence level. CLI behaviour is tested with **recorded replay fixtures** (one real session per agent, scrubbed) plus fake-CLI binaries for failure paths. No test spends quota after the fixtures are recorded.

### M1: daemon, drivers, local Termux (CLI-only, no UI)
Create:
- `internal/agents/protocol.go`: method and event types, version `covey-agents/1`, size limits
- `internal/agents/manager.go`: registry, routing (`device` param), subscriptions, coalescing
- `internal/agents/journal.go`: seq'd JSONL ring, crash-safe append, replay `sinceSeq`
- `internal/agents/shim.go`: per-session supervisor (socket, flock, peer-UID check, transcript tty), modelled on `internal/bootstrap/detached_terminal.go`
- `internal/agents/host_tmux.go` and `host_setsid.go`: start a shim in the tmux `agents` session; foreign-pane discovery
- `internal/agents/driver.go`, `driver_claude.go`, `driver_codex.go`, `driver_acp.go` (agy, qwen, any ACP)
- `internal/agents/quota.go`, `probe.go`, `dirs.go`
- `internal/agents/testdata/{claude,codex,agy,qwen}/*.jsonl` replay fixtures; `internal/agents/fakecli/` test binary
- `cmd/covey-core/agents.go`: `covey-core agents probe|quota|ls|start|attach|prompt|approve|stop|shim` (JSON output) and the local control socket `STATE/agents/control.sock`

Modify:
- `cmd/covey-core/main.go`: dispatch `agents`
- `cmd/covey-core/agent_main.go`: start `agents.Manager` in the agent process
- `internal/bootstrap/local_terminal.go`: extract the env builder from `PrepareLocalTerminalEnvironment` into a reusable `TermuxEnv(stateDir)` (no behaviour change)
- `internal/bootstrap/local_terminal.go` `ManageAndroidTerminalWorkspace`: keep `stop` from killing live agent turns without a confirmation flag

Tests: journal replay and truncation; shim survives a daemon restart (kill and re-discover); approval round trip per driver from fixtures; interrupt before turn-start is held; `usage_limit` classification; path confinement in `dirs.list` (`..`, symlinks); socket peer-UID rejection; `-race`.

Acceptance: on this laptop, `covey-core agents start --agent codex|claude|agy|qwen` runs a real one-prompt session in tmux, `kill` of the agent daemon does not end it, `attach --since` replays, `approve` works, `quota` shows live Codex and Claude windows. **Phone gate:** on the physical phone's Covey Termux, record for each CLI whether it installs and runs (`--version`, a login, one prompt, DNS). Record the results in `IMPLEMENTATION_STATUS.md` before M2 decides which agents to enable locally.

### M2: Flutter Agents tab and Android bridge
Create:
- `app/lib/core/agents_client.dart`: JSON-RPC client, reconnect with `sinceSeq`, per-session streams
- `app/lib/features/agents/agents_tab.dart`: quota card, device switcher, sessions list, FAB launcher
- `app/lib/features/agents/quota_card.dart`, `sessions_list.dart`, `launcher_sheet.dart` (agent, device, cwd picker via `dirs.list`, model, effort, permission mode)
- `app/lib/features/agents/session_screen.dart`: prompt bar (voice reuses `terminal_voice.dart`), streaming markdown, steer and interrupt, "Open in terminal"
- `app/lib/features/agents/tool_call_card.dart`, `diff_view.dart` (unified diff, syntax-highlighted), `approval_sheet.dart`
- `app/lib/features/agents/agent_animations.dart`: per-agent running indicators (pure Flutter `CustomPainter`/implicit animations; no Lottie/Rive dependency)
- `app/android/app/src/main/kotlin/com/afzaltahir/covey/AgentBridge.kt`: LocalSocket with UID check, background reader, binary sink, turn wake lock, approval notifications
- `app/test/agents_*_test.dart`: widget tests against a fake `AgentsClient`, plus replay of the fixtures

Modify:
- `app/lib/main.dart`: 4th destination "Agents" in `NavigationBar` and `_navigationRail`; `_selectTab` names and `clamp(0, 3)`
- `app/lib/features/registry.dart`: register the agents feature
- `app/lib/features/wiki_screen.dart`: Agents section on what Root and Shizuku add (longevity only), Standard parity and limits
- `app/lib/features/settings_screen.dart`: Agents settings (turn wake lock, approval notifications, opt-in Claude OAuth usage)
- `app/android/app/src/main/kotlin/com/afzaltahir/covey/MainActivity.kt`: channels `dev.devicebridge/agents` and the method channel entries
- `app/android/app/src/main/kotlin/com/afzaltahir/covey/AndroidAgent.kt` (`keepAlive("agents")`) and `TerminalService.kt` (notification text when agents are running)
- `app/android/app/src/main/AndroidManifest.xml`: `WAKE_LOCK` (only if the wake lock decision is approved)
- `app/pubspec.yaml`: a markdown renderer and a highlighter. **Gate:** neither is in the offline pub cache (checked); it needs a one-time online fetch and a license review.

Tests and acceptance: Waydroid (Standard) start, background, kill the Activity, swipe from Recents, reopen, with the same session still running and the gap replayed; an approval from the notification; a frame-rate check while a delta stream runs. Then the physical phone in Standard, Shizuku and Root: screen-off 20 min turn with and without the wake lock; HyperOS kill behaviour; battery delta recorded.

### M3: multi-device routing over paired transports
Create:
- `internal/server/agents.go`: `POST /v1/agents` upgrade handler with grant checks and a revocation watcher (pattern from `internal/server/ssh.go`)
- `internal/storage/agents_access.go`: `AgentsAccess(peer)`/`SetAgentsAccess` (`none/view/operate/approve`), schema migration
- `internal/agents/remote.go`: manager-to-manager stream, multiplexing, reconnect with `sinceSeq`

Modify:
- `internal/client/ssh.go`: `DialAgents` via `dialUpgrade("/v1/agents", "devicebridge-agents")`
- `cmd/covey-core/agent_ssh.go`: expose `dialAgentStream` to the manager (or move it to `internal/client`)
- `internal/server/server.go`: route the upgrade outside the request slots, like `/v1/ssh`
- `app/lib/features/acl_screen.dart`: Agents grant per peer; `/v1/device` advertises `agents-v1` with the installed-agent summary
- SSH bootstrap (`internal/bootstrap/ssh_tab.go` flow): optionally check that tmux is present on Linux peers

Tests: revocation ends a live stream within 1 s; `view` cannot prompt or approve; a relay-`limited` non-owner is refused; a forced network drop mid-turn followed by reconnect over a different transport loses no events; Go integration over the real relay binary (existing harness).

Acceptance: phone → laptop over LAN, Tailscale and covey-relay (mobile data): start a Codex session on the laptop, lock the phone, approve from the notification, switch networks, reattach with no restart, and see an unchanged native thread ID and cached-input tokens > 0 on the follow-up turn.

### M4 (optional): T3 Code interop
`covey-core forward t3` on Linux peers with `t3` installed: a localhost-only port forward over an mTLS stream, so T3's own apps can use Covey routes. No T3 code is vendored.

## 7. Could not verify (as of 2026-12-02T07:35:07Z)
- Whether the claude, agy and upstream codex binaries run in Covey's bionic Termux prefix (community `codex-termux` forks and `termux-packages` issue #27014 suggest codex needs patches); the phone is not paired or reachable this session.
- The exact fields of Claude's `rate_limit_event.rate_limit_info`; agy's ACP capabilities (`loadSession`, `session/resume`, quota in `_meta`); qwen's ACP resume behaviour.
- The Claude subscription cache TTL (1 h per T3 Code docs); Doze network behaviour for FGS processes and HyperOS killing on the POCO X6 Pro; the Shizuku shell UID's `deviceidle` permission.
- T3 Code's internals beyond its docs (`docs/internals/01_architecture.md`, `03_providers.md`, user provider docs); no code was run.

Sources: [t3code](https://github.com/pingdotgg/t3code) (README, `AGENTS.md`, `docs/internals/*`, `docs/user/providers-*.md`); [ACP overview](https://agentclientprotocol.com/protocol/overview); [ACP session/resume stabilized](https://agentclientprotocol.com/announcements/session-resume-stabilized); [ACP session/list stabilized](https://agentclientprotocol.com/announcements/session-list-stabilized); [ACP v2 migration](https://agentclientprotocol.com/protocol/v2/migration); [codex-acp moved](https://github.com/agentclientprotocol/codex-acp); [happy](https://github.com/slopus/happy); [termux-packages #27014](https://github.com/termux/termux-packages/issues/27014); local `--help` output of claude 2.1.334, codex-cli 0.172.0, agy 1.5.21 and qwen; `codex app-server generate-json-schema` (written to /tmp); `~/.local/bin/agentsmcp` and `~/.local/bin/claude-handoff` source.
