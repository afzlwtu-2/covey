# Agent Hub plan (approved 2026-12-12; phase 2 in 0.1.39)

One Covey-managed home for everything the coding agents share on a device: the shared rules
(`AGENTS.md`), memories, topic guides, MCP servers, temporary agent sessions and credentials.
Credentials are encrypted on disk and opened only through Covey. Covey shows the hub in the
Agents tab of every device, and a paired device the owner trusts can browse another device's hub.

Nothing moves until the owner approves this plan. The visual design (phone and desktop screens,
flows) is published as the "Agent Hub design" artifact.

## What exists today (laptop)

| Today | Role | Read by |
|---|---|---|
| `~/AGENTS.md` | shared rules | Claude Code (walks up from the project), `~/.codex/AGENTS.md` and `~/.qwen/QWEN.md` symlinks, `~/.claude/CLAUDE.md` pointer |
| `~/AGENTSMD/*.md` | owner memories (`MEMORIES.md`), credentials index, topic guides | agents, by path from `AGENTS.md` |
| `~/.config/agent-secrets/` | plaintext secrets (0600 files, sub-folders per service, `ssh-creds/<user>@<ip>`, keystores, env files, two symlinks) | agents and wrappers such as `~/.local/bin/mcp-appwrite`, by path |
| `~/@TempAgentSessions/<slug>/` | resumable non-project sessions | agents, on request |
| per-agent MCP config (`~/.claude.json`, `~/.codex/config.toml`, `~/.qwen/settings.json`, agy) | MCP servers, registered once per agent | each CLI |

The phones carry their own `~/AGENTS.md` and `~/AGENTSMD/` in Covey's Termux, updated by hand over SSH.

## Layout after migration

```
~/.afzl-covey/                 (0700; path is a Covey setting, default ~/.covey-hub on other machines)
  AGENTS.md                    shared rules
  memories/MEMORIES.md         owner memories
  guides/*.md                  topic guides (flutter, android-testing, network-data, …)
  sessions/<slug>/             was ~/@TempAgentSessions
  mcp/servers.json             one MCP registry; Covey writes each agent's own config from it
  secrets/                     encrypted store (below); no plaintext ever
  hub.json                     index: entries, kinds, tags, which agents link where
```

Links Covey owns and repairs (Settings → Agent Hub → Links):

- `~/.claude/CLAUDE.md` imports `@~/.afzl-covey/AGENTS.md` (Claude Code no longer finds a
  `~/AGENTS.md` by walking up, so the import replaces it).
- `~/.codex/AGENTS.md`, `~/.qwen/QWEN.md`, `~/.gemini/GEMINI.md` and agy's rules file are symlinks to it.
- Paths inside `AGENTS.md` are rewritten (`~/AGENTSMD/x.md` → `~/.afzl-covey/guides/x.md`,
  secret paths → `covey secret …` commands).
- Covey-held sign-ins (`STATE/agentchat/signins/…`) keep sharing the device config, so they
  see the same rules and MCP servers.

## Credentials: encrypted store

- **Keys.** A random 256-bit master key encrypts every secret (AES-256-GCM, one nonce per
  write, the entry name as associated data). The master key is stored only wrapped twice:
  by the unlock key and by a recovery key.
- **Unlock key** = scrypt(PIN or passphrase) combined with a device key that never leaves the
  device: Android Keystore (hardware-backed, rate-limited) on phones, a key in the agent's
  private state (0600) on Linux, later the Secret Service or a TPM. A short PIN copied off the
  device with the store is useless without the device key; on the device, five wrong PINs
  add growing delays.
- **Recovery key.** 24 words / 32 base32 characters, shown once at setup, typed back to
  confirm. It opens the store on any device (new laptop, reset phone) and sets a new PIN.
- **Format.** `secrets/index.enc` (names, kinds, hosts, users, URLs, notes, tags) and
  `secrets/blobs/<id>.enc` (values, files such as `.jks`, `.p12`, `.env`). Index and blobs are
  both encrypted; names can optionally be readable without unlock (decision below).
- **Kinds.** SSH login (host, port, user, password or key), API token, password, env file,
  keystore or certificate, URL with basic auth, free note. Each kind has its own fields and
  actions.
