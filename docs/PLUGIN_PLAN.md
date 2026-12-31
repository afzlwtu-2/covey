# Plugins from any repository, links as plugins, ghost install (owner, 2026-12-30)

The owner's decisions: any number of repositories like apt, a store screen that lists every package of every repository with Install, only **direct LAN over TCP** built in, every other link or transport installed as a plugin (so anyone can add more), and a **ghost install** plugin that puts Covey on a target device with chosen plugins and presets, including each plugin's own settings.

| Stage | What | State |
| --- | --- | --- |
| A | Repositories pinned to their key (`internal/addonpack/repos.go`), plugins that describe themselves, `covey repo`, `covey store`, `covey install` | done, tested |
| B | Store screen and Repositories screen (`addon_store.dart`, `repositories.dart`) | done, tested, inspected on Waydroid |
| C | Running plugins: command, page, background, settings (`docs/PLUGINS.md` is the public contract, `examples/plugins`) | done, tested |
| D | Link contract `internal/links`; the base dials any link through `STATE/programs/ID.sock` and takes incoming streams on `incoming.sock` | done, tested |
| E, F | Tailscale, WireGuard and Relay are add-ons with their own programs behind that contract; a program runs only while there is a tunnel or relay to use. The relay's program also holds relay hosting, the push gateway and phone wake-ups (the owner left the choice to us: a wake-up only exists for the relay). Android's push receiver stays in the APK and is idle without it. The app shows a link only while it is installed (`core/links.dart`) | done, tested, inspected on Waydroid |
| G | Presets (`covey preset`), and SSH setup that sends one with its packages; choosing and editing it in the app (`preset_editor.dart`) | done, tested, inspected on Waydroid; never against a real second computer |
| H | Full suites, Waydroid, new signed packages, laptop, docs | see PROGRESS.md |

Rules for the work
- Names `tailnet`, `wireguard` and `relay` stay as transport names, so saved connections, rules and devices with 0.3.25 keep working. `adb` and `ssh` are direct TCP to a forwarded local port and stay with direct.
- An installation that used a link before the change must keep it: the update installs that link's plugin (needed packages), and says so when it cannot.
- A plugin from another repository runs with Covey's rights. The app says that once, when the repository is added and at install. Nothing pretends to be a sandbox.
- Secrets in presets travel only on standard input over the SSH connection, and never land in arguments, logs or the package store.

## Later: a replaceable command line and TUI (owner, 2026-12-31)

A plugin will be able to replace Covey's own terminal interface (`covey agents`) and its command-line front, so anyone can make their own TUI. The built-in commands (`covey install`, `covey repo` and the rest) stay in the base and keep their names and behaviour, whichever plugin is chosen. Not designed or started.
