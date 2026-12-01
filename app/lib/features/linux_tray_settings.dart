import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/linux_shell.dart';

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
      if (mounted) setState(() => error = '$e');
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
      if (mounted) setState(() => error = '$e');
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
