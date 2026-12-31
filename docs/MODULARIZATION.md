# Covey modularization implementation plan

Keep a paired device useful with only connectivity and trust installed. Android also keeps its local Termux workspace. A user chooses services independently on each device. Adding one must never grant access on either side.

## Resume here

Steps 0–10 are implemented on `feature/modular-covey` (2026-12-30), unreleased. Read the project rules, the map and this table before changing anything here. Keep the existing full configuration operational throughout.

| Step | State | Where | Evidence |
| --- | --- | --- | --- |
| 0. Shell and first backend boundaries | Done | `modules.dart`, `theme_plugins.dart` | `modules_test.dart` |
| 1. Installed service inventory | Done | `internal/features/inventory.go`, `internal/storage/modules.go`, `cmd/covey-core/modules.go`, `module_runtime.go`, `addons.dart` | `inventory_test.go`, `modules_test.go`, `addons_e2e.py` (`bare_bare`, `recovery`) |
| 2. Text Share end to end | Done | `internal/server/modules.go`, `share_text.go`, `quick_share.dart` | `share_text_test.go`, `addons_e2e.py` (`share_only`) |
| 3. Package store and offline setup | Done | `internal/addonpack`, `cmd/covey-pack`, `cmd/covey-core/packages.go`, `internal/server/packages.go`, `packages.dart` | `pack_test.go`, `addons_e2e.py` (`packages`), Waydroid file install |
| 4. Files, Vaults and Sync | Done | same gates, `internal/syncproviders/syncthing/profile.go` | `module_policy_test.go`, `addons_e2e.py` (`bare_full`) |
| 5. Monitoring | Done | `/v1/monitor`, `monitor.dart` | `addons_e2e.py` (`monitoring`), Waydroid |
| 6. Agents and providers | Done | `Manager.ProviderEnabled`, `agentchat.go`, `chat_list.dart`, `chat_new.dart` | agentchat suite, `addons_test.dart` |
| 7. Remaining services and themes | Done | `moduleCommands`, `ThemePack` | `TestEveryGatedCommand…`, `theme_switch_test.dart`, Waydroid import |
| 7b. Tray icon (Linux) | Done | `followTray`, `trayAllowed`, `CatalogFor`, `LinuxTrayHint` | `TestTrayFollowsItsAddOn`, `addons_test.dart` |
| 10. Repositories, plugins, link add-ons, presets | Done, unreleased; stages in [PLUGIN_PLAN.md](PLUGIN_PLAN.md) | `internal/addonpack/repos.go`, `internal/links`, `plugins.go`, `store_cmd.go`, `preset.go`, `ghost_preset.go`, `addon_store.dart`, `repositories.dart`, `preset_editor.dart` | `preset_test.go`, `addons_test.dart`, `addons_e2e.py --samples`, Waydroid |
| 9. Add-ons as separate programs | Done, unreleased | `programs.go`, `program_*.go`, `internal/server/programs.go`, `internal/addonpack/catalog.go`, `packages.dart` | `program_host_test.go`, `programs_test.go`, `catalog_test.go`, `addons_e2e.py --slim` |
| 8. Default minimal install | Done for fresh installs | `BootstrapModules` | `addons_e2e.py` (`upgrade`, `idle`) |

**Still open**
- No package is published. The default source is this version's GitHub release; `scripts/build_addons.sh` makes and signs the files that must be uploaded there (the release workflow leaves a draft for that).
- Linux on ARM: its programs need an ARM C compiler (or the ARM runner), so the laptop builds none.
- 32-bit ARM phones have no packages: their APK keeps everything inside.
- Not exercised: a real phone, a signed release APK, sync between two devices with the packaged engine.

### Variants and programs (2026-12-30)

- **slim** is `covey-core` built with `-tags slim`: identity, pairing, links, relay hosting, access, packages. `covey-core self-install` puts it on a computer. **slim+gui** is the same with the Flutter app beside it; on a slim one `covey install gui` adds the app. Android always has the app, because Flutter cannot load screens later in a release build, and its base also keeps the local terminal (`-tags slim,terminal`).
- Every main add-on is one program from the same sources (`-tags slim,ID`), packed, signed and downloaded on its own. Extras such as `files.host` belong to their parent's program. No tags builds everything into one binary for tests and development.
- A command of an add-on replaces Covey's process with the program (`runProgram`). Peer requests go from the agent to the program over a private socket (`internal/server/program_proxy.go`); the program checks identity, module and grants again. The agent starts a program for a request and stops it after 5 idle minutes; Agents and public sharing run while they are on (`program_host.go`).
- `modules enable` downloads first and then turns the add-on on; `modules disable` deletes the program and keeps the data. `followPackages` renews packages after an update, on unmetered data only.
- Packages come from repositories (`covey repo`, `internal/addonpack/repos.go`). Any number can be added; each is pinned to the key that signed its list when it was added. Covey's own can be turned off but not removed. For development: `scripts/serve_addons.py`, then `covey repo add http://localhost:8740`. Signatures are always checked, and only Covey's key can provide Covey's own parts.
- Cost: each program has its own copy of the base (15 to 24 MB on disk, 6 to 10 MB to download). Everything on takes about 230 MB on Linux, where one binary took 26 MB.

