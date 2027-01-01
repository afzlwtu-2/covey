# Covey MCP: tools for coding agents

Covey runs coding agents (Claude Code, Codex, Antigravity, Qwen…) in chats on one device while
the owner may operate the chat from another (POCO operating a chat that runs on the ProBook).
`covey mcp` is an MCP server (stdio, JSON-RPC 2.0) that gives those agents typed tools for what
Covey knows and can do: who operates the chat and from where, the interaction mode, the paired
devices and their links, the operator's built-in browser, ports, files, commands, Developer
Mode, sync and vaults, notifications and questions to the owner, and the Agent Hub (shared
rules, memories, installed tools, MCP servers). The `covey` CLI keeps working; the MCP server
reuses the same code paths and the same permissions.

## Where it runs and how agents get it

- `covey mcp` runs on the device where the agent runs, started by the agent like any stdio MCP
  server. It reads `COVEY_CHAT_ID` (set by Covey for chat agents; when an agent such as Codex
  trims its MCP servers' environment, from the nearest ancestor process's environment) to know
  its chat; without it (an agent in a plain terminal) the chat tools say so and the device tools
  still work.
- `covey hub mcp add-covey` registers it in the Agent Hub's MCP registry
  (`~/.afzl-covey/mcp/servers.json`, server name `covey`, command: the `covey` CLI wrapper with
  `mcp`) for every agent config present and applies it; Agents → Agent Hub → MCP shows it and can
  switch it per agent. `covey mcp config` prints the JSON, TOML and `claude mcp add` lines for an
  agent Covey does not manage.
- It talks to the running Covey agent over `STATE/chat.sock` (chat API, local-only routes) and
  to paired devices with this device's identity over mTLS, exactly like the CLI.

## When Covey stops or restarts an agent (MCP servers and background work)

- **Stopping.** Covey closes the agent's input and gives it 5 s to exit by itself (`internal/agentchat/stop.go`). The agent then closes its MCP servers' input; Covey does not signal them, so a server can finish its cleanup on end of input (stop test devices, release locks) however long that takes. Only an agent that does not exit gets SIGTERM, then its process group SIGTERM and SIGKILL. When Covey's own agent stops, all chats stop in parallel.
- **Handing state to the next process.** MCP servers inherit `COVEY_CHAT_ID` from the agent. A server that keeps resources across agent restarts (the Waydroid manager's disposable profiles) should key its saved state by `COVEY_CHAT_ID`, so the server started for the same chat after a restart can adopt or clean them up.
- **Background work.** An idle agent with background shells or subagents is never stopped by the 20-minute idle reaper, counts as busy for `agent_busy` and `scripts/release_local.sh`'s restart gate (which waits up to 2 h for it, `COVEY_RESTART_BG_MAX`). When the process ends anyway, the chat records `lost_work` (time, reason, task names), shows a notice, alerts the owner (after the restart when Covey itself restarted), and puts a note before the owner's next message so the agent resumes the work. `session_status` reports `chat.background_tasks`, `chat.lost_work` and `chat.api_retries` (Claude's own API retries in the last turn).
- **Remote chats** open with their last 30 items (`/events?keep=30`); older ones load with Load earlier messages, 30 at a time, to save the other device's data.

## Same knowledge for an agent that knows nothing about Covey

A newly installed terminal agent has none of the owner's shared rules unless its own rules file
links `~/.afzl-covey/AGENTS.md` (the hub's migration links Claude, Codex, Qwen, Gemini and
Antigravity). `covey mcp` closes that gap:

- **Instructions.** On `initialize` it reads the client's name; unless the hub reports that
  agent's rules link as working, the server instructions carry the whole shared AGENTS.md (up to
  48 KiB) inside `<shared-rules>`, with how to read the rest.
- **Resources.** `resources/list` and `resources/read` expose the hub's Markdown (rules, memories,
  guides, session notes) as `file://` resources, read through the agent's hub API (which keeps
  reads inside the hub) or, with no agent running, the same files under `~/.afzl-covey`.
