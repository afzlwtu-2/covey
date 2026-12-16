# Agents: accounts, seats and custody (plan, 2026-12-16)

The owner's agent sign-ins, the projects they work on, their limits and the 5-hour warm-up
grew as separate features (Accounts & limits, lend/borrow, profile groups, the Projects tab).
This plan gives them one model and one screen. Decisions are logged in `DECISSIONS.md`
(2026-12-16T05:49Z).

## Words

| Word | Meaning |
| --- | --- |
| **Account** | One identity at an agent's company: *Antigravity · gymfi*, *Claude · ch*. Limits (5-hour, weekly) belong to the account, so every seat of it shares them. |
| **Seat** | One sign-in (its own refresh token) of an account. Signing in to the same account again adds a seat: *gymfi #1*, *gymfi #2*. Seats are what move between devices. |
| **Holder** | The one device that has a seat's credentials right now. Only the holder can use or hand over the seat. |
| **Home** | Where a seat goes back to by default (the device that signed it in, unless moved). |
| **Cloud holder** | An always-on Covey agent on a server (dubai, sin) that only stores and hands over seats. |

## Rules

1. **One holder per seat.** A seat moves as a whole (credentials, warm-up receipts, known
   models). The giver parks its copy and never uses it again once the receiver confirms.
   Refresh tokens rotate, so two live copies would sign each other out.
2. **Any holder can hand a seat to any of the owner's paired devices**: lend it (home stays),
   move it (the receiver becomes home), or return it (back home, or to another device that
   should become its home). No central server is needed; a cloud holder is just a device
   that is always on.
3. **If the holder is off, its seats wait.** A laptop that keeps seats can lend them only
   while it runs; parking seats on a cloud holder keeps them available.
4. **Cloud holders hold only.** They never run agents, refresh tokens, read limits or warm up,
   so the provider never sees a Dubai or Singapore address on the owner's sign-ins.
5. **Warm-ups and limit reads run only on the owner's own devices** (laptop and phones in
   Pakistan), once per account, not once per seat, and in the existing device order so two
   devices never both ping.

## Phases

| Phase | What | Evidence |
| --- | --- | --- |
| P1 | Accounts with seats: `seats.json`, "+ Seat" (sign in again to the same account), one warm-up per account, cloud role switch (hold only). New **Agents** screen: one card per account, shared limits, seat chips, filters All · Here · Lent · Borrowed; settings move to **Agent settings**. Profile groups leave the UI. | Go tests, Flutter tests, portrait Waydroid screenshots |
| P2 | Custody moves: seat identity travels with every hand-over; **Move to device** (receiver becomes home), **Keep here** (a borrower becomes holder and home), **Return to…** another device; idempotent transfers with parked copies until confirmed; old lend/hold peers keep working. | Go tests incl. interrupted transfers; laptop + Waydroid pair |
| P3 | Cloud holder: headless `covey-core agent` on dubai and sin with `role: cloud`, installed over SSH and paired as the owner's devices; seats stored in a vault, lent with the same protocol. | In code (0.2.57): `covey-core server setup`, SSH install option "Covey server"; deployment needs the owner's go-ahead |
| P4 | Relay role inside `covey-core` on the cloud holders (WebSocket through Caddy, signed policy, push wake). The Rust relay keeps running until the Go relay has soaked. | In code (0.2.57): `covey-core relay-serve` (`internal/relayserver`) passes the relay client suite; the Rust relay stays the fallback |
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
`Settings.role` is `""` (device) or `"cloud"` (hold only).
