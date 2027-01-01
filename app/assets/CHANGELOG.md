# Covey changelog

Each release has a `## X.Y.Z` heading followed by `- ` items. The app shows
these notes after an update and when a newer release is offered.

## 0.3.35

- **CPU button for each chat.** Beside Attended and Loop: **Default** shares the CPU like everything else, **Least** uses the full CPU while it is free and otherwise only what is left. It counts at once for the agent and all it started, and detached jobs keep it while Covey is offline. In the terminal: `/cpu`.
- **Covey feedback is on Home now**, for every Covey, and no longer in Agents or Settings.

## 0.3.34

- **The project list stays still under your pointer.** Opening a chat no longer moves its project to the top, and while you point at the list the rows keep their place, so **+** always starts a chat in the project you see. New activity moves a project up once you leave the list.
- **Qwen Code sign-in in Covey.** Add profile and Sign in again now also work for Qwen Code: open the page, allow the sign-in, done. An agent that is turned on but not installed is named instead of silently missing.
- **Covey feedback for everyone.** Settings → Diagnostics → Covey feedback lists problems and ideas and has a + to write one, also without Developer tools or Agents. `covey feedback` does the same in a terminal.
- **The Linux window starts on Ubuntu 22.04 again.** 0.3.33 and earlier builds needed a newer GLib there.
- **Repositories:** Covey's own packages are found again when a release has none of its own, a GitHub project page works as an address, and the message says what went wrong (no package list there, offline, GitHub's limit) with a button to read again.
- **Missing credentials:** when an agent needs a credential the Agent Hub does not have, the chat shows **Add** with the name filled in; the agent goes on once you saved it and never sees the value in the chat.
- **`covey operator open`** opens the page in your Linux desktop's browser itself, and the agent is told if that did not work.
- **Move a chat to another project.** A chat's menu, in the chat and in the list, has Move to project…: it goes on in the folder you pick with its history, requests and saved answers, and the agent is told. No files move. A Quick Chat can become a project chat this way.
- What's new shows bold text and code as such instead of the ** and ` marks.

## 0.3.33

- **Phones updated from 0.3.25 or older get their add-ons again.** One that Android does not have, the tray icon, kept all the others from being downloaded.

## 0.3.32

- **Only what is installed shows.** A paired device's permissions, invitations, groups, Networks, Settings, Home, device pages, Files menus and the permission setup no longer offer things of add-ons you did not install. On Android that also goes for the share sheet, Accessibility and the notification categories. The page of a paired device names the add-ons that device does not have instead of offering buttons that fail.
- **Remote terminal off means off:** without that add-on Android runs no Tailscale SSH or OpenSSH server. Your choices come back with the add-on. Developer mode ends with Developer tools.
- **Local ADB** needs Terminal to be set up first and says so, with a button that does it. `adb devices` no longer brings up Covey's pairing code and Android's own prompt at the same time: if the phone already listens on port 5555, only Android asks, and Covey waits for that tap. The status follows along by itself.
- An add-on installed or removed elsewhere, such as with `covey install` in a terminal, shows up in the open app at once.
- A new device starts with the **Personal** workspace only. Workspaces your chats are in stay.
- **New chat never guesses the folder.** Choose a project from the list with its full path, find another folder, make a new project or take Quick Chat. The button says where the chat starts, such as **Start in covey**. If a project is open in the sidebar, it is filled in.
- **Restart Covey and covey-agent.** Settings → Service & app adds options to restart `covey-agent`, restart the Covey window/app, or (on Linux) restart both; Connections → Agent also exposes **Restart agent** on Linux, and `covey agent-service restart|start|stop` works from the CLI.

## 0.3.31

- **PIN prompts chime reliably.** When an agent asks for your Agent Hub PIN, Covey no longer silences the chime or clears the notification when the turn ends, still alerts when the window has gone idle, and no longer drops overlapping chimes.
- **Answers panel only while busy.** Plain questions asked while the agent is idle or finished with other work are answered directly in chat; the Answers panel is reserved for questions asked while the agent is actively working on other pending tasks.
- **Markdown prompts render as Markdown.** Prompts containing Markdown (headings, **bold**, *italic*, lists, inline `code`, code blocks, quotes, or links) render formatted in chat bubbles, queued previews, and question prompts instead of showing raw symbols like `**`.

## 0.3.30

- **Each profile shows its own AI models.** New chat, Switch and the terminal list what the picked profile really offers, such as all models of a paid Codex plan instead of those of a free profile, and Antigravity and Qwen Code show theirs before the first chat. Covey asks the profile itself, which uses none of its limits, and starts with that profile's own default.
- Turning on an extra of Agents no longer downloads the Covey MCP's program as well.

## 0.3.29

- **Answers**: when you only ask something, the agent's full answer goes under your requests in the side panel (on a phone: the chip under the chat's title), and the chat gets the short version. Answers are shared by the project's chats, and you can mention one again with **Mention in chat** or @.
- **Agents start lighter**: only Covey's own MCP server is loaded when a chat starts. Your other MCP servers start when an agent uses one, which saves over a gigabyte of memory for each chat and many tokens. In a chat, **Context → MCP & tools** shows them all; switch on the ones the project always needs. The connectors of your Claude account are off there too until you switch them on. Agent configs from before are kept in the Agent Hub's rollback folder.
- **Covey MCP** is an add-on of its own: coding agents in VS Code, Cursor or a terminal can use your devices, browser and files through Covey, also without the Agents add-on. Its page has the entry to copy, and keys for agents that connect by address.
- Covey's instructions to agents are much shorter, and what a chat reads at its start no longer lists old jobs.
- **Plugin updates** stand first in Settings → Add-ons under **Updates**, with the old and new version and **Update all**. Settings says how many there are.
- **Plugin data**: export what a plugin saved to a file and import it here or on another device (the plugin's page → ⋮). Removing a plugin asks whether its data goes too; otherwise it is used again when you install it.
- A package installed from a file or a paired device is live at once instead of after up to a minute. Only that add-on's program restarts, and chats that work finish first.
- @ in a chat offers requests that were added since the panel was last open.

## 0.3.27

- **Add-ons**: a new Covey now only connects your devices (and has the terminal on Android). Turn on what you use in **Settings → Add-ons**: Files, Agents, Text Share, Monitoring, remote terminal and desktop, voice, backup and more. Each main add-on gets its own tab, and its extras (folder sync, vaults, agent CLIs…) live inside it. Devices that already have Covey keep everything they had.
- Turning an add-on off stops it at once for other devices, and keeps its data and permissions for later.
- **Servers follow your add-ons**: a new Server Agent starts with connections only. Turning on an add-on such as Agents or Files on a device also adds its part on your servers, and turning it off removes that part once no other device uses it. What it saved stays. A server that is offline catches up when it is back. **Settings → Add-ons** lists your servers and what each runs. Servers you already have keep everything.
- **Monitoring**: a new tab with the CPU, memory and GPU use of this device and of paired devices that allow it, without Agents.
- **Export and import agents** (Agents → ⋮): your agent profiles, seats, groups and, with your PIN, credentials in one file under a passphrase. Import it on another device or after a reinstall, or import straight from an old Covey's folder. Nothing that is already there is replaced. In a terminal: `covey hub export` and `covey hub import`.
- Agents can look at add-ons, repositories and presets through Covey's tools, but only you can install, remove, pair or approve.
- **Text Share** works without Files, and Agents can be used from a device that runs no agent itself. A new chat on a device without agents says where to choose one instead of showing an empty list.
- **Smaller Covey**: add-ons are no longer inside the app. Covey downloads each one when you turn it on, shows the progress, and deletes it when you turn it off. They can also come from a file or a paired device.
- **Repositories**: Settings → Add-ons is now a store. Add as many repositories as you like by address; everything they offer is listed, and Install downloads and installs it. Each repository is tied to the key it had when you added it.
- **Plugins**: anyone can write one, in any language, and offer it from any web server. It can add commands, a page, background work or a new way to connect devices. Plugins run with Covey's own rights, so add only repositories you trust.
- **Connections are add-ons**: only direct LAN connections are built in. Tailscale, WireGuard and Covey relay (with phone wake-ups) are installed when you want them. Devices that use them keep them.
- **Set up over SSH** can give the new device its add-ons, plugins and their settings: matched to this device, the same as here, or a preset you saved.
- **Covey without a window** (Linux): `covey-core self-install` sets up the small Covey, `covey install gui` adds the window, and `covey install files` or any other add-on works the same way.
- Android: Covey no longer closes by itself in rare cases right after an update or a very short transfer.
- **Tray icon** (Linux) is an add-on too: a new Covey puts nothing in the panel and nothing in the login items until you add it. The helper that reads Intel GPU use likewise comes only with Monitoring or Agents. The icon's add-on replaces the switch in Settings → Desktop, and computers that show the icon now keep it.
- **Import theme**: Settings → Appearance → Theme can read a small theme file.
- **Permissions & setup** asks for phone storage and the microphone only when something you turned on uses them.
- Switching to or from the Circuit theme no longer causes a drawing error for a moment.
- Signing in to an agent that finishes at once no longer sometimes reports that no sign-in was stored.

## 0.3.25

- The **Requests** panel shows every item's number (agents name them as "#33"), and a finished request that an agent opens again comes back at the top of its section, marked **Reopened**. When the list could not be read, the panel tries again by itself.
- Your answers and Covey's automatic ones can no longer be mixed up: agents see who answered, when and from where. Your answer replaces an automatic one, and an automatic answer still waiting to be sent is dropped once you have answered.
- The guard against dangerous deletes follows variables that the same command sets, so a clean-up like `J=/path/to/job; rm -f $J/*.test` is no longer refused. When it cannot tell what a variable is, it says so, and a refusal by Covey no longer reads as if you had declined.
- Connecting to a phone over ADB now waits while the phone asks **Allow debugging**, sends a notification to that phone, and tells the agent it is waiting instead of reporting a failure.
- In a narrow list, a folder with working chats no longer pushes its buttons out of the tile or hides the folder's name: the count shows as a number and **Secrets & env files** is in the `⋮` menu.
- When choosing a folder for a new chat, **Enter** and **Use** wait for the folder you typed or tapped last. A fast Enter could pick the result of an earlier search, so the chat started in another project.

## 0.3.24

- Agents can work with another agent in a **background chat** (for example Claude asking Codex for a review). Such chats stay out of your chat list: a button in the chat's top bar shows how many there are and whether one works or waits for you, and lists them to open, **Keep as normal chat** or **Delete**. They never get wider permissions than the chat that started them, their questions come to you with that chat's name, and unused ones go after 7 days.
- **Stop** now ends only the agent's reply. Its helpers and background shells keep working; each has its own stop button, and **Stop everything…** (in the chat's `⋮` menu and on the retry banner) names what it ends before you confirm.
- When a request to the AI service is stuck, the banner says so in plain words ("No answer from the service" instead of "No connection" when your connection is fine), shows how many helpers still work, and **Retry now** sends the request again without stopping them.
- After **Stop everything**, sending `continue` tells the agent which helpers were stopped, so it can start them again.
- Closing an agent's question with **Dismiss** no longer counts as an answer: the agent is told that you did not decide, together with what you wrote instead, and the chat shows "closed without an answer".
- Each chat tile's vertical-dot menu (`⋮`) now includes **Open in terminal** (opens the chat's folder in your default `tmux` terminal on Linux, or in Covey's default Termux terminal on Android) and **Open in Files** (opens the chat's folder directly in Covey Files, including dotted folder names and paired-device folders).
- Once credentials are unlocked for a chat, they stay open until explicit Lock, chat deletion, or Covey agent restart (surviving stops, idle sleeps, model/sign-in switches, and handoffs).
- Answering one blocked request in the Requests panel or notification no longer touches other blocked requests, and late answers arriving after an agent already moved a request to `in_progress` keep it `in_progress`.
- `covey secret get/lease --wait` now prints an immediate stderr status line when waiting for the PIN; `credential_check`, `session_start`, and `session_status` report unlock scope/lifetime (`until_agent_restart` or UTC expiry) and structured wait outcomes; and timed-out PIN prompts stay open in Covey and automatically wake an idle chat once unlocked.
- `session_start` now recognizes empty project folders (claiming the lock when a task is given or guiding `project_lock action=claim`), and `session_status`/`requests` automatically claim the free lock once a manifest or `.git` appears (without reclaiming after an explicit release).

## 0.3.23

- **Covey feedback** now marks fixed bugs and requests as **Done** directly on each tile (with resolution notes when expanded), lets you toggle done/reopen or delete items (with confirmation), and supports mentioning `feedback #N` from feedback tiles or via `@` in chats so agents in the Covey project automatically receive the full report and mark it done when fixed.
- Browser host discovery and signed-in profile copying on Linux now support **Brave Origin** (`brave-origin` / `~/.config/BraveSoftware/Brave-Origin`) in place of Firefox.

## 0.3.22

- One **Needs you** button stays visible while you scroll through Projects or the desktop chat list. Tap it to open a chat with a question or blocked request.
- Answering a **Needs you** question in the main chat (through a question card or a direct reply when the chat is waiting on one item) clears **Needs you** in the Requests panel, including after a Quick Chat handoff.
- Clicking a credential name or secret path in chat opens Agent Hub → Credentials and prompts for your PIN when locked; clicking a local file link (such as a photo, video, audio or PDF) opens it in its relevant viewer or player instead of Files.
- Before Covey restarts for an update, a pausable countdown dialog with a timeout slider lets you save work, pause or defer the restart, or restart right away.
- Opening or clicking a chat keeps the composer mounted across live status and Requests panel updates so the focused composer keeps focus while typing and shows a blinking cursor on laptop and Android.
- Answering an `ask_user` question after the agent's turn has ended keeps the question open and automatically delivers your answer as a new message so the idle or sleeping chat resumes.

## 0.3.21

- Clicking an already open chat returns focus to its message box while keeping its draft.

## 0.3.20

- Quick Chats now recreate their temporary `/tmp/chat-id-…` folder automatically after a reboot or `/tmp` cleanup when waking, resuming, or handing off, keep a shared temp folder while sibling handoff chats still use it, and chats whose real project folder was removed now report that the folder does not exist instead of `fork/exec /usr/bin/systemd-run: no such file or directory`.
- **Device use in the message box** now stays off after reopening Covey. Chat Focus mode, the Requests panel, Antigravity limit visibility, the wide Agents layout, and Linux external terminal settings also save where supported.
- **Agents → Covey feedback** shows bugs and suggestions logged by agents working in any project. With Developer Mode enabled, agents can file a report using the `covey_feedback` MCP tool.
- Chats and their project folders show **Needs you** with a short pulse while an answer, approval, or other owner action is pending.
- Opening a chat puts the cursor in the message box on desktop and mobile. A sleeping agent starts warming up once you type.
- Covey pauses UI motion when it loses focus. A translucent Linux window turns opaque until focus returns.

## 0.3.19

- **Delete seat**: the ⋮ menu of a seat now deletes just that seat on every device, also a signed-out one, while the profile's other seats stay. A signed-out seat held by the Hub can be signed in again from the same menu. Every device and the Covey server need this version; until then a deleted seat waits.
- Unattended chats no longer wait on "needs you" requests: Covey answers each one at once with the recommended option and tells the agent to go on. It alerts you when a question comes back, a fourth one about the same request is asked, or the answer cannot be delivered.
- Covey never says yes for you to using a real device, installing, releasing, deploying or pushing, neither unattended nor after a timeout. The agent goes on with Waydroid, an emulator or the web, and a request stays open for your own answer.
- Reading usage limits takes far less CPU: a Claude or Codex chat that already runs on the profile is asked first, and the separate reads for Claude and for named Antigravity accounts no longer start your MCP servers.

## 0.3.18

- Agent Hub docs (`AGENTS.md`, `memories/*.md`, `guides/*.md`), the shared MCP server registry, and the zero-knowledge encrypted credential store now auto-sync to your configured Covey Server (such as `dubai`), verified by XXH64, so your other devices keep access to credentials and Hub files even when one device is offline. Your PIN and recovery key never leave your devices.
- Added **Settings → Sync → Covey server sync** so you can choose which categories auto-sync to your Covey server (Agent Hub docs, MCP servers, Encrypted secrets, Unmetered Wi-Fi) and trigger an immediate sync.
- Projects now have a direct **Secrets & env** key icon on project tiles, folder headers, and chat menus so you can view project `.env`/signing files (keys-only by default with an on-demand Reveal toggle) and inspect, reveal, copy, or add project credentials from the encrypted store without navigating into Agent Hub first.
- Marking an item `blocked` (Needs you) in the Requests panel now immediately alerts and notifies you with the agent's question and tappable answer buttons (and is no longer overwritten when the turn finishes); answering from the notification updates the request and sends your reply straight to the chat.

