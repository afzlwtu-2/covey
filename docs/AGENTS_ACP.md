# Covey agent host (ACP)

`covey-core` hosts coding agents itself on every device, the phone included, using the
**Agent Client Protocol** (ACP, agentclientprotocol.com): JSON-RPC 2.0 over the agent's
stdin/stdout, versioned, with capabilities negotiated at `initialize`. The Agents tab uses it for
"This device" and for paired devices that share their agents. T3 Code remains an optional extra
backend on computers that run it; it is not needed.

## Agents

| Provider ID | Launch (ACP over stdio) | Phone (Covey Termux) |
| --- | --- | --- |
| `qwen` | `qwen --acp` | Node: expected to work |
| `gemini` | `gemini --experimental-acp` | Node: expected to work |
| `codex` | `codex-acp` (npm `@agentclientprotocol/codex-acp`, uses the `codex` binary) | static binary; works in Termux (user report) |
| `claude` | `claude-agent-acp` (npm `@agentclientprotocol/claude-agent-acp`) | native binary needs a musl loader: unverified |
| `agy` | `agy acp` | glibc binary: unlikely |

Detection: an agent is *installed* when its launch command resolves on the host's `PATH` (on
Android, the Covey Termux environment from `bootstrap.PrepareLocalTerminalEnvironment`) or in
Covey's tools prefix. Readiness (signed in) is learned from `initialize`/`authenticate` results
and errors.

## Setup (Manage agents)

Per device, `STATE/agents/settings.json` (0600): `enabled` (agents on this device; **off until
the user turns them on**) and `providers` (explicit switches; a provider without one is on when
installed). Creating a session needs both (`409 agents_off` / `provider_off`). Switching a
provider on that is not installed starts an install job; jobs run one at a time (20 min limit) and
only ever install into Covey-owned locations:

| Host | Plan |
| --- | --- |
| Android | Covey's Termux must exist (the app runs its terminal setup first). `apt-get update` + `apt-get install -y nodejs-lts` when Node is missing, plus Termux's native `codex` for Codex; then `npm install --prefix STATE/agents/tools <package>@latest`. Claude Code and Antigravity: not available. |
| Linux | Node.js ≥ 22 must already be installed (Covey never runs system package managers); then the same npm install into `STATE/agents/tools`. Antigravity: install it yourself. |

`STATE/agents/tools/node_modules/.bin` is appended to the agents' `PATH`. The ACP adapters use the
user's own `codex` (`CODEX_PATH`) and `claude` (`CLAUDE_CODE_EXECUTABLE`) when installed, so versions
and sign-ins match the terminal; with `claude` present the Claude adapter installs with
`--omit=optional` (no second ~200 MB Claude binary). Switching off never uninstalls.

**Launch command** (`settings.json` `launch: {id: command}`, claude and codex): when the terminal
runs the agent through a wrapper (a gateway, proxy or login helper that sets its own environment
per run), the same one-line command can replace the plain executable. Covey writes
`STATE/agents/launch/<id>` (0700, `#!/bin/sh` + `exec <command> "$@"`) and sets
`CLAUDE_CODE_EXECUTABLE` / `CODEX_PATH` to it. `GET setup` suggests one (`launchSuggestion`) from
`$SHELL` or the account's login shell: a fish function (`functions claude`) or a bash/zsh alias or
function (`type claude`) whose line passes its arguments on (`$argv`, `"$@"`); lines with `;|&<>`
are not suggested. Only the local app may set or read a suggestion (`403 launch_local_only` from a
paired device), because the command runs as this user for every session. No newlines, at most
1024 bytes; `""` removes it.

## Host behaviour

- One OS process per session, child of the long-running `covey-core agent` daemon (not of the
  app UI), so sessions survive app backgrounding and screen changes. The daemon is the ACP
  *client*: it answers `session/request_permission` by waiting for the user, and implements
  `fs/read_text_file` / `fs/write_text_file` only within the session's working directory (or
  advertises no fs capability) — never outside it.
- Every session keeps a normalized, append-only item journal (`STATE/agents/sessions/<id>/`) with
  a sequence number, so clients replay from `since` after reconnecting. Sessions that the agent can
  reload (`loadSession` capability) resume with `session/load` after a daemon restart; otherwise
  they show as ended (history kept).
- Permission modes: if the agent advertises session modes (`session/set_mode`), Covey maps the
  four UI modes to the closest advertised modes; otherwise only the agent's own permission prompts
  apply. Covey never auto-approves.
- Limits: at most 8 live sessions per device (an idle session keeps its process; the thread menu's
  End session frees it, and Permission mode changes it); prompts up to 256 KiB; journals capped at 32 MiB
  per session (oldest tool output trimmed first).

## API `covey-agents/1`

Served by the local agent daemon and reached only through Covey:
- local app: the loopback gateway, `GET/POST http://127.0.0.1:P/d/local/agents/v1/...`
  (header `X-Covey-Gateway`);
- paired device: the gateway forwards `/d/<peer>/agents/v1/...` to the peer's mTLS route
  `/v1/agents/...` (paired, `covey-core agents share on`, or Agents → Manage → Share with paired devices, which also switches the host on — off by default — and ACL resource
  `agents`; revocation ends open streams within seconds).

