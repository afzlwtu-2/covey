# Covey changelog

Each release has a `## X.Y.Z` heading followed by `- ` items. The app shows
these notes after an update and when a newer release is offered.

## 0.0.8

- Networks → Relays: a paired device that has not been approved yet waits in its own card with one-tap Approve as limited / trusted. A device that is waiting now names the device that approves it.
- Several relay owners: in Networks → Relays → Owners, an owner can make another device an owner by its device ID, or remove one. Owners approve devices and see every device on the relays, but never pair with each other.
- Agent alerts from paired devices now show only on a device that has set up agents in its own Agents tab (or when you turn them on with covey-core notify receive on).
- Every remaining old product name is gone from commands, files, services and the app. The first start moves the old data folder across; devices must all update to this version together, because the connection protocol names changed.

## 0.0.7

- Circuit theme: screens no longer flash black for a moment when you open them (Files, Settings, Networks and every other inner screen); the Circuit background stays visible through the transition, also when going back.

## 0.0.6

- An app icon for every theme: matte, matte night, light, dark, AMOLED, AMOLED green and red, and Circuit, redrawn as elegant adaptive icons (gradients, glows, themed-icon support). Turn on Settings → Behavior → App icon follows the theme; System follows your phone's light or dark mode.
- covey-relay now sits with Tailscale and WireGuard in Networks → Transports, with its live status and Manage relays, instead of in Settings.
- Home: the SSH card fits on one line per backend (Agent, OpenSSH :8022, Tailscale :22).

## 0.0.5

- New Circuit theme (Appearance → Circuit): a dark console look with cyan and violet accents, a fine grid and slowly drifting light, crisp Space Grotesk and Inter type, and a light haptic tick on every button, switch and tab. Motion and Haptics can each be turned off; the animation stops whenever Covey is not on screen.
- Matte at night: only some flowers carry their own light, with fireflies around them; the rest stay dark.
- Cleaner screens: Settings is grouped (Behavior, Root, Shizuku, Data, Help, Diagnostics) with one-line descriptions; Add Device is one list; duplicate entries are gone (ACL lives under Devices, the Wiki under Settings → Help); shorter texts on Networks, Devices, Share and Agents.

## 0.0.4

- Agents tab: run and steer coding agents (Qwen Code, Gemini CLI, Codex, Claude, Antigravity) from Covey, on this device or a paired one. Start threads in a folder, follow replies, tool calls, plans and diffs live, answer approvals and questions, and pick how much an agent may do on its own (Supervised, Auto-accept edits, Auto, Full access). Covey never approves for you.
- Agents run on the phone too, inside Covey's Termux. Manage agents turns agents on per device; switching an agent on installs it for you (Termux packages and npm on Android, npm on computers with Node.js 22+). Claude Code and Antigravity have no Android build yet. Sign in to each agent once in a terminal.
- Agent alerts: when an agent needs approval, asks a question, finishes or fails, paired devices get a notification ("Agent alerts" channel on Android). Agents in a terminal can raise the same alerts.
- Relays (optional, off by default): join your own covey-relay by host name from Settings → Relays or during SSH setup, so devices reach each other on mobile data without Tailscale. Devices still prefer direct LAN routes, and relayed traffic is encrypted once, end to end.
- Computers that already run T3 Code appear as an extra host in the Agents tab.
- Android: one Covey notification instead of up to four. Staying online, background Termux tabs, the SOCKS5 proxy and file transfers now share a single "Covey is online" notification that lists what is running, with a stop button for each. Remote desktop keeps its own screen-sharing notification.

## 0.0.3

- Android: one Covey core. The app no longer lists or updates separate "cli" and "agent" binaries; Settings → Go core libraries shows a single core next to the sync, Tailscale and WireGuard engines.
- Releases contain only the apps: the Android APKs and the Linux app for x86_64 and arm64. The separate CLI and Android core archives are gone.
- Linux: the tray icon is monochrome like the other panel icons (COSMIC, KDE Plasma and GNOME color it to match the panel); a red badge still marks a waiting pairing request.
- Matte theme: a Night option in the Matte editor (Day / Night). Night turns the meadow into a jungle at night: dark leaf cards with moss-glow edges, moonlight, fireflies, and flowers and birds that glow.

## 0.0.2

- One Covey core instead of two programs: covey-core runs both the commands and the background agent (covey-core agent), about 15 MB smaller per platform. Add-ons are covey-sync, covey-tailnet and covey-wg.
- Linux: the app is now called covey, the agent service is covey-agent.service, and the menu entry and icon are Covey. Covey moves an existing covey-agent.service and launcher over by itself the first time it starts, keeping pairings and settings.
- Linux: a 0.0.1 install cannot update itself to this release; download covey-linux-*.tar.gz once.

## 0.0.1

