# Agent alerts, prompt box and wake-on-demand plan

Status: plan agreed with the user on 2026-12-08. Phases A and B are being implemented. Phase C's
code paths are built so they run without Firebase. Turning them on needs a Firebase project the
owner chooses (see "Gated").

## Goals

1. Know without opening a terminal when a CLI agent (Claude Code, Codex, agy, anything in tmux)
   on any paired device is waiting for input or has finished, as an Android notification plus
   an inbox in Covey. Tapping it opens the right terminal.
2. Answer comfortably from a phone: a prompt box that sends edited text, with voice, into the
   current terminal pane.
3. Stop a phone from waking its radio and CPU all night or on holiday when nobody uses Covey,
   without losing functionality. A paired device that needs the phone wakes it on demand.

## What keeps a phone awake today (2026-12-08 audit)

| Source | Where | Cost |
| --- | --- | --- |
| Foreground service, always started, battery exemption requested | `BackgroundService.kt` | Keeps the process and its network access through Doze |
| Relay control and parked WebSockets, idle ping every 25 s | `internal/transport/relay/relay.go` | Each ping wakes the cellular radio; with the radio's tail time it stays powered for a large share of every minute |
| Agent status write every 2 s | `cmd/covey-core/agent_main.go` | A CPU wakeup and a file write every 2 s whenever the CPU is up |
| Route refresh every 2.5 s | `agent_main.go` (`watchLAN`) | The same, plus interface scans |
| Relay settings poll every 10 s | `cmd/covey-core/agent_relay.go` | A database read every 10 s |
| Wi-Fi multicast locks held | `CoreRuntime.kt`, `LanCoordinator.kt` | Stop Wi-Fi from filtering multicast in power save; a known drain |
| App Tailscale (tsnet) and WireGuard keepalives | `TailnetCoordinator.kt`, `WireguardCoordinator.kt` | Only when enabled, but then constant |

## Phase A: alerts, inbox and prompt box

**Prompt box.** The terminal's voice panel becomes a general prompt box: it opens with the
Covey keyboard, keeps a draft, and dictation is a button inside it. **Send** pastes the text into
the current pane with bracketed paste and presses Enter, so a multi-line prompt reaches Claude or
Codex as one message. **Insert** pastes without Enter. It reaches the current tab in all cases:
local Termux, a paired device's tmux, or a saved SSH host. It is a button on the terminal
toolbar, and Enter ↑ keeps opening dictation.

**Sending alerts.** `covey notify` on any device:

- `--hook claude` reads a Claude Code `Notification` or `Stop` hook event from stdin.
- `--codex JSON` is Codex's `notify` program.
- `--title/--body/--kind` covers anything else (agy, scripts, `make && covey notify …`).
- It records the tmux pane it ran in (`$TMUX_PANE`: session, window, pane, window name, cwd),
  so the alert can reopen that exact place.
- The command only writes the alert to the agent's outbox (`STATE/alerts/outbox`) and exits at
  once, so it never delays the agent's hook.