### How a service is added or changed

1. Add a `Descriptor` to `Catalog` (parents first; never rename an ID). If older installations should not get it by themselves, add it to `optIn`.
2. Map its peer routes in `routeModule` and its advertised features in `featureModule`. `TestEveryRouteHasAnOwner` fails for a route without an owner.
3. Put its code in files with the build tag `!slim || ID` and register its commands in `program_ID.go` (`addLocal`, `addPeer`, …) and its agent part in `agentServices`. List the commands in `moduleCommands`; permission and stop commands go only into `programCommands`: they must work while it is off. New programs also need an entry in `addonpack.Programs` and `scripts/build_core.sh`.
4. Run background work under `superviseModule`, so it starts and ends with the choice.
5. In Flutter gate entry points with `hasAddon(core, id)`. Main services also need a `WorkspaceModule`; extras never do. Gate everything that belongs to it, not only its own screen:
   - its access scopes in `accessAddons` (`app/lib/features/addons.dart`), which device pages, groups, invitations and incoming requests use;
   - Android permissions only it needs in `unusedPermissionIds` and `PermissionManager.unused`;
   - Kotlin services with `DeviceSettings.hasAddon` (the app writes `addons_on` at each change), and what Android itself lists for it (share sheet, Accessibility, notification categories) in `AddonEntries`;
   - what the *other* device must have in `_missingThere` of the device page (`remote_files.dart`).
   `app/test/addon_gates_test.dart` checks a bare device.
6. If a server must do something for it, add its part to `ServerParts` (`internal/features/server_parts.go`).
7. A new way to connect devices is a **link** (`Link: true` in the catalog): implement the contract of `internal/links` ([PLUGINS.md](PLUGINS.md), "A link") in its program and leave the base alone; the app takes its name and state from `DeviceLinks`. Only direct LAN over TCP is built in.
8. Extend `scripts/addons_e2e.py` when two devices are involved, and the Wiki card.

### Servers follow the devices (owner, 2026-12-30)

- A new Server Agent starts with an empty inventory (`StartBareServer`, called by `server setup` when the device was neither a server nor ever paired). A relay is separate and only runs when asked for. Servers from before keep their services.
- A device reports its complete list of add-ons that have a server part to each paired Server Agent (`followServerAddons`, `POST /v1/addons/server`). It does so at a change, at start and after pairing changes, and retries while the server is offline. It never reports when its own list cannot be read.
- The server keeps one list per device (`server-addons.v1`). A part is added when a device newly has the add-on. It is removed when it was added this way and no paired device needs it any more, including after the last such device is revoked. A choice made on the server or in its screen is the owner's: devices do not take it back.
- Removing a part stops its routes and background work and takes back the reading permission that came with Monitoring. Saved data, such as agent sign-ins, stays.
- This is the one exception to "a remote request can never trigger installation": it works only on a Server Agent, only for `ServerParts`, and only for devices the server already allows Terminal and commands.

**Evidence rule.** For each step record the changed entry points, tests run and outcomes, package contents, remaining gaps and next step in the current status docs. Update this table only after exercising the exit condition. A build passing alone does not prove a feature works. If a test fails, keep the failure evidence, fix the cause, rerun the failed case and its siblings. Never weaken the test to accept missing functionality.

## Boundaries that must survive every step

| Owner | Owns | Must work without |
| --- | --- | --- |
| Core | Identity, authenticated links, discovery, pairing, access and revocation, transport policy, audit, capability exchange, package recovery, basic connection health | All service UIs, file exports, CLI providers, collectors |
| Android workspace | Local Termux, shared keyboard, app-private execution and existing package identity | Remote shell, Files UI, Agents |
| Files | Browse, receive, transfer and previews. Extensions for Vaults, registered Sync, streaming, public shares | Agents, Syncthing, vault keys |
| Agents | Chats, projects, profiles, Hub, account custody, alerts, automation | Files UI, Monitoring, local CLI when acting as client |
| Share | Text inbox, send, explicit clipboard access. File actions supplied by Files | File storage grant for text |
| Monitoring | Optional dashboard and separately permitted collector | Chat API and agent CLI |
| Appearance | Theme picker, palette, editor and compatible fallback. Keyboard skins stay inside Keyboard | A primary destination or executable downloaded code |

