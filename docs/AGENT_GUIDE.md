# Working on Covey: details for agents

`AGENTS.md` has the rules every task needs and names these sections. Read only the one that applies; the text is binding there. Moved here from `AGENTS.md` on 2026-12-31.

## Phones: temporary root and AVB

- **Phone temporary root and AVB protection: never modify system files/partitions, raw block devices, boot/init_boot images, AVB/verity, bootloader, root modules or SELinux state, and never remount system partitions writable (soft-brick risk).** Stay unprivileged in Covey-owned directories. Full root exists only when live `su -c id -u` returns `0`. Before any laptop hotspot/uplink-interrupting test, arm `scripts/guard_laptop_network.sh arm <uplink> 90` and verify its offline local restore timer until uplink and required servers are confirmed back.

## Networking and transfers

- **Networking & transfers:** Laptops use system `tailscaled` by default (desktop `tsnet` is opt-in fallback); Android uses app-private `tsnet` without `VPNService`. **WireGuard** uses `wireguard-go`/netstack (non-root) or kernel WireGuard (rooted), preferring direct on-LAN endpoints before relay hops. Primary transfer baseline is TCP streaming (TLS 1.3 mTLS + streaming `tar`). Owner-paired devices default to full laptop (`$HOME`/`/`) and phone+Termux storage with path-safety and atomic no-overwrite invariants. Authorized SSH may deploy/start `covey-core`, configure `systemd`, open scoped firewall ports and auto-pair. Connections belong under each **Device**.
- No runtime Go plugins, unrequested background sync, or public/relay/cellular bulk fallback without per-device approval; use explicit versioned registries. Verify file/transfer/artifact content with **XXH64** (`xxhsum -H1`, never SHA-256; keep cryptographic hashes for identity/SSH/auth). Prefer Go stdlib crypto and race-safe scoped FS; test auth, revocation, path escapes, interrupted/corrupted transfers and no-overwrite. Never invent build, test or performance results.

## Termux in the Android app

- **Android installs as `com.termux` (2026-12-09)** so Termux packages run unmodified (`docs/WHY_COM_TERMUX.md`, GPL-3.0-or-later `LICENSE`; cannot coexist with official Termux). Built-in Termux uses `/data/data/com.termux/{files/usr,files/home,cache}` (`androidTermuxDirs`, `TermuxPaths`); Kotlin namespace and Linux desktop IDs stay `com.afzaltahir.covey`.
  - **Do what the Termux app does (2026-12-09):** match `termux-app`'s `TermuxShellEnvironment` and `termux-tools`' `login` — no `LD_LIBRARY_PATH`, `LD_PRELOAD=$PREFIX/lib/libtermux-exec-ld-preload.so` (`termuxExecPreload`), unmodified packages and apt/dpkg configs, never reintroduce Covey preloads or binary/path patching. Read upstream references under `.work/termux-ref/` (`termux-app`, `termux-exec`, `termux-tools`, `termux-packages`, PickleHik3/`termux-launcher`) before changing Termux integration.

## User interface

- **Reuse existing screens, terminals and the shared Covey (Unexpected) keyboard** (layout, keycaps, gestures, adapters for text and terminal input); keep system and hardware keyboards available. Keep keyboard decorations confined to key borders, the terminal border above a decorated terminal keyboard, and the chat text box + Send button above a decorated text-box keyboard on the shared clock (2026-12-09, 2026-12-11).
- **Strict UI/UX rules (2026-12-13) — a change that breaks one is not done:**
  - **No persistent notices.** Snackbars/banners/toasts confirm only what the user cannot see, auto-dismiss within 4 s, and never carry an action. The result itself is the feedback; alternatives belong in a menu or setting.
  - **One thing, one place.** No duplicated controls/status on the same screen; rare actions go in overflow.
  - **Nothing clipped, nothing crowded.** At 360 dp portrait, paths keep their last folder, button rows never wrap, app bars hold at most 3 actions + overflow, touch targets ≥ 40 dp (32 dp in dense bands).
  - **No flashes or unreasoned waiting.** Reopening shows cached content immediately; loading indicators wait ~300 ms; plain-language errors with no internal IDs.
  - **Defaults over questions.** Pick the safe default and act; confirm only destructive/hard-to-reverse actions, naming exactly what will be removed.
  - **Consistent and calm.** Use shared palette, keyboard, spacing and components; short purposeful motion; sound/vibration only when asked.
  - **Fix the class, not the instance.** Fix the underlying cause for every device/network with a test, never patch one device's state.
- **Check every UI change on a portrait Waydroid yourself (2026-12-11):** launch on portrait Waydroid, screenshot every touched screen, inspect for clipping, wrapped rows, overflow, crowded app bars, duplicate controls, loading flashes or misplaced controls, and fix before release. Widget tests alone are not enough.
- **Keyboard skins:** format and AI guide live in `app/assets/keyboard_skins/GUIDE.md`; regenerate examples with `python3 scripts/gen_keyboard_skin_examples.py app/assets/keyboard_skins` and keep `test/keyboard_skin_examples_test.dart` green.

## Flutter and Android toolchain

