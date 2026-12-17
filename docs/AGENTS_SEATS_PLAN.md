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
| **Server Agent** | A full Covey agent without a UI on an always-on server (dubai, sin) that may also run the relay. It is paired like any device and listed in Devices as "Server Agent". |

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
4. **A Server Agent is a full agent** (owner, 2026-12-16, replacing "cloud holders hold only").
   Everything a device offers works on it: Agent SSH and the terminal, file transfers, Projects
   (browse, borrow, New Project) and Agents (accounts, seats, limit reads and chats running
   there). One safe default remains: **its 5-hour warm-ups are off** until the owner turns them
   on per account, because a warm-up shows the provider a Dubai or Singapore address on the
   owner's sign-in. The stored setting stays `role: "cloud"` (installs from before load as a
   Server Agent; `"server"` is accepted and stored as `"cloud"`).
5. **Warm-ups run once per account, not once per seat**, in the existing device order so two
   devices never both ping: computers by device ID, then phones, borrowed seats last. A Server
   Agent takes part only for the accounts whose warm-ups the owner turned on there (it then
   counts as a computer). A seat is a signed-in sign-in: a signed-out one is no seat and never
   pings, and an account without a 5-hour window, or whose longer window of the same model is
   used up, is not pinged (`windowBlocked`).

## Phases

| Phase | What | Evidence |
| --- | --- | --- |
| P1 | Accounts with seats: `seats.json`, "+ Seat" (sign in again to the same account), one warm-up per account, Server Agent role. New **Agents** screen: one card per account, shared limits, seat chips, filters All · Here · Lent · Borrowed; settings move to **Agent settings**. Profile groups leave the UI. | Go tests, Flutter tests, portrait Waydroid screenshots |
| P2 | Custody moves: seat identity travels with every hand-over; **Move to device** (receiver becomes home), **Keep here** (a borrower becomes holder and home), **Return to…** another device; idempotent transfers with parked copies until confirmed; old lend/hold peers keep working. | Go tests incl. interrupted transfers; laptop + Waydroid pair |
| P3 | Server Agent: headless `covey-core agent` (`covey-agent.service`) on dubai and sin with the Server Agent role, installed over SSH (or `scripts/deploy_covey_server.sh`) and paired as the owner's devices; a full agent whose 5-hour warm-ups default off; paired devices learn its kind from `/v1/device` (`capabilities.kind: "server"`) and label it "Server Agent". | In code: `covey-core server setup` writes `covey-agent.service` when missing; SSH install option "Server Agent"; Devices list and host pickers show the label. Deploying and pairing dxb and sin need the owner's go-ahead |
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

**Rules (all existing seat rules apply).**
1. The spare is the master of this login: only it refreshes the token and writes a new generation. Every other device, main included, is a borrower. A borrower never refreshes; it asks the master (a refreshed token is pushed to the master at once, the same `sync-hold` as other seats).
2. A borrowed copy returns by the Hub rule: idle, with access > 15 min and refresh > 1 day left.
3. If the spare is off, the Singapore checkpoint is the fallback master. Main may only take over with an explicit owner "recover" (as `ch recover-spare --confirm-off`), never automatically.
4. One generation counter; a stale generation is never written over a newer one (same no-overwrite rule as files).

**Phases.**
- **H0 (now, no code):** keep `ch`; the guards above stay. Add tests that `handoverSeats` skips a login whose directory `ch` controls, and that the `ch` seat shows "managed by ch" with its own limits (`ch usage --json`) in the Agents tab.
- **H1, Covey generation store:** a `claude-handoff` module in Go (`internal/agentchat/handoff`): reads and writes the same gpg generations and config so `ch` and Covey can run side by side; read-only first (status, expiry, usage), no writes.
- **H2, Covey master/borrow:** the spare's Server-Agent-style role "master" owns the generation; main and other devices borrow through the Hub rule; Singapore keeps the checkpoint (reuse the relay mailbox, no new service).
- **H3, scripts:** modular, owner-editable Covey scripts (per-agent launch wrapper, proxy choice for Singapore, pre/post hooks) replace `ch run`/`ch launch`; `ch` retired after one release of parity.

**Open points for the owner.** (1) "Spare is master": today `ch` calls the probook *main* and the spare the remote follower (`ch status`: "Main owns login (gen 40)"); confirm the spare should now own refreshes instead. (2) The spare gateway is currently unreachable from main (TLS EOF via the private relay, 2026-12-17), so H2 cannot be tested until it is back. (3) Does the VS Code hook on the spare stay?

### Limits on every device (owner, 2026-12-17)

Limits are read by running the agent's own program (`claude` usage request, `codex`, `qwen`) on the device that holds the seat, so the Hub must have those programs: `scripts/deploy_covey_server.sh` now installs them at user level (done on dubai 2026-12-17; `antigravity` has no arm64 Linux build to install yet). The Agents tab shows the Hub's accounts with every seat's limits, whether or not any device is borrowing it. The Projects "Usage limits" strip stays per device and shows what that device can use now: its own sign-ins and the seats it has borrowed. A borrower never needs the limits of seats it does not hold; it reads them from the Hub's card, and picks a seat in a new chat from the Hub's list (borrowing is then on demand).
