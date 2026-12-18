import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/linux_shell.dart';
import 'ssh_names.dart';
import '../core/ui_helpers.dart';

/// Settings → Tray icon (Linux): the Covey indicator in the COSMIC, KDE
/// Plasma or GNOME (AppIndicator extension) panel, now and at login.
class LinuxTraySettings extends StatefulWidget {
  const LinuxTraySettings({super.key, required this.core});
  final CoreBridge core;

  @override
  State<LinuxTraySettings> createState() => _LinuxTraySettingsState();
}

class _LinuxTraySettingsState extends State<LinuxTraySettings> {
  Map<String, dynamic>? status;
  bool enabled = true;
  bool busy = false;
  String? error;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final settings = await widget.core.appSettings();
      final s = await LinuxShell.trayStatus(widget.core);
      if (!mounted) return;
      setState(() {
        enabled = settings['linux_tray'] != false;
        status = s;
      });
    } catch (e) {
      if (mounted) setState(() => error = plainError(e));
    }
  }

  Future<void> _set(bool value) async {
    final core = widget.core;
    if (core is! LocalCore) return;
    setState(() {
      busy = true;
      error = null;
    });
    try {
      await core.appSettings(update: {'linux_tray': value});
      await LinuxShell.setTray(core, value);
      // The tray needs a moment to claim its bus name.
      await Future<void>.delayed(const Duration(milliseconds: 600));
      await _load();
    } catch (e) {
      if (mounted) setState(() => error = plainError(e));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = status;
    final hint = s?['hint'] as String?;
    final subtitle =
        error ??
        (s == null
            ? 'Checking the panel…'
            : !enabled
            ? 'Off. Turn on for quick actions in the panel: send files or the clipboard to a device, open its files, remote desktop or terminal, and pairing alerts.'
            : s['host'] != true
            ? hint ?? 'No tray host is running on this desktop.'
            : s['running'] == true
            ? 'In the panel now and at login. Right-click (or click) the Covey icon for quick actions.'
            : 'Starting…');
    return SwitchListTile(
      key: const ValueKey('settings-linux-tray'),
      secondary: const Icon(Icons.dock_outlined),
      title: const Text('Tray icon'),
      subtitle: Text(subtitle),
      value: enabled,
      onChanged: busy ? null : _set,
    );
  }
}

/// Settings → Desktop → Window title bar (Linux): the title bar. Tiling window managers draw their own borders, so
/// the bar can be turned off; by default it is off there and on elsewhere.
class LinuxWindowSettings extends StatefulWidget {
  const LinuxWindowSettings({super.key, required this.core});
  final CoreBridge core;

  @override
  State<LinuxWindowSettings> createState() => _LinuxWindowSettingsState();
}

class _LinuxWindowSettingsState extends State<LinuxWindowSettings> {
  bool decorated = true;
  bool automatic = true;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    final core = widget.core;
    final saved = core is LocalCore
        ? LinuxShell.windowDecorationsSetting(core)
        : null;
    final now = await LinuxShell.windowDecorated();
    if (!mounted) return;
    setState(() {
      automatic = saved == null;
      decorated = now;
    });
  }

  Future<void> _set(bool? value) async {
    final core = widget.core;
    if (core is! LocalCore) return;
    await LinuxShell.setWindowDecorations(core, value);
    if (value != null) {
      setState(() {
        decorated = value;
        automatic = false;
      });
    } else {
      // Back to automatic: the choice applies at the next start.
      setState(() => automatic = true);
    }
  }

  @override
  Widget build(BuildContext context) {
    return Column(
      children: [
        SwitchListTile(
          key: const ValueKey('settings-linux-titlebar'),
          secondary: const Icon(Icons.web_asset_outlined),
          title: const Text('Window title bar'),
          subtitle: Text(
            decorated
                ? 'Shown. Turn off on a tiling window manager, which draws its own borders.'
                : 'Hidden. Move and close the window with your window manager.',
          ),
          value: decorated,
          onChanged: _set,
        ),
        if (!automatic)
          Align(
            alignment: Alignment.centerLeft,
            child: Padding(
              padding: const EdgeInsets.only(left: 72),
              child: TextButton(
                key: const ValueKey('settings-linux-titlebar-auto'),
                onPressed: () => _set(null),
                child: const Text('Choose automatically at start'),
              ),
            ),
          ),
      ],
    );
  }
}

/// Linux: how much of the desktop shows through the whole window, for compositors that show
/// the wallpaper (COSMIC) or frost it (Hyprland's blur).
class LinuxWindowOpacity extends StatefulWidget {
  const LinuxWindowOpacity({super.key, required this.core});
  final CoreBridge core;