- **Agents read secrets through Covey, never by path.**
  - `covey secret get <name>` prints a value on stdout.
  - `covey secret env <name> -- cmd` runs `cmd` with an env file applied.
  - `covey secret file <name>` puts a file on a RAM-only lease and prints its path.
  - `covey secret ssh <name>` connects using the stored password or key.

  All four go through the agent's private socket (`STATE/chat.sock`, same uid only), work
  only while the hub is unlocked, and every read lands in the activity log (time, device,
  agent, chat, entry).
- **File leases.** Files a tool needs by path go to `$XDG_RUNTIME_DIR/covey-secrets/<lease>/`
  (tmpfs, 0700) or the app's no-backup cache on Android. They are removed when the lease ends
  (default 10 min), on Lock and at agent start, and tmpfs is gone after a reboot anyway.
  Nothing decrypted is written to normal disk.
- **Recovery after a crash, and stray plaintext.** At start and at each chat's turn end Covey:
  - wipes expired or leftover leases;
  - encrypts anything an agent dropped into `secrets/inbox/` (the one place an agent may write
    a new credential), then removes the plaintext;
  - flags plaintext secret files in known places: the old `~/.config/agent-secrets`, `*.bak`
    copies, world-readable files.

  On SSDs a removed plaintext file cannot be guaranteed erased, and the plan says so in the UI.
- **Locked requests.** When an agent asks while the hub is locked:
  - attended mode: Covey shows a notification with **Unlock** on the device and on followed
    phones, and the agent waits up to 2 minutes;
  - unattended mode: the read fails with a clear message.

  The owner can keep the hub unlocked for a working session (1 h, 8 h or until Lock).
- **MCP wrappers** (`mcp-appwrite`, …) switch from key files to `covey secret get`; the MCP
  registry can name `covey-secret://<name>` in an env value and Covey resolves it at launch.

## Remote access (from another Covey device)

- A new per-device grant, **Agent Hub**, off by default, with three levels:
  - *names only*: entries, hosts and users, no values;
  - *read*: values after unlock;
  - *manage*: add, edit and delete.
- The remote device sends the PIN over the existing mTLS peer channel. The owning device
  unwraps with its own device key, so the key never travels.
- Reveal asks for the phone's biometric or screen lock each time. Copy clears the clipboard
  after 30 s, and every remote read is logged with the reading device's name.
- Markdown files (rules, memories, guides, session notes) follow the same grant: *names only*
  lists them, *read* opens them, *manage* edits them.

## Screens (phone and desktop)

Agents tab → **Hub** (icon beside history, accounts and devices). A device picker at the top
works like the rest of the Agents tab (this device, or a paired device with the grant).

- **Hub home**:
  - phone: a list with counts;
  - desktop: a left rail with Rules, Memories, Guides, MCP servers, Credentials (lock state),
    Sessions and Activity, plus a list pane and a detail pane;
  - a status strip for lock state with its timer, plaintext warnings and broken links.
- **Markdown viewer and editor**, shared by the hub, the chat screen (tap a `.md` path or an
  attached `.md`) and the file manager (open a `.md`):
  - rendered by default, with a Source toggle and an outline sheet that jumps to headings;
  - find in page;
  - Edit opens the source with the Covey keyboard on phones, and a side-by-side preview on
    desktop;
  - saves are atomic, the next agent turn picks them up, and there is a conflict banner when
    an agent changed the file meanwhile.

  The renderer extends `chat/markdown.dart` with tables, task lists, links, heading anchors,
  front matter and `@` imports shown as links.
- **Credentials**:
  - search and filter chips by kind;
  - SSH logins show `user@host:port` and an actions row: Open terminal, Copy `ssh` command,
    Copy password;
  - values stay masked until Reveal;
  - an entry's page shows its fields, notes, which agents read it lately, and a Rotate/Replace
    action.
- **MCP servers**: one list across agents:
  - each server has a switch per agent (Claude Code, Codex, Qwen, Antigravity) and a health
    dot;
  - Add takes a command or URL, env values and secret references;
  - Covey writes every agent's config and shows a diff first.
- **Sessions**:
  - each card shows the slug, agent, created and updated times, and the next step from its
    `PROGRESS.md`;
  - actions: Resume in a chat (uses the stored resume command or session ID), Open notes,
    Archive.
- **Activity**: secret reads, edits, unlocks, failed PINs and link repairs.

## Migration flow (one wizard, reversible for 7 days)