- Covey is now a beta: versions restart at 0.0.1 in the new github.com/afzlwtu-2/covey repository. Earlier 1.0.x installs update to it in place, but they cannot find it by themselves: install this release once by hand.
- Linux: a Covey tray icon for COSMIC, KDE Plasma and GNOME (with the AppIndicator extension). Per device: Send files, Send clipboard, Browse files, Remote desktop and Terminal. Also Quick share, received texts to copy, pairing-request alerts, agent start/stop/restart and Settings. Turn it off in Settings → Tray icon.
- Linux: Covey updates itself from GitHub releases (XXH64-verified), including the agent service, and Settings now has What’s new, Check for updates, and Back up/Restore Covey data as on Android.
- Linux: opening Covey again raises the running window instead of starting a second copy.
- Linux: the terminal can show CPU and RAM use.
- Linux: fixed the window freezing at “Starting Covey…” on Wayland (COSMIC with Mesa 26.3). Covey now draws through XWayland when it is available; set COVEY_WAYLAND=1 to use native Wayland.

## Pre-beta 1.0.17

- Voice typing stays inside Covey: the separate Covey Voice system keyboard is removed. In Termux, swipe up on Enter to open the voice box (Urdu → Roman Urdu included), as in termux-launcher. If you had switched to Covey Voice, Android returns to your usual keyboard.

## Pre-beta 1.0.16

- Move data from Covey: with the old app still installed and Root enabled, Settings → Move data from Covey brings its identity, pairings, access rules, SSH logins, settings, vaults, network state and (optionally) Termux Home into Covey, so paired devices keep working. Then uninstall the old app. Without Root, Android keeps the old app's data private: pair the devices again instead.
- App icon follows the theme (optional, Settings → App behavior): matte, light, dark, green or red Covey icon.
- The top bar shows the Covey mark instead of the old network icon, in the theme's colours.
- The Covey name is gone from the app, documentation and releases: release files are now `covey-android-*.apk`, `covey-linux-*.tar.gz` and `covey-cli-linux-*.tar.gz`.

## Pre-beta 1.0.14

- New package name: Covey is now `com.afzaltahir.covey`. Android installs it as a new app, next to the old Covey. Covey's own backups (Settings → Back up Covey data) carry identity, pairings, settings, vaults and network state to a later reinstall.
- Back up Covey data: one encrypted file (scrypt + AES-256-GCM, XXH64-verified) with identity, pairings, access rules, SSH logins, settings, vault list and password vaults, shares, sync setup and Tailscale/WireGuard state. Restore checks the passphrase and the whole file before changing anything and keeps the replaced data aside.
- If an agent from an uninstalled Covey still holds the agent port, Home says so; with Root, Covey stops it and starts its own.
- Termux Home restore now also updates old app paths inside shell configs and scripts, not only links, so a Home backed up in the old app works in the new one.
- The HTTP/FTP server stops completely when nothing is shared: no listener, timer or status updates until you share something again.
- Matte is the theme on first start.

## Pre-beta 1.0.13

- Covey is now **Covey**, with a new icon: a small flock rising across a gold sun. Pairings, settings and updates carry over unchanged.
- Devices shows each device's app version and Go binary build next to this device's. A phone can update itself from a paired phone with a newer app, offer its newer app to another phone, or upgrade an older Linux agent over a saved SSH login.
- Covey stays online in the background: the agent, SSH and app Tailscale keep running after the app leaves the screen or Recents (Settings → Stay online in the background, on by default).
- HTTP shares get short links you can type, like 192.168.1.5:8780/k7m3pq.
- Files marks shared items and lets you show their link or stop sharing them; a banner lists what is shared, and Home shows the running HTTP/FTP server.
- Share this app: serve the installed APK over HTTP/FTP so a nearby phone can install Covey from a browser.
- Vaults: Open with password. Each password opens its own vault, and a new password opens an empty vault that is saved only when you add something, so nobody can tell how many vaults exist.

## Pre-beta 1.0.12

- Remote desktop: see and control Linux (Wayland) desktops and Android phones from the app, in touch, trackpad-mouse or view-only mode, with resolution, frame rate and quality choices. Only screen changes are sent and quality adapts to the network, so a still screen uses almost no data.
- Share this phone's screen: allowed devices can watch it, and control it with Shizuku or Root (live touch and keys) or with the new Covey remote control accessibility service.
- Per-device remote desktop access (Off, View or Control) and new desktop:view and desktop:control access rules. Remote desktop is never allowed just because access rules are off.
- Access rules: rules with more than ten unnamed entries no longer clash, rules cannot name a missing group, and a group in use cannot be deleted.
- Desktop: a side navigation rail on wide windows, and the remote desktop viewer inside the app.
- Linux computers where Covey may use root (passwordless sudo) share their screen straight from the graphics driver: no approval dialog, any desktop or lock screen, GPU-encoded, and nothing is sent while the screen is still.
- Mouse wheel scrolling on Linux desktops now goes the right way.
- The real mouse pointer of a shared Linux screen (its shape and position) is drawn by the viewer, so it moves smoothly and stays sharp at any quality.
- Sound in remote desktop: hear the other device (Off, 32 or 64 kbps, Opus). Silence sends nothing, and sound never lags behind the picture.
- Shared clipboard: copy on one side and paste on the other in remote desktop sessions that allow control. Android viewers have a Send clipboard button.
- Shared phone screens follow rotation: turning the phone switches the stream to landscape or portrait without letterboxing, and taps stay exact.

