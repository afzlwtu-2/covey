# Covey implementation

The laptop source tree is authoritative per the user's 2026-11-18 correction. Termux receives disposable, hashed snapshots for native builds/tests. There is no second editable repository. The original v4 specification remains authoritative except for this explicit workflow correction and the absolute phone system/partition safety rule in AGENTS.md.

## Module boundaries

[The modularization plan](MODULARIZATION.md) tracks the migration from bundled services. The shell uses `WorkspaceModule` for top-level destinations, `ModuleAction` for nested commands and `ThemePlugin` for built-in appearance extensions. Pinning is local presentation state. The Go listener registers optional peer handlers and their advertised IDs together in `Server.registerModules`. The agent startup flags `--no-text-share` and `--no-folder-sync` suppress incoming text and peer folder control independently. Neither removes binaries, revokes grants or changes outgoing requests. Other routes, including chat, still need the inventory migration.

## Processes and responsibilities

- `covey-core agent` hosts pairing and authenticated peer services over approved links. Agent chats are a service within this process.
- `covey-core`: Go identity, pairing, policy, discovery and verified transfers. Also provides JSON operations to Flutter. SQLite state is private and shared safely between local processes; schema versions 1–2 migrate transactionally.
- `app/` renders Home, Devices, Files, Share and Agents in a bottom bar on Android and a rail on Linux. Projects and account management live inside Agents.
- Android Kotlin manages app-private Go executables, platform permissions, connectivity, background services and Android integrations.
- Android installs as `com.termux` with a local terminal workspace. See [WHY_COM_TERMUX.md](WHY_COM_TERMUX.md).

The bundled executable approach was tested before adoption. NDK PIE execution, persistent identity, execution from the installed APK's native-library directory and the complete GUI pairing/browse/pull journey passed on the physical phone. The app runs as UID 10408, not root; root was used only for authorized installation and test observation. No gomobile binding or Go plugin ABI is assumed.

## Independent versioned extension systems

All contracts start at version 1, reject incompatible or duplicate registrations, and use compile-time dependency injection:

| Type | Contract and registry | Current implementation |
| --- | --- | --- |
| Transport | `internal/transport` | approved on-link TCP, `direct-lan-v1` |
| Feature | `internal/features` and Flutter `features/registry.dart` | Registered file, text, sync and remote action endpoints. The Flutter device action registry covers remote files. |
| Filesystem | `internal/filesproviders` | race-resistant scoped native/Termux read-only roots |
| Sync engine | `internal/syncproviders` | Syncthing worker and `internal/synccontrol` |
| Platform | `internal/platform` | contract registry; Android typed platform-channel adapters |

File features consume providers and clients consume authenticated transport streams. Integration tests substitute both a memory filesystem and a fake stream transport. Future modules do not inherit existing grants.

Reserved future integrations: kernel WireGuard and userspace WireGuard are distinct transport providers; configuration import, route inspection and explicit consent must precede dialing. No tunnel/config import code exists. Future tsnet requires the dedicated Android login/path/battery/no-VPN proof in v4. Additional sync engines must accept the central policy controller's approved session; a provider cannot authorize its own writes. Future commands/terminal/SSH assistance require independent expiring grants and a separate guest-consent model.

## Storage and filesystem consistency

SQLite uses foreign keys, WAL, FULL synchronous durability, a busy timeout and one connection per process. It stores identity keys, invitation hashes, peers, expiring per-root grants/quotas, audit events and a 30-second authenticated endpoint cache. Private keys never leave the core state directory.

Go `os.Root` anchors each explicitly exported directory. Traversal, absolute paths, backslashes and colon paths are rejected. Symlinks and special files block folder transfers. Nonblocking/no-follow opens avoid FIFO hangs and final-component link races. Metadata uses scoped root operations rather than unconfined directory-entry stat calls.

Pulls obtain bounded manifests with SHA-256 per file, request verified 1 MiB ranges, fsync staging, rehash complete files, and atomically publish with Linux/Android `renameat2(RENAME_NOREPLACE)`. A staging lock prevents two writers. Partial staging is retained on failure; resume requires identical peer and manifest metadata. Existing destinations are never overwritten. Folder sources are not filesystem snapshots: per-file integrity is guaranteed, but concurrent directory mutation can change which entries appear in a manifest. Symlinks are not copied.
