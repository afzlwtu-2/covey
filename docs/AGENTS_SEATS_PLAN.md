# Agents: accounts, seats and custody (plan, 2026-12-16)

The owner's agent sign-ins, the projects they work on, their limits and the 5-hour warm-up
grew as separate features (Accounts & limits, lend/borrow, profile groups, the Projects tab).
This plan gives them one model and one screen. Decisions are logged in `DECISSIONS.md`
(2026-12-16T05:49Z). The owner replaced the hold-only "cloud holder" with the **Server Agent**
later on 2026-12-16 (rule 4 below).

## Words

| Word | Meaning |
| --- | --- |
| **Account** | One identity at an agent's company: *Antigravity · gymfi*, *Claude · ch*. Limits (5-hour, weekly) belong to the account, so every seat of it shares them. |
| **Seat** | One sign-in (its own refresh token) of an account. Signing in to the same account again adds a seat: *gymfi #1*, *gymfi #2*. Seats are what move between devices. |
| **Holder** | The one device that has a seat's credentials right now. Only the holder can use or hand over the seat. |
| **Home** | Where a seat goes back to by default (the device that signed it in, unless moved). |
| **Server Agent** | A Covey agent without a UI on an always-on server (dubai, sin) that keeps and lends seats (custody only: it runs no agent program) and may also run the relay. It is paired like any device and listed in Devices as "Server Agent". |

## Rules

1. **One holder per seat.** A seat moves as a whole (credentials, warm-up receipts, known
   models). The giver parks its copy and never uses it again once the receiver confirms.
   Refresh tokens rotate, so two live copies would sign each other out.
2. **Any holder can hand a seat to any of the owner's paired devices**: lend it (home stays),
   move it (the receiver becomes home), or return it (back home, or to another device that
   should become its home). No central server is needed; a Server Agent is just a device
   that is always on.
3. **If the holder is off, its seats wait.** A laptop that keeps seats can lend them only
   while it runs; parking seats on a Server Agent keeps them available. A Server Agent lends
   every seat it keeps (a seat its own chats are using is refused until they stop).
4. **A Server Agent is custody only** (owner, 2026-12-17, replacing "a full agent" of 2026-12-16
   and, before it, "cloud holders hold only"). It keeps, lends, moves and mirrors seats, serves
   Agent SSH, file transfers, Projects and the relay, but runs no agent program and asks no
   provider anything (see "Hub is custody only"). The stored setting stays `role: "cloud"`
   (installs from before load as a Server Agent; `"server"` is accepted and stored as `"cloud"`).
5. **Warm-ups run once per account, not once per seat**, in the existing device order so two
   devices never both ping: computers by device ID, then phones, borrowed seats last. A Server
   Agent never takes part (custody only: a ping would show the provider a server address). A seat is a signed-in sign-in: a signed-out one is no seat and never
   pings, and an account without a 5-hour window, or whose longer window of the same model is
   used up, is not pinged (`windowBlocked`).

## Phases

| Phase | What | Evidence |
| --- | --- | --- |
| P1 | Accounts with seats: `seats.json`, "+ Seat" (sign in again to the same account), one warm-up per account, Server Agent role. New **Agents** screen: one card per account, shared limits, seat chips, filters All · Here · Lent · Borrowed; settings move to **Agent settings**. Profile groups leave the UI. | Go tests, Flutter tests, portrait Waydroid screenshots |
| P2 | Custody moves: seat identity travels with every hand-over; **Move to device** (receiver becomes home), **Keep here** (a borrower becomes holder and home), **Return to…** another device; idempotent transfers with parked copies until confirmed; old lend/hold peers keep working. | Go tests incl. interrupted transfers; laptop + Waydroid pair |
| P3 | Server Agent: headless `covey-core agent` (`covey-agent.service`) on dubai and sin with the Server Agent role, installed over SSH (or `scripts/deploy_covey_server.sh`) and paired as the owner's devices; custody only (no agent program, no warm-ups); paired devices learn its kind from `/v1/device` (`capabilities.kind: "server"`) and label it "Server Agent". | In code: `covey-core server setup` writes `covey-agent.service` when missing; SSH install option "Server Agent"; Devices list and host pickers show the label. Deploying and pairing dxb and sin need the owner's go-ahead |
| P4 | Relay role inside `covey-core` on the Server Agents (WebSocket through Caddy, signed policy, push wake). The Rust relay keeps running until the Go relay has soaked. | In code (0.2.57): `covey-core relay-serve` (`internal/relayserver`) passes the relay client suite; the Rust relay stays the fallback |
| P5 | Projects on the same custody model (home, holder, return to any device) and a tidier Projects tab: projects list with Here · Lent · Borrowed filters, borrow from any device that holds a copy. | Go + Waydroid |