- **`agent_rules`.** The shared rules, the guide list, optionally the memories, and the
  project's own rules files (AGENTS.md, AGENTS.override.md, CLAUDE.md, CLAUDE.local.md, GEMINI.md,
  QWEN.md, .github/copilot-instructions.md) from a folder up to home, outermost first.
- **Agent by process.** When the client's name does not say which agent it is, the server
  looks at its parent processes. The link check matches the hub's display names ("Claude Code",
  "Codex (aisw osama)") to agent IDs, so an agent whose rules file already imports the shared
  rules does not get them a second time. Antigravity and Gemini also get one line asking for a
  short visible sentence before each batch of tool calls; they otherwise tend to work silently.

## Agent CLIs in a terminal (CLI sessions)

An agent CLI started in a terminal, whether from `covey agents` or by hand (`claude`, `codex`,
`qwen`, `agy`), is not a Covey chat, but it gets the same Covey integration as one:

- **Registration.** Outside a chat (`COVEY_CHAT_ID` unset), `covey mcp` walks up its parent
  processes to the agent CLI, skipping print-mode helpers such as `claude -p` and `codex exec`.
  It registers that process with the agent (`POST /v1/chat/cli`) as `cli-<pid>-<start ticks>`,
  with its folder, Covey sign-in (`COVEY_CLI_ACCOUNT`, or the sign-in folder named by
  `CLAUDE_SECURESTORAGE_CONFIG_DIR`, `CLAUDE_CONFIG_DIR`, `CODEX_HOME` or `QWEN_HOME`), YOLO
  (the agent's own flag, or `COVEY_CLI_PERMISSIONS`), the Covey chat it continues
  (`COVEY_CLI_CHAT`) and any SSH client. The agent drops the record once the process ends.
- **Tools.** `session_status` reports the session as `kind: terminal` with this device as its
  operator. `project_lock` claims carry its ID and count as live while the process runs; so do
  older `pid-N` claims whose process still runs. `notify_user` rings this device. Unattended,
  `ask_user` answers with the recommended option at once; attended, it returns
  `ask_in_terminal`, so the agent asks with its own question tool in front of the owner.
  `credential_run` uses the grant `covey agents` unlocked for that terminal
  (`COVEY_SECRET_GRANT`).
- **Status line.** `covey statusline` is the status line of Claude Code (`statusLine`), Qwen Code
  (`ui.statusLine`) and Antigravity (`statusLine`). The agent installs it at start into every
  installed agent's settings, changing only that value. It keeps the previous command in
  `STATE/statusline.json` and still runs it (Antigravity's records telemetry), but shows its output
  only when the Covey agent is offline. Covey's line shows the sign-in, model, effort, what is left
  of each limit window that applies to the model (per-model windows such as `week · Opus` or
  `5h · Gemini` only for that model) with its reset, the context when it passes 50%, the mode and
  the folder's project lock. The agents show their own approval mode, so the line does not. The status line also
  registers the session's native ID, transcript and model. Turn it off with `covey statusline
  off`, which restores each agent's previous status line. Codex only shows built-in status line
  items, so it has no Covey line.
- **Chat list.** `covey agents` on a terminal (or `covey ai`) lists this folder's Covey chats,
  running CLI sessions and saved CLI sessions. Picking one opens it in its agent's own CLI,
  with the chat's sign-in and YOLO and credentials unlocked on request. A new chat asks for the
  agent, the sign-in (with its limits) and Ask or YOLO. The list comes back when the CLI exits.
  Covey stops its own idle process for that chat first and refuses messages to a chat while a
  terminal has it open. The Agents tab lists running CLI sessions under **In terminals** and
  marks a chat a terminal holds **In terminal**. `covey agents --json`, and any run without a
  terminal, prints the alert subscriptions as before.

## What an agent loads

An agent starts with Covey's server only. It lists about 18 tools (`coreTools`, about 15 KB with their schemas; `TestMCPTextsStayShort` keeps the limits) and under 1.2 KB of instructions. Everything else is behind one tool, `mcp`:

| `action` | |
| --- | --- |
| `list` | the owner's other MCP servers with what each is for, and the names of Covey's less used tools (`server=covey`) |
| `tools` | a server's tools, one line each (`query` filters); with `tool`, that tool's full schema |
| `call` | runs a tool. The server starts at its first call and ends with the session |
| `on`, `off` | show a server's tools directly (`SERVER__TOOL`) in this project's chats from their start |
| `stop` | ends a server |

- The servers come from the registry (`~/.afzl-covey/mcp/servers.json`), the choices from `mcp/projects.json` beside it (nearest folder upwards; a worktree counts as its project). What a server offers is remembered in `STATE/mcp/tools/`, so showing it starts nothing.
- The owner chooses per project in the chat: Context → MCP & tools → **Always ready in this project**. The claude.ai connectors are a choice there too; Covey starts Claude Code with `ENABLE_CLAUDEAI_MCP_SERVERS=false` otherwise.
- When a device gets this version, its agents' other servers move behind Covey once (`mcpgate.OnDemand`; the old configs are in `~/.afzl-covey/.rollback`). A server stays in the agents when only they can run it: its key sits in their config, it wants a sign-in, or it uses SSE. The owner can load any server at every start again: Agent Hub → MCP servers.

## The add-on, and agents outside Covey

**Covey MCP** (`mcp`) is an add-on of its own. Agents recommends it (it comes along when Agents is turned on) and contains its program; without Agents it is a small program with the device tools: devices, commands, browser, files, ports, project lock and the other MCP servers. Requests, chats, questions and credentials need Agents.

- `covey mcp connect` registers it with Claude Code, Codex, Qwen Code, Gemini CLI and Antigravity (turning the add-on on does that); `disconnect` takes it out and gives them their own servers back.
- `covey mcp config` prints the entry for VS Code, Cursor and others.
- `covey mcp key add NAME` makes a key for an agent that needs an address: `http://127.0.0.1:8733/mcp` with `Authorization: Bearer KEY`. It is served only while a key exists, only on this computer, and refuses web pages (`Origin`, `Host`). The key is shown once and kept as a hash; `key list`, `key remove NAME`. Such an agent has the same tools and the same limits as one in a terminal; agents cannot make keys.

## Tools

| Group | Tools | Notes |
| --- | --- | --- |
| Session | `session_start`, `session_status`, `project_lock`, `project_recent_chats`, `chat_summary`, `sessions_find` | **`session_start(folder, task)` is the first call**: what `session_status` returns, the project lock (claimed when free; a working or unverifiable owner is reported as `busy`, an inactive one as `stale` with its last turns, and only `project_lock action=takeover` replaces it), the three newest other chats in the folder with their last request, final reply, `turn_open` and `holds_lock`, the project's detached jobs (`~/.local/state/agent-jobs/<project>/`) with their state (`running`, `finished`, `failed`, or `interrupted`), PROGRESS.md's first 60 lines and `Pending:` lines, the rules files, the shared memories (skipped when `memories_hash` matches their XXH64), UTC time, metered network (from Covey's own synced unmetered Wi-Fi policy in Networks → Links and system metered flag) and whether credentials are unlocked; it warns when PROGRESS.md exceeds 3 KB, `MEMORIES.md` 4 KB or `agents/INDEX.md` 10 KB. Outside a coding project nothing is claimed. `session_status` rechecks the mode later (it replaces reading `~/.agent-mode`). `chat_summary` reads the last turns of a Covey journal or a Claude, Codex, Qwen or Antigravity transcript. `sessions_find` lists `~/.afzl-covey/sessions/<slug>/` folders with their resume command, only when the owner asks to resume. |
| Requests | `requests` | The owner's requests in the project (`action=list`, or `save` with `items`: an item with an `id` is changed, one without is added), with `pending`, `in_progress`, `blocked`, `done` or `dropped` and a short note; a `blocked` item's note is a plain question and `options` holds up to four answers the owner taps in the panel (or types their own), which reach the agent as a message about that request. The owner follows them in the chat's Requests panel and can mark, remove or mention one ("request #12"). `action=answer` (`question`, `answer` in Markdown, optional `id`) keeps the answer to a plain question in the same panel under **Answers** only when the agent is already busy with other pending work (when idle or all other tasks are finished, answer directly in chat instead); with only `id` it reads one back. When saved to Answers, the chat only needs the conclusion. The owner mentions one as "answer #3", which gives the agent its question and text (`internal/agentchat/saved_answers.go`; at most 100 per project, 16,000 bytes each). Each answer is marked as the owner's or automatic (`[owner, TIME, from the panel]`, `[automatic, TIME, no owner answer]`; fields `answer`, `answered_by`, `answered_from`, `answered_at`), and the owner's replaces an automatic one. A finished item set back to an open status shows first in its section, marked Reopened (`reopened_at`). `owner_panel` says when the owner's panel last loaded the list, and items changed since carry `not_in_panel_yet`. One list per project folder, shared by its chats, handoffs and terminal agents (`internal/agentchat/requests.go`); a Quick chat has its own. `session_start` returns the open ones as `open_requests`; only the owner removes items. |
| Background chats | `background_chat` | A chat's agent works with another agent in a chat of its own: `options` (installed agents, models, accounts), `start` (agent, message; optional title, model, effort, account, folder, files, permissions), `send`, `read` (state and last message, `wait` ≤ 55 s), `list`, `stop`, `delete`. The new chat works in a private temporary folder (files are copied in) or in the parent's folder or one below it. States: `working`, `waiting_for_owner`, `done`, `failed`. When a turn ends and nobody reads it, the parent gets one message naming the chat. Permissions are never wider than the parent's, questions go to the owner marked with the parent's title, and background chats cannot start others. At most 6 per chat; unused ones go after 7 days, and all go when the parent is deleted. The owner sees them behind a button in the parent's app bar (`internal/agentchat/background_chats.go`). Not available to agents in a terminal. |
| Owner | `notify_user`, `ask_user`, `speak` | Notify (or ring) the owner on the operating device, this device or a named one. `speak` says a short summary aloud there (ring mode `speak`; `covey operator say` from a shell) when the owner turned Read aloud on, otherwise a quiet notification; never command output, code or paths. `ask_user` puts a question with options in the chat (the owner answers from the chat or the notification's buttons on any device); unattended answers at once with the recommended option, attended waits the device's answer time, then the default, as Claude's own questions do. |
| Devices | `devices_list`, `device_info`, `device_wake`, `adb_connect` | Paired devices: name, ID, OS, status, link in use (LAN, Tailscale, relay…), addresses newest first (`fresh` when seen in the last 15 min, older ones `stale` with their age), SSH routes (`ssh NAME.covey` always goes through Covey; `ssh termux@NAME` over Tailscale with its online state; the plain NAME is ambiguous because it is also a MagicDNS name), ADB over Wi-Fi (port 5555 open, serial, state) for Android, tags, and what each allows this device. `device_wake` sends the relay's silent data-only push, waits up to 90 s for a direct link and reports the route; `run_command`, `files_*`, `port_*`, `dev`, `device_info` and `browser` do this once on their own when a device does not answer, then retry. `keep_awake_minutes` (ADB) records `screen_off_timeout`, `stay_on_while_plugged_in` and Doze, wakes the screen, sets stay-on, disables Doze and exempts the app under test; a timer on the phone restores them (and removes only the exemptions it added) when the lease ends, and `keep_awake_minutes=0` restores now. `adb_connect` finds the current Wi-Fi address, wakes the phone if needed and runs `adb connect`, or says that wireless debugging is off. While the phone asks "Allow debugging", it notifies the owner there, waits up to 45 s and otherwise returns the state `waiting for approval on PHONE` (call again once accepted). |
| Browser | `browser` with `action`: `open`, `snapshot`, `click`, `type`, `key`, `eval`, `screenshot`, `console`, `back`, `wait`, `close` (the former `browser_*` tools stay callable, unlisted, for one release) | Default target: the operating device. Android: Covey's built-in browser over its CDP bridge (Browser → Agent control). Linux: a headless (or visible) Chromium/Chrome/Edge/Brave Origin/Brave started by Covey with its own profile (`STATE/browser`). Remote devices are reached through the operator grant (below) or agent SSH (Terminal and commands; `covey browser-endpoint` there). A localhost URL of this device opened on another device is exposed there first. Every page tool takes `tab`. |
| Signed-in browser | `browser` actions `profiles`, `cookies_sync`; `open` with `accounts`, `browser`, `profile` | On a laptop (this one, or another through its `accounts` grant scope or agent SSH), a browser carrying the owner's logins, for work that needs an account the chat's device does not have. Chromium, Chrome, Edge, Brave Origin, Brave: the profile is copied without caches into `STATE/browser-accounts` (Chrome 136+ refuses remote debugging on its own user-data-dir) and its cookies decrypt with the owner's keyring; logins made in the copy stay in Covey. Firefox (no CDP): Covey reads `cookies.sqlite` (plain values), loads them into a Chromium with its own profile (`STATE/browser-firefox`) and writes cookies the session refreshed (tokens) back while Firefox is closed (`.parentlock` and a process check), with a backup in `STATE/browser-firefox/cookies.sqlite.bak`. A three-way merge against the last synced values (`sync.json`, value hashes only) keeps Firefox's value when both sides changed one. Write-back runs on `close`, the end of the MCP session, `covey browser-sync`, and 20 s after a granted remote session's last tunnel. Partitioned (container/third-party) cookies, localStorage and IndexedDB are not carried over. |
| Projects & sign-ins | `projects_list`, `project_borrow`, `project_return`, `signins_list`, `signin_borrow`, `signin_return` | Projects are only those under `~/@Projects` (and subfolders) on a device. Borrowing copies a project here without `.git`, dependencies or build output (`.env` kept, plus chosen Agent Hub credentials); return sends only the changes and refuses conflicts. Sign-ins (Claude Code, Codex, Qwen Code, Antigravity) are borrowed exclusively and come back with their refreshed tokens. Same API as Agents → Accounts & limits → Projects / Borrow from another device. |
| Credentials | `credential_names`, `credential_check`, `credential_run`, `credential_store_file` | `credential_names` lists names and kinds (never values) with each one's scope row from `guides/credentials.md` (what it grants, who uses it; Hub names or prefixes in backticks in the index table), whether credentials are unlocked for this chat or terminal, and `index_drift` (Hub names the index lacks, index rows no Hub entry matches), so the index cannot drift silently. `credential_check` says before a job whether named credentials exist and whether the owner must unlock first; with `wait`, a name the Hub lacks is asked for in the chat (the owner fills in the value, which the agent never sees), then the PIN. `credential_run` injects a credential into a local process after the normal Agent Hub unlock and returns only the exit code (output is discarded; `covey secret ssh NAME -- COMMAND` shows it); `credential_store_file` seals a local file by path. |
| Tabs & layout | `browser` actions `tabs`, `tab_new`, `tab_select`, `tab_close`, `layout`, `resize` | Chromium: `/json/new|activate|close`. Covey's Android browser: its `/covey/` API on the bridge (`GET/POST /covey/tabs`, `POST /covey/tabs/{id}/activate|close`, `POST /covey/layout` with `single|columns|rows`, ratio 0.2–0.8, pane `normal|maximized`); each WebView answers `window.__coveyTab.id()` so its CDP target maps to its tab. `resize` sets a tab's viewport (Emulation.setDeviceMetricsOverride) on both. |
| Ports | `port_forward`, `port_expose`, `ports_list`, `port_close` | `port_forward`: a device's localhost port here. `port_expose`: this device's localhost port on another device's localhost (so an APK or Chrome on the POCO reaches the ProBook's dev server), kept while the grant lasts. |
| Files | `files_roots`, `files_list`, `files_send`, `files_pull` | Same rules as the file manager and Quick Share; XXH64 verified. |
| Commands | `run_command`, `dev` | `run_command` over agent SSH (Terminal and commands grant). `dev` is Developer Mode (local, or a paired device with Terminal and commands or the `dev` grant scope): logs, errors, tree, tap, text, screenshot (returned as an image). |
| Hub lint | `covey hub lint` (also in `covey hub mcp apply`'s output) | Checks `~/.afzl-covey`: `AGENTS.md` over 8 KB or `memories/MEMORIES.md` over 4 KB, `~/` paths that do not exist on this device (lines about other hosts are skipped), backticked Covey MCP tool names that do not exist, guides no rule, guide or memory names, and a sentence repeated across `AGENTS.md`, memories and guides (word overlap ≥ 75 %). Exits non-zero with issues. |
| Dependencies | `env_check` | The toolchain a project pins (go.mod `go`/`toolchain`, pubspec.yaml `environment`, package.json `engines`/`.nvmrc`, Gradle wrapper, `compileSdk`/`ndkVersion`/`buildToolsVersion`, Java target, Flutter/JDK versions named in AGENTS.md) against this device, listing what is missing or mismatched, and whether the Go module, pub, Gradle and npm caches can build offline. Installs are recorded with `tool_installed_add`. |
| Covey | `covey_cli` | Other `covey-core` subcommands (vault, syncthing, sync-pairs, tailnet, ssh-hosts, link, access, relay…), JSON output. Pairing, approving what another device asks for, starting relay or push servers, identity, removal, backup, firewall, hotspot and secret commands are refused. So is everything that changes what is installed (see [Add-ons](#add-ons)). |
| Agent Hub | `agent_rules`, `hub_overview`, `hub_read`, `hub_write`, `memory_add`, `tool_installed_add`, `mcp_servers`, `cli_tools` | Shared rules, memories, guides, sessions, installed-tools log, MCP registry, agent CLI versions, credential names only. Writes stay inside the hub folder, Markdown only, with a backup under `.rollback/hub-edit-<UTC ms>/`. |

### Add-ons

The MCP server is part of the **Agents** add-on: it is installed, updated and removed with it, and an
agent's config keeps pointing at `covey mcp`. All tools are always listed. One that needs an add-on
this device lacks answers with its name and where to add it.

Agents can read what is installed, and only the owner changes it (`cmd/covey-core/mcp_cli_guard.go`):

| Agents may run through `covey_cli` | Refused: the owner's choice |
| --- | --- |
| `modules list`, `packages list`, `store`, `links` | `install`, `remove`, `modules enable/disable/restore`, other `packages` commands, `packages-pull` |
| `repo list`, `repo look ADDRESS` | `repo add/on/off/remove` |
| `preset list` (names) | `preset make/show/save/remove/apply`: a preset can hold plugins' secrets and run any Covey command |
| `server-addons`, `server-addons PEER` | `server-addons PEER on/off` |
| `run PLUGIN ARGS`, for a plugin the owner installed | `run PLUGIN config …`: settings can hold secrets |
| `app-update check` | `app-update install`, `self-install` |

This guards against mistakes; it is not a sandbox. An agent with a shell can run `covey` itself.
`TestCLIGuardKnowsEveryCommand` fails for a new command until somebody decides whether agents may run it.

`ask_user` returns `pending` after at most 55 s (Codex stops MCP calls after about a minute);
`ask_result` keeps waiting. `answered` always comes with the answer. `dismissed` means the owner
closed the question without one: that is no consent, `message` holds what they wrote in the chat
instead, and a linked blocked item stays blocked. Pass an already blocked item's number as `tracked_request_id`
when both surfaces are asking the same question. The owner's chat answer moves that item
back to pending and records the answer in the shared Requests panel.

Files over the CLI (`files_send`, `files_pull`) still need a shared
LAN; listing goes over any route.

## Operator grant (a temporary operating token)

A chat on the ProBook operated from the POCO can already be steered by the POCO (the ProBook
gave the POCO Terminal and commands). The other direction is not implied: the ProBook's agent
may not use the POCO. The operator grant closes that gap for the chat's lifetime:

1. When the POCO sends a chat on the ProBook a message (or starts it), the POCO's chat proxy
   creates a grant: a random 256-bit token bound to (ProBook's device ID, chat ID), the scopes
   the owner allows in Agents → settings → **Chats I operate on other devices**, and an expiry
   (12 hours by default, 1–72; each message brings a fresh token). It keeps only the token's
   SHA-256 (`STATE/operator-grants.json`, 0600; the latest two per chat, eight for chats being
   started, 32 per device) and adds the token to the proxied request as `X-Covey-Operator-Grant`.
2. The ProBook stores the token with that chat (never in its Info JSON or the journal shown to
   devices; a 0600 file in the chat folder) and gives it only to local callers
   (`GET /v1/chat/sessions/{id}/operator/grant` over the 0600 socket).
3. `covey mcp` on the ProBook presents the token to the POCO's agent on `/v1/operate/*`. The
   POCO checks: mTLS device ID equals the grant's device, the token hash matches (constant
   time), not expired, and the scope. Revoking the device, turning a scope off or the expiry
   ends it; open tunnels are rechecked every second.

Scopes: `browser` (the POCO's built-in browser over CDP), `accounts` (on a laptop, its
signed-in browser profiles: `X-Covey-Tunnel: browser?accounts=1&browser=firefox&profile=…`, and
`browser_profiles` in `GET /v1/operate`), `ports` (POCO localhost services and exposing ProBook
ports on the POCO), `dev` (Developer Mode on the POCO). Default: browser and ports; `accounts`
and `dev` are opt-in. Notifications and questions need no scope: they go through the chat's
own operator route (`POST /v1/chat/sessions/{id}/operator/ring`) and request items. Commands and
files on the POCO always need its own Terminal and commands grant or file access.

Routes on the operating device (`internal/server/operate.go`):

- `GET /v1/operate` — the grant's scopes and expiry.
- `POST /v1/operate/tunnel` (`Upgrade: covey-tunnel`, `X-Covey-Tunnel: browser|port:N`) — a raw
  stream to the browser's CDP endpoint or to `127.0.0.1:N`.
- `POST /v1/operate/expose` — `{port}`: the operating device listens on its `127.0.0.1:port`
  (or a free port, reported back) and forwards each connection to the ProBook's
  `127.0.0.1:port` over agent SSH (the POCO holds the ProBook's Terminal grant).
- The Developer Mode route (`devmode.Path`) also accepts a grant with the `dev` scope instead of
  Terminal and commands.

## Interaction mode without `~/.agent-mode`

The device's mode lives in Covey's chat settings (Agents → settings → device mode). On start the
agent imports an existing `~/.agent-mode` once and removes it (a copy goes to the hub's
`.rollback/`). Agents read it with `session_status` (chat: the chat's own mode, else the
device's) or `covey mode` in a terminal; `covey mode attended|unattended` sets it.

## Agent Hub in the app

Agents → Agent Hub shows rules, memories, guides (including `guides/tools-installed.md`),
sessions, MCP servers and credential names; Markdown files there can now be edited in the app
(Edit → Save in the Markdown viewer, with the same backup). After `covey hub mcp add-covey` the
`covey` server appears in Hub → MCP servers like any other.

## Phases

1. Plan (this file), mode in settings, `ask_user` requests, hub writes, operator grant storage.
2. Operate routes and tunnels on the operating device; proxy creates grants.
3. `covey mcp` server and tools; CDP client (`internal/cdp`); headless browser launcher.
4. App: hub editor, grant settings, wiki; registration for all agents; shared rules updated.
5. Tests (protocol, grants, tunnels, CDP against Chromium and Waydroid's WebView), release.