## 0.3.17

- Unmetered Wi-Fi now lives in **Networks → Links** (with a live Unmetered/Metered status pill and chips to add or remove Wi-Fi names), syncs across linked devices through the Seat Hub, and powers Covey MCP `session_start` (`network`) and `covey metered` so agents no longer rely on hardcoded SSID lists.
- Antigravity (`agy`) chats' private keyring now forwards non-Antigravity Secret Service lookups, writes, and deletes (such as `gh` CLI tokens) to the desktop keyring while keeping each Antigravity sign-in isolated, so `gh` and `git push` work seamlessly inside `agy` chats.
- Steered Antigravity (`agy`) chats no longer drop to `idle` on the project and chat list tiles while still working: `endText` now clears the stale text state across tool calls, the steered idle timeout is raised to 45 s, and continued streaming on an open steered turn automatically restores `working` status and live activity.

## 0.3.16

- Agent handoff notes (manual switch, failover, quota return and fallback return) now share one builder that gives the previous chat's ID for `chat_summary`, labels the previous sign-in clearly as an account name, and lists the project's detached jobs folder along with any running or unfinished jobs.
- Covey MCP `session_start` now lists the project's detached jobs (`~/.local/state/agent-jobs/<project>/`) with each job's state (`running`, `finished`, `failed`, or `interrupted`), warns when `MEMORIES.md` exceeds its 4 KiB budget, exposes the previous chat ID (`from`) on handed-off chats, and falls back to `CoveyChatID` when recovering a stale lock's last turns.
- Handoffs now carry the operating device (phone or laptop) to the replacement chat so `browser`, `ask_user`, and `covey operator` keep targeting the right device; manual `/compact` now refreshes the agent's open-requests list; `chat_summary` strips all Covey handoff/failover/plan/loop/lost-work wrappers; and `memory_add` avoids duplicate facts and warns when `MEMORIES.md` exceeds its budget.

## 0.3.15

- Choosing an answer to an agent's question no longer sends it at once: the choice is marked, the automatic answer stops, and Answer sends it. The countdown itself has a visible Stop.
- Continue when the limit refreshes: a new switch in Switch or manage sign-ins, also offered on the limit error, keeps a chat on its one profile and goes on with the work by itself once its 5-hour and weekly limits have room. The waiting countdown now also shows when Loop is off.
- When an agent changes its model by itself, such as Claude moving from Opus 5.6 to 4.8 after a safety check, the model button turns amber, the picker marks the model that is really answering and says why, and picking your model again switches back. Before, the picker still showed the old one and choosing it did nothing. A switch for one turn no longer replaces the model you chose in Codex.
- A request that needs you can be answered where it stands: it shows the agent's question in full with answers to tap and a box for your own. The answer goes to the chat's agent.
- Credential PIN prompts now reach every device subscribed to a chat and accept the PIN there without requiring an Agent Hub permission.

## 0.3.14

- A question from an agent shows in full, in the chat, in its notification and once answered, instead of only its short label.
- Attended questions show a live countdown to the automatic answer. Typing, picking an option or tapping the timer stops it, and the question then waits for you. `covey agents` shows it too.
- Requests: everything you asked for in a project, with its status (pending, in progress, needs you, done), beside the chat on wide windows and as a sheet on phones. Agents keep it current through the Covey MCP, and it carries over to new chats and handoffs. Tick, reopen or drop a request, or mention it in a message (also with @) to have it looked at again.
- Auto-compact size: tap the usage rings in a chat, then Auto-compact, to set at what context size it is summarized, for that chat or for every chat on its profile. The profile's options have it too.
- Covey checks for a new release again when you come back to it after some hours, not only when it starts.
- Opening a folder in a paired device's terminal waits until the shell is there, so Files shows it at once.

## 0.3.13

- The pencil beside the workspace chips in Projects lists every workspace and what it holds. Add another workspace home such as `~/@Teresol` beside `~/@Projects`, delete empty workspaces and subworkspaces, or remove a home from Covey with its files kept.
- New chats in a workspace folder belong to that workspace, including added homes.
- Taking over a seat whose chat is idle on another device is no longer refused at random while that chat's agent is closing.
- Agent Hub `hub_write` caps shared `AGENTS.md` at 8 KiB and `session_start` reports size budgets/warnings for shared (6 KiB), project (12 KiB) and combined (24 KiB) rules files.
- Codex chats respect already-seen `tui.model_availability_nux` banners, stop repeating startup notices/warnings across turns, and raise Codex's default 32 KiB `project_doc_max_bytes` floor to 64 KiB so shared global + project `AGENTS.md` instructions are not truncated.
- Projects shows one unified Quick Chat card combining local and paired-device quick chats, with each remote quick chat labelled by its device.

## 0.3.12

- CLI tips, offers, warnings and alerts from Claude Code, Codex, Antigravity and Qwen Code show in the chat timeline (app and terminal `covey agents`) with clickable links.
- Quick Chat sits at the top of the Projects tab again instead of the Agents tab.
- The `covey agents` terminal UI lets you pick location (Quick chat, folder browser, folder search or direct path), device, agent, sign-in, model, effort, permissions and questions before starting a chat, switch paired devices, view Accounts & limits, open clickable OSC-8 / chat links, and manage MCP servers, instructions and running processes.
- Completion alerts default to the device that started the chat and stay local while Covey is actively in use. The shared notification chime is 12 dB softer and respects device volume and mute settings.
- Live and Send share the same high-contrast button. Stop keeps its red fill with a legible icon.
- The composer keeps showing progress until a message is sent. End Live mode is in the Live panel.

## 0.3.11

- The chat composer shows the quota for its model. Neon uses Gemini’s weekly window.
- Send has a white circle with a black arrow in dark mode and a black circle with a white arrow in light mode.
- Agents opens New chat in the same split layout as Projects on wide screens, with recent chats in the sidebar.
- Agents and owned-seat limits work when Android has no LAN. Remote chats show a route after they connect.
- An idle chat can give up its seat without restarting Covey. The Seat Hub can wake a sleeping phone over the relay to read a due 5-hour window.
- Pick a paired device for a new chat or project, then unlock credentials for that chat. Agent Hub Manage access also lets a paired device unlock the whole store for a limited time.
- Spill Wings keeps its lighting without lines across keycaps. Export the selected skin as JSON from the skin picker.
- Copy a selection between file manager panes or drag selected items onto a destination folder. Copies show the current item and bytes transferred.
- Earlier project chats stay open when selected. If a chat has already been removed, Covey clears its stale row and returns to the group.
- Refresh chats from the group header or the open chat menu. Remove one chat from its row menu, or remove the chats in a folder after reviewing the count.

## 0.3.10

- Open chats (app and terminal `covey agents`) follow sign-in handoffs automatically, including when an agent hits its usage limit.
- Projects share alert subscriptions and interaction mode across their chats. Project permissions are saved for each agent type and shown when starting a chat.
- Enter a requested credential PIN from an authorized paired device, including when the credential is stored on another paired device.
- Home → Quick terminals → Workspace shows running detached Termux background processes and active tmux workspaces on Android.

## 0.3.9

- **See what a chat is running**. Projects and Agents → Quick chats show background process counts. Tap the count inside a chat to see shells, headless browsers, browser windows and other jobs with CPU and memory use. Stop a job from the same list. Ended processes waiting for their parent to collect them appear there too.
- **Start in the folder you tapped**. The + on a Projects tile opens a new chat with that tile's folder selected.

- **Agents' browser draws on the GPU**: Covey's headless browser drew pages on the CPU, so a page an agent left open (an app preview that animates) could take most of the processor for hours. It now uses the laptop's graphics chip, as a normal browser window does: an animated test page went from about six cores to about half of one. Covey also closes a headless browser after 20 minutes without agent use; the next browser action starts it again with its sign-ins.
- **Questions always reach you**: a chat still showing under the New chat screen or a dialog counted as "being watched", so its question got no notification and no chime (Covey then picked the recommended answer after two minutes). A chat counts as watched only while its screen is in front, and a question or approval in the chat you are looking at now chimes once.
- **Covey's agent no longer uses a full core while a chat works**: a loop that keeps the device reachable woke itself again on every check while any chat was working, so covey-core sat at 100% CPU for as long as an agent worked.
- **No stray connections on networks that filter the relay**: on Jazz mobile data the relay's plain port-80 connection is redirected to the carrier's block page. Covey followed that redirect and kept every refused connection open (32 after a network change). It now refuses the redirect, closes the connection and tries the encrypted relay address next.

## 0.3.8

- **Phones with Root or Shizuku stay reachable over the relay**: Covey now gives itself Android's unrestricted battery use, as the Allow button does. Without it, a phone woken over the relay lost its network again seconds later and other devices saw it as unreachable. On phones without either, tap Allow under Networks → Agent service.
- **Quick chats keep their list on wide screens**: a Quick chat opened from the Agents tab on a laptop shows every Quick chat on the left, with New, like a project's chats; a tap switches chats in place. Phones keep the full-screen chat.
- **Project tiles show background work**: a project whose agent is between steps while its background commands or subagents run shows "Background" in the working colour and stays with the active projects, instead of looking idle.
- **Automatic retries after a service error really happen**: when the agent's process ended after an error such as "API Error: 424", Covey said it would send "continue" but never did, so the chat sat still until you typed. The retry now resumes the agent, survives a Covey restart, and tells you if it cannot be sent.

## 0.3.7

- **No more beeps while an agent is still working in the background**: when an agent ended a step but its background tasks or subagents kept running, Covey said "Finished" and chimed every few minutes. Now it stays quiet until that work is done, and chimes once if the agent does not go on by itself. Failures still alert at once.

## 0.3.6

- **Covey chats in the terminal**: `covey agents` now opens a Covey chat on Covey's own chat screen instead of handing the terminal to the agent's CLI, so attended and unattended, YOLO, loop, failover, queued messages and the stuck mark work there as in the app. It shows replies as text, steps as one line you can expand, questions with numbered answers, the working line and the model, and fits a phone's 40-column Termux with taps and swipes. A saved session continues as a Covey chat; the agent's own CLI is in the Tab menu.

## 0.3.5

- **Covey notices when an agent is stuck**: when the same tool fails with the same error three times, the chat shows "Same error 3 times" with the error and a Stronger model button. A success, a new model or effort, or your next message clears it. Agents → ⋮ → Agent settings → Repeated failures sets the threshold, can also tell the agent, and compares how often each model got stuck.
- **Agents in a terminal are told when they repeat a failure**: Covey adds a hook to Claude Code's settings, so Claude Code in a terminal gets the same check; from the third identical failure on, each further attempt tells it to stop retrying the same way and find the cause or ask you. Through the covey MCP, `session_status` shows when a chat is stuck and `stuck_report` lists which models got stuck. `covey stuck off` stops adding the hook.
- **`ssh NAME` to a laptop or server on Tailscale no longer warns of a changed host key**: when a paired Linux device's name resolves through Tailscale, ssh reaches that machine's own SSH server, whose key differs from Covey's. Covey now keeps that route's key separately instead of checking it against Covey's own.

## 0.3.4