The process called `covey-core agent` hosts connectivity. Removing **Agents** must never stop this process. Separate the shared transfer library from the right to browse a peer. Separate encrypted user Vaults from authentication keys, Agent Hub credentials and profile custody. A relay **client** is a transport. Hosting a relay is optional.

### UI contract

- The canonical primary list lives in `app/lib/features/modules.dart`. Android uses the bottom bar. Linux uses the left rail. Stable IDs survive ordering, filtering and translations. Home and Devices are always reachable. With more than five active destinations give Android up to four direct slots plus a More selector for additional major modules. Never shrink touch targets or put a child there.
- Projects is the default workspace in Agents. Keep project IDs, paths, locks, histories and borrowing. The Projects overflow opens Profiles & Agent Hub on both widths. Preserve old `projects`, `agents` and `chat:` links. Files exposes Sync and Vaults directly, including in the terminal context. Reuse the same screens.
- Settings → Appearance → Navigation only pins shortcuts. Never map hidden to disabled. Incoming explicit intents can expose an unpinned installed module temporarily. A missing service instead offers its installation with the original intent retained locally until accepted or discarded. A remote request can never trigger installation, except the server parts described above.
- Theme definitions live in `theme_plugins.dart`. Keep existing serialized IDs and AMOLED aliases. When adding new built-ins check `internal/storage/store.go`, the CLI theme command, launcher icon, keyboard and AppearanceSurface. Keep unknown IDs recoverable with System fallback. Only one selection/editor path.
- The Add-ons screen belongs in Settings and must be reachable on a bare install. Show role, dependency sizes, installed version and a single appropriate action. Keep services, nested providers and downloadable payloads distinct. Use “Enable” for built-ins and “Install” only when files will actually be installed.
- Test 360 dp portrait, text scaling, a narrow Linux window and desktop split chat. Inspect screenshots of every changed surface. No duplicate controls, clipped paths, permanent banners or lost navigation on resize. Back from a child restores the same folder/chat. An opening Settings screen must never trigger service changes.

## 1. Make inventory authoritative

1. Start with failing Go table tests in `internal/features`. Define a versioned descriptor with stable ID, parent, client/host roles, platform and ABI, protocol range, dependencies, grants, package reference and activation hooks. Separate static descriptors from the local desired state and observed readiness. Validate duplicates, missing parents, cycles, incompatible versions and unsupported roles before activation. Reject unknown versions without overwriting existing data.
2. Store per-device choices through `internal/storage`. Use an atomic versioned migration and a backup of the prior inventory. Distinguish an existing identity with no inventory from a fresh installation during initialization. Imports and restores must retain existing behavior. Do not infer fresh install from missing files alone. Start minimal mode behind a test opt-in until step 8.
3. Resolve dependencies in deterministic order. Start prerequisites first. Stop dependents first. On failure roll back only newly started components. Keep Core and unaffected services running. Return an explanation when a dependent or active job would prevent removal. Unknown optional entries stay inactive and preserved.
4. Expose a local JSON list/status operation in `cmd/covey-core`, and typed access in `app/lib/core/bridge.dart`. Supply cached startup data before building the shell. Enumerate all listeners created by `agent_main.go`. Use one immutable resolved inventory for routes and discovery per listener, with a revocation check on requests and long-lived streams. Reconfigure listeners without interrupting unrelated links or chats.
5. Extend `internal/server/server.go` beyond the registered subset. Audit direct mux registrations, fallback routes, terminal file access, operator tunnels, CLI shortcuts, Android receivers, Linux tray, background jobs and hardcoded local device feature lists. A hidden button is never an access check. Derive the peer menu from installed local client ∩ compatible remote host ∩ grants. Check grants again at execution.
6. Test empty, existing, corrupt, newer, partially downloaded and rolled-back states. Inject failures before and after persistence and during start/stop. Verify no identity changes, extra grants, stale routes or live workers. Rollback restores the last good inventory and binaries without restoring revoked permissions.

## 2. Prove one independent service

Use `internal/server/share_text.go`, `internal/storage`, `app/lib/features/quick_share.dart` and the Android share-intent receiver. Starting points are the agent flags `--no-text-share` and `--no-folder-sync`. They omit incoming endpoints at startup only. Preserve these overrides when adding persistent choices.

