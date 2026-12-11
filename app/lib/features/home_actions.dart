// Home's app-bar actions: compact icon buttons for the Workspace (terminal), Files, Find a device, Vaults and the "Stay reachable offline" switch, so Home's body keeps to status and shortcuts.
import 'dart:async';
import 'dart:io' show Platform;

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'device_ring.dart';
import 'home_dashboard.dart' show localTerminalName;
import 'vaults.dart';

/// The icon buttons Home adds to the app bar.
List<Widget> homeBarActions(
  BuildContext context, {
  required CoreBridge core,
  required List peers,
  required VoidCallback onOpenTerminal,
  VoidCallback? onOpenFiles,
}) => [
  IconButton(
    key: const ValueKey('home-open-terminal'),
    tooltip: localTerminalName,
    visualDensity: VisualDensity.compact,
    icon: const Icon(Icons.terminal_outlined),
    onPressed: onOpenTerminal,
  ),
  if (onOpenFiles != null)
    IconButton(
      key: const ValueKey('home-open-file-manager'),
      tooltip: 'Files',
      visualDensity: VisualDensity.compact,
      icon: const Icon(Icons.folder_outlined),
      onPressed: onOpenFiles,
    ),
  IconButton(
    key: const ValueKey('home-find-device'),
    tooltip: 'Find a device',
    visualDensity: VisualDensity.compact,
    icon: const Icon(Icons.notifications_active_outlined),
    onPressed: () => unawaited(showRingDevicesSheet(context, core, peers)),
  ),
  IconButton(
    key: const ValueKey('home-open-vaults'),
    tooltip: 'Vaults',
    visualDensity: VisualDensity.compact,
    icon: const Icon(Icons.shield_outlined),
    onPressed: () => Navigator.push(
      context,
      MaterialPageRoute<void>(builder: (_) => VaultsScreen(core: core)),
    ),
  ),
  if (Platform.isAndroid) KeepAwakeButton(core: core),
];

/// "Stay reachable offline" (Android): keeps the phone awake for the local network while it
/// has no internet; with internet it sleeps and wakes for a connection. A tap turns it on or
/// off; the icon shows the state.
class KeepAwakeButton extends StatefulWidget {
  const KeepAwakeButton({super.key, required this.core});

  final CoreBridge core;

  @override
  State<KeepAwakeButton> createState() => _KeepAwakeButtonState();
}

class _KeepAwakeButtonState extends State<KeepAwakeButton>
    with WidgetsBindingObserver {
  /// keep_awake_offline and keep_awake_reason; null until read.
  static Map<String, dynamic>? _last;
  Map<String, dynamic>? _settings = _last;
  bool _saving = false;
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    unawaited(_read());
    // The reason changes with the network; a cheap settings read keeps the icon true.
    _poll = Timer.periodic(const Duration(seconds: 30), (_) => _read());
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _poll?.cancel();
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) unawaited(_read());
  }

  Future<void> _read() async {
    final life = WidgetsBinding.instance.lifecycleState;
    if (life != null && life != AppLifecycleState.resumed) return;
    try {
      final s = await widget.core.appSettings();
      if (mounted) setState(() => _settings = _last = s);
    } catch (_) {}
  }

  Future<void> _toggle() async {
    final on = _settings?['keep_awake_offline'] == true;
    setState(() => _saving = true);
    final messenger = ScaffoldMessenger.maybeOf(context);
    try {
      final s = await widget.core.appSettings(
        update: {'keep_awake_offline': !on},
      );
      if (!mounted) return;
      setState(() => _settings = _last = s);
      messenger?.hideCurrentSnackBar();
      messenger?.showSnackBar(
        SnackBar(
          content: Text(
            !on
                ? 'Stay reachable offline is on: without internet this phone stays awake '
                      'for the local network.'
                : 'Stay reachable offline is off.',
          ),
        ),
      );
    } catch (e) {
      messenger?.showSnackBar(SnackBar(content: Text('Could not save: $e')));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = _settings;
    if (s == null || !s.containsKey('keep_awake_offline')) {
      return const SizedBox.shrink();
    }
    final on = s['keep_awake_offline'] == true;
    final reason = '${s['keep_awake_reason'] ?? ''}';
    final state = switch (reason) {
      'offline' => 'awake, no internet',
      'wake' => 'awake for a connection',
      _ when on => 'sleeps until a connection wakes it',
      _ => 'off',
    };
    final colors = Theme.of(context).colorScheme;
    return IconButton(
      key: const ValueKey('keep-awake-offline'),
      tooltip: 'Stay reachable offline: $state',
      visualDensity: VisualDensity.compact,
      isSelected: on,
      color: on ? colors.primary : null,
      icon: Icon(
        !on
            ? Icons.bedtime_off_outlined
            : reason == 'offline' || reason == 'wake'
            ? Icons.wifi_tethering
            : Icons.bedtime_outlined,
      ),
      onPressed: _saving ? null : () => unawaited(_toggle()),
    );
  }
}