- **Reading earlier messages holds still while the agent runs commands**: the running-command panel and the working line's second line no longer push the chat up and down while you read above the newest output.
- **Another device's chats load about four times lighter**: chat lists no longer carry every chat's slash commands (0.5 MB of the laptop's 0.6 MB list), and an open chat gets them only when they change. Lists and Quick chats now update over the relay too.
- **A dropped link says so**: when a link to another device drops mid-request (a network change, or the relay giving way to a direct route), the chat says so and asks again, instead of saying this device's Covey agent is not running.

## 0.3.3

- **The terminal agents list stays usable with hundreds of chats**: `covey agents` and `covey ai` in a terminal open a full-screen list. Chats are grouped by folder (this folder open, the others folded with their count and last use); chats that are working, waiting for you or running in another terminal sit on top under Active; typing searches titles, agents and folders. Arrow keys, Enter, Tab (menu: new chat in a folder, stop a chat, attended or unattended) and Esc work on any keyboard, and on a phone you can tap a row or a key in the help line and swipe to scroll. Rows fit 40 columns and keep the folder's last name visible.

## 0.3.2

- **"More seats later" per profile**: in a profile's options (the sliders button on its card), turn it off when the profile's plan allows no more sign-ins, and its "+ Seat" button goes away.
- **YOLO never asks**: in YOLO, Claude Code, Codex, Qwen and Antigravity no longer stop to ask you to approve a command, even when you are attended. Claude Code still sends some commands for approval under its own YOLO (ones it cannot read for sure); Covey now approves those at once. Covey still refuses commands that would remove /, your home folder or a top-level system folder.
- **Tool updates moved to the Agents tab, this device only**: the CLI update line and its red alerts left the Projects tab. The Agents tab has one Tool updates row for the device you hold; the POCO no longer shows the ProBook's or the Vivo's updates, and opening the tab no longer asks other devices about theirs.
- **Your own chats load their history by themselves**: a chat on this device no longer shows "Show earlier messages". It opens with a few pages of history and loads older messages as you scroll up. Chats read from another device still load in small pages to save data.
- **Loop chats resume only after a restart**: since 0.3.1, a chat whose loop you had just turned on, or that was moving to another sign-in, could get an extra "continue" about 15 seconds after Covey's agent started. Only chats that were looping when the agent stopped resume now.
- **No lost chat messages after a failed disk write**: if writing a chat's history failed (a full disk, for example), the missed messages were never written later. The next save now writes the whole history again.
- **Text typed while a message is sending is kept**: sending cleared the message box when the agent answered, wiping anything you had typed meanwhile. Only the sent text is removed now.
- **Failed copies from a paired device stop retrying every few minutes**: Covey forgets that device for the update and, on unmetered Wi-Fi, downloads it instead.
- **Error messages in plain words**: errors no longer show internal text such as "PlatformException(…)" or "Bad state:" across Files, Vaults, Public shares, Settings, Devices and more.
- **No loading flash**: full-screen loading rings appear only when loading takes longer than about 300 ms.
- **The debug log no longer repeats old tool update lines** (and old alerts as new red lines) each time the app starts.
- **Updates on the laptop apply even when Covey's agent was stopped**: the restart after an update waited forever when the agent was not running.

## 0.3.1

- **Updates never cut off an agent's background work**: installing an update restarts Covey's agent only when no chat is working and no agent runs background shells or subagents, however long that takes. Before, it gave up waiting after 2 hours, and an all-night loop chat lost its running tests. While it waits, the restart log names the chats it waits for.
- **Loop chats keep going after Covey restarts**: when Covey's agent stops (an update, a restart or a reboot), a looping chat no longer starts a turn that dies with it. When the agent starts again the loop resumes by itself, and the agent is told which background work stopped. Messages sent while the agent is stopping are refused with a note to send them again.

## 0.3.0

- **No more surprise CLI downloads on metered data**: Antigravity ignored its "don't update" variable and downloaded about 300 MB of updates on its own while Covey read its limits (on the POCO and the laptop). Covey now keeps Antigravity's update-check stamp fresh, so it never looks for updates by itself; Covey's own updates still wait for unmetered Wi-Fi.
- **CLIs that update themselves are caught**: every 3 minutes Covey checks whether a CLI's program changed without Covey updating it. It is listed under Activity in the Tool updates sheet and, on metered data, shown in red on the Projects tab. The same lines go to the debug log when it is on.
- **Held updates no longer look like downloads**: the updates line says "Waiting for unmetered Wi-Fi · 1 update" with a clock icon, not a blue download arrow.
- **Covey waits while you type an answer**: an agent's question is not answered for you after 2 minutes while you are still writing in the chat; it waits until you stop typing for 2 minutes.
- **No "did not answer" flash on the Agents tab**: a Hub that is slow to connect when the app opens is retried quietly; the note appears only if it stays unreachable. Paired devices on the Projects tab keep their chats through a brief failure and are retried, instead of disappearing until a refresh. New chat retries the Hub once before saying it did not answer.
- **The keyboard's gear key opens keyboard settings**: in the Terminal it opened the Terminal sheet, with keyboard settings at the bottom. The Terminal sheet now lists Covey keyboard settings first, and the mappings call it "Terminal Settings (Termux)" when that is what opens.
- **Notices that vanished too soon or stayed too long**: a failed "Open port" now explains itself inside the firewall card; the SSH name conflict warning is a short notice instead of a banner with Dismiss; backup and restore notices close after 4 seconds.

## 0.2.77

- **Keyboard skins**: import a whole keyboard look as one JSON file, with no app update. A skin can set the key, border, label and background colors, the border width and corner radius, an animated light (on the borders and glowing inside the keys), and a keycap texture. Import it from Keyboard decoration → Skin (paste or a file), or drop it into the skin folder (`~/.covey/keyboard-skins/` in Covey's Terminal on Android, `~/.local/share/covey/keyboard-skins/` on Linux). Spill wings, Spider web and Aurora ripple come built in.
- **Copy guide for an AI agent**: copies the skin format with instructions, so any AI agent can write a skin from a description or a video.
- **Wing flap goes up and comes down**: as on the reference keyboard, the upper rows light, then the lower rows, starting at the middle and reaching the sides half a beat later. The triangle of light on each key is gone.

## 0.2.76

- **Wing flap like a real backlit keyboard**: the light now leaves Space and sweeps up and out to both sides about once a second, as on the owner's reference keyboard. The far corners light last, and keys stay softly lit between beats. Each key glows from its front edge, with a beam of light rising into the clear cap.
- **Spill key texture**: clear keycaps with liquid waving across their tops and drips running down their fronts. The drips carry the key's light.

## 0.2.75

- **One list of keyboard effects**: Keyboard decoration now has a single Effect list (Steady glow, Rainbow wave, Breathing, Shine and every pattern) with one direction and one light color, instead of switches plus a separate pattern list. RGB key borders and Rainbow wave were the same effect and are now one. Settings that combined several effects keep the main one.
- **Wing flap**: two mirrored wings of light flap out from the middle keys, at the animation speed.
- **Theme color by default**: effects use the theme's color unless you pick one; the old cyan default is gone.

## 0.2.74

- **Seats have owners, not loans**: the Agents tab offers Own here on a seat whose owner is not using it, and the old borrow, return, take back and force-stop actions are gone.
- **A seat a chat uses stays put**: a seat in an open chat's sign-ins (the one it runs on and its Sign-ins rotation) never moves to another device, even while that device is offline. It shows as "in a chat on <device>", and New chat does not offer it.

## 0.2.73

- **Antigravity seats lent from the Hub can be borrowed everywhere again**: a Server Agent Hub stopped listing an Antigravity seat while another device held it (its keyring is kept as an encrypted copy then), so the phone saw none of the laptop's Antigravity profiles. The Hub now lists and lends them like Claude Code and Codex seats.
- **Delete a profile everywhere**: Profile options → Delete profile everywhere signs the profile out and removes all its seats from this device, the Hub and every other device. Devices that are offline remove it the next time they reach the Hub, and an old copy can never bring it back. Signing in again adds it as a new profile.
- **Add profile on the Agents tab**: an Add profile button under the profiles signs a new Claude Code, Codex or Antigravity profile in.
- **No more "Not signed in" placeholders**: an agent with nothing signed in on a device no longer shows an empty profile card or New chat target; use Add profile instead. The Agents section line no longer overflows at 360 dp.
- **12 new keyboard light patterns**: Rainbow wave, Color wave, Spread, Ambient ripple, Reactive, Ripple, Waterfall, Spectrum cycle, Spiral, Radar, Starlight and Marquee join RGB, Breathing and Shine under Keyboard decoration → Pattern, with their own direction and the shared animation speed.
- **Spider web and broken glass keycaps**: Keyboard decoration → Key texture draws one web or one set of cracks across the whole keyboard, lit by the light color.
- **Text boxes follow the keyboard only while it is on screen**: the agent chat composer and text boxes light up with the Covey keyboard while it is open and otherwise keep the static color or their own border.
- **Clearer keyboard settings**: Covey keyboard settings are grouped into Look, Layout & sizing, Touch feedback and Voice typing, key mappings and reset moved under Advanced, and reset asks first.

## 0.2.72

- **Agents tab profile groups & desktop grid**: Agents now shows Profile Groups (`Paid Profiles`, `Free Profiles`, and custom groups) with filtering, section headers, `+ Add`, and Move to group; on laptops/wide screens, Agent Hub and Seat Hub sit side-by-side and account cards flow in a responsive 2–3 column grid instead of full-width stretched rows.
- **Unified Network Gateway background wakeups & longer activity wake holds**: if a sleeping phone (such as POCO) dozes while you browse its files or play a buffered video, the gateway wakes it in the background via relay push, retries transparently, and upgrades back to direct LAN; active File Manager (10 min), media streaming (15 min), Terminal/SSH (15 min), and Agent chats (15 min) keep the peer awake longer while passive checks still yield promptly.
- **Explicit profile, model, effort, and permission names everywhere**: removed the word `"Default"` from New Chat, New Project, and Switch/manage sign-ins, and automatically pre-select your last used profile, model, effort, and permission level.
- **`+ Seat` available for Claude and all sign-in profiles**: unlocked `+ Seat` on Claude (including external `ch` sign-ins) and other profiles, sanitizing seat names cleanly.

## 0.2.71

- **Direct seat ownership across all four providers** (Claude Code, Codex, Qwen, Antigravity): devices own seats locally without borrowing/lending; any idle or offline device's seat can be claimed from the Hub's encrypted recovery backup, and returning devices automatically retire stale copies.
- **Event-driven token sync**: owned seats sync updated access and refresh tokens to the Hub only when credential files actually change (via inotify) instead of polling every 5 seconds.
- **Hub-coordinated profiles, limits, and 5-hour warm-ups**: seats of an account share one Hub-wide profile across all linked devices; the Hub chooses one online owning device for limit refreshes (falling back to last reported limits and token expiry when offline) and dispatches a single 5-hour warm-up ping per profile.
- **Cleaner Projects & Agents UI and Markdown selection**: inline code in chat messages now shows text selection highlights cleanly; Lent/Borrowed filters and Borrowed Profiles are removed from Agents and pickers; Projects now uses a single New project button and compact overflow menu.

## 0.2.70

- An idle seat can move to the device that needs it. The Hub keeps an encrypted recovery copy, and a device that goes offline keeps its assignment until it can safely release it.
- Agents shows the newest limits reading across a profile's seats. Refresh asks the current holder when a seat is in use. The five-hour warm-up starts once per profile window.
- Quick chats open and return to Agents. New chat lists the local copy of a seat you already hold.
- On mobile, scroll up in a chat running on another device to load a batch of earlier messages. The chat keeps your place while the batch arrives.
- Relay pairing keeps approvals that arrive while the relay is receiving an older policy.
- Borrowing, returning, and moving seats over Tailscale no longer time out waiting on LAN discovery or a short handshake limit, and Server Agents learn each paired device's Tailscale address automatically.

## 0.2.69

- Covey keeps your full first message in the chat if the selected sign-in or agent fails to start. You can copy it and try again.

## 0.2.68

- **Antigravity and new seats hand over cleanly to the Hub.** Antigravity keyrings with extra local items (such as Chromium Safe Storage) now strip down to the sign-in item when handed over, stale desktop keyring duplicates are cleared when no desktop Antigravity process is running, and every newly signed-in seat moves to the Hub immediately so the Hub owns it and the signing device borrows it.
- **Agents Hub stays clean.** Empty local signed-out defaults are hidden when the Hub already holds seats for that agent, and signing in from the Agents tab always creates a named Hub seat.
- **Cleaner Android agent recovery after APK updates.** Covey now stops orphaned main agents running under its own app UID automatically without needing Root or a reboot.

## 0.2.67

- **One Agents Hub, no device pickers.** The Projects tab, New chat and New project no longer ask which device to use: a new chat starts on this device with any seat. The Agents tab is the Hub: it lists the Hub's seats with their last-read limits and how old they are, and every free seat has a "Use here" button that borrows it (Claude, Codex, Antigravity and Qwen); a borrowed seat has "Return". New chat lists the Hub's seats too and borrows the one you pick.
- **The Hub is custody only.** A Server Agent such as dubai never runs an agent program or calls a provider, so providers never see its foreign address. It stores and lends the tokens; the device that works with a seat refreshes it, reads its limits and sends both back. Limits of a seat nobody has used show as not read yet.
- **No false "cannot be reached".** The Agents tab keeps the Hub's last answer on screen, shows one calm line when the Hub does not answer and asks again by itself.

## 0.2.66

- **Projects stay where you worked.** A project you worked in recently stays near the top after its chats finish, newest first, instead of falling back to its old place.
- **New chats start on the last model and effort.** Each agent (and each account of it) opens with the model and effort you used last; change it only when you want something else.

## 0.2.65

- **Seat Hub.** One device owns and lends your agent seats: a Server Agent such as dubai, or any device you choose. The Agents tab shows the Hub's accounts and seats, with a Hub card (Hub, backup, and one tap to use a paired Server Agent); the device strip is gone. Other devices only borrow: a seat they sign in with "+ Seat" goes to the Hub, a borrowed seat goes back when it has been idle for 3 minutes, and a refreshed token reaches the Hub within seconds. A seat goes back at once when its access token has more than 15 minutes and its refresh token more than a day left, otherwise after an hour idle.
- **Backup for the Hub.** Pick a device that takes over lending when the Hub is down; the Hub keeps it supplied with copies of the seats and the backup installs them only while the Hub does not answer.
- **Signed-out and API-key sign-ins are no seat.** A device that holds no Claude Code, Codex or Antigravity sign-in no longer shows "#1 here", and Qwen run through an API key or token plan shows "API key · no seat".
- **Server Agent relays from one service.** The relay runs inside the Server Agent's own process, so a server such as dubai needs no separate relay service.

## 0.2.64

- Workspaces follow your folders exactly: only the @ folders directly in ~/@Projects are workspaces, and only the @ folders directly in a workspace are its subworkspaces (in @Firm/@Abc, Firm is the workspace and Abc its subworkspace). An @ folder anywhere else, such as gymfi/@BE, is a plain folder.
- Workspace names show without their @ in Projects filters, badges, workspace cards and New project (Firm, Firm/Abc), and a workspace card no longer repeats its own name as a badge.

## 0.2.63

- The folded Usage limits line in Projects fits a phone: it no longer repeats the device name (the device chip above shows it), and it says how many accounts are used up before the lowest usable one.

## 0.2.62

- Read one reply aloud: the speaker button under an agent's reply reads just that reply in the chat voice; tap it again to stop.
- Select text: the button under a reply opens the whole reply as plain text, where every part (code, tables, lists) can be selected, with Copy all.

## 0.2.61

- Covey no longer sends a 5-hour warm-up to an account with no quota left in any of its windows (5-hour, week or month), and its warm-up button is hidden until the limit resets. Warm-ups stay switched on for after the reset.
- Accounts with no quota left sort to the bottom and show dimmed in Agents, the Limits panel and New chat. Antigravity's other-model windows do not count.

## 0.2.60

- Search in Projects and in Agents: type part of a folder, chat, agent or account name to narrow the list.
- Agents cards are compact: each account shows its limit windows on one short line each, and its warm-up and alert switches moved behind the tune button.
- Antigravity's "other models" limits (Claude, GPT and others through Antigravity) are hidden everywhere: Agents, the Limits panel and New chat. One eye button shows or hides them all, and the device remembers your choice.
- The Projects Limits panel shows one row per account (with ×2 when it has two signed-in seats) instead of one row per seat.
- New project in the Projects tab: pick the device, a workspace (`~/@Projects`, an `@` folder in it, or a workspace folder you add, such as `~/@Teresol`), an optional subworkspace and a name. Covey creates the folder with Git and opens a new chat there. It never reuses an existing folder.
- 5-hour warm-ups: one ping per account, however many seats it has; laptops ping before phones, and a borrowed seat pings only when no device that owns the account did. A signed-out sign-in is not a seat and is never warmed up, and an account without a 5-hour window, or whose weekly limit is used up, is not pinged.
- A failed warm-up says why in one line (for example "You've hit your usage limit") instead of the agent's start-up log.
- The Agents tab shows the agents of your other devices too: pick a device in the strip above the accounts to see its accounts and seats, and borrow a seat from there. A device that has not given this one Terminal and commands, or cannot be reached, says what to do.
- No more "Lend to my devices" switch: any of your paired devices with Terminal and commands can borrow a signed-in seat. Signed-out sign-ins are not lent.
- Fixed keyboard breathing in agent chats: the chat box and Send button now fade and brighten with the Covey keys, in step and as deeply, instead of staying lit. Text boxes and a terminal window without its own border breathe the same way.
- A Covey server is now a **Server Agent**: a full Covey agent with no screen. Once paired it appears in Devices as Server Agent, and the terminal, file transfers, Projects and Agents (accounts, seats and chats running there) work on it as on any device. Its 5-hour warm-ups stay off until you turn them on for an account. Add device → install over SSH → Ghost mode → Server Agent, with Also relay for my devices as before.
- Device pickers in Projects and Agents mark a Server Agent with a server icon.

## 0.2.59

- Android uses less battery on busy Wi-Fi: Covey listens for other devices on the network only for a few seconds while it looks for them, instead of for as long as a command or transfer runs.

## 0.2.58

- Fixed a chat shaking while you read further up and the agent is still writing: the text you are reading now stays still, and the chat follows new lines only when you are at the bottom.

## 0.2.57

- A Covey server is a headless (ghost) install that holds agent seats for your devices while your laptop is off. It never runs agents, warm-ups or limit checks. Add device → install over SSH → Ghost mode → Covey server; turn on Also relay for my devices and it relays for them too, with no separate relay program.
- The relay now runs inside covey-core (`covey-core relay-serve`), with the same protocol, policies and push wakes as before.
- Fixed the Install over SSH dialog on narrow phones: the port, the group list and the Password / SSH key choice no longer clip or wrap.
- Agents' background shells and subagents are no longer cut off between turns: Covey keeps the agent running while they work, and updates wait for them before restarting Covey's agent.
- When background work does stop (the agent exited or Covey restarted), the chat says so with the time, reason and task names, alerts you, and your next message asks the agent to resume it. A chat no longer shows "1 in background" after its agent has gone.
- The chat shows each background task's name and how long it has run, and alerts you when the last one finishes and the agent does not go on by itself.
- Stopping an agent gives its tools (MCP servers) time to clean up, so test devices they started are stopped instead of left running.
- Chats on another device open with their last 30 messages to save that device's data; Load earlier messages fetches more.
- Agents check every credential a job needs in one call and can ask you to unlock them first (`credential_check` with `wait`); `session_status` reports background tasks, lost work and API retries.

## 0.2.56

- A fifth tab, Agents, sits next to Projects. It holds Quick chats (chats without a project folder) with New, the Agent Hub (rules, memories, MCP servers, credentials) and your agent accounts. Projects now shows only project folders and their chats.
- Agents now shows one card per agent account with the limits its seats share. A seat is one sign-in of an account with its own token: + Seat signs in to the same account again, so you can lend one seat to another device and keep using the others here. Warm-ups and refill alerts belong to the account, so one ping starts the window for every seat.
- Tap a seat for its actions: use it in terminals, lend it, Move to another device (that device becomes its home), Return a borrowed seat, Keep it here, or Hand it to a third device. A moving seat is parked on the giver until the receiver confirms, and Covey retries or cancels safely.
- A Covey server can be a cloud holder: it only stores and hands over seats, never runs agents, reads limits, warms up or refreshes tokens, so the agents' companies never see a server address on your sign-ins.
- Filters (All, Here, Lent, Borrowed) replace the Paid/Free/Borrowed profile groups on the Agents screen. Questions from agents, warm-ups, failover, logins and protocol checks moved to ⋮ → Agent settings.
- Fixed limit bars running past the screen edge on narrow phones when the reset time is long.
- Agents start a session with one call: Covey MCP `session_start` returns the interaction mode, the project lock (claimed when free), recent chats with their last request and reply, PROGRESS.md, rules, memories, UTC time, metered network and credential state.
- Agents can read earlier chats (`chat_summary` for Claude, Codex, Qwen and Antigravity), find resumable non-project tasks (`sessions_find`), check credentials before a job (`credential_check`) and check a project's toolchain and offline caches (`env_check`).
- Agents wake a sleeping phone with Covey's silent push when a command, file or browser call finds it asleep, and `device_wake` can keep a test phone awake over ADB and restore its settings afterwards; `adb_connect` connects ADB over Wi-Fi. Device lists show the current address first and the SSH route that works.
- The browser tools are one `browser` tool, so agents load about a quarter less tool text; `covey hub lint` checks the shared agent rules for repeats, broken paths and size.

## 0.2.55

- Fixed the Wake bolt icon appearing on Linux laptops and already-online devices: Home Quick terminals and the Devices tab now show the Wake bolt only for sleeping or unreachable Android phones, and a plain Refresh icon for Linux/desktop peers and live devices.
- Moved all Covey keyboard settings (layout, row height, corner flicks, haptics, sound, voice typing, keyboard decoration, and gesture mappings) into Global Settings → Keyboard (with a direct link from Terminal settings), and added the bottom-right Settings gear icon to the 123+ key across every text box in the app.
- Fixed per-process traffic visibility across Terminal, agent chats, Covey app, and unified gateway modes: Covey VPN and the local process proxy now resolve local PIDs and track live/recent per-process flows without root, Android parses bytes_acked alongside bytes_sent with a non-root /proc socket fallback, Linux includes covey-net-*.scope and agent child processes, and both Process network and Terminal traffic display active processes and Covey app processes live.
- Fixed stale "Last handshake" timestamps while actively streaming a hosted chat: inbound authenticated requests and live open peer links now keep peer contact timestamps fresh.

## 0.2.54

- Replaced the Agents tab with Projects across mobile and desktop: every device now lists all projects under ~/@Projects (merged cleanly with chat folders without duplicates) and treats any @-prefixed folder inside ~/@Projects (such as @Firmawares or gymfi/@BE) as a workspace filter holding its monorepos and directories.
- Switched project borrowing to a pull-based workflow: tap Borrow on the Projects tab of the borrowing device to choose a paired lending device, browse all its .gitignore projects (with workspace, search, and sub-project filters, and locked indicators for lent folders), and pull a locked copy onto the borrowing device instead of defaulting to push to a fixed peer.

## 0.2.53

- Fixed remote online phones (such as older Covey versions always connected on the relay or foreground phones on another network) being falsely shown as "Sleeping or offline" before refreshing, and fixed relay status checks timing out mid-handshake: off-LAN relay peers now show "Off this LAN" on passive local checks and connect cleanly over the relay with zero FCM wake on Refresh Home.
- Project inspection and borrowing now recursively parse .gitignore files across the root and subdirectories (plus .git/info/exclude) to auto-detect and exclude ignored build/generated folders by default, while always protecting .env, key.properties, local.properties, keystores, and credential files so offline borrows keep working.

## 0.2.52

- Added a per-device Wake button on Home Quick terminals and the Devices tab to send a manual Firebase wake handshake, detect whether the device is on the local LAN or Covey relay, refresh live battery and route, and save its OS/contact state so sleeping phones never get stuck showing "Not reachable".
- Fixed first-refresh discovery for paired devices whose OS was not yet saved: Refresh Home runs one initial handshake to learn the device OS and LAN endpoint, then keeps Android phones sleeping on subsequent passive checks.
- Added a Project button on every Agents Folder Tile opening a 3-tab Project Inspector (Docs & Env, Deps, Borrow) that displays AGENTS.md, INDEX.md, PROGRESS.md, HANDOFF.md, PROJECT_MAP.md, redacted .env and signing configs, full dependencies across polyglot frameworks (Go, Flutter/Dart, Android/Gradle/NDK, Node/Next/Vite, Rust, Python, Firebase, Appwrite), and an offline-readiness checklist.
- Enabled borrowing any project folder directly from the Chat List screen with opt-in controls for .git history, package folders (such as node_modules or vendor), detected generated build folders (excluded by default), external release keystores referenced by key.properties, and Agent Hub credentials; lent folders stay locked and disabled on the source device until returned.

## 0.2.51

- Fixed connected Android phones showing "Sleeping or offline" even while Covey is open in the foreground: passive status checks now probe LAN directly and refresh checks verify live relay presence without sending an FCM push wake, so awake foreground phones immediately report their live route and battery while closed idle phones show Sleeping or offline.
- Compacted the last handshake label across Home, Devices, and Device details to relative time ("Last handshake: LAN · 5s ago") for recent handshakes and short date/24-hour time ("Last handshake: LAN · Dec 13, 22:10") for older ones.

## 0.2.50

- Android now stops its background agent when closed and idle unless Stay reachable offline is turned on or active work is running, waking on demand via Firebase push instead of staying awake in the background.
- Home, Devices, and the device detail page show sleeping Android peers as "Sleeping or offline" along with their last verified LAN or Covey relay handshake and time without waking them; tapping Connect on a device runs the unified peer gateway (trying LAN and allowed routes before requesting a Firebase wake over the relay) and refreshes live battery and capabilities.

## 0.2.49

- Home now updates paired devices’ LAN routes and battery readings while it is open. Use **Refresh Home** on Linux or pull down on Android to check remote routes.
- Automatic peer connections try LAN and other allowed routes before using the Covey relay, which can wake a sleeping phone through Firebase. Passive status checks stay on the local network.
- New Chat requires a model for each selected sign-in, including any fallback, and starts with the model ID you chose.

## 0.2.48

- Fixed Android reporting "The Covey agent on this device is not running." when opening chats, returning from another app, or signing in a profile: `MainActivity` now marks the UI visible and starts `libcovey_core.so` immediately before `BackgroundService` yields, `LanCoordinator` keeps a 5-second handoff grace on backgrounding and recovers automatically from startup failures, interactive account sign-ins keep `agent_busy` active immediately while you authenticate in a browser, `chat.sock` handles overlapping restarts without unlinking a replacement agent's socket, and `ChatClient` wakes the Android agent and retries connect-time socket errors cleanly across all requests.

## 0.2.47

- Clicking a project Folder Tile on the Agents tab now opens its last chat directly; clicking the `>` chevron at the end of the tile opens the folder's chat list.
- Automatic sign-in switching and 2-minute quota auto-refresh/resume now work whenever multiple sign-ins are enrolled (or auto-switch is enabled in "Switch or manage sign-ins") even when **Loop mode** is off; Loop mode remains focused on continuing pending work and handling errors.
- De-bloated the chat screen's overflow menu by removing duplicated items ("Switch or manage sign-ins", "Usage and limits", "Alerts for this chat", Loop, Retries, Failover, Instruction files, MCP servers, Live) and exposing **Alerts**, **Instruction files & MCP**, and **Focus** directly in the app bar plus **Sign-ins** and **Usage** directly in the composer on both desktop and Android.
- Fixed Linux desktop alarms (`KindAttention` chime and Find/ring alarm) continuing to ring after dismissing the notification or pressing laptop keyboard keys, and fixed the Covey tray icon staying stuck on "Needs you" after dismissing or clicking the notification or tray entry.

## 0.2.46

- Added a **Quick Chat** folder always pinned at the top of the Agents tab that starts anonymous chats in isolated `/tmp/chat-id-xxxxxxx` (or Termux `$PREFIX/tmp/chat-id-xxxxxxx`) folders with `0750` permissions, automatically deletes legacy chats rooted directly in `$HOME` / Termux home, and lets you pin, unpin, and delete other folders' chats from the folder menu.
- Fixed working folders (such as `covey`) falling back to their original creation position on the Agents tab: folders with any `working`, `starting`, or `waiting` chat now stay stably promoted right below Quick Chat and pinned folders even when not currently open, and active chats stay at the top inside each folder.
- Implemented concurrent ACP `session/prompt` mid-turn steering for Antigravity (`agy` v1.5.0+), handling early `P1` resolution while `P2` streams, queueing while a permission or question prompt is open and flushing on answer, and idle turn completion when a steered `P2` RPC stays open.
- Added a **Static color** keyboard decoration mode with preset swatches and a custom RGB/hex color picker (zero animation overhead), and extended active keyboard decorations to light the agent chat composer, Send button, terminal window border, and standard text boxes across every screen even when the on-screen keyboard is closed.

## 0.2.45

- Fixed the laptop keeping paired phones awake on LAN or waking sleeping phones via `covey-relay` FCM in the background: removed `toolupdate`'s periodic 15-minute peer scan and `learnLANViaRelay` fallback on desktop, made Home/Devices status probing strictly on demand (pull-to-refresh or opening a device), stopped Home Quick Chats from polling idle remote phones, stopped `ChatList` from long-polling remote device limits or polling uncached/idle phones on startup, and paused remote chat event streams, `/system` stats polling, and `DeviceDetail` route checks once the owner steps away or unfocuses Covey.

## 0.2.44

- Fixed Android keeping the `"Covey is online"` persistent notification up while open or being repeatedly woken every ~30 s by paired devices' background chat polling: `MainActivity` now runs the agent directly while open (no persistent notification when FCM push wake is ready), `BackgroundService` clears promptly after brief FCM wakes (`8 s` after relay connect) or when `"Stay reachable offline"` is off, and background `ChatList` ticks no longer poll idle sleeping remote devices over `covey-relay`.
- Replaced the flat chat list on both Android and laptop with shared **Folder Tiles** (`FolderChatTile` + drill-in `FolderChatsHeader`): each project folder shows its last chat title as subtitle along with last running time, last chat total working time, all-chats total working time, and last worked time (`last_turn_ms`, `worked_ms`, `last_worked`). Tap a folder tile to drill into its chats and tap Back to return.

## 0.2.43

- Android now stops `BackgroundService` and clears its persistent notification so the phone can enter deep Doze when Covey is closed, internet is up, FCM push wake is registered with `covey-relay`, and no terminal, file transfer, proxy, remote desktop or active agent work is running; paired devices wake it on demand via high-priority FCM push.
- Lent-out sign-in profiles are now clearly marked (`Lent to <device>`) and non-selectable on the lending device across New chat, "Switch or manage sign-ins", Failover order, and Terminal sign-ins (and refused by the backend); borrowing a busy sign-in now offers an explicit confirmation to force-stop the lender's active chats/terminal agents and proceed.
- Your current working folder's chats now sit cleanly at the top above other project folders across both the laptop sidebar and the phone Agents list, ordered stably by start time so folders and chats never jump up and down while agents work.

## 0.2.42

- Borrowing a sign-in now transfers the lender's known models and efforts (`models.json`) immediately on checkout, and New chat, "Switch or manage sign-ins", and the chat model picker merge known models across paired devices as a fallback so borrowed sign-ins always offer the full model and effort picker right away.
- Fixed `ModelSheet` hiding Effort chips when "Agent's default" is selected with no remembered local default model, keeping effort selection unified everywhere.

## 0.2.41

- Extracted the shared `TargetModelChips` model & effort picker widget into `agent_tiles.dart` and wired it into both New chat and the chat menu's "Switch or manage sign-ins" sheet, so you can select models and efforts for every sign-in in the plan or before tapping Switch / Continue.

## 0.2.40

- New chat no longer pre-selects an agent profile by default, so you always pick which profile(s) to start with.
- Unified hardware-keyboard Enter handling across Covey's text boxes (New chat prompt, chat composer, question custom answer, Loop prompt, Quick Share, Terminal voice/prompt boxes, Pair invitation, Process Network, WireGuard import, Hub Secrets, Hub MCP): plain Enter submits and Shift+Enter inserts a newline.

## 0.2.39

- Fixed the Linux taskbar/tray icon staying stuck on "Needs you" after answering a chat on this computer: answering, continuing, cancelling, deleting, or finishing a chat now always clears local notifications and `attention.json`, refreshes the tray immediately over D-Bus, and avoids a blink-timer race when clearing the icon badge.

## 0.2.38

- Fixed New chat profiles showing "No usage limits reported" when opening New chat for another device or switching hosts: `GET /v1/chat` now includes cached per-profile limits immediately, `NewChatSheet` only reuses quotas matching the selected host and fetches missing quotas in parallel with a "Loading limits…" state.

## 0.2.37

- Unified shared UI widgets, formatters, dialogs and business logic across Agents, New chat, History, Accounts & limits, Agent Hub, Files, Vaults, Remote Files and SFTP (one `WorkspaceChipStrip`, `HostChipStrip`, `LimitDetailBar`, `ChatProfileActions`, byte/rate/path formatters, `showCoveyNotice`/`showCoveyConfirm`/`showCoveyPrompt`, and shared file browser toggles/grids/breadcrumbs/empty states).
- Unified Go atomic file writes (`internal/fileutil`), JSON HTTP helpers (`internal/httputil`), terminal rate-limit formatting (`internal/agentchat`), and Android Kotlin settings & live root/Shizuku verification (`DeviceSettings`).

## 0.2.36

- Every sign-in profile's limit windows (5-hour, weekly, monthly, per model, remaining percentage and reset countdown) now always show using the same reusable widget across the laptop sidebar, phone Agents tab, New chat, and the chat screen's "Switch or manage sign-ins" sheet (the open chat's profile is no longer hidden in the sidebar).
- Profiles now group into profile workspaces (`Paid Profiles`, `Free Profiles`, `Borrowed Profiles`, plus custom groups you can add and assign profiles to) across the sidebar, phone Agents tab, New chat, Switch or manage sign-ins, and Accounts & limits, matching how chat workspaces work.

## 0.2.35

- Codex's Covey status line names the sign-in Codex runs with (it said "default", because Codex starts its status line provider without the sign-in's environment).

## 0.2.34

- Codex shows Covey's status line too (sign-in, model, effort, limits left with resets, context, attended or unattended, project lock). Covey registers its status line provider for every Codex config and selects it; it uses Codex's experimental custom status line, and new Codex sessions show it.
- Unticking the running sign-in in "Switch or manage sign-ins" now always stops that chat and continues in a new one. Before, loop mode could send "continue" to the unticked sign-in while Covey was still checking the other sign-ins' limits.
- Claude sign-ins that report a 5-hour window (such as a Pro plan) now get the 5-hour warm-up. A plan with only a weekly window is still never pinged.
- Covey's daily agent check no longer retries an agent that is out of quota until the reset it named (Qwen's monthly quota was retried every six hours).
- Agent CLIs started from `covey agents` or `covey ai` start in YOLO, as Covey's own chats do; `--ask` keeps approval prompts.
- The Limits panel puts each sign-in and its windows on one line with short bars, instead of a full-width bar per window.
- Working chats animate on one shared clock, and the once-a-second updates fall on the same frames, so the laptop window redraws far less often while agents work.
- Removed the deprecated Appwrite docs MCP server (`mcp-for-docs.appwrite.io`); the Appwrite docs server at `mcp.appwrite.io` stays.

## 0.2.33

- Saving a chat's sign-ins without the one it runs on now moves the chat to the first ticked sign-in that has quota (another agent continues in a new chat of the group). Before, the chat kept running on the unticked sign-in.
- The terminal status line shows what is left of each limit (with its reset), only the limits that apply to the model in use, and the model and effort. It no longer repeats YOLO, which the agent already shows. A terminal chat with nothing typed yet is called New chat instead of its folder name.
- `covey tmux-tabs` reads Covey terminal session titles (showing `<agent>·new chat` before the first message), detects background commands (`bg`), and supports configurable tab widths and the Catppuccin Mocha palette for laptop tmux alongside Termux.
- `covey agents` switches agents between attended and unattended with `u` (also `covey mode attended|unattended`).

## 0.2.32

- Agent CLIs in a terminal now get the same Covey integration as a chat, whether you start them from `covey agents` or by hand. They report their session, mode, sign-in and YOLO, hold project locks while they run, use credentials you unlocked for the terminal, and appear under **In terminals** in the Agents tab.
- `covey agents` in a terminal lists this folder's Covey chats and agent sessions. Pick one to continue it in its own CLI, or start a new chat with any agent, sign-in (with its limits) and Ask or YOLO. The list comes back when the CLI exits.
- Claude Code, Qwen Code and Antigravity in a terminal show Covey's status line: sign-in, 5-hour and weekly use, mode, YOLO and project lock. Your previous status line keeps running beside it. Turn it off with `covey statusline off`.
- Fixed: agents could not use Covey's `browser_open` and `agent_rules` tools, because their argument types were invalid. Agents whose rules file already loads the shared rules no longer receive them a second time. Antigravity is asked to write a short line before each batch of commands, so its chats no longer look silent.

## 0.2.31

- Antigravity (ACP) chats now surface concise progress headlines from streaming thought chunks while working, and collapsed Thought blocks keep a 2-line preview visible.
- Desktop wide Agents view removes the redundant top AppBar row and moves the Covey mark, Networks and Settings controls into the left rail so both chat panes gain vertical space.
- Covey MCP adds `project_recent_chats` (last 3 chat paths for a project) and `flock`-guarded `project_lock` (`status`/`claim`/`takeover`/`release` with live-owner checks and legacy `.agent-session-lock` migration).
- Agent chats gain workspaces (`Personal`, `Teresol`, `Gymfi`, `Faisal` at start, plus custom workspaces and moving chats between them), Android groups chats by project directory like desktop, and the composer's `ctx`/limits strip aligns flush-right with the CPU/RAM/GPU row above it.
- The unified network gateway adds centralized link/transport switching (`netgw.LinkSwitcher`) that pauses outbound requests during link recovery and retries idempotent reads once after a transient drop.
- Termux tool updates automatically repair broken 404 third-party apt mirrors to `packages-cf.termux.dev`, use `--with-new-pkgs`, and retry failed tools; paired devices on direct LAN also auto-sync compatible tools, Termux debs, universal models (STT/TTS/LLMs) and OS/arch-matched Covey core or signed APK releases without extra authorization.

## 0.2.30

- Home's Covey traffic card now shows the unified gateway status (Android VPN/Root, Linux scopes/proxy, blocked connections and peer rules) and opens Process network directly. Linux counts terminal and agent traffic whenever the process proxy is active.
- Context, 5-hour and weekly usage moved from the chat header into the composer, with full context, token and reset details on hover or long-press.
- The sidebar's Limits list places actively used sign-ins on top and signed-out accounts at the end, and omits the open chat's duplicate context and limit bars.
- Consecutive "Run a command" tool steps now group under one shared heading with all commands wrapped cleanly below it.
- Adding or switching sign-in profiles on an existing chat is available from the chat header card, quota-wait banner and quota error cards; switching after a quota error continues immediately, and cross-agent handoffs stay grouped in the chat list.
- Chat composers and the Markdown editor now support VS Code-style paired delimiters (`()`, `[]`, `{}`, `""`, `''`, `` `` ``, triple-backtick fences), selection wrapping, closing-character skip, smart backspace and auto-indentation.

## 0.2.29

- Android chat cards and the composer line up with the Q and P key borders. Keys keep the chosen breathing color with decorations off.
- A late or unsupported reply from the previous chat device cannot stop GPU updates for the current device.
- Circuit starts with a static backdrop. Optional drift and working chat glyphs repaint less often.
- Process network adds Linux session accounting and scoped firewall rules, an Android app-only TCP and UDP VPN, an opt-in Android Root firewall and a local proxy for compatible tools.

## 0.2.28

- The chat composer shows the exact model ID when the agent reports it. Claude's Default (Recommended) option stays in the model picker.
- Covey's outbound peer connections share one gateway. Use `covey network-rule` to block a device or a feature and `covey doctor` to see the rules.
- A chat's usage meter shows the right 5-hour and weekly limits for Claude again. Claude Code now reports each window as a fraction, and Covey read 0.38 as 0.38%, so the header stayed at 100% left. Chat screens on every device now show the same limits as the Usage screen and the Limits list, and a chat's reports count for the sign-in it runs on, not the agent's default sign-in.
- New chats start in YOLO with High effort when the model offers it. You can still pick something else before starting.
- ⋮ → Sign-ins… in a chat: Switch moves the chat to another sign-in. Another sign-in of the same agent continues the same session; another agent takes over in a new chat of the same group. Tick sign-ins to take turns when one reaches its usage limit, and Loop keeps the work going on the next one.
- On wide screens each folder lists only its chats at work, waiting or looping, plus the open one; its other chats fold under "N idle chats". The Limits panel's height can be dragged like the sidebar's width.
- The usage panel under the chat list shows how long the agent has worked in the chat, its limits as "% used" (while the Limits list is folded) and tokens the way each CLI reports them: Claude Code's input, output, cache read and cache write; Codex's total, cached input and reasoning.

- Chat alerts play Covey's chime. On Android, the "Agent alerts" channel now uses it with a short vibration; on Linux desktops, approvals, questions and finished turns play it, which was silent before.
- On Linux, a chat that needs you (an approval, a question, a stopped loop) blinks the tray icon for 20 seconds, then keeps a badge until it is answered anywhere. Clicking the tray icon or the notification opens that chat; the tray menu lists every chat waiting for you.
- Long-press or right-click a chat in the list to get or stop its alerts on this device.

## 0.2.27

- After an update the Linux agent refreshes Covey's SSH names at start, so `ssh <device>` over Tailscale checks the device's own key even before the window opens.

## 0.2.26

- Each device keeps one SSH host key on every route (Covey, Tailscale SSH, OpenSSH), and paired devices learn it automatically, so signing in to Tailscale no longer triggers a "host key changed" warning.
- The empty message box of an agent chat shows the CPU, RAM and GPU use of the device the chat runs on; it fades as you type and returns once the message is sent. Set how often it refreshes, or turn it off, in Settings → Agent chats.
- Linux computers with Intel graphics now show GPU use, read from the same counters as intel_gpu_top through a small helper that holds only CAP_PERFMON (set up automatically when no password is needed, or with `covey-core gpu-access on --prompt`).

## 0.2.25

- Agent chats have one keyboard switch, the button in the message box; the band below Covey's keyboard no longer repeats it.

## 0.2.24

- The keyboard button below Covey's keyboard switches to your system keyboard in agent chats and every text box, and back, in one tap; an open browser page follows the switch.
- Claude chats show how much context is used from the first reply, not only after the first turn ends.
- Read aloud speaks an agent's newest message as soon as it is complete, instead of waiting for the next one. This covers progress notes in Focus mode, the last reply when the agent goes straight on with a queued message or a loop, and replies that the agent finished just before it read your next message.

## 0.2.23

- Devices find each other right after a network change, including a laptop on a phone's own hotspot. Phones keep one LAN port (8731) instead of a new one after every network change, dials try saved addresses on the current network, the gateway and local discovery together, and addresses that stopped answering are forgotten.
- Without internet, relays use their last known addresses, and Covey says "no internet on this network" instead of a list of timeouts.
- Device lists and chat status no longer show "LAN direct" for an address on an old network or one that stopped answering.
- During LAN transfers Android keeps Wi-Fi out of power saving, and the phone answers local discovery while a terminal is open in the background.
- New `covey doctor`: interfaces, the agent's address, relay DNS, which devices answer on this network, and an optional speed test.

## 0.2.22

- Fixed `shudo` losing its connection while Covey was running. The shell-user socket stays open while Covey handles commands.

## 0.2.21

- Each agent chat has its own alert subscribers. The device that starts it is subscribed by default, and you can add or remove subscriptions from the chat menu.
- Warm-up pings are silent and Accounts shows when the last successful ping was sent. Refill alerts are opt-in.
- Covey keeps matching Codex sign-ins aligned with the latest refreshed token. Compatible fallback models keep the configured reasoning effort, and focusing the composer wakes a sleeping chat.
- Covey MCP can list, borrow and return projects and agent sign-ins. Project discovery stays under `~/@Projects` on each device.

## 0.2.20

- When a file or APK is opened from the terminal while Covey is in the background (for example over SSH), Android does not show it; Covey now posts a "Tap to install" or "Tap to open" notification instead.
- Settings → Local ADB → Start after reboot shows whether adb can come back by itself after a reboot, and copies the one-time adb grant command when it cannot.
- shudo works without Shizuku or root once Local ADB is connected (it runs over adb shell), and Local ADB starts an installed Shizuku after a reboot.

## 0.2.19

- Phones that hide the gesture bar (such as the Vivo V50) show the CPU/GPU/RAM meters and the tmux and keyboard buttons in a slim strip above the terminal. Terminal settings → Meters and tmux buttons chooses Auto, Below keyboard, Above terminal or Off.
- The keyboard switch appears only once on screen: in the band when it shows, otherwise as a terminal button or a chat chip.

## 0.2.18

- A phone that hosts a hotspot is reached directly by the devices on it, even when Android does not tell apps about the hotspot (the Vivo V50 stayed on the relay). Covey now notices the hotspot within seconds of it turning on.
- Focus mode in agent chats: the speech-bubble button in the chat header shows only the agent's messages and yours, like a messenger, and the remote device sends less data.
- Keyboard quick switch in the terminal and in chats: one tap swaps between the Covey keyboard and your Android keyboard, closing the other first.
- The space beside the gesture bar now shows CPU, GPU and RAM (with Root or Shizuku for CPU and GPU), plus previous/next tmux window and the keyboard switch in the terminal.
- Opening a chat no longer reads it aloud from the start: Read aloud speaks only replies that arrive after you open it.
- Usage limits on the Accounts screen refresh every two minutes while it is open.
- Agent Hub: moving the agents' files deletes the originals once the copies are verified (no Undo and no leftovers on disk). Credentials → Delete plain copies (or `covey secret import --remove`) deletes each plain credential file once the encrypted store holds identical bytes. Files that other projects read through a symlinked folder are kept. The PIN may now be 4 digits.
- Borrowed projects and Roman Urdu read their credentials from the Agent Hub store.
- No more lingering notices: opening a terminal in tmux shows none, a wrong invitation code is explained inside the pairing dialog, and errors clear themselves.

## 0.2.17

- Borrow a sign-in from another device: Accounts → Borrow from another device takes a Claude Code, Codex, Qwen Code or Antigravity sign-in that device lends, so an agent runs here even when this device was never signed in. The lender cannot use it until you return it; Return writes back the refreshed token, or simply removes the copy when nothing changed. Accounts shows when the access and refresh tokens expire, and the 5-hour warm-up record travels with the sign-in.
- Borrow a project: Accounts → Projects lists this device's projects and borrowed ones. Borrowing copies a folder from `~/@Projects` without `.git`, dependencies and build output, but with `.env` files and the secrets you pick, so you can keep working when the other device is offline. Return sends back only the changed files and refuses when the owner changed the same files.
- A chat started in YOLO now stays in YOLO for Codex, Claude Code, Qwen Code and Antigravity, instead of falling back to Auto on the first turn.
- Questions and approvals from an agent (also in Auto mode and from MCP tools such as the Flutter DTD) now notify the device you operate the chat from.
- Switching networks on the phone no longer leaves chats stuck; Covey keeps following the same chat.
- Read aloud reads the whole reply, not just its first sentences.
- Unlock credentials for a chat that runs on another device asks for that device's Agent Hub PIN, and says where to set one up when it has none. Agents can also read and store credentials through the covey MCP.

## 0.2.16

- Roman Urdu without the internet: Settings → Voice → Roman Urdu speech can use Android's offline Hindi pack (spoken Hindi and Urdu are the same everyday language). Covey turns what it hears into Roman letters on the phone, Bollywood/chat style ("yaar yeh test chala ke batao"), so Hindi script is never shown, and the text appears while you speak. Automatic uses the pack when it is installed and Gemini or agy otherwise; Download asks Android to fetch the pack.
- Gemini now writes Roman Urdu messages down in about 2–3 seconds (Flash-Lite; Flash took 8–40 s).

## 0.2.15

- Roman Urdu speech now works on phones whose recognizers have no Urdu (the POCO's Google recognizer has no Urdu pack at all). Covey records what you say and Gemini writes it down in Roman Urdu the way it is typed in chat, keeping English words and commands: with your Gemini key on the laptop (about 2 seconds), or through the signed-in agy CLI when a device has no key (about 20–30 seconds). This works in Live mode and in the voice box. Each message uses about 4 KB of data per second of speech.

## 0.2.14

- Live mode in agent chats: tap the wave button (or ⋮ → Live: talk hands-free) and just talk. Covey listens, sends what you said, shows the agent's text and commands on screen, reads its progress, questions and summary aloud, then listens again. Switch English ⇄ Roman Urdu in the panel; Talk interrupts it, Pause stops the microphone. Questions with one answer can be answered by voice ("the second one", "doosra"); permissions stay on screen.
- Read aloud: ⋮ → Read replies aloud (or Settings → Voice) speaks an agent's short progress notes, questions and final summary. Code, commands, tables, links, paths and tool output are never read. English uses the US voice, Roman Urdu the Indian English voice.
- Agents can speak to you: the covey MCP `speak` tool (or `covey operator say`) reads an end-of-task summary on your device when Read aloud is on, otherwise it arrives as a quiet notification.
- The voice box switches between English and Roman Urdu with one tap, and remembers it everywhere. Roman Urdu now works on phones without the offline Urdu pack (it falls back to online recognition).


- Agent Hub → MCP servers: an agent Covey finds after its server list was made (a new install, or agy at its real config path) keeps its own servers and gets the ones every other agent has. Before, the first apply could remove all of that agent's servers (they are restored from the backup under `.rollback/mcp-*`).

## 0.2.12

- The Agent Hub's MCP server list now reaches Antigravity (agy) through its own config, `~/.gemini/config/mcp_config.json`. It used to look in the IDE's folder, so agy kept servers removed from the hub and missed new ones such as Covey's.

## 0.2.11

- `covey mcp`: an MCP server that gives any coding agent Covey's own tools. They cover the chat and its attended/unattended mode (stored in Covey's settings, replacing `~/.agent-mode`), questions and alerts to you, paired devices and their links, the browser, ports, files, commands, Developer Mode, the Covey CLI and the Agent Hub. Agents → Hub → MCP servers → Add (or `covey hub mcp add-covey`) gives it to every agent; `covey mcp config` prints the lines for others. An agent that knows nothing about Covey gets the shared rules, memories and guides when it starts.
- Operator grant: when you drive a chat on another device, that chat's agent may use this device's browser and ports (Developer Mode if you allow it) until the grant ends. Set it in Agents → settings → Chats I operate on other devices. A dev server on the laptop can be opened in the phone's browser, Chrome or an app through `port_expose`.
- Covey's Android browser has tabs and a split view (side by side or stacked, with a draggable divider). Agents can open, switch, close and lay out tabs, maximize the pane and set a page's viewport size.
- Signed-in browser: on a laptop, agents can use your signed-in Chrome, Edge, Brave or Chromium profile (a copy), or your Firefox sign-ins (its cookies, with refreshed tokens written back once Firefox is closed and a backup kept). Another device's agent needs the Signed-in browser grant, which is off by default.
- Rules, memories and guides can be edited in the Agent Hub (Edit → Save, with the old text kept in `.rollback`).

## 0.2.10

- A looping chat whose agents are all at their usage limits no longer stops. It waits ("Waiting for quota", with Check now and Stop loop) and checks the 5-hour and weekly limits every 2 minutes, then continues on the first agent with room in both: in the same chat when its own agent has quota again, else in a new chat.
- A looping chat running on its plan's unmetered fallback is checked every 2 minutes too, and hands the work back to the first metered agent with quota as soon as one has it, stopping the fallback even in the middle of a turn. It used to wait for the turn to end.

## 0.2.9

- A terminal or agent chat to another device that had to start on the Covey relay (for example before the other device joined the same hotspot) moves to the direct connection by itself once it works: the terminal reconnects into the same tmux session, and the chat continues direct. It used to stay on the relay until it was closed.
- Agents in a chat know which device the owner operates it from. When that changes they get a short note (once the Agent Hub is active on the device running the chat), and in the chat `covey operator` names the device, `covey operator open URL` shows a page in that device's chat browser (localhost forwarded), and `covey operator ring "MESSAGE"` alerts the owner there. The page shows in the chat as a link card with Open.

- The chat list and a chat's title bar name the sign-in each chat uses (a Covey sign-in, or the agent's own login and which account it is). Tap the agent's icon in a chat for a compact card with its agent, sign-in, model, effort, permissions, device and folder.
- Chats that handed work to each other at a usage limit (Codex to Antigravity, say) show as one row, the latest chat, with a small ⇄ count that unfolds the earlier ones.
- New chat's folder picker creates folders: the new-folder button names one (or a path like `apps/game`) in the folder shown, and a search that finds nothing offers to create the typed name there.