All bodies are JSON. Errors: `{"code": "...", "message": "..."}` with a 4xx/5xx status.

| Method & path | Body → result |
| --- | --- |
| `GET agents/v1/setup` | → `{"enabled","os","terminalReady","providers":[{"id","label","enabled","installed","installable","note"?,"job"?:{"state":"queued|running|done|failed","step","log","error"}}]}` |
| `PUT agents/v1/setup` | `{"enabled"?,"providers"?:{id:bool},"launch"?:{id:command}}` → setup (starts installs; `launch` local app only) |
| `POST agents/v1/setup/providers/{id}/install` | → setup (install, retry or update; `409 not_installable`) |
| `GET agents/v1/providers` | → `{"providers":[{"id","label","installed","enabled","ready","version","protocolVersion","modes":[{"id","label"}],"models":[{"id","label"}],"message"}]}` |
| `GET agents/v1/providers/{id}/external?cursor=` | → `{"supported","sessions":[{"providerId","sessionId","cwd","title"?,"updatedAt"?,"active"?}],"nextCursor"?}`: the agent's own sessions (ACP `session/list`, newest first) that no Covey thread continues; `active` = changed in the last 3 minutes. `supported:false` when the agent cannot list or load |
| `GET agents/v1/dirs?path=` | → `{"path","directories":[...]}` (child directories; default `$HOME`) |
| `GET agents/v1/sessions` | → `{"sessions":[Summary...]}` newest first |
| `POST agents/v1/sessions` | `{"providerId","cwd","prompt","model"?,"effort"?,"mode"?,"resume"?,"title"?}` → `{"id"}` (`mode` is one of `approval-required`, `auto-accept-edits`, `auto`, `full-access`; `resume` continues an external session with `session/load`, keeping the replayed history, and returns the existing thread if one already continues it; `prompt` may then be empty) |
| `POST agents/v1/sessions/{id}/prompt` | `{"text"}` → `{}` (queued if a turn is running) |
| `POST agents/v1/sessions/{id}/permission` | `{"requestId","optionId"}` → `{}` |
| `POST agents/v1/sessions/{id}/cancel` | → `{}` (ACP `session/cancel`) |
| `POST agents/v1/sessions/{id}/resume` | → `{}` (opens a resumable session without sending a prompt) |
| `POST agents/v1/sessions/{id}/selection` | `{"kind":"model","value":"<model-id>"}` → `{}` (use `kind: effort` for effort; choices come from the idle session) |
| `POST agents/v1/sessions/{id}/mode` | `{"mode"}` → `{}` |
| `POST agents/v1/sessions/{id}/mute` | `{"muted"}` → `{}` (a muted session raises no alerts; `Summary.muted`) |
| `GET agents/v1/sessions/{id}/items?before={n}&limit={k}` | the `k` (default 50, at most 200) items before position `n`, oldest first → `{"items","offset","total"}` |
| `GET agents/v1/tracked` | → `{"agents":{key:{"muted"?,"since"}}}`: agents outside Covey's own sessions (a T3 thread, key `t3:<id>`) that the Agents tab started or opened |
| `POST agents/v1/tracked` | `{"key","muted"?}` → `{}` (records that the tab opened it; only tracked, unmuted agents may raise alerts) |
| `DELETE agents/v1/sessions/{id}` | → `{}` (ends the process; history kept) |
| `GET agents/v1/events?session={id}&since={seq}` (WebSocket) | stream, below |
| `GET agents/v1/events?since={seq}` (WebSocket, no session) | session-list changes: `{"type":"sessions","sessions":[Summary...]}` |

`Summary` = `{"id","providerId","title","cwd","status","model","mode","updatedAt","preview","muted"?}` with
`status` ∈ `running`, `waiting` (permission pending), `idle`, `error`, `ended`.

Session event stream (text frames, one JSON object each; the server pings every 15 s):
- `{"type":"snapshot","seq","summary":Summary,"items":[Item...],"total","offset"}` first (full state, or only items
  after `since` when the journal still has them, with `"partial":true`). With `tail=N` a full snapshot
  carries only the last `N` items: `total` is how many exist and `offset` the position of the first one sent,
  so older ones load with `sessions/{id}/items`. A client that is not showing the session closes the
  socket and reconnects with `since` when it is shown again;
- `{"type":"item","seq","item":Item}` — insert or replace by `item.id` (streaming text arrives as
  repeated replacements of the same item, coalesced ≥ 50 ms);
- `{"type":"summary","seq","summary":Summary,"settings":Settings}`. The snapshot also includes
  `Settings = {"models":[{"id","label"}],"efforts":[{"id","label"}],"effort","live","canResume","usageCommand"}`.
  The model can change the effort choices. An agent that advertises Claude's `/usage` or Codex's
  `/status` exposes that command through Usage limits, with the provider's report in the thread.
  T3’s usage windows appear directly when its provider reports them.