- Split text from file and folder actions. Keep manual send and receive available with no file permissions. Never silently read the background clipboard. Keep typed drafts local on failure.
- Use two temporary paired identities. Test both directions with no grant, grant, revoke, disabled and absent receiver. Query `GET /v1/device`, issue direct `POST /v1/share/text` and inspect the inbox. A denied request must make no write. Retried message IDs must not duplicate content. Repeat after restart and on a second listener.
- Test legacy peers without the new inventory, malformed payloads and oversized text. Keep existing protocol IDs. Preserve inbox contents across removal. Rollback re-enables prior registered code only for previously authorized operations.

## 3. Package store and first real installation

First payload should be Linux SSH deployment artifacts. They are currently required by `scripts/verify_release_apks.py`, prepared by `scripts/prepare_bundled_bins.sh`, staged by `ssh_bootstrap.dart` and used by `internal/bootstrap/ssh.go`. They support offline setup today. Preserve that workflow before subtracting any payload from the base.

1. Define a signed catalog with package ID, version, OS, ABI, minimum core, exact byte length, content identity, notices, dependencies and signing-key ID. Authenticate publisher and payload together using established signature verification and a pinned trust root. Use XXH64 for file/transfer integrity. It cannot establish publisher trust. Never accept an unsigned executable, a general download URL from a peer, or mutable commands in theme data.
2. Stage in an app-private temporary directory. Enforce source policy, metered limits, free space, maximum decoded size and safe paths. Reject symlinks, traversal, duplicate entries and wrong targets. Verify before execution, atomically activate a versioned directory, run a bounded health probe and retain one known-good rollback. Test cancellation, crash at each rename, power loss, failed health check, concurrent install and interrupted cleanup.
3. Reuse `GoBinaryManager.kt` where feasible. Check Standard Android execution and OS limitations independently of Shizuku and Root. Preserve `com.termux`, upstream shell paths and the existing preload. No runtime Go plugins. A subprocess under the same UID is not a security sandbox.
4. Provide offline import/export and authorized peer transfer using the same signature checks. Test a disconnected device setting up a clean Linux host. A missing optional Sync package must not prevent installing Core. Remove duplicate payloads only after the offline test passes. Update local packaging, notice generation, verification and split/universal variants together. Keep a complete offline bundle available.
5. Verify an absent package is actually absent from the archive, installation directory, fallback assets and runnable paths. Report download bytes, extracted bytes and idle processes separately. On failure keep the current installation usable. Never prune a working engine because a catalog refresh failed.

## 4. Separate storage capabilities

- Extract shared path, manifest and verified transfer operations from UI ownership. Inspect `internal/filesproviders`, `internal/transfer`, `internal/agentchat/project_snapshot.go`, `phone_files.dart`, `remote_files.dart` and `TerminalWorkspaceScope`. Keep native, Termux and SAF access scoped. Project checkout gets only the approved project paths. Test symlink escapes, revoked roots, interrupted writes, corrupt tar streams and no overwrite.
- Make Files client, Files host and file receiving independently testable. Disabling Files must remove alternate file routes and public shares where relevant. An SSH or terminal grant remains a separate explicit power. Never claim file isolation from an otherwise authorized shell.
- Keep Sync under Files and Syncthing under Sync. The controller can manage a remote endpoint without a local engine. Separate engine detection from launching in `internal/synccontrol` and `internal/syncproviders`. Verify a missing or incompatible engine never starts a job, disconnect pauses safely and removal preserves registrations. Require an explicit stop before removing an active worker. No unattended background synchronization.
- Vaults can be installed without Sync. Close media streams and drop unlocked keys on lock, removal and timeout. Verify encrypted contents survive uninstall/reinstall and never export cleartext through Sync by default. Test Sync alone, Vaults alone, both and neither with the same fixture.

## 5. Monitoring without chat

Use `internal/sysstats` and `internal/netstats`. Expose a scoped monitor endpoint with bounded sample rate and retention. Keep basic link health and policy enforcement in Core. Preserve the legacy chat statistics path for compatible clients until migration is proven. Verify permission denial, stale readings after disconnect, reconnect, and no idle polling when no authorized view or alert needs it. Compare baseline process count, CPU and memory across the same idle interval.

## 6. Agents and provider compatibility

