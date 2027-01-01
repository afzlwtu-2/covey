<div align="center">

<img src="docs/branding/covey-icon-512.png" width="128" alt="Covey icon">

# Covey

*Your devices, moving as one flock.*

**Private, zero-cloud file transfer, sync, remote desktop, terminal, encrypted vaults and sharing across your Android phones, Termux and Linux machines.**

[![CI](https://github.com/afzlwtu-2/covey/actions/workflows/ci.yml/badge.svg)](https://github.com/afzlwtu-2/covey/actions/workflows/ci.yml)
[![Release](https://github.com/afzlwtu-2/covey/actions/workflows/release.yml/badge.svg)](https://github.com/afzlwtu-2/covey/actions/workflows/release.yml)
![Platforms](https://img.shields.io/badge/platforms-Android%20%7C%20Linux%20%7C%20Termux-00e5ff?style=flat)
![Core](https://img.shields.io/badge/core-Go%20%2B%20Flutter%20%2B%20Kotlin-1f2937?style=flat)
![Security](https://img.shields.io/badge/security-TLS%201.3%20mTLS%20%2B%20Ed25519%20%2B%20XXH64-10b981?style=flat)

**[Install on Ubuntu, Arch or Android](#installation--quick-start)** · [Newest release](https://github.com/afzlwtu-2/covey/releases/latest)

</div>

Covey turns your own devices into a fast, private, cryptographically verified peer network. Browse approved directories, stream gigabytes over direct Wi-Fi/LAN with **XXH64** verification, open an interactive SSH/PTY shell over mTLS or Termux, give CLI agents in Termux a browser they can drive, share files and text via Quick Share, and coordinate Git-aware folder sync — **without uploading your data to third-party clouds, forcing root, or punching open untrusted ports**. When devices are on different networks, an optional **self-hosted covey-relay** reaches them over mobile data.

Covey works on every Android tier: **Root** (Magisk/KernelSU), **Shizuku** (no root, ADB-level access) or **Standard** (no root, no Shizuku). Root and Shizuku add silent installs, background Termux, input injection for remote control and screen capture without a prompt; Standard keeps the full app usable. It is a self-hosted, open-source alternative to KDE Connect, LocalSend, Syncthing and AnyDesk for Android ↔ Linux.

---

## Screenshots (AMOLED & Matte Themes)

> Click any thumbnail below to view the full-resolution screenshot.

<table>
  <tr>
    <td align="center">
      <a href="docs/screenshots/amoled-home.png">
        <img src="docs/screenshots/thumbs/amoled-home.png" width="175" alt="Covey Home screen in Cyber Cyan AMOLED theme" />
      </a><br />
      <sub><b>AMOLED · Home</b><br />Live traffic &amp; SSH status</sub>
    </td>
    <td align="center">
      <a href="docs/screenshots/amoled-overview.png">
        <img src="docs/screenshots/thumbs/amoled-overview.png" width="175" alt="Covey Device Overview in AMOLED theme" />
      </a><br />
      <sub><b>AMOLED · Device Overview</b><br />Route picker, Terminal &amp; Files</sub>
    </td>
    <td align="center">
      <a href="docs/screenshots/matte-home.png">
        <img src="docs/screenshots/thumbs/matte-home.png" width="175" alt="Covey Home screen in Matte Paper theme" />
      </a><br />
      <sub><b>Matte · Home</b><br />Custom Matte Paper canvas</sub>
    </td>
    <td align="center">
      <a href="docs/screenshots/matte-networks.png">
        <img src="docs/screenshots/thumbs/matte-networks.png" width="175" alt="Covey Networks hub in Matte Paper theme" />
      </a><br />
      <sub><b>Matte · Networks</b><br />Agent &amp; 3 SSH backends</sub>
    </td>
  </tr>
</table>

---

## Why the name Covey?

A **covey** is a small flock of birds that live and fly together and move as one group. That is what this app makes of your own devices: a phone, a laptop, a Termux environment and a desktop, each a separate bird, staying together as one private flock. Files, folders, screens, terminals and vaults move between them as if they were one machine, and outsiders are not part of the flock unless you let them in.

The app does far more than link two devices: sync, remote desktop, vaults, sharing and moving between installs, across many devices at once. "Covey" names the group rather than a single connection. It is also short, easy to say and type, and distinct from other tools in this space.

The icon is a covey of machines: a screen and a phone behind a terminal prompt, with colors that follow the selected theme.

---

## Why Covey installs as `com.termux`

Covey's Android app uses the package name **`com.termux`** (earlier builds were `com.afzaltahir.covey`). Every Termux package is compiled for `/data/data/com.termux`: libraries, scripts and configuration name that folder. Under its own name Covey had to steer the packages with `LD_LIBRARY_PATH`, a path-translation shim and file rewrites, and those settings could break Android's own programs such as `am`, `pm` and `cmd`. As `com.termux`, the paths are real, so packages from the official Termux repositories run unmodified.

Covey therefore replaces the official Termux app (both cannot be installed together), and Termux add-ons such as Termux:API do not work with it. Covey is a separate app, not Termux itself. See [docs/WHY_COM_TERMUX.md](docs/WHY_COM_TERMUX.md) for the details, the rejected alternatives and how to move from the old package.

---

## What makes Covey different

- **Your devices, one private flock.** Phones, Termux and Linux machines pair with Ed25519 identities and talk over mutually authenticated **TLS 1.3**. Pairing uses single-use QR/code invitations with fingerprint confirmation; IP addresses and mDNS names never grant trust.
- **Direct first, never cloud.** Files stream over Wi-Fi/LAN/Ethernet/USB with **XXH64** verification (`xxhsum -H1`) after every copy, resumable staging and atomic no-overwrite publication. Tailscale (app-private `tsnet`, no VPN slot), WireGuard and your own **covey-relay** are fallbacks; relayed or cellular bulk data needs per-device approval.
- **Works without Root.** Every feature has a **Standard** path; **Shizuku** and opt-in **Root** (verified live with `su -c id -u`) only add speed, silence or reach where Android allows it. The built-in Wiki documents each tier.
- **One app for everything you do across devices:** files, folder sync, remote desktop, terminal and SSH, encrypted vaults, sharing with unpaired devices, and moving between installs.

---

## What's new in 0.3.35

- **A CPU button for each chat**: **Least** lets the agent and all its jobs use the full CPU while it is free and otherwise only what is left, so your other work stays fast.
- **Covey feedback is on Home**, for every Covey, instead of in Agents and Settings.

## What's new in 0.3.34

- **The project list stays still under your pointer**: opening a chat no longer moves its project to the top, so **+** always starts a chat in the project you see.
- **Move a chat to another project** with its history, requests and saved answers.
- **Sign in to Qwen Code** from Covey, like the other agents.
- **Covey feedback for everyone**: note a problem or an idea in the app or with `covey feedback`.
- **The Linux window starts on Ubuntu 22.04 again.**
- **Missing credentials** are asked for in the chat, repositories accept a GitHub project page, and agents can open pages in your Linux desktop's browser.

## What's new in 0.3.33

- **Phones updated from 0.3.25 or older get their add-ons**: Files, Agents, Text Share and the others download by themselves after the update. In 0.3.27 to 0.3.32 they did not.

## What's new in 0.3.32

- **Only what is installed shows**: permissions, device pages, groups, Settings, Home and Android's share sheet no longer offer things of add-ons you did not install, and a paired device's page names the add-ons it does not have.
- **Local ADB** asks for Terminal to be set up first, and Covey's pairing code no longer appears together with Android's own prompt.
- **New chat never guesses the folder**: pick a project by name and path; the button says where the chat starts.
- **Restart Covey and covey-agent** from Settings, Connections or `covey agent-service restart`.

## What's new in 0.3.31

- **PIN prompts chime reliably**: ending a turn while a PIN prompt is open no longer silences its chime or clears the notification, and overlapping desktop chimes are serialized cleanly.
- **Answers panel only while busy**: plain questions get answered directly in chat when no other pending work is running, keeping the Answers panel for questions asked during active work.
- **Markdown prompts**: Markdown-formatted user prompts, queued prompt previews, and question prompts render formatted instead of showing raw `**` and other Markdown symbols.

## What's new in 0.3.30

- **Each profile shows its own AI models**: a paid Codex plan lists its own models instead of those of a free profile, and Antigravity and Qwen Code list theirs before the first chat.

## What's new in 0.3.29

- **Agents start lighter**: only Covey's own MCP server loads when a chat starts. Your other MCP servers start when an agent uses one, and each project can keep the ones it always needs ready (**Context → MCP & tools**).
- **Covey MCP is an add-on of its own**: agents in VS Code, Cursor or a terminal can use your devices, browser and files, also without the Agents add-on. Its page has the entry to copy, and keys for agents that connect by address.
- **Answers**: what you only asked is answered under your requests in the side panel, and you can mention an answer again.
- **Plugins**: updates stand first in **Settings → Add-ons**, and a plugin's data can be exported, imported or deleted with it.

## What's new in 0.3.27

- **Covey is now small, and you add what you use.** A new Covey only connects your devices; Files, Agents, Monitoring, remote terminal and desktop, vaults and more are add-ons in **Settings → Add-ons**. Devices that already have Covey keep everything.
- **Repositories and plugins**: add any repository by address and install from it, or write your own plugin in any language.
- **Connections are add-ons too**: direct LAN is built in; Tailscale, WireGuard and Covey relay are installed when you want them.
- **Export and import agents**: profiles, seats, groups and credentials in one encrypted file, or straight from an old Covey's folder.
- **Covey without a window** for servers: `covey-core self-install`. The [install guide](#installation--quick-start) covers Ubuntu, Arch and Android.

## What's new in 0.3.25

- The **Requests** panel shows each item's number, and a finished request that is opened again comes back on top, marked **Reopened**.
- Agents always see whether an answer is yours or an automatic one, and yours replaces the automatic one.
- The guard against dangerous deletes understands variables set in the same command, and says plainly when Covey, not you, refused.
- ADB connections wait for **Allow debugging** on the phone instead of failing.

## What's new in 0.3.24

- Agents can work with another agent in a **background chat** that stays out of your chat list. A button in the chat's top bar lists them, to open, keep as normal chats or delete.
- **Stop** ends only the agent's reply; its helpers keep working. **Stop everything…** names what it ends first, and **Retry now** sends a stuck request again without losing helpers.
- Dismissing an agent's question no longer looks like an answer to the agent.
- Chat tiles can open their folder in a terminal or in Files, and unlocked credentials stay open for a chat until you lock them.

## What's new in 0.3.23

- **Covey feedback** now marks fixed bugs and requests as **Done** directly on each tile (with resolution notes when expanded), lets you toggle done/reopen or delete items (with confirmation), and supports mentioning `feedback #N` from feedback tiles or via `@` in chats so agents automatically receive the full report and mark it done when fixed.
- Browser host discovery and signed-in profile copying on Linux now support **Brave Origin** (`brave-origin` / `~/.config/BraveSoftware/Brave-Origin`) in place of Firefox.

## What's new in 0.3.22

- One fixed **Needs you** button stays visible while scrolling Projects or the desktop chat list, and main-chat answers (including native question cards and direct replies when a chat waits on one item) clear linked **Needs you** items in the Requests panel across Quick Chat handoffs.
- Tapping a credential name or secret path in chat opens **Agent Hub → Credentials** and prompts for your PIN when locked; tapping a local file link opens it in its default viewer or player instead of Files.
- A pausable restart countdown with a timeout slider lets you save work, pause, or defer before Covey restarts for an update.
- Opening or clicking a chat keeps the composer mounted across live status and Requests panel updates so typing keeps focus and displays a blinking cursor on laptop and Android.
- Late answers to `ask_user` questions survive clean turn ends and automatically deliver your reply to resume an idle or sleeping chat.

## What's new in 0.3.21

- Clicking the tile for an already open chat returns the cursor to its message box and keeps the draft.

## What's new in 0.3.20

- Clicking a chat opens it with the cursor in the message box. A sleeping agent starts warming up when you type.
- Covey pauses UI animations when it loses focus. Translucent Linux windows turn opaque until focus returns.
- Project folders and chat tiles show **Needs you** while an answer or approval is pending. Agents → Covey feedback shows reports filed from any project.
- Quick Chats recover temporary folders cleared after a reboot, and the chat device stats setting stays off when you reopen Covey.

## What's new in 0.3.19

- **Delete seat** removes one seat, also a signed-out one, on every device and keeps the profile's other seats.
- Unattended chats no longer wait on "needs you" requests: Covey answers with the recommended option. It never says yes for you to real devices, installs, releases, deploys or pushes; agents use Waydroid, an emulator or the web until you answer.
- Reading usage limits takes far less CPU: chats already running are asked first, and the separate reads no longer start MCP servers for Claude and named Antigravity accounts.

## What's new in 0.3.18

- Agent Hub docs (`AGENTS.md`, `memories/*.md`, `guides/*.md`), the shared MCP server registry, and the zero-knowledge encrypted credential store now auto-sync to your Covey Server (`dubai`), verified by XXH64, so your other devices keep access even when one device is offline. Choose what auto-syncs under **Settings → Sync → Covey server sync**.
- Projects now show a direct **Secrets & env** key icon on project tiles, folder headers, and chat menus so you can view `.env`/signing files (redacted by default with an on-demand Reveal toggle) and inspect, reveal, copy, or add project credentials without going into Agent Hub first.
- Marking an item `blocked` (Needs you) in the Requests panel now immediately alerts and notifies you with the agent's question and tappable choice buttons, stays visible when the turn finishes, and accepts your answer straight from the notification.

## What's new in 0.3.17

- Unmetered Wi-Fi now lives in **Networks → Links**, syncs across devices through the Seat Hub, and feeds Covey MCP `session_start` (`network`) and `covey metered` directly so agents never rely on hardcoded Wi-Fi names.
- Antigravity (`agy`) chats' private keyring now forwards non-Antigravity Secret Service lookups, writes and deletes (such as `gh` CLI tokens) to the desktop keyring while keeping each Antigravity sign-in isolated, so `gh` and `git push` work inside `agy` chats.
- Steered Antigravity (`agy`) chats stay marked `working` across tool pauses and resumed streaming instead of dropping to `idle` on the project and chat list tiles while still running.

## What's new in 0.3.16

- Agent handoffs (manual switch, failover, quota return and fallback return) share one note that names the previous chat's ID for `chat_summary`, labels the sign-in clearly as an account name, carries the operating device across the handoff, and lists the project's detached jobs folder with any running or unfinished jobs.
- Covey MCP `session_start` lists the project's detached jobs (`~/.local/state/agent-jobs/<project>/`) with their state (`running`, `finished`, `failed` or `interrupted`), exposes `from` on handed-off chats, recovers stale-lock turns by chat ID fallback, and warns when `MEMORIES.md` exceeds its 4 KiB budget.
- Manual `/compact` refreshes the agent's open-requests list, `chat_summary` strips all Covey handoff/failover/plan/loop/lost-work wrappers, and `memory_add` avoids duplicate facts and warns when `MEMORIES.md` exceeds its budget.

## What's new in 0.3.15

- When an agent changes its model by itself, such as Claude moving to an older model after a safety check, the model button turns amber, the picker marks the model that is really answering and says why, and picking your model again switches back.
- Choosing an answer to an agent's question only marks it and stops the automatic answer; Answer sends it. The countdown has a visible Stop.
- Continue when the limit refreshes: a chat can stay on its one profile and go on with the work by itself once the usage limit has room again.
- A request that needs you can be answered where it stands in the Requests panel.
- Credential PIN prompts now reach every device subscribed to a chat and accept the PIN there without requiring an Agent Hub permission.

## What's new in 0.3.14

- Questions from agents show in full, with a live countdown to the automatic answer that stops as soon as you type or pick an option.
- Requests: everything you asked for in a project with its status, beside the chat on wide windows and as a sheet on phones. Agents keep it current through the Covey MCP; mention a request in a message to have it looked at again.
- Set the auto-compact size for one chat or for every chat on a profile.
- Covey checks for a new release again when you come back to it, not only when it starts.

## What's new in 0.3.13

- Edit workspaces from the pencil in Projects: add another workspace home such as `~/@Teresol` beside `~/@Projects`, delete empty workspaces and subworkspaces, or remove a home with its files kept. New chats belong to the workspace of the folder they start in.
- Projects shows one Quick Chat card for this device and paired devices.
- Codex chats stop repeating startup notices and read longer rules files. The Agent Hub keeps shared rules files within a size limit.
- Taking over a seat whose chat is idle on another device is no longer refused at random.

## What's new in 0.3.12

- CLI tips, offers, warnings and alerts from Claude Code, Codex, Antigravity and Qwen Code show directly in the chat timeline with clickable links.
- Quick Chat is pinned back at the top of Projects instead of Agents.
- The `covey agents` terminal UI lets you pick location (Quick chat, folder browser, search or path), device, agent, sign-in, model, effort, permissions and questions before starting a chat, switch paired devices, view Accounts & limits, open links and manage MCP servers, rules and running processes.
- Completion alerts route to the chat's starting device, stay local while Covey is active, and play a softer chime respecting system volume. Live and Send share the same high-contrast button.

## What's new in 0.3.11

- The chat composer shows the selected model's quota and uses a high-contrast Send button.
- Projects keeps older chats open when selected and clears stale rows. Refresh chats from the group header and remove chats from the row or group menu.
- Agents shares the wider chat workspace with Projects. Android can show local accounts and usage limits without a LAN connection.
- Copy multiple selected files with progress and export the selected keyboard skin as JSON.

## What's new in 0.3.10

- Open chats (app and terminal `covey agents`) follow a sign-in handoff to the chat that continues the work.
- Project chats share alert subscriptions and interaction mode. Each agent type has its own project permission mode.
- Authorized paired devices can enter a PIN for a credential requested in a remote chat.
- Home → Quick terminals → Workspace shows running detached Termux background processes on Android.

## What's new in 0.3.9

- Projects and Quick chats show background process counts. Open a chat's process list to view CPU and memory use or stop a job.
- The + on a Projects tile opens New chat in that tile's folder.
- Headless Chromium uses the GPU on Linux. Covey also fixes a busy relay loop and closes connections redirected by carrier filters.
- Agent questions and PIN requests chime in the open chat and notify when the chat is covered.

## What's new in 0.3.8

- **Retries after a service error really happen**: a chat whose agent stopped on an error such as "API Error: 424" now gets its "continue" even when the agent's process ended or Covey restarted.
- **Project tiles show background work**: a project waiting on background commands or subagents shows "Background" instead of looking idle.
- **Quick chats keep their list on wide screens**, beside the open chat.
- **Phones with Root or Shizuku stay reachable over the relay**: Covey gives itself unrestricted battery use, so Doze no longer cuts its network right after a relay wake.

## What's new in 0.3.7

- **No beeps while an agent's background work runs**: a chat whose agent waits on subagents or background commands no longer chimes "Finished" every few minutes; it chimes once when that work is done.

## What's new in 0.3.6

- **Covey chats in the terminal**: `covey agents` opens a chat on Covey's own chat screen instead of handing the terminal to the agent's CLI, so YOLO, loop, failover, queued messages and the stuck mark work as in the app. It fits a phone's 40-column Termux, with taps and swipes; the agent's own CLI is in the Tab menu.

## What's new in 0.3.5

- **Covey notices when an agent is stuck**: the same tool failing with the same error three times marks the chat ("Same error 3 times", with a Stronger model button) and is counted per model in Agent settings → Repeated failures. Claude Code in a terminal is told through a hook to stop retrying, and agents see it through the covey MCP (`session_status`, `stuck_report`).
- **`ssh NAME` to a Linux machine on Tailscale works again**: its own SSH key is kept apart from Covey's, so no more changed-host-key warning.

## What's new in 0.3.4

- **Reading holds still while the agent runs commands**: scrolled up in a chat, the text you read no longer jumps when the running-command panel shows or hides.
- **Lighter chat lists over the relay**: another device's chat list is about four times smaller (no per-chat slash commands), so lists and Quick chats keep up on mobile data, and a dropped link says so and retries instead of claiming this device's agent is not running.

## What's new in 0.3.3

- **`covey agents` stays usable with hundreds of chats**: in a terminal it opens a full-screen list grouped by folder, with working and waiting chats on top, type-to-search, folding, a Tab menu and taps and swipes on a phone; rows fit 40 columns.

## What's new in 0.3.2

- **YOLO never asks**: in YOLO, Claude Code, Codex, Qwen and Antigravity no longer stop to ask you to approve a command, attended or not (Covey still refuses removing /, your home folder or a top-level folder).
- **Tool updates on the Agents tab, this device only**: the Projects tab no longer shows update lines, and a phone no longer shows the laptop's or the other phone's updates.
- **"More seats later" per profile**: turn it off in a profile's options and its + Seat button goes away.
- **Your own chats load their history by themselves**: no "Show earlier messages" on this device's chats; older messages load as you scroll up.
- **Bug sweep**: plain error messages, no loading flashes, text typed while sending is kept, chat history survives a failed disk write, loops resume only after a restart, failed copies from a paired device fall back to a download.

## What's new in 0.3.1

- **Updates wait for background work**: Covey's agent restarts after an update only when no chat is working and no agent runs background tasks, with no time limit, and loop chats resume by themselves after any restart.

## What's new in 0.2.59

- **Less battery drain on busy Wi-Fi** (Android): Covey listens for other devices only for a few seconds while it looks for them, not for the whole length of a transfer, so office networks no longer wake the phone every few seconds.

## What's new in 0.3.0

- **No surprise CLI downloads on metered data**: Antigravity can no longer update itself while Covey reads its limits, and any CLI that updates itself outside Covey shows in red on the Projects tab (Activity in the Tool updates sheet, and the debug log).
- **Covey waits while you type**: a question is not answered for you while you are still writing your answer.
- **Calmer, more honest screens**: no "did not answer" flash when the Agents tab opens; held updates say they are waiting; the keyboard's gear key opens keyboard settings.

## What's new in 0.2.77

- **Keyboard skins**: import a keyboard look (colors, border, corner radius, animated light, key texture) as one JSON file from Keyboard decoration → Skin, or drop it into the skin folder. **Copy guide for an AI agent** gives any agent the format to write one.
- **Wing flap** now goes up and comes down like the reference keyboard.

## What's new in 0.2.76

- **Wing flap redone after a real backlit keyboard**: light sweeps up and out from Space, and keys glow from their front edge. There is also a new **Spill** key texture with lit drips.

## What's new in 0.2.75

- **One list of keyboard effects** with one direction and one light color, Rainbow wave and RGB merged into one, and a new **Wing flap** effect. Effects use the theme's color unless you pick another.

## What's new in 0.2.74

- **Seats have owners, not loans**: any device can take ownership of a seat its owner is not using (Own here), and the old borrow and return actions are gone.
- **A seat a chat uses stays put**: a seat in an open chat's sign-ins never moves to another device, even while that device is offline.

## What's new in 0.2.73

- **Antigravity profiles lent through the Hub show up everywhere**, so the phone can borrow the laptop's Antigravity seats again.
- **Delete a profile everywhere** from Profile options: it is removed from this device, the Hub and every other device, including ones that are offline until they reconnect.
- **Add profile** on the Agents tab; empty "Not signed in" profiles are no longer shown.
- **12 new keyboard light patterns, spider web and broken glass keycaps**, and text boxes that follow the keyboard's light only while the Covey keyboard is open.

## What's new in 0.2.72

- **Agents profile groups & responsive laptop layout**: Agents now supports Profile Groups (`Paid Profiles`, `Free Profiles`, custom groups, filtering, and moving accounts) and lays out cards in a 2–3 column desktop grid with Agent Hub and Seat Hub side-by-side instead of full-width stretched rows.
- **Unified Network Gateway wakeups & extended activity wake holds**: browsing files or playing buffered videos from a dozing phone wakes it automatically in the background and upgrades back to direct LAN; active File Manager (10 min), video streaming (15 min), Terminal (15 min), and Agent chats (15 min) extend wake holds automatically.
- **No "Default" labels & last-used auto-selection + `+ Seat` for Claude**: New Chat, New Project, and Switch/manage sign-ins always show explicit profile, model, effort, and permission names, auto-select your last used choices, and enable `+ Seat` across Claude and other profiles.

## What's new in 0.2.71

- **Direct seat ownership for all four providers** (Claude Code, Codex, Qwen, Antigravity): devices own seats locally, claim idle or offline devices' seats from the Hub's synced recovery backup, and sync updated tokens only when a token file changes (event-driven, no 5 s polling).
- **Hub-coordinated profiles, limits, and 5-hour warm-ups**: seats share one Hub profile across linked devices; the Hub picks one online device for limit refreshes (showing last reported limits and expiry when offline) and sends one 5-hour warm-up ping per profile.
- **UI & Markdown fixes**: inline code in Markdown messages now displays text selection highlights properly, Borrow/Lend filters are removed from Agents and pickers, and Projects uses New project as its primary action.

## What's new in 0.2.70

- A device keeps a seat until another device requests it. Agents shows shared profile limits and coordinates one five-hour warm-up across the profile's seats.
- Quick chats stay in Agents, and New chat can use a seat this device already holds.
- On mobile, older messages from another device load in batches as you scroll up.

## What's new in 0.2.69

- Covey saves the first message before starting the agent, so you can recover the full text if startup fails.

## What's new in 0.2.68

- **Immediate Hub ownership and Antigravity handover**: Antigravity seats strip stray local keyring entries and clear idle desktop duplicates on move; new sign-ins hand over to the Hub right away so the Hub owns them and the signing device borrows them; redundant local signed-out defaults stay hidden when the Hub already serves that agent.
- **Android APK updates recover own-UID orphaned agents** without Root or a phone restart.

## What's new in 0.2.67

- **One Agents Hub**: no device pickers in Projects, New chat or New project; the Agents tab lists the Hub's seats with their limits and a "Use here" button to borrow any of them. The Hub never runs an agent program, so providers never see its address.

## What's new in 0.2.66

- **Projects stay where you worked**: a project you worked in recently stays near the top after its chats finish. **New chats start on the last model and effort** used with each agent sign-in.

## What's new in 0.2.65

- **Seat Hub**: one device (a Server Agent such as dubai) owns and lends your agent seats; the Agents tab shows its accounts, other devices borrow, hand new seats to it and return idle ones, and an optional backup device takes over while it is down. Signed-out and API-key sign-ins no longer show as seat #1. The relay now runs inside the Server Agent.

## What's new in 0.2.64

- Workspaces are only the **@ folders directly in ~/@Projects**, subworkspaces only the @ folders directly in a workspace; other @ folders (gymfi/@BE) are plain folders. Names show without the @ (Firm, Firm/Abc).

## What's new in 0.2.63

- The folded **Usage limits** line in Projects fits a phone and counts used-up accounts first.

## What's new in 0.2.62

- Under each agent reply: **Read aloud** just that reply (tap again to stop) and **Select text**, which opens the whole reply as plain text so code, tables and lists can be selected and copied.

## What's new in 0.2.61

- **No warm-up for an account with no quota left** (5-hour, week or month); such accounts **sort last and show dimmed** in Agents, Limits and New chat.

## What's new in 0.2.60

- **Search** in Projects and Agents; **compact Agents cards** with warm-up and alert switches behind the tune button.
- Antigravity's **other models** limits are hidden everywhere behind one **eye** button; the Projects Limits panel shows **one row per account**.
- **New project** (Projects tab): device, workspace (`~/@Projects`, its `@` folders, or a folder you add such as `~/@Teresol`), optional subworkspace and name; Covey creates it with Git and opens a chat.
- **Agents of your other devices** in the Agents tab, and any device with Terminal and commands can borrow a signed-in seat (the lend switch is gone).
- **Warm-ups**: one ping per account, laptops first, borrowed seats last; never for signed-out sign-ins, accounts without a 5-hour window or a used-up week.
- The chat box and Send button **breathe with the Covey keys** again.
- A Covey server is now a **Server Agent**: a full Covey agent with no screen, listed in **Devices** as Server Agent. Terminal, files, Projects and Agents (accounts, seats, chats running there) work on it like on any device; its 5-hour warm-ups stay off until you turn them on for an account. Install over SSH → **Ghost mode** → **Server Agent**; **Also relay for my devices** makes it your relay too.

## What's new in 0.2.58

- A chat no longer **shakes while you read further up** as the agent writes: the text stays still, and the chat follows new lines only when you are at the bottom (laptop and phones).

## What's new in 0.2.57

- **Covey server**: install over SSH → **Ghost mode** → **Covey server** makes a headless agent that holds your agent seats while your laptop is off. It never runs agents, warm-ups or limit checks. **Also relay for my devices** makes it your relay too, so no separate relay program is needed.
- The relay runs inside covey-core (`covey-core relay-serve`, same protocol and push wakes); `covey-core server setup|status|off` manages it on a server.
- The **Install over SSH** dialog fits narrow phones: the port, group list and Password / SSH key choice no longer clip or wrap.
- Agents' **background work survives between turns**: Covey keeps the agent alive while background shells or subagents run, updates wait for them, and work that stops anyway is reported (time, reason, tasks), alerted and handed back to the agent with your next message.
- **Remote chats** open with their last 30 messages to save the other device's data; tools (MCP servers) get time to clean up when an agent stops.

## What's new in 0.2.56

- A fifth tab, **Agents**, sits beside **Projects**: **Quick chats** (no project folder) with **New**, the **Agent Hub** (rules, memories, MCP servers, credentials) and your agent accounts. **Projects** shows only project folders and their chats.
- **Seats**: one card per agent account with the limits its seats share. **+ Seat** signs in to the same account again, so you can lend one seat and keep using another. Tap a seat to use it in terminals, lend it, **Move** it to another device, **Return**, **Keep** or **Hand** it to a third device; moves are parked until the receiver confirms, and are retried or cancelled safely.
- A Covey server can be a **cloud holder**: it stores and hands over seats but never runs agents, reads limits, warms up or refreshes tokens.
- **All / Here / Lent / Borrowed** filters replace the Paid/Free/Borrowed groups; agent questions, warm-ups, failover and logins moved to **⋮ → Agent settings**. Limit bars no longer run past narrow screens.
- Agents start with one Covey MCP call (`session_start`), read earlier chats (`chat_summary`), wake sleeping phones, check credentials (`credential_check`) and toolchains (`env_check`); the browser tools are one `browser` tool, and `covey hub lint` checks the shared agent rules.

## What's new in 0.2.55

- Fixed the **Wake** (`⚡`) icon showing on Linux laptops and already-online peers: Home and Devices now show `⚡` only for sleeping/unreachable Android phones and a clean **Refresh** (`↻`) icon for Linux/desktop peers and live devices.
- Moved all **Covey keyboard settings** (layout, sizing, haptics, sound, voice typing, decoration, and key/gesture mappings) to **Global Settings → Keyboard** and enabled the **Settings gear** (`↘`) on the `123+` key in every text box app-wide.
- Fixed per-process traffic visibility across **Terminal**, **Agent chats**, **Covey app**, and **Covey VPN / process proxy** gateway modes (non-root PID resolution + live/recent gateway flow tracking, `bytes_acked` support, Linux `covey-net-*.scope` & agent children, and live active process lists in both **Process network** and **Terminal traffic**).
- Kept **Last handshake** fresh while actively viewing a hosted chat stream via inbound mTLS contact heartbeats and live open `peerlink` tracking.

## What's new in 0.2.54

- Replaced the **Agents** tab with **Projects** across mobile and desktop: each device lists all projects under `~/@Projects` (merged cleanly with existing chat folders) and recognizes `@`-prefixed directories inside `~/@Projects` (such as `@Firmawares` or `gymfi/@BE`) as workspaces containing monorepos and subdirectories.
- Switched project borrowing to a pull-based flow: open **Projects → Borrow** on the borrowing device to pick any paired lending device, browse its `.gitignore` projects by workspace/search/sub-project, see lent-lock status, and pull a locked copy onto the borrowing device.

## What's new in 0.2.53

- Fixed off-LAN peers online on the Covey relay (including older Covey versions) being falsely shown as **Sleeping or offline** and fixed relay check timeouts: passive local checks now show **Off this LAN** for remote relay peers, and **Refresh Home** connects cleanly to already-online relay peers with zero FCM wake.
- Project inspection and borrowing now recursively read `.gitignore` files across the root and subdirectories (plus `.git/info/exclude`) to detect and skip ignored output folders while protecting `.env`, `key.properties`, `local.properties`, and release keystores.

## What's new in 0.2.52

- Added a per-device **Wake** button on Home Quick terminals and the Devices tab to manually wake a sleeping phone via Firebase, detect whether it is on the local LAN or Covey relay, refresh its battery and route, and save its state; first-time Home refresh also learns unknown peer OS/LAN state once so sleeping phones stay **Sleeping or offline** instead of **Not reachable**.
- Added a **Project** inspector button on every Agents Folder Tile showing `AGENTS.md`, `INDEX.md`, `PROGRESS.md`, `HANDOFF.md`, redacted `.env` and signing files, full multi-framework dependencies (Go, Flutter/Dart, Android/Gradle/NDK, Node/Next/Vite, Rust, Python), and an offline-readiness checklist before borrowing.
- Added locked multi-framework folder borrowing directly from the Chat List screen with opt-in controls for `.git`, package folders (`node_modules`, `vendor`, etc.), detected generated build dirs (excluded by default), external release keystores, and Agent Hub credentials; lent folders stay locked on the source device until returned.

## What's new in 0.2.51

- Fixed Android peers showing **Sleeping or offline** while Covey is open in the foreground: passive status checks probe LAN and refresh checks verify already-online relay presence without sending an FCM wake, reporting live route and battery when running and sleeping status when closed/idle.
- Compacted **Last handshake** across Home, Devices, and Device details to relative time (`Last handshake: LAN · 5s ago`) or compact 24-hour date (`Last handshake: LAN · Dec 13, 22:10`).

## What's new in 0.2.50

- Android lets the background agent stop when closed and idle unless **Stay reachable offline** is enabled or active work is running, waking on demand via Firebase push.
- Home, Devices, and Device details show sleeping Android peers as **Sleeping or offline** with their last verified LAN or Covey relay handshake and timestamp without contacting them; tapping **Connect** wakes the device via the unified peer gateway and refreshes live battery and routes.

## What's new in 0.2.49

- Home now updates paired devices’ LAN routes and battery readings while it is open. Use **Refresh Home** on Linux or pull down on Android to check remote routes.
- Automatic peer connections try LAN and other allowed routes before using the Covey relay, which can wake a sleeping phone through Firebase. Passive status checks stay on the local network.
- New Chat requires a model for each selected sign-in, including any fallback, and starts with the model ID you chose.

## What's new in 0.2.48

- Fixed Android falsely reporting "The Covey agent on this device is not running." when opening chats, resuming from sleep/app switches, or signing in a profile in a browser by fixing the `MainActivity`/`BackgroundService`/`LanCoordinator` handoff order and 5-second background grace, marking interactive sign-ins as busy work immediately, preventing `chat.sock` restart unlink races, and adding connect-time wake/retry in `ChatClient`.

## What's new in 0.2.47

- Tapping a Folder Tile now opens its last chat directly while the trailing `>` chevron opens the folder's chat list; enrolled sign-ins automatically switch and auto-refresh quota even when Loop mode is off; the chat screen's overflow menu is de-bloated with Alerts, Instruction files & MCP, Focus, Sign-ins, and Usage directly on screen on both desktop and Android; and Linux alarms stop immediately on notification dismiss/click or hardware keyboard press while clearing the tray's "Needs you" badge.

## What's new in 0.2.46

- Added a top-pinned **Quick Chat** folder creating isolated `/tmp/chat-id-xxxxxxx` (and Termux `$PREFIX/tmp/chat-id-xxxxxxx`) chats while purging legacy `$HOME` chats, added pin/manage controls for project folders, kept working folders and active chats stably promoted above idle ones on the Agents tab, added concurrent `agy acp` mid-turn steering (v1.5.0+), and added a **Static color** keyboard decoration mode with custom color picking that also lights the composer, terminal window, and text boxes across every screen.

## What's new in 0.2.45

- Paired phones are now woken strictly **on demand**: stopped desktop `toolupdate` background LAN/relay peer scans, Home/Devices automatic 45-second LAN+relay probes, Home Quick Chats polling of idle phones, remote limits long-polls, and unfocused/idle remote chat streams and stats polls so phones stay in Android deep Doze until you actively interact with them.

## What's new in 0.2.44

- Fixed Android's persistent notification staying up (and being re-woken by remote background polling) when idle with FCM push wake ready, and replaced the Agents screen's flat chat list with shared **Folder Tiles** on both Android and laptop showing each folder's last chat title, last running time, last-chat and all-chats total working time, and last worked time.

## What's new in 0.2.43

- On Android, closing Covey with no running terminal, file transfer, proxy, remote desktop or active agent work now clears the persistent notification and lets Android enter deep Doze whenever internet and `covey-relay` FCM push wake are ready; lent-out sign-ins are now non-selectable on the lender while borrowers can confirm force-stopping a busy sign-in to borrow it; and the current working folder's chats stay stably pinned above other folders without jumping up and down.

## What's new in 0.2.42

- Borrowed sign-ins now inherit the lender's known models and efforts immediately on checkout and merge paired devices' known models across New chat, "Switch or manage sign-ins", and the composer model picker, with Effort chips always available even when "Agent's default" is selected.

## What's new in 0.2.41

- "Switch or manage sign-ins" now shares New chat's model & effort picker widget (`TargetModelChips` + `ModelSheet`), letting you choose models and efforts per sign-in for both turn plans and immediate Switch / Continue.

## What's new in 0.2.40

- New chat leaves agent profiles unselected by default, and hardware Enter now submits (with Shift+Enter for a new line) across New chat and every message/prompt box in Covey.

## What's new in 0.2.39

- Fixed the Linux tray icon staying stuck on "Needs you" after answering or continuing a chat on the same computer.

## What's new in 0.2.38

- New chat now immediately shows each profile's cached usage limits for the selected device (and refreshes them in parallel) instead of showing "No usage limits reported" across devices or while loading.

## What's new in 0.2.37

- Unified shared UI primitives, byte/path formatters, dialogs, file browser widgets, Go atomic-write/HTTP/quota helpers, and Android Kotlin settings and live root/Shizuku checks so changes apply everywhere from one place.

## What's new in 0.2.36

- Sign-in profiles always show all of their limit windows (remaining % and reset times) using the same reusable widget across the laptop sidebar, phone Agents tab, New chat, and "Switch or manage sign-ins".
- Profiles are grouped into workspaces (`Paid Profiles`, `Free Profiles`, `Borrowed Profiles`, plus custom groups) everywhere you pick or manage sign-ins.

## What's new in 0.2.35

- Codex's Covey status line shows the right sign-in.

## What's new in 0.2.34

- Codex shows Covey's status line, like Claude Code, Qwen Code and Antigravity (through Codex's experimental status line provider, set up by Covey).
- Unticking the running sign-in always moves the chat to a new one; Claude sign-ins with a 5-hour window get the warm-up; an agent out of quota is not checked again before its reset.
- CLI chats start in YOLO (`--ask` for prompts), the Limits panel is one line per sign-in, and working chats redraw the laptop window far less often.

## What's new in 0.2.33

- The terminal status line now shows remaining quota percentages with reset times, filters limit windows to the active model, displays model and effort, and omits redundant YOLO indicators; new terminal chats show as **New chat** instead of their folder name.
- `covey tmux-tabs` integrates with Covey's terminal sessions (showing session titles or `<agent>·new chat`), supports background command (`bg`) status, configurable tab widths, and Catppuccin Mocha colours for desktop tmux alongside Termux.
- Saving a chat's sign-in plan without the currently running sign-in now moves the chat immediately to the first ticked sign-in with quota, and `covey agents` adds a `u` shortcut to switch agents between attended and unattended mode.

## What's new in 0.2.32

- Agent CLIs in a terminal (Claude Code, Codex, Qwen Code, Antigravity) join Covey like a chat: session, sign-in, YOLO, project locks and unlocked credentials, and they appear under **In terminals** in the Agents tab.
- `covey agents` is now a picker: continue any Covey chat or saved session in its own CLI, or start a new one with any agent, sign-in (with limits) and Ask or YOLO.
- Claude Code, Qwen Code and Antigravity show Covey's status line (sign-in, 5-hour and weekly use, mode, YOLO, project lock); `covey statusline off` turns it off.

## What's new in 0.2.31

- Agent chats add workspaces (`Personal`, `Teresol`, `Gymfi`, `Faisal` plus custom workspaces and moving chats), group chats by project directory on Android, reclaim the desktop top bar on wide Agents view, align composer `ctx`/limits flush-right under CPU/RAM/GPU, and show Antigravity thought progress previews.
- Covey MCP provides `project_recent_chats` (last 3 chats per project) and `flock`-guarded `project_lock` ownership management, while the unified network gateway pauses requests cleanly across link/transport switches.
- Termux updates auto-repair broken 404 mirrors and retry failed upgrades, and paired devices on direct LAN auto-sync compatible tools, Termux packages, universal models (STT/TTS/LLMs) and arch-matched Covey core or signed APK upgrades without extra authorization.

## What's new in 0.2.30

- Home's Covey traffic card shows the unified gateway status on Android and Linux and opens Process network directly; Linux measures terminal and agent traffic when the process proxy is enabled.
- Chat context and limit gauges moved into the composer (with full context, token and reset details on hover or long-press), while the sidebar Limits list puts active sign-ins first, signed-out accounts last and removes duplicate open-chat meters.
- Consecutive "Run a command" steps share one heading, quota errors offer one-tap profile continuation with grouped handoffs, and composers support VS Code-style paired characters, selection wrapping and auto-indentation.

## What's new in 0.2.29

- Process network adds managed Linux scopes and scoped firewall rules, an optional Android app VPN or Root firewall, and a local proxy fallback.
- Circuit stays still by default and active chat glyphs repaint less often.
- Android chat cards and the composer align with the keyboard, which keeps the selected border color with effects off.

## What's new in 0.2.28

- The composer shows the exact model ID when the agent reports it. New chats default to YOLO and High effort where supported.
- Switch sign-ins in a chat, keep handoffs together, and see live account limits, agent running time and CLI-style token counts.
- Covey shares outbound peer rules across transports. Use `covey network-rule` to block a device or feature.

## What's new in 0.2.27

- The Linux agent applies updated SSH names on start, without waiting for the window.

## What's new in 0.2.26

- One SSH host key per device on every route, so signing in to Tailscale no longer warns that a host key changed.
- An empty agent-chat message box shows the CPU, RAM and GPU use of the chat's device, now including Intel graphics on Linux.

## What's new in 0.2.25

- Agent chats have one keyboard switch, in the message box.

## What's new in 0.2.24

- The keyboard button below Covey's keyboard switches to your system keyboard in agent chats, and back, in one tap.
- Read aloud speaks an agent's newest message as soon as it is complete, and Claude chats show context used from the first reply.

## What's new in 0.2.23

- Laptop and phones find each other right after a network change, also on a phone's own hotspot or without internet, and device lists show only links that still work.
- Faster LAN transfers on phones (no Wi-Fi power saving while data moves) and a new `covey doctor`.

## What's new in 0.2.22

- Fixed `shudo` losing its connection while Covey was running.

## What's new in 0.2.21

- Each chat defaults to the device that started it. Changing the alert list in a project applies it to every chat in that project. While you use Covey on the host, enabled completion alerts stay there. The chat you are reading finishes quietly.
- Accounts shows the last warm-up ping. Pings are silent, and refill alerts are opt-in.
- Matching Codex sign-ins share token refreshes, and compatible fallback models keep the configured reasoning effort. Focusing the message box wakes a sleeping chat.
- Covey MCP can list, borrow and return projects and agent sign-ins.

## What's new in 0.2.20

- An APK opened from the terminal in the background shows a Tap to install notification; Local ADB shows and fixes Start after reboot, runs shudo without Shizuku or root, and starts Shizuku after a reboot.

## What's new in 0.2.19

- Meters and tmux buttons go above the terminal on phones without a gesture strip, or wherever you choose in Terminal settings.

## What's new in 0.2.18

- A phone hosting a hotspot is reached directly by the devices on it, also when Android hides the hotspot from apps.
- Focus mode in chats (only messages, less data), a one-tap Covey/Android keyboard switch, and CPU/GPU/RAM plus tmux buttons beside the gesture bar.
- Read aloud starts with new replies; limits refresh every two minutes; the Hub's move and Delete plain copies leave nothing behind on disk; 4-digit PINs.

## What's new in 0.2.17

- Borrow a Claude Code, Codex, Qwen Code or Antigravity sign-in from another device and return it with its refreshed token; token expiry and the 5-hour warm-up travel with it.
- Borrow a project from another device's `~/@Projects` (no `.git` or build output, `.env` and chosen secrets included) and return only the changes.
- YOLO chosen in New chat holds for every agent; agent questions and approvals notify the device you operate from; chats survive a network switch; Read aloud reads the whole reply.

## What's new in 0.2.16

- Offline Roman Urdu through Android's Hindi speech pack, always shown in Roman letters; Gemini transcription takes about 2–3 seconds.

## What's new in 0.2.15

- Roman Urdu speech works on any phone: Gemini (your key, on the laptop) writes down what you say in Roman Urdu, in Live mode and the voice box.

## What's new in 0.2.14

- Live mode: talk to an agent chat hands-free in English or Roman Urdu; Covey reads its progress and summary aloud and listens again.
- Read aloud for agent chats (never code or command output), and a `speak` tool agents can use for their summary.
- The voice box switches English ⇄ Roman Urdu with one tap; Roman Urdu works without the offline Urdu pack.


- A newly found agent keeps its own MCP servers when the Agent Hub applies its list.

## What's new in 0.2.12

- Antigravity (agy) gets the Agent Hub's MCP servers, including Covey's own.

## What's new in 0.2.11

- `covey mcp` gives any coding agent Covey's tools: chat mode, questions and alerts to you, devices, browser, ports, files, commands, Developer Mode and the Agent Hub. Agents → Hub → MCP servers → Add.
- The chat you operate from another device can use that device's browser and ports for a limited time (an operator grant), so a laptop dev server opens on the phone.
- Covey's Android browser has tabs and a side-by-side or stacked split view that agents can drive too.
- Agents can use a laptop's signed-in browser (Chrome, Edge, Brave, Chromium, or Firefox cookies with refreshed tokens written back).
- Edit rules, memories and guides right in the Agent Hub.

## What's new in 0.2.10

- A looping chat whose agents are all at their usage limits waits instead of stopping: it checks the 5-hour and weekly limits every 2 minutes and continues on the first agent with room in both.
- A looping chat on its plan's fallback moves back to a metered agent as soon as one has quota, even in the middle of a turn.

## What's new in 0.2.9

- Terminals and agent chats that had to start on the Covey relay move to the direct connection by themselves once it works.
- Agents know which device you operate their chat from, and can open a page in that device's chat browser (`covey operator open URL`) or alert you there (`covey operator ring`).
- The chat list and chat title show which sign-in each chat uses; tap the agent's icon for a compact card. Chats that handed work to each other fold into one row. New chat can create the folder it starts in.

## What's new in 0.2.8

- Moving the agents' files into `~/.afzl-covey` works on phones too.

## What's new in 0.2.7

- Agent Hub: move the agents' rules, memories, guides and sessions into `~/.afzl-covey` (with Undo for 7 days), one MCP server list written into every agent's config, and an Agent Hub grant per paired device.
- Phones keep the credential store's key in the Android Keystore, with optional fingerprint unlock.
- Terminals, chats and transfers follow a network change; chats keep their order in the list; permissions are picked at New chat or with `/permissions`.

## What's new in 0.2.6

- Detaching from a Quick terminal returns to Home instead of a local terminal you never opened.

## What's new in 0.2.5

- Long runs of tool calls fold into one tappable line; paths and `localhost` links in chats open Files and Covey's browser (with port forwarding from other devices).
- Quick terminals and Quick agent chats open directly, reuse an open terminal, and list open ones with Close; no nested tmux for remote terminals.
- Chats stop streaming in the background and catch up when you return.

## What's new in 0.2.4

- No more false "ignored project-local config keys" warning in Codex chats started in the home folder.

## What's new in 0.2.3

- Chat times show when the chat last did something, not when its limits were last read.

## What's new in 0.2.2

- Home's Quick agent chats stay current without opening the Agents tab, and a device out of reach no longer shows its chats as working.

## What's new in 0.2.1

- Switching a running Codex chat to YOLO takes effect at once (Covey restarts the turn), so network and full disk access work.
- Every agent's working line shows a verb with time and tokens, and the running command on its own line.
- New chat lists each account once; the phone's chat header shows the 5-hour and weekly windows.

## What's new in 0.2.0

- Stream video and audio from paired devices with seeking and a small buffer; "Keep whole file" saves it during playback, checked with XXH64.
- Chat context counts to the agent's auto-compact point (360k of 400k shows 90%), in one small usage button.
- Terminal and Files show the link they use: LAN, Tailscale, DERP, Relay or WireGuard.
- Home's traffic card can reset its totals and turns red when the relay runs fast on metered data.
- `termux-open` and `xdg-open` work in the built-in Termux; APKs open the Package Installer.

## What's new in 0.1.42

- Saved Claude Code sessions show Claude's own title or your /rename.

## What's new in 0.1.41

- Saved sessions that began with "continue" get a real title.

## What's new in 0.1.40

- `covey ai` in any terminal, sized for a phone's tmux pane: pick an agent, a sign-in and a new or saved session, and it runs that agent's own CLI with its usual rules.
- `covey secret shell -- AGENT` unlocks credentials for one terminal agent until it exits.

## What's new in 0.1.39

- Encrypted credentials in the Agent Hub: a PIN and a recovery key, Reveal and Copy, an activity log, and unlocking for a single chat so it can run unattended.
- Agents use credentials through `covey secret` (including from another paired device). The PIN is asked for on screen and never enters the chat.

## What's new in 0.1.38

- Agent Hub in the Agents tab: rules, memories, guides, MCP servers, credential names and sessions for each device.
- Markdown files open rendered (outline, source, task lists) from chats, the file manager and the hub.

## What's new in 0.1.37

- Usage rings in the chat header: context left before auto-compact (400k on 1M models) and the 5-hour, weekly and monthly windows, shown as soon as a chat opens.
- No status words in the phone's chat header; compaction controls removed.

## What's new in 0.1.36

- Every agent's limits and resets beside the chat list on laptops; Sign in buttons for expired sign-ins.
- Compact usage figures in the chat header; choose which devices' chats show here.

## What's new in 0.1.35

- Agent chats: queued messages you can edit or send now, running shells, cached tokens and context, compaction, folder search by name, and a usage panel beside the chat list on laptops.
- Linux: adjustable window opacity on Wayland.
- One device warms up a shared account's 5-hour window, not each.

## What's new in 0.1.34

- Agent chats: attach files, paste images or copied files, and mention files with @ (phone and laptop).
- Long messages reach a chat on another device.

## What's new in 0.1.33

- Agent chats: Enter on a hardware keyboard sends, Shift+Enter starts a new line.

## What's new in 0.1.32

- What's new lists every release since you last read it.

## What's new in 0.1.31

- Agent CLIs copied from another device install on Android (the swap failed before and kept the old version).

## What's new in 0.1.30

- Update copies also reach a device whose Covey restarted, and work when this phone is the hotspot.

## What's new in 0.1.29

- Agent CLI and Termux updates copy from a paired device on the same network instead of downloading (they never found the other device before), and Update now looks there first.
- Claude chats show Claude Code's own working words and live token counts, say when the connection drops and offer Retry now instead of loading forever, and lose the bar under the header.

## What's new in 0.1.28

- Reopening Covey after Android or a swipe from recents stopped it shows Quick agent chats, the Agents tab, usage limits and Covey traffic at once from what the agent saved, and refreshes them quietly behind.


- The Agents tab takes tmux's keys on a hardware keyboard: Ctrl+B n/p/l/0–9 to switch chats, c for a new one, w to find one, d or Ctrl+D (empty box) to close it. Unsent messages stay with their chat.

## What's new in 0.1.26

- Agent chats on Android get the Workspace browser: watch the web app the agent builds, point at an element or send the page, and the address, element, console errors and a screenshot go into your message. The browser now opens plain-HTTP dev servers.

## What's new in 0.1.25

- Quick agent chats show on Home as soon as the app opens. Home's top bar keeps to Networks, Settings and a More menu (Find a device, Vaults, Stay reachable offline); the Workspace leads Quick terminals.

## What's new in 0.1.24

- The app opens instantly with what it showed last (devices, status, agent chats, limits). Home is compact on a phone with its actions in the top bar and Quick agent chats; replies read as one with a single copy button; effort levels follow the model; New chat is shorter; terminal agent alerts are gone; Files opens the folder of the remote tmux tab.

## What's new in 0.1.23

- Agent chats are compact on phones: one row of small buttons in the message box, limits as a ring in the header, separate Loop and On errors settings, steps that open in full without moving the chat, and a message box and Send button that light with Covey's keyboard decoration. On a laptop, the agents to start with show at once, panes resize, and chats use the width.

## What's new in 0.1.22

- Agent chats show every usage window, say Attended or Unattended plainly, set up loop mode properly (your own message, how the agent signals it is done, a ringing alert, retry count) and show the instruction files and MCP tools an agent works with. Your messages stand out on every theme.

## What's new in 0.1.21

- Codex updates from Covey work again after picking a sign-in for terminals.

## What's new in 0.1.20

- Antigravity limits explain a missing sign-in plainly.

## What's new in 0.1.19

- Agent usage limits are read once, by the device that runs the agents, and update live on every device showing them. Chats you start on another device alert the device you started them from.

## What's new in 0.1.18

- A cleaner desktop Agents tab: chats grouped by project with one New chat (Ctrl+N), device chips that pick usage limits, every followed device's chats in one list, and Sign in again for an expired sign-in.

## What's new in 0.1.17

- Sign in to Claude Code, Codex and Antigravity from Covey, several accounts each, without aisw: only credentials are kept apart, so instructions, MCP servers, skills and memories stay shared. Lend a sign-in to another of your devices, and see a live working line in running chats.

## What's new in 0.1.16

- Claude Code updates on Android phones complete instead of staying on the old version.

## What's new in 0.1.15

- Clearer usage bars ("wk Gem", "5h other") with tap-for-details, and the notify offer under the right device.

## What's new in 0.1.14

- New chat picks each agent's model and effort before it starts; a chat's model pill changes them at any time.

## What's new in 0.1.13

- Tool updates read Antigravity's version correctly on Android.

## What's new in 0.1.12

- **Agents tab: chat with coding agents without a terminal.** Claude Code, Codex, Antigravity, Qwen Code, Gemini CLI and OpenCode on this device or a paired one, with permissions and questions, slash commands, MCP servers, history and resume.
- **Work plans and failover.** Pick several sign-ins in order with a fallback from compact tiles that show each one's 5-hour and weekly limits; a chat moves on when a limit or a sign-in error stops it, and retries temporary service errors by itself.
- **Continue a laptop chat on the phone.** Questions and finished turns notify the phone while you are away from the laptop; answer, reply or continue from the notification.
- **Agent CLIs update only through Covey:** a compact "N updates" line, installs only on unmetered Wi-Fi, and copies from a paired device on the same LAN instead of downloading.
- Copy any prompt or reply, or the whole conversation.

## What's new in 0.1.11

- tmux tabs keep the prompt you typed instead of showing `<task-notification>` when a coding agent's background task reports back; the green check on the tab already says it finished.
- Home's Terminal row on Android counts only what terminal programs use (no more traffic while the terminal is idle), and the totals line up.
- Coding agents' symbols (`⏵⏵`, `✳`, `⎿`) show in the terminal instead of boxes.

## What's new in 0.1.10

- The built-in Termux's tmux bar shows a state icon on every tab: coding agents waiting, working, finished or failed, and ordinary commands (editors, pagers, ssh, top, package downloads, sudo) with their own icons. Updating Covey applies the new bar, even to a tmux that is already running.

## What's new in 0.1.9

- Find a device: ring, notify or vibrate a paired phone or Linux desktop from its Devices page or Home. Ring plays at full volume even on silent; any hardware button stops it, and a dozing phone is woken through the relay push.
- Home has a compact Covey traffic card that counts only Covey's own traffic (tsnet, Covey, Terminal, File transfers, SSH), switchable to Transport or Link, with 24 hour and 7 day totals. Green or amber dots with an arrow show who is using SSH, Remote desktop, File transfers or an SSH terminal session right now; tap Terminal for the programs using the network.
- The Android app installs as `com.termux`, and its built-in Termux uses Termux's own folders (`files/usr`, `files/home`) and termux-exec, so Termux packages run unmodified. Move from `com.afzaltahir.covey` with Covey data and Termux Home backups ([why and how](docs/WHY_COM_TERMUX.md)).
- `shudo` runs a command as Android's shell user (ADB rights) through Shizuku or Root, and Android programs started from Termux no longer receive Termux's libraries.
- Developer mode (`covey dev`) inspects and drives any Covey build, release included; Protect from uninstall keeps Android from removing Covey.
- Covey is licensed under GPL-3.0-or-later.

## What's new in 0.1.8

- Terminal font: JetBrainsMono Nerd Font in four styles, replacing MesloLGS.
- Keyboard decoration lights the terminal window's border in step with the keys.
- The terminal window lines up with the keyboard, has key-thin borders and a more transparent background.
- The built-in Termux's tmux shows a compact status bar on the window's bottom edge, and fastfetch keeps the kernel on one line.

## What's new in 0.1.7

- The Agents tab subscribes to a paired device's coding-agent alerts with one tap; that device installs the Claude Code and Codex hooks itself. Only subscribed devices get alerts, and a subscription can be paused. The tab shows each agent as waiting, working or done, and you can answer a waiting agent from the tab or from the Android notification's buttons and reply.
- Every Wi-Fi, Ethernet, hotspot and USB link is used for direct connections without an approval step, and Tailscale, WireGuard and the relay need no separate consent.
- Terminals to paired devices reconnect by themselves after a dropped connection and reattach the same tmux session.
- Android: Stay reachable offline keeps the phone awake for a local network with no internet, and Wake on demand keeps it awake 5 minutes after the last connection of any kind.
- Install over SSH offers Ghost mode (agent only, full access, every relay), and a paired Linux device's agent upgrades over the existing connection with no SSH login.

## What's new in 0.1.6

- On Android, Wake on demand lets the relay sleep when idle and briefly keeps the CPU awake after a push so the phone can reconnect.
- Devices paired in the app start with shared services off. Enable file access or terminal access on each device's Access page.
- Termux setup picks the fastest current mirrors for the device and upgrades newly installed packages.
- Touch gestures scroll the terminal, held keys repeat, and tmux copy mode shows the selection and clipboard shortcuts.
- The terminal prompt box lets you compose or dictate a message, then send it to the active pane. Agent alerts can notify paired devices when an agent needs input or finishes.

## What's new in 0.1.5

- Android Home's Workspace opens terminal tabs, Files and a browser pane in one place. Agents in Covey's Termux can drive the browser over Chrome DevTools Protocol when you allow it, even with the pane closed.
- `ssh NAME` reaches a paired device through Covey without Tailscale; on Linux, terminals open in your own tmux.
- A terminal opened on a paired device joins the tmux already running there instead of a separate session.
- After an update, Covey finishes it on screen (state migrations, and Termux on Android) before it opens.
- The Agents tab is removed, and the update deletes what it left on each device.

## What's new in 0.1.4

- A phone's own hotspot, USB or other tethering is served directly, so devices on it no longer fall back to the Covey relay. Links are found from Android's tethering reports, not interface names, on whatever subnet they use.

## What's new in 0.1.3

- A phone that shares its connection over USB tethering talks to the computer directly over the cable, and Home shows USB tethering.
- A phone on mobile data stays reachable through the relay while Covey is in the background, and Covey restarts its agent if the phone stops it.
- Home shows Not reachable when no route to a device answers.

## What's new in 0.1.2

- A phone hosting a hotspot stays reachable through the Covey relay while it uses mobile data.
- The relay owner gives its relays to every device it approves, including devices paired by code, Nearby or an introduction.
- Home falls back to the relay when a device's saved direct route is gone, such as after switching to mobile data.

## What's new in 0.1.1

- Home quick terminals with each device's route, battery and power state.
- Screens open instantly from their last state.
- Rejoining an approved Wi-Fi or hotspot keeps Direct TCP, and Automatic prefers a verified local route.
- Resumable folder download moved into Files; a new icon that shows a covey of machines and fits round launcher icons.

The full notes are in [app/assets/CHANGELOG.md](app/assets/CHANGELOG.md) and appear in the app after an update.

---

## Features

### Devices, pairing and networks
- **Home** opens your two most-used remote terminals and shows each paired device's verified route (Direct TCP, Wi-Fi hotspot, relay…), and its battery with a bolt while charging or a plug while plugged in.
- LAN discovery, QR/code pairing, Nearby pairing over Tailscale tags, saved SSH devices with one-tap agent install, reinstall and uninstall.
- Per-device transport (Automatic, Direct, Tailscale, WireGuard, covey-relay, USB ADB) and link choice (Wi-Fi, Ethernet, Hotspot, Wi-Fi Direct) with live route recovery and speed test. Every Wi-Fi, Ethernet, hotspot and tethering link is used for Direct TCP as soon as it appears; no network needs approving. All transports, including the relay, live together under **Networks → Transports**.
- **covey-relay (optional, self-hosted):** a small Rust relay you run on your own servers (WebSocket, works behind Caddy or any reverse proxy, several relays for high availability). It carries SSH, remote desktop and files for devices that cannot reach each other directly, e.g. a phone on mobile data and a laptop at home. Traffic stays end-to-end mTLS and is encrypted once (no TLS-in-TLS), devices still prefer direct LAN routes the relay helps them discover, and an owner-signed policy decides which devices may see each other. Off by default; Covey stays local-only until you add a relay.
- **Versions and upgrades:** each device shows its app and Go binary build. A phone updates itself from a paired phone with a newer app (XXH64 + Android signature check), offers its newer app to another phone, or upgrades an older Linux agent over a saved SSH login.
- **Stays online in the background:** the agent, SSH, Tailscale and WireGuard keep running after Covey leaves the screen or Recents, with a single "Covey is online" notification that lists what is running (Termux tabs, proxy, transfers) and a stop button for each.
- Per-device access (what each paired device may use: files, remote desktop, terminal and commands, sharing, sync, Termux, actions, links), plus tags and Tailscale-style ACL rules to set many devices at once.

### Files, sharing and sync
- Two-pane file manager for local and paired-device storage: grid gallery, photo/video/audio/PDF viewers, multi-select, rename, ZIP/TAR create and extract, Recycle Bin, instant same-volume moves, drag and drop. Download a whole folder from a paired device from its menu, automatically or as TAR, resuming after a dropped connection.
- **Quick Share** of text, files and folders between paired devices.
- **HTTP & FTP sharing with unpaired devices:** read-only links with a short code you can type (`192.168.1.5:8780/k7m3pq`), QR code, optional password and expiry. Shared items are marked in Files, Home shows the running server, Stop is one tap, and the server stops completely when nothing is shared. **Share this app** serves the Covey APK to a nearby phone.
- Registered folder sync with a private Syncthing engine (full or working-files mode, single-writer handoffs, Git-aware).

### Vaults
- Cryptomator-compatible encrypted vaults (AES-SIV names, AES-GCM contents) with gallery, players and streaming playback that decrypts only what is read.
- **Open with password:** every password opens its own vault; a new password opens an empty one that is written only when you add something, so the number of vaults stays hidden.

### Remote desktop, terminal and voice
- Remote desktop for Linux (Wayland portal or root KMS capture, VA-API) and Android (MediaProjection) with touch, trackpad or view-only control, adaptive bitrate, Opus sound, shared clipboard and the real host cursor.
- Built-in terminal with app-private Termux, tmux workspaces that survive the app, three SSH entry points (Agent SSH over mTLS, Tailscale SSH, LAN OpenSSH), and voice typing by swiping up on Enter (on-device speech, Urdu speech → Roman Urdu).
- **Workspace** on Android: terminal tabs, Files (with each tmux tab's folder one tap away) and a browser pane for local tabs that CLI agents in Covey's Termux can drive over the Chrome DevTools Protocol, even with the pane closed.

### Backup and moving
- **Back up Covey data:** one encrypted file (scrypt + AES-256-GCM, XXH64-checked) with identity, pairings, settings, vaults and network state. Restore verifies everything first, keeps the replaced data aside and restarts Covey, so a reinstall keeps every pairing.
- **Move data from the previous app** (installed under its earlier package name): with Root, Covey brings that app's identity, pairings, settings, vaults and Termux Home across.
- Termux Home backup and restore that follows a new install's paths.

### Look and feel
- Themes: System, Light, Dark, **AMOLED** (custom neon edges), **Matte Paper** (default; editable botanical canvas, and a Night jungle where only some flowers glow) and **Circuit** (a dark console look with cyan and violet accents, drifting light and a haptic tick on every tap; motion pauses whenever Covey is not on screen).
- **An icon for every theme:** matte, matte night, light, dark, AMOLED, AMOLED green and red, and Circuit, as adaptive vector icons with Android 13 themed-icon support. Turn on Settings → Appearance → App icon follows the theme.
- Screens open with what they last showed and refresh quietly; progress appears only for something you start, such as connecting, a transfer, a backup or a restore.
- A built-in Wiki explains security, transports, privilege tiers and every feature.

---

## Roadmap

- Web dashboard for headless servers and NAS boxes (files, Quick Share, terminal).
- macOS and Windows desktop apps and agents next to the Linux desktop app.
- iOS / iPadOS companion; Bluetooth RFCOMM transport for infrastructure-free exchange.
- Server packaging (`.deb`/`.rpm`/container) and more sync and storage providers under the same policy and single-writer controller.

---

## Architecture & Security

| Layer | Technology | Responsibility |
| --- | --- | --- |
| **Core & Agent** | Go (`cmd/covey-core`; `covey-core agent` runs the agent) | Ed25519 identity, TLS 1.3 mTLS, SQLite WAL state, scoped `os.Root` filesystem, streaming tar/XXH64 transfers, mDNS, ACLs, SSH server |
| **Sidecars** | Go (`spikes/tsnet`, `spikes/wireguard`, Syncthing v2.1.7) | App-private Tailscale (`tsnet`) + SOCKS5, userspace/kernel WireGuard, supervised external folder sync |
| **App UI** | Flutter / Dart (`app/`) | Shared Android & Linux presentation (`Home`, `Devices`, `Share`, `Files`, `Workspace`, `Networks`, `ACL & Groups`, `Wiki`) |
| **Platform Adapters** | Kotlin (`app/android/...`) | Android ConnectivityManager/NSD, SAF, Foreground services, Wi-Fi Direct/Hotspot, Shizuku/Root tiers |
| **Agent host** | Go (`internal/agents`) | Agent Client Protocol (JSON-RPC over stdio) client, per-device setup and installs, session journals, alerts |
| **Relay** | Rust (`relay/`, tokio + WebSocket) | Optional self-hosted rendezvous: Ed25519-signed hellos, owner-signed fleet policy, parked connections, LAN address exchange |

Deep-dive documentation:
- [Architecture Overview](docs/ARCHITECTURE.md)
- [Security Boundaries & Limits](docs/SECURITY.md)
- [Connection Strategy & Roaming](docs/CONNECTION_STRATEGY.md)
- [Folder Sync & Project Handoff](docs/PROJECT_SYNC.md)
- [Remote Actions & Guest Access](docs/GUEST_ACCESS.md)
- [covey-relay: design, deployment and measurements](docs/RELAY.md)
- [Circuit theme and UI principles](docs/THEME_CIRCUIT.md)
- [Third-Party Notices](docs/THIRD_PARTY_NOTICES.md)

---

## Installation & Quick Start

- [Ubuntu, Debian, Mint, Pop!_OS](#ubuntu-debian-mint-pop_os)
- [Arch Linux, CachyOS, Manjaro, EndeavourOS](#arch-linux-cachyos-manjaro-endeavouros)
- [Android](#android)
- [Build from source](#build-from-source)

Covey installs for your user only, into `~/.local/share/covey`, and runs as a systemd user service.
The install itself needs no `sudo`; only the system packages in step 1 do. It works on **x86_64** and
**arm64** computers with systemd and glibc 2.35 or newer (Ubuntu 22.04, Debian 12 and later, and any current Arch).

### Ubuntu, Debian, Mint, Pop!_OS

**1. Install what Covey uses**

```bash
sudo apt update
sudo apt install -y curl xxhash openssh-client libgtk-3-0
```

On a server without a screen, leave out `libgtk-3-0`.

**2. Download, check and install Covey** (the same on every distribution: [steps below](#install-covey))

### Arch Linux, CachyOS, Manjaro, EndeavourOS

**1. Install what Covey uses**

```bash
sudo pacman -Syu --needed curl xxhash openssh gtk3
```

On a server without a screen, leave out `gtk3`.

**2. Download, check and install Covey** (the same on every distribution: [steps below](#install-covey))

### Install Covey

Run these in **bash** or **zsh**, as your normal user, not as root:

```bash
# Download the newest release for this computer and check it
case "$(uname -m)" in aarch64) arch=arm64 ;; *) arch=x86_64 ;; esac
file="covey-linux-$arch-slim.tar.gz"
mkdir -p ~/covey-install && cd ~/covey-install
curl -fLO "https://github.com/afzlwtu-2/covey/releases/latest/download/$file"
curl -fLO "https://github.com/afzlwtu-2/covey/releases/latest/download/CHECKSUMS.xxh64"
grep " $file\$" CHECKSUMS.xxh64 | xxhsum -H1 --check      # must say OK

# Install it, then add the app window
tar -xzf "$file"
./covey/covey-core self-install
~/.local/bin/covey install gui                             # x86_64 only, see below
```

On an **arm64** computer the window comes in the portable archive instead: download
`covey-linux-arm64.tar.gz` from the same release, unpack it and start `covey/covey`.

Open **Covey** from your applications menu, or run `covey`. If the terminal says `command not found`,
`~/.local/bin` is not on your `PATH` yet: log out and in once, or add it yourself:

```bash
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.bashrc && source ~/.bashrc   # bash
fish_add_path ~/.local/bin                                                     # fish
```

**Add what you want to use.** A new Covey only connects your devices. Everything else is an add-on,
installed in **Settings → Add-ons** or from a terminal:

```bash
covey store                         # what there is
covey install files agents          # Files and Agents, for example
covey remove agents                 # take one away again
```

**Connect your phone.** Install Covey on it ([Android](#android)), keep both on the same Wi-Fi, choose
**Add device** on one of them and scan or type the code on the other. Compare the fingerprint before you accept.
Without a window, `covey invite` prints an invitation.

**If the devices do not find each other,** a firewall is usually in the way. Covey listens on TCP port 8731.
Home in the app offers **Open port**; in a terminal it is `covey firewall open`, or by hand:

```bash
sudo ufw allow 8731/tcp                                                          # ufw
sudo firewall-cmd --permanent --add-port=8731/tcp && sudo firewall-cmd --reload  # firewalld
```

**On a server,** skip `covey install gui` and keep Covey running while nobody is logged in:

```bash
sudo loginctl enable-linger "$USER"
```

**Look at the service**

```bash
systemctl --user status covey-agent
journalctl --user -u covey-agent -n 50
```

**Update.** Repeat the block under [Install Covey](#install-covey). Your devices, settings and add-ons
stay. Then run `covey install` with the add-ons you use, such as `covey install files agents`, to bring them up to date.

**Uninstall**

```bash
covey remove gui
systemctl --user disable --now covey-agent
rm ~/.local/bin/covey ~/.config/systemd/user/covey-agent.service
```

Your data is still in `~/.local/share/covey`: this computer's identity, pairings, settings and add-ons.
Delete that folder too if you do not want to come back; the devices you paired will then need pairing again.

The portable archive for x86_64, with the window inside, is `covey-linux-x86_64.tar.gz`.

### Android

Download the APK from the [**newest release**](https://github.com/afzlwtu-2/covey/releases/latest), open it and allow the installation:

| Your device | File |
| --- | --- |
| Most phones since 2017 | `covey-android-arm64-v8a.apk` |
| Older 32-bit phones and TVs | `covey-android-armeabi-v7a.apk` |
| Emulators, Waydroid | `covey-android-x86_64.apk` |
| Not sure | `covey-android-universal.apk` (larger, fits all) |

Covey replaces the official Termux app, so uninstall Termux first (back up its files if you need them;
[why](docs/WHY_COM_TERMUX.md)). Covey checks GitHub for updates when it starts and in
**Settings → Check for updates**. After you approve, it downloads the matching APK and verifies its
XXH64 and signing key. With Root mode it installs directly; Standard and Shizuku use Android's installer.

### Making a release

For a release, set `version` in `app/pubspec.yaml` and use the matching
`vMAJOR.MINOR.PATCH` tag. Covey is in beta (0.x). The Android build number
is `(MAJOR + 2) * 1000000 + MINOR * 1000 + PATCH` for every APK variant, which
keeps it above the earlier 1.0.x builds so they update in place.
Use the APK for your device's ABI to reduce the download. The universal APK
includes all three ABIs. The release workflow verifies the expected files,
APK version and signing certificate before uploading assets to a draft.
The draft waits for the signed add-on packages, which only the owner's key can
make (`scripts/build_addons.sh`, then upload `artifacts/addons/*`).

### Build from Source

Prerequisites: Go (`1.26+` / `1.27+` for `spikes/tsnet`), Flutter (`3.50.0` / Dart `3.14.0`), `xxhash` (`xxhsum`), and for Android builds: JDK 21 + Android SDK/NDK `28.2.13676358`.

```bash
# 1. Run Go formatting, vet, race tests, and build Linux CLI/agent
bash scripts/check.sh

# 2. Build Android native core + sidecars (set COVEY_ANDROID_ARCH=arm64|arm|amd64)
bash scripts/build_android_core.sh
bash scripts/build_syncthing.sh
bash scripts/build_tsnet.sh
bash scripts/build_wg.sh

# 2b. Build the add-on programs and sign everything Covey downloads
#     (COVEY_ADDON_SEED and COVEY_ADDON_PUBLIC_KEY: a test key of your own)
bash scripts/build_core.sh linux-x86_64 all
bash scripts/build_core.sh android-aarch64 programs
bash scripts/build_addons.sh
python3 scripts/serve_addons.py   # and: covey repo add http://localhost:8740

# 3. Analyze, test, and build the Flutter app
cd app
flutter pub get
flutter analyze
flutter test
flutter build linux --release
flutter build apk --release --split-per-abi
```

### First LAN Session (CLI Example)

```bash
# Initialize state, export a directory, and start the agent on your LAN interface
artifacts/linux/covey-core --state .work/my-laptop init 'My laptop'
artifacts/linux/covey-core --state .work/my-laptop export shared /absolute/approved/directory
artifacts/linux/covey-core agent --state .work/my-laptop --interface wlan0 --lan-cidr 192.168.1.50/24

# Generate a 5-minute single-use pairing invitation
artifacts/linux/covey-core --state .work/my-laptop invite

# After pairing from the Android app, inspect peers and grant scoped read access
artifacts/linux/covey-core --state .work/my-laptop peers
artifacts/linux/covey-core --state .work/my-laptop approve FULL_PHONE_DEVICE_ID shared 24h 10737418240
```

---

## Contributing & Pull Requests

**Pull requests are very welcome!** Whether it's bug fixes, new transports, UI polish, desktop/web frontends, or documentation improvements, please follow these steps:

1. **Fork & Clone** the repository and create a descriptive feature branch from `main`:
   ```bash
   git checkout -b feat/your-feature-name
   ```
2. **Keep Security & Architecture Invariants Intact:**
   - Never weaken mTLS/Ed25519 identity checks, `os.Root` path scoping, or XXH64 verification.
   - Register new transports, features, or file/sync providers through the existing versioned registries.
   - Never commit private keys, `.pem`/`.jks`/keystore files, local `.env`/`local.properties`, or AI session/handoff files.
3. **Run All Local Checks Before Opening a PR:**
   ```bash
   bash scripts/check.sh
   (cd spikes/tsnet && go vet ./... && go test -race ./...)
   (cd spikes/wireguard && go vet ./... && go test -race ./...)
   cd app && flutter analyze && flutter test
   ```
4. **Open a Pull Request:**
   - Summarize *what* changed and *why*, note any platform/hardware tests you ran (Linux, Waydroid, or physical Android), and include screenshots for UI changes.

See [CONTRIBUTING.md](CONTRIBUTING.md) for detailed developer guidelines.

---

## License

Covey is free software, licensed under the [GNU General Public License v3.0 or later](LICENSE) (`GPL-3.0-or-later`). You may use, study, share and change it; if you distribute a modified version, you must share its source under the same licence.

GPL-3.0 fits Covey's place in the Termux ecosystem (the Termux app and the Unexpected Keyboard layout and symbol font that Covey's keyboard builds on are GPLv3) and is compatible with the licences of Covey's other components. Third-party components keep their own licences: Go and Dart libraries (BSD, MIT, Apache-2.0), Syncthing (MPL-2.0), Shizuku API (Apache-2.0), the JetBrains Mono, Inter and Space Grotesk fonts (SIL OFL 1.1) and the Parakeet speech model (CC-BY-4.0). Their texts are in [docs/licenses](docs/licenses) and next to the fonts in `app/assets/fonts`. Termux packages that Covey downloads on a device come from the official Termux repositories under their own licences.