## Agents screen (P1)

```
Agents                                          ↻  ⋮ (Agent settings, Borrow, Add login)
[This device] [POCO] [Vivo] [dubai]
[All] [Here] [Lent] [Borrowed]
┌ ◆ Antigravity · gymfi                        Pro ┐
│ 5h  ███████░░░░  62%   resets 14:05Z            │
│ week ██░░░░░░░░  18%                             │
│ Warm-up ● on · from probook · window until 15:10Z│
│ Seats  [#1 here ✓terminal] [#2 → POCO] [+ Seat]  │
└──────────────────────────────────────────────────┘
```

- Tapping a seat opens its sheet: Use in new terminals, Borrow to this device (a seat on another
  device), Move to device…, Return, Keep here, Sign in again, Sign out. Only actions that apply show.
- **No lend switch (owner, 2026-12-16).** Every signed-in seat a device holds is lendable to the
  owner's paired devices whose access allows agents ("Terminal and commands"; the server refuses
  the others before the chat API). A signed-out sign-in is no seat and cannot be lent. Settings
  files with the old `lend` list still load; the list is ignored and dropped on the next save.
- **Device strip (owner, 2026-12-16).** Above the accounts: This device, then the paired devices.
  Picking one shows its accounts and seats through the chat API; a device that refuses or cannot
  be reached shows what failed and what to do, and its chip is marked.
- The card's limits come from a seat on this device (any seat reads the same account).
- **Agent settings** (overflow): Questions from agents, warm-ups on this device, failover order,
  advanced logins, protocol checks, chats I operate on other devices.

## Data (P1)

`STATE/agentchat/seats.json`: `{"<agent>/<sign-in>": {"account": "gymfi", "id": "<16 hex>",
"home": "<device id>"}}`. A sign-in without an entry is its own account (seat 1). The API adds
`seat_account`, `seat`, `seat_id` and `seats` (count) to each account; older apps ignore them.
`Settings.role` is `""` (device) or `"cloud"` (Server Agent; `"server"` is stored as `"cloud"`).
A paired device's `/v1/device` answer carries `capabilities.kind: "server"` on a Server Agent;
the caller keeps it as `peer-kind.<id>` and the `peers` list and `peer-status` return it as
`kind`.

## Seat Hub (owner, 2026-12-17)

The owner asked for one owner of all seats. Code: `internal/agentchat/seat_hub.go`, Agents tab
`hub_card.dart`, API `GET/POST /v1/chat/seat-hub` (and `POST /seat-hub/mirror`).

- **Hub.** `Settings.Hub` is the device ID that owns and lends every seat (a Server Agent such as
  dubai, or any device); empty keeps today's behaviour (each device lends its own). Setting it on
  one device tells the paired ones; a device with no Hub adopts the one a paired Server Agent
  declares (checked every 5 minutes).