## Pre-beta 1.0.11

- Parakeet on-device AI for Terminal voice typing: choose NVIDIA Parakeet TDT 0.6B v3 in Termux & Keyboard Settings. It runs fully offline after a one-time 586 MiB download (verified before use) and recognizes 25 European languages automatically.
- Faster releases: the build pipeline now builds APKs in parallel and caches Gradle.
- Speak Urdu, type Roman Urdu: choose Urdu → Roman Urdu as the Terminal voice language, or enable the new Covey Voice keyboard to dictate Roman Urdu (or English) in any app. Conversion runs on the phone.
- Use your phone's own keyboard in Termux: a new switch in Settings and in Termux & Keyboard Settings, with mic and keyboard buttons on screen.
- Better battery life: Home no longer starts Tailscale or WireGuard status checks while they are off, checks the inbox every 15 seconds instead of every 3, and open SSH sessions check access less often.
- FTP shares without a password now get a hard-to-guess user name, so nearby devices cannot open them by guessing the file name.
- Desktop: Terminal keyboard and font size settings are now saved.
- Verbose logging is now off by default in release builds.
- Covey Voice keyboard: ↵ adds a new line in multi-line fields instead of sending.
- Fixed text boxes in several dialogs (new vault, SSH host, access rules) that could stop responding after closing, and the Terminal no longer takes focus from a text box opened over it.

## Pre-beta 1.0.10

- Share any file or folder with devices that are not paired, over a web link with a QR code or over FTP. Shares are read-only, can have a password and an expiry, and accept only local, private and Tailscale networks by default.
- Encrypted vaults: create as many as you like, keep them in a cloud-synced folder and open them with Cryptomator-compatible apps. Add files from Files, preview, export, rename and delete inside a vault.
- Gallery grid view in Files and vaults, with built-in photo, video, audio and PDF viewers. Vault videos play directly without decrypting the whole file first.
- New matte app icon with an Android themed-icon layer.
- See what changed after each update, and read the release notes before installing one.
- Select several files or folders to copy, move, compress, add to a vault, recycle or delete them at once. Vaults can export and delete selections too.
- Rename files and folders, compress to ZIP, TAR.GZ or TAR, and extract .zip, .tar, .tar.gz, .tar.bz2 and .gz archives safely into a new folder.
- Moving within the same storage, such as inside Termux Home, is now instant, and large folders such as .gradle no longer hit the item limit.
- Fixed Terminal opening to a blank screen with only a cursor after a soft reboot: a frozen workspace is detected and restarted.
- Voice typing in Terminal: swipe up on Enter, review the recognized text, then Insert or Insert & Run. Uses on-device recognition when available.
- Font size presets: tap Aa in the Termux bar to cycle sizes, long-press to choose; presets are editable in Termux & Keyboard Settings.

## Pre-beta 1.0.9

- Pair Android agents through a saved SSH account and keep their identity.
- Compact `db1-` invitation codes for QR and clipboard pairing.
- Saved SSH devices open as named tmux tabs in the shared Terminal, which keeps running in the background.

## Pre-beta 1.0.8

- Simpler Add Device flow: scan or enter an invitation, show your invitation, or add an Agent, Agent via SSH or SSH-only device.
- Tailscale device picker for SSH setup, and sudo or root-assisted Linux agent setup with an unprivileged service.
- Terminal paths refresh after app or core updates.

## Pre-beta 1.0.7

- Nearby devices can pair over Tailscale after their Covey key and Tailscale tags are verified.

## Pre-beta 1.0.6

- Reinstall or uninstall a Linux agent from its saved SSH device.
- Hardened device connections, Linux SSH deployment and Terminal setup.
- Terminal backups keep hidden and `.env` files and skip generated build caches.

## Pre-beta 1.0.5

- Live progress while the Terminal sets itself up for the first time.
- Portrait-friendly fastfetch and selective Terminal Home backups.

## Pre-beta 1.0.4

- Fixed a terminal resize race on 64-bit ARM.

## Pre-beta 1.0.3

- Devices split into Direct and SSH tabs, with an on-demand Tailscale SSH picker.
- Upgrade a saved SSH device to a full Covey agent.
- Permissions wizard and automatic Terminal setup on first install.