1. **Scan**:
   - shows what will move and what links change;
   - counts files and checks each with XXH64;
   - names plaintext risks.
2. **Choose PIN or passphrase**:
   - biometric unlock on phones;
   - shows the recovery key, which must be typed back.
3. **Move and encrypt**:
   - copy into `~/.afzl-covey`;
   - verify XXH64;
   - encrypt credentials into the store;
   - rewrite links and `AGENTS.md` paths;
   - restart nothing: running agents keep their open files.
4. **Check**: a fresh Claude Code, Codex and Qwen each report that they loaded the rules, and
   `covey secret get` works for a test entry.
5. **Clean up**:
   - originals are deleted once every copy is verified (owner decision 2026-12-13: no Undo,
     nothing kept on disk);
   - plaintext credentials are deleted by `covey secret import --remove` after each value
     reads back identical; files in symlinked project folders stay.
6. **Phones**: the same wizard runs on each phone, and can copy shared rules and guides from
   the laptop over LAN. Credentials are never copied unless the owner picks them.

## Phase 2 as built (0.1.39)

- `internal/hubstore`: `~/.afzl-covey/secrets/` with `store.json` (public key, scrypt salt,
  the private key wrapped by PIN + device key and by the recovery key, the index key wrapped
  by the device key and sealed to the public key), `index.enc` (entries, under the index key),
  `blobs/<id>.enc` (values sealed to the public key with X25519 + HKDF + AES-256-GCM, AAD = id),
  `leases.json`, `activity.jsonl`, `inbox/`. The device key is `STATE/hub-device.key` (0600).
  Writes need no PIN; reads need the private key in memory. scrypt N = 2^15.
- Grants in memory: the device (`""`, with an end time or until Lock), `chat:<id>` (until the
  chat stops, is removed or Lock), `peer:<device>/<chat>` (12 h), `ticket:<t>` (15 min, from
  New chat, claimed by `CreateRequest.hub_ticket`). Wrong PINs: 3 free, then 30 s doubling to
  1 h, persisted in `store.json`.