1. Separate running a CLI from displaying a remote chat. Trace `cmd/covey-core/agentchat.go`, `internal/agentchat`, `internal/agentwatch`, `chat_client.dart`, `chat_list.dart`, `agents_tab.dart`, operator requests and Android alert callbacks. Never test service shutdown on the agent operating the owner’s chat. Use isolated directories and fake credentials.
2. Keep identity, projects, histories, locks, account seats, Hub, lending, profile deletion and pending answers in shared Agents storage. Providers declare tested CLI ranges, version probe, protocol, platforms, sign-in, resume, models, limits and optional capabilities. Preserve Codex app-server, Claude Code including ch, Antigravity agy, Qwen Code, Gemini, OpenCode and custom ACP. Derive version bounds from passing fixtures. Unknown versions must not trigger a silent upgrade or command fallback.
3. Replay sanitized fixtures for each protocol. Cover oldest/newest supported versions, unsupported and malformed version replies, alias CLI, missing local executable, sign-in expiry, cancellation, resumption, background answers and offline Hub. A provider update must not restart unrelated chats or move credentials. Removing the last host for a live seat needs a safe return path.
4. Test project borrowing and verified return with general Files denied. Check cross-device chat with no local provider. Verify existing project and chat links, keyboard navigation and the owner requests panel. Roll back by restoring only the failed provider package, preserving newer user state.

## 7. Finish the inventory one capability at a time

| Capability | Placement and proof |
| --- | --- |
| Remote terminal and SSH setup | Local Android shell stays available with remote shell denied. Connect to a Linux system shell without installing desktop Termux. |
| Remote Desktop | Major service when selected. Screen viewing and input have distinct grants. Stop capture and audio on revoke. |
| Media, HTTP/FTP and backup | File actions or Settings. Unregister content, stop listeners, retain user archives. Test loopback and revoked links. |
| Browser, voice, keyboard skins | Nested in their host. Speech models load on demand. Keyboard, hardware input and ordinary terminal commands still work offline. |
| Themes | Appearance child. Support bounded versioned data packs with safe colors/assets, preview, cancel, install, reset and active-theme removal. Test unknown fields, broken assets and launcher fallback. Never execute Dart from a pack. |
| Developer tools, device actions, server and relay hosting | Explicit device or Settings actions. Deny access before authorization and after revoke. Keep relay transport usable without hosting. |
| Heavy transport engines | Keep Links and transport selection in Core. Extract payloads only after a usable direct route and offline recovery are proven. Never silently switch to cellular or a relay. |

## 8. Acceptance and promotion

Run focused checks after each change, then the relevant broader suites at milestone boundaries. These commands run from the project root with the pinned local toolchain. Detach long jobs per the workspace rules.

```bash
go test ./internal/features ./internal/server ./cmd/covey-core
go test -race ./internal/server -run 'TestOptionalModule|TestDeviceCapabilities'
(cd app && flutter test --no-pub test/modules_test.dart test/widget_test.dart test/agent_chats_test.dart)
(cd app && flutter test --no-pub test/file_manager_batch_test.dart test/folder_sync_test.dart test/vaults_public_share_test.dart test/circuit_theme_test.dart)
(cd app && flutter analyze --no-pub)
python3 scripts/gen_project_map.py
git diff --check
```

Use the project Waydroid guide and debug launches. Record actual platform, fixture, expected result and observed result for every row. Keep widget evidence separate from Android runtime and Linux desktop evidence.

| Pair or scenario | Required observations |
| --- | --- |
| Bare ↔ bare | Pair, probe, reconnect, revoke. No exports, remote shell, sync, CLI or collector. Android local Termux still works. |
| Bare ↔ full, both directions | Only intersection of roles and permissions shown. Direct calls to absent services fail. No automatic installs. |
| Full ↔ full | File and text transfer, sync recovery, chat, approvals, desktop and transport policy still work independently. |
| Previous ↔ new | Keep versioned protocol IDs, preserve old grants, no silent privilege growth. Legacy links open the correct workspace. |
| Upgrade, downgrade and restored backup | Same device fingerprint, peer IDs, paths, chats, seats, jobs, vault access and active theme. No erased data on failed migration. |
| Offline, low disk, metered and app death | No partial activation or hidden bulk fallback. Prior version remains usable. Interrupted operations resume safely or cancel cleanly. |
| Standard, Shizuku, Root on disposable instances | Document parity and differences in the Wiki. Verify Standard alone. Do not infer one tier from another. |

Only switch the fresh-install default after this matrix passes. Compare equivalent ABIs and build types, inventory compressed payloads, confirm installed bytes and measure idle resource use. Treat previous estimates as hypotheses. Keep previous signed builds and the last known-good package set. No release build, real-device test, install on owner devices, deploy or push is implied by this plan.
