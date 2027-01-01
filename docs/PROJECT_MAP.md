# Covey project map

Read this before exploring the tree. The overview below is maintained by hand; the
file index after it is regenerated from the source by `scripts/gen_project_map.py`
(the pre-commit hook in `.githooks/` and `scripts/check.sh` keep it current). To find
something, search this file for a feature word (`browser`, `pair`, `relay`, `vault`…)
and open the files it names. For behaviour and evidence, see `docs/ARCHITECTURE.md`,
`docs/PROTOCOL.md`, `docs/SECURITY.md` and `docs/IMPLEMENTATION_STATUS.md`.

For module boundaries, implementation order, tests and rollback, see [MODULARIZATION.md](MODULARIZATION.md).

## How the pieces talk

```
Flutter UI (app/lib)                     screens in app/lib/features, app shell in app/lib/main.dart
  └─ CoreBridge / LocalCore              app/lib/core/bridge.dart: run([...]) executes a covey-core subcommand, JSON in/out
       ├─ Linux: spawns covey-core directly
       └─ Android: MethodChannel "dev.covey/core" → MainActivity.kt → CoreRuntime.kt
                   runs the packaged libcovey_core.so (no shell, no root)
covey-core CLI (cmd/covey-core)          main.go: main() → agentMain() for `agent`, else run() dispatches subcommands
  ├─ client side: internal/client        mTLS HTTP client over a byte stream from internal/transport/*
  └─ `covey-core agent`: agent_main.go   → internal/server (routes registered in server.go New)
Wire types: protocol/                    shared JSON schema; bump versions instead of breaking fields
State: internal/storage                  SQLite (identity, peers, grants, ACLs, audit); internal/auth for keys/TLS
Relay server: internal/relayserver (`covey-core relay-serve`; Rust fallback relay/src)   client side is internal/transport/relay
```

Android-only behaviour (services, WebView, privilege tiers, Termux) lives in Kotlin under
`app/android/app/src/main/kotlin/com/afzaltahir/covey/`. Settings that Kotlin reads go
through the allowlist in `DeviceSettings.kt`.

Go peer requests and upgraded streams share `internal/netgw` for outbound rules and
traffic attribution. The peer gateway in `cmd/covey-core/agent_ssh.go` selects routes
for chat, SSH and peer status. `peer-status PEER local` checks LAN only (detecting awake
foreground phones and falling back to saved handshake history when an Android peer is
sleeping). Home's `check` also checks overlays and already-online relay presence without
triggering FCM wakes (`netgw.NoPushWake`). `peer-status PEER refresh` is a targeted action
that can request a push wake through the relay. Verified routes and handshake times are
stored together.
Transport providers open OS sockets and resolve DNS through
`internal/netgw/socket`. `covey network-rule` edits the local per-peer rules and
`covey doctor` reports them.

`internal/netgw/process` handles the address policy for terminal and agent
processes. `covey network-process` opens Linux scopes and reads counters.
On Android, `ProcessGatewayVpn.kt` hands the TUN and exempted sockets to the
userspace forwarder in `spikes/wireguard/gateway_vpn.go`. Settings → Process network
configures the policy, the app-UID Root firewall and the loopback proxy.

## Where things are