`Item` (mirrors the app's `AgentItem` types):
- `{"id","kind":"user","text","at"}`
- `{"id","kind":"assistant","markdown","streaming","at"}`
- `{"id","kind":"reasoning","text","streaming","at"}`
- `{"id","kind":"tool","toolKind":"shell|edit|read|search|web|mcp|other","title","status":"running|done|failed","input"?,"output"?,"diff"?,"at"}`
- `{"id","kind":"permission","requestId","summary","detail"?,"options":[{"id","label","allow"}],"resolved"?,"at"}`
- `{"id","kind":"plan","steps":[{"text","done"}],"at"}`
- `{"id","kind":"notice","text","error","at"}`

## Implementation decisions (covey-core, 2026-12-02)

- **Prefix scheme.** Clients always call the loopback gateway at `/d/<device>/agents/v1/<path>`.
  `local` is served in-process by the daemon's agent manager; for a paired device the gateway
  forwards to that device's mTLS route `/v1/agents/v1/<path>` (paired, `agents share on` stored as
  preference `agents-v1`, ACL resource `agents`, 2 s revocation/unshare watcher, slots and size
  limits bypassed, deadlines lifted). Every other `/d/<device>/...` path is still T3 Code.
  `covey-core t3 gateway` and `covey-core agents gateway` print the same `{url, token}`.
- **Events.** Every frame of a stream carries a strictly increasing `seq` (summary frames take
  their own number). `since` newer than the journal (e.g. from before a reset) returns a full
  snapshot. The session-list stream sends `{"type":"sessions","seq","sessions"}` on connect and
  after every change (coalesced to ≤ 5/s). A client that falls more than 1024 frames behind is
  closed with 1013 and reconnects with `since`.
- **Wire details.** `at`/`updatedAt` are ISO-8601 UTC with milliseconds and `Z`. `dirs` returns
  child directory names (hidden last) and the resolved absolute `path`. Unknown body fields are
  ignored. Error codes: `unknown_provider`, `provider_not_installed` (409, install hint),
  `invalid_cwd`, `invalid_mode`, `mode_unavailable`, `prompt_too_large` (413), `empty_prompt`,
  `too_many_sessions` (429), `session_not_found`, `session_ended`, `permission_not_found`,
  `permission_resolved` (409), `invalid_option`, `sign_in_required`.
- **ACP client.** A small in-tree subset (`internal/agents`, protocol version 1) instead of
  `github.com/coder/acp-go-sdk` (v0.20: ~26k lines, frequent breaking releases). Covey advertises
  no `fs` and no `terminal` capability (`fs/*`, `terminal/*` get method-not-found): agents use their
  own tools and permission prompts in the session directory. `authenticate` is never called:
  agent-run sign-in can open a browser or device flow on the host that a remote user cannot
  finish. `auth_required` (-32000) at `session/new` becomes a "Sign in required: run <cmd> once in
  a terminal…" notice and `ready:false` in `providers`.
- **Modes.** Advertised modes (`session/set_mode`, or a `configOptions` entry with category
  `mode` → `session/set_config_option`) are matched on normalized id, then name:
  `approval-required` ← default/ask/manual/read-only; `auto-accept-edits` ← acceptEdits/auto-edit;
  `auto` ← auto; `full-access` ← bypassPermissions/yolo/full-access. Without a match Covey uses
  the next *less* permissive UI mode (never a more permissive one), reports it in `mode` and adds
  a notice naming the chosen agent mode. Verified tables: Qwen (default/auto-edit/auto/yolo),
  Claude (default/acceptEdits/—→acceptEdits/bypassPermissions), Codex (read-only/—→read-only/
  auto/full-access), Gemini (default/autoEdit/—→autoEdit/yolo). Without `mode` at creation the
  agent's own current mode is kept and reported (Qwen with a user default of YOLO shows
  `full-access`). Models: `configOptions` category `model`, else the older `models` +
  `session/set_model`. Effort uses an advertised `thought_level` select. The host keeps the
  effective choices when reopening a session where the agent still offers them.
- **Providers.** `modes`/`models`/`protocolVersion`/sign-in state come from the last session of
  that provider (`STATE/agents/providers.json`); before any session all four modes are listed and
  `models` is empty. Linux adds `~/.local/bin`, npm/bun/volta and nvm/fnm bins to the systemd
  PATH; Android uses the Covey Termux environment. Agents run with `COVEY_AGENT_HOST=acp` so
  their own completion hooks can skip duplicate alerts.
- **Sessions.** A failed turn sets `error` but the session keeps accepting prompts. An ended
  (DELETE) session continues on the next prompt when the agent supports `loadSession`;
  `session/load`'s history replay is discarded (the journal already has it). Alerts: `approval`
  on a permission request, `done` when a turn ends with `end_turn` and nothing is queued,
  `failed` on errors and on `refusal`/`max_tokens`/`max_turn_requests`; none on cancel.
- **Journal.** `meta.json` + `journal.jsonl`; streaming versions are stored at most once per
  second (sequence markers keep numbers monotonic across restarts); at 32 MiB the journal is
  rewritten with the latest items, trimming the oldest tool output/diffs to 2 KiB first.