**Subscriptions (implemented 2026-12-09, replacing `covey notify install` as the user path).**
A device asks for another device's agent alerts from its Agents tab: `covey agents subscribe
PEER on|paused|off` → POST `/v1/agents/subscription`. The other device accepts only when the
asker holds its "Terminal and commands" (`ssh`) grant (a refusal is recorded as a request for
the owner), stores it in `STATE/alerts/subscribers.json` and installs the hooks itself
(`internal/agentwatch.EnsureHooks`): Claude Code `UserPromptSubmit`, `PostToolUse`,
`Notification`, `Stop`; Codex `notify`. It repeats that at agent start and on each status read,
so an agent installed later is covered. The asker keeps its own record
(`STATE/alerts/following.json`) and accepts `/v1/alerts` only from devices it follows, not while
paused (409 `not_subscribed` / `alerts_paused`), with no text grant needed. `covey notify
install` remains for manual setups.

**Agent status and answers.** Every hook call records the agent's pane in
`STATE/alerts/agents/<key>.json` (key = tmux socket + pane, or program + directory outside
tmux): `working` (prompt submitted, tool ran), `waiting` (Notification), `done`/`failed`
(Stop / Codex turn complete). GET `/v1/agents` lists the live ones (closed panes and day-old
records are dropped) and, for waiting agents, reads the screen with `tmux capture-pane` and
parses the numbered choices ("❯ 1. Yes"). The outbox adds those choices to the alert before
sending. POST `/v1/agents/answer` types a choice digit, one line of text plus Enter, or one of
Enter/Escape/arrows/Tab into that pane with `tmux send-keys`, only for a recorded live pane and
only for a device with the `ssh` grant.

**Delivering.** The Covey agent sends outbox alerts only to subscribed, unpaused devices that
still hold the `ssh` grant: POST `/v1/alerts` over the device's normal route (direct, then
relay). A relay dial to a dozing phone triggers the relay's FCM wake push. An unreachable device
keeps the alert queued, retried with backoff (20 s doubling to 5 min) for an hour.

**Receiving.** Default on for phones; off for computers until turned on. Android shows each
alert on the "Agent alerts" channel. The phone's own Termux agents alert it too. Linux uses
`notify-send`. The inbox is a Home card listing unread alerts with device, agent, project, time
and kind. Tapping an alert or its notification opens that device's terminal and selects the
recorded tmux window. Access uses the per-device ACL resource `alerts`: a device whose ACL is
restricted can alert only if its rules allow `alerts`. Alerts carry no secrets beyond the
message text the agent printed.

## Phase B: fewer wakeups with nothing lost

Status 2026-12-08: done (see IMPLEMENTATION_STATUS). The largest saving was not in this list:
the per-listener 1 s link-lease poll, now event-driven.

1. The status file is written when something changed, at most every 2 s while the app is in the
   foreground, and every 60 s otherwise.
2. On Android, route refresh follows the network callbacks Covey already receives, with a 60 s
   safety poll instead of 2.5 s. Linux keeps its current timing.
3. Relay settings are re-read when the app changes them (it touches a marker file) and every
   60 s, not every 10 s.
4. Multicast locks are held only while the app is in the foreground or a discovery or pairing
   request is running. Background reachability on a LAN uses the unicast listener; mDNS
   announces are sent on network change and on request.
5. Active relay streams keep 10 s pings. Idle control connections keep 25 s pings in Always
   online mode, because carrier NAT timeouts vary. Phase C removes the idle connection.

## Phase C: wake on demand

Status 2026-12-08: the relay-side wake is built (see IMPLEMENTATION_STATUS). Firebase is the
`gymfi-app` project for now (DECISSIONS.md 17:05Z). Built: token registration over the control
connection, the push gateway, wake on dial (the relay holds the dial up to 20 s), agent dozing
(relay connections only) with a 2 min idle time, the Android receiver and the Relays switch.
Not built yet: the "Only while open" mode, stopping the foreground service while dozing, quiet
hours and per-device "may wake" toggles, signed presence publishing, and default-on.

**Modes** (Settings → Background, all three Android tiers):

- **Always online.** Today's behaviour, and the fallback without Google Play services.
- **Wake on demand.** The default once push is configured and the phone has Google Play
  services. Awake while the app is open, while any session, transfer, terminal tab, sync,
  remote desktop or user-enabled service (OpenSSH, proxy, tsnet) is active, and for an idle
  timeout afterwards (default 2 min, configurable). Otherwise **dozing**: the LAN listener stays
  (an idle socket costs nothing, and an incoming LAN connection wakes it), but there is no relay
  WebSocket, no keepalives, no multicast lock, no tsnet, WireGuard or timers.
- **Only while open.**

**Waking.** A paired device that cannot reach a dozing phone asks the relay to wake it:
`wake(target)` on its relay control connection. The relay checks that the requester is approved
to reach the target, rate-limits it (one per pair per 30 s, 200 per day), and asks the push
sidecar to send a high-priority FCM data message containing only `{"w":"1","n":nonce}`. The
phone's `FirebaseMessagingService` starts the background service (Android allows this from a
high-priority message) and the agent connects the relay and publishes its presence. The
requester waits up to 20 s, then connects, preferring a LAN endpoint from the presence. Alerts
from Phase A use the same wake. Quiet hours and per-device "may wake this phone" toggles limit
who can wake it and when; an alert that cannot wake the phone waits in the inbox.

**Presence and signalling.** While awake, a device publishes signed presence to its relays: its
addresses per interface, link kinds and listener port. It does this on every network change and
every N seconds (default 60 s, configurable), and announces on each local link (Wi-Fi, USB
Ethernet, hotspot) by mDNS at the same moments. A dozing phone publishes only on network change,
which Android delivers to a `PendingIntent` network callback even when the process is gone, so it
never wakes on a timer. A periodic publish while dozing is available as an option, with its
battery cost stated next to it.

**Push plumbing.**

- *Firebase settings at runtime.* The APK initialises Firebase from `FirebaseOptions` (API key,
  app ID, project ID, sender ID) that the owner's relay hands out. Builds and CI need no
  `google-services.json`, and devices without the settings simply stay in Always online.
- *Token registration.* The phone registers its FCM token with each relay over its signed control
  connection. The relay stores it per device and deletes it on revoke or remove.
- *Sending.* The FCM HTTP v1 sender is `covey-core push-gateway`, a Go sidecar using only the
  standard library: an RS256 JWT for the OAuth token, then an HTTPS POST. It runs next to the
  relay on the relay host, listening on loopback only, with the service-account key there
  (0600, never in Git). The Rust relay calls it, so the relay gains no TLS or JWT dependencies.
- *Not using push at all.* The other path, UnifiedPush or ntfy, can plug into the same wake
  interface later.

**Vendor notes.** On Vivo (Funtouch/OriginOS) and POCO (HyperOS), a high-priority FCM message
reaches an app that is not force-stopped. HyperOS also needs Autostart for Covey. The wiki will
list these steps per vendor and per tier. Root can additionally exempt Covey from Doze through
`deviceidle`, opt-in and reversible. Shizuku and Standard rely on FCM's own exemption.

## Gated

- **Firebase project.** Create a project and register `com.termux` (and `com.afzaltahir.covey` for older installs; the relay push config maps them in `app_ids`) with the release
  signer SHA-256 `43d1ccff…51f6` (and the debug signer). Create a service account limited to
  sending FCM messages. Needs the owner's choice of Google account; the CLI is currently signed in
  to an account used for another app.
- **Relay host deployment.** Deploy the new relay and sidecar on `dxb` and `sin` with the key.

## Verification

- Unit and integration tests for the hook parsers, outbox, delivery, wake rate limits, presence
  signing and the JWT sender (against a local fake OAuth/FCM server).
- Waydroid (two or three instances, see AGENTS.md): alerts between instances over direct and
  relay, inbox pull after downtime, prompt box send, Doze/appops background retries, dozing to
  awake on an incoming LAN connection.
- Phones: `dumpsys batterystats` before and after an idle night on the Vivo (Covey UID
  wakeups, mobile radio active time, Wi-Fi multicast time), and FCM wake latency from the
  ProBook once Firebase is configured. Recorded as hardware evidence.