## 0.2.8

- Moving the agents' files into `~/.afzl-covey` works on phones: Android refuses hard links, which the move used to place each checked copy. A move that fails partway now takes its copies back and no longer offers an Undo for nothing.

## 0.2.7

- A terminal to another device reconnects after this phone or laptop moves to another network (for example from one hotspot to another). It used to keep retrying the old address with "endpoint is not on this LAN"; reconnects now try the current network and the Covey relay.
- File transfers and other device commands started before a network change follow it too, and a connection whose network is gone is noticed in about 30 seconds instead of minutes.
- An open chat with another device resumes right after a network change instead of minutes later.
- The chat screen shows its route (LAN or Covey relay) like Terminal and Files. On phones, context and plan limits move from the title bar to a slim strip under it.
- The Codex "Ignored unsupported project-local config keys" notice no longer reappears in chats using a Covey sign-in.
- Permissions are chosen in New chat (a Permissions chip next to the model) or with `/permissions` in the chat; the mode button in the chat is gone, and a red YOLO label shows while full access is on. Claude Code switches at once. Codex fixes a turn's permissions when the turn starts, so a change there applies from its next turn and no longer stops the running turn.
- Agent Hub: move the agents' rules, memories, guides and sessions into one folder (`~/.afzl-covey`) from the Hub screen, or with `covey hub migrate`. Covey shows what moves and checks every file after the copy, points Claude Code, Codex, Qwen, Gemini, Antigravity and opencode at the same rules, and keeps Undo for 7 days (the old paths keep working until then). A Repair button fixes any agent that stops reading the rules.
- Agent Hub access for other devices: a device's Access card has an Agent Hub row (Off, Names only, Read, Manage). Names only lists rules, sessions, MCP servers and credential names; Read opens files and, after this device's PIN, credential values; Manage adds, edits and deletes. It is off by default, and Terminal and commands no longer includes it.
- Agent Hub MCP servers: one list for every agent (`~/.afzl-covey/mcp/servers.json`), filled in from the servers Claude Code, Codex, Qwen, Gemini and Antigravity already have. Each server has a switch per agent; Add and Edit take a command or URL and, optionally, a credential-store entry whose values the server gets through `covey secret env`. Review shows what each agent's config gains or loses before Apply writes it. Only the MCP servers in each file change, and the old files stay 7 days in `~/.afzl-covey/.rollback`. Keys already written in an agent's config stay there and are never copied into the hub. Also `covey hub mcp list|plan|apply|import`.
- Phones keep the credential store's device key in the Android Keystore (hardware-backed) instead of a file; the existing key moves there the first time the app starts. After unlocking with the PIN you can tick "Unlock with fingerprint next time"; adding a new fingerprint to the phone turns it off until the PIN is entered again.
- A chat handed over at a usage limit, or whose agent stopped, no longer shows commands as still running.
- The chat list on wide screens keeps its order while chats work: chats are listed by when they started, and a chat that needs you stays in place and says "Needs you" instead of jumping to the top.