- **Flutter & Android toolchain:** follow global Flutter MCP/offline rules. Debug launch with `--verbose` and query MCP diagnostics; never use `flutter build apk` or `adb install` in the dev loop (releases use `scripts/release_local.sh`). Driver extension is enabled under `kDebugMode` in `app/lib/main.dart`. Use `GoBinaryManager` for Go hot-swaps; `scripts/build_apps.sh` defaults to debug-only (`COVEY_BUILD_RELEASE=1` for release). Baseline: Flutter 3.50.0, Dart 3.14.0, Temurin JDK 21.0.7+6, Java 17 bytecode, pinned Gradle/AGP/Kotlin/SDK/NDK via `app/android/local.properties` (phone NDK r29 is a separate Termux candidate).
- **Android privilege tiers (`Root`, `Shizuku`, `Standard`):** design, implement and verify all three tiers with separate Root/Shizuku Settings submenus; always verify live root (`su -c id -u`) on settings read; keep Standard usable, Shizuku scoped to its grant, and Root opt-in. Document every tier/permission/connection/file-backend change in the built-in Wiki ([app/lib/features/wiki_screen.dart](app/lib/features/wiki_screen.dart)): Root vs Shizuku vs Standard benefits, battery/speed differences and where Standard achieves parity.

## Debugging and testing on devices

- **Shell on a phone**: Covey's tools first; else `ssh afzl@<Tailscale name>` (`tailscale status`; Termux OpenSSH on port 8022 is an optional fallback). Pass `sh -s`, `bash -s` or `python` explicitly, since the login shell may be fish. Do not touch unrelated projects or copy SSH keys, credentials or private app state.
- **Standing authorization (2026-11-18)**: read-only and safely reversible work on Android (Waydroid) and Linux, including temporary scoped firewall and ADB setup. Prefer isolated Covey paths, preserve unrelated projects, sessions and configs, record changes and clean up. No root for compilation.
- **Developer Mode (`covey dev`, 2026-12-09 & 2026-12-12):** debug deployed apps through `covey dev` locally or `covey dev --peer <name>` (and agent APIs: `covey chat get /v1/chat…`, `covey secret status`, `covey netstats`) first — works on release APKs over LAN/hotspot/relay without ADB/root/cable. Turn off when done. Use ADB/fresh debug launches only for what Developer Mode cannot reach (system dialogs, other apps); Waydroid UI checks still apply.
- **Multi-instance Waydroid testing:** test direct LAN pairing, per-device access, Agent SSH, file transfer, relay pairing, Doze/background, outbound rules (`scripts/waydroid_gateway_e2e.py`) and process networking (`scripts/process_gateway_e2e.py`, `scripts/waydroid_process_gateway_e2e.py`) on 2–3 disposable Waydroid instances rather than the phone. See `docs/WAYDROID_TESTING.md` for the full setup, pairing, relay, SSH, Doze and cleanup procedure. Never run `adb kill-server`.

## Releases

- **Local releases only when explicitly authorized (2026-12-19):** never release, build a release, or install a build until all open requests are closed and explicitly authorized. When authorized: bump `app/pubspec.yaml` (`X.Y.Z+code`), rename CHANGELOG `## Unreleased` to `## X.Y.Z`, add README "What's new", commit `[<agent>] chore: release X.Y.Z`, then run `scripts/release_local.sh` (`build|laptop|phones|phones-idle|all`) — fix the script if a step changes, never reconstruct steps manually. `phones` finds paired phones' current Wi-Fi ADB addresses via `scripts/find_phones_adb.py` / `adb_connect` (never report "no phone on ADB" from `adb devices` alone); use `phones-idle` during active phone chats; mobile-data phones wait for Wi-Fi/USB. **Never monitor GitHub release workflows (`gh run watch`/`list`) or download release assets** — install local builds, and push commits/tags only when asked.

## Add-ons, plugins and MCP

- **Add-ons:** every service is a `Descriptor` in `internal/features/inventory.go`; follow "How a service is added or changed" in `docs/MODULARIZATION.md`. After touching gates, packages or upgrades run `python3 scripts/addons_e2e.py NEW_CORE OLD_CORE [--package FILE]` (about 30 s, isolated). Each add-on is its own program (build tags `slim,ID`), downloaded as a signed package, never inside the app: `scripts/build_core.sh TARGET all`, then `scripts/build_addons.sh`; test with `--slim FOLDER`, `--samples FOLDER` and `scripts/serve_addons.py`. Only direct LAN over TCP is a built-in link; every other link is an add-on or plugin behind `internal/links`. Packages come from any number of repositories, each pinned to its key; the public plugin contract is `docs/PLUGINS.md` (change it only with a new `COVEY_PLUGIN_API` version).
- **What the MCP server says costs every session**: `mcpInstructions` and the listed tools (`coreTools` in `cmd/covey-core/mcp_gate.go`) have size limits in `TestMCPTextsStayShort`. A new tool is not listed unless most sessions need it; agents find it through `mcp action=tools server=covey`. Device and project facts never go into the program: they live in the owner's hub and projects.
- Other MCP servers start on demand (`internal/mcpgate`); `~/.afzl-covey/mcp/projects.json` has each project's choices. Test with `go test ./internal/mcpgate`.

## Relay servers

No Covey relay or Server Agent runs since 2026-12-30 (removed from `dubai`, off on `singapore`). When the owner asks for one: `scripts/deploy_covey_server.sh SSH_TARGET NAME` (`--rollback SSH_TARGET` rolls back), as `ubuntu@dubai` or `ubuntu@singapore`.