- PIN prompt: `GET /hub/secrets/item?wait=` (and `POST /sessions/{id}/secret-wait` for a paired
  device's credential) sets `Info.secret_wait`, marks the chat waiting and raises a "secret"
  attention without answer buttons; `POST /hub/store/unlock {pin, chat[, device]}` releases it.
  The PIN reaches only this endpoint (forwarded over mTLS to `device` when set).
- Paired devices (through `/peer/<id>/`, under Terminal and commands until phase 4's grant):
  list, read and lease with a per-chat grant, write back values; no set-up, import, delete,
  device-wide unlock, PIN change or file leases.
- `covey secret list|get|env|file|ssh|lease|put|release|status [--device D] [--wait S]`.
  File leases: `$XDG_RUNTIME_DIR/covey-secrets/<expiry>-<rand>/` on Linux,
  `STATE/secret-files/` on Android; swept every 20 s and at start.
- Not yet: Android Keystore device key and fingerprint unlock, the Agent Hub grant, moving
  `AGENTS.md` (phase 3), and telling agents about `covey secret` in the rules.

## Phase 3 as built (0.2.7)

- `internal/hubmigrate`: `ScanHome` lists every file of `~/AGENTS.md`, `~/AGENTSMD/` and
  `~/@TempAgentSessions/` with its XXH64 and the target (`AGENTS.md`, `memories/MEMORIES.md`,
  `guides/…`, `sessions/…`); a different file already in the hub is a conflict and nothing
  moves. `Apply` copies each file without replacing one (`.part` + hard link), checks XXH64,
  rewrites `~/AGENTSMD/…`, `~/@TempAgentSessions` and `~/AGENTS.md` in the rules, memories and
  guides (session notes stay as written), moves the originals into
  `~/.afzl-covey/.rollback/<id>/files/` and records every link's previous state there.
- Links (`CheckLinks`, `RepairLinks`): `~/.claude/CLAUDE.md` gets `@~/.afzl-covey/AGENTS.md`
  (the old pointer's path and its "loads it on its own" claim are rewritten); `~/.codex`,
  `~/.codex-*`, `~/.aisw/profiles/codex/*`, `~/.qwen/QWEN.md`, `~/.gemini/GEMINI.md` (and an
  existing `~/.gemini/AGENTS.md`) and `~/.config/opencode/AGENTS.md` become symlinks. An
  agent's own rules file (other content, or an `AGENTS.override.md`) is left and shown as
  custom.
- Old paths: `~/AGENTS.md`, `~/AGENTSMD/` and `~/@TempAgentSessions` are deleted when the move
  finishes (owner decision 2026-12-13 replaced the 7-day Undo). `Cleanup` (at most hourly from
  `GET /hub`) ends the rollbacks and compatibility links older versions left.
- API (this device only): `GET|POST /hub/migrate`, `POST /hub/links/repair`; `GET /hub`
  carries `migration` (links, old paths). CLI: `covey hub status|scan|migrate|repair`. App: the Hub screen's card and review
  sheet (`app/lib/features/chat/hub_migrate.dart`).
- Not moved: credentials (the encrypted store's own import needs the owner's PIN). Secret
  paths in the rules are rewritten to `covey secret` only after that import.

## Phase 4 as built (0.2.7)

- Grant: `hub:names`, `hub:read`, `hub:manage` in a device's explicit access (manage ⊃ read ⊃
  names; `storage.HubAccess`). Only an explicit grant counts: ACL rules and tags never open
  it, and the terminal grant no longer covers `/v1/chat/hub…`.
- Enforcement (`internal/server/chat.go hubNeed`): GET `/hub`, `/hub/store`, `/hub/secrets`
  need names; GET `/hub/file`, `/hub/secrets/item`, POST `/hub/store/unlock`,
  `/hub/secrets/lease|file` and DELETE `/hub/secrets/lease` need read; everything else needs
  manage. POST `/hub/secrets/item` passes at read only as a leased rotating token's
  write-back (`agentchat.mayWriteBack`, level from `X-Covey-Hub-Access`, set by the server and
  dropped from local requests). Migration and link repair stay local-only.
- App: Access card row "Agent Hub"; the Hub screen's device picker shows the other device's
  message when the grant is missing; Wiki card "Agent Hub folder and access from other devices".

## Phase 5 as built (0.2.7)

- Package `internal/mcpreg`. Registry `~/.afzl-covey/mcp/servers.json` (0600):
  `{version, servers: {name: {type, command, args, env, url, headers, secret_env, agents:
  {target: bool}, override: {target: def}, removed}}}`.
- Targets (`mcpreg.Targets`): `~/.claude.json` (top-level `mcpServers` only),
  `~/.codex/config.toml` and every `~/.codex-<name>/config.toml`, `~/.qwen/settings.json`,
  `~/.gemini/settings.json`, `~/.gemini/antigravity/mcp_config.json`, each present only when
  the agent is installed.
- Seed: the first read imports every agent's servers; agents that define a server differently
  keep theirs as an `override`. Values under credential-like names (KEY, TOKEN, SECRET,
  PASSWORD, AUTH…, Authorization headers) become `${covey:kept}`: the registry never copies
  them, and apply writes back the agent's current value. `secret_env` instead runs
  `covey secret env NAME -- COMMAND ARGS`.
- Apply: JSON configs get a splice of only the `mcpServers` value (other bytes unchanged,
  checked by re-parsing); Codex TOML loses only the changed servers' `[mcp_servers.NAME*]`
  tables and gets new ones appended, verified by decoding both. Agent-only keys (`trust`,
  `timeout`, `startup_timeout_sec`, `enabled`, `env_vars`…) are kept. Each file is backed up
  to `.rollback/mcp-<UTC>/` (7 days) and re-read before the rename; a file that keeps
  changing is left alone (`ErrChanged`). Codex skips SSE servers with a note.
- API (`internal/agentchat/hub_mcp.go`): GET `/hub/mcp` (names level for paired devices, who see
  names and agents only unless they hold manage), POST/DELETE `/hub/mcp/servers`, POST
  `/hub/mcp/agent`, `/hub/mcp/import`, `/hub/mcp/apply` (manage). CLI `covey hub mcp
  list|plan|apply|import`.
- App (`app/lib/features/chat/hub_mcp.dart`): the MCP section's strip (changes waiting,
  Import, Add), a server's detail with a switch per agent config, the add/edit sheet and the
  apply sheet. A device without the registry keeps the read-only list.
- Not done: a health dot per server (needs each agent's live MCP status).

## Android Keystore and fingerprint (0.2.7)

- Device key: `HubKeystore.kt` wraps it with the AES-256-GCM Keystore key
  `covey-hub-device-v1` in `files/covey/hub-device.key.ks`. The first start wraps the old
  `hub-device.key` (or a new random key), checks that the wrapped copy opens to the same bytes,
  then deletes the plain file.
- The Android main agent asks on stderr (`{"hub_device_key":"want"}`), and the app answers on
  stdin (`{"hub_device_key":"<base64>"}` or `{"hub_device_key_error":…}`).
- `hubstore.HeldKey` is the store's `KeySource`. Reads wait up to 3 s for it, then
  `ErrKeyPending` (`status.key_pending`); a failed unwrap reads as `needs_recovery`. The direct
  agent has no chats or store. Linux keeps the 0600 key file. `COVEY_KEYSTORE_KEY=0` turns
  this off.
- Fingerprint: after a PIN unlock of this phone's own store, "Unlock with fingerprint next time"
  encrypts the PIN with `covey-hub-fingerprint-v1` (user authentication required, BIOMETRIC_STRONG,
  invalidated by a new enrolment) via the framework `BiometricPrompt` with a CryptoObject.
- The PIN sheet starts the prompt itself when one is saved, and shows "Use fingerprint".
- A wrong PIN after the fingerprint, a new enrolment or a PIN change forgets the saved PIN.
- The Go side still checks the PIN with scrypt plus the device key.

## Phases

1. **Markdown viewer** in chat, file manager and a read-only hub over today's files (no moves).
2. **Encrypted store**:
   - `covey secret` CLI, leases, activity log;
   - import from `~/.config/agent-secrets`, keeping the originals until the owner confirms.
3. **Migration wizard** to `~/.afzl-covey`, link repair, `AGENTS.md` path rewrite, phone rollout.
4. **Remote hub** grant and screens.
5. **Central MCP registry** writing each agent's config.

Each phase ships as its own release, with tests for:

- wrong PIN, recovery and revocation;
- lease cleanup after a crash;
- path escapes and no-overwrite;
- remote reads without the grant.

## Owner decisions (2026-12-12)

1. `~/.afzl-covey` on every device (the path stays a setting).
2. 6-digit PIN + device key; fingerprint on phones; recovery key shown once.
3. **Unlock per chat, before it is needed.**
   - New chat takes the PIN (Unlock credentials for this chat), and so does the chat menu at
     any time; the chat can then run unattended and read credentials without asking.
   - If an agent needs a credential the chat was not given, it asks through Covey's secure
     PIN prompt. The PIN goes from the prompt to `covey-core` and never into the conversation,
     the agent's input or the journal. A notification on followed phones offers the same prompt.
   - A chat's unlock ends when the chat stops, is removed, or on Lock.
4. Entry names, hosts and users are visible to agents on the same device without unlock;
   values need it.
5. `~/AGENTS.md` is removed; Covey's link check reports any tool that misses it.

**Credentials across devices.**
- Agents on one device may read credentials kept on another paired device, through Covey's
  peer channel under the Agent Hub grant. The owning device unwraps, so its device key never
  travels.
- **Refreshing tokens** (OAuth access and refresh tokens, sign-in files whose refresh token
  rotates) have one copy, on the owning device, and a **use lease**:
  - only one device holds the lease at a time;
  - the holder may refresh, and writes the new tokens back to the owning device before the
    lease ends;
  - others wait or get a clear "in use on <device>" answer.

  This keeps a rotation on one device from invalidating the copy on another; it is the same
  idea as lending a sign-in (`lend.go`).
- **Static credentials** (SSH logins, API keys, passwords, keystores, env files) need no lease;
  any number of devices may use them at once.

## Decisions for the owner (asked 2026-12-12, answered above)

1. Folder name `~/.afzl-covey` (as asked) on every device, or that name on the laptop and
   `~/.covey-hub` elsewhere?
2. Unlock with a 6-digit PIN + device key (recommended), or a passphrase?
3. While locked, may agents ask through a notification (recommended), or must the hub stay
   unlocked for a session?
4. May entry names, hosts and users be listed without unlock, like today's `credentials.md`
   (recommended for agents on this device), or only after unlock?
5. Keep `~/AGENTS.md` as a symlink for tools outside Covey's list, or remove it entirely as
   asked?