## 0.2.6

- Leaving a device's terminal opened from Home (ctrl-b d, or its shell ending) returns to Home. It no longer drops you into a local terminal you never opened: a terminal opened for another device no longer starts a local tab beside it, and Workspace still opens (or reattaches) this device's own tabs.

## 0.2.5

- A run of more than three tool calls in a chat folds into one line ("28 steps · 20 commands, 8 reads") that shows the running or last step and any failures; tap it to see every step.
- Links in chats open in Covey's browser. A `localhost` link from an agent on another device opens through a forwarded port, so a dev server on the laptop can be viewed on the phone (this needs Terminal and commands access to that device).
- Tapping a file or folder path in a chat opens Files at that folder on the chat's device; Markdown files still open in the viewer.
- An open chat stops streaming while Covey is in the background and catches up when you come back; notifications and questions still arrive.
- Home's Quick agent chats and Quick terminals open the chat or terminal directly, and Back from a chat opened there returns to Home.
- Quick terminals goes back to a terminal that is already open instead of opening a second one, lists open terminals first with a Close button, and shows how many Workspace tabs are open.
- A terminal to another device no longer runs inside a second, local tmux, so tmux keys need the prefix only once.
- The "loop stopped" note appears once, at the end of the chat, not also under the title bar.

## 0.2.4

