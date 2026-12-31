# Covey workspace rules

Details are in `docs/AGENT_GUIDE.md`; read the named section when its topic comes up.

- **Find code by searching `docs/PROJECT_MAP.md`** (`grep -i WORD`), never by reading all of it (190 KB) or exploring the tree. Every new source file starts with a one-sentence comment, from which `scripts/gen_project_map.py` builds the index (hook: `git config core.hooksPath .githooks`; `scripts/check.sh` fails when it is stale). Update the map's overview when an area moves.
- **This laptop repository is authoritative**; phone copies are disposable. Read the v4 spec before changing architecture. Record what was really tested in `docs/IMPLEMENTATION_STATUS.md` (loopback, Waydroid, physical and GUI are separate levels); never invent build, test or speed results.
- **Devices**: test on Waydroid or the web. Real phones and TVs, rings and sounds need the owner's explicit yes; no answer means no. Read-only and reversible work on this laptop and Waydroid, and local commits, are authorized. Reach phones with Covey's own tools (`covey dev --peer`, `run_command`, `files_*`).
- **Never modify a phone's system files, partitions, boot images, AVB, bootloader, root modules or SELinux state** (soft-brick risk), and never `adb kill-server`. Before a test that can cut this laptop's network: `scripts/guard_laptop_network.sh arm <uplink> 90`, and check its restore timer.
- **Releases, release builds and installs on devices only after all open requests are closed and the owner explicitly authorizes them**; then follow *Releases* (`scripts/release_local.sh`), never by hand. No push, history rewrite, remote or global Git identity change without authorization. No subagents unless authorized.
- **Verify content with XXH64** (`xxhsum -H1`), never SHA-256; cryptographic hashes are for identity and auth. Path safety, atomic writes and no-overwrite everywhere; test auth, revocation, path escapes and interrupted transfers.
- **Everything works on Standard, Shizuku and Root**, and changes to tiers, permissions, connections or file backends go into the Wiki (`app/lib/features/wiki_screen.dart`). User-facing changes go into `app/assets/CHANGELOG.md` (Unreleased).
- **UI** (a change that breaks one is not done; full list in *User interface*): nothing clipped or crowded at 360 dp portrait; one thing in one place; no lasting notices; cached content at once and no flashes; safe defaults over questions, confirm only what is hard to undo; plain words. Reuse existing screens and the Covey keyboard. Look at every changed screen on a portrait Waydroid yourself.
- **Fix the class, not the instance**, with a test. Run focused tests per fix and `scripts/check.sh` plus the Flutter suite at the end.
- Prefer Go's standard crypto; no runtime Go plugins, unrequested background sync, or bulk fallback over relay or mobile data without per-device approval.

Sections in `docs/AGENT_GUIDE.md`: Phones: temporary root and AVB · Networking and transfers · Termux in the Android app · User interface · Flutter and Android toolchain · Debugging and testing on devices · Releases · Add-ons, plugins and MCP · Relay servers.
