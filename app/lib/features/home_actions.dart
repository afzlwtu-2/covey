// Home's one app-bar action: a "More" menu with Files (Linux), Find a device, Vaults and the "Stay reachable offline" switch, so the bar keeps to Networks, Settings and this menu on a phone.
import 'dart:async';
import 'dart:io' show Platform;

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'device_ring.dart';
import 'vaults.dart';
import '../core/ui_helpers.dart';

/// Home's "More" menu. The Workspace (terminal) is the first row of Quick terminals, so the
/// bar carries only what is used now and then.
class HomeMoreMenu extends StatefulWidget {
  const HomeMoreMenu({
    super.key,
    required this.core,
    required this.peers,
    this.onOpenFiles,
  });

  final CoreBridge core;
  final List peers;
  final VoidCallback? onOpenFiles;

  @override
  State<HomeMoreMenu> createState() => _HomeMoreMenuState();
}

enum _HomeAction { files, find, vaults, keepAwake }

class _HomeMoreMenuState extends State<HomeMoreMenu>
    with WidgetsBindingObserver {
  /// keep_awake_offline and keep_awake_reason (Android); null until read.
  static Map<String, dynamic>? _last;
  Map<String, dynamic>? _settings = _last;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    unawaited(_read());
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) unawaited(_read());
  }

  Future<void> _read() async {
    if (!Platform.isAndroid) return;
    try {
      final s = await widget.core.appSettings();
      if (mounted) setState(() => _settings = _last = s);
    } catch (_) {}
  }

  bool get _keepAwakeKnown =>
      Platform.isAndroid &&
      (_settings?.containsKey('keep_awake_offline') ?? false);

  /// What "Stay reachable offline" is doing now, for the menu row.
  String get _keepAwakeState {
    final s = _settings ?? const {};
    final on = s['keep_awake_offline'] == true;
    return switch ('${s['keep_awake_reason'] ?? ''}') {
      'offline' => 'On · awake, no internet',
      'wake' => 'On · awake for a connection',
      _ when on => 'On · sleeps until a connection wakes it',
      _ => 'Off',
    };
  }

  Future<void> _toggleKeepAwake() async {
    final on = _settings?['keep_awake_offline'] == true;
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
      messenger?.showSnackBar(
        SnackBar(content: Text('Could not save: ${plainError(e)}')),
      );
    }
  }

  void _choose(_HomeAction action) {
    switch (action) {
      case _HomeAction.files:
        widget.onOpenFiles?.call();
      case _HomeAction.find:
        unawaited(showRingDevicesSheet(context, widget.core, widget.peers));
      case _HomeAction.vaults:
        unawaited(
          Navigator.push(
            context,
            MaterialPageRoute<void>(
              builder: (_) => VaultsScreen(core: widget.core),
            ),
          ),
        );
      case _HomeAction.keepAwake:
        unawaited(_toggleKeepAwake());
    }
  }

  @override
  Widget build(BuildContext context) {
    final on = _settings?['keep_awake_offline'] == true;
    final colors = Theme.of(context).colorScheme;
    return PopupMenuButton<_HomeAction>(
      key: const ValueKey('home-more'),
      tooltip: 'More',
      icon: const Icon(Icons.more_vert),
      onOpened: () => unawaited(_read()),
      onSelected: _choose,
      itemBuilder: (_) => [
        if (widget.onOpenFiles != null)
          const PopupMenuItem(
            key: ValueKey('home-open-file-manager'),
            value: _HomeAction.files,
            child: ListTile(
              leading: Icon(Icons.folder_outlined),
              title: Text('Files'),
            ),
          ),
        const PopupMenuItem(
          key: ValueKey('home-find-device'),
          value: _HomeAction.find,
          child: ListTile(
            leading: Icon(Icons.notifications_active_outlined),
            title: Text('Find a device'),
          ),
        ),
        const PopupMenuItem(
          key: ValueKey('home-open-vaults'),
          value: _HomeAction.vaults,
          child: ListTile(
            leading: Icon(Icons.shield_outlined),
            title: Text('Vaults'),
          ),
        ),
        if (_keepAwakeKnown) ...[
          const PopupMenuDivider(),
          PopupMenuItem(
            key: const ValueKey('keep-awake-offline'),
            value: _HomeAction.keepAwake,
            child: ListTile(
              leading: Icon(
                on ? Icons.wifi_tethering : Icons.bedtime_off_outlined,
                color: on ? colors.primary : null,
              ),
              title: const Text('Stay reachable offline'),
              subtitle: Text(_keepAwakeState),
              trailing: IgnorePointer(
                child: Switch(value: on, onChanged: (_) {}),
              ),
            ),
          ),
        ],
      ],
    );
  }
}
