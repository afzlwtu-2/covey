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
Android, the Covey Termux environment from `bootstrap.PrepareLocalTerminalEnvironment`). Users
install agents themselves (Termux `pkg install nodejs-lts`, `npm i -g …`); Covey never installs
silently. Readiness (signed in) is learned from `initialize`/`authenticate` results and errors.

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
- Limits: at most 8 live sessions per device; prompts up to 256 KiB; journals capped at 32 MiB
  per session (oldest tool output trimmed first).

## API `covey-agents/1`

Served by the local agent daemon and reached only through Covey:
- local app: the loopback gateway, `GET/POST http://127.0.0.1:P/d/local/agents/v1/...`
  (header `X-Covey-Gateway`);
- paired device: the gateway forwards `/d/<peer>/agents/v1/...` to the peer's mTLS route
  `/v1/agents/...` (paired, `covey-core agents share on` — off by default — and ACL resource
  `agents`; revocation ends open streams within seconds).

All bodies are JSON. Errors: `{"code": "...", "message": "..."}` with a 4xx/5xx status.

| Method & path | Body → result |
| --- | --- |
| `GET agents/v1/providers` | → `{"providers":[{"id","label","installed","ready","version","protocolVersion","modes":[{"id","label"}],"models":[{"id","label"}],"message"}]}` |
| `GET agents/v1/dirs?path=` | → `{"path","directories":[...]}` (child directories; default `$HOME`) |
| `GET agents/v1/sessions` | → `{"sessions":[Summary...]}` newest first |
| `POST agents/v1/sessions` | `{"providerId","cwd","prompt","model"?,"mode"?}` → `{"id"}` (`mode` is one of `approval-required`, `auto-accept-edits`, `auto`, `full-access`) |
| `POST agents/v1/sessions/{id}/prompt` | `{"text"}` → `{}` (queued if a turn is running) |
| `POST agents/v1/sessions/{id}/permission` | `{"requestId","optionId"}` → `{}` |
| `POST agents/v1/sessions/{id}/cancel` | → `{}` (ACP `session/cancel`) |
| `POST agents/v1/sessions/{id}/mode` | `{"mode"}` → `{}` |
| `DELETE agents/v1/sessions/{id}` | → `{}` (ends the process; history kept) |
| `GET agents/v1/events?session={id}&since={seq}` (WebSocket) | stream, below |
| `GET agents/v1/events?since={seq}` (WebSocket, no session) | session-list changes: `{"type":"sessions","sessions":[Summary...]}` |

`Summary` = `{"id","providerId","title","cwd","status","model","mode","updatedAt","preview"}` with
`status` ∈ `running`, `waiting` (permission pending), `idle`, `error`, `ended`.

Session event stream (text frames, one JSON object each; the server pings every 15 s):
- `{"type":"snapshot","seq","summary":Summary,"items":[Item...]}` first (full state, or only items
  after `since` when the journal still has them, with `"partial":true`);
- `{"type":"item","seq","item":Item}` — insert or replace by `item.id` (streaming text arrives as
  repeated replacements of the same item, coalesced ≥ 50 ms);
- `{"type":"summary","seq","summary":Summary}`.

`Item` (mirrors the app's `AgentItem` types):
- `{"id","kind":"user","text","at"}`
- `{"id","kind":"assistant","markdown","streaming","at"}`
- `{"id","kind":"reasoning","text","streaming","at"}`
- `{"id","kind":"tool","toolKind":"shell|edit|read|search|web|mcp|other","title","status":"running|done|failed","input"?,"output"?,"diff"?,"at"}`
- `{"id","kind":"permission","requestId","summary","detail"?,"options":[{"id","label","allow"}],"resolved"?,"at"}`
- `{"id","kind":"plan","steps":[{"text","done"}],"at"}`
- `{"id","kind":"notice","text","error","at"}`