- Codex chats in your home folder no longer show "Ignored unsupported project-local config keys in ~/.codex/config.toml: notify". With a Covey sign-in, that file is also the sign-in's own config (linked), so Codex applies it anyway; Covey drops the warning only in that case.

## 0.2.3

- Chat lists and Home show when a chat last did something: a usage-limits readout, the agent starting, or an idle agent going to sleep no longer moves a finished chat to "1m".

## 0.2.2

- Home keeps Quick agent chats current by itself: it reads followed devices' chats again every 45 s while it is on screen, instead of showing what the Agents tab saw last. A device that cannot be reached for two minutes shows "Not heard from for …" instead of a chat still animating as working.

## 0.2.1

- Codex chats switched to YOLO while a turn runs now get full access at once: Codex fixes a turn's sandbox when the turn starts, so Covey stops the turn and continues it under the new mode. Before, every command of that turn ran without network or write access outside the folder, and ssh, DNS, Gradle and MCP tools failed.
- The working line reads the same for every agent: a spinner verb with the turn's time and tokens, and Codex's or Antigravity's current command on its own line without the `bash -lc` wrapper, so a long command no longer hides the time and tokens.
- The chat header on a phone shows two limit windows (5-hour and weekly) instead of only the tightest one.
- New chat and the Agents tab list each account once: an agent's default sign-in is left out when it is the same account as one Covey holds (Codex's `~/.codex` and an aisw copy, Antigravity's desktop keyring) or holds no sign-in, and the Claude ACP adapter no longer repeats Claude Code's sign-ins while Claude Code is installed.

## 0.2.0

- Files on paired devices stream: video and audio play with seeking and only a small buffer instead of stopping at a 64 KiB preview, and "Keep whole file" saves the file to Downloads during playback, checked with XXH64. Text previews show up to 1 MiB.
- `covey dev screenshot` on Android copies what the screen shows (PixelCopy of Flutter's surface), so it no longer returns scrambled tiles on phones like the POCO; it falls back to Flutter's own capture and says which it used.
- Chat context counts the way Claude Code and Codex do: up to where the agent compacts by itself, so 360k of Claude's 400k point on a 1M model shows 90% used, also for chats that have not answered since Covey started. Codex compacts at 90% of its window or at your `model_auto_compact_token_limit`.
- The chat header's usage is one small button with tiny rings: context used, then what the 5-hour, weekly and monthly windows have left (on a phone, the tightest one). It opens the usage card.
- `termux-open`, `xdg-open` and `termux-open-url` work in the built-in Termux, as in the Termux app (APKs open the system Package Installer, not archive apps). "Open with" works for Termux Home files, and paired devices with Termux files access can copy files into a phone's Termux Home.
- Terminal and Files show which link they use (LAN, Tailscale, DERP, Relay, WireGuard), colour-coded and updated live; long-press for the address and interface. `covey link PEER` prints the same.
- Traffic totals keep three significant digits (761 MiB, 0.99 GiB), so a large total no longer wraps onto two lines.
- File manager panes on a phone keep the current folder's name and the target's place visible.
- Home's Covey traffic card can reset its 24 h and 7 day totals (kept by the agent, so every view agrees and it survives restarts), and turns red with "Relay N KiB/s on metered data" when relay traffic stays above 500 KiB/s on a metered network.
- Claude Code chats count cached input from each request, so the cache rate shows what Claude reports (95% on a long chat that showed 3%). Subagents' requests count too. Totals from earlier turns stay as they were.

## 0.1.42

- Saved Claude Code sessions show Claude's own title (or your /rename), the latest one even in very long sessions, instead of the first prompt.

## 0.1.41

- Saved sessions that began with "continue" (or "yes", "go on") are titled by the next real prompt, in New chat's history and in `covey ai`.

## 0.1.40

- `covey ai` in any terminal: pick Claude Code, Codex, Antigravity, Qwen or another agent, one of its sign-ins, and a new or saved session (this folder or all folders), and it runs that agent's own CLI there with its usual rules, offering to unlock credentials first. Built for a phone's tmux pane of 40 columns or fewer. `covey ai codex --last` skips the questions.
- Terminal agents: `covey secret shell -- claude` (or codex, or a shell) asks for the PIN in the terminal, unechoed, and lets only that program read credentials until it exits (12 h at most, `--minutes`). Closing the terminal or `covey secret lock` ends it, and Agent Hub → Credentials shows how many terminals are unlocked; Lock now ends them too.

## 0.1.39

- Encrypted credentials: Agent Hub → Credentials → Encrypt sets a PIN (6 digits or more), shows a recovery key once and imports the plain files from ~/.config/agent-secrets into ~/.afzl-covey/secrets, keeping the originals. Values open only with the PIN and a key that stays on the device; names, hosts and users stay listed without it.
- Agents read credentials with `covey secret get|env|file|ssh NAME` through Covey, never by path. When a chat needs one and is locked, it shows "Enter PIN" and followed devices get a notification; the PIN never enters the conversation. New chat and the chat menu can unlock credentials for one chat ahead of time, so it runs unattended.
- `covey secret --device NAME` reads a credential kept on another paired device; that device decrypts it and the chat asks for its PIN. Rotating (OAuth) tokens take a one-device use lease and write refreshed tokens back.
- Reveal and Copy a credential (the clipboard clears after 30 s), add, edit and delete credentials, change the PIN, and see every read, unlock and wrong PIN under Activity. Three wrong PINs start a wait that doubles each time.

## 0.1.38

- Agent Hub (Agents tab, hub icon): one place per device for what the coding agents share, including the rules (AGENTS.md), memories, guides, MCP servers registered with each agent, credentials and temporary sessions. Credentials show names, kinds, hosts and users only, never values. Copy an SSH login's command. A warning lists credential files other users can read and plaintext backup copies. Pick another of your devices at the top to see its hub. Phones get a section list; wide screens get rail, list and the file beside them.
- Markdown viewer: .md files open rendered, with task boxes, tables, code and front matter. It has an outline that jumps to headings, a Source view, copy and reload. It opens from the Agent Hub, from the file manager and from a chat: tap a .md path or link an agent wrote.
- The Agents header fits its six buttons on a 360 dp phone.

## 0.1.37

- The chat header shows small numbered rings instead of figures: the context left before the agent compacts by itself, and what is left of the 5-hour, weekly and monthly windows. Claude Code compacts 1M-token models at 400k, so the context now counts up to that point, not the full window.
- Limits show as soon as a chat opens: each chat carries its sign-in's last readout, so the header and Usage no longer wait minutes for the device to read them, and Usage no longer says the sign-in reports no limits.
- Phones: no Asleep, Ready or Needs you words in the chat header; its subtitle starts with the folder's name. Wide screens drop Asleep too.
- The compaction controls are gone (the button in the usage panel and the Usage sheet's settings); the agents compact by themselves.

## 0.1.36

- On a laptop, the chat list shows every agent's 5-hour, weekly and monthly limits with what is left and when each resets, not only the open chat's.
- A sign-in that expired shows "Signed out" and a Sign in button instead of the error, in the limits lists, New chat and Accounts. This device's own Codex or Claude Code sign-in can be signed in again too.
- The chat header shows its context (used / window) and what is left of the agent's 5-hour, weekly and monthly windows as small figures instead of a ring; tap them for every agent's limits and resets. The Ready and Working words are gone (the working line says it).
- The message box says just "Message" or "Queue a message" on phones.
- Chats from devices (the devices icon in Agents) chooses per paired device: chats and alerts, chats only, only chats started here, or hidden from the Agents tab and Home.

## 0.1.35

- Agent chats show cached tokens, the model's context window and a steady cost.
- Messages you send while the agent works wait in a queue, like the CLIs: Claude reads them at its next step, other agents when the turn ends. Edit or delete a queued message until the agent reads it, or send it now (Ctrl+Enter on a keyboard), which stops the current step.
- Running shells and other steps show above the message box with how long each has run.
- /usage no longer stops the running work, and its table keeps its columns.
- "Reconnecting to Covey agent" no longer appears after a quiet minute (idle connections were closed).
- New chat: type part of a folder's name to find it, like zoxide (folders you used, zoxide's list and your home folder).
- On a laptop, the chat list shows the open chat's context use, limit windows with their resets, tokens and cost.
- Compaction: compact before your next message, or automatically when 3%, 10% or 20% of the context is left (Usage sheet).
- Linux: Settings → Appearance → Window opacity makes the whole window translucent on Wayland compositors such as COSMIC and Hyprland (restart Covey after first turning it on).
- Only one of your devices starts an account's 5-hour window: a window already running is never pinged again, and paired devices take turns.

## 0.1.34

- Agent chats take files: the paperclip in the message box chooses files, pastes an image or copied files from the clipboard, or mentions a file. Ctrl+V and the Covey keyboard's Paste attach a copied image or files too, and the system keyboard's image insert works. Files go to the chat's device; Claude Code and Codex see attached images (an agent that cannot gets the image's path).
- Type @ in the message box to pick a file or folder from the chat's folder; arrows and Enter or Tab pick, Escape closes.
- Long messages (over 4 KB, such as pasted logs) reach a chat on another device; they were refused before.
- Notices in a chat (for example "Sent to the running turn") show on phones; they were hidden behind the chat.

## 0.1.33

- In an agent chat, Enter on a hardware keyboard sends your message and Shift+Enter starts a new line. Covey's on-screen keyboard still starts a new line with Enter.

## 0.1.32

- What's new shows every release since you last closed it, not only the newest: an update opened while you were not looking no longer counts as read.

## 0.1.31

- A copied Claude Code (or Codex, Qwen Code, Antigravity) installs on Android: the swap failed with "invalid cross-device link" and put the old version back.

## 0.1.30

- Update copies reach a device on the same network after its Covey restarted or when this phone is the hotspot: Covey asks it for its current address and copies over the network as before.

## 0.1.29

- Agent CLI and Termux updates copy from a paired device on the same network again. Covey never found the other device's newer copy before (its requests lacked Covey's protocol version), so Update now downloaded from the internet, also on mobile data.
- Update now looks for a copy on the network first instead of waiting for the next look, every 15 minutes.
- Termux packages another device downloaded count as an update here even when this device's package lists are too old to know about them, and a Termux-installed Codex copies from them too.
- Claude chats show Claude Code's own words while it works (Befuddling, Kneading…) instead of "Thinking" or "Run a command", and the tokens count up while it thinks instead of jumping when a message ends.
- When the connection to Claude's service drops, the chat says so ("No connection · retry 2 of 10") with Stop, ends the turn after a few failed tries instead of loading for minutes, and offers Retry now.
- The chat header just says Working (the line above the message box has what and how long), and the moving bar under it is gone.

## 0.1.28

- Quick agent chats show on Home right after Android (or a swipe from recents) stopped Covey: while the Covey agent starts again, the app reads the copy it saved on disk instead of waiting for it, and it looks again every 2 seconds until the agent answers. Before, chats from your other devices stayed missing until you left the app and came back.
- The Agents tab opens with the saved chats and limits too, without a "not running" error while the agent starts.
- Usage limits keep showing while they are checked again behind them; the spinner is only for a check you ask for, or when there is nothing to show yet.
- Covey traffic shows its last totals at once instead of popping in after Home opens.


- tmux keys in Agents on a hardware keyboard (laptop, or a phone with a keyboard): Ctrl+B then n or p for the next or previous chat, l for the last one, 0–9 by number, c for a new chat, w to find a chat, d to close it, ? for the list. A strip shows the choices after Ctrl+B, and the key never lands in the message box.
- Ctrl+D in an empty message box closes the chat, as it ends a shell.
- Ctrl+B w finds a chat: type to filter, arrows and Enter, or its number.
- An unsent message stays with its chat when you switch to another one and back.

## 0.1.26

- Browser in agent chats (Android): chat menu → Browser opens the Workspace browser above the chat, and links in replies open there. Point at an element on the page, or Send the page, and its address, the element, console errors and a screenshot go into your message for the agent.
- The in-app browser opens plain-HTTP pages (dev servers on localhost, the LAN or a tailnet); before, only 127.0.0.1 loaded.
- Links in agent replies open on the first tap while a chat is loading or streaming.
- The Workspace bar and the browser bar fit a 360 dp phone: compact buttons, and Back appears only when the page has history.

## 0.1.25

- Quick agent chats appear on Home right after the app opens; before, they showed only after a visit to the Agents tab.
- Home's top bar is calmer on a phone: Networks, Settings and one More menu (⋮) with Find a device, Vaults and Stay reachable offline (a switch that says what it is doing). The Workspace is the first row of Quick terminals.

## 0.1.24

- Opens instantly: the Covey agent keeps what the app last showed (this device, paired devices and their routes, status, agent chats, usage limits and tool updates), so the app shows it the moment it opens and refreshes it behind, however often it is reopened.
- Home is compact on a phone: Workspace, Find a device, Vaults and Stay reachable offline are icons in the top bar instead of a row of buttons and a card. New Quick agent chats shows your three newest chats (on this and followed devices); a tap opens one.
- Agent replies read as one: pieces of one answer join into a single reply, each turn ends with one Copy reply button, and on a phone a long press copies your message instead of a button under every message.
- Effort levels follow the model: an agent that lists efforts per model (Antigravity, Qwen and other ACP agents) no longer shows one model's levels for all of them, and a Claude model that takes no effort shows none.
- New chat only asks for the agent, model, folder and first message. YOLO, loop, failover and questions are set in the chat; parallel agents are gone from New chat.
- Terminal agent alerts are removed: coding agents run as chats, which alert you themselves. The agent removes the Claude Code and Codex hooks Covey added (keeping a backup and your own hooks). Agents → the bell now only chooses which devices send this one their alerts.
- Workspace → Files on a paired device's tab opens the folder of the tmux pane you see there, not its home, and long folder paths drop their leading folders so the last one stays visible.

## 0.1.23