- **Only the Hub lends** (`mayLend`). Every other device borrows, gives new seats to the Hub
  (`handoverSeats`: a finished "+ Seat" and any Covey-held sign-in that was busy; it runs every
  30 s and moves with `MoveSeat`, so the Hub becomes home) and pushes a refreshed token to the
  Hub within 5 s (`sync-hold`, which replaces the Hub's parked copy).
- **Idle return.** A borrowed seat of the Hub goes back after 3 idle minutes when its access
  token has more than 15 minutes and its refresh token more than a day left (a lifetime a
  sign-in does not state counts as fine); otherwise after an hour idle (owner's wording: "if
  refresh expiry is still greater than 15 minutes for access token and 1 day for refresh token").
- **Backup.** `Settings.HubBackup` (kept on the Hub, learned by the others). The Hub copies every
  seat to the backup when one changes (`mirrorSeats`, 30 s); the backup keeps the copies aside.
  After 3 missed checks the Hub counts as down and the backup lends (`hubID`), installing the
  copies once (`promoteMirror`); when the Hub answers again the backup's seats go home through
  `handoverSeats`, newest tokens included.
- **No seat.** A device's own default sign-in with no credentials (`signed_out`) and an API-key or
  token-plan Qwen (`seatless`) are never counted or numbered.
- **Agents tab.** The device strip is gone: the tab shows the serving device's accounts (the Hub,
  its backup while it is down, this device when there is no Hub) under a Hub card.
- **Relay.** `covey-core agent --relay-name …` runs the relay inside the agent (`relay_embed.go`);
  `server setup --relay` writes one `covey-agent.service` and keeps the old relay unit as
  `covey-relay.service.pre-embedded-<UTC>`.

## The `ch` Claude login (owner, 2026-12-17) — plan, not built

**What `ch` is today.** `~/.local/bin/ch` (2.9 k-line Python, config in `~/.config/claude-handoff/`) keeps one Claude login (gen N, a gpg-encrypted checkpoint) moving between two laptops: *main* (probook) and the *spare*. A Singapore mailbox relays generations, a day gateway lets main run prompts through the spare, and automatic mode syncs on VS Code open or close. Covey sees it only as the detected login `claude/ch` (`ch run --`, usage `ch usage --json`).

**What protects it now (verified in code).**
- `canOfferLoan` refuses a login whose directory `ch` controls (`chControlsLoanDir`), so nobody can borrow it.
- `handoverSeats` and `MoveSeat` only touch Covey's own sign-ins under `STATE/agentchat/signins/`. `ch`'s profile lives in `~/.local/state/claude-handoff/profile`, so the Hub never moves, refreshes or returns it.
- Command logins (`ch run --`) are never lendable (`canOfferLoan`).
So the Hub cannot break `ch` or the spare today. Nothing in Covey writes the `ch` profile.

**Goal.** Replace `ch` with Covey modules: one Claude login that the spare always owns, that Covey can lend to other devices through the Hub, and that keeps the Singapore relay as the checkpoint store, with `ch` kept until parity.

**Rules (owner correction 2026-12-17; all existing seat rules apply).**
1. The spare is a friend's laptop and the **original sign-in owner**: it is the *main* of this login and also handles a revoked token (re-login). The owner never touches it and must never make it show "Claude is not logged in" in VS Code. The owner's laptop (probook) and every other device only **borrow** from it without blocking its work, or run through it as a proxy (`ch day`-style).
2. A borrowed copy is read-only for the owner's side: probook never refreshes or re-logs-in a login the spare owns; it asks the spare (through Singapore or directly). If the spare cannot be reached, probook keeps using the copy it has until it expires and says so; it never claims the login.
3. The Hub (dubai) is not involved: this login never goes to a cloud device, and `ch`'s profile is never moved by the seat Hub. Borrow and return follow the Hub's idle rule (access > 15 min, refresh > 1 day) between probook and the spare only.
4. One generation counter; a stale generation is never written over a newer one.

**Phases.**
- **H0 (now, no code):** keep `ch`; the guards above stay. Add tests that `handoverSeats` skips a login whose directory `ch` controls, and that the `ch` seat shows "managed by ch" with its own limits (`ch usage --json`) in the Agents tab.
- **H1, Covey generation store:** a `claude-handoff` module in Go (`internal/agentchat/handoff`): reads and writes the same gpg generations and config so `ch` and Covey can run side by side; read-only first (status, expiry, usage), no writes.
- **H2, Covey owner/borrow:** the spare owns the generation (it runs Covey in a no-UI owner role, or `ch` keeps owning until that exists); probook and other devices borrow through the Hub rule; Singapore keeps the checkpoint (reuse the relay mailbox, no new service).
- **H3, scripts:** modular, owner-editable Covey scripts (per-agent launch wrapper, proxy choice for Singapore, pre/post hooks) replace `ch run`/`ch launch`; `ch` retired after one release of parity.

**Open points.** (1) Today `ch status` says "Main owns login (gen 40)" for probook; the build must flip that so the spare owns generations and probook is the borrower. (2) The spare gateway is currently unreachable from main (TLS EOF via the private relay, 2026-12-17), so H2 cannot be tested until it is back. (3) Does the VS Code hook on the spare stay?

### Hub is custody only (owner, 2026-12-17)

The Hub (dubai, in the UAE) never runs an agent CLI and never calls a provider (usage, refresh, chat), because a provider that sees a foreign IP signs the owner out. Only the borrowing device runs CLIs and refreshes tokens; it pushes refreshed tokens and the limits it read back to the Hub, which shows them as the last known (with their age). A seat that nobody has borrowed shows no limits until someone reads them by borrowing it. Agent CLIs are therefore never installed on a Server Agent (`scripts/deploy_covey_server.sh` no longer installs them).

**What a Server Agent (`Settings.Role == "cloud"`) refuses** (`internal/agentchat/hub_custody.go`, `ErrCustodyOnly`, HTTP 403 `custody_only`): a new chat (`Create`), limit reads (`Quotas`, `accountQuotaAge`, the background `runQuotas`), 5-hour warm-ups (`keepTick`, `WarmupNow`, `ping`), protocol checks (`smokeTick`, `RunSmoke`), terminal commands (`TerminalCommandFor`), sign-ins and new seats (`StartSignin`, `StartSeat`: sign in on a device, `handoverSeats` gives the seat to the Hub) and `RefreshSeatQuota`. As the backstop, `Launcher.command` (the one place that builds any agent process: chats, MCP lists, history, usage commands) fails there through `Launcher.Deny`, so no other path can start a program. Custody work (lending, parking, moving, mirroring, `sync-hold`) is unchanged.

**Seats without a program.** `accountList` on a Server Agent lists every seat it keeps even when no program is installed: seat number and count, `lendable`, never `signed_out`, no default sign-in of its own, and `can_warmup`, `warmup`, `can_terminal` false. `GET /v1/chat/seat-hub` carries `custody_only: true`.

**Quota reports (JSON the app needs).**
- A borrower reports the limits it read for a borrowed seat to the lender: `POST /v1/chat/signins/{provider}/{name}/lend` with `{"action":"report-quota","lease":"<hold id>","quota":{"plan":"max","limits":[{"window":"5h","used_percent":23,"resets_at":1797000000}],"text":"","updated":1797000000}}`. It sends a newer reading at most every 30 s (every 5 minutes after a refusal from an older Hub), from `tendHeld` (5 s tick). The same `quota` object rides on `release-hold` (a return) and on `SeatTransfer.quota` (a seat handed to the Hub, and the Hub's mirror copies to its backup), so a seat never arrives without its last reading. Only the device that holds the loan may report (`409 lease_ended` otherwise).
- The Hub keeps one reading per seat in `STATE/agentchat/hub-quotas.json` (`{"claude/gymfi":{"quota":{...},"by":"<device id>","by_name":"POCO"}}`). An older reading never replaces a newer one, an empty or failed read is dropped (the last good one stays; an `error` is never stored), a reading with no plan keeps the known plan, and the file survives a restart. A seat that leaves the Hub drops its reading.
- The Hub serves it as that seat's `quota` in `accounts[].quota` (`GET /v1/chat/accounts`), in `GET /v1/chat/quota?accounts=1` and in the overview's `quotas`. New `quota` fields: `stale` (the reading is older than 15 minutes, or there is none yet), `reported_by` (device ID) and `reported_by_name`; `updated` is when the borrower read it (unix seconds, 0 when no borrower has reported). `error` is always empty on a Server Agent, so the app shows "read by POCO 4 min ago" or "no reading yet", never "not signed in". A window whose `resets_at` has passed is the app's to show as reset.
- **Fresh reading by borrowing.** The app asks its own device: `POST /v1/chat/seat-hub/quota` (local only) with `{"provider":"claude","name":"gymfi","peer":"<Hub device id, optional: defaults to the Hub>"}`. The device borrows the seat, reads its limits with its own program, reports them, gives the seat back with the refreshed tokens and answers with the `quota` it read (`error` set when its read failed). A seat this device already borrows is read and kept; a seat lent to another device answers `409 signin_busy`. The seat is lent for a few seconds meanwhile.
- Not done: a lender that is not a Server Agent still reads its own seats and still shows "lent to X" for a seat that is out; it stores the reports but does not serve them.

### Persistent seat assignments (2026-12-17)

**Every device is an owner (owner, 2026-12-17).** There is no lending or borrowing: a device owns a seat until another device takes ownership of it, and any device can take a seat its owner is not using (online: the owner parks it and sends its latest copy; offline: the Hub restores its synced copy). **A seat in an open chat's sign-ins never moves**, even with force: the chat's current sign-in and every sign-in in its Sign-ins rotation and fallback, for chats whose agent is open (starting, idle, working, waiting) or that resume by themselves (loop, usage-limit wait, retry). A sleeping chat with nothing scheduled does not hold its seats; reopening it claims its seat again. The owner refuses `release-held` with `a chat on <device> uses this seat (<chat>)`; it reports those seats to the Hub every 30 s when they change (`POST /seat-hub/seat-chats`, refreshed every 10 min, kept 3 days in `hub-seat-chats.json`; a device can only report seats it owns), so the Hub refuses an offline takeover too and lists the seat with `in_chat`. The app shows such a seat as "in a chat on <device>" with no Own here, and New chat does not offer it. Code: `seat_chats.go`.

An upgraded custody-only Hub assigns a supported seat to one device. A newly registered seat starts on its signing device when both devices support assignments. It has a preferred home and keeps its stable sign-in name on each receiving device. Starting a saved chat on that device can claim its old seat again. The current holder keeps the seat through idle periods. When another paired device requests it, the Hub asks the current holder to park the exact lease and send its latest credentials before issuing a new lease. An active CLI, an unavailable holder or an incomplete return keeps the lease in force. An orderly agent shutdown can park its idle seats. A crash after a provider rotates a token can leave the last acknowledged copy older than the provider's current sign-in.

The Hub encrypts checked-out recovery copies on disk and the backup encrypts received recovery snapshots using their respective device-local keys. The Hub remains the sole source of assignments. Updated backup devices keep the encrypted snapshots for recovery. A relay timeout never promotes an assignment recovery snapshot into a second issuing Hub. Before sending these snapshots the Hub verifies that the backup understands recovery-only copies.

Agents shows the newest successful limits reading across the seats of a profile. Refresh checks the local seat if available. The Hub asks a remote holder to read limits through its official CLI. A free Hub seat can be used briefly for an explicit refresh. Five-hour warm-up uses the holder's existing preference and eligibility checks, including longer windows for the same model. Approved clients reserve the profile's window with the Hub before sending that tiny prompt. Each reservation covers all of that profile's seats and a completed holder reports the provider's resulting reset time. The Hub runs no provider clients.

Antigravity retains its existing official-CLI sign-in flow. Its assigned-seat recovery is gated pending provider confirmation. Qwen API keys and token plans remain separate from OAuth seats. Provider calls keep the device's normal egress.