| Area | Flutter (app/lib/features) | Go | Android (Kotlin) |
| --- | --- | --- | --- |
| App shell, navigation (Home, Devices, Files, Share, Agents), Home's Workspace button | `../main.dart`, `modules.dart`, `theme_plugins.dart`, `home_dashboard.dart`, `../core/window_effects.dart` (focus gates UI motion and desktop translucency) | — | `MainActivity.kt`, `CoreRuntime.kt` (core runner, private `files/covey` state dir) |
| Add-ons (services per device), signed offline packages, Monitoring | `addons.dart`, `packages.dart`, `monitor.dart` | `internal/features/inventory.go`, `internal/storage/modules.go`, `internal/server/{modules,packages}.go`, `internal/addonpack`, `cmd/covey-core/{modules,module_runtime,packages}.go`, `cmd/covey-pack`, `scripts/{addons_e2e.py,addon_key.sh,build_addons.sh}` | — |
| Pairing, invitations, introduce | `pair_dialog.dart`, `incoming_pair.dart`, `device_introduce.dart` | `cmd/covey-core/pairing.go`, `introduce.go`, `protocol/invitation.go`, `internal/server` | — |
| Devices, access, ACL, groups | `remote_files.dart` (DeviceDetail), `device_access.dart`, `access_screen.dart`, `acl_screen.dart`, `device_groups.dart` | `internal/storage/acl.go`, `device_groups.go`, `cmd/covey-core/acl.go`, `groups.go` | — |
| File transfer and file manager | `phone_files.dart` (two-pane selection, drag and drop, verified copies and byte progress), `remote_files.dart`, `quick_share.dart`, `media_viewer.dart` | `internal/transfer`, `internal/files`, `internal/filesproviders`, `cmd/covey-core/pull.go`, `local_files.go`, `termux_files.go` | `LocalFiles.kt`, `TransferService.kt`, `DocumentsGateway.kt` |
| Networks and transports | `connections_hub.dart`, `network_card.dart`, `network_rules.dart`, `tailnet_panel.dart`, `peer_link_badge.dart` (live LAN/Tailscale/DERP/Relay chip in the terminal title bar, file panes and downloads) | `internal/transport/{direct,relay,tailnet,tailscaled,wireguard}`, `internal/discovery`, `internal/linkctl`, `internal/peerlink` (STATE/links: the route each terminal/files/desktop command used, heartbeats), `cmd/covey-core/peer_link.go` (`covey link PEER`) | `LanCoordinator.kt`, `TailnetCoordinator.kt`, `WireguardCoordinator.kt`, `DirectLinkController.kt` |
| Streaming a paired device's media (Range requests, read-ahead cache, "Keep whole file" with XXH64) | `remote_stream.dart` (server per peer, desktop streaming screen, mpv launch), `media_viewer.dart` (`MediaItem.remote`), `phone_files.dart` (`openRemoteMedia`) | `internal/mediastream` (cache, keep, loopback server), `cmd/covey-core/stream_serve.go` (`stream-serve PEER [KEEP_DIR]`) | `MediaPlayerActivity.kt` (Keep whole file button) |
| Relay and Covey server | `relay_screen.dart`, `ssh_bootstrap.dart` (Ghost mode → Covey server, Also relay) | `cmd/covey-core/relay_cmd.go`, `agent_relay.go`, `relay_serve.go`, `server_cmd.go` (`covey-core server setup\|status\|off`), `internal/relayserver` (Go relay), `internal/transport/relay` (client), `internal/bootstrap/ssh.go` (`server`, `relay_name`), `relay/src` (Rust fallback) | — |
| Terminal (Termux, tmux, SSH) | `local_terminal.dart`, `ssh_hosts.dart`, `ssh_names.dart`, `ssh_bootstrap.dart` | `internal/bootstrap` (terminal, SSH, Termux install), `internal/sshserver`, `internal/pty`, `cmd/covey-core/agent_ssh.go` | `LocalTerminal.kt`, `TermuxBootstrap.kt`, `TerminalService.kt`, `DetachedTerminal.kt` |
| Browser pane (terminal local tabs and agent chats) | `terminal_browser.dart`, `chat/chat_thread.dart` (feedback, `browserFeedback`) | — | `TerminalBrowser.kt` (one WebView page moved between panes, console lines, screenshots, element picker, Covey-keyboard input, CDP bridge that starts the page headless) |
| Covey keyboard | `covey_keyboard.dart`, `local_terminal.dart` (UnexpectedKeyboardLayer), `keyboard_decoration.dart` (also the terminal window border), `keyboard_skin.dart` + `keyboard_skin_store.dart` (importable JSON skins; format and AI guide in `assets/keyboard_skins/GUIDE.md`), `terminal_font.dart` (JetBrainsMono Nerd Font), `terminal_voice.dart` | — | `SpeechTyping.kt`, `ParakeetSpeech.kt`, `RomanUrdu.kt` |
| Remote desktop | `remote_desktop.dart` | `internal/remotedesk`, `cmd/covey-core/desktop*.go` | `Desktop*.kt`, `InputServer.kt`, `OpusPlayer.kt` |
| Project borrowing | `chat/projects_screen.dart` (from Accounts & limits, opens New chat) | `internal/agentchat/{project_borrow,project_snapshot}.go`, `internal/projectsync/working_import.go`, `internal/transfer` (verified tar, checkout and return over paired LAN) | Uses private Termux Home across Standard, Shizuku and Root |
| Sync and project handoff | `sync_screen.dart`, `folder_pair_sync.dart` | `internal/synccontrol`, `internal/syncproviders`, `internal/projectsync` | — |
| Vaults, public shares, backups | `vaults.dart`, `public_shares.dart`, `app_backup.dart` | `internal/vault`, `internal/publicshare`, `internal/appbackup` | `AppBackup.kt`, `TermuxBackup.kt` |
| Settings, privilege tiers, wiki | `settings_screen.dart`, `permission_wizard.dart`, `wiki_screen.dart` | — | `DeviceSettings.kt`, `PermissionManager.kt`, `UninstallGuard.kt` (Protect from uninstall) |
| Local ADB (adbd on 127.0.0.1:5555 for Termux's adb / `flutter run`) | `settings_screen.dart` (Local ADB section) | `internal/bootstrap/termux_install.go` (`termux-setup --mode adb` installs android-tools) | `SelfAdb.kt` (pairing notification, mDNS, boot), `StartReceiver.kt` |
| Developer Mode (logs, errors, screen control in any build) | `../core/dev_server.dart` (socket `STATE/dev.sock`, semantics tree, synthetic touches, screenshots), `settings_screen.dart` (switch), `home_dashboard.dart` (reminder) | `internal/devmode` (switch file, logcat, forwarding), `internal/server/devmode.go` (`POST /v1/dev`, Terminal grant), `cmd/covey-core/dev_cmd.go` (`covey dev`) | — |
| Background, notifications | — | — | `BackgroundService.kt`, `CoveyStatus.kt`, `StartReceiver.kt` |
| Covey feedback (problems and ideas, every Covey) | `chat/covey_feedback.dart` (list and form), opened from `settings_screen.dart` (Diagnostics) and `chat/agents_tab.dart` (also paired devices) | `internal/feedback` (the file), `cmd/covey-core/feedback_cmd.go` (`covey feedback`), `mcp_feedback.go` (`covey_feedback`), `mcp_session_start.go` (Developer Mode reporting hint), `internal/agentchat/feedback.go` (`/v1/chat/feedback`, chat mentions) | — |
| Agents (Projects workspace: Quick Chat, project folders and chats with Claude Code, Codex and ACP agents, limits, history/resume, peers. Profiles & Agent Hub: Agent Hub, CLI updates, accounts and seats) | `chat/chat_list.dart` (shared Projects and recent-chat workspace, fixed Needs you button, Quick Chat, group refresh and removal, split view, quota strip), `chat/agents_tab.dart` (Agents tab: Hub, tool updates and accounts), `chat/hub_card.dart` (Hub card, Hub and backup picker), `chat/chat_keys.dart` (tmux keys: Ctrl+B prefix, Ctrl+D, chat picker), `chat/chat_thread.dart` (timeline, CLI notices, answer dock, composer pills and shared Live/Send button), `chat/chat_usage_panel.dart` (model quota selection, context and token figures), `chat/chat_new.dart` (new chat, folder picker, history), `chat/agent_tiles.dart` (`ModelLists`: each profile's own models; `internal/agentchat/model_lists.go`, `GET /models`), `chat/chat_client.dart` (socket client, long-poll sync), `chat/accounts_screen.dart` (accounts and seats, sign-in, own here/move, warm-up, failover order, device mode), `chat/working_line.dart` (live working line) | `internal/agentchat` (manager, sessions + journal, drivers `claude.go`/`codex.go`/`acp.go`, `cli_notices.go` (CLI tips, offers, warnings and alerts), `providers.go` + `STATE/agentchat/providers.json`, `quota.go`, `history.go`, `api.go` `/v1/chat`, `mcp.go`, `automation.go` (attended/unattended, loop, failover, steering, slash commands, notification answers), `accounts.go` (sign-ins, settings), `signins.go` (credential-only sign-in folders sharing the device config, aisw import, terminal sign-in), `lend.go` (legacy, timed lending), `borrow_hold.go` (exclusive sign-in custody and return), `seats.go` (seats of one account, cloud hold-only role), `seat_move.go` (seat custody moves between devices), `profile_delete.go` (delete a profile everywhere: seat-ID tombstones on the Hub, applied on each device's next Hub sync), `seat_chats.go` (active and scheduled chats reserve sign-ins; idle Covey processes park before seat moves), `seat_profiles.go` (shared profiles and due-reset owner wake-up), `seat_hub.go` (the seat Hub: only it lends, new seats and idle borrowed seats go to it, refreshed tokens reach it, a backup mirrors and takes over; `/v1/chat/seat-hub`), `keeper.go` (5-hour warm-up, refill alerts)), `internal/server/chat.go` (peer route, Terminal and commands and Agent Hub grants), `cmd/covey-core/agentchat.go` (agent env, `STATE/chat.sock` + `/peer/<id>/` proxy, alerts, `covey chat`), `internal/sysstats` (device CPU/RAM/GPU for `GET /v1/chat/system`), `internal/agentchat/cli_sessions.go` (agent CLIs running in terminals, `/v1/chat/cli`), `cmd/covey-core/{ai_cmd,agents_tui}.go` (`covey agents`/`covey ai` terminal chat list), `agents_list.go` (its full-screen model: folders, Active section, search, folding, menu) + `agents_screen.go` (raw keys, taps, background refresh) + `agents_new_tui.go` (interactive new-chat setup, folder browser/search, paired device switcher, accounts & limits, clickable links), `cli_session.go` (finding the agent CLI above `covey mcp`), `statusline_cmd.go` (`covey statusline`, installed into Claude/Qwen/agy settings), `statusline_codex.go` (Codex status line provider over MCP, `covey statusline codex-mcp`) | `AgentAlerts.kt` + `AgentAnswerReceiver.kt` (chat answer buttons via `covey chat post /v1/chat/alert-answer`) |
| Project chat settings and sign-in handoff | `chat/chat_thread.dart` (follows live handoffs and edits project settings), `chat/chat_new.dart` (shows shared permissions), `chat/hub_secrets.dart` (PIN entry) | `internal/agentchat/project_chat_settings.go` (folder policy), `internal/agentchat/chat_alerts.go` (subscriptions), `internal/agentchat/secrets.go` and `internal/server/chat.go` (authorized PIN route) | — |
| Requests, question timer and auto-compact size | `chat/chat_requests.dart` (panel, sheet, chip, mention), `chat/answer_timer.dart`, `chat/compact_size.dart`, `chat/chat_thread.dart` (dock, side slot, usage card); preview: `app/tool/chat_requests_preview.dart` | `internal/agentchat/requests.go`, `saved_answers.go` (answers to plain questions, `answer #N`), `requests_unattended.go`, `requests_answers.go` (shared request lists, who answered, links to chat answers, reminders in the agent's copy of a message), `automation.go` (deadline, typing), `compactlimit.go`; `cmd/covey-core/mcp_requests.go` (`requests` tool), `chat_view.go` (terminal countdown) | `docs/COVEY_MCP.md` |
| Background chats, Stop and Stop everything | `chat/background_chats.dart` (app-bar button, sheet, confirmation), `chat/chat_thread.dart` (retry banner), `chat/chat_queue.dart` (stop one helper); preview: `app/tool/chat_requests_preview.dart` | `internal/agentchat/background_chats.go` (chats an agent starts, hidden from the list), `stop_helpers.go` (`StopTask`, `StopAll`, resend a stuck request), `claude.go` (`perTaskStopAffordance`, `api_retry`); `cmd/covey-core/mcp_background_chat.go` (`background_chat` tool), `chat_view.go` (terminal menu) | — |
| Chat processes | `chat/chat_processes.dart` (shared badge and usage sheet), `chat/{chat_list,chat_thread,folder_chat_tile,quick_chats}.dart` | `internal/agentchat/processes.go` (per-chat counts and API), `internal/chatprocs` (process attribution, grouping and stop) | Same-UID processes in the app sandbox |
| Covey MCP for agents (session and mode, ask/notify the owner, devices, browser tabs and split layout, ports, files, commands, Developer Mode, Agent Hub, shared rules for agents that know nothing of Covey) and operator grants | `chat/accounts_screen.dart` (Chats I operate on other devices: scopes, hours), `markdown_viewer.dart` (Edit → Save), `chat/agent_hub.dart` (hub file saves) | `cmd/covey-core/mcp_server.go` (protocol, `covey mcp`, `mcp config`, `mode`, `browser-endpoint`), `mcp_tools.go`, `mcp_browser.go` (browser sessions, port forwards), `mcp_context.go` (instructions, resources, `agent_rules`), `operate_agent.go` (grant issue, exposer), `internal/opgrant` (tokens), `internal/server/operate.go` (`/v1/operate*`), `internal/cdp` (CDP client, tabs), `internal/browserhost` (Linux headless browser), `internal/agentchat/{ask,hub_edit,operator_grant}.go`; other MCP servers on demand and per project: `internal/mcpgate`, `mcp_gate.go`; the add-on, `covey mcp connect` and keys: `program_mcp.go`, `mcp_setup.go`, `mcp_connect.dart`; see `docs/COVEY_MCP.md` | `TerminalBrowser.kt` (`/covey/` tabs and layout API on the CDP bridge) |
| Agent CLI updates (holds, "N updates" line, unmetered-only installs, LAN copies between paired devices) | `chat/tool_updates.dart` (line + sheet), `chat/chat_list.dart` (header button), `chat/chat_client.dart` (`/updates` calls) | `internal/toolupdate` (`registry.go` tools and kinds, `hold.go` self-update holds, `network*.go` metered decision, `manager.go` check/update/auto, `share.go` LAN bundles + debs with XXH64, `api.go` `/v1/chat/updates`), `cmd/covey-core/toolupdate.go` (wiring, busy chats, LAN peer dialer) | `NetworkState.kt` (`STATE/metered.json`) |
| Alerts from devices (Agents → bell) and instant start | `device_alerts.dart` (follow/pause/stop), `core/app_cache.dart` (last Home and devices), `chat/quick_chats.dart`, `home_actions.dart` | `internal/agentwatch` (subscriptions, removal of old hooks), `internal/alerts`, `internal/server/agents.go` + `alerts.go`, `cmd/covey-core/agents_cmd.go`, `notify_cmd.go`, `alerts_agent.go` (outbox to followers), `chat_snapshot.go` (chat socket snapshot), `app_cache.go` | `AgentAlerts.kt` (notification with choice buttons), `AgentAnswerReceiver.kt` (buttons and inline reply) |
| Find a device (ring, notify, vibrate) | `device_ring.dart` (Find button, Home sheet), `remote_files.dart`, `home_dashboard.dart` | `internal/ring`, `internal/server/ring.go` (`POST /v1/ring`), `cmd/covey-core/ring_cmd.go` (`covey ring`), `ring_desktop_linux.go` | `DeviceRing.kt` (inbox watcher, alarm at full volume, hardware-button stop, `RingActivity`) |
| Covey traffic card (Covey-only bytes by service, transport, link; 24 h / 7 d; activity dots; totals reset; red warning for relay above 500 KiB/s on metered data) | `covey_traffic_card.dart`, `terminal_traffic.dart` (terminal programs now), `home_dashboard.dart` (reads `covey netstats`) | `internal/netstats` (meters, per-process files, boot totals, terminal share, `activity.go`, hourly `history.go` with the owner's reset), `cmd/covey-core/netstats_cmd.go` (`netstats reset`, metered flag via `toolupdate.MeteredNow`, + agent hourly sampler), `netstats_procs.go` (Linux terminal programs via ss), `internal/server/server.go` (service per request), transport providers (dial meters), `spikes/tsnet/traffic.go` (tsnet node, SOCKS, Tailscale SSH) | `LanCoordinator.kt` (answers the agent's UID traffic request), `ResourceUsage.kt` (terminal connections with Root) |
| Wake on demand (push wakes) | `relay_screen.dart` (switch), `wiki_screen.dart` (device behavior) | `cmd/covey-core/relay_doze.go`, `agent_relay.go`, `push_gateway.go`, `internal/push` (FCM sender), `relay/src/push.rs` (tokens, rate limits) | `PushWake.kt` (Firebase service and partial wake lock), `LanCoordinator.kt` (agent relay connection event) |
| Updates, migrations | `app_updates.dart`, `changelog.dart`, `update_migrations.dart` (foreground update screen), `device_software.dart` (peer upgrade, app, ghost mode) | `internal/migrate`, `cmd/covey-core/app_update.go`, `migrate_cmd.go`, `peer_maintain.go` + `internal/bootstrap/maintain.go` (Linux peer upgrade/ghost over Agent SSH) | `AppUpdates.kt`, `GoBinaryManager.kt` |
| Linux desktop shell and tray | `../core/linux_shell.dart`, `linux_tray_settings.dart` | `internal/linuxtray`, `cmd/covey-core/tray_linux.go` | — |

User-facing release notes go in `app/assets/CHANGELOG.md` (Unreleased). Tier, permission
and connection-strategy changes also go in the built-in wiki (`wiki_screen.dart`).

## Build, test and release

- Go checks: `bash scripts/check.sh` (gofmt, vet, race tests, build, this map's sync check).
- Flutter: `cd app && flutter analyze && flutter test`; widget tests in `app/test`.
- Android native core: `scripts/build_android_core.sh`; add-on programs: `scripts/build_core.sh`, packages: `scripts/build_addons.sh`.
  Release verification: `scripts/verify_release_apks.py`. CI: `.github/workflows/`.
- Device and network end-to-end scripts: `scripts/*_e2e.py`, `test/integration`.

## Keeping this map current

- Start every new source file with a one-sentence comment that says what it is for
  (Go: `// Package x …` or a file comment above `package`; Dart `///`; Kotlin `/** */`;
  scripts a `#` line or docstring). The index uses that sentence.
- The pre-commit hook regenerates the index and stages it. Enable it once per clone with
  `git config core.hooksPath .githooks`. Without the hook, run
  `python3 scripts/gen_project_map.py`; `scripts/check.sh` (and CI) fail on a stale map.
- Edit the overview above by hand when an area moves or a new one appears.

<!-- generated:index — scripts/gen_project_map.py rewrites everything below -->

## File index

One line per tracked source file: the first sentence of its header comment, then its
main declarations. Go tests are counted per package. `(no header)` marks a file whose
first comment does not describe it yet; adding one improves this map.

### (repository root)

- `AGENTS.md` — Covey workspace rules
- `CONTRIBUTING.md` — Contributing to Covey
- `Covey_Final_Termux_Agent_Plan_v4.md` — Covey — Final Modular Super-App Build Specification (v4, Termux-first)
- `README.md` — Covey

### `.github/workflows/`

- `ci.yml` — CI
- `release.yml` — Release

### `app/`

- `README.md` — Covey interface
- `pubspec.yaml` — covey

### `app/android/`

- `build.gradle.kts` — (no header)
- `settings.gradle.kts` — (no header)

### `app/android/app/`

- `build.gradle.kts` — (no header)

### `app/android/app/src/main/kotlin/com/afzaltahir/covey/`

- `AddonEntries.kt` — What Android itself lists for Covey (share sheet, Accessibility, notification categories) follows the add-ons that are on. · AddonEntries
- `AgentAlerts.kt` — Shows agent alerts from subscribed devices, with buttons for the agent's choices and an inline reply that answer into its pane. · AgentAlerts, AnswerAction
- `AgentAnswerReceiver.kt` — Sends an answer from an agent alert's button or inline reply to the device that sent it. · AgentAnswerReceiver
- `AndroidAgent.kt` — The agent and its network adapters outlive the activity while a holder needs them. · AndroidAgent
- `AndroidWifiTethering.kt` — (no header) · AndroidWifiTethering
- `AppBackup.kt` — Backs up and restores Covey's own data (identity, pairings, settings, vaults, shares, sync and private network state) with the Go core's encrypted `app-backup` format, s… · AppBackup
- `AppUpdates.kt` — (no header) · AppUpdates
- `BackgroundService.kt` — Pure decision helper for whether [BackgroundService] (and its persistent "Covey is online" notification) should run right now. · BackgroundService
- `BatterySnapshot.kt` — Observes Android's existing battery broadcast and exposes it to the native Covey agent. · BatterySnapshot
- `CloudDictation.kt` — Records one spoken message for AI transcription (Live mode's Roman Urdu, which Android's own recognizers do not offer): it stops by itself once the speaker pauses, encod… · CloudDictation
- `CoreRuntime.kt` — Only a fixed, packaged executable; no shell and no privileged process. · CoreRuntime
- `CoveySpeaker.kt` — Reads text aloud for Covey with Android's text-to-speech: agent chat progress, questions and summaries (Agents tab, Live mode) and agents' `speak` requests. · CoveySpeaker
- `CoveyStatus.kt` — One ongoing notification for every long-running Covey service: staying online for paired devices, SSH and Tailscale, background Termux tabs, the SOCKS5 proxy and file tr… · CoveyStatus
- `DesktopAccessibilityService.kt` — Opt-in remote desktop control for phones without Root or Shizuku. · DesktopAccessibilityService
- `DesktopAudioShare.kt` — Shares what apps on this phone play (Android 10+ playback capture, through the screen-sharing grant) as Opus, 48 kHz stereo. · DesktopAudioShare
- `DesktopCaptureActivity.kt` — Invisible activity that asks Android for screen capture. · DesktopCaptureActivity
- `DesktopHost.kt` — Shares this phone's screen with paired devices. · DesktopHost
- `DesktopHostService.kt` — Foreground service that owns the screen capture while a paired device views this phone. · DesktopHostService
- `DesktopViewer.kt` — Remote desktop viewer. · DesktopViewer
- `DetachedTerminal.kt` — Launches in the app's original UID, groups and sandbox through a compatible su. · DetachedTerminal
- `DevScreenshot.kt` — Developer Mode screenshots through PixelCopy of Flutter's SurfaceView (or its TextureView's bitmap), which reads what the display shows, because Flutter's RepaintBoundar… · DevScreenshot
- `DeviceRing.kt` — Rings, notifies or vibrates this phone when a paired device asks (to find it), raising the alarm volume to full even in silent mode; any hardware button stops it. · DeviceRing, DeviceRingReceiver, RingActivity
- `DeviceSettings.kt` — Permission opt-ins and execution-mode settings. · DeviceSettings
- `DirectLinkController.kt` — Manages 5GHz/6GHz Wi-Fi 6 LocalOnlyHotspot and Wi-Fi Direct (P2P GO) setup on Android, cleanly respecting Root -> Shizuku -> Standard Android API privilege tiers, plus a… · DirectLinkController
- `DocumentsGateway.kt` — Authenticated, read-only loopback adapter for the packaged Go file provider. · DocumentsGateway
- `GoBinaryManager.kt` — Resolves, hot-swaps, verifies (XXH64 + version probe), and cleans up superseded Go core binaries on Android so debug builds can swap Go binaries cleanly. · GoBinaryManager
- `HubKeystore.kt` — The Agent Hub credential store's Android Keystore keys: the device key kept wrapped by a hardware-backed Keystore key and handed to the agent on stdin, and the fingerpri… · HubKeystore
- `InputServer.kt` — Remote desktop input injector for the Root and Shizuku tiers. · InputServer
- `KeepAwake.kt` — Holds a partial wake lock while Wake on demand has the phone awake, while "Stay reachable offline" serves a LAN without internet, or (with Wi-Fi locks) while Covey moves… · KeepAwake
- `LanCoordinator.kt` — Whether [LanCoordinator] should wait briefly before stopping the running agent after UI visibility and background holders both drop. · LanCoordinator
- `LauncherIcon.kt` — The launcher icon can follow the app theme: each variant is an activity-alias, and exactly one is enabled. · LauncherIcon
- `LocalFiles.kt` — (no header) · LocalFiles
- `LocalTerminal.kt` — Multi-session local PTY shell manager (fish / bash / sh) targeting the app-private terminal prefix. · LocalTerminal
- `MainActivity.kt` — (no header) · MainActivity
- `MediaPlayerActivity.kt` — Built-in video and audio player. · MediaPlayerActivity
- `MulticastWindow.kt` — Holds Android's Wi-Fi multicast lock only while a core command is looking for peers. · MulticastWindow
- `NetworkState.kt` — Publishes whether Android's default network is metered (STATE/metered.json) for the Covey agent, which updates coding-agent CLIs only on unmetered networks. · NetworkState
- `OpusPlayer.kt` — Plays a remote desktop's Opus stream (48 kHz stereo, 20 ms packets) with the platform decoder and a low-latency AudioTrack. · OpusPlayer
- `ParakeetSpeech.kt` — On-device speech-to-text with NVIDIA Parakeet TDT 0.6B v3 (CC-BY-4.0 weights) in Google's int8 LiteRT conversion. · ParakeetModel, ParakeetFeatures, ParakeetTokenizer, ParakeetEngine, ParakeetDictation
- `PdfDocuments.kt` — Renders PDF pages with the platform PdfRenderer. · PdfDocuments
- `PermissionManager.kt` — Audits Android runtime/special permissions across Standard, Shizuku, and Root modes. · PermissionManager
- `ProcessGatewayVpn.kt` — Opt-in userspace gateway for Covey's own Android UID, with protected upstream sockets. · ProcessGatewayVpn, ProcessGatewayRoot
- `ProxyService.kt` — The screen and proxy service share one node, socket and Tailscale identity. · AndroidTailnet, ProxyService
- `PushWake.kt` — Wake on demand: gives the agent this phone's push token and turns push wakes into agent wakes. · PushWake, CoveyPushService
- `ResourceUsage.kt` — Samples only this Android UID, when the visible Home screen requests status. · ResourceUsage
- `RomanHindi.kt` — Offline Devanagari → Roman Urdu conversion, so Android's on-device Hindi recognizer (spoken Hindi and Urdu are the same everyday language) can type Roman Urdu without th… · RomanHindi
- `RomanUrdu.kt` — Offline Urdu-script → Roman Urdu conversion for voice typing (in-app and the Covey Voice keyboard). · RomanUrdu
- `SelfAdb.kt` — Local ADB: keeps Android's adbd on 127.0.0.1:5555 for Covey's own Termux, so `adb devices` and `flutter run` work on the phone after a reboot without opening Wireless de… · SelfAdb, SelfAdbReceiver
- `ShareFiles.kt` — A share target hands Flutter a URI, then stages its content only after Send. · ShareFiles
- `ShellUserServer.kt` — Runs `shudo` commands from Covey's own Termux as Android's shell user, through Covey's Shizuku grant, root or Local ADB, over a private Unix socket. · ShellUserServer
- `SpeechTyping.kt` — Voice typing for the Terminal keyboard through Android's speech recognizer. · SpeechTyping
- `StaleAgents.kt` — Agents of an updated or uninstalled Covey install can survive an app stop or uninstall on some devices and keep the agent port. · StaleAgents
- `StartReceiver.kt` — Brings the agent back after the phone restarts or Covey is updated. · StartReceiver
- `TailnetCoordinator.kt` — Own app node only. · TailnetCoordinator
- `TerminalBrowser.kt` — The terminal's browser: WebView tabs that the user can watch, hide or use in the pane above a local terminal tab (one tab, or two side by side or stacked), and that CLI… · TerminalBrowser, BrowserPane, BrowserError, BrowserTabs, BrowserHttp, BrowserPlatformView, CdpBridge
- `TerminalService.kt` — Keeps Android from reclaiming the app while the user has live tmux tabs. · TerminalService
- `TermuxBackup.kt` — (no header) · TermuxBackup
- `TermuxBootstrap.kt` — Ensures the app-private Termux environment has a verified base bootstrap, default shells/tools (fish, tmux, openssh, starship, fastfetch), and configs. · TermuxBootstrap
- `TermuxPaths.kt` — Termux's folders inside Covey, which installs as com.termux so they match the paths compiled into Termux packages. · TermuxPaths
- `TransferService.kt` — Foreground lifetime for user-started file transfers. · TransferService
- `UninstallGuard.kt` — Protect from uninstall: an opt-in device admin with no policies, so Android refuses to uninstall Covey (and its Termux, packages and code) until the owner turns it off. · CoveyDeviceAdmin, UninstallGuard
- `WireguardCoordinator.kt` — Own app-only WireGuard tunnel (netstack userspace, never VpnService / system default route). · WireguardCoordinator

### `app/android/app/src/main/kotlin/com/termux/app/`

- `TermuxOpenReceiver.kt` — Termux's termux-open receiver and com.termux.files content provider, ported from termux-app so the unmodified termux-tools scripts (termux-open, xdg-open) work. · TermuxOpenReceiver

### `app/android/app/src/test/kotlin/com/afzaltahir/covey/`

- tests: `AgentAlertsTest.kt`, `AndroidWifiTetheringTest.kt`, `BrowserTabsTest.kt`, `CdpBridgeTest.kt`, `KeepAwakeTest.kt`, `MulticastWindowTest.kt`, `NetworkStateTest.kt`, `RomanHindiTest.kt`, `RomanUrduTest.kt`, `ShellUserServerTest.kt`, `StaleAgentsTest.kt`, `TermuxPathsTest.kt`, `WorkspaceProcessesTest.kt`

### `app/android/app/src/test/kotlin/com/termux/app/`

- tests: `TermuxOpenReceiverTest.kt`

### `app/assets/`

- `CHANGELOG.md` — Covey changelog

### `app/assets/keyboard_skins/`

- `GUIDE.md` — Covey keyboard skins (format 1)

### `app/integration_test/`

- tests: `sync_modes_test.dart`

### `app/lib/`

- `main.dart` — (no header) · CoveyApp, BridgeHome

### `app/lib/core/`

- `app_cache.dart` — What the app last showed, kept by the Covey agent (`covey-core app-cache`) so a freshly started app shows its devices, routes and status at once and refreshes them behin… · AppCache
- `bridge.dart` — (no header) · TerminalDirectories, CoreBridge, TransferProgressCallback, FileTransferCommands, LocalTerminalLink, LocalCore
- `debug_trace.dart` — (no header) · DebugTraceEntry, DebugTrace, DebugNavigatorObserver
- `dev_server.dart` — Developer Mode's in-app server: on a private Unix socket in Covey's state folder it reports errors and console output and inspects and drives the screens through the sem… · DevServer
- `formatters.dart` — Shared byte-size, transfer-rate, path-shortening and relative-time formatters used across Covey's Flutter screens.
- `links.dart` — Which links (ways to reach other devices besides the local network) a device has: Covey's own three when their add-ons are on, and those of plugins with their names. · DeviceLinks
- `linux_shell.dart` — Linux desktop integration: pages requested by the tray indicator (or `--page=`), the tray itself, self-updates and terminal resource use. · LinuxShell, LinuxResourceSampler
- `screen_cache.dart` — What a screen last loaded, kept per core while the app runs. · ScreenCache
- `ui_helpers.dart` — Shared modal sheet, confirmation dialog, text prompt dialog, auto-dismissing notice and plain error text helpers enforcing Covey's UI/UX rules in one place. · LateProgress, EnterSubmitField
- `window_effects.dart` — Pauses Covey's visual effects while the window or activity lacks focus. · WindowEffects

### `app/lib/features/`

- `access_screen.dart` — One place for what paired devices may do here: groups (where a device is placed when it pairs) and tags with ACL rules (for many devices at once). · AccessScreen
- `acl_screen.dart` — (no header) · AclScreen
- `addon_store.dart` — The Add-ons store: everything the repositories offer with Install, Update and Remove, what is installed, and one page for each add-on or plugin with its extras and setti… · AddonStore, StoreScreen, StoreItemScreen
- `addons.dart` — Per-device service choices shared by the shell, settings, nested extensions and deep links. · Addons, ChooseAgentsButton, AddonsScreen, AddonSwitchCard, DownloadRow
- `agent_actions.dart` — (no header) · AgentActionsScreen
- `amoled_editor.dart` — (no header) · AmoledThemeEditor
- `app_backup.dart` — Backs up Covey's own data (identity, pairings, access rules, SSH logins, settings, vault list and password vaults, shares, sync and private network state) to one encrypt… · _BackupDialog, _BackupDialogState, _RestoreDialog, _RestoreDialogState
- `app_updates.dart` — (no header) · AppUpdates
- `appearance.dart` — (no header) · AmoledStyleConfig, MatteArtItem, AppearanceSurface
- `changelog.dart` — (no header) · ChangelogRelease, Changelog, ChangelogView, ChangelogScreen, WhatsNew
- `circuit_theme.dart` — Circuit: a dark, precise console look for Covey (docs/THEME_CIRCUIT.md). · CircuitPalette, CircuitConfig, CircuitBackdrop, CircuitBackdropState, CoveyHaptics, CircuitHapticsOptOut, CircuitTapHaptics
- `connections_hub.dart` — (no header) · ConnectionsHub
- `covey_keyboard.dart` — Covey's own keyboard for every text box in the app (Termux keeps its terminal keyboard). · CoveyKeySink, CoveyKeyboardService, KeyboardBackHandler, CoveyKeyboardScope, CoveyKeyboard
- `covey_keyboard_settings.dart` — App-wide Covey keyboard settings screen (layout, sizing, haptics, sound, voice typing, decoration, and key/gesture mappings), shared between Global Settings, the 123+ /… · CoveyKeyboardSettingsScreen
- `covey_mark.dart` — The launcher's covey of machines, drawn at app-bar size. · CoveyMark, LauncherIcon
- `covey_traffic_card.dart` — Compact Home card with Covey's own traffic (tsnet, Covey, terminal with SSH, files) by service, transport or link, a totals reset, and a red warning for heavy relay traf… · TrafficView, TrafficRow, TrafficActivity, CoveyTrafficCard, ActivityDot
- `debug_log_screen.dart` — Displays captured runtime errors, screen transitions, and transport/link flows recorded while Global `debug_mode` is enabled. · DebugLogScreen
- `device_access.dart` — What a paired device may use on this device, in plain words. · DeviceAccessCard
- `device_addresses.dart` — Advertisements never authenticate a device. · DeviceAddresses
- `device_alerts.dart` — Chats from devices: per paired device, whether its agent chats show here (Agents tab and Home) and alert this device, only the chats started here, or nothing (hidden loc… · DeviceChats, DeviceAlertsScreen
- `device_groups.dart` — Plain-words names for the access scopes a group (or a device) can hold. · DeviceGroup, DeviceGroups, DeviceGroupsScreen
- `device_introduce.dart` — On a paired device's page: pair that device with another of my devices through this one, so the two need no invitation. · DeviceIntroduceCard
- `device_kind.dart` — The kind a paired device reports (a Server Agent: a full Covey agent without a UI that may also relay) and the label and icon Covey shows for it.
- `device_ring.dart` — Ring, notify or vibrate a paired device (to find it or get attention), from its details page or from Home. · RingMode, DeviceRingButton
- `device_software.dart` — This device's app and Go core, read once per launch. · LocalSoftware, DeviceSoftwareCard
- `device_status.dart` — (no header) · DeviceBattery, DeviceBatteryLabel, BatteryGlyph
- `file_browser_widgets.dart` — Shared file browser primitives (view-mode toggle, selection toggle, media grid, path breadcrumbs, empty-folder state, and entry sorting) reused across Files, Vaults, Rem… · FileViewToggleButton, FileSelectionToggleButton, FileMediaGridView, FileBreadcrumbBar, FileEmptyView
- `folder_exclusions.dart` — Lazy, exact-path exclusions, shared by local copy/move and network pulls. · FolderExclusions
- `folder_name_dialog.dart` — (no header) · FolderNameDialog, TextPromptDialog
- `folder_pair_sync.dart` — (no header) · SyncLocation, FolderPairSync
- `guest_files.dart` — (no header) · GuestFilesScreen
- `home_actions.dart` — Home's one app-bar action: a "More" menu with Find a device and the "Stay reachable offline" switch, so the bar keeps to Networks, Settings and this menu on a phone. · HomeMoreMenu
- `home_dashboard.dart` — (no header) · QuickTerminal, HomeDashboard
- `incoming_pair.dart` — Asks whether a device that wants to pair is the right one, and whether it may use files here. · IncomingPairDialog
- `keyboard_decoration.dart` — Light effects for Covey's keyboards (static color, RGB borders, breathing, shine, lighting patterns, spider-web, broken-glass and spill key textures), the terminal windo… · KeyboardLightDirection, KeyboardLightPattern, KeyboardLightEffect, KeyboardKeyTexture, KeyboardDecor, KeyboardDecorService, KeyboardSkinStyle, KeyboardDecorFrame, KeyBorderDecoration, TerminalWindowDecoration +5
- `keyboard_skin.dart` — Covey keyboard skins (format 1, assets/keyboard_skins/GUIDE.md): JSON parsing and validation, the per-key expression compiler, the SVG path parser and the keycap texture… · SkinKeyContext, SkinExpr, SkinColor, SkinFill, SkinLight, SkinTextureLayer, SkinTexture, KeyboardSkin
- `keyboard_skin_store.dart` — Keyboard skins on this device: the bundled examples plus the JSON files in the skin folder, read once, cached by size and time, and written atomically. · KeyboardSkinStore
- `linux_tray_settings.dart` — Under the Tray icon add-on (Linux): what this desktop is missing to show the icon, if anything. · LinuxTrayHint, LinuxWindowSettings, LinuxWindowOpacity, LinuxTerminalSettings
- `local_terminal.dart` — (no header) · TerminalSystemStats, TerminalKeyboardConfig, TerminalWorkspaceScope, LocalTerminalScreen, UnexpectedKeyboardLayer, LocalTerminalScreenState, UnexpectedTextKeyboard
- `markdown_viewer.dart` — A full-screen Markdown viewer shared by agent chats, the file manager and the Agent Hub: rendered by default, Source on a tap, an outline that jumps to headings, copy an… · MarkdownText, MarkdownViewerScreen
- `matte_editor.dart` — (no header) · MatteThemeEditor
- `mcp_connect.dart` — Connecting coding agents to Covey's MCP server: the entry for an agent that starts programs (VS Code, Cursor, any CLI), and keys for one that needs an address instead. · McpConnect
- `media_viewer.dart` — (no header) · MediaKind, MediaUrls, MediaItem, PhotoViewer, PdfViewer, MediaGridTile
- `modules.dart` — Defines primary workspace destinations and the local navigation preference shared by both shells. · WorkspaceModule, ModuleAction
- `monitor.dart` — CPU, memory and GPU use of this device or a paired one that allows it, read only while the screen is in view. · MonitorScreen
- `network_card.dart` — (no header) · NetworkLayer, NetworkCard
- `network_rules.dart` — What the owner allows of what is installed. · NetworkRules
- `network_setup_settings.dart` — (no header) · NetworkSetupMode, NetworkSetupPolicy, NetworkSetupSettings
- `packages.dart` — The signed packages on this device (add-on programs, helpers, files for setting up computers): what is installed, and how to get one from a file or a paired device. · PackageScreen
- `pair_dialog.dart` — (no header) · PairInvitationDetails, SharedInvitation, SharePairInvitationDialog, PairInvitationResult, PairInvitationDialog
- `path_text.dart` — PathText: a folder path on one line that drops leading folders ("…/mine/covey") rather than its end, so the folder you are in always shows. · PathText
- `peer_link_badge.dart` — PeerLinkBadge: a small colour-coded chip (LAN, Tailscale, DERP, Relay…) showing the link a terminal or file manager is using to reach a paired device, read live from the… · PeerLink, PeerLinkReader, PeerLinkBadge
- `permission_wizard.dart` — [status] without the rows of [unusedPermissionIds]. · PermissionWizardDialog
- `phone_files.dart` — (no header) · FileManager
- `preset_editor.dart` — What a computer gets when Covey is installed on it from here: the choice in the setup form, and the editor for its add-ons, plugins and their settings, which can be save… · PresetChoice, PresetField, PresetEditor
- `process_network.dart` — Configures Covey's managed shell and agent traffic and shows the active platform backend. · ProcessNetworkScreen
- `public_shares.dart` — Read-only HTTP/FTP sharing of individual files and folders with devices that are not paired. · PublicShareApi, PublicShareState, PublicSharesScreen
- `quick_share.dart` — (no header) · QuickShare
- `read_aloud.dart` — Read aloud: Covey speaks agent chats (progress notes, questions and complete replies) and agents' `speak` requests, in English or Roman Urdu (Android text-to-speech; spd… · ReadAloudConfig, ReadAloud, ChatReader, ReadAloudSettings
- `registry.dart` — (no header) · DeviceFeature, RemoteFilesFeature, FeatureRegistry
- `relay_screen.dart` — Optional Covey relay servers (docs/RELAY.md). · RelayScreen
- `remote_desktop.dart` — Feature advertised by hosts that can share their screen. · DesktopViewSettings, RemoteDesktopScreen, DesktopHostSettings
- `remote_files.dart` — The client transport (`--transport`) for a route a `resolve` reading reports. · DeviceDetail, FileBrowser
- `remote_stream.dart` — Streams paired-device files to players through `covey-core stream-serve` (Range requests, a small read-ahead buffer) and saves a whole file on request. · StreamStatus, StreamControl, RemoteStreamServer, RemoteFile, StreamPlayerScreen
- `repositories.dart` — The repositories add-ons and plugins come from: Covey's own and any number the owner adds, each shown with its name, address and number of packages before it is trusted. · RepositoriesScreen
- `restart_countdown.dart` — Pausable countdown dialog and watcher shown before Covey restarts so the user can save work, adjust the timeout slider, pause, defer, or restart immediately. · RestartCountdownDialog, RestartCountdownWatcher
- `server_addons.dart` — The services a paired Server Agent runs: they follow this and other devices' add-ons, and the owner can change them here. · ServerAddonRows, ServerAddonsScreen
- `server_sync_screen.dart` — Global Settings → Sync screen: chooses which items (Agent Hub docs, MCP servers, zero-knowledge encrypted secrets and unmetered Wi-Fi) auto-sync to the configured Covey… · ServerSyncScreen
- `settings_screen.dart` — (no header) · SettingsScreen
- `settings_section.dart` — A titled group of settings: an icon chip and heading above one rounded card. · SettingsSection
- `ssh_bootstrap.dart` — (no header) · SshAgentMaintenance, SshBootstrapDialog
- `ssh_credentials_fields.dart` — (no header) · SshCredentialsFields
- `ssh_hosts.dart` — Saved SSH identity and account; secrets live only for this screen/session. · SshHostScreen
- `ssh_key_picker.dart` — Lets the user pick an SSH private key from Termux ~/.ssh, Termux Home, or Android/device storage. · _SshKeyPickerDialog, _SshKeyPickerDialogState
- `ssh_names.dart` — SSH names: `ssh NAME`, `ssh NAME.covey` and `covey ssh NAME` reach a paired device through the Covey agent, without Tailscale or DNS. · SshNames, ExternalTerminal, SshNameSettings, PeerSshNameTile
- `ssh_transport_picker.dart` — Renders the available SSH transport choices consistently across SSH screens. · SshTransportSelector
- `sync_screen.dart` — (no header) · SyncFolderSelection, SyncedFolderIcon, SyncScreen
- `system_stats.dart` — This device's CPU, RAM and GPU use, sampled while a screen shows it, and the slim band that shows it with keyboard and tmux buttons in the gesture-navigation strip below… · SystemStatsService, BandPlace, NavBandButton, NavBand, SystemStatsMeters
- `tailnet_device_picker.dart` — (no header) · TailnetDevicePicker
- `tailnet_panel.dart` — Network settings and status panel for Tailscale (app-private tsnet or system tailscaled). · TailnetPanel
- `terminal_bell_scanner.dart` — Finds the bells in terminal output that is held instead of drawn, so they still alert. · TerminalBellScanner
- `terminal_browser.dart` — The browser pane above the Android terminal's local tabs. · TerminalBrowserController, TerminalBrowserSplit, BrowserTab
- `terminal_copy_mode.dart` — Notices when tmux (local, or another tmux running over SSH inside it) is in copy mode and shows how to move, select, copy and paste; also keeps touch from starting the t… · TerminalCopyModeWatcher, TmuxCopyModeHint
- `terminal_font.dart` — The terminal font: JetBrainsMono Nerd Font, matching the laptop's Alacritty, bundled in Regular, Bold, Italic and Bold Italic, with a symbols fallback.
- `terminal_traffic.dart` — Terminal traffic: programs in Covey's terminal using the network now, and the terminal's totals for 24 hours or 7 days. · TerminalProgram, TerminalRates, TerminalTrafficScreen
- `terminal_voice.dart` — (no header) · VoiceTypingResult, VoiceTypingSheet, ParakeetModelTile, KeyboardVoiceSettings, RomanVoiceSettings
- `termux_backup_dialog.dart` — Selection specification returned by [showTermuxBackupDialog]. · TermuxBackupSelection
- `theme_plugins.dart` — Appearance extensions supply the theme picker, palette factory and optional editor in one place. · ThemeEditor, ThemeBindings, ThemePlugin, ThemePack
- `traffic_details.dart` — (no header) · TrafficDetails
- `traffic_light.dart` — (no header) · TrafficLightLevel, TrafficLightDot, TrafficLightPill
- `update_migrations.dart` — Finishes an app update in the foreground before Covey opens: the state migrations and, on Android, carrying the installed Termux forward to the new APK. · UpdateGate
- `vaults.dart` — Unlocked vault keys stay in this process only and are dropped after [idleLock] without vault activity, on Lock, or when the app exits. · VaultSession, VaultApi, LocalPathPicker, VaultsScreen, VaultBrowser
- `wiki_screen.dart` — Built-in architecture, permissions, battery/efficiency, and runtime binary guide. · WikiScreen

### `app/lib/features/chat/`

- `accounts_screen.dart` — Agents: one device's agent accounts (this one or a paired one; on the Agents tab this device's plus the seat Hub's, each Hub seat one tap from "Own here" unless a chat o… · AccountsScreen, SigninNeeded, SigninDialog
- `agent_hub.dart` — The Agent Hub (Agents tab): one device's shared agent rules, memories, guides, MCP servers, credential names and temporary sessions, as a section list on phones and rail… · HubSection, AgentHubScreen
- `agent_tiles.dart` — New chat's agent picker: reuses the shared ProfileLimitTile and ProfileGroupStrip widgets to show every sign-in grouped by profile workspace with all its limit windows a… · AgentTarget, ModelLists, TargetModelChips, AgentTiles
- `agents_style.dart` — Visual tokens for the Agents tab. · ChatAttentionOutline, AgentsPalette, AgentsPill, AgentsSectionHeader, AgentsCard, PaneResizeHandle, AgentsSearchField
- `agents_tab.dart` — The Agents tab manages the Agent Hub, CLI updates and account seats across paired devices. · AgentsTab
- `agents_transfer.dart` — Export agents and Import agents: this device's agent seats, profiles and credentials as one file under a passphrase, and back (also from an old Covey's data folder). · AgentsTransferClient
- `answer_timer.dart` — The countdown on an attended question: how long until Covey answers it with the recommended option, or that the question waits because the owner started to answer. · AnswerTimer
- `background_chats.dart` — Background chats an agent started from a chat: the app-bar button with their count and state, the sheet that opens, keeps or deletes them, and Stop everything, which nam… · BackgroundChatsButton, BackgroundChatsSheet
- `chat_attachments.dart` — Agent chat attachments in the app: files waiting in the message box (thumbnails, upload progress, remove), the files a sent message carried (image previews fetched from… · PendingFile, AttachmentStrip, SentFiles, MentionList
- `chat_client.dart` — Client for the Covey agent's chat API on its private socket (STATE/chat.sock): this device's chats directly and a paired device's through `/peer/<id>/`, kept in sync by… · ChatPresence, ChatError, RequestLists, ChatClient, ChatThread, ChatHost, ChatSnapshot
- `chat_controls.dart` — A chat's settings sheets: CPU (default or least), Loop (message after each turn, done signal, how Covey calls you), On errors (retries and the alert when they run out),… · CpuSheet, LoopSheet, RetrySheet, UsageSheet, ChatContextSheet, InstructionsView, SigninsSheet
- `chat_device_stats.dart` — Shows the CPU, RAM and GPU use of the device an agent chat runs on inside the empty message box, refreshed at the interval chosen in Settings → Agent chats. · ChatDeviceStatsHint, ChatStatsSettings
- `chat_files.dart` — Files for agent chats: picking one (Android's document picker or the desktop's), reading files and images copied to the clipboard (Android's clipboard, Wayland's wl-past… · LocalFile, ChatFiles
- `chat_keys.dart` — tmux-style keys for the Agents tab on a hardware keyboard: Ctrl+B prefix commands, Ctrl+D close and the chat picker. · ChatKey, ChatKeyCommand, ChatPrefixKeys, ChatPrefixHint, ChatPickEntry
- `chat_limits_panel.dart` — Shared profile-limits and profile-workspace widgets used across the laptop sidebar, phone Agents tab, New chat, Switch/manage sign-ins, and Accounts: every profile's lim… · OtherModelLimitsToggle, WorkspaceChipStrip, ProfileGroupStrip, HostChipStrip, LimitDetailBar, ChatProfileActions, ProfileGroupSectionHeader, ProfileLimitWindow, ProfileLimitsWrap, ProfileLimitTile +1
- `chat_link_target.dart` — Classifies and resolves paths and credential links tapped inside chat messages so credentials open Agent Hub and files open in their viewer or player instead of Files.
- `chat_list.dart` — Agents workspace: all ~/@Projects and @ workspaces across this device and paired devices, agent chats (needs-you, working, recent), pull-based project borrowing, usage l… · ChatOpenRequest, AgentChatsTab
- `chat_move.dart` — "Move to project…": picks another folder for a chat, which goes on there with its history, requests and saved answers.
- `chat_new.dart` — Starting a chat: the new-chat sheet (device, agent, folder, permissions, first message), the folder picker and the history of each agent's saved sessions to resume. · OpenChat, ChatDeviceField, NewChatSheet, FolderPicker, HistorySheet
- `chat_pair_editing.dart` — Adds VS Code-style paired delimiters, selection wrapping, smart backspace, and auto-indentation while typing. · ChatPairEditing
- `chat_processes.dart` — What a chat started that still runs (shells, browsers, servers, zombies): the count badge on chat rows, project tiles and Quick chats, and the sheet that shows each one'… · ChatProcessBadge, ChatProcessesSheet
- `chat_queue.dart` — Panels above a chat's composer: messages sent while the agent works that it has not read yet (edit, send now, delete), and the commands, shells and helpers still running. · QueuedMessages, RunningWork
- `chat_requests.dart` — The owner's requests in a chat's project: what they asked for and how far each is, kept current by the agents, and below them the answers to their plain questions. · RequestsChip, RequestsPanel
- `chat_thread.dart` — One agent chat: its timeline (messages, thoughts, tool steps with diffs, plans), a step viewer (beside the chat on wide screens, a sheet on phones), a dock for the agent… · HostName, ChatThreadView, ModelSheet, ModeSheet, McpSheet, CopyableMessage, CopyButton, ReadAloudButton, SelectTextButton, SelectTextPage
- `chat_usage_panel.dart` — A chat's usage at a glance: context used up to the agent's auto-compact point, each limit window with its reset, tokens and cost (the wide sidebar's panel), and the smal… · UsageRing, UsagePillPart, UsagePill, ChatUsagePanel
- `compact_size.dart` — Auto-compact size: the context size at which a chat is summarized, for one chat or for every chat on a profile (the chat's usage card and the profile's options). · CompactSizeSheet
- `covey_feedback.dart` — Covey feedback: the problems and ideas the owner or an agent wrote down on this or a paired device, with a form to add one, done/reopen toggles, deletion, and chat menti… · CoveyFeedbackScreen
- `diff_view.dart` — Unified diff rendering for edit tool calls: a file header per file with added/removed counts, hunk headers, and +/- lines tinted green and red, in monospace with horizon… · DiffLineKind, DiffLine, DiffFile, DiffView
- `folder_chat_tile.dart` — Shared project-folder tile and drill-in header for the Projects screen on both Android and laptop: shows each folder with its workspace badge, last chat title as subtitl… · FolderChatSummary, FolderChatTile, FolderChatsHeader
- `hub_card.dart` — The Agents tab's Hub card and its picker: which device owns and lends the owner's agent seats (a Server Agent when there is one), who takes over while it is down, and a… · SeatHub, HubCard
- `hub_mcp.dart` — The Agent Hub's MCP registry on the Hub screen: the strip with pending changes, a server's detail with one switch per agent config, the add/edit form and the apply sheet. · McpState, HubMcpStrip, HubMcpDetail, HubMcpEditSheet, HubMcpApplySheet
- `hub_migrate.dart` — The Agent Hub's move into one folder (~/.afzl-covey): the status card on the Hub screen and the review sheet that scans, moves (the originals are deleted once verified)… · HubMigrationCard, HubMigrateSheet
- `hub_seats.dart` — The seats a device can own from the seat Hub: the Hub's accounts this device does not hold yet (tagged so the Agents tab and New chat list them next to its own; one an o… · HubRef, HubSeatsCache
- `hub_secrets.dart` — The Agent Hub's encrypted credential store in the app: the PIN sheet (device, one chat or New chat), the set-up wizard with its recovery key, a stored credential's page… · HubSetupScreen, StoreCredentialDetail, HubActivityPage, SecretWaitCard
- `keep_reading_place.dart` — Keeps the text the owner is reading still while the newest turn of a bottom-anchored (reversed) chat list grows below it. · ReadingAnchor, KeepReadingPlace, RenderKeepReadingPlace
- `live_voice.dart` — Live mode for agent chats: hands-free talk like a voice assistant. · LiveEars, Transcriber, AndroidEars, LivePhase, LiveVoice, LivePanel
- `markdown.dart` — A small Markdown renderer for agent messages (no package dependency). · MdBlock, MdHeading, MdParagraph, MdCodeBlock, MdListItem, MdList, MdQuote, MdRule, MdTable, MdFrontMatter +3
- `new_project_sheet.dart` — New Project (Projects tab): picks a workspace (~/@Projects, an @-workspace in it, or a root the owner added such as ~/@Teresol), an optional subworkspace and a name, the… · NewProjectSheet
- `port_forward.dart` — Opens a paired device's loopback web address (http://localhost:8080 that an agent started there) on this device through `covey-core port-forward PEER PORT`, one forward… · PortForwards
- `project_inspect_sheet.dart` — Project inspector and smart multi-framework borrow sheet opened from Folder Tiles on the Agents tab. · ProjectInspectSheet
- `project_secrets_sheet.dart` — Direct project credentials, secrets, and .env file sheet opened from a project's menu icons so users can inspect, reveal, copy, or add secrets without navigating into Ag… · ProjectSecretsSheet
- `projects_screen.dart` — Pull-based project browser: browse .gitignore projects and @ workspaces on a paired lending device to borrow, or return active loans on this device. · ProjectsScreen
- `provider_mark.dart` — Provider marks for the Agents tab. · ProviderFamily, ProviderMark, AlignedTimer, ChatGlyphAnimation
- `quick_chats.dart` — The Home and Agents chat cards show cached recent chats and open the shared chat workspace. · QuickAgentChats
- `steady_order.dart` — Keeps the rows of a list in place while the owner points at it, so a click never lands on a row that just moved there. · SteadyOrder
- `tool_updates.dart` — Agent CLI and Termux updates of this device: the Tool updates row on the Agents tab and the sheet behind it (each tool installed → newest, update now, automatic on unmet… · ToolUpdates, ToolUpdatesTile, ToolUpdatesSheet
- `working_line.dart` — The live line under a working chat, like Claude Code's status: the agent's own animated glyph, a spinner verb, the turn's elapsed time and the output tokens so far, with… · WorkingLine
- `workspaces_sheet.dart` — Workspaces sheet (Projects tab): every workspace with what it holds, New workspace, Add workspace home (a folder such as ~/@Teresol beside ~/@Projects, on any device) an… · WorkspacesSheet

### `app/test/`

- tests: `addon_gates_test.dart`, `addons_test.dart`, `agent_chats_test.dart`, `agent_hub_test.dart`, `agents_transfer_test.dart`, `app_updates_test.dart`, `background_chats_test.dart`, `changelog_test.dart`, `chat_browser_test.dart`, `chat_client_reconnect_test.dart`, `chat_device_stats_test.dart`, `chat_glyph_clock_test.dart`, `chat_limits_panel_test.dart`, `chat_move_test.dart`, `chat_pair_editing_test.dart`, `chat_paths_test.dart`, `chat_presence_test.dart`, `chat_requests_test.dart`, `chat_row_actions_test.dart`, `chat_token_line_test.dart`, `circuit_theme_test.dart`, `covey_feedback_test.dart`, `covey_keyboard_test.dart`, `covey_traffic_card_test.dart`, `dev_server_test.dart`, `device_access_test.dart`, `device_alerts_test.dart`, `device_groups_test.dart`, `device_ring_test.dart`, `device_software_test.dart`, `fake_requests_client.dart`, `file_manager_batch_test.dart`, `folder_picker_test.dart`, `folder_sync_test.dart`, `home_quick_chats_test.dart`, `keep_reading_place_test.dart`, `keyboard_decoration_test.dart`, `keyboard_skin_examples_test.dart`, `keyboard_skin_store_test.dart`, `keyboard_skin_test.dart`, `launcher_icon_test.dart`, `linux_window_settings_test.dart`, `local_terminal_setup_test.dart`, `matte_night_lit_test.dart`, `matte_night_test.dart`, `mcp_servers_test.dart`, `mobile_chat_history_test.dart`, `modules_test.dart`, `new_chat_flow_test.dart`, `new_project_sheet_test.dart`, `operator_open_test.dart`, `peer_link_badge_test.dart`, `plain_error_test.dart`, `profile_models_test.dart`, `project_inspect_test.dart`, `project_secrets_sheet_test.dart`, `prompt_markdown_test.dart`, `read_aloud_live_test.dart`, `remote_stream_test.dart`, `restart_countdown_test.dart`, `roman_urdu_transcribe_test.dart`, `roman_voice_mode_test.dart`, `server_agent_test.dart`, `server_sync_screen_test.dart`, `settings_restart_test.dart`, `shared_primitives_test.dart`, `steady_order_test.dart`, `terminal_bell_scanner_test.dart`, `terminal_browser_ssh_names_test.dart`, `terminal_browser_tabs_test.dart`, `terminal_copy_mode_test.dart`, `terminal_presets_voice_test.dart`, `terminal_prompt_box_test.dart`, `terminal_status_band_test.dart`, `terminal_voice_language_test.dart`, `termux_backup_progress_test.dart`, `termux_open_manifest_test.dart`, `theme_switch_test.dart`, `tool_updates_test.dart`, `unmetered_wifi_test.dart`, `update_migrations_test.dart`, `usage_sheet_test.dart`, `vaults_public_share_test.dart`, `widget_test.dart`, `working_line_test.dart`, `workspaces_sheet_test.dart`

### `app/tool/`

- `chat_requests_preview.dart` — Shows the question box, the requests panel and the compact size on a device without an agent: flutter run -t tool/chat_requests_preview.dart (each row opens a chat). · _Scenes, _PreviewListClient, _StoreCore, _TwoPlansClient
- `live_chat_preview.dart` — Debug-only preview of an agent chat with Live mode and Read aloud, served by canned data (no agent, pairing or download), for portrait Waydroid checks: flutter run -t to… · _Client, _Thread, _ScriptEars
- `nav_band_preview.dart` — Debug-only preview of the band below Covey's keyboard (CPU/RAM/GPU meters, tmux and keyboard-switch buttons) for portrait Waydroid checks without a Termux bootstrap: flu…
- `networks_preview.dart` — Debug-only preview of ConnectionsHub (Networks → Links → Unmetered Wi-Fi) with canned data for portrait Waydroid checks: flutter run -t tool/networks_preview.dart. · _PreviewCore
- `seats_preview.dart` — Shows the Agents tab's seats, Delete seat, Export agents and Import agents on a device without an agent or a Hub: flutter run -t tool/seats_preview.dart (canned accounts… · _FilesCore, _SeatsClient
- `sync_secrets_preview.dart` — Debug-only preview of Global Settings → Covey server sync and Project Secrets & Env menu icons/sheet for portrait Waydroid checks: flutter run -t tool/sync_secrets_previ… · _PreviewCore, _PreviewChatClient, _PreviewHome, _PreviewHomeState

### `cmd/covey-core/`

Command of the Remote desktop add-on.

- `access_commands.go` — Access changes that must work without the add-on they belong to, so an owner can always take a permission back.
- `acl.go` — accessCommand reads or sets what one paired device may use on this device: access PEER the explicit grant (if any) and what is allowed now access PEER set a,b,c\|none rep… · aclSnapshot, buildACLSnapshot, aclCommand, peerTagsCommand, accessCommand, desktopAccessCommand
- `actions.go` — (no header) · localAction, remoteAction
- `activity.go` — How long this device must stay awake: open connections, sessions, working chats and what a paired device did last, which the Relay add-on and the Android app follow. · holdDurationForPath, relayActivity, activityReport, newActivity, activityListener, activityConn
- `agent_chats.go` — The Agents add-on in the background agent: the chat manager and its private socket while the add-on is on, alerts to and from paired devices, and what a chat's agent may… · activeChats, agentsService, newAgentsService, pairedIDs
- `agent_env.go` — What the background agent and an add-on's separate program have in common: the agent's flags, its store and identity, and the services each built-in add-on starts and se… · agentFlags, parseAgentFlags, directAgent, agentEnv, newAgentEnv, agentService, defaultExports, openProviders
- `agent_exec.go` — Commands and terminals on a paired device over its agent SSH stream. · runAgentSSHCommand, runAgentTerminalSession
- `agent_main.go` — agentMain runs the background agent (`covey agent …`). · resolveInterfaceCIDR, runAgent, agentMain
- `agent_relay.go` — runRelayListener serves the agent API on covey-relay streams while relay settings are enabled. · runRelayListener, runRelayListenerEvery
- `agent_service.go` — The agent's systemd user service: its state, and starting it when the app opens. · unitActive, agentServiceCommand, firstNonEmptyErr
- `agent_ssh.go` — sshPeerNames is how `ssh NAME` reaches one paired device. · slugifyPeerName, sshPeerNames, peerSSHNames, pairedSSHNames, trimCoveyHost, matchAgentSSHPeer, normalizeAgentSSHTransport, agentStreamDialer, dialAgentSSHStream, rawPeerDial +9
- `agent_wake.go` — Wake markers: files the app and CLI touch so the agent reacts at once instead of polling often. · statusInterval, agentWakeDir, touchAgentWake
- `agentchat.go` — Agent chats in the Covey agent: the chat manager with the device's agent environment (login shell on Linux, Termux on Android), the app's private socket STATE/chat.sock… · newChatManager, chatAlert, chatAlertDestinations, chatTargets, sendChatAlert, chatResolved, chatResolvedLocal, showChatAlert, chatNotice, chatLauncher +11
- `agents_cmd.go` — `covey agents`: follows a paired device's alerts (on, paused, off) and removes the terminal agent hooks older Covey versions installed; chat alerts are answered through… · agentsCommand, removeAlertHooks
- `agents_list.go` — The full-screen `covey agents` list as a pure model: chats grouped by folder under an Active section, type-to-search, folding, a menu, a selection kept in view, and line… · entKind, chatGroup, listEntry, menuItem, listMenu, listCmd, tkey, hintSpan, agentList, newAgentList +13
- `agents_new_tui.go` — Interactive New chat setup, folder browser/search, paired device switcher, accounts & limits, and link opener for the covey agents terminal UI. · newChatDraft, initNewChatDraft, quotaSummaryFor, chatLink, extractChatLinks
- `agents_screen.go` — Runs the full-screen `covey agents` list in a real terminal: raw keys, taps and wheel turns, a refresh in the background, menus for new chats and rare actions, Covey cha… · screenNext, isDirLocal, newChatRequest
- `agents_tui.go` — The home screen of `covey agents` (and `covey ai`): Covey's chats, agent CLIs running in other terminals and saved CLI sessions in one list, gathered and opened on Covey… · aiRow, agentShort, openProblem, agentsOpensPicker
- `ai_cmd.go` — `covey ai`: a picker sized for a phone's tmux pane (40 columns or fewer) that starts Claude Code, Codex, Antigravity, Qwen and other agents' own CLIs under any Covey sig… · aiOverview, aiUI, aiCommand, aiRun, terminalAgents, findAgent, signIn, signIns, agentFamily, oneLine +1
- `alert_desktop_linux.go` — Shows an alert from a paired device or a local agent chat as a Linux desktop notification: one per chat, replaced by its newer alerts and closed when the chat was answer… · desktopNotif, stopDesktopChime, handleDesktopNotifSignal, desktopConn, openCoveyPage, chatPage, needsOwner, refreshTray, desktopAlert, desktopChimeOnce +5
- `alert_desktop_other.go` — Desktop notifications are Linux-only; Android shows alerts and rings from the app (AgentAlerts.kt, DeviceRing.kt). · desktopAlert, desktopRing, desktopChimeOnce
- `alerts_agent.go` — Agent side of alerts: sends queued alerts to the devices subscribed to them over mTLS (direct routes first, then covey-relay), retries unreachable ones, and stores alert… · alertResult, postAlert, outboxItem, alertOutbox, runAlertOutbox, agentWatch, receiveAlert, trimInbox, shortID
- `android_agent_route.go` — Receives the Android app's approved LAN selection without restarting agent chats. · androidAgentRoute, readAndroidAgentRoute
- `app_backup.go` — appBackupCommand backs up and restores the app's own data (identity, pairings, settings, vaults, shares, sync and network state). · appBackupCommand, backupError, appVersionForBackup, linuxMachineID, stateInUse, openStateDB, snapshotDB, rewriteDBPaths, verifySaved, fileXXH64
- `app_cache.go` — `covey-core app-cache`: what the app last showed (identity, devices and their routes, status), kept by the agent in STATE/cache/app-cache.json so a freshly started app s… · appCachePath, appCacheEntry, readAppCache, appCacheCommand
- `app_update.go` — appUpdateCommand: app-update check\|install --dir BUNDLE [--version V] [--agent] · linuxRelease, updateCheck, appUpdateCommand, checkLinuxUpdate, bundleVersion, bundleInstallable, linuxBundleAsset, noRedirect, latestReleaseVersion, releaseAssetURL +11
- `archive.go` — archiveCommand creates (zip, tar, tar.gz) and extracts archives on local paths. · fileOpRequest, readFileOpRequest, absolute, archiveCommand, fsCommand
- `attention.go` — The chats waiting for the owner on this desktop (STATE/alerts/attention.json): the agent adds a chat when its alert needs an answer and removes it when the chat was answ… · attentionEntry, attentionPath, attentionList, attentionChange, attentionAdd, attentionRemove
- `chat_composer.go` — The terminal chat screen's message box: multi-line text with a cursor, wrapped to the width, moved and edited with the usual terminal keys, and the slash commands that m… · composer, vline, slashMatches
- `chat_markdown.go` — Basic Markdown for the terminal chat screen: headings, bullets and numbered lists, quotes, rules, fenced code, bold, italics, inline code and links, wrapped to any width… · isSafeLink, linkStyle, srune, styled, toSegs, wrapStyled, hardWrap, inline, hasPrefixRunes, isWordRune +4
- `chat_render.go` — Draws the terminal chat screen: the title, the timeline (or a menu over it), the request dock, queued messages, the working and status lines, the settings line, slash co… · statusLine, countOf, helpersText, hintRow
- `chat_screen.go` — Runs a Covey chat on the terminal through the running agent's chat API (STATE/chat.sock, or /peer/<id>/ for another device's chat), as the app's chat screen does: it sta… · chatOpen, chatSession, noticeTimer
- `chat_snapshot.go` — The chat socket's snapshot: the last overview, usage limits and tool updates each device answered, kept in memory and in STATE/cache/chat-snapshot.json, so the app shows… · snapshotEntry, chatSnapshot, newChatSnapshot, snapshotKey, teeWriter
- `chat_view.go` — The terminal chat screen as a pure model: the chat's items with live events and deltas applied, a timeline of wrapped messages, Markdown replies, collapsed thoughts and… · chatCmd, tline, cachedItem, tapSpan, chatView, newChatView, expandable, boolInt, toolMark, looksLikePath +4
- `chat_working.go` — The terminal chat screen's live lines, after the app's WorkingLine: each agent's spinner frames, Claude Code's spinner verbs, the turn's time and tokens, the command the… · framesFor, workingVerb, elapsed, twoDigits, tokenCount, workingStats, workingActivity, contextPercent, isYoloMode, isDefaultWord
- `cli_session.go` — Finds the agent CLI (Claude Code, Codex, Qwen, Antigravity, Gemini, opencode) that a Covey MCP server or statusline runs under outside a Covey chat, and registers it wit… · cliProc, cliAgentOfArgv, procArgv, findCLIAgent, cliPrintMode, cliPermissions, cliRegistration, ancestorAgent
- `desktop.go` — desktopDialArgs carries the global connection flags. · desktopDialArgs, desktopCommand, atoiOr, desktopView, splitArgs
- `desktop_attach.go` — frameRenderer decodes video in this process (Linux desktop viewer), so only small frame notifications reach the app. · frameRenderer, attachLine, attachStatus, desktopAttach
- `desktop_bus_linux.go` — The desktop app's and the tray's names on the session bus, for commands that show or refresh them. · nameOwned
- `desktop_open_linux.go` — Shows a web page in the desktop's browser for an agent, whose service has no screen of its own, and says when that did not work. · desktopOpener, openOnDesktop, openerError, withDesktopSession, addSession
- `desktop_open_other.go` — Android shows an agent's page in the chat's own browser pane, so the agent opens nothing itself. · desktopOpener
- `desktop_render_linux.go` — (no header) · newFrameRenderer
- `desktop_render_other.go` — (no header) · newFrameRenderer
- `detached_terminal.go` — (no header) · detachedTerminalCommand
- `dev_cmd.go` — `covey dev`: Developer Mode from the command line — switch it, read the app's logs and errors, inspect and drive its screens and take screenshots, on this device or on a… · devTarget, devPoint, parseDevRequest, devCommand, peerDeveloper, peerDeveloperWith, saveDevScreenshot
- `device_key.go` — The Android main agent's credential-store device key: the app unwraps it from the Android Keystore and writes it on the agent's stdin ({"hub_device_key":"<base64>"}), an… · startDeviceKey, takeDeviceKey
- `direct_upgrade.go` — Moves long-lived relay streams (Agent SSH terminals, the agent's chat proxy) to a direct route once one answers, and gives that route a longer head start on the next rac… · mtlsPeerDial, directHintPath, noteDirectWorks, directRecentlyWorked, waitForDirect
- `doctor.go` — `covey doctor [PEER] [--speed SECONDS] [--relay] [--json]`: interfaces (read without netlink where Android refuses it), the agent's LAN and advertised endpoint, Wi-Fi po… · doctorRelay, doctorPeer, doctorReport, doctorCommand, wifiPowerSave, doctorRelays, doctorPeerCheck, doctorRelayDevice, printDoctor
- `feedback_cmd.go` — `covey feedback`: the problems and ideas about Covey noted on this device, in every Covey without an add-on; the app's feedback screen uses it. · feedbackCommand
- `firewall_cmd.go` — firewallCommand: firewall status \| open \| close [--port N] [--prompt]. · firewallCommand, blocksByDefault
- `ghost_preset.go` — What an install over SSH puts on the new device besides Covey itself: the chosen preset (or one that matches this device's add-ons) with the packages it needs, fetched h… · ghostPreset, packPreset, presetForInstall
- `gpu_access.go` — Linux Intel GPU access: installs covey-gpu-pmu in state/bin and grants it CAP_PERFMON so the agent can read i915 busy time. · gpuAccess, gpuAccessCommand, gpuHelperPath, gpuHelperSource, gpuAccessStatus, gpuAccessOn, installIfDifferent, grantResult, grantPerfmon, followGPUAccess +1
- `groups.go` — groupCommand manages device groups and which group each device (paired peer or SSH-only host) is in. · groupCommand
- `guest.go` — (no header) · guestCommand
- `gui.go` — The desktop app: finding it (beside Covey, in the app folder, or installed with `covey install gui`) and opening it. · guiPath, isPackagedGUI, guiCommand, followGUI
- `hub_cmd.go` — `covey hub`: the Agent Hub migration on this device (status, scan, migrate, repair links), export and import of its agents, and its MCP registry (mcp list, plan, apply,… · hubMCPCommand, hubCommand, coveyCLIPath
- `hub_lint.go` — `covey hub lint`: checks the Agent Hub's shared rules, guides and memories for rules said twice, broken paths, unknown Covey MCP tool names, guides nothing links to and… · hubIssue, hubDoc, readHubDocs, sentences, overlap, hubLint, lintToken, lintLinks, mcpToolNames
- `hub_transfer.go` — `covey hub export` and `covey hub import`: this device's agent seats, profiles and credentials in one encrypted file, through the running Covey agent. · hubTransfer
- `introduce.go` — introduceCommand runs against TARGET (already connected as cl): it tells TARGET to pair with OTHER, another device this device is paired with. · introduceCommand
- `lan_candidates.go` — Finds a paired device on this LAN: saved endpoints on this subnet, the same hosts and the default gateway on the well-known port, and mDNS, all tried at once with a shor… · lanPlan, planLAN, containsString, endpointError, raceEndpoints, raceResult, drainLate, isRefused, shortReason, lanFailure +2
- `lan_port.go` — The agent's LAN port: one well-known port (8731) on every network, so a paired device that moved to a new network can reach it at a guessed address (the gateway, a known… · lanListenPorts, listenLAN
- `lan_rediscover.go` — Right after the agent starts or moves to another LAN, looks for every paired device on the new network at once and tells each one this agent's endpoint, so neither side… · rediscoverPeers
- `link_lease.go` — A desktop rollback watcher is independent of the GUI and network uplink. · startLocalLinkLease, watchLocalLinkLease, commitLocalLink
- `link_overlay.go` — Listens on this computer's addresses in a tunnel the system runs (Tailscale's daemon, WireGuard in the kernel) and hands the connections to Covey. · overlay, privateOverlayAddress, helperStatus
- `links.go` — Links other than direct LAN and TCP: each is an add-on's program or a plugin that Covey dials and hears from through one contract (internal/links). · linkCall, linkPart, linkSocket, linkIncomingPath, ownLink, linkOn, pluginLinks, linksOn, linkOptions, openLink +15
- `linux_integrate_linux.go` — linuxIntegrateCommand keeps the desktop integration current: the Covey launcher and icon and, with the Tray icon add-on, its login entry. · linuxIntegrateCommand, dataHome, removeLauncher, writeLauncher, writeCLIWrapper
- `live_lan.go` — Live LAN: the agent publishes its current interface and address so commands started earlier (terminal reconnects, transfers) follow a network change. · liveLAN, onLANChange, writeLiveLAN, lanChanged, readLiveLAN, addressHere, currentLAN
- `local_files.go` — renameLocal moves within one filesystem with a single atomic rename that never replaces an existing name. · localFileRef, trashEntryMeta, localFiles, copyLocalFile, renameLocal, trashMetaPath, withRecycleLock, readLocalTrash, writeLocalTrash, openRecycleParent +7
- `main.go` — The covey-core command line: run parses the global flags, opens the state and dispatches each subcommand, reaching paired devices over the selected transport. · command, fileSendProgress, output, routeHit, isManualLAN, run, adbDeviceInfo, discoverADBDevices, pullUpdatePackage
- `mcp_background_chat.go` — The Covey MCP's background_chat tool: an agent starts chats with other agents from its own chat, reads their results and stops them; the owner sees them behind a button… · backgroundChatTool, toolBackgroundChat
- `mcp_browser.go` — The MCP server's long-lived connections: a CDP session per device's browser (this device's, or a paired device's through its operator grant or agent SSH) and the port fo… · tunnelDialer, mcpBrowser, mcpBrowsers, browserFlags, sshOutput, lastLine, localhostPort, mcpForward, mcpPorts, pipeBoth
- `mcp_browser_tool.go` — The Covey MCP browser tool: one `browser` tool with an action argument in place of the nineteen browser_* tools, which stay callable (unlisted) for one release. · browserTool, toolBrowser, legacyBrowserTools
- `mcp_chat_summary.go` — Reads the last user requests and agent replies of a chat from Covey journals and Claude, Codex, Qwen and Antigravity transcripts (chat_summary), and finds non-project re… · chatTurn, transcriptEntry, chatSummaryTools, clipText, readTailLines, userRequest, parseTime, textBlocks, parseTranscriptLine, transcriptTurns +8
- `mcp_cli_guard.go` — Which Covey commands agents may run through the MCP's covey_cli: pairing, identity and what this device has installed stay with the owner; lists stay readable. · cliGuard, ownersChoice
- `mcp_context.go` — What `covey mcp` tells an agent that knows nothing about Covey: to read the shared rules first unless its own rules file already links them, the Agent Hub's Markdown as… · clientAgent, rulesLinked, hubResourceURI, toolAgentRules
- `mcp_credentials.go` — Uses named Agent Hub credentials from MCP without returning their values. · credentialRow, credentialIndex, rowFor, credentialInfo, credentialDrift, toolCredentialNames, toolCredentialCheck, toolCredentialRun, toolCredentialStoreFile
- `mcp_devices.go` — Device reachability for the Covey MCP: fresh and stale addresses, the SSH routes that work (Covey's NAME.covey and Tailscale), ADB over Wi-Fi state, adb_connect, and dev… · deviceTools, deviceAddress, ageText, peerAddresses, tailnetPeer, tailnetPeers, adbDevice, adbDevices, tcpOpen, adbState +13
- `mcp_env_check.go` — env_check: the toolchain pins a project declares (Go, Flutter/Dart, Node, JDK, Android SDK, Gradle) against what this device has, and whether offline caches (Go modules,… · envCheckTool, envItem, runVersion, versionAtLeast, atoiSafe, constraintOK, readText, manifestDirs, goModCached, toolEnvCheck +1
- `mcp_feedback.go` — The Covey MCP's device-wide developer feedback inbox for agents working in any project. · feedbackTool, toolFeedback
- `mcp_gate.go` — The Covey MCP's `mcp` tool: the owner's other MCP servers and Covey's less used tools, reached through one tool so that no agent loads them at its start. · gateTool, rawResult, gateProject, clip, toolGate, gateLines, extraTools, extraNames, gateCovey
- `mcp_project_session.go` — MCP tools for project chat history and flock-guarded project session locks, replacing manual lock files and transcript searches. · projectSessionTools, recentProjectChat, resolveProjectFolder, sameOrChildFolder, nativeTranscriptPath, toolProjectRecentChats, progressPending, projectLockClaim, projectLockPaths, readLegacyProjectLock +4
- `mcp_projects.go` — MCP tools for borrowing: list the projects under ~/@Projects on any device, borrow one here and return its changes, and borrow or return agent sign-ins between paired de… · projectTools, chatPath, toolProjectsList, toolProjectBorrow, toolProjectReturn, toolSigninsList, toolSigninBorrow, toolSigninReturn
- `mcp_requests.go` — The Covey MCP's requests tool: agents record what the owner asked for in a project and keep each item's status current, which the owner follows in the chat's Requests pa… · requestsTool, requestRows, utcSecond, panelState, toolRequests, toolSaveAnswer
- `mcp_server.go` — `covey mcp`: an MCP server (stdio, JSON-RPC 2.0) that gives coding agents Covey's tools — their chat and its operating device, the interaction mode, paired devices, the… · mcpEnv, mcpTool, mcpImage, rpcMsg, mcpSession, newMCPSession, mcpCommand, toolResult, argString, argInt +10
- `mcp_session_start.go` — session_start: one MCP call that begins an agent's session — session status, the project lock (claimed when free), recent chats, detached jobs, PROGRESS.md, rules files,… · sessionStartTool, projectRoot, fileHead, ruleFiles, netState, asClaim, currentJobs, briefChats, toolSessionStart
- `mcp_setup.go` — `covey mcp connect\|disconnect\|config\|key`: gives coding agents Covey's MCP server. · mcpSetupCommand, mcpConnect, mcpConfigCommand, mcpKey, mcpKeys, mcpKeysFile, readMCPKeys, editMCPKeys, mcpKeyCommand, mcpURL +6
- `mcp_tools.go` — The Covey MCP server's tools: session and mode, questions and notifications for the owner, paired devices, the browser, ports, files, commands, Developer Mode, the Covey… · mcpTools, toolSessionStatus, toolAsk, toolAskResult, toolNotify, toolSpeak, toolDevicesList, toolDeviceInfo, browserOpts, snapshotOf +42
- `media_serve.go` — mediaServer streams local and vault files to the app's own viewers over 127.0.0.1. · mediaServer, mediaCommand, mediaServeCommand, pathEscape
- `metered_cmd.go` — `covey-core metered`: reads this device's metered/unmetered network state from Covey's own policy (free Wi-Fi list + system metered flag) and adds, removes or replaces u… · meteredReport, buildMeteredReport, meteredCommand, putToolUpdateSettings
- `migrate_cmd.go` — migrateCommand is `covey-core migrate [--pending]`. · migrateCommand, runMigrations
- `module_runtime.go` — Starts and stops optional long-lived services when the owner turns them on or off, independently of the transport listeners. · watchModuleChanges, superviseModule, runModule
- `modules.go` — Local module administration, capability discovery and command requirements. · moduleCommand, localFeatures
- `netstats_cmd.go` — Covey-only traffic accounting for CLI processes and the `netstats` command the Home traffic card reads. · cliTrafficService, cliTerminalCommand, startTrafficFlush, netstatsCommand, enrichGatewaySnapshot, cachedMetered, startTrafficHistory
- `netstats_procs.go` — Lists the programs in Covey's terminal, managed scopes, agent chats, and Covey app with open or gateway-routed network connections. · terminalConn, terminalProcess, terminalProcesses, loopbackPeer, coveyTerminalPIDs, coveyManagedPIDs, tmuxTerminalPIDs
- `network_process.go` — Provides the local process network policy CLI and starts managed commands with their scope. · networkProcessCommand, linuxManagedScopes, parseProperties
- `notify_cmd.go` — `covey notify`: queues alerts for subscribed paired devices, names a tmux tab after a Claude Code prompt (its prompt hook), and lists received alerts. · notifyCommand, tmuxContext
- `operate_agent.go` — The operating device's side of operator grants in the agent: issuing a token when this device sends a chat on another device a message, and serving that device's localho… · exposer, exposedPort, newExposer, exposeKey, operateHooks, operatorGrantFor, grantedPath, browserOptions, browserQuery, debouncer
- `operator_cmd.go` — `covey operator`: for an agent in a Covey chat, the device the owner operates the chat from, and opening a page in that device's chat browser or ringing it. · operatorCommand
- `packages.go` — The `packages` commands: signed offline packages from a file or a paired device, their rollback and export, and the ones SSH setup uses. · packageStore, packagesCommand, packageReply, setupPackages, peerPackages
- `pairing.go` — (no header) · invitationLANEndpoint
- `peer_api.go` — Requests to paired devices over any allowed route, and the running agent's address, shared by Covey and its add-ons. · peerAPIError, peerJSON, errString, explicitRouteFlag, runningAgentStatus, agentLANContext, agentEndpoint, peerProjectRequest, alertPeerDialer, newAlertDialer +4
- `peer_link.go` — Records the link each terminal, file or desktop command uses to reach a paired device, and the `link PEER` command that reads it back. · linkUse, linkRecorderKey, withLinkRecorder, linkCommand
- `peer_maintain.go` — peer-maintain: upgrades a paired Linux device's agent, installs its desktop app or switches it to ghost mode (agent only) over the Covey Agent SSH stream, direct or rela… · agentStreamDial, peerMaintainCommand, waitForRestart, maintainDialError
- `peer_os.go` — Remembers each paired device's operating system (from its /v1/device) for a while, so a chat can say which kind of device operates it. · peerOSCache
- `peer_status.go` — Reads a paired device's current capabilities and battery via the same gateway as chat and SSH. · peerReading, peerStatusMode, peerContactReading, readPeerStatus, verifyAdvertisedLAN
- `plugin_data.go` — The `plugin-data` commands: export a plugin's own folder (settings and everything it saved) to one file, import such a file here or on another device, and delete the fol… · pluginDataManifest, pluginDataCommand, dataOwner, replaceFolder, exportPluginData, unpackPluginData, pluginDataSize, holdPlugin
- `plugin_pages.go` — Shows the pages of plugins in a browser of this device: one loopback address for each plugin that only a browser opened from Covey can use. · pluginPages, pluginPage, newPluginPages
- `plugins.go` — Runs plugins of any repository (docs/PLUGINS.md): their environment and data folder, `covey run`, `covey open`, and the slots the background agent keeps for the installe… · pluginData, pluginProcess, installedPlugin, runPluginCommand, configPlugin, openPluginCommand, doorRequest, doorReply, doorPath, askAgent +1
- `port_forward.go` — `covey-core port-forward PEER PORT`: serves a paired device's loopback port (a dev server an agent started there) on a local loopback port over Covey's agent SSH, so a l… · portForwardDial, portForwarder, portForwardCommand
- `preset.go` — Presets: what a Covey has and how it is set up (repositories, add-ons, plugins with their settings, commands), made from this device, saved, and applied to a new one by… · preset, presetRepo, presetPlugin, presetCommands, presetResult, readPreset, presetCommand, presetPath, makePreset, presetRepos +3
- `program_actions.go` — Commands of the Device actions add-on.
- `program_agents.go` — Commands of the Agents add-on: chats, credentials and terminal hooks.
- `program_backup.go` — Commands of the Backup and restore add-on.
- `program_desktop.go` — (no header)
- `program_developer.go` — (no header)
- `program_files.go` — Commands of the Files add-on: this device's files, received files, and browsing and sending on a paired device.
- `program_host.go` — The background agent's side of separately installed add-on programs: starts each one on demand or while its add-on is on, passes it Covey's network and key messages, and… · programMessage, programHost, programFeatures, newProgramHost, missingProgram, programProc, programConn, programCommand, runInProgram, mcpKeysExist +2
- `program_install.go` — Downloads the packages an add-on needs when it is turned on and deletes its program when it is turned off (`modules enable\|disable`, `covey install\|remove`), and keeps t… · neededPackage, neededPackages, neededPackagesOn, downloadProgress, packageName, ensurePackages, downloadPackages, downloadOffers, dropPackages, stderrProgress +8
- `program_mcp.go` — The Covey MCP add-on: `covey mcp` for coding agents, its keys and connecting agents to it.
- `program_media.go` — (no header)
- `program_monitor.go` — Commands of the Monitoring add-on.
- `program_public.go` — (no header)
- `program_relay.go` — The Relay link and relay hosting: reaching devices through the owner's relays, waking sleeping phones by push, running a relay for others, and the `relay` commands. · relayTransport, startRelay, relayPeerOnline, relayStream
- `program_run.go` — Inside an add-on's separate program: `agent-program ID …` runs the add-on's part of the background agent for the Covey that started it and serves its peer routes on the… · programSession, agentProgram, programFeaturesCommand
- `program_setup.go` — Commands of the Set up over SSH add-on: find, install, maintain and remove Covey on a Linux computer.
- `program_share.go` — Commands of the Text Share add-on.
- `program_sync.go` — Commands of the Folder sync add-on.
- `program_tailnet.go` — The Tailscale link: this computer's own Tailscale, or the node Covey runs itself (covey-tailnet), and the `tailnet` commands. · systemTailnetAddress, systemTailnetListener, openOverlay, tailnetProxyCommand, tailnetMatchCommand, tailnetCommand, tailnetResolveIP, tailnetHostMatches
- `program_terminal.go` — Commands of the Remote terminal add-on: shells, SSH and port forwards between devices, saved SSH accounts and local terminal tabs.
- `program_tray.go` — (no header)
- `program_vaults.go` — Commands of the Vaults add-on.
- `program_wireguard.go` — The WireGuard link: a tunnel in this computer's kernel or the one Covey runs itself (covey-wg), and the `wireguard` commands. · wireGuardProvider, wireGuardAddresses, wireguardCommand
- `programs.go` — Add-on programs: which add-ons this build contains, the commands they registered, and handing a command over to the separately installed program that owns it. · cliFlags, addEarly, addLocal, addPeer, addRemote, programPath, addonName, notInstalled, commandProgram, runProgram
- `project.go` — (no header) · projectCommands, runProject, readProjectJSON, revisionSyncApproval
- `public_share.go` — publicShareCommand manages owner-selected HTTP/FTP shares for unpaired devices. · publicShareView, publicShareCommand, editPublicShares, publicShareListing
- `pull.go` — openPullLink is the link for a download, limited to the network the download may use. · pullRoutes
- `pull_policy.go` — guard checks policy while an overlay stream is active so network changes cancel the stream cleanly. · pullPolicy
- `push_gateway.go` — `covey-core push-gateway`: the loopback FCM sender that covey-relay calls to wake a dozing phone. · pushGatewayMain, runPushGateway
- `relay_base.go` — The part of relays every Covey keeps: the saved relay settings of its owner, offered to and taken over by paired devices, and asking the Relay add-on to pair through one. · relayReady, openRelay, relayCandidate, addInvitationRelay, pairViaRelay, joinRelays, offerRelays, short, addRelays
- `relay_bench.go` — relayBench measures each relay from the owner: ping round trips to the relay and echo round trips through it (owner → relay → throwaway echo identity on this machine → r… · latencyStats, summarize, relayBench
- `relay_cmd.go` — relayClient builds a relay client from saved settings. · relayClient, parseRelayFlags, relayPeerDigest, relayPlan, planRelayPolicy, relaysRefusedOwner, pushRelayPolicy, pushRelayPolicyWith, retainUnsentRelayPeers, refreshRelayCache +7
- `relay_dns.go` — Keeps each relay host's last resolved addresses in the state database, so a short-lived command (every `ssh NAME`) on a network whose DNS fails still reaches a relay by… · relayDNSEntry, storeDNSCache, readRelayDNS
- `relay_doze.go` — Wake on demand: the agent keeps its relay connections only while they are used, and a relay with a push gateway wakes it when a paired device dials (docs/ALERTS_AND_BATT… · pushTokenPath, readPushToken, writePushToken, dozeIdle
- `relay_embed.go` — The relay inside the agent: `covey-core agent --relay-name NAME --relay-fleet OWNER …` serves a Covey relay from the same process and service as the Server Agent, restar… · runEmbeddedRelay
- `relay_serve.go` — `covey-core relay-serve`: runs a Covey relay inside covey-core with the Rust covey-relay's flags, state files and wire protocol, so a Server Agent can relay without a se… · relayServeMain
- `ring_cmd.go` — `covey ring`: rings, notifies or vibrates a paired device (to find it or get attention), and plays such requests from paired devices on this one. · ringCommand, receiveRing, ringText
- `ring_desktop_linux.go` — Plays a ring from a paired device on a Linux desktop: a notification, and for "ring" the alarm sound repeated until stopped or a minute passes. · stopDesktopRingByNotif, desktopRing, speakDesktop
- `routes.go` — Which routes the owner's Network settings allow. · networkAllowsTransport
- `secret.go` — `covey secret`: agents read and write the Agent Hub's encrypted credentials through the Covey agent (never by path), asking for the owner's PIN in their chat when needed… · secretClient, apiError, newChatClient, isCode, explainLocked, secretCommand, lastPart, parseEnvFile, sshPassword, runChild
- `self_install.go` — `covey-core self-install`: puts the slim Covey on this Linux computer for the current user (program, identity, agent service and the covey command); `covey install gui`… · defaultState, selfInstallCommand, installCore
- `server_addons.go` — Keeps the owner's Server Agents in step with this device's add-ons: turning one on or off here adds or removes its server part, also after the server was offline. · notePeerKind, followServerAddons, sendServerAddons, serverAddonsList, serverAddonsCommand
- `server_cmd.go` — `covey-core server`: makes a headless Linux install a Server Agent (a full Covey agent without a UI, run by covey-agent.service, with 5-hour warm-ups off until chosen pe… · serverStatus, serverCmd, serverState, serverSetup, stringFlags, fileExists, systemdQuote, serverAgentUnit, pushGatewayUnit, userUnitPath +9
- `server_role.go` — The Server Agent role as Covey itself reads it (agentchat keeps it with the chat settings). · isServerRole, chatSocket, agentJSON
- `share_folder.go` — (no header) · sendSharedFolder
- `shell_user.go` — shell_user.go is `covey shell-user` (the `shudo` command): it runs a command as Android's shell user through the Covey app's Shizuku, root or Local ADB access. · shellUserRequest, shellUserUsage, shellUserCommand, shellUserSignals, shellFrameWriter, writeShellFrame, readShellFrame, runShellUser, shellQuote
- `ssh_hostkeys.go` — Pins each paired device's SSH host key, learned over its mTLS identity, in Covey's known_hosts under the alias every route uses (db.ID), so ssh never asks and never warn… · sshHostAlias, recordPeerSSHHostKey, knownHostsHas, pinKnownHost, namesHost
- `ssh_hosts.go` — (no header) · sshHostLinkInfo, parseSSHLinkInterfaces, classifySSHInterfaceKind, sshOptions, recordBootstrapSSHAccount, sshHostsCommand
- `ssh_names.go` — buildSSHNamesReport lists every name and the names more than one device claims. · sshNameOwner, sshNameConflict, sshNamesPeer, sshNamesReport, buildSSHNamesReport, sshNameCommand, sshNameUnresolved, coveyCLIForSSH, coveyKnownHosts, sshConfigQuote +13
- `status.go` — (no header) · agentStatus, agentStatusPublisher
- `statusline_cmd.go` — `covey statusline`: the status line Claude Code, Qwen Code, Antigravity and Codex show under their prompt when they run in a terminal, from Covey (sign-in, model, effort… · statuslineAgent, statuslineAgents, statuslineState, statuslineStatePath, loadStatuslineState, saveStatuslineState, statuslineCommand, statuslineCmd, isCoveyStatusline, installStatusline +19
- `statusline_codex.go` — `covey statusline codex-mcp`: Covey's status line for Codex, served as Codex's experimental status line provider (a stdio MCP server whose statusline resource Codex read… · codexSnapshot, codexRateWindow, codexWindowName, codexStatusline, newCodexStatusline, codexSigninFromEnv, codexUITree, codexStatuslineMCP, codexConfigs, installCodexStatusline +6
- `store_cmd.go` — `repo` manages the repositories packages come from; `store` lists everything they offer together with what is installed, for the app's Add-ons screen and `covey store [T… · repoCommand, storeItem, storeRepo, storeReply, storeCommand, storeList, pluginItems, pluginKey, helperPackage, refusal +1
- `stream_serve.go` — stream-serve: a loopback HTTP server that streams one paired device's files to this device's players with Range requests and a bounded read-ahead cache. · streamServeCommand, smallSendBuffer
- `stuck_hook.go` — `covey stuck`: the repeated-failure check for agent CLIs in a terminal. · stuckCommand, claudeHookInput, stuckHook, stuckHookCmd, isCoveyStuckHook, asList, installStuckHook, hasStuckHook, uninstallStuckHook
- `sync_control.go` — (no header) · readSyncControl, localSyncControl, delegatedSyncControl, stopOwnedSync, localSyncPairs
- `syncthing.go` — (no header) · syncOptions, parseSyncOptions, terminalSyncApproval, runSyncthing, makeSyncPlan, runApprovedSync
- `tailnet_pair.go` — (no header) · tailnetPairMatch, tailnetPairCommand
- `term_screen.go` — The full-screen terminal machinery `covey agents` and its chat screen share: raw mode with the alternate screen, mouse, touch and paste reports, reading keys, taps, whee… · screenIO, realScreen, paintScreen, screenSignals, readKey, readEscape, readPaste, csiKey, seg, segWidth +3
- `terminal_busy.go` — Tells whether a program in Covey's Android terminal may be using the network, so Home does not count protocol overhead as Terminal traffic. · markTerminalBusy, termuxProgram, terminalNetworkBusy, terminalNetworkBusyIn
- `termux_files.go` — (no header) · pushTermuxFiles, removeTermuxFiles
- `text_preview.go` — The text preview size shared by local, vault and paired-device Files, and the cut that keeps it valid UTF-8. · trimPartialRune
- `tmux_tabs_cmd.go` — `covey tmux-tabs refresh [SESSION]` runs from the Termux ~/.tmux.conf status-right every few seconds, so it is dispatched here, before main() and its state setup, to sta… · tmuxSessions
- `toolupdate.go` — Coding-agent CLI updates in the Covey agent: the updater with the agents' own environment, chats kept from updating their CLI, a LAN-only path to paired devices for copy… · newToolUpdater, applyLANCoveyArtifact, copyFileAtomic, lanPeers
- `tray_autostart_linux.go` — The tray icon's login entry and switch, which Covey itself manages: turning the add-on off must leave neither a process nor a login entry, also when its program is gone. · trayEnabled, removeTrayAutostart, followTray, trayArguments, trayExec, trayAutostartPath, desktopQuote, writeTrayAutostart
- `tray_autostart_other.go` — The Linux desktop integration that other systems do not have. · followTray, removeLauncher, linuxIntegrateCommand, writeCLIWrapper
- `tray_linux.go` — trayCommand: tray [run] [--app PATH] \| tray autostart on\|off\|status \| tray status \| tray quit · trayPeer, trayText, trayModel, trayApp, trayCommand, trayAllowed, quitTray, trayStatus, trayAutostartEnabled, trayControl +10
- `tray_other.go` — (no header) · trayCommand
- `vault.go` — passwordStore returns where password vaults live: app-private state by default, or a folder the owner chose. · passwordStore, vaultRecord, vaultRequest, vaultCommand, limitedBuffer, readVaults, findVault, registerVault, editVaults, within +1
- `watch_linux.go` — Wakes a goroutine when files land in a directory, using inotify (Linux and Android). · watchDir, pollDir
- `watch_other.go` — Directory watching where inotify is unavailable: a once-a-minute check. · watchDir
- `write_file.go` — writeIfChanged replaces path atomically when its content differs. · writeIfChanged, writeFileAtomic
- tests: `adb_discovery_test.go`, `agent_main_test.go`, `agent_service_test.go`, `agent_ssh_test.go`, `agent_wake_test.go`, `agentchat_test.go`, `agents_list_test.go`, `agents_new_tui_test.go`, `ai_cmd_test.go`, `alerts_agent_test.go`, `app_cache_test.go`, `app_update_test.go`, `attention_test.go`, `chat_helpers_test.go`, `chat_reconnect_test.go`, `chat_screen_test.go`, `chat_snapshot_test.go`, `chat_view_test.go`, `cli_e2e_test.go`, `desktop_open_test.go`, `desktop_test.go`, `dev_cmd_test.go`, `feedback_cmd_test.go`, `gpu_access_test.go`, `hub_lint_test.go`, `lan_switch_test.go`, `links_test.go`, `linux_integrate_linux_test.go`, `live_lan_test.go`, `local_files_test.go`, `main_test.go`, `mcp_background_chat_test.go`, `mcp_cli_guard_test.go`, `mcp_credentials_index_test.go`, `mcp_devices_test.go`, `mcp_env_check_test.go`, `mcp_feedback_test.go`, `mcp_project_session_test.go`, `mcp_requests_test.go`, `mcp_schema_test.go`, `mcp_server_test.go`, `mcp_session_start_test.go`, `mcp_setup_test.go`, `media_serve_test.go`, `modules_test.go`, `netstats_cmd_test.go`, `netstats_procs_test.go`, `new_chat_models_test.go`, `overlay_dial_test.go`, `pairing_test.go`, `peer_link_test.go`, `plugin_data_test.go`, `port_forward_test.go`, `preset_test.go`, `program_host_test.go`, `program_install_test.go`, `pull_policy_test.go`, `relay_doze_test.go`, `relay_test.go`, `secret_test.go`, `self_install_test.go`, `server_cmd_test.go`, `shell_user_test.go`, `ssh_names_test.go`, `status_test.go`, `statusline_cmd_test.go`, `statusline_codex_test.go`, `stuck_hook_test.go`, `syncthing_test.go`, `terminal_busy_test.go`, `tray_linux_test.go`, `vault_paths_test.go`

### `cmd/covey-gpu-pmu/`

- `main.go` — Covey's GPU helper: prints the Intel GPU's busiest engine as "PERCENT ENGINE" from the i915 perf counters; it is the only Covey program given CAP_PERFMON (covey-core gpu…

### `cmd/covey-pack/`

- `main.go` — Builds signed Covey packages (ID.coveypack in the current folder) and their signed list for a download server with the publisher key from COVEY_ADDON_SEED, and prints th… · pack, list
- `repo.go` — Makes a repository of plugins for anyone: `key FILE` creates its private key, `repo REPO.json KEYFILE FOLDER` signs the plugins the description names and writes a folder… · repoDescription, newKey, buildRepo

### `docs/`

- `AGENTS_SEATS_PLAN.md` — Agents: accounts, seats and custody (plan, 2026-12-16)
- `AGENT_GUIDE.md` — Working on Covey: details for agents
- `AGENT_HUB_PLAN.md` — Agent Hub plan (approved 2026-12-12; phase 2 in 0.1.39)
- `ALERTS_AND_BATTERY_PLAN.md` — Agent alerts, prompt box and wake-on-demand plan
- `ARCHITECTURE.md` — Covey implementation
- `CH_IN_COVEY_PLAN.md` — Plan: the `ch` spare-laptop sign-in for every Covey device (draft, 2026-12-18)
- `CONNECTION_STRATEGY.md` — Device connection workflow
- `COVEY_MCP.md` — Covey MCP: tools for coding agents
- `GUEST_ACCESS.md` — Remote actions and guest access
- `IMPLEMENTATION_STATUS.md` — Implementation status
- `KEYBOARD_SKINS.md` — Covey keyboard skins
- `MODULARIZATION.md` — Covey modularization implementation plan
- `NETWORKS_REFACTOR_PLAN.md` — Networks and device connections refactor
- `PLUGINS.md` — Writing a Covey plugin
- `PLUGIN_PLAN.md` — Plugins from any repository, links as plugins, ghost install (owner, 2026-12-30)
- `PROJECT_SYNC.md` — Folder sync and project handoff
- `PROTOCOL.md` — Wire protocol v1
- `RELAY.md` — covey-relay
- `REMOTE_DESKTOP.md` — Remote desktop (covey-rd/1)
- `SECURITY.md` — Security boundaries and current limits
- `TEST_MATRIX.md` — Test evidence and remaining acceptance
- `THEME_CIRCUIT.md` — Circuit theme — plan and result
- `THIRD_PARTY_NOTICES.md` — Third-party notices
- `WAYDROID_TESTING.md` — Multi-instance Waydroid testing for Covey
- `WHY_COM_TERMUX.md` — Why Covey installs as `com.termux`

### `examples/plugins/`

- `build.sh` — Builds the sample plugins and signs them into a repository folder that any web server can offer.

### `examples/plugins/hello/`

- `main.go` — A sample Covey plugin with a command, a page and settings, written with nothing but docs/PLUGINS.md and Go's standard library. · settings, file, read, run, serve

### `examples/plugins/tcplink/`

- `main.go` — A sample Covey link plugin: it carries connections between devices over its own TCP port, written with nothing but docs/PLUGINS.md and Go's standard library. · settings, request, reply, file, read, run, serve, accept, incoming, answer +1

### `internal/actions/`

Package actions implements finite, typed diagnostics for an approved peer.

- `presets.go` — (no header) · Preset, Presets, Known, Run

### `internal/addonpack/`

Package addonpack authenticates signed packages (programs, engines and the desktop app) from a file, a paired device or a download server before atomic activation.

- `catalog.go` — A repository's signed package list and bounded downloads of the packages in it. · Offer, Catalog, SignCatalog, ReadCatalog
- `pack.go` — Plugin describes a package Covey does not know by itself: what to call it and what it can do. · Manifest, Plugin, Split, IsPlugin, IsProgram, Local, Target, Older, Sign, SignPlugin +4
- `repos.go` — The repositories packages come from: Covey's own and any number the owner adds, each pinned to the key that signed it when it was added. · Repo, Listing, DefaultURL, Offers
- `tree.go` — Folder packages: the desktop app's files as one tar, unpacked beside the other packages without links, escapes or replaced files. · PackTree
- tests: `catalog_test.go`, `pack_test.go`, `repos_test.go`

### `internal/agentchat/`

Package agentchat runs coding-agent chats (Claude Code, Codex, Antigravity, Qwen Code and any ACP agent) inside the Covey agent, in each CLI's own structured protocol, s…

- `accounts.go` — Agent accounts: each agent's default sign-in plus the ones Covey holds (signins.go), extra logins (logins.go) and sign-ins borrowed from paired devices (lend.go), their… · Account, AccountPrefs, Target, Settings, LoopDefaults, InferWorkspace, InferProfileGroup
- `acp.go` — ACP driver: speaks the Agent Client Protocol to agents that implement it natively (agy acp, qwen --acp, gemini --acp, opencode acp and owner-added agents). · acpDriver, acpPending, acpCaps, acpConfigOption, acpPermOption, acpSessionResult, newACPDriver, launchRPC, acpInitParams, addCoveyYOLO +4
- `agykeyring.go` — A private Secret Service per Antigravity account: a small D-Bus bus that serves one account's keyring item (STATE/agentchat/agy-keyrings/<account>.json, from a Covey sig… · ssSecret, ssStored, ssFile, agyKeyring, discard, matches, ssServiceObj, ssCollectionObj, ssItemObj, ssProxyItemObj +1
- `agylogin.go` — Signing an account in from Covey's screen: `agy login --no-browser` against a new private keyring, `claude auth login` and `codex login --device-auth` against a new sign… · AgyLogin
- `api.go` — HTTP API for agent chats (`/v1/chat/…`), served on the app's private Unix socket and, for paired devices with Terminal and commands, over Covey's mTLS link. · makeChatDir, decode, send, reply, fail, mine
- `ask.go` — Questions an agent asks the owner through Covey (the Covey MCP's ask_user): a question item in the chat that the owner answers there or from the notification's buttons o… · AskRequest, AskResult
- `attach.go` — Chat attachments: files the owner uploads or pastes into a chat (kept in the chat's own folder), the lines that hand them to the agent, image blocks for agents whose mod… · Attachment, FileMatch
- `automation.go` — Chat automation: attended/unattended answers (like ~/.agent-mode), loop mode that sends "continue" once a turn and its background work end, failover to the next account… · AlertAgent, AlertOptions, ChatAgent
- `background_chats.go` — Background chats: chats an agent starts with other agents from its own chat. · ChildCounts, ChildState, ChildRequest, ChildStatus, ChildFile, ChildAgent, ChildAccount
- `borrow_hold.go` — Holds a Claude or Codex sign-in on one device until the borrower returns it. · heldBorrow, storeBorrowRecord, storeBorrowFile, syncBorrowDir, moveBorrowFile, lendNameOK, borrowLabel, loanID, readLoanCredential, signinProcessPIDsForProvider +8
- `borrow_providers.go` — Selects the native credential file and runtime for each supported loan provider. · loanFilename, qwenLoanKind, qwenAuthSetting, qwenLoanFile, ownerLoanPaths, nativeLoanToken, loanNativeToken, agyLoanItem, validLoanCredential, cleanLoanCredential +2
- `chat_alerts.go` — Per-chat alert subscriptions: the device that started a chat gets its alerts, other devices only after they subscribe to that chat, and any device can remove one. · ChatAlertDevice
- `chat_move.go` — Moving a chat to another project folder: the chat stays the same one, with its history, tracked requests and saved answers, and its agent goes on in the new folder from… · MovedChat
- `claude.go` — Claude Code driver: runs `claude -p` with stream-json input and output and the Agent SDK control protocol (permissions and AskUserQuestion over stdio, model and mode cha… · claudeDriver, claudeRequest, claudeControl, newClaudeDriver, claudeModel, claudeOptions, declinedMessage, claudeLine, claudeCompactPoint, claudeNotice +16
- `cli_notices.go` — User-facing CLI messages share the chat timeline without triggering an attention alert. · plainNotice, cliLines
- `cli_sessions.go` — CLI sessions: agent CLIs (Claude Code, Codex, Qwen, Antigravity…) running in a terminal outside a Covey chat, started from `covey agents` or by hand, which the Covey MCP… · CLISession, CLIRegister, CLIStatus, CLIID
- `codex.go` — Codex driver: runs `codex app-server` and maps its threads, turns, items, approvals and questions onto a Covey chat. · codexPolicy, codexDriver, codexPending, codexThreadConfig, newCodexDriver, startCodex, codexModel, codexModelList, codexModels, codexStandInEffort +7
- `compact.go` — Context compaction Covey starts itself: before the owner's next message when asked (CompactNext), or when a turn ends with the context past the chat's limit (CompactAt,… · contextPercent
- `compactlimit.go` — The owner's auto-compact size: a chat compacts once its context reaches this many tokens, set per chat (Info.CompactTokens) or for every chat on a sign-in profile (Setti… · ProfileCompact
- `compactpoints.go` — Remembers where each agent compacts a chat by itself (STATE/agentchat/compact.json, by provider and context size), so a chat shows its context against that point before… · compactKey, defaultCompactPoint
- `cpu.go` — A chat's share of the CPU: normal, or only what nothing else needs. · chatPIDs, agentProcess
- `defaultsignin.go` — An agent's own default sign-in is left out of the account lists when it is the same account as a sign-in Covey holds (aisw copies, the terminal's keyring item) or holds… · defaultSignin, codexIdentity, jwtEmail, codexRefreshed, syncCodexCopies, claudeRefresh, agyEmail
- `detached_jobs.go` — Detached jobs (~/.local/state/agent-jobs/<project>/<job>/): finds a project's job folder and classifies each job as running, finished, failed or interrupted for session_… · DetachedJob, ProjectRoot, IsEmptyProjectDir, DetachedJobsDir, ListDetachedJobs
- `diff.go` — Unified diffs for agents that report a file edit as its old and new text (ACP), so every agent's edits render the same way. · unifiedDiff, splitLines, diffOp, diffLines, writeHunks
- `feedback.go` — The Covey feedback list for chats and paired devices (the list itself is internal/feedback): its routes and the mentions `feedback #N` that hand an agent the whole repor… · badFeedback
- `folders.go` — Finding a folder for a new chat by typing part of its name, as zoxide does: zoxide's own scores where it is installed, the folders of earlier chats, and a bounded walk o… · FolderHit
- `handoff.go` — Shared handoff prompt builder for manual switch, failover, quota return and fallback return: names the previous chat ID for chat_summary and lists the project's detached… · handoffAccount, formatJobNameList
- `history.go` — Sessions the agents saved themselves, wherever they were started (a terminal or Covey): Claude Code transcripts, Codex threads and ACP session lists, so any of them can… · HistoryResult
- `hub.go` — The Agent Hub's read-only index of what coding agents share on this device: the shared rules (AGENTS.md), memories and guides, temporary agent sessions, MCP servers regi… · HubFile, HubSession, HubMCP, HubCredential, Hub, MarkdownText
- `hub_custody.go` — A Server Agent (Settings.Role "cloud", where the Seat Hub sits) is custody only: it stores and lends tokens but never runs an agent program or asks a provider anything,… · SeatQuota
- `hub_edit.go` — Edits to the Agent Hub's Markdown (shared rules, memories, guides such as the installed-tools log, session notes) from the app or the Covey MCP: writes stay inside the h… · HubWriteRequest
- `hub_mcp.go` — The Agent Hub's MCP registry API: the servers every agent shares, with a switch per agent config, and the plan and apply that write them into Claude, Codex, Qwen, Gemini… · HubMCPState, MCPServerEdit, ProjectMCP
- `hub_migrate.go` — The Agent Hub migration API: scan, move into ~/.afzl-covey (the originals are deleted once verified), and the agents' rules link check and repair (this device only). · HubMigration
- `instructions.go` — Instruction files per chat: which AGENTS.md, CLAUDE.md, GEMINI.md or QWEN.md files the chat's agent reads for its folder (by each agent's own lookup rules) and their tex… · InstructionFile, Instructions
- `keeper.go` — Limit keeper: watches each agent account's 5-hour and weekly windows, starts a free 5-hour window with one tiny low-effort prompt so its reset clock runs, and tells the… · Notice
- `knownmodels.go` — Remembers each sign-in's models and efforts as its agent last reported them (STATE/agentchat/models.json), so New chat can offer a model and an effort before the agent s… · KnownModels
- `last_choices.go` — The profile, model, effort and permission mode last picked for each sign-in (provider or provider/account), kept so a new chat starts with them already chosen instead of… · LastChoice, LastProfile
- `lend.go` — Lending a sign-in between the owner's devices (any signed-in seat, to any paired device whose access allows agents): the lender hands a Claude Code or Codex sign-in to o… · Borrow, Lease, LendRequest, LendReply, Lendable
- `limits_format.go` — Shared agent rate-limit window filtering, reset duration formatting, and terminal summary rendering. · LimitAppliesToModel, CodexWindowName, FormatResetDuration, FormatLimits
- `logins.go` — Extra agent sign-ins: a wrapper command (Claude through the owner's `ch run --`) or a separate configuration folder per login (CLAUDE_CONFIG_DIR, CODEX_HOME), so several… · Login
- `lost_work.go` — Background work that outlives a turn: names the agent's background tasks, keeps its process alive while they run, and records, announces and hands back work lost when th… · BackgroundTask, LostWork
- `manager.go` — Manager owns this device's agent chats: it starts and resumes agent processes, routes prompts, answers and settings to them, stops idle ones and keeps their journals. · Attention, Manager, NewManager
- `mcp.go` — MCP servers per chat: list an agent's MCP servers with their state and turn them on or off, through Claude's mcp_status/mcp_toggle, Codex's mcpServerStatus/list and conf… · mcpDriver, toolNames, parseMCPText, mcpStatus, sortMCP
- `model.go` — Item is one entry of a chat: a message, a thought, a tool call, a plan or a request. · Item, SubAgent, Tool, Diff, PlanStep, Request, Choice, Question, QOption, Answer +14
- `model_lists.go` — Asks a sign-in's own agent which models it offers, without a chat and without using its limits: two profiles of one agent may offer different models (a free and a paid p…
- `model_switch.go` — Agents that change a chat's model by themselves (a safety check, an overloaded or retired model, a reroute): what was chosen, what answers now and why, so the model chip… · ModelSwitch
- `operator.go` — The device operating a chat: which Covey (this device or a paired one) last sent the chat a message, the note that tells the agent, and `covey operator` (open a page in… · Operator
- `operator_grant.go` — The operator grant on the chat's side: the token the operating device sent with its last message, kept in a 0600 file in the chat folder (never in the chat's Info or jou… · OperatorGrant
- `owner_only.go` — Questions Covey must not answer yes to for an absent owner: using a real device, installing, releasing, deploying or pushing needs their explicit permission, so the agen… · OwnerOnlyAnswer
- `permit.go` — Automatic answers to an agent's permission prompts in YOLO mode (Covey chats), refusing only removals of /, the home folder or a top-level system folder, and following t… · ReadInteractionMode, AutoPermit, DangerousRemoval
- `proc_linux.go` — Agents run in their own process group so Covey can stop the whole tree (node spawns children). · setProcAttr, killGroup, statUID, pidAlive
- `proc_other.go` — (no header) · setProcAttr, killGroup, statUID, pidAlive
- `processes.go` — The processes each chat started (shells, browsers, servers, zombies): a count in the chat's info kept current by a periodic /proc scan, and the API that lists them with… · procRoot, processScanEvery
- `profile_delete.go` — Deleting a profile everywhere: the device removes the profile's seats it holds, the Hub records a tombstone for every seat ID of that profile and removes its own copies,… · DeletedSeat, ProfileDelete, ProfileDeleteResult
- `project_borrow.go` — Checks out projects over the paired LAN and returns verified changes to their owner. · projectItem, projectCheckout, projectLoan, sameOrUnderFolder, validSecretSelection, folderIdentity, parseProjectChanges
- `project_chat_settings.go` — Project chat settings persist alert subscriptions and interaction and permission modes by host folder. · projectChatPolicy, projectChatPolicies, projectChatDir
- `project_gitignore.go` — Parses .gitignore files recursively across a project and its subdirectories while protecting env and credential files from accidental exclusion. · gitignoreRule, projectGitignore, loadProjectGitignore, globMatch, matchSegs, isProtectedEnvOrCredentialPath
- `project_inspect.go` — Inspects polyglot project folders for docs, multi-framework dependencies, env/credential files, borrow options, and offline-readiness checks. · ProjectDoc, ProjectDep, ProjectStack, ProjectEnvFile, ProjectBorrowOption, ProjectReadinessItem, ProjectLoanState, ProjectInspection, ProjectFilePreview
- `project_new.go` — New projects and workspace roots: ~/@Projects is always a root and every @-folder in it a workspace; the owner can add more roots by path (~/@Teresol), New Project creat… · ProjectTarget
- `project_snapshot.go` — Filters generated project output and compares verified checkouts with their return deltas. · ProjectBorrowOptions
- `providers.go` — The agents Covey can run: built-in descriptions (Claude Code, Codex, Antigravity, Qwen Code, Gemini CLI, OpenCode) plus ACP agents the owner adds in providers.json, each… · Provider, ProviderStatus, CustomProvidersFile, Launcher, NotInstalledError
- `quick_chat.go` — Quick Chat isolated temporary folders (/tmp/chat-id-xxxxxxx on Linux, $PREFIX/tmp/chat-id-xxxxxxx on Termux) and pinned/managed project folders for agent chats. · quickChatBaseDir, isHomeDir, isQuickChatDir, ensureQuickChatDir, createQuickChatDir, normalizePinnedFolders
- `quota.go` — Usage limits per agent account (5-hour, weekly and other windows with reset times), read from each CLI itself: Claude's get_usage and rate-limit events, Codex's account/… · quotaAge, quotaKeyParts, textLimits, parseLimits, parseEventLimits, readLimits, limitFrom, claudeWindow, mergeLimits
- `quota_live.go` — Limits without starting a whole agent: a chat already running on the sign-in is asked for them over its own connection (Claude Code's get_usage, Codex's account/rateLimi… · limitReader, claudeUsageReply, codexReadLimits
- `quotawait.go` — Loop chats and usage limits: a looping chat whose agents are all at their limits waits and re-checks every two minutes, and one on its plan's fallback moves back to a me… · pollText, nextQuotaCheck, waitsForQuota, openLimits
- `qwenlogin.go` — Signing a Qwen Code account in from Covey's screen: Qwen Code has no login command, so its own local server (`qwen serve`) runs the sign-in in a folder of its own, close… · qwenFlow, qwenServer
- `requests.go` — The owner's requests: what they asked for in a project's chats, each with a status that agents keep current through the Covey MCP (`requests`), so nothing is forgotten i… · TrackedRequest, RequestList, RequestCounts, RequestChange, ProjectFolder
- `requests_answers.go` — Who answered a tracked request and when: the owner or Covey for an unattended one, the stamp agents see in the message about it, automatic answers withdrawn once the own… · clockUTC, answeredFrom, withoutAutoAnswers
- `requests_unattended.go` — Unattended chats do not wait on the Requests panel: a request the agent marks blocked is answered at once with its recommended option, like ask_user, and the chat is tol… · answeredRequest
- `retry.go` — Automatic retry of turns that end on a temporary service error (overloaded, 5xx, a dropped connection). · isTransientError, retryLimit
- `rpc.go` — JSON-RPC over an agent's stdin and stdout: requests, responses, notifications and requests from the agent. · rpcError, rpcMessage, rpcConn, newRPCConn
- `saved_answers.go` — Saved answers: what an agent answered to the owner's plain questions, kept beside the project's tracked requests (same list, revision and file) so an answer does not get… · SavedAnswer, AnswerChange, SavedAnswerReply
- `seat_assignment.go` — Hub seat ownership: Option 3 direct device ownership for all four providers (Claude Code, Codex, Qwen, Antigravity) with idle handoff, offline takeover from synced recov… · hubSeatRequest, hubSeatReading, seatOwnerInfo, isPeerBusy, isPeerLeaseEnded
- `seat_chats.go` — Active chats protect the seats in their sign-ins and report them to the Hub while they work or have scheduled work. · seatChatsReport, seatChatsEntry, chatHoldsSignins, chatSignins
- `seat_delete.go` — Deleting one seat everywhere: the seat (signed in or not) leaves this device, the Hub and every other device through the same seat-ID tombstones as a profile delete, whi… · SeatDelete
- `seat_hub.go` — The Hub: the one device (a Server Agent when there is one) that owns and lends the owner's agent seats; every other device only borrows, hands new seats to it, gives bor… · SeatHubDevice, HubState, HubSet, SeatMirror
- `seat_move.go` — Moving seats between the owner's devices: the holder parks its copy, the receiver installs the seat as its own sign-in and becomes its home, and only the receiver's answ… · SeatTransfer, SeatReceipt
- `seat_profiles.go` — Hub-wide profile registry and coordinator: associates every seat with one profile across all linked devices, syncs profile groups and warm-up switches, and lets the Hub… · HubProfile, HubProfilesStore, HubProfileUpdate
- `seat_recovery.go` — Recovery copies of managed seats are encrypted with a device-local key and bound to their storage path. · seatRecoveryFile
- `seats.go` — Seats: several sign-ins of one agent account (each with its own refresh token) are grouped under the account whose limits they share, so one seat can be lent while the o… · seatMeta, seatLabel
- `secrets.go` — The Agent Hub's credential store in the chat manager: unlocking for the device or one chat (at New chat, from the chat menu, or when an agent asks through the secure PIN… · SecretWait, SecretWaitResult, UnlockRequest, UnlockReply, SecretRead, SecretValue, SecretWrite, HubDevice
- `server_sync.go` — Auto-syncs Agent Hub docs (AGENTS.md, memories, guides), the MCP server registry and the zero-knowledge encrypted credential store between devices and the Covey Server A… · ServerSyncConfig, ResolvedServerSyncConfig, ServerSyncCounts, ServerSyncStatus, ServerSyncFileMeta, ServerSyncSecretsMeta, ServerSyncManifest, ServerSyncFilePayload, ServerSyncSecretsIndexReply, ServerSyncSecretsBlobReply +1
- `session.go` — A chat's timeline and state: items, a change log that clients follow by sequence number, open requests and the journal on disk. · Session, FocusKind
- `signins.go` — Covey-held sign-ins for Claude Code and Codex: each account keeps only its credentials in STATE/agentchat/signins/<agent>/<name>, while instructions, MCP servers, skills… · AiswImport
- `smoke.go` — Protocol checks that keep the agent drivers honest across daily CLI updates: Covey records message types a CLI sends that it does not handle, and when an installed CLI's… · SmokeResult
- `stop.go` — Stopping an agent process gently: it exits at the end of its input and closes its MCP servers' input so they can clean up; signals come only when it does not. · stopProcess
- `stop_helpers.go` — Stopping a turn without losing its helpers: Stop ends only the main reply, a helper or background shell stops on its own, Stop everything ends both, and Retry now sends… · taskStopper, helperKind
- `stuck.go` — Notices when a chat's agent keeps hitting the same failure (the same tool and normalised error, hashed with XXH64) so the owner can give it a stronger model, and counts… · Stuck, StuckStat, StuckEvent, StuckReport
- `stuck_cli.go` — The repeated-failure check for agent CLIs running in a terminal, outside Covey's chats: their hook (`covey stuck hook`) reports each finished tool call here, and once th… · CLIToolCall, CLIStuckReply
- `switch.go` — Changing a running chat's agent sign-in or its work plan: another sign-in of the same agent resumes the chat's own session in place, another agent takes over in a new ch… · planSummary
- `terminal_cmd.go` — The command that runs an agent's own interactive CLI in a terminal (`covey agents`): a new session or a saved one, under any of its sign-ins, so terminal work keeps Cove… · TerminalRequest, TerminalCommand
- `token_watch.go` — notifyTokenWatch wakes the token watcher to refresh its watched folders after a seat is acquired, released or retired. · tokenWatchTarget
- `token_watch_other.go` — (no header)
- `transfer.go` — Export and import of this device's agents: every seat with its profile's name, group and choices, and (with the PIN) the Agent Hub's credentials, in one file under a pas… · AgentsExportRequest, AgentsImportRequest, AgentsTransfer
- tests: `accounts_more_seats_test.go`, `acp_effort_test.go`, `acp_steer_test.go`, `agentchat_test.go`, `agykeyring_live_test.go`, `agykeyring_test.go`, `agylogin_test.go`, `ask_test.go`, `attach_test.go`, `automation_test.go`, `background_chats_test.go`, `borrow_hold_test.go`, `borrow_providers_test.go`, `chat_move_test.go`, `cli_notices_test.go`, `cli_sessions_test.go`, `compact_test.go`, `compactlimit_test.go`, `cpu_test.go`, `detached_jobs_test.go`, `fake_test.go`, `folders_test.go`, `hub_custody_test.go`, `hub_mcp_test.go`, `hub_test.go`, `journal_retry_test.go`, `last_choices_test.go`, `lend_any_seat_test.go`, `limits_format_test.go`, `limits_info_test.go`, `list_rows_test.go`, `logins_live_test.go`, `loop_settings_test.go`, `lost_work_test.go`, `model_lists_live_test.go`, `model_lists_test.go`, `model_switch_test.go`, `operator_test.go`, `permit_test.go`, `processes_test.go`, `profile_delete_test.go`, `profile_groups_test.go`, `project_inspect_secrets_test.go`, `project_inspect_test.go`, `project_new_test.go`, `queue_test.go`, `quick_chat_test.go`, `quota_agy_test.go`, `quota_live_test.go`, `quota_share_test.go`, `quotawait_test.go`, `qwenlogin_test.go`, `requests_test.go`, `requests_unattended_test.go`, `saved_answers_test.go`, `seat_assignment_test.go`, `seat_chats_test.go`, `seat_delete_test.go`, `seat_hub_test.go`, `seat_move_test.go`, `seat_profiles_wifi_test.go`, `seats_test.go`, `secrets_test.go`, `server_sync_test.go`, `signin_again_test.go`, `signins_test.go`, `smoke_live_test.go`, `stop_helpers_test.go`, `stop_linux_test.go`, `stuck_cli_test.go`, `stuck_replay_test.go`, `stuck_test.go`, `system_test.go`, `terminal_cmd_test.go`, `transfer_test.go`, `typing_test.go`, `usage_test.go`, `warmup_test.go`

### `internal/agentunit/`

Package agentunit describes the Linux user service that runs the Covey agent.

- `agentunit.go` — File returns the user-level systemd unit that runs `covey-core agent`. · File

### `internal/agentwatch/`

Package agentwatch keeps which paired devices subscribe to this device's chat alerts (and which this device follows or started chats on), and the answers those devices s…

- `hooks.go` — Removes the agent-alert hooks Covey once installed in Claude Code and Codex (status, alerts, permission answers), keeping Claude's prompt hook that names tmux tabs and e… · RemoveAlertHooks, RemoveClaudeAlertHooks, RemoveCodexNotify
- `subscriptions.go` — Answer is what a subscribed device sends from a chat alert's notification: the chat ("chat:<id>"), a choice or a line of text. · Answer, Subscription, Subscribers, SetSubscriber, ActiveSubscribers, Following, SetFollowing, FollowState, NoteStarted, Started
- tests: `agentwatch_test.go`, `hooks_test.go`

### `internal/alerts/`

Package alerts carries "an agent needs you" alerts between paired devices: the alert format, the private outbox and inbox, the received-alert history and hook parsers.

- `alerts.go` — Alert is one "needs you" or "finished" message from a program on a paired device. · Alert, Option, Clip, NewID, Dir, OutboxDir, InboxDir, SentPath, WritePrivate, Queue +6
- `hooks.go` — Reads the prompt from a Claude Code UserPromptSubmit hook event, which names the tmux tab. · ClaudePrompt
- tests: `alerts_test.go`

### `internal/appbackup/`

Package appbackup writes and restores an encrypted copy of the app's own data: device identity, pairings, access rules, SSH logins, settings, vault list and password vau…

- `appbackup.go` — Manifest describes a backup. · Manifest, Options, Report, Create, RestoreOptions, RestoreReport, Inspect
- `restore.go` — Restore replaces this installation's app data with a backup. · Restore, AndroidRootPairs, RewriteTextFiles
- `seal.go` — sealWriter encrypts a stream in authenticated chunks. · SealBytes, OpenBytes
- tests: `appbackup_test.go`

### `internal/appicon/`

Package appicon holds the Covey icon that Linux launchers and the tray show.

- `appicon.go` — PNG is the icon at 192×192.

### `internal/archive/`

Package archive creates and extracts ZIP and tar archives for the file manager.

- `archive.go` — Format names the archive kind for a file name. · Summary, Format, BaseName, Extract, Create
- tests: `archive_test.go`

### `internal/auth/`

- `identity.go` — (no header) · Identity, Fingerprint, Load, Validate
- tests: `identity_test.go`

### `internal/bootstrap/`

Package bootstrap sets up, schedules (systemd), firewall-opens, and pairs a target device over user-authorized SSH.

- `agent_terminal.go` — StreamSSHClientTerminal attaches a PTY shell over an already-connected ssh.Client and exchanges JSON TerminalFrame lines over input and output. · StreamSSHClientTerminal, NewAgentSSHClient
- `detached_terminal.go` — Require the original app identity before running the launcher or serving any terminal input. · CheckDetachedTerminalIdentity, LaunchDetachedTerminal, ServeDetachedTerminal, ParseTerminalGroups
- `discover.go` — (no header) · DiscoverNetworkInput, DiscoverRequest, DiscoveredTarget, DiscoverSSH
- `external_terminal.go` — ExternalTerminalRequest opens a shell, or a paired or saved device's SSH, in the user's own tmux instead of inside the Covey window. · ExternalTerminalRequest, ExternalTerminalResult, OpenExternalTerminal
- `guest.go` — (no header) · GuestCredentials, GuestOpenRequest, GuestRequest, GuestReceipt, OpenGuest, ListGuest, PullGuest
- `local_terminal.go` — androidAppDataDir returns the app's data folder for an Android state directory (<data>/files/covey). · LocalTerminalRequest, RemoteTerminalTarget, EnsureTermuxSSHWithMode, PrepareLocalTerminalEnvironment, RunLocalTerminal, ManageAndroidTerminalWorkspace
- `maintain.go` — Maintain upgrades a paired Linux device's agent, installs its desktop app or switches it to ghost mode (agent only) over the Covey Agent SSH stream, with no saved SSH lo… · MaintainRequest, MaintainResult, Maintain, AgentRestarted
- `preset.go` — Sends a preset and its packages to a computer that was just set up over SSH and has the new Covey apply it there. · applyPreset
- `ssh.go` — InspectHost connects over TCP/SSH solely to read and display the server host key fingerprint before confirmation. · TailnetOptions, Request, HostProbe, Result, ExecRequest, ExecResult, InspectHost, InspectHostWithOptions, RunCommand, RunCommandStreaming +1
- `ssh_privileged.go` — Elevation only prepares systemd's persistent user manager. · validServiceAccount, commandAsSSHAccount, enableSSHAgentUserManager, sshPairRoute
- `ssh_session.go` — OpenSSHSession authenticates SSH independently of the optional SFTP subsystem. · OpenSSHSession
- `ssh_tab.go` — Send credentials once over a private socket. · RunSSHTab
- `terminal.go` — (no header) · TerminalRequest, TerminalFrame, RunGuestTerminal
- `terminal_directories.go` — OpenAndroidTerminalDirectory opens a new window in the local Termux workspace. · OpenAndroidTerminalDirectory
- `termux.go` — Termux denies unprivileged netlink on recent Android versions. · termuxLAN, termuxCompanionState, termuxStartCommand
- `termux_backup.go` — TermuxBackupOptions controls which relative paths under Termux Home are archived and which folder/file patterns are excluded. · TermuxBackupInfo, TermuxBackupReport, TermuxBackupOptions, TermuxBackupEntry, ListTermuxBackupEntries, WriteTermuxBackup, WriteTermuxBackupWithOptions, RestoreTermuxBackup
- `termux_install.go` — fastfetch loads Android media libraries. · SetupTermuxEnvironment
- `termux_mirrors.go` — Picks the two or three fastest up-to-date Termux package mirrors for this network, points APT and pkg at them and removes the other mirror definitions, so updates never… · termuxMirror, termuxMirrorChoice, termuxMirrorScore, termuxMirrorsDir, termuxChosenMirrors, termuxMirrorChoicePath, parseTermuxMirror, termuxMirrorFiles, listTermuxMirrors, termuxPackageArch +7
- `tmux_recovery.go` — tmuxResponsive asks the tmux server for its sessions. · tmuxResponsive, reloadRunningTmux, recoverUnresponsiveTmux, forEachUserProcess, envValue, refreshTmuxServerEnvironment
- `uninstall.go` — Uninstall removes the standard Linux SSH bootstrap installation on an authenticated host after verifying its locally stored Covey identity. · UninstallRequest, Uninstall, UninstallSSHHost
- `uninstall_linux.sh` — Invoked through confirmed SSH and sudo, with a verified installation identity.
- tests: `detached_terminal_test.go`, `discover_test.go`, `external_terminal_test.go`, `guest_test.go`, `install_app_test.go`, `local_terminal_direct_test.go`, `local_terminal_test.go`, `maintain_test.go`, `ssh_session_test.go`, `ssh_test.go`, `terminal_directories_test.go`, `termux_backup_test.go`, `termux_mirrors_test.go`, `termux_test.go`, `tmux_recovery_test.go`, `tmux_reload_test.go`, `uninstall_test.go`

### `internal/browserhost/`

Package browserhost finds or starts the browser an agent drives over the Chrome DevTools Protocol on this device: Covey's built-in browser on Android (its CDP bridge on…

- `accounts.go` — The owner's signed-in browser profile for agents: finding Chromium's, Chrome's, Edge's or Brave's last-used profile, copying it (without caches) into Covey's state becau… · AccountsSource, Profiles, AccountsSources, FindAccounts, DesktopEnv, HasDisplay
- `browserhost.go` — Options choose the browser Covey starts on Linux. · Options, Endpoint, EndpointWith, Running, Stop, Find
- `firefox.go` — Firefox sign-ins for agents: Firefox has no CDP, so Covey reads its profile's cookies (cookies.sqlite, plain values), loads them into a Chromium with its own profile, an… · FirefoxProfile, FirefoxProfiles, Cookie, FirefoxRunning, SyncResult, SyncFirefox
- `idle.go` — Stops Covey's headless Linux browsers once no agent has used one for IdleAfter, so a page left open (a Flutter or WebGL preview) does not keep rendering for hours. · MarkUsed, StopIdle, StopWhenIdle
- tests: `accounts_test.go`, `firefox_test.go`, `idle_test.go`

### `internal/cdp/`

Package cdp is a small Chrome DevTools Protocol client for the browsers Covey lets agents drive (the Android built-in browser's bridge, a Covey-started Chromium, or eith…

- `cdp.go` — Dialer opens the TCP stream to the CDP endpoint (gwsocket.Dialer, or a Covey tunnel). · Dialer, Target, ConsoleLine, Client, Targets, Connect, ConnectTarget
- `page.go` — Page actions agents use through the Covey MCP: open a URL, read the page as text with numbered interactive elements, click, type, run JavaScript, take screenshots, wait… · Element, Snapshot, Locator
- `tabs.go` — Tabs and layout of a browser driven over CDP: Covey's Android browser (its /covey/ API on the bridge: tabs, a side-by-side or stacked split, the pane's size) or Chromium… · Tab, Layout, Tabs, Browser, OpenBrowser
- tests: `cdp_test.go`, `tabs_test.go`

### `internal/chatprocs/`

Package chatprocs finds the processes an agent chat started (every one inherits COVEY_CHAT_ID, even after it leaves the agent's process tree), groups them into jobs (she…

- `chatprocs.go` — Proc is one process of a chat. · Proc, Job, Usage, Supported, Scan, StartTime, Sampler, Group, Members, Stop
- tests: `chatprocs_test.go`

### `internal/chime/`

Package chime synthesizes Covey's alert chime (two soft bell notes, under a second) as a 16-bit mono WAV, played on Linux desktops when an agent needs the owner and ship…

- `chime.go` — WAV returns the chime. · WAV, File
- tests: `chime_test.go`

### `internal/chime/gen/`

Command gen writes Covey's alert chime into the Android app's raw resources (run from the repository root).

- `main.go` — (no header)

### `internal/client/`

Package client uses an injected byte-stream transport, never feature-specific sockets.

- `client.go` — SetAnnounce sets the agent endpoint this process sends with every request ("" for none). · Client, SetAnnounce, Announced, New, NewGateway, SpeedTestResult
- `download.go` — openDownload uses an idle timeout rather than a total request timeout so that large transfers can run as long as the stream continues to deliver bytes. · downloadBody, watchDownload
- `ssh.go` — AgentSSHError is an authenticated service rejection, not a network failure. · AgentSSHError, DialAgentSSH, DialOperateTunnel, DialDesktop
- `sync.go` — (no header)
- tests: `download_test.go`, `gateway_test.go`

### `internal/cpushare/`

Package cpushare gives a chat's processes either the normal share of the CPU or only what nothing else needs (the whole CPU while it is free), held by the system so it a…

- `cpushare.go` — Valid says whether v is one of the choices. · Valid, Supported, Apply
- `cpushare_linux.go` — place is where Covey itself runs below the systemd user manager. · supported, place, findPlace, busPath, cgroupOf, ended, within, unitOf, transient, idle +8
- `cpushare_other.go` — (no header) · supported, apply
- tests: `cpushare_linux_test.go`

### `internal/devmode/`

Package devmode is Covey's Developer Mode: an owner switch that lets this device's own Termux and paired devices with terminal access read the app's logs and errors and…

- `devmode.go` — Flag is the stored switch. · Flag, Read, Enabled, Set, Request, Handle, Logs
- tests: `devmode_test.go`

### `internal/discovery/`

Package discovery implements the bounded DNS-SD subset Covey needs.

- `interface_android.go` — Android blocks unprivileged netlink enumeration on recent releases. · networkInterface
- `interface_other.go` — (no header) · networkInterface
- `mdns.go` — (no header) · Advertise, Browse

### `internal/features/`

- `features.go` — (no header) · Action, Module, Registry
- `inventory.go` — Service descriptors and versioned, dependency-checked activation choices for one device. · Descriptor, CatalogFor, Inventory, Default, Find, ValidateCatalog
- `server_parts.go` — The part a Server Agent runs for a device's add-on: which ones exist, and adding or removing them with the services they need. · ServerPart, NeedServer, PartsFor
- tests: `inventory_test.go`, `server_parts_test.go`

### `internal/feedback/`

Package feedback stores the Covey problems and ideas the owner or an agent wrote down on this device, with stable IDs and a done state.

- `feedback.go` — Report describes a Covey bug, workflow hurdle, or improvement. · Report, Update, List, Store
- tests: `feedback_test.go`

### `internal/files/`

- `exclusions.go` — Exclusions are exact paths relative to the selected transfer root. · ValidateExclusions, Excluded
- `manifest.go` — ContentXXH64 identifies the ordered, verified entries independently of the selected provider and path on either device. · ContentXXH64, Manifest, ManifestWithin
- tests: `manifest_test.go`

### `internal/filesproviders/`

- `documents.go` — Documents delegates scoped SAF/Termux reads to the Android application UID. · Documents, NewDocuments
- `native.go` — RelativeDirectory maps a canonical native path into this provider's live root. · Native, NewNative, ValidPath
- `provider.go` — (no header) · Scope, StagedWrite, Provider, Registry
- tests: `documents_test.go`, `native_test.go`

### `internal/fileutil/`

Package fileutil provides atomic file writes and small string helpers shared across Covey's Go packages.

- `fileutil.go` — WriteAtomic writes data to path via a synced temp file in the same directory and an atomic rename. · WriteAtomic, WriteAtomicSyncDir, FirstNonEmpty
- tests: `fileutil_test.go`

### `internal/firewall/`

Package firewall opens (and closes) Covey's agent port in the Linux firewall.

- `firewall.go` — Script returns the root script. · Script, Active, Result, Run, ManualCommand
- `firewall_linux.sh` — Covey firewall helper.
- tests: `firewall_test.go`

### `internal/hostkeys/`

Package hostkeys keeps this device's one SSH host key, which every Covey SSH server presents and paired devices check.

- `hostkeys.go` — AppFilesDir returns the Android app files directory for a state/var root: the folder holding Termux's usr and home (com.termux layout). · AppFilesDir, Path, LoadOrCreate
- tests: `hostkeys_test.go`

### `internal/httputil/`

Package httputil provides shared JSON request decoding and response/error writers for Covey's HTTP handlers.

- `httputil.go` — ErrorBody is the standard JSON error payload returned by Covey's HTTP endpoints. · ErrorBody, WriteJSON, WriteError, DecodeJSON
- tests: `httputil_test.go`

### `internal/hubmigrate/`

- `links.go` — Each agent's user rules file pointed at the hub's AGENTS.md: the check, the repair, and the agents it knows. · CheckLinks, RepairLinks, State, Status
- `migrate.go` — Moves a device's shared agent rules, memories, guides and sessions into the Agent Hub folder (~/.afzl-covey), repairs each agent's rules link, and deletes the originals… · Options, Move, Link, Rollback, Scan, ScanHome, Apply, Cleanup
- tests: `migrate_test.go`

### `internal/hubstore/`

Package hubstore is the Agent Hub's encrypted credential store: entry names readable with the device key alone, values sealed to a key that only the owner's PIN (with th…

- `devicekey.go` — The device key held in memory when the platform keeps it (Android Keystore): the app unwraps it and hands it to the agent, so it is never stored in the clear. · HeldKey, NewHeldKey
- `leases.go` — Use leases for rotating credentials, the activity log, RAM-only file leases, the import from a plaintext secrets folder and the inbox sweep that encrypts credentials age… · Activity, WriteLeaseFile, SweepFiles, ReleaseFile, ImportResult, Guess
- `store.go` — WaitError says how long to wait before the next PIN attempt. · WaitError, InUseError, Entry, Lease, Status, Store, Open, CheckPIN, ValidName
- `sync.go` — Zero-knowledge encrypted credential store sync helpers: exports and applies store public/recovery metadata, encrypted index and blobs verified by XXH64 while keeping eac… · SyncMeta, SyncBlobMeta, SyncSnapshot, ValidBlobID
- tests: `devicekey_test.go`, `store_test.go`, `sync_test.go`

### `internal/linkctl/`

Package linkctl inspects wireless/USB capabilities and orchestrates wired USB ADB, 5GHz/6GHz Wi-Fi 6 Hotspot, and Wi-Fi Direct connections without routing or system edit…

- `linkctl.go` — FreqToChannel converts a Wi-Fi center frequency in MHz to its channel number. · FreqToChannel, ChannelToFreq, ParseIwListDetails, ParseIwRegCountry, ParseIwListCapabilities, FindADBPath, USBADBSerials
- `linkctl_android.go` — (no header) · DetectCapabilities, WifiLinkDetails, Prepare, JoinWifiNetwork, Restore, ActiveDirectLink, CloseWifiDirect
- `linkctl_linux.go` — ParseIwLinkDetails extracts real negotiated frequency, band, bandwidth, and Wi-Fi standard from `iw dev <iface> link` + `info`. · ParseIwLinkDetails, WifiLinkDetails, DetectCapabilities, CanSetRegDomain, EnsureRegDomain, RunADBReverse, JoinWifiNetwork, RestoreWifi, Prepare, Restore +1
- `p2p_linux.go` — (no header) · CloseWifiDirect
- `p2p_other.go` — (no header) · CloseWifiDirect
- tests: `linkctl_linux_test.go`, `linkctl_test.go`

### `internal/links/`

Package links is the public contract between Covey and a link plugin, which carries connections between devices (docs/PLUGINS.md): one JSON line each way on a private so…

- `links.go` — Request is one line from Covey to the link. · Request, Reply, Incoming, Conn, Ask, Handler, Serve, Splice, Deliver, AcceptIncoming +2
- `provider.go` — The transport Covey dials with for any link that runs as its own program. · Provider
- tests: `links_test.go`

### `internal/linuxtray/`

Package linuxtray shows a StatusNotifierItem (the "app indicator" used by KDE Plasma, COSMIC and GNOME with the AppIndicator extension) with a com.canonical.dbusmenu men…

- `symbolic.go` — installSymbolicIcons writes the symbolic icons under the user's icon folder and returns that folder for IconThemePath ("" when it cannot). · symbolicSVG, installSymbolicIcons, onStroke, inMark, symbolicImage
- `tray.go` — Item is one menu entry. · Item, Separator, Tray, Watcher, New
- tests: `tray_test.go`

### `internal/mcpgate/`

Package mcpgate lets agents use the MCP servers in Covey's registry without loading them: a server starts at its first call, its list of tools is remembered on disk, and…

- `client.go` — MCP client connections: a program over its standard input and output, or an address over streamable HTTP. · conn, message, rpcError, stdioConn, tail, startProgram, httpConn, openAddress
- `gate.go` — Tool is one tool as its server describes it. · Tool, Listing, Server, Gate, Hub, Usable
- `projects.go` — Which MCP servers a project's chats see from the start (~/.afzl-covey/mcp/projects.json on this device), and the one-time change from agents that load every server to se… · ProjectsFile, ProjectServers, SetProject, Connect, Disconnect, OnDemand
- tests: `gate_test.go`

### `internal/mcpreg/`

- `agents.go` — Each coding agent's own MCP config (Claude, Codex, Qwen, Gemini, Antigravity): where it lives, how its entries map to a registry Def, and how a new entry is written in i… · Target, Targets, InlineSecrets
- `apply.go` — Plan and apply the registry: what each agent config gains, loses or changes, then the edit itself, with a backup in the hub's .rollback folder and a re-read so a config… · Change, Found, Plan, Result, Options, ReadAll, Ensure, MakePlan, Apply
- `files.go` — Surgical edits of agent config files: only the top-level mcpServers value of a JSON config and only the changed [mcp_servers.NAME] tables of a Codex TOML config are rewr… · jsonServers, parseJSONServers, keyStart, lineIndent, renderJSON, parseTOMLServers, tomlHeader, splitDotted, renderTOML
- `registry.go` — The Agent Hub's MCP registry (~/.afzl-covey/mcp/servers.json): one list of MCP servers, seeded from every agent's own config, with a per-agent switch for each server. · Def, Same, HasKept, CommandLine, Server, Registry, Path, Load, Save, ValidName +3
- tests: `mcpreg_test.go`

### `internal/mediastream/`

Package mediastream lets this device's players stream a paired device's files over loopback HTTP with Range support, a bounded read-ahead cache and a verified "keep whol…

- `cache.go` — Source reads one paired device's files. · Source, KeepStatus, Status
- `fs_linux.go` — Linux and Android file operations: hole punching for evicted cache blocks and moves that never replace an existing file. · punchHole, moveNoReplace, unsupported, lockDir, removeIfUnlocked
- `fs_other.go` — Portable fallbacks for hole punching and no-replace moves outside Linux and Android. · punchHole, moveNoReplace, lockDir, removeIfUnlocked
- `keep.go` — "Keep whole file": fills a streamed file's missing blocks while it plays, checks it with XXH64 against the peer and saves it without overwriting anything. · digestAt, placeNoReplace, safeName
- `server.go` — Loopback HTTP server for streamed peer files: token-checked URLs, standard Range responses, status, keep and forget. · Options, Server, NewToken, New, RemoteError, PrepareCacheDir
- `source.go` — Source backed by an authenticated Covey peer client: stat, XXH64-checked ranges and the peer's own whole-file XXH64. · PeerSource
- tests: `mediastream_test.go`

### `internal/metered/`

Package metered tells whether this device's internet is unmetered: the owner's list of free Wi-Fi networks when set, else the system's own metered flag (NetworkManager o…

- `metered.go` — Network is this device's default network as far as downloads care. · Network, Current, FreeWiFi, FreeWiFiUpdated, CleanFreeWiFi, WithFreeWiFi, SaveFreeWiFi, Now
- `network_android.go` — Reads the default network the app publishes (STATE/metered.json, NetworkState.kt): Android's own metered flag. · networkFromState
- `network_linux.go` — Reads the default network from NetworkManager over D-Bus: its metered flag and, for Wi-Fi, the network's name. · currentNetwork, networkFromState
- `network_other.go` — Other systems have no metered-network source yet: every network counts as metered. · networkFromState

### `internal/migrate/`

Package migrate carries a device's Covey state forward across releases.

- `migrate.go` — Env is what a step may touch. · Env, Step, Record, HistoryEntry, Report, Steps, PendingStep, Pending, Run, UpgradeUnitText
- tests: `migrate_test.go`

### `internal/netgw/`

Package netgw applies local outbound policy before Covey opens a peer stream or sends a request.

- `gateway.go` — Features returns the rule names supported by this version of the gateway. · Features, Feature, LocalOnly, NoPushWake, IsNoPushWake, WithFeature, CheckDial, Check, AllowsTransport, Dial
- `switch.go` — Coordinates unified peer link/transport switching and pauses concurrent requests while a dropped route recovers. · LinkSwitcher, NewLinkSwitcher, IsTransientLinkError
- tests: `gateway_test.go`, `switch_test.go`

### `internal/netgw/process/`

- `android_root.go` — Applies explicit Android destination denies to Covey's app UID using owned iptables chains. · ApplyAndroidRoot
- `policy.go` — Defines the shared destination rules for terminal and agent processes. · ProcessPolicy, ProcessPolicyPath, LoadProcessPolicy, SaveProcessPolicy, SetProcessProxyEnv
- `proc_owner.go` — Resolves local socket ports to our own UID's PID and process name via /proc without root, and persists live gateway/proxy flows. · FlowRecord, ProxyFlowsPath, VPNStatusPath, LookupLocalPortOwner, ReadGatewayFlows, TrackedFlow, FlowTracker, NewFlowTracker, FlowWriter
- `proxy.go` — Runs a private authenticated loopback proxy for managed tools that honor proxy variables. · ProxyBlockedCount, ProcessProxyAddress, DialProcess, ServeProcessProxy
- `scope.go` — Starts managed Linux tools in dedicated systemd scopes and limits filtering to their sockets. · ProcessCommand, EnterProcess
- tests: `process_test.go`

### `internal/netgw/socket/`

Package socket centralizes Covey-owned OS sockets and system DNS beneath the peer gateway.

- `socket.go` — Dialer carries the provider's binding, deadline and platform socket controls to the OS. · Dialer, DialTimeout, LookupIPAddr, LookupHost, LookupAddr, ResolveTCPAddr, ResolveUDPAddr, HTTPClient

### `internal/netstats/`

Package netstats counts Covey's own network bytes by service, transport and link (never the whole device's), and keeps per-process totals in the state folder so the app…

- `activity.go` — Tracks who is using SSH, remote desktop, files or the terminal right now, and in which direction. · Activity, Begin, SetActive, Activities, AutoFlush, SetTerminalCommand, TerminalCommand
- `history.go` — Keeps hourly samples of the counts so Home can show the last 24 hours or 7 days instead of everything since boot. · Window
- `link.go` — Finds the network link (interface name) a connection uses, from its local address. · LinkOf, DefaultLink, Addresses
- `netstats.go` — Key says what a byte was for, how it travelled and on which network link. · Key, Add, Record, Records, SetDefaultService, Meter, NewMeter, Conn, Wrap, MeterOf +7
- `platform_linux.go` — Linux and Android specifics: interface addresses without netlink (refused to Android apps) and the boot clock. · fallbackLinks, uptime
- `platform_other.go` — Platforms other than Linux and Android: net.Interfaces only, and /proc/uptime for the boot time. · fallbackLinks, uptime
- `store.go` — Keeps each Covey process's byte counts in STATE/netstats and adds them up since the device started. · Dir, MarkTerminalBusy, Flush, GatewaySummary, Snapshot, Read, ReadUID, ResetTotals, CloseTerminalInterval
- tests: `netstats_test.go`

### `internal/opgrant/`

Package opgrant keeps operator grants: short-lived tokens a device that operates a chat on another device hands to that device, so the chat's agent may use this device's…

- `opgrant.go` — Grant is one issued token, stored by its hash only. · Grant, Store, Open
- tests: `opgrant_test.go`

### `internal/peerlink/`

Package peerlink records which link (LAN, Tailscale direct or DERP, WireGuard, Covey relay, ADB) each Covey service last used to reach a paired device, in STATE/links, s…

- `live.go` — Says whether a recorded link can still carry a new connection: a closed LAN link to an address on another network, or one that no longer answers, must not read as "LAN d… · Prober, TCPProbe, Verify
- `peerlink.go` — Link is one service's link to a peer. · Link, NormalizeTransport, NetworkKind, Describe, Dir, Write, Read, Refresher, Recorder, Configure +2
- tests: `live_test.go`, `peerlink_test.go`

### `internal/platform/`

- `battery.go` — Battery returns the local device's battery, when the platform reports one. · Battery
- `network_android.go` — Bind only this native process to the explicitly selected Android Network. · BindNetwork, RebindNetwork, BindSocket, BindSocketToNetwork
- `network_other.go` — (no header) · BindNetwork, BindSocket, RebindNetwork, BindSocketToNetwork
- `platform.go` — (no header) · Capability, Event, Provider, Registry
- `socket.go` — SocketControl applies Android's public per-socket Network binding to sockets created by Go's syscall path as well as libc-created sockets. · SocketControl
- `termux_home.go` — LockTermuxHome keeps the Home directory attached to running shell sessions while allowing read-only backups. · LockTermuxHome
- tests: `battery_test.go`

### `internal/projectsync/`

Package projectsync builds private projections of explicitly approved, persistent project data and records authenticated writer ownership.

- `git.go` — (no header) · GitState, Preflight
- `import.go` — Apply puts a verified projection into approved project paths. · ImportReceipt, Apply
- `journal.go` — (no header) · Journal
- `projection.go` — Build publishes a new projection at an explicit, initially absent destination. · Projection, Build
- `revision.go` — (no header) · Revision, Proof, SignedRevision, JournalState, Rejection
- `working.go` — BuildWorking stages every regular working file except Git metadata at any depth. · BuildWorking
- `working_import.go` — SnapshotWorking records content without copying a second baseline tree. · WorkingState, SnapshotWorking, ApplyWorking, CheckWorkingDeletes, ApplyWorkingDeletes
- tests: `journal_test.go`, `working_import_test.go`, `working_test.go`

### `internal/pty/`

Package pty provides zero-dependency Linux/Android PTY allocation and resize helpers.

- `pty.go` — ClampSize bounds terminal dimensions to safe PTY limits. · ClampSize, Open, SetSize

### `internal/publicshare/`

Package publicshare serves individually selected files and folders to unpaired devices over read-only HTTP and FTP.

- `config.go` — Active reports whether a share may be served at the given time. · Share, Config, DefaultConfig, Load, Save, NewShare, ValidCode, NewCode, AssignCodes, GeneratePassword
- `ftp.go` — ServeFTP runs a read-only, passive-only FTP service. · ftpSession, listenPassive, listLine, mlsxFacts
- `guard.go` — PrivatePeer reports whether addr belongs to a local, private or Tailscale/CGNAT range. · PrivatePeer, Server, NewServer
- `http.go` — HTTPHandler serves /s/<token>/... · admitListener, stringAddr, listingRow, crumb, escapePath, humanSize, newHTTPServer
- `run.go` — ReadStatus returns the most recent status, or nil when no server reported one. · ListenerStatus, Status, ReadStatus, Run, ServeUntilIdle, LocalAddresses
- `sharefs.go` — shareFS confines every lookup with os.Root. · shareFS, openShareFS, clean, named, virtualDir
- `watch.go` — configWatch wakes an idle server when the share configuration changes. · configWatch, newConfigWatch, configStamp
- tests: `publicshare_test.go`

### `internal/push/`

Package push sends Firebase Cloud Messaging (HTTP v1) wake messages with a service account key, using only the standard library: an RS256 JWT buys an OAuth token, which…

- `fcm.go` — ServiceAccount is the part of a Google service-account key file the sender needs. · ServiceAccount, FCM, LoadServiceAccount, New
- `gateway.go` — The push gateway is a loopback-only HTTP service next to covey-relay: the relay asks it to wake a device, and only this process holds the Firebase service-account key. · Sender, Handler, ValidToken, Listen
- tests: `push_test.go`

### `internal/relayserver/`

- `main.go` — Command-line entry for a relay (`covey-core relay-serve`), shared with tests: the Rust covey-relay's flags and its COVEY_RELAY_PING_MS setting. · Main
- `proto.go` — Relay wire format, device identity, hello and join-pass checks and the signed fleet policy, matching the Rust covey-relay (docs/RELAY.md). · DeviceID, IsDeviceID, Hello, DevicePolicy, Policy
- `push.go` — Push wakes for the relay: Firebase client options announced in "ready", push-token checks, per-pair and daily wake limits, and the loopback push-gateway call. · LoadPushClient
- `server.go` — The relay server inside covey-core: WebSocket accept, hello authentication, presence, parked connections, stream splicing, policy storage and push wakes, wire-compatible… · Config, Server, New
- tests: `proto_test.go`

### `internal/remotedesk/`

Package remotedesk implements covey-rd/1, Covey's remote desktop protocol.

- `android_app.go` — The phone clipboard: the app sends changes it can see (Android limits background reads) and applies the viewer's text. · androidApp, androidSource
- `audio_linux.go` — (no header) · gstAudio, startGstAudio
- `audioplay_linux.go` — AudioPlayer plays a host's Opus stream on this desktop (Pulse/PipeWire) with a short buffer; lost or late packets are concealed by the decoder. · AudioPlayer, NewAudioPlayer
- `audioplay_other.go` — AudioPlayer is only available on Linux desktops; other viewers relay packets to their app. · AudioPlayer, NewAudioPlayer
- `clipboard_linux.go` — waylandEnv returns the environment for Wayland clients, finding the session socket when the agent (a systemd user service) lacks it. · wlClipboard, waylandEnv, startWlClipboard, desktopSource, withDesktopExtras
- `decode_linux.go` — decoderAPI holds the extra GStreamer calls used for decoding. · ShmRenderer, NewShmRenderer
- `drm_linux.go` — kmsCard is an open DRM device. · KMSProbe
- `gst_linux.go` — cString copies a NUL-terminated C string. · gstAPI, loadGst, cString, h264Encoder, pickEncoder, gstSource, startGst, isKeyframe, dlopen, register
- `helper_other.go` — HelperMain handles privileged helper subcommands; none exist here. · HelperMain
- `host.go` — SourceInfo describes an opened capture. · SourceInfo, Source, ClipboardSource, CursorSource, AudioSource, Backend, BackendSpec, Register, Backends, BackendStatus +4
- `input.go` — Event is one decoded input event. · Event, EncodeInput, DecodeInput
- `keymap.go` — asciiKey returns the evdev key and whether Shift is needed for r. · asciiKey
- `kms_gst_linux.go` — dmabufCaps is the appsrc caps string for frames like f. · gstDmabufAPI, loadGstDmabuf, dmabufCaps, kmsImportCheck
- `kms_linux.go` — passwordlessSudo reports whether `sudo -n` works. · HelperMain
- `portal_linux.go` — request calls a portal method that answers through a Request object and waits for its Response signal. · waylandAvailable, waylandBackend, tokenPath, portalSession, randToken
- `protocol.go` — Hello describes one side's capabilities. · Hello, Config, Feedback, AudioPacket, EncodeAudio, DecodeAudio, Cursor, Bye, Frame, Conn +5
- `testpattern_linux.go` — The test pattern exercises the full encode and transport path without a screen capture permission prompt. · testPattern, testCursorSource, testCursorPNG
- `uinput_linux.go` — uinputInput turns covey-rd/1 events into uinput events. · UinputSelfTest
- tests: `clipboard_linux_test.go`, `clipboard_test.go`, `gst_linux_test.go`, `kms_linux_test.go`, `remotedesk_test.go`, `uinput_live_test.go`

### `internal/ring/`

Package ring lets a paired device ring, notify or vibrate this one (to find it, or to get attention): the request format and the private inbox the app plays from.

- `ring.go` — Request is what the sender posts. · Request, Event, ValidMode, InboxDir, Receive
- tests: `ring_test.go`

### `internal/selfexe/`

Package selfexe finds the Covey program that commands and saved settings must start: Covey itself, also from inside an add-on's separate program.

- `selfexe.go` — Path is Covey's own executable. · Path, Environ

### `internal/server/`

- `actions.go` — (no header) · agentActions
- `agents.go` — Serves a paired device's chat alerts: its subscription (on, paused, off) and answers sent from a chat alert's notification.
- `alerts.go` — Receives "an agent needs you" alerts from paired devices this one subscribed to, or started agent chats on (POST /v1/alerts).
- `chat.go` — Serves this device's agent chats to paired devices that hold its "Terminal and commands" grant (`/v1/chat/…`), so a phone sees and steers chats running on the laptop and… · chatStreamWriter, projectArchive, hubPath, updateSharePath, hubNeed, hubLevelName
- `desktop.go` — desktopAvailable caches whether any capture backend works; /v1/device is polled, and probing the portal and GStreamer each time would be wasteful. · DesktopFeatures
- `devmode.go` — Serves Developer Mode to paired devices: with the switch on here and terminal access granted, a device can read this app's logs and errors and drive its screens.
- `files.go` — Serves this device's allowed folders to paired devices: roots, listings, ranges, manifests, tar and media streams. · remoteFiles
- `introduce.go` — introduce pairs this device with another device on the word of a paired device the owner allowed to introduce (the "introduce" access).
- `link_lease.go` — The local Agent owns the deadline; losing the network/control client does not cancel rollback. · signalLeaseBegun, leaseSignal
- `modules.go` — Apply live per-device service policy to matched routes, including older peers that skip discovery. · routeModule, featureModule
- `monitor.go` — Serves this device's CPU, memory and GPU readings to paired devices the owner allows.
- `operate.go` — Operator grants on the operating device (`/v1/operate…`): a device running a chat that this device operates presents the token it was given, and may then reach this devi…
- `packages.go` — Hands signed offline packages installed here to paired devices, which check the signature themselves.
- `program_proxy.go` — The reverse proxy from the peer server to an add-on's program: streams, upgrades and errors unchanged. · newProgramProxy
- `programs.go` — Add-on programs behind the peer server: each built-in one registers its routes and features; requests for one that is installed separately are handed to its program, whi… · Programs, AgentWatch, ExposedPort, OperateHooks
- `relay_offer.go` — relayOffer saves the relays a relay owner offers.
- `ring.go` — Receives ring, notify and vibrate requests from paired devices (POST /v1/ring).
- `server.go` — AgentStats tracks live connection and byte counters across listeners. · AgentStats, AgentStatsSnapshot, Server, New
- `server_addons.go` — A Server Agent's services for the owner's devices (GET/POST /v1/addons/server): a device tells it which add-ons it has, and the matching server parts come and go with th…
- `sessions.go` — Counts live Agent SSH and remote desktop sessions in this agent, whatever transport carries them, so wake on demand never dozes (and pauses tsnet or WireGuard) under an… · SetOnSessionEnded, LiveSessions, LastSessionEnded, HoldSession
- `share_file.go` — (no header) · shareFile, shareDeadline, respondSharedPayload
- `share_text.go` — (no header) · shareText
- `ssh.go` — (no header)
- `ssh_access.go` — What Covey itself needs to know about SSH: whether the owner allows it and this device's host key. · runsAsLinuxRoot
- `stream_deadline.go` — Renew a stream's I/O budget while bytes move, without updating the socket's timer on every small read or write. · streamDeadline, streamReader, beginStreamUpload, streamWriter, beginStreamDownload, readCloser, hijackedSSHConn
- `sync.go` — (no header) · folderSync
- `sync_manager.go` — The folder sync controller as the peer server sees it. · SyncManager
- `tailnet_pair.go` — TailnetTagSource is attached only to a listener whose ingress is authenticated by Tailscale. · TailnetTagSource
- `terminal_files.go` — (no header)
- `termux_files.go` — Verified copy and move into a paired device's granted Termux Home export, for peers with the per-device Termux files grant. · termuxFiles, managedFileError
- `update.go` — UpdateOffer is shown to the owner, who decides whether to install it. · UpdateOffer, ReadUpdateOffers, EditUpdateOffers
- tests: `acl_test.go`, `actions_test.go`, `agents_test.go`, `alerts_test.go`, `announce_test.go`, `chat_test.go`, `devmode_test.go`, `hostkey_test.go`, `link_lease_test.go`, `main_test.go`, `module_policy_test.go`, `modules_test.go`, `operate_test.go`, `programs_test.go`, `ring_test.go`, `server_addons_test.go`, `server_test.go`, `share_text_test.go`, `ssh_test.go`, `sync_test.go`, `tailnet_pair_test.go`, `termux_files_test.go`, `traffic_test.go`, `update_test.go`

### `internal/sshserver/`

Package sshserver provides shared in-process SSH server session, PTY, exec, and SFTP handling.

- `sshserver.go` — ResolveShell picks the interactive shell and starting directory for varRoot/stateDir. · ResolveShell, AllowEnvKey, WithNetworkState, WithPeer, ServeSessionChannel, HandleMTLSConn
- `workspace.go` — The workspace is the host's own tmux: a paired device's terminal joins the session already running there (the most recently used one), and Files follows the same panes. · WorkspaceSupported, WorkspaceDirectories, WorkspaceOpenDirectory, WorkspacePaths, ParseWorkspacePaths
- tests: `activity_test.go`, `sshserver_test.go`, `workspace_test.go`

### `internal/storage/`

Package storage owns the shared SQLite database and explicit schema migrations.

- `acl.go` — PresetTrustedACLPolicy returns a Tailscale-style starter policy where tag:trusted devices have full access and tag:guest devices only get text sharing + file browse. · ACLRule, ACLPolicy, ACLDecision, PeerACLEvaluation, PresetTrustedACLPolicy, NormalizeACLTag
- `actions.go` — ActionRequestState handles idempotent remote requests. · ActionRequest
- `connection.go` — LinkEndpoint is the device's saved address for a transport other than LAN. · Connection, PeerContact, PeerAction, PeerSSHProfile
- `device_groups.go` — DeviceGroup is one group. · DeviceGroup
- `endpoints.go` — Keeps the cached peer endpoints honest: an endpoint that refused a connection is dropped, and a verified one replaces the older ports its host used (an agent listens on…
- `guest.go` — (no header) · GuestGrant
- `introduce.go` — MayIntroduce reports whether the device was explicitly given the right to introduce others.
- `link_lease.go` — LinkLease survives the control connection and contains no network credentials. · LinkLease
- `link_operation.go` — LinkOperation journals metadata only: never SSIDs, passphrases or credentials. · LinkOperation
- `modules.go` — Persist module choices and one recovery snapshot atomically without changing peer grants. · moduleSignal, decodeInventory
- `network_policy.go` — NetworkPolicy stores availability, independently of runtime readiness.
- `outbound_rules.go` — Stores per-device outbound connection rules using versioned local preferences.
- `peer_access.go` — PeerAccess is one device's explicit grant. · PeerAccess, HubAllows
- `preference.go` — Preference reads one raw preference value.
- `relay.go` — RelayEndpoint is one covey-relay server (docs/RELAY.md). · RelayEndpoint, RelaySettings, RelayInvite
- `server_addons.go` — What a Server Agent's paired devices need from it: each device's list, the parts added for them, and removing a part once no paired device needs it. · ServerNeeds, ServerNeedsUpdate, ServerSent
- `share_text.go` — TextShareAccess returns or changes the local owner's grant for one paired sender. · aclResourceForSharePrefix
- `ssh_access.go` — SSHAccess is separate from pairing and file grants. · SSHAccess
- `ssh_hosts.go` — SSHHost is persistent trust metadata. · SSHHost
- `ssh_names.go` — NormalizeSSHName lowercases and trims a name; it returns "" for an invalid name. · NormalizeSSHName
- `store.go` — Privileged network services share this user-owned state with the GUI. · Store, Peer, EndpointObservation, Export, Open, Hash
- `sync.go` — (no header)
- `tailnet_pair.go` — (no header) · evaluatePeerPolicy
- `terminal_usage.go` — RecordTerminalUse counts only terminals opened against a currently saved host or paired peer. · TerminalUsage
- tests: `acl_test.go`, `device_groups_test.go`, `introduce_test.go`, `invitation_pairing_test.go`, `link_lease_test.go`, `link_operation_test.go`, `modules_test.go`, `network_policy_test.go`, `peer_access_test.go`, `schema_upgrade_test.go`, `server_addons_test.go`, `store_test.go`, `terminal_usage_test.go`

### `internal/synccontrol/`

Package synccontrol supervises bounded endpoint-to-endpoint sync jobs.

- `control.go` — The endpoint can have independent GUI workers and a server. · Binding, Job, Manager, New, Networks
- `firewall.go` — A user-approved job may open only its exact source/destination/port rule. · openFirewall, privilegedOutput
- `jobs.go` — (no header) · storedJob, processMark
- `owner_stop.go` — Local owners can stop their own device's jobs without inheriting or changing any remote controller's continuing permission.
- `tunnel.go` — endpointTunnel is local to a transferring endpoint, never a controller relay. · endpointTunnel, newEndpointTunnel
- `worker.go` — Network administration can remain privileged while file engines and imports run as the state owner. · workerIdentity, stateWorker, boundedError, readWorkerLine
- tests: `control_test.go`

### `internal/syncproviders/`

Package syncproviders defines the registered sync engines and approval contract.

- `provider.go` — Approval must be issued by the central ownership/policy controller, not a provider. · Plan, Approval, Digest, Receipt, Provider, Registry

### `internal/syncproviders/syncthing/`

Package syncthing controls an external Syncthing executable in an isolated Covey profile.

- `profile.go` — The app supplies its packaged engine explicitly. · Info, Profile, Open
- `projection.go` — ReplaceProjection serializes staging with the sync daemon. · StagedProjection
- `registration.go` — Different projections must not inherit each other's engine index vectors. · Registration
- `rest.go` — (no header) · restClient, newREST
- `session.go` — (no header) · ValidateRoute
- tests: `engine_test.go`, `registration_test.go`

### `internal/sysstats/`

Package sysstats reads this device's CPU, RAM and GPU use for `GET /v1/chat/system`, sharing one bounded sample between every viewer.

- `android.go` — Android readout: RAM for every tier; CPU and GPU directly where the kernel allows, else through live root or the app's Shizuku/Local ADB shell. · androidSource, directProbe, newAndroidSource, rootEnabledPref, findSu, shellStat
- `androidgpu.go` — Android GPU sources (MediaTek ged, Qualcomm kgsl, Mali devfreq) and their busy figure, ported from the app's terminalSystemStats in MainActivity.kt. · gpuSrc, parseGPUInit, at, oppKhz, gpuSampleScript, shQuote, gpuDirectLines, powerState, parseGPULines, detectGPUDirect
- `i915_linux.go` — Intel GPU (i915) use from the kernel's engine busy counters, as intel_gpu_top reads them: the perf PMU needs CAP_PERFMON (or perf_event_paranoid <= 0), so an unprivilege… · I915Busy, I915ViaHelper
- `i915_other.go` — Platforms without Linux perf: no Intel GPU counters. · I915Busy, I915ViaHelper
- `linux.go` — Linux desktop readout: CPU from /proc/stat deltas, RAM from /proc/meminfo, GPU from amdgpu's gpu_busy_percent or the Intel i915 perf counters. · linuxSource, newLinuxSource, parsePercent, clampPct
- `proc.go` — Parses /proc/stat and /proc/meminfo and turns two counter readings into a busy percentage. · ticks, parseCPULine, parseProcStat, memory, parseMeminfo, round2, busyPercent, meter, sleepCtx, probe +1
- `shell.go` — A persistent privileged shell for Android readouts: `su` (live root) or the app's shell-user socket (Shizuku, root as uid 2000, Local ADB). · shell, newShell, isDigits, startRoot, writeFrame, readFrame, stdinFrames, startShellUser
- `sysstats.go` — Stats is the readout, with the keys of the Android app's terminalSystemStats map (app/lib/features/system_stats.dart parses both). · Stats, Need, ParseNeed, Sampler, New
- tests: `i915_linux_test.go`, `sysstats_test.go`

### `internal/tailnetipc/`

Package tailnetipc defines the private, versioned app-local tsnet sidecar API.

- `protocol.go` — (no header) · Request, Path, Peer, SSHSession, ProxyDestination, ProxyStats, Response, Client
- tests: `protocol_test.go`

### `internal/tmuxtabs/`

Package tmuxtabs gives every tmux window tab a filled-circle state icon, for the Termux tmux bar.

- `tabs.go` — Session is what Covey knows about an agent CLI running in a pane. · Session, Classify, AgentState, PlainState, CommandIcon, Compact, PromptLabel, SetPanePrompt, Refresh, Main
- tests: `tabs_test.go`

### `internal/toolupdate/`

Package toolupdate keeps coding-agent CLIs (and Termux's packages) from updating themselves, shows which updates are available, installs them on unmetered networks, and…

- `api.go` — HTTP API under /v1/chat/updates (served beside the chat API, so paired devices reach it with the same Terminal and commands grant): status, check, update now, settings,… · longWrite, serveFile, code, send, fail
- `hold.go` — Stops coding-agent CLIs updating themselves: keys in their own settings files (edited in place, other keys and their order kept) and environment variables exported for s… · HoldResult, HoldEnv, HoldStampsBefore
- `lan_sync.go` — Automatic LAN peer-to-peer sync of universal models (STT/TTS/LLMs) and architecture-matched Covey core/APK releases, with XXH64 verification and zero-prompt upgrades bet… · OfferModel, OfferArtifact
- `manager.go` — The updater: finds each tool's installed and newest version, keeps the CLIs from updating themselves, installs updates only on unmetered networks (or when the owner says… · Settings, ToolStatus, Status, Manager, New, CleanFreeWiFi
- `network.go` — The device's network as updates see it, from the shared metered check. · Network, CurrentNetwork, NetworkPolicy
- `registry.go` — Tool is one entry of the versioned registry of updatable tools. · Tool, Setting
- `share.go` — LAN sharing between paired devices of the same system and architecture: a device offers its tool installations (as tar bundles) and the Termux packages its upgrades down… · Peer, PeerSource, Offer, OfferTool, Deb
- `watch.go` — Notices a CLI that updated itself outside Covey (its program changed while Covey ran no update), records it with Covey's own update steps in a short activity list, and r… · Event
- tests: `lan_sync_test.go`, `signin_env_test.go`, `stamp_test.go`, `toolupdate_test.go`

### `internal/transcribe/`

Package transcribe turns a recorded voice message into text with Gemini (the owner's API key on this device, about 2 s) or, without a key, the signed-in Antigravity CLI…

- `transcribe.go` — Request is one recording: its bytes, MIME type (audio/aac, audio/wav…) and the language the speaker chose: "roman" (Roman Urdu, the default) or "en". · Request, Key, Available, Transcribe
- tests: `transcribe_test.go`

### `internal/transfer/`

Package transfer stages resumable, checksum-verified one-off downloads.

- `fallback.go` — Interrupted recognizes a broken stream. · RecoveryEvent, Route, Interrupted, RecoverPull
- `local_publish.go` — MoveLocalNoReplace renames an app-selected local item without overwriting an entry that appears at the destination. · MoveLocalNoReplace, PublishLocal
- `move.go` — RemoveVerified retires only entries verified at the destination. · RemoveVerified
- `pull.go` — (no header) · Source, StreamSource, Progress, Receipt, ValidateManifest, Pull
- `shared_file.go` — ReceiveSharedFile copies a single file into an already-open private directory, verifies its staged bytes, then publishes atomically without replacing a name. · SharedFile, SharedInboxEntry, ListSharedFileInbox, ReceiveSharedFile, OpenSharedFileInbox
- `shared_folder.go` — ReceiveSharedFolder verifies the private staged tree, then publishes it as one inbox entry after checking that the receiver still grants access. · SharedFolder, EncodeSharedFolder, EncodeManagedTree, ReceiveSharedFolder, ReceiveManagedTree
- `tar.go` — ShouldUseTar chooses streaming archive transport for multi-file directories where per-file HTTP range round-trips dominate transfer time. · ShouldUseTar, WriteTar, PullTar
- tests: `local_publish_test.go`, `move_test.go`, `pull_test.go`, `shared_file_test.go`, `tar_test.go`

### `internal/transport/`

Package transport describes byte streams independently of application features.

- `transport.go` — (no header) · Capabilities, NetworkCost, Candidate, Provider, Registry

### `internal/transport/direct/`

Package direct implements only explicitly selected on-link TCP networks.

- `direct.go` — NewCIDR serves the LAN the app selected. · Provider, NewCIDR
- tests: `direct_test.go`

### `internal/transport/relay/`

Package relay is the covey-relay transport: authenticated byte streams joined by the owner's relays over WebSocket/HTTPS (docs/RELAY.md).

- `conn.go` — wsConn is a net.Conn over binary WebSocket messages with ordinary deadline semantics: an expired read deadline interrupts Read but keeps the stream open. · wsConn, newWSConn, deadline, makeDeadline, isClosed
- `relay.go` — Endpoint is one relay. · Endpoint, Signer, NewSigner, SignGrant, ServerError, Client, DNSCache, Info, FetchInfo, ResolveHost +10
- tests: `dns_cache_test.go`, `redirect_test.go`, `relay_test.go`, `reliability_test.go`, `wake_test.go`

### `internal/transport/tailnet/`

- `android_vpn.go` — AndroidVPN uses the app-visible Android VPN Network without reading its private state. · AndroidVPN, NewAndroidVPN
- `tailnet.go` — Provider wraps app-only tsnet byte streams. · Provider

### `internal/transport/tailscaled/`

Package tailscaled uses an already-running system daemon through its public local API.

- `tailscaled.go` — (no header) · Provider

### `internal/transport/wireguard/`

Package wireguard implements WireGuard transport discovery, direct-on-LAN preference, userspace (non-rooted netstack) and kernel (rooted module) backend selection.

- `wireguard.go` — ScopeAllowedIPs strips default/internet routes (0.0.0.0/0, ::/0, split-default /1, public CIDRs) so WireGuard never routes general device traffic even when running on th… · PeerConfig, Config, DetectBackend, GenerateKeyPair, ConfigPath, ScopeAllowedIPs, ParseConf, ImportConf, DeleteConfig, LoadConfig +4
- tests: `wireguard_test.go`

### `internal/vault/`

Package vault implements encrypted folders in the Cryptomator vault format 8 (cipher combo SIV_GCM), so vaults can be synced through any cloud folder and opened with Cry…

- `content.go` — CleartextSize derives the plaintext length from a ciphertext file length. · CleartextSize
- `format.go` — Keys holds the 256-bit encryption and MAC master keys. · Keys, NewKeys
- `primitives.go` — cmac computes AES-CMAC (RFC 4493). · dbl, cmac, s2v, sivKeys, newSIV, keyWrap, keyUnwrap
- `reader.go` — FileReader decrypts a vault file on demand. · FileReader
- `rename.go` — renameNoReplace moves from to final, both relative to root, and never replaces an existing final. · renameNoReplace
- `store.go` — Store holds password vaults. · Store, IsPasswordID
- `transfer.go` — Import encrypts a local file or folder into vault folder dir. · Summary
- `vault.go` — Vault is an unlocked vault folder. · Vault, Entry, Create, IsVault, Unlock, ChangePassphrase, Open
- tests: `primitives_test.go`, `store_test.go`, `vault_test.go`

### `protocol/`

Package protocol defines the backwards-compatible Covey JSON wire schema.

- `addons.go` — Signed offline packages a paired device can hand on, and the monitoring feature name. · AddonPackage, AddonPackages, ServerAddonsRequest, ServerAddon, ServerAddons
- `introduce.go` — IntroducedPeer names the device being introduced. · IntroducedPeer, IntroduceRequest, IntroduceResponse
- `invitation.go` — InvitationCode encodes the information needed before authenticating the peer. · InvitationCode, ParseInvitation
- `software.go` — Software describes what a device runs, for version display and upgrades. · Software, LocalSoftware
- `sync.go` — SyncControl contains metadata only. · SyncControl, SyncNetwork, SyncLocation, SyncPair
- `types.go` — DeviceDisplayName expands a known factory model name without changing a device ID. · DeviceDisplayName, WifiLinkInfo, BatteryStatus, DeviceCapabilities, ConnectionPrepareRequest, ConnectionPrepareResult, Device, Invitation, RelayEndpoint, RelayInvite +15
- tests: `invitation_test.go`

### `relay/`

- `Cargo.toml` — (no header)

### `relay/src/`

- `main.rs` — covey-relay: joins authenticated Covey device streams over WebSocket (docs/RELAY.md).
- `proto.rs` — Wire format, device identity and signed fleet policy (docs/RELAY.md). · device_id, is_device_id, Role, Hello, verify_grant, signed_bytes, Verified, verify_hello, is_stream_id, DevicePolicy +2
- `push.rs` — Wake on demand: device push tokens, wake rate limits and the loopback push gateway (`covey-core push-gateway`), which alone holds the Firebase sender key. · Push, load_client, valid_token, Decision, Limits, Sent
- `relay.rs` — Connection handling: authentication, presence, parked connections and stream splicing. · ping_every, idle_limit, Relay, now_ms, ws_config

### `scripts/`

- `addon_key.sh` — The publisher key that signs Covey's offline packages.
- `addons_e2e.py` — Two-process add-on checks on loopback: bare and full devices, an earlier Covey, upgrade and downgrade, recovery, signed packages and idle use.
- `android_release_e2e.py` — Verify the optimized installed app against the already-authorized GUI fixture.
- `android_saf_e2e.py` — App-scoped export test after android_ui_e2e.py.
- `android_target.sh` — Shared ABI mapping for Android package and executable builds.
- `android_ui_e2e.py` — Explicitly authorized physical Covey UI test; no ADB/system changes.
- `build_addons.sh` — Signs everything a slim Covey downloads on demand as packages in artifacts/addons, with the signed list a download server needs: each add-on's program, the sync, Tailsca…
- `build_android_core.sh` — NDK-built app-private Covey for the APK: the bare core with the built-in terminal.
- `build_apps.sh` — (no header)
- `build_core.sh` — Builds the bare Covey and the separate program of every add-on for one target.
- `build_syncthing.sh` — Build a pinned external engine for Covey's app UID, never Termux/root.
- `build_tsnet.sh` — Isolated Go toolchain/dependencies; never replaces installed Go or Tailscale.
- `build_wg.sh` — (no header)
- `check.sh` — (no header)
- `check_linux_compat.py` — Fails when a built Linux app needs functions newer than Ubuntu 22.04 has (glibc 2.35, libstdc++ 12, GLib 2.72).
- `check_network_gateway.py` — Keep Covey-owned Go TCP, UDP, TLS and system DNS calls behind the gateway.
- `checksums.py` — XXH64 checksums compatible with xxhsum's default algorithm (seed zero).
- `covey_ssh.py` — Open an SSH alias on the currently authenticated Covey LAN or system tailnet.
- `cpu_share_e2e.py` — Checks a chat's CPU choice with a real Covey in its own folder and user service: cpu_share_e2e.py CORE (Linux with a systemd user manager, a few seconds).
- `deploy_covey_server.sh` — Deploys covey-core to a Linux server over SSH and makes it a Server Agent that also relays, in one covey-agent.service (covey-core server setup).
- `find_phones_adb.py` — Finds every paired Android phone at its current Wi-Fi address (waking it, following network and IP changes) through the Covey MCP adb_connect tool and prints the ADB ser…
- `gen_keyboard_skin_examples.py` — Writes the bundled example keyboard skins (app/assets/keyboard_skins/*.json and examples.json); run: python3 scripts/gen_keyboard_skin_examples.py app/assets/keyboard_sk…
- `gen_launcher_icons.py` — Generate Covey's theme launcher icons (Android adaptive vectors + SVG previews).
- `gen_project_map.py` — Regenerates the file index in docs/PROJECT_MAP.md from the tracked source tree.
- `go_notices.py` — Collect notices from exact Go module versions linked into packaged binaries.
- `guard_laptop_network.sh` — Arm a local NetworkManager restore independently of the session's internet.
- `lan_e2e.py` — Actual laptop <-> physical Termux test, using only disposable owned fixtures.
- `package_artifacts.py` — Package validated build outputs without building or installing an APK.
- `phone_build_test.sh` — Laptop-authoritative source -> unique disposable native Termux snapshot.
- `process_gateway_e2e.py` — Exercise Linux systemd session accounting and nftables filtering against a local server.
- `release_local.sh` — Builds, verifies and installs a signed local Covey release: laptop (with rollback and an agent restart that waits until no chat is working) and every phone on ADB.
- `serve_addons.py` — Serves the signed packages in artifacts/addons on this computer.
- `verify_release_apks.py` — Validate signed APKs and the files required by each release build.
- `waydroid_gateway_e2e.py` — Check outbound rules over direct LAN between two disposable Waydroid profiles.
- `waydroid_process_gateway_e2e.py` — Verify Android process traffic and isolation in a disposable Waydroid instance.

### `spikes/tsnet/`

- `main.go` — App-only Android/Linux tsnet sidecar. · classify, resolveTarget, tsnetSavedConfig, broker, run
- `network_android.go` — Android denies app UIDs netlink enumeration. · configureNetworkMonitor
- `network_other.go` — (no header) · configureNetworkMonitor
- `proxy_stats.go` — A proxy listener owns its telemetry and client sockets. · proxyBytes, monitoredProxy, newMonitoredProxy, proxyClient, halfCloseWrite, proxyUpstream
- `ssh_server.go` — deviceKeyRoot is where the device's SSH host key lives for a sidecar state directory. · resolveTailscaleSSHShell, deviceKeyRoot, getTailscaleSSHHostKeys, getTailscaleSSHHostKeyPublicStrings, activeTailscaleSSHStats, tailscaleSSHServer, newTailscaleSSHServer, policyEvalResult, evalSSHPolicy, sshPrincipalsMatch +7
- `traffic.go` — Counts the app Tailscale node's tunnel, SOCKS proxy and Tailscale SSH bytes for Covey's traffic card. · trafficSampler, peerDelta, recordTraffic
- tests: `main_test.go`, `proxy_stats_test.go`, `ssh_server_test.go`

### `spikes/tsnet/overlay/`

Package featureknob provides a facility to control whether features can run based on either an envknob or running OS / distro.

- `featureknob_android.go` — CanRunTailscaleSSH reports whether serving a Tailscale SSH server is supported for the current os/distro. · CanRunTailscaleSSH, CanUseExitNode

### `spikes/wireguard/`

- `gateway_vpn.go` — Forwards one Android app's VPN traffic through Covey's process rules and protected sockets. · androidGatewayVPN, vpnControl, vpnTun, vpnProtect, vpnStats, vpnDestination, forwardVPN, bridgeVPN
- `main.go` — App-only userspace WireGuard (wireguard-go + netstack) & kernel (rooted wg) coordinator sidecar. · b64ToHex, resolveEndpoint, buildUAPI, wgBroker, startUserspaceNode, run
- tests: `gateway_vpn_test.go`, `main_test.go`

### `test/integration/`

- tests: `media_stream_test.go`, `relay_offer_test.go`, `remote_files_test.go`

_1283 files indexed, 104 without a descriptive header._