- Chat screen, compact: the message box holds a single row of small buttons (model, permissions, questions, loop, errors), icons with tooltips on a phone and named on a wide window, instead of three rows of pills. The Send button is darker, and with Keyboard decoration on, the message box and Send button light with Covey's keyboard (new "Agent chat box" switch), like the terminal window.
- Limits are monitoring, not settings: a small ring in the chat's header shows the tightest window (wide windows name each one); tap it for every window, its reset time and the chat's context.
- Loop and errors have separate settings. Loop: its message, the done signal and how Covey calls you. On errors: how many retries, Stop retrying, and whether to ring or notify when they run out (by default it rings while the loop is on and notifies otherwise). Each section can be kept for new chats on its own.
- The chat menu has icons, every setting with its state (loop, errors, failover) and Usage, and fits a phone.
- Steps (commands, files, edits, subagents) open in full without moving the chat: beside it on a wide window, in a sheet with a close button on a phone. They no longer expand in place and jump.
- Laptop: with no chat open, the Agents pane shows New chat with every agent and its sign-ins at once. Drag the sidebar's edge (and the step viewer's) to resize; Covey keeps the widths. Chats use more of a wide window, and clickable steps show the hand pointer.

## 0.1.22

- Chat screen: every limit window of the chat's sign-in shows under the message box (5h, wk, mo, coloured by what is left; tap for the reset time), taken from the device's readout when the agent does not report them as it works.
- The answer pill says Attended or Unattended, and "· device" when the chat follows the device's mode. The pills wrap instead of scrolling off the screen.
- Loop has its own sheet: the message sent after each turn (not only "continue"), how the agent says it is done (a LOOP-DONE: line, the .covey-loop-done file or `covey chat loop-done`), and how Covey calls you then: Ring until I look repeats the alert tone until you see the notification (Android: its own "Agent loop needs you" channel, pick its tone), or Notify once. Set how many times a service error is retried (off to 20), stop a pending retry from its banner, and keep the settings for new chats.
- Your messages stand out: an accent-tinted, outlined bubble; on the Circuit theme the agent's replies sit on a card instead of the backdrop.
- The book button in a chat opens its instruction files (AGENTS.md, CLAUDE.md, …) with their text, and its MCP servers with their tools listed.

## 0.1.21

- Codex updates work again on a device whose terminals use a Covey sign-in: Covey's updater no longer runs `codex update` inside that sign-in's folder, where Codex could not tell how it was installed.

## 0.1.20

- Antigravity's usage limits say "not signed in to Antigravity here" when that device has no Antigravity sign-in, instead of a line of Antigravity's own log output.

## 0.1.19

- Usage limits are read only by the device that runs the agents: every two minutes while any device shows them, and every device gets that one readout, so watching from several devices no longer runs the agents' usage checks several times. A device showing another's limits updates by itself as soon as that device reads them again, and shows when they were read.
- A chat started from another device sends its "needs you" and "finished" alerts to that device too, even when it does not follow the device running the chat, and lists there (only the chats it started). The device running it still notifies as before; answering anywhere clears both.

## 0.1.18

- Agents tab on a wide window, closer to T3 Code: a sidebar of chats grouped by project folder with one New chat (Ctrl+N) that opens beside the list, + on a project to start a chat in that folder, and the tab's tools in the sidebar's footer instead of crowding its top.
- The chat list always shows this device's chats and those of the devices you follow, each naming its device; there is no "All devices" chip. Device chips pick whose usage limits show, starting on This device, and switching no longer shows the previous device's limits until a refresh.
- Sign in again (⋮ on a sign-in) when its token expired or was revoked.

## 0.1.17

- Agent sign-ins without aisw: sign in to Claude Code, Codex or Antigravity from Accounts & limits. Each sign-in keeps only its credentials apart; instructions (AGENTS.md, CLAUDE.md), MCP servers, skills, settings, memories, history and CLI tools stay shared on the device, and chats on different sign-ins run at once. aisw profiles are copied in once at start, so aisw can be uninstalled.
- ⋮ on a sign-in: Use in new terminals (also `covey-core chat use <agent> [name]`), Lend to my devices, Take back, Sign out.
- Borrow a sign-in from another of your devices when that device cannot sign in itself: one device holds it at a time, the refreshed token goes back after use. Wrapper commands such as `ch run --` moved under Advanced.
- A working chat shows a live line under the conversation, like the terminal: the agent's own animated glyph, what it is doing, the turn's time and output tokens so far.

## 0.1.16

- Claude Code updates on Android finish: Covey points Termux's wrapper at the version Claude's updater downloaded (keeps the old one if the new one does not start, and frees older versions of about 300 MB each), and compares against Claude's own release channel instead of npm, which lags behind it.

## 0.1.15

- Agents tab: usage bars name their model group ("wk Gem" is Antigravity's weekly Gemini limit, "5h other" its 5-hour limit for other models); tap a line for its details, what the green dot means (the active sign-in) and the bar colours. A device chip with a warning icon says why that device cannot be reached.
- "Notify this device when chats on … need you" shows under All devices or that device's chip, not under This device.

## 0.1.14

- New chat: pick each agent's model and effort before the chat starts (a chip per agent under the tiles), from the models that sign-in listed in its last chat, or type any model ID. In a work plan each agent keeps its own. The model pill in a chat still switches model and effort at any time.

## 0.1.13

- Tool updates read Antigravity's version correctly on Android (it printed a log line first).

## 0.1.12

- Agents tab: chat with Claude Code, Codex, Antigravity, Qwen Code, Gemini CLI or OpenCode on this device or a paired one, without a terminal. Replies are formatted and show thoughts, tool steps with diffs and plans. Allow or deny permissions and answer questions (pick options or type your own). Switch the model, effort and permission mode up to YOLO from the message box. Usage limits show each agent's 5-hour and weekly windows with reset times. History resumes any session an agent saved, including ones started in a terminal. On a wide Linux window the chat list and the chat sit side by side. A chat that needs you notifies you when no Covey window shows it. Terminal agent alerts moved to the bell at the top of the tab.
- Agent chats: send messages while the agent works (into the running turn, or queued for its end); type `/` for the agent's slash commands; see subagents and background tasks inside their tool card; list a chat's MCP servers and turn them on or off. Questions follow `~/.agent-mode` (attended waits two minutes, unattended answers at once with the recommended option); permissions always wait unless YOLO is on, and notifications carry answer buttons. Loop mode sends "continue" until the agent has nothing left and then notifies you. Start up to five agents in parallel, each in its own git worktree. Accounts & limits shows every sign-in including aisw profiles, starts free 5-hour windows with a tiny prompt, notifies you when a window is full again, and chats with failover continue with the next account or agent when a limit is reached.
- Agent chats: work plans list any number of agents with 5-hour or weekly limits plus an unmetered fallback; the work moves down the list at each limit, to the fallback when all are out, and back as soon as one has quota again. Several Antigravity accounts run at once (each with its own private keyring), and extra logins such as Claude through `ch run` or a separate configuration folder appear as accounts. In YOLO, the safety prompts an agent still raises are answered for you (never a removal of /, home or a top-level folder), also for Claude in a terminal through Covey's hook, which otherwise rings and alerts at once. Covey checks each agent's chat protocol after the CLI updates and notifies you if it broke; Claude Code also runs through Zed's ACP adapter. A global switch turns all warm-up pings off.
- Agent chats retry a turn by themselves after a temporary service error (overloaded/529, 5xx, "model connection was interrupted", dropped streams): "continue" after 20 s, then up to 15 minutes apart, six times, before failover or an alert. A chat on a work plan's fallback moves back on your next message too, not only in loop mode; YOLO now carries to each plan agent's own mode; Claude (ACP adapter) can use the ch login; usage bars show what is left.
- Agent chats tell you when an account cannot sign in: Antigravity's "Verification Required" reply becomes a sign-in error, and a chat with failover moves to the next account or agent. Claude's notifications, model fallbacks, denied tools and warnings, and Codex's warnings and model switches, now show in the chat; Claude's slash-command list updates when it changes mid-chat.
- Accounts & limits → Sign in an Antigravity account adds more Antigravity accounts without aisw, also on Android: open the Google page Covey shows and paste the code. Each account keeps its own keyring, so chats on different accounts run at the same time.
- Continue a laptop's agent chat from the phone: when it asks something or finishes while you are away from the laptop, the phone gets a notification (turn it on with "Notify this device" in the Agents tab). Answer from the buttons, type a reply, or Continue a finished chat with your next message; tapping opens that chat. Each chat keeps one notification, and it disappears on every device once the chat is answered anywhere. While you use Covey on the laptop, only the laptop is notified.
- Agents tab: New chat shows a compact tile per sign-in (each Codex profile, Antigravity account and login) with its 5-hour and weekly bars. Tap tiles to pick several agents in order, and long press, right click or ⋮ to make one first in line or the fallback; more than one makes a work plan. Usage limits shows one compact line per sign-in; tap the header to fold it into a single line.
- Agent CLIs no longer update themselves. Covey holds Claude Code, Codex (every profile), Antigravity, Qwen Code, Gemini CLI and OpenCode, and the Agents tab shows a compact "2 updates · waits for unmetered Wi-Fi" line per device. Updates install by themselves only on an unmetered network (Settings in that sheet takes your free Wi-Fi names), never while a chat uses that agent. When a paired device on the same network already has the newer version, Covey copies it from there instead of downloading, and checks it before swapping it in. Update now, skip a tool or turn it all off from the sheet.
- Agent chats: copy any prompt or reply with its copy button (on hover with a mouse), or the whole conversation from the chat menu.
- Agent chats on a Codex sign-in whose configured model its plan does not offer switch to the plan's default model instead of failing every turn.
- Covey no longer shows "Another operation is active" at start on Linux: the app's calls to the Covey core now wait their turn.
- A new built-in Terminal also installs `ncdu`, the disk usage browser. On an existing Terminal, run `pkg install ncdu`.
- Settings → Local ADB keeps Android's adb on 127.0.0.1:5555 for the built-in Terminal, so `adb devices` and `flutter run` work on the phone itself, also after Wi-Fi drops. Pair once by typing the Wireless debugging code into Covey's notification; after the first connection, reboots reconnect without opening Settings (Wi-Fi needed once per boot, or the opt-in Root feature Local ADB without Wi-Fi). Off by default.

## 0.1.11

- tmux tabs keep the prompt you typed instead of showing `<task-notification>` when a coding agent's background task reports back; the tab's check icon already says it finished. Covey's Claude hook now records your prompt on the tab, and an update clears labels left by the old behaviour.
- Home's Terminal row on Android no longer shows traffic while nothing in the terminal uses the network: protocol overhead and the app's own downloads (such as the Termux bootstrap) are left out. Totals line up at the right edge whether or not a row has a dot.
- Claude's `⏵⏵ bypass permissions`, `✳`, `✻`, `⎿` and similar symbols no longer show as boxes in the terminal: Covey bundles a small symbols font for what JetBrainsMono lacks.

## 0.1.10

- The built-in Termux's tmux bar gives every tab a state icon in a filled circle: coding agents show waiting, working, finished or error, and ordinary commands get their own icon too (editors, pagers, ssh, top, package downloads, sudo, or the program's first letter), with a tick when a program finished in another tab. The right side counts agents per state. Updating Covey rewrites the tmux settings, and a running tmux picks up the new bar at once.
- Home's Covey traffic card folds SSH into the Terminal row: its bytes, rates and the dot for an SSH shell, command or tunnel with another device now show there, and a session is listed once. On Linux without root the row totals SSH only (marked +).

## 0.1.9

- Find a device: ring, notify or vibrate a paired device from its Devices page (Find) or from Home → Find a device. Ring plays the alarm at full volume even on silent, and any hardware button on the phone stops it. A dozing phone is woken through the relay's push first.
- Android: Covey now installs as com.termux, and its built-in Termux uses Termux's own folders, so packages from the Termux repositories run unmodified. It replaces the official Termux app (both cannot be installed together). Move from the old app with Back up Covey data and Back up Termux Home, then restore both in the new one. Why: docs/WHY_COM_TERMUX.md.
- shudo runs a command as Android's shell user (ADB rights) from Termux, through Shizuku or Root, and Android programs started from Termux no longer receive Termux's libraries.
- Settings → Diagnostics → Developer mode: this device's Termux and paired devices with Terminal and commands can read Covey's logs and errors, list what is on screen, tap, type, scroll, go back and take screenshots (covey dev), in release builds too. Home shows a reminder while it is on.
- Settings → Data → Protect from uninstall keeps Android from uninstalling Covey (and its Termux and code) until you turn it off. Android 10 and later also ask whether to keep Covey's data when it is uninstalled.
- Home has a compact Covey traffic card again, counting only Covey's own traffic (never the whole device's): tsnet, Covey, Terminal, File transfers and SSH on separate rows, switchable to Transport (Direct, relay, Tailscale, WireGuard) or Link (Wi-Fi, Ethernet, Mobile data…), with totals for the last 24 hours or 7 days. Green or amber dots with an arrow show SSH, Remote desktop and File transfers in use now, by a paired device or by this one, and Terminal when an SSH shell or command session runs with another device; the separate SSH card is gone. Tap Terminal to see the programs using the network now. A transfer still appears on Home while it runs. Stay reachable offline is now one compact row.
- Covey is open source under GPL-3.0-or-later.
- A fresh install starts with the Circuit theme.
- Termux in Covey now runs exactly like the Termux app: Termux's own termux-exec instead of Covey's path shim, no LD_LIBRARY_PATH, apt's normal configuration and unmodified OpenSSH programs. Scripts without a #! line (such as some package installers) and Java/Kotlin tools now work. Shell settings are rewritten once after the update.
- Restoring a backup made with `covey app-backup create` (which carries no app settings) no longer leaves the agent and Tailscale switched off afterwards.

## 0.1.8

- The terminal uses JetBrainsMono Nerd Font (Regular, Bold, Italic and Bold Italic), the same font as a typical Alacritty setup, in place of MesloLGS.
- Keyboard decoration now also lights the terminal window's border, in step with the keys. Settings → Keyboard decoration → Terminal window turns it off.
- The terminal window lines up with the keyboard's outer keys, its border is as thin as a key border, and its background is a little more transparent.
- The built-in Termux's tmux shows a compact status bar with its windows. The bar sits right on the window's bottom edge, with no empty row under it.
- fastfetch shortens a long kernel name so it stays on one line.

## 0.1.7

- No more approving networks: every Wi-Fi, Ethernet, hotspot and USB link is used for direct connections as soon as it appears, and Tailscale, WireGuard and the relay need no separate consent for SSH, files or sync. The "approved LAN", "Allow remote route", "Remote sync routes" and "Recover on Wi-Fi" switches are gone. Networks → Links still lets you pick the link Covey prefers. Pairing, per-device access and the SSH grant are unchanged.
- A terminal to a paired device reconnects by itself when its connection drops (Wi-Fi change, doze, relay restart) and attaches the same tmux session again. It retries only a connection that had worked, backs off to a minute and stops on Ctrl-C.
- Android: Home → Stay reachable offline keeps the phone awake for the local network while no network has internet (no push can wake it then). With internet the phone dozes and wakes for the app, a push or a connection.
- Install over SSH → Ghost mode (agent only): a Linux machine gets only the agent as a systemd user service, no app or panel icon, gives this device every access and joins all your relays, so nothing needs approving on its screen.
- A paired Linux device upgrades its agent over the connection you already have (direct or Covey relay), with no SSH login: Software → Upgrade agent sends this app's build, checks XXH64 there and waits until the agent runs it. Its ⋯ menu installs the desktop app from a Linux computer, switches the device to ghost mode, or gives this device full access.
- Agents tab: tap Get alerts on a paired device that gave this one Terminal and commands, and it sets up Claude Code and Codex itself, with no command to run. Only subscribed devices get alerts; Pause stops them without unsubscribing. The tab shows each agent there as waiting, working, done or failed. A waiting agent shows its question and numbered choices: tap one, type an answer or press Esc, and it goes into that agent's tmux pane. Android alerts carry the same choices as buttons plus an inline Reply, and a dozing phone is woken through the relay push.
- Wake on demand: the phone stays awake 5 minutes after the last connection (was 2), and direct LAN, Tailscale and WireGuard connections count, not just the relay. While it is awake Covey holds the CPU so Doze cannot freeze a transfer or session half-way.

## 0.1.6