  @override
  State<LinuxWindowOpacity> createState() => _LinuxWindowOpacityState();
}

class _LinuxWindowOpacityState extends State<LinuxWindowOpacity> {
  bool? translucent;

  @override
  void initState() {
    super.initState();
    unawaited(
      LinuxShell.windowTranslucent().then((v) {
        if (mounted) setState(() => translucent = v);
      }),
    );
  }

  @override
  Widget build(BuildContext context) {
    final core = widget.core;
    return ValueListenableBuilder<double>(
      valueListenable: LinuxShell.windowOpacity,
      builder: (context, opacity, _) {
        final percent = (opacity * 100).round();
        final String note;
        if (opacity >= 1) {
          note = 'Opaque. Lower it to see the wallpaper through the window.';
        } else if (translucent == false) {
          note = 'Restart Covey to see through the window. Your compositor must support transparency.';
        } else {
          note = 'The whole window shows the desktop through it. Hyprland frosts it with decoration:blur.';
        }
        return ListTile(
          key: const ValueKey('settings-window-opacity'),
          contentPadding: const EdgeInsets.fromLTRB(20, 6, 12, 6),
          leading: const Icon(Icons.opacity),
          title: Text('Window opacity · $percent%'),
          subtitle: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Slider(
                key: const ValueKey('settings-window-opacity-slider'),
                value: opacity,
                min: 0.3,
                max: 1,
                divisions: 14,
                label: '$percent%',
                onChanged: core is LocalCore
                    ? (v) => unawaited(LinuxShell.setWindowOpacity(core, v))
                    : null,
              ),
              Text(note),
            ],
          ),
        );
      },
    );
  }
}

/// Linux: open terminals in the user's own tmux (an attached client, or a new terminal
/// window attached to their session) instead of inside the Covey window.
class LinuxTerminalSettings extends StatefulWidget {
  const LinuxTerminalSettings({super.key, required this.core});
  final CoreBridge core;

  @override
  State<LinuxTerminalSettings> createState() => _LinuxTerminalSettingsState();
}

class _LinuxTerminalSettingsState extends State<LinuxTerminalSettings> {
  bool external = true;
  String emulator = '';

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final settings = await widget.core.appSettings();
      if (!mounted) return;
      setState(() {
        external = settings[ExternalTerminal.enabledKey] != false;
        emulator = '${settings[ExternalTerminal.emulatorKey] ?? ''}';
      });
    } catch (_) {}
  }

  Future<void> _editEmulator() async {
    var draft = emulator;
    final result = await showDialog<String>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Terminal program'),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            TextFormField(
              key: const ValueKey('settings-linux-terminal-emulator-input'),
              initialValue: emulator,
              autofocus: true,
              decoration: const InputDecoration(hintText: 'alacritty -e'),
              onChanged: (value) => draft = value,
              onFieldSubmitted: (value) => Navigator.pop(context, value.trim()),
            ),
            const SizedBox(height: 12),
            Text(
              'Used when no tmux client is open. Covey adds the tmux attach command after it. '
              'Leave empty to use \$TERMINAL, xdg-terminal-exec or the first terminal found.',
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ],
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, draft.trim()),
            child: const Text('Save'),
          ),
        ],
      ),
    );
    if (result == null || result == emulator) return;
    await widget.core.appSettings(
      update: {ExternalTerminal.emulatorKey: result},
    );
    if (mounted) setState(() => emulator = result);
  }

  @override
  Widget build(BuildContext context) {
    return Column(
      children: [
        SwitchListTile(
          key: const ValueKey('settings-linux-external-terminal'),
          secondary: const Icon(Icons.terminal),
          title: const Text('Open terminals in tmux'),
          subtitle: Text(
            external
                ? 'A new window in the tmux session you are using, or a terminal window '
                      'attached to it when none is open. Without tmux, terminals open here.'
                : 'Terminals open inside Covey',
          ),
          value: external,
          onChanged: (value) async {
            setState(() => external = value);
            await widget.core.appSettings(
              update: {ExternalTerminal.enabledKey: value},
            );
          },
        ),
        if (external)
          ListTile(
            key: const ValueKey('settings-linux-terminal-emulator'),
            leading: const Icon(Icons.open_in_new),
            title: const Text('Terminal program'),
            subtitle: Text(emulator.isEmpty ? 'Automatic' : emulator),
            trailing: const Icon(Icons.edit_outlined),
            onTap: _editEmulator,
          ),
      ],
    );
  }
}