- A prompt box in the terminal bar: type or dictate a multi-line prompt, then Send pastes it into the pane as one message and presses Enter. The draft stays until you send it.
- Agent alerts: covey notify install claude (or codex) makes Claude Code and Codex tell your other devices when they need input or finish, while you are away from that tmux session. Phones show a notification that opens a terminal to that device; Linux shows a desktop notification; Home lists recent alerts.
- Wake on demand (Networks → Relays) closes idle relay connections after two minutes by default. With Google Play services and a relay that supports push wakes, Covey briefly keeps the CPU awake after a push so the relay can reconnect during Android Doze. Direct TCP stays available on approved LANs while Android accepts incoming Wi-Fi connections.
- Pairing in the app starts with every service off on both devices. Turn on files, the terminal and the rest on the device's page under Access. The relay level is kept as the invitation set it. Devices installed over SSH, with no screen to turn things on, keep the earlier defaults.
- Android: a new Termux finds the two or three fastest up-to-date package mirrors for your network, removes the other mirror definitions and points pkg and apt at them. It then upgrades every package before installing the default tools. An existing Termux picks its mirrors once at the next update.
- Terminal: a finger on the screen scrolls, even after a long press, and never starts a selection that tmux cannot copy. In tmux copy mode, including a tmux over SSH inside Covey's tmux, a strip names the keys: h j k l to move, v or Space to select, y to copy to the phone, q to quit, and how to paste.
- Covey keyboard: holding a key repeats it everywhere in the app, letters included (hold j in copy mode to keep moving down). Modifiers, Enter, Esc and the space bar do not repeat.
- Terminal clipboard (Ctrl ↗): opening it adds what other apps copied, and pasting an entry also puts it on the phone's clipboard, as a bracketed paste.
- Tapping a device under Quick terminals opens its terminal straight away. The device page opens only when the device cannot be reached or offers no SSH, to find a route or say what is missing.

## 0.1.5

- On Linux, terminals open in your own tmux: a new window in the session you are using, or a terminal window attached to it when none is open. Settings → Desktop turns this off or picks the terminal program.
- ssh NAME reaches a paired device through Covey without Tailscale. Each device sets its own SSH name under Networks → Services → SSH, a name you set on this computer stands in until it does, and Covey warns at start when two devices share one. On Linux, covey ssh NAME and NAME.covey always use Covey.
- Android: a browser pane above the terminal, hidden, split or large, which agents in Covey's Termux can drive over Chrome DevTools Protocol when you allow it.
- Android: Open Files beside Termux to browse the active tmux directory and jump to other pane folders. Open in Termux takes you back from a local or shared remote folder. Remote workspaces use Agent SSH and require browse and terminal access on the peer.
- Set independent RGB wave and shine directions in Keyboard decoration, including left to right, vertical and diagonal sweeps.
- Android: terminal and folder icons share one toolbar with Back and the terminal controls. The Files view uses the same row for its actions.
- Android: first launch after an update refreshes the existing Termux setup. Fastfetch uses Android's compatible media libraries so its startup banner loads.
- Android: the terminal browser uses Covey keys for page inputs without raising Android's keyboard, offers scaled resolution presets, and can fill the screen in portrait or landscape at the screen's own resolution with the status bar kept. The eye button auto-hides the browser bar in the split pane and in fullscreen.
- The Agents tab is gone, with its agent host, T3 Code gateway and agent alerts. The update deletes what it left on each device (Covey's own agent tools, often hundreds of MB). Coding agents still run in Covey's Termux.
- Android: the Home Termux button is now Workspace: terminal tabs, Files and the browser in one place.
- Android: the browser pane belongs to this phone's terminal and shows on local tabs only. On another device's tab it steps aside and the page keeps running. With agent control on, an agent can start the browser with no pane open; a dot on the browser button says a page is running, and opening the pane shows it.
- After an update, Covey finishes it on screen before it opens: Finishing the update lists each step, including carrying Termux forward on Android, and a failed step can be retried or skipped until the next launch. Nothing from an update runs unseen in the background any more, except on a Linux computer where no app is ever opened.
- A terminal opened on a paired device joins the tmux already running there, in the session you used last, instead of a separate one only Covey could see. With no tmux running it starts the default session (0 on Linux, main on Android), and a Linux session it starts survives restarts of the Covey agent.
- Android: in Files, the folders of your tmux tabs sit in their own group below Internal storage, Termux Home and Recycle Bin.

## 0.1.4

- A phone sharing its connection over its hotspot serves that hotspot directly: devices on it connect over Wi-Fi hotspot instead of the Covey relay, whichever phone is the hotspot and whatever its subnet. Covey asks Android which links it is tethering instead of guessing interface names.

## 0.1.3

- A phone that shares its connection with a computer over USB tethering talks to that computer directly over the cable, and Home shows USB tethering instead of Covey relay.
- A phone on mobile data stays reachable through the relay while Covey is in the background, and Covey restarts its agent if the phone stops it. Home shows Not reachable when no route answers.
- A Linux computer no longer writes a sudo entry to its system log each time a paired device checks it.

## 0.1.2

- A phone hosting the hotspot stays on the Covey relay, Tailscale and WireGuard over mobile data. Before, its agent was tied to the hotspot, which has no internet, so devices on mobile data saw it as Route unverified.
- Your relay owner now gives its relays to devices it approves that were paired by code, Nearby or an introduction, so they can be reached through the relay too.
- Home tries the relay when a device's saved direct route is gone, for example after you switch to mobile data, if that device allows route fallback.

## 0.1.1

- Home opens your two most-used remote terminals and shows each device’s verified connection, battery and shared Covey agent activity. Devices shows battery levels reported by paired Android and Linux devices.
- Quick terminals prefer a verified local connection in Automatic mode, including when both devices are on the same hotspot.
- Screens open with what they last showed and refresh quietly. Progress appears for something you start, such as connecting, saving a change, a transfer, a backup or a restore. Agents stays ready behind the other tabs.
- Home shows the batteries of your other devices and leaves this device’s battery to the status bar. An app update now replaces an older Covey engine left from before the update, which had kept battery levels from appearing.
- The battery icon shows a bolt while a device charges and a plug while it is plugged in but not charging, such as when it is full or held by a charge limit.
- Rejoining a Wi-Fi you approved for Direct TCP, such as a phone hotspot turned off and on, keeps Direct TCP. Devices on it no longer show Route unverified until the link is approved again.
- Bulk download moved into Files: open a device's folder menu and choose Download (resumable, TAR). Device details no longer repeats the device's folders.
- Keyboard breathing keeps a faint outline, reaches a brighter peak and lets you choose the breathing color.
- The Covey icon is now a covey of machines, a screen and a phone behind a terminal, with colors for each theme. It fits round, squircle and themed launcher icons.

## 0.1.0

- When two devices are already connected over a peer or local Wi-Fi hotspot, the device's **Connections → Wi-Fi Hotspot** card reports that active hotspot connection instead of offering to start a 5 GHz hotspot.
- Keyboard decoration is now in **Termux & Keyboard Settings** instead of Global Settings.
- Keyboard breathing, RGB key borders, and shine all match the normal keycap border thickness and color styling without thick borders or washed-out white shine.

## 0.0.19

- Android 16 system Wi-Fi hotspots (including interfaces such as `wlan2`) are recognized in Networks → Links, with interface-name detection retained for earlier Android versions.
- Same-hotspot Wi-Fi links ignore Android's metered flag and work automatically for Direct TCP without metered-connection prompts or labels, and **Recover on Wi-Fi** replaces **Recover on unmetered Wi-Fi**.
- Per-device permission (**Allow internet, relay and mobile data for transfers**) remains required for Tailscale, Covey relay, and cellular bulk transfers.

## 0.0.18

- Fixed double underlines on the shared Covey keyboard in dialogs and other text fields.
- Agents keeps this device selectable by name when its local agent is unavailable. Retry keeps your host selection, and Android offers a shortcut to the agent settings.
- On Android, Agents can reach the local gateway while Covey is open without an approved network link or USB debugging. Host discovery can also run while another Covey operation is in progress.

## 0.0.17

- Covey uses the same Unexpected keyboard and flick gestures in Agents, other text fields and terminals. RGB, breathing and shine light each key border. Breathing follows the theme accent, and shine mixes that accent with white.
- New agent sessions start in the selected device’s home folder. In chat, change the model and effort when the agent supports them, resume a saved session without sending a message, and check the provider’s five-hour and weekly usage when available.
- Chat keeps its position while reading earlier messages, follows the latest reply as the keyboard opens, and lets you stop a turn while it waits for approval.

## 0.0.16

- Keyboard decoration: Settings → Keyboard → Keyboard decoration adds an RGB glow around the keyboard, an RGB backlight wave across the keys, breathing in the theme colour (or rainbow or white) and a shine that sweeps from the top left to the bottom right, with speed, brightness and thickness. It can be set separately for the text-box keyboard and the terminal keyboard, and is off until you turn it on.
- Back, by button or swipe, now closes an open keyboard first instead of leaving the screen or Covey. In the terminal it hides the terminal keyboard; the next Back leaves.
- The status bar and Covey's notifications show the Covey mark instead of a Bluetooth or generic icon.
- AMOLED theme: a new slider sets how much of the screen height the side lines cover.
- Agents: Covey can start Claude and Codex through the same command your terminal uses (Manage → agent → Launch command, suggested from your shell), so a proxy or sign-in wrapper works and Claude no longer says "not logged in". Sessions started in a terminal or another app appear under "Open elsewhere" and "Earlier sessions" and can be continued in Covey with their history. The agents list no longer fills the screen: status is behind a button, and only agents that need attention show a row.
- Device page: each action appears once. Connection details and Stop link share one card, the speed test sits on the handshake row, and the per-folder cards are one Bulk download list.

## 0.0.15

- Terminal, Remote desktop and Agents no longer stream to a screen you cannot see. Terminal output waits while another tab is open or Covey is in the background and appears when you return (shells and SSH keep running, and bells still ring). A remote desktop viewer in the background pauses the other computer, which stops sending picture, sound and pointer and resumes with a fresh picture. The Agents list stops while a thread is open. Notifications and alerts still arrive.
- Agents: the tab keeps working after the agent restarts (an update, Restart agent, or Android restarting it) instead of refusing every request until Covey restarts. A thread's menu can end its session, which frees a place when a device runs its maximum of agents, and change its permission mode. Retry works after a failed connection, and the broken "Copy web app link" is gone.
- The "Allow … to SSH into this device" switch now works for devices with their own access grant or tag rules, instead of snapping back. Network settings has a Covey relay switch, and the Covey relay card follows it. On Linux the Direct TCP card shows when it is listening. A device page no longer offers ADB over USB or hotspot hosting when those connection types are switched off, and explains when Agent SSH is off.

## 0.0.14

- Pairing can use Covey relay as its route (Scan or enter invitation → Connect via). Removing a device also withdraws its relay access, and a device the relay already serves needs no second approval for files or speed tests.
- Android: the phone comes back online by itself after a restart, an update, or when Android restarts Covey in the background. Screen sharing also keeps working then; Root and Shizuku phones never show a consent notification.
- A device page says why Remote desktop or Terminal is unavailable on the other device (screen sharing off, Agent SSH off, or the computer's own reason such as no Wayland session) instead of a greyed-out button.
- Networks: the first segment is now Services and holds the Covey agent with "Stay online in the background", SSH, and Screen sharing (moved from Settings). The theme picker moved from the top bar to Settings → Appearance. Devices → Access brings Groups and Tags & rules together, and a device's Access card shows its relay level on the relay owner. Root and Shizuku features list what they do on their own.
- Vaults: moving or deleting a folder can no longer damage another folder, even in a damaged vault; changing a passphrase now makes the old one stop working; nothing is ever written over an existing file; a vault cannot be imported into itself or exported into its own folder.
- Folder sync: a destination holding a single file is protected like any non-empty folder, and changing a folder's exclusions no longer blocks its next sync.

## 0.0.13

- Android: the permissions setup now starts with Unrestricted battery use, so Android does not freeze Covey in the background. On Vivo/iQOO, Xiaomi/Redmi/POCO, Oppo/Realme/OnePlus, Huawei/Honor and Samsung it also opens the maker's own auto-start/background page, which Android cannot report on its own.

## 0.0.12

- Linux: Covey opens its port (TCP 8731) in the firewall for every address and interface, not only the subnet the computer was on at install time, because a phone changes address all the time. It handles ufw, firewalld, iptables and nftables, runs when the daemon starts if no password is needed, and otherwise Home shows one "Open port" button that asks for your password once. Install over SSH does the same on the target (on by default). `covey-core firewall status|open|close` does it from a terminal.
- A device that cannot be reached directly now shows "Connecting…" while Covey tries the relay and other routes, instead of a failure message. Direct Wi-Fi attempts give up after 3 seconds instead of 8, so the relay takes over sooner when a firewall drops the connection.
- "Terminal and commands" is now just "SSH" in a device's access list. Files and Remote desktop stay greyed out until the device answers. A refused or timed-out SSH attempt says why.

## 0.0.11

- Device groups return as placement groups: Normal devices (Owner), Support and Hidden, plus groups you make in Devices → Groups with the access you choose. Every new device (invitation, nearby, install over SSH, introduction, SSH-only host) is placed in a group when it is added, and a device's page can move it later. Hidden devices sit under a collapsed tile.
- Pair through a device you already trust: if X is paired with your phone and the phone with your laptop, open X on the phone, choose Pair with my other devices, and X and the laptop pair with no new invitation. It needs the new "Introduce my other devices" access (Owner devices have it). The phone's access is the ceiling for what each gets, introductions cannot be passed on, and the phone can take one back.
- Install over SSH decides everything up front: the group, whether the Covey desktop app and its panel icon go on a Linux target (off by default, so a VM gets only the daemon), the relay and the tag. Nothing is asked on the target.
- The Linux agent service now restarts after any exit and migrates its own state when it starts, so the daemon, not the app or tray, is what keeps the computer reachable. Opening the app starts the service if it is installed but stopped.
- Upgrades carry state forward from any older version: each release's changes are recorded step by step, so going from 0.0.9 straight to 0.0.14 runs every step in between, and a fresh install runs them on empty state. Database schema upgrades from the oldest versions now chain correctly.
- The Covey keyboard stays closed while a physical keyboard is attached and returns when it is removed.
- A used invitation code closes itself on the inviting device, and a stale "invalid invitation" notice no longer stays after a good pairing. Nearby and group prompts show a short device ID so two devices with the same name can be told apart.

## 0.0.10

- Linux: Settings → Window title bar. Turn the bar off on a tiling window manager. With no choice made, the bar is hidden on sway, i3, Hyprland, niri, river, bspwm, awesome, qtile, herbstluftwm, xmonad and dwm, and shown elsewhere.
- Tags & ACL rules: the "Rules for tagged devices" card and its switch are gone. Rules apply as soon as one exists; with none, devices keep their usual access. The Trusted tag rule button sits with the rules.
- Files: the file manager no longer flickers when it opens (seen with the Circuit theme): its panes fade in once the first listing is ready, and the loading bar no longer shifts the list.

## 0.0.9

- Each paired device now lists its Covey relay route next to Wi-Fi and Tailscale when the relay is on here and the other device answers through it. Automatic tries direct Wi-Fi or LAN first, then the relay, then Tailscale, then WireGuard. Sending file data over the relay still needs the device's "allow internet, relay and mobile data" setting.
- Background downloads on Android fall back through the relay too, before Tailscale.
- Relays → Set up as owner now stops with a clear message, and keeps nothing, when no relay accepts this device as its owner. Before, it saved a fleet that no relay knew.
- Agents → Manage has a "Share with paired devices" switch. Turning it on switches this device's own agent host on, so a paired phone no longer tells you to run T3 commands on the laptop; it says which device has to share, and nothing has to be typed.
- Open a paired device to see and change what it may use on this device: files (off, browse, or browse and download), remote desktop (off, view, control), terminal and commands, agents, Quick Share, folder sync, and under More: Termux files, agent actions, link setup and alerts. Allowing the terminal allows running commands. Changing a row decides for that device alone.
- Device groups are gone. Tags label devices and ACL rules say what a tag may use; a device with no setting of its own follows them. Any group you had became a tag on its members, and rules that named it now name the tag. The Devices screen button is now "Tags & ACL".
- Linux laptops and servers that share agents install a private Node.js and the ACP adapters themselves; Termux and Android install what they need there. T3 Code is still optional and installed by you.

## 0.0.8

- Networks → Relays: a paired device that has not been approved yet waits in its own card with one-tap Approve as limited / trusted. A device that is waiting now names the device that approves it.
- Several relay owners: in Networks → Relays → Owners, an owner can make another device an owner by its device ID, or remove one. Owners approve devices and see every device on the relays, but never pair with each other.
- Agent alerts come only from agents you started in the Agents tab, or opened there at least once, and only to devices that have set up agents. Mute any agent from its menu.
- The Agents tab sends no live logs while it is closed or the app is in the background, and a long conversation opens with its latest messages and loads older ones in pages.
- Devices: the list refreshes by itself while the tab is open, so a device that finishes pairing from elsewhere appears without a manual refresh.
- Every old product name is gone from commands, files, services and the app, and the wire names changed, so every device must run this version. Reinstall rather than update from 0.0.7.
