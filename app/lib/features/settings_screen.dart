import 'dart:async';
import 'dart:io';

import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';

import '../core/bridge.dart';
import '../core/debug_trace.dart';
import '../core/dev_server.dart';
import '../core/linux_shell.dart';
import 'addon_store.dart';
import 'addons.dart';
import 'appearance.dart';
import 'app_backup.dart';
import 'app_updates.dart';
import 'changelog.dart';
import 'theme_plugins.dart';
import 'covey_keyboard_settings.dart';
import 'keyboard_decoration.dart';
import 'settings_section.dart';
import 'chat/chat_client.dart' show ChatClient;
import 'chat/chat_device_stats.dart' show ChatStatsSettings;
import 'chat/covey_feedback.dart' show CoveyFeedbackScreen;
import 'read_aloud.dart';
import 'terminal_voice.dart';
import 'debug_log_screen.dart';
import 'linux_tray_settings.dart';
import 'permission_wizard.dart';
import 'process_network.dart';
import 'public_shares.dart';
import 'server_sync_screen.dart';
import 'termux_backup_dialog.dart';
import 'wiki_screen.dart';
import '../core/ui_helpers.dart';

typedef _SettingsSnapshot = ({
  Map<String, dynamic> values,
  Map<String, dynamic> runtime,
  Map<String, dynamic> permissions,
  String? version,
});

/// App-wide access, execution-mode submenus, verbose logging, and Go library management.

/// What a computer runs once so Local ADB can turn adb on after reboots.
const adbBootGrantCommand =
    'adb shell pm grant com.termux android.permission.WRITE_SECURE_SETTINGS';

class SettingsScreen extends StatefulWidget {
  const SettingsScreen({
    super.key,
    required this.core,
    this.appearance,
    this.amoledConfig,
    this.onAppearance,
    this.onNavigation,
  });
  final CoreBridge core;
  final Future<void> Function(BuildContext)? onNavigation;

  /// The current theme ('system', 'light', 'dark', 'amoled', 'matte' or Circuit).
  final String? appearance;
  final AmoledStyleConfig? amoledConfig;

  /// Applies a theme; Matte, AMOLED and Circuit open their editors on the given context.
  final Future<void> Function(BuildContext context, String value)? onAppearance;

  static final _snapshots = Expando<_SettingsSnapshot>();

  static Future<void> prefetch(CoreBridge core) async {
    try {
      final snapshot = await _readSnapshot(core);
      _snapshots[core] ??= snapshot;
    } catch (_) {}
  }

  static Future<_SettingsSnapshot> _readSnapshot(CoreBridge core) async {
    final result = await core.appSettings();
    final android = result['android'] == true && core is LocalCore;
    final info = await Future.wait<Object?>([
      () async {
        try {
          if (android) return await AppUpdates.version();
          if (result['android'] != true && Platform.isLinux) {
            return await LinuxShell.installedVersion();
          }
        } catch (_) {}
        return null;
      }(),
      if (android)
        core
            .permissionsStatus(autoGrant: false)
            .catchError((_) => <String, dynamic>{})
      else
        Future.value(<String, dynamic>{}),
      if (result['go_runtime'] case final Map runtime)
        Future.value(Map<String, dynamic>.from(runtime))
      else
        core.goBinariesStatus().catchError((_) => <String, dynamic>{}),
    ]);
    return (
      values: result,
      permissions: info[1] as Map<String, dynamic>,
      runtime: info[2] as Map<String, dynamic>,
      version: info[0] as String?,
    );
  }

  @override
  State<SettingsScreen> createState() => _SettingsScreenState();
}

class _SettingsScreenState extends State<SettingsScreen>
    with WidgetsBindingObserver {
  /// This device's feedback as last read, so reopening shows it at once.
  final _feedback = <String?, List<Map<String, dynamic>>>{};
  static const _backupEvents = EventChannel('dev.covey/termux_backup');
  Map<String, dynamic> values = {};
  Map<String, dynamic> goRuntime = {};
  Map<String, dynamic> permissions = {};
  bool saving = false;
  int _loadRevision = 0;
  String? error;
  String? notice;
  String? appVersion;
  StreamSubscription<dynamic>? _backupSubscription;
  Map<String, dynamic>? _backupProgress;
  bool _backupRequest = false;
  String? _backupNotice;
  bool _backupFailed = false;
  bool get _backupBusy => _backupRequest || _backupProgress != null;
  late String? _appearance = widget.appearance;

  Future<void> _pickTheme() async {
    final apply = widget.onAppearance;
    if (apply == null) return;
    final value = await showDialog<String>(
      context: context,
      builder: (context) => SimpleDialog(
        title: const Text('Theme'),
        children: [
          for (final plugin in ThemePlugin.all)
            ListTile(
              key: ValueKey('settings-theme-${plugin.id}'),
              leading: Icon(
                plugin.id == ThemePlugin.resolve(_appearance).id
                    ? Icons.radio_button_checked
                    : Icons.radio_button_unchecked,
              ),
              title: Text(plugin.label),
              subtitle: plugin.editor == null
                  ? null
                  : const Text('Opens its editor'),
              onTap: () => Navigator.pop(context, plugin.id),
            ),
          if (widget.core is LocalCore)
            ListTile(
              key: const ValueKey('theme-import'),
              leading: const Icon(Icons.file_open_outlined),
              title: const Text('Import theme'),
              onTap: () => Navigator.pop(context, 'import'),
            ),
          if (ThemePlugin.imported != null)
            ListTile(
              leading: const Icon(Icons.delete_outline),
              title: const Text('Remove imported theme'),
              onTap: () => Navigator.pop(context, 'remove'),
            ),
        ],
      ),
    );
    if (value == null || !mounted) return;
    var selected = value;
    if (value == 'import' || value == 'remove') {
      try {
        var raw = '';
        ThemePack? pack;
        if (value == 'import') {
          final data = await (widget.core as LocalCore).withPickedFile<String>((
            path,
          ) async {
            final file = File(path);
            if (await file.length() > 1024) {
              throw const FormatException('Themes must be 1 KiB or smaller.');
            }
            return file.readAsString();
          });
          if (data == null || !mounted) return;
          raw = data;
          pack = ThemePack.parse(raw);
        }
        final ok = await showDialog<bool>(
          context: context,
          builder: (c) => AlertDialog(
            title: Text(
              pack == null ? 'Remove imported theme?' : 'Apply ${pack.label}?',
            ),
            content: pack == null
                ? Text(
                    'Remove ${ThemePlugin.imported!.label} from this device.',
                  )
                : Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      for (final brightness in Brightness.values)
                        Builder(
                          builder: (_) {
                            final scheme = ColorScheme.fromSeed(
                              seedColor: pack!.seed,
                              brightness: brightness,
                            );
                            return ListTile(
                              tileColor: scheme.surface,
                              title: Text(
                                brightness == Brightness.dark
                                    ? 'Dark'
                                    : 'Light',
                                style: TextStyle(color: scheme.onSurface),
                              ),
                              leading: CircleAvatar(
                                backgroundColor: scheme.primary,
                              ),
                            );
                          },
                        ),
                      if (ThemePlugin.imported != null)
                        Text('Replaces ${ThemePlugin.imported!.label}.'),
                    ],
                  ),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(c, false),
                child: const Text('Cancel'),
              ),
              FilledButton(
                onPressed: () => Navigator.pop(c, true),
                child: Text(pack == null ? 'Remove' : 'Apply'),
              ),
            ],
          ),
        );
        if (ok != true || !mounted) return;
        await widget.core.appSettings(update: {'theme_pack': raw});
        if (!mounted) return;
        ThemePlugin.loadPack(raw);
        selected = pack != null
            ? 'pack'
            : _appearance == 'pack'
            ? 'system'
            : _appearance ?? 'system';
        if (pack == null && _appearance != 'pack') {
          setState(() {});
          return;
        }
      } catch (e) {
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(
              content: Text(
                e is FormatException
                    ? 'Invalid theme. Choose a version 1 Covey theme file.'
                    : 'Could not update the imported theme.',
              ),
            ),
          );
        }
        return;
      }
    }
    if (!mounted) return;
    setState(() => _appearance = selected);
    await apply(context, selected);
  }

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    if (SettingsScreen._snapshots[widget.core] case final cached?) {
      _display(cached);
    }
    load();
    if (Addons.of(widget.core).supported) {
      unawaited(AddonStore.of(widget.core).check());
    }
  }

  @override
  void dispose() {
    unawaited(_backupSubscription?.cancel());
    _adbWatch?.cancel();
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed && !saving && !_backupBusy) {
      load();
    }
  }

  Future<void> load() async {
    final revision = ++_loadRevision;
    try {
      final snapshot = await SettingsScreen._readSnapshot(widget.core);
      if (!mounted || revision != _loadRevision) return;
      if (snapshot.values['android'] == true && widget.core is LocalCore) {
        _backupSubscription ??= _backupEvents.receiveBroadcastStream().listen((
          event,
        ) {
          if (mounted) {
            setState(
              () => _backupProgress = event is Map
                  ? Map<String, dynamic>.from(event)
                  : null,
            );
          }
        });
      }
      SettingsScreen._snapshots[widget.core] = snapshot;
      setState(() => _display(snapshot));
    } catch (e) {
      if (mounted && revision == _loadRevision && values.isEmpty) {
        setState(() => error = plainError(e));
      }
    }
  }

  void _display(_SettingsSnapshot snapshot) {
    values = snapshot.values;
    goRuntime = snapshot.runtime;
    permissions = snapshot.permissions;
    appVersion = snapshot.version;
  }

  Future<void> action(Future<void> Function() operation) async {
    if (saving) {
      return;
    }
    _loadRevision++;
    setState(() {
      saving = true;
      error = null;
      notice = null;
    });
    try {
      await operation();
    } catch (e) {
      if (mounted) {
        setState(() => error = plainError(e));
      }
    }
    if (mounted) {
      setState(() => saving = false);
    }
  }

  Future<void> save(String key, bool value) => action(() async {
    if (key == 'debug_mode') {
      DebugTrace.setEnabled(value);
      DebugTrace.logFlow('Settings', 'debug_mode -> $value');
    }
    final result = await widget.core.appSettings(update: {key: value});
    Map<String, dynamic>? updatedPerms;
    String? nextNotice;
    if (value &&
        (key == 'root_enabled' || key == 'shizuku_enabled') &&
        result['android'] == true) {
      try {
        updatedPerms = await widget.core.permissionsStatus(autoGrant: false);
        nextNotice = updatedPerms['all_granted'] == true
            ? '${key == 'root_enabled' ? 'Root access' : 'Shizuku'} enabled and all permissions granted.'
            : '${key == 'root_enabled' ? 'Root access' : 'Shizuku'} enabled.';
      } catch (_) {}
    }
    if (mounted) {
      setState(() {
        values = result;
        if (updatedPerms != null) permissions = updatedPerms;
        if (nextNotice != null) notice = nextNotice;
        if (result.containsKey('debug_mode')) {
          DebugTrace.setEnabled(result['debug_mode'] != false);
        }
        if (result['go_runtime'] is Map) {
          goRuntime = Map<String, dynamic>.from(result['go_runtime'] as Map);
        }
        SettingsScreen._snapshots[widget.core] = (
          values: values,
          runtime: goRuntime,
          permissions: permissions,
          version: appVersion,
        );
      });
    }
  });

  Future<void> termuxBackup({required bool restore}) async {
    if (saving || _backupBusy) return;
    Map<String, dynamic>? backupSpec;
    if (restore) {
      final confirmed = await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: const Text('Restore Termux Home?'),
          content: const Text(
            'Close Termux tabs and stop shell jobs first. The backup becomes '
            'your active Home. Your current Home is saved in a separate folder. '
            'You can reinstall the saved packages afterward.',
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(context, true),
              child: const Text('Choose backup'),
            ),
          ],
        ),
      );
      if (confirmed != true || !mounted) return;
    } else {
      try {
        final listing = await LocalCore.channel
            .invokeMapMethod<String, dynamic>('listTermuxBackupEntries');
        if (!mounted) return;
        if (listing != null) {
          final selection = await showTermuxBackupDialog(
            context,
            initialListing: listing,
            loadFolder: (subpath) =>
                LocalCore.channel.invokeMapMethod<String, dynamic>(
                  'listTermuxBackupEntries',
                  {'path': ?subpath},
                ),
          );
          if (selection == null || !mounted) return;
          backupSpec = selection.toSpec();
        }
      } on PlatformException catch (error) {
        if (!mounted) return;
        setState(() {
          _backupNotice = error.message ?? error.code;
          _backupFailed = true;
        });
        return;
      }
    }
    setState(() {
      _backupRequest = true;
      _backupNotice = null;
      _backupFailed = false;
    });
    try {
      final result = await LocalCore.channel.invokeMapMethod<String, dynamic>(
        restore ? 'restoreTermuxBackup' : 'createTermuxBackup',
        !restore && backupSpec != null ? {'spec': backupSpec} : null,
      );
      if (!mounted || result == null) return;
      final previous = result['previous_home'] as String? ?? '';
      final skipped = result['skipped'] as int? ?? 0;
      final excluded = result['excluded'] as int? ?? 0;
      setState(() {
        _backupNotice = restore
            ? 'Termux Home restored. ${result['package_count']} package names '
                  'saved.${previous.isEmpty ? '' : ' Previous Home is at ../$previous.'}'
            : skipped == 0
            ? (excluded == 0
                  ? 'Termux backup saved and verified.'
                  : 'Termux backup saved and verified ($excluded generated/cache items excluded).')
            : 'Termux backup saved and verified. Skipped $skipped '
                  'unreadable or disappearing entries.';
      });
    } on PlatformException catch (error) {
      if (mounted) {
        setState(() {
          _backupNotice = error.message ?? error.code;
          _backupFailed = true;
        });
      }
    } finally {
      if (mounted) setState(() => _backupRequest = false);
    }
  }

  bool _adbGrantCopied = false;

  Timer? _adbWatch;

  /// Local ADB connects in the background and may wait for a tap on Android's prompt: its line
  /// follows that until it is ready, has failed or is off.
  void _watchLocalAdb() {
    final status = '${values['self_adb_status'] ?? ''}';
    final busy =
        values['android'] == true &&
        values['self_adb_enabled'] == true &&
        !status.startsWith('Ready') &&
        !status.startsWith('Failed');
    if (!busy) {
      _adbWatch?.cancel();
      _adbWatch = null;
      return;
    }
    _adbWatch ??= Timer.periodic(const Duration(seconds: 3), (_) async {
      if (saving || ModalRoute.of(context)?.isCurrent == false) return;
      final revision = _loadRevision;
      try {
        final next = await widget.core.appSettings();
        if (!mounted || saving || revision != _loadRevision) return;
        setState(
          () => values = {
            ...values,
            for (final e in next.entries)
              if (e.key.startsWith('self_adb_')) e.key: e.value,
          },
        );
      } catch (_) {}
    });
  }

  bool _settingUpTerminal = false;

  /// Takes minutes, so the other settings stay usable meanwhile.
  Future<void> _setUpTerminal() async {
    setState(() {
      _settingUpTerminal = true;
      error = null;
    });
    String? failure;
    try {
      await widget.core.openConnectionSetup('terminal-setup');
    } catch (e) {
      failure = plainError(e);
    }
    if (!mounted) return;
    setState(() {
      _settingUpTerminal = false;
      error = failure;
    });
    await load();
  }

  Future<void> copyTermuxPackages() async {
    try {
      final packages = await LocalCore.channel.invokeMethod<String>(
        'savedTermuxPackages',
      );
      if (packages != null && packages.isNotEmpty) {
        await Clipboard.setData(ClipboardData(text: 'pkg install $packages'));
      }
      if (mounted) {
        setState(() {
          _backupFailed = false;
          _backupNotice = packages == null || packages.isEmpty
              ? 'There are no saved package names. Restore a backup first.'
              : 'Package install command copied. Paste it in Termux when ready.';
        });
      }
    } on PlatformException catch (error) {
      if (mounted) {
        setState(() {
          _backupFailed = true;
          _backupNotice = error.message ?? error.code;
        });
      }
    }
  }

  Widget _termuxBackupStatus() {
    final phase = _backupProgress?['phase'];
    final bytes = _backupProgress?['bytes'] as int? ?? 0;
    final total = _backupProgress?['total'] as int?;
    final fraction = total == null || total <= 0
        ? null
        : (bytes / total).clamp(0.0, 1.0);
    final label = switch (phase) {
      'choose_backup' => 'Choose a backup file',
      'choose_destination' => 'Choose where to save the backup',
      'write' => 'Writing archive',
      'verify' => 'Verifying saved archive',
      'restore' => 'Reading backup',
      'finish_restore' => 'Applying restore',
      _ => 'Waiting for Android',
    };
    final counts = switch (phase) {
      'write' => '${_backupBytes(bytes)} written',
      'verify' || 'restore' when fraction != null =>
        '${_backupBytes(bytes)} of ${_backupBytes(total!)} · ${(fraction * 100).floor()}%',
      'verify' || 'restore' => '${_backupBytes(bytes)} read',
      _ => null,
    };
    return Padding(
      key: const ValueKey('termux-backup-status'),
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (_backupBusy) ...[
            Text(label, style: Theme.of(context).textTheme.titleSmall),
            if (counts != null) Text(counts),
            if (fraction != null) ...[
              const SizedBox(height: 8),
              LinearProgressIndicator(value: fraction),
            ],
          ] else
            Semantics(
              liveRegion: true,
              child: Text(
                _backupNotice!,
                style: _backupFailed
                    ? TextStyle(color: Theme.of(context).colorScheme.error)
                    : null,
              ),
            ),
        ],
      ),
    );
  }

  String _backupBytes(int bytes) {
    if (bytes < 1024) return '$bytes B';
    if (bytes < 1024 * 1024) {
      return '${(bytes / 1024).toStringAsFixed(1)} KiB';
    }
    if (bytes < 1024 * 1024 * 1024) {
      return '${(bytes / (1024 * 1024)).toStringAsFixed(1)} MiB';
    }
    return '${(bytes / (1024 * 1024 * 1024)).toStringAsFixed(2)} GiB';
  }

  Future<void> _openSubmenu({
    required String title,
    required String subtitle,
    required String banner,
    required bool parentActive,
    required List<(String key, String title, String subtitle)> items,
    List<(String title, String subtitle)> automatic = const [],
  }) async {
    await Navigator.of(context).push<void>(
      MaterialPageRoute(
        builder: (_) => _PrivilegeFeaturesPage(
          core: widget.core,
          title: title,
          subtitle: subtitle,
          banner: banner,
          parentActive: parentActive,
          initialValues: Map<String, dynamic>.from(values),
          items: items,
          automatic: automatic,
        ),
      ),
    );
    if (mounted) {
      await load();
    }
  }

  /// Counts running agent chats on this device (best-effort) so the restart confirmation can
  /// tell the owner if active chats will be stopped.
  Future<int> _activeChatCount() async {
    if (!hasAddon(widget.core, 'agents')) return 0;
    final core = widget.core;
    if (core is! LocalCore) return 0;
    try {
      final res = await ChatClient(
        '${core.stateDir}/chat.sock',
      ).request('GET', null, '', timeout: const Duration(milliseconds: 1500));
      if (res is! Map) return 0;
      final sessions = res['sessions'];
      if (sessions is! List) return 0;
      var active = 0;
      for (final s in sessions) {
        if (s is! Map) continue;
        final status = '${s['status'] ?? ''}';
        final bg = (s['background'] as num?)?.toInt() ?? 0;
        if (status == 'starting' ||
            status == 'working' ||
            status == 'waiting' ||
            (s['live'] == true && bg > 0)) {
          active++;
        }
      }
      return active;
    } catch (_) {
      return 0;
    }
  }

  Future<void> _restartAgent() async {
    if (saving) return;
    final android = values['android'] == true;
    final active = android ? 0 : await _activeChatCount();
    if (!mounted) return;
    final message = active > 0
        ? '$active active agent ${active == 1 ? 'chat' : 'chats'} will stop and paired devices will briefly disconnect while covey-agent restarts.'
        : 'Paired devices and active transfers will briefly disconnect while covey-agent restarts.';
    final ok = await showCoveyConfirm(
      context,
      title: 'Restart covey-agent?',
      message: message,
      confirmLabel: 'Restart',
      destructive: active > 0,
      confirmKey: const ValueKey('confirm-restart-agent'),
    );
    if (!ok || !mounted) return;
    await action(() async {
      await widget.core.restartAgent();
      if (!mounted) return;
      ScaffoldMessenger.maybeOf(context)
        ?..hideCurrentSnackBar()
        ..showSnackBar(
          const SnackBar(
            content: Text('covey-agent restarted'),
            duration: Duration(seconds: 3),
          ),
        );
    });
  }

  Future<void> _restartApp() async {
    if (saving) return;
    final android = values['android'] == true;
    final ok = await showCoveyConfirm(
      context,
      title: 'Restart Covey?',
      message: android
          ? 'Covey and its background agent will restart. Active connections and chats will briefly stop.'
          : 'Close and reopen the Covey window? covey-agent and running chats stay alive.',
      confirmLabel: 'Restart',
      destructive: android,
      confirmKey: const ValueKey('confirm-restart-app'),
    );
    if (!ok || !mounted) return;
    await action(() => widget.core.restartApp());
  }

  Future<void> _restartBoth() async {
    if (saving) return;
    final active = await _activeChatCount();
    if (!mounted) return;
    final message = active > 0
        ? '$active active agent ${active == 1 ? 'chat' : 'chats'} will stop, covey-agent will restart, and this window will reopen.'
        : 'covey-agent will restart and this window will reopen.';
    final ok = await showCoveyConfirm(
      context,
      title: 'Restart Covey & covey-agent?',
      message: message,
      confirmLabel: 'Restart both',
      destructive: active > 0,
      confirmKey: const ValueKey('confirm-restart-both'),
    );
    if (!ok || !mounted) return;
    await action(() async {
      await widget.core.restartAgent();
      await widget.core.restartApp();
    });
  }

  Widget section(
    String title,
    IconData icon,
    List<Widget> children, {
    String? caption,
  }) => SettingsSection(
    title: title,
    icon: icon,
    caption: caption,
    children: children,
  );

  Widget toggle(String key, String title, String subtitle) =>
      SwitchListTile.adaptive(
        contentPadding: const EdgeInsets.symmetric(horizontal: 20, vertical: 6),
        title: Text(title),
        subtitle: Text(subtitle),
        value: values[key] == true,
        onChanged: saving || values.isEmpty
            ? null
            : (value) => save(key, value),
      );

  String _modeLabel(String mode) => switch (mode) {
    'root' => 'Root mode',
    'shizuku' => 'Shizuku mode',
    _ => 'Standard mode',
  };

  @override
  Widget build(BuildContext context) {
    _watchLocalAdb();
    final cs = Theme.of(context).colorScheme;
    final android =
        values['android'] == true || (values.isEmpty && Platform.isAndroid);
    final execMode = '${values['execution_mode'] ?? 'standard'}';
    final rootOn = values['root_enabled'] == true;
    final shizukuOn = values['shizuku_enabled'] == true;
    final goVersion = '${goRuntime['version'] ?? 'unknown'}';
    final goToolchain = '${goRuntime['go'] ?? ''}';
    final goHotCount = (goRuntime['hot_count'] as num?)?.toInt() ?? 0;
    final goLibs = (goRuntime['libraries'] as List? ?? const [])
        .whereType<Map>()
        .map((m) => Map<String, dynamic>.from(m))
        .toList();

    return Scaffold(
      appBar: AppBar(
        title: const Text('Settings'),
        actions: [
          IconButton(
            tooltip: 'Refresh settings',
            onPressed: saving || _backupBusy ? null : load,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: SafeArea(
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 760),
            child: ListView(
              padding: const EdgeInsets.fromLTRB(20, 12, 20, 32),
              children: [
                if (saving) const LinearProgressIndicator(),
                if (error != null)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 16),
                    child: MaterialBanner(
                      content: Text(error!),
                      actions: [
                        TextButton(
                          onPressed: () => setState(() => error = null),
                          child: const Text('Dismiss'),
                        ),
                      ],
                    ),
                  ),
                if (notice != null)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 16),
                    child: MaterialBanner(
                      content: Text(notice!),
                      actions: [
                        TextButton(
                          onPressed: () => setState(() => notice = null),
                          child: const Text('OK'),
                        ),
                      ],
                    ),
                  ),
                if (android || Addons.of(widget.core).supported)
                  section('Setup', Icons.verified_user_outlined, [
                    if (Addons.of(widget.core).supported)
                      ListTile(
                        contentPadding: const EdgeInsets.symmetric(
                          horizontal: 20,
                          vertical: 6,
                        ),
                        key: const ValueKey('settings-addons'),
                        leading: const Icon(Icons.extension_outlined),
                        title: const Text('Add-ons'),
                        subtitle: ListenableBuilder(
                          listenable: AddonStore.of(widget.core),
                          builder: (context, _) {
                            final n = AddonStore.of(widget.core).updates.length;
                            return Text(
                              n == 0
                                  ? 'Services, connections and plugins'
                                  : n == 1
                                  ? '1 update available'
                                  : '$n updates available',
                              key: const ValueKey('settings-addon-updates'),
                              style: n == 0
                                  ? null
                                  : TextStyle(
                                      color: Theme.of(context)
                                          .colorScheme
                                          .primary,
                                    ),
                            );
                          },
                        ),
                        trailing: const Icon(Icons.chevron_right),
                        onTap: () async {
                          await openAddons(context, widget.core);
                          if (mounted) setState(() {});
                        },
                      ),
                    if (android)
                      ListTile(
                        contentPadding: const EdgeInsets.symmetric(
                          horizontal: 20,
                          vertical: 6,
                        ),
                        key: const ValueKey('settings-permissions-wizard'),
                        leading: const Icon(Icons.verified_user_outlined),
                        title: const Text('Permissions & setup'),
                        subtitle: Text(() {
                          final items =
                              (neededPermissions(
                                            widget.core,
                                            permissions,
                                          )['permissions']
                                          as List? ??
                                      const [])
                                  .whereType<Map>()
                                  .toList();
                          final mode = _modeLabel(execMode);
                          if (items.isEmpty) return mode;
                          final granted = items
                              .where((p) => p['granted'] == true)
                              .length;
                          return '$granted/${items.length} granted · $mode';
                        }()),
                        trailing: const Icon(Icons.chevron_right),
                        enabled: !saving,
                        onTap: () async {
                          final updated = await showPermissionWizard(
                            context,
                            widget.core,
                            initialStatus: permissions.isEmpty
                                ? null
                                : permissions,
                          );
                          if (mounted && updated != null) {
                            await load();
                          }
                        },
                      ),
                  ]),
                if (widget.onAppearance != null)
                  section('Appearance', Icons.palette_outlined, [
                    if (widget.onNavigation != null)
                      ListTile(
                        key: const ValueKey('settings-navigation'),
                        leading: const Icon(Icons.dashboard_customize_outlined),
                        title: const Text('Navigation'),
                        subtitle: const Text('Choose which tabs to show'),
                        trailing: const Icon(Icons.chevron_right),
                        onTap: () => widget.onNavigation!(context),
                      ),
                    ListTile(
                      key: const ValueKey('settings-theme'),
                      contentPadding: const EdgeInsets.symmetric(
                        horizontal: 20,
                        vertical: 6,
                      ),
                      leading: const Icon(Icons.brightness_6_outlined),
                      title: const Text('Theme'),
                      subtitle: Text(ThemePlugin.resolve(_appearance).label),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: _pickTheme,
                    ),
                    if (!android && Platform.isLinux) ...[
                      const Divider(height: 1),
                      LinuxWindowOpacity(core: widget.core),
                    ],
                    if (android) ...[
                      const Divider(height: 1),
                      toggle(
                        'theme_icon',
                        'App icon follows the theme',
                        'Updates after you leave Covey; some launchers drop the shortcut',
                      ),
                    ],
                  ]),
                section('Keyboard', Icons.keyboard_outlined, [
                  if (android) ...[
                    KeyboardVoiceSettings(core: widget.core),
                    const Divider(height: 1),
                    ListTile(
                      key: const ValueKey('settings-covey-keyboard'),
                      contentPadding: const EdgeInsets.symmetric(
                        horizontal: 20,
                        vertical: 6,
                      ),
                      leading: const Icon(Icons.tune_outlined),
                      title: const Text('Covey keyboard settings'),
                      subtitle: const Text(
                        'Layout, row height, corner flicks, haptics and key mappings',
                      ),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: () => Navigator.push(
                        context,
                        MaterialPageRoute<void>(
                          builder: (_) => CoveyKeyboardSettingsScreen(
                            core: widget.core,
                            appearance: _appearance ?? 'system',
                            amoled: widget.amoledConfig,
                          ),
                        ),
                      ),
                    ),
                    const Divider(height: 1),
                  ],
                  KeyboardDecorationTile(
                    tileKey: const ValueKey('settings-keyboard-decoration'),
                    core: widget.core,
                    appearance: _appearance ?? 'system',
                    amoled:
                        widget.amoledConfig ??
                        AmoledStyleConfig.defaults(
                          red: _appearance == 'amoled-red',
                        ),
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 20,
                      vertical: 6,
                    ),
                  ),
                ]),
                if (hasAddon(widget.core, 'agents'))
                  section('Agent chats', Icons.forum_outlined, [
                    ChatStatsSettings(core: widget.core),
                  ]),
                if (hasAddon(widget.core, 'voice'))
                  section('Voice', Icons.record_voice_over_outlined, [
                    ReadAloudSettings(core: widget.core),
                    if (android) ...[
                      const Divider(height: 1),
                      RomanVoiceSettings(core: widget.core),
                    ],
                  ]),
                if (!android && Platform.isLinux)
                  section('Desktop', Icons.desktop_windows_outlined, [
                    LinuxWindowSettings(core: widget.core),
                    if (hasAddon(widget.core, 'terminal')) ...[
                      const Divider(height: 1),
                      LinuxTerminalSettings(core: widget.core),
                    ],
                  ]),
                if (android)
                  section('Behavior', Icons.tune_rounded, [
                    toggle(
                      'keep_awake',
                      'Keep screen awake',
                      'While Covey is open',
                    ),
                  ]),
                if (android) ...[
                  section('Root', Icons.admin_panel_settings_outlined, [
                    toggle(
                      'root_enabled',
                      'Root access',
                      '${values['root_status'] ?? 'Off'} · checked at every launch',
                    ),
                    const Divider(height: 1),
                    ListTile(
                      contentPadding: const EdgeInsets.symmetric(
                        horizontal: 20,
                        vertical: 6,
                      ),
                      leading: const Icon(Icons.account_tree_outlined),
                      title: const Text('Root features'),
                      subtitle: Text(
                        rootOn
                            ? 'Network helpers, background Termux and shudo'
                            : 'Turn on Root access first',
                      ),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: saving
                          ? null
                          : () => _openSubmenu(
                              title: 'Root features',
                              subtitle:
                                  'Used only while Root access is verified',
                              banner: rootOn
                                  ? 'Root access is active (UID 0).'
                                  : 'Root access is off. Turn it on in Settings first.',
                              parentActive: rootOn,
                              items: const [
                                (
                                  'root_feature_direct_link',
                                  'Root direct-link control',
                                  '5 GHz / 6 GHz hotspot and Wi-Fi Direct via cmd wifi',
                                ),
                                (
                                  'root_feature_neighbors',
                                  'Root neighbor & ARP lookup',
                                  'Find peer IPs with ip neigh when netlink is restricted',
                                ),
                                (
                                  'root_feature_shell_diag',
                                  'Root link diagnostics',
                                  'Privileged interface details in verbose logs, and which terminal programs use the network (Home → Covey traffic → Terminal)',
                                ),
                                (
                                  'root_feature_keep_terminal',
                                  'Keep Termux running',
                                  'Sessions keep running after Covey closes, without a notification',
                                ),
                                (
                                  'root_feature_shell_user',
                                  'Shell-user commands',
                                  'shudo in Termux runs a command as Android\'s shell user (su 2000)',
                                ),
                                (
                                  'root_feature_self_adb_tcp',
                                  'Local ADB without Wi-Fi',
                                  'After a reboot, Local ADB starts adbd on 127.0.0.1:5555 with runtime properties instead of Wireless debugging',
                                ),
                              ],
                              automatic: [
                                if (hasAddon(widget.core, 'desktop')) ...const [
                                  (
                                    'Screen sharing without a prompt',
                                    'Sessions start without Android asking each time',
                                  ),
                                  (
                                    'Remote control without Accessibility',
                                    'Viewers tap, swipe and type through root input',
                                  ),
                                ],
                              ],
                            ),
                    ),
                    if (rootOn)
                      Padding(
                        padding: const EdgeInsets.fromLTRB(20, 0, 20, 12),
                        child: Align(
                          alignment: Alignment.centerLeft,
                          child: TextButton.icon(
                            onPressed: saving
                                ? null
                                : () => save('root_enabled', true),
                            icon: const Icon(Icons.fact_check_outlined),
                            label: const Text('Recheck root permission'),
                          ),
                        ),
                      ),
                  ]),
                  section('Shizuku', Icons.shield_outlined, [
                    toggle(
                      'shizuku_enabled',
                      'Shizuku access',
                      '${values['shizuku_status'] ?? 'Service not running'}',
                    ),
                    const Divider(height: 1),
                    ListTile(
                      contentPadding: const EdgeInsets.symmetric(
                        horizontal: 20,
                        vertical: 6,
                      ),
                      leading: const Icon(Icons.tune),
                      title: const Text('Shizuku features'),
                      subtitle: Text(
                        shizukuOn
                            ? 'Hotspot, Wi-Fi Direct, Wi-Fi join and shudo'
                            : 'Turn on Shizuku access first',
                      ),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: saving
                          ? null
                          : () => _openSubmenu(
                              title: 'Shizuku features',
                              subtitle:
                                  'Runs through the Shizuku service, no root',
                              banner: shizukuOn
                                  ? 'Shizuku is connected and permitted.'
                                  : 'Shizuku is off: Covey uses standard Android APIs.',
                              parentActive: shizukuOn,
                              items: const [
                                (
                                  'shizuku_feature_direct_link',
                                  'Shizuku direct-link control',
                                  'Start and stop hotspot and Wi-Fi Direct',
                                ),
                                (
                                  'shizuku_feature_wifi_join',
                                  'Shizuku automated Wi-Fi join',
                                  'Join and forget peer networks automatically',
                                ),
                                (
                                  'shizuku_feature_shell_user',
                                  'Shell-user commands',
                                  'shudo in Termux runs a command like adb shell, no rish needed',
                                ),
                              ],
                              automatic: [
                                if (hasAddon(widget.core, 'desktop')) ...const [
                                  (
                                    'Screen sharing without a prompt',
                                    'Sessions start without Android asking each time',
                                  ),
                                  (
                                    'Remote control without Accessibility',
                                    'Viewers tap, swipe and type through Shizuku input',
                                  ),
                                ],
                              ],
                            ),
                    ),
                    const Divider(height: 1),
                    ListTile(
                      contentPadding: const EdgeInsets.symmetric(
                        horizontal: 20,
                        vertical: 6,
                      ),
                      leading: const Icon(Icons.open_in_new),
                      title: const Text('Open Shizuku'),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: saving
                          ? null
                          : () => action(
                              () => widget.core.openConnectionSetup('shizuku'),
                            ),
                    ),
                  ]),
                ],
                if (android)
                  section('Local ADB', Icons.adb, [
                    if (values['self_adb_available'] == false)
                      // It works inside Covey's Termux, which only the owner sets up.
                      ListTile(
                        key: const ValueKey('local-adb-terminal'),
                        contentPadding: const EdgeInsets.symmetric(
                          horizontal: 20,
                          vertical: 6,
                        ),
                        leading: const Icon(Icons.terminal),
                        title: const Text('Set up Terminal first'),
                        subtitle: Text(
                          _settingUpTerminal
                              ? 'Setting up Terminal. This downloads its packages and can take a few minutes'
                              : 'Local ADB and its start after a reboot work inside it',
                        ),
                        trailing: _settingUpTerminal
                            ? const SizedBox.square(
                                dimension: 20,
                                child: CircularProgressIndicator(
                                  strokeWidth: 2,
                                ),
                              )
                            : const Icon(Icons.chevron_right),
                        onTap: _settingUpTerminal ? null : _setUpTerminal,
                      )
                    else ...[
                      toggle(
                        'self_adb_enabled',
                        'Local ADB for flutter run',
                        '${values['self_adb_status'] ?? 'Off'}',
                      ),
                      const Divider(height: 1),
                      ListTile(
                        key: const ValueKey('local-adb-boot'),
                        contentPadding: const EdgeInsets.symmetric(
                          horizontal: 20,
                          vertical: 6,
                        ),
                        leading: Icon(
                          values['self_adb_boot_ready'] == true
                              ? Icons.check_circle_outline
                              : Icons.restart_alt,
                        ),
                        title: const Text('Start after reboot'),
                        subtitle: Text(
                          values['self_adb_boot_ready'] == true
                              ? values['self_adb_enabled'] == true
                                    ? 'Allowed: adb comes back after each reboot (Wireless debugging needs Wi-Fi)'
                                    : 'Allowed: turn on Local ADB above and adb comes back after each reboot'
                              : _adbGrantCopied
                              ? 'Command copied. Run it once from a computer with adb, then reopen Settings'
                              : 'Needs a one-time permission. Shizuku, Root or the first connection grant it; tap to copy the adb command',
                        ),
                        onTap: values['self_adb_boot_ready'] == true
                            ? null
                            : () async {
                                await Clipboard.setData(
                                  const ClipboardData(
                                    text: adbBootGrantCommand,
                                  ),
                                );
                                if (mounted) {
                                  setState(() => _adbGrantCopied = true);
                                }
                              },
                      ),
                      if (values['self_adb_enabled'] == true) ...[
                        const Divider(height: 1),
                        ListTile(
                          key: const ValueKey('local-adb-connect'),
                          contentPadding: const EdgeInsets.symmetric(
                            horizontal: 20,
                            vertical: 6,
                          ),
                          leading: const Icon(Icons.link),
                          title: const Text('Connect now'),
                          subtitle: const Text(
                            'Turns Wireless debugging on and keeps adbd on 127.0.0.1:5555',
                          ),
                          onTap: saving
                              ? null
                              : () => action(() async {
                                  await widget.core.openConnectionSetup(
                                    'local-adb-connect',
                                  );
                                  if (mounted) await load();
                                }),
                        ),
                        if (!'${values['self_adb_status'] ?? ''}'.startsWith(
                          'Ready',
                        ))
                          ListTile(
                            key: const ValueKey('local-adb-pair'),
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: 20,
                              vertical: 6,
                            ),
                            leading: const Icon(Icons.pin_outlined),
                            title: const Text('Pair with a code'),
                            subtitle: const Text(
                              'Once per phone: open Pair device with pairing code and type its code into Covey\'s notification',
                            ),
                            onTap: saving
                                ? null
                                : () => action(
                                    () => widget.core.openConnectionSetup(
                                      'local-adb-pair',
                                    ),
                                  ),
                          ),
                      ],
                    ],
                  ]),
                if (hasAddon(widget.core, 'agents'))
                  section('Sync', Icons.cloud_sync_outlined, [
                    ListTile(
                      key: const ValueKey('settings-server-sync'),
                      contentPadding: const EdgeInsets.symmetric(
                        horizontal: 20,
                        vertical: 6,
                      ),
                      leading: const Icon(Icons.cloud_sync_outlined),
                      title: const Text('Covey server sync'),
                      subtitle: const Text(
                        'Auto-sync Agent Hub docs, MCP servers, encrypted secrets and unmetered Wi-Fi',
                      ),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: () => Navigator.push<void>(
                        context,
                        MaterialPageRoute(
                          builder: (_) => ServerSyncScreen(core: widget.core),
                        ),
                      ),
                    ),
                  ]),
                if (hasAddon(widget.core, 'backup') || android)
                  section('Data', Icons.inventory_2_outlined, [
                    if (hasAddon(widget.core, 'backup'))
                      ListTile(
                        key: const ValueKey('app-data-backup'),
                        leading: const Icon(Icons.backup_outlined),
                        title: const Text('Back up Covey data'),
                        subtitle: const Text(
                          'Identity, pairings, settings and vaults, encrypted',
                        ),
                        onTap: () => backUpAppData(context, widget.core),
                      ),
                    if (hasAddon(widget.core, 'backup'))
                      ListTile(
                        key: const ValueKey('app-data-restore'),
                        leading: const Icon(Icons.settings_backup_restore),
                        title: const Text('Restore Covey data'),
                        subtitle: const Text(
                          'Keeps every pairing after a reinstall',
                        ),
                        onTap: () => restoreAppData(context, widget.core),
                      ),
                    if (Platform.isAndroid && hasAddon(widget.core, 'public'))
                      ListTile(
                        key: const ValueKey('share-app-package'),
                        leading: const Icon(Icons.share_outlined),
                        title: const Text('Share this app'),
                        subtitle: const Text(
                          'Serve the APK over HTTP/FTP for 24 hours',
                        ),
                        onTap: () => shareAppPackage(context, widget.core),
                      ),
                    if (android) ...[
                      SwitchListTile.adaptive(
                        key: const ValueKey('uninstall-protection'),
                        secondary: const Icon(Icons.lock_person_outlined),
                        title: const Text('Protect from uninstall'),
                        subtitle: const Text(
                          'Android refuses to uninstall Covey, and with it Termux, its packages and your code, '
                          'until you turn this off. Covey uses no device-admin powers. '
                          'Shizuku and Root turn it on directly; Standard asks Android.',
                        ),
                        value: permissions['uninstall_protection'] == true,
                        onChanged: saving
                            ? null
                            : (on) => action(() async {
                                final next = await widget.core
                                    .requestAppPermission(
                                      on
                                          ? 'uninstall_protection'
                                          : 'uninstall_protection_off',
                                    );
                                if (mounted) setState(() => permissions = next);
                              }),
                      ),
                      const Divider(height: 1),
                      if (hasAddon(widget.core, 'backup')) ...[
                        if (_backupBusy || _backupNotice != null)
                          _termuxBackupStatus(),
                        ListTile(
                          key: const ValueKey('termux-backup-create'),
                          leading: const Icon(Icons.terminal),
                          title: const Text('Back up Termux Home'),
                          subtitle: const Text(
                            'Includes hidden and .env files; skips caches and builds',
                          ),
                          enabled: !saving && !_backupBusy,
                          onTap: () => termuxBackup(restore: false),
                        ),
                        ListTile(
                          key: const ValueKey('termux-backup-restore'),
                          leading: const Icon(Icons.restore),
                          title: const Text('Restore Termux backup'),
                          enabled: !saving && !_backupBusy,
                          onTap: () => termuxBackup(restore: true),
                        ),
                      ],
                      if (hasAddon(widget.core, 'backup'))
                        ListTile(
                          leading: const Icon(Icons.content_copy),
                          title: const Text('Copy package install command'),
                          enabled: !saving && !_backupBusy,
                          onTap: copyTermuxPackages,
                        ),
                    ],
                  ]),
                section('Service & app', Icons.restart_alt, [
                  ListTile(
                    key: const ValueKey('settings-restart-agent'),
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 20,
                      vertical: 6,
                    ),
                    leading: const Icon(Icons.refresh),
                    title: const Text('Restart covey-agent'),
                    subtitle: Text(
                      android
                          ? 'Restart the background agent without closing the app'
                          : 'Restart the background service (covey-agent)',
                    ),
                    enabled: !saving,
                    onTap: _restartAgent,
                  ),
                  const Divider(height: 1),
                  ListTile(
                    key: const ValueKey('settings-restart-app'),
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 20,
                      vertical: 6,
                    ),
                    leading: const Icon(Icons.restart_alt),
                    title: const Text('Restart Covey'),
                    subtitle: Text(
                      android
                          ? 'Restart the Covey app and background service'
                          : 'Reopen this window without stopping covey-agent',
                    ),
                    enabled: !saving,
                    onTap: _restartApp,
                  ),
                  if (!android && Platform.isLinux) ...[
                    const Divider(height: 1),
                    ListTile(
                      key: const ValueKey('settings-restart-both'),
                      contentPadding: const EdgeInsets.symmetric(
                        horizontal: 20,
                        vertical: 6,
                      ),
                      leading: const Icon(Icons.power_settings_new),
                      title: const Text('Restart Covey & covey-agent'),
                      subtitle: const Text(
                        'Restart the background service and reopen this window',
                      ),
                      enabled: !saving,
                      onTap: _restartBoth,
                    ),
                  ],
                ]),
                section('Help', Icons.help_outline, [
                  ListTile(
                    key: const ValueKey('whats-new'),
                    leading: const Icon(Icons.new_releases_outlined),
                    title: const Text('What’s new'),
                    onTap: () => Navigator.push<void>(
                      context,
                      MaterialPageRoute(
                        builder: (_) => const ChangelogScreen(),
                      ),
                    ),
                  ),
                  ListTile(
                    key: const ValueKey('check-app-update'),
                    leading: const Icon(Icons.system_update_outlined),
                    title: const Text('Check for updates'),
                    subtitle: Text(
                      appVersion == null
                          ? 'GitHub Releases'
                          : 'Covey $appVersion',
                    ),
                    enabled: !saving,
                    onTap: () => action(() async {
                      final message = await AppUpdates.check(
                        context,
                        manual: true,
                        core: widget.core,
                      );
                      if (mounted) setState(() => notice = message);
                    }),
                  ),
                  ListTile(
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 20,
                      vertical: 6,
                    ),
                    leading: const Icon(Icons.menu_book_outlined),
                    title: const Text('Covey Wiki'),
                    subtitle: const Text(
                      'Permissions, battery, Termux and binaries',
                    ),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => Navigator.push(
                      context,
                      MaterialPageRoute<void>(
                        builder: (_) => WikiScreen(core: widget.core),
                      ),
                    ),
                  ),
                ]),
                section('Network', Icons.wifi, [
                  ListTile(
                    title: const Text('Process network'),
                    leading: const Icon(Icons.shield_outlined),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => Navigator.push(
                      context,
                      MaterialPageRoute<void>(
                        builder: (_) => ProcessNetworkScreen(core: widget.core),
                      ),
                    ),
                  ),
                ]),
                section('Diagnostics', Icons.monitor_heart_outlined, [
                  ListTile(
                    key: const ValueKey('covey-feedback'),
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 20,
                      vertical: 6,
                    ),
                    leading: const Icon(Icons.feedback_outlined),
                    title: const Text('Covey feedback'),
                    subtitle: const Text('Note a problem or an idea'),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => Navigator.push(
                      context,
                      MaterialPageRoute<void>(
                        builder: (_) => CoveyFeedbackScreen(
                          core: widget.core,
                          cache: _feedback,
                        ),
                      ),
                    ),
                  ),
                  const Divider(height: 1),
                  toggle(
                    'debug_mode',
                    'Debug & flow tracker',
                    'Record errors, screens and connection flows',
                  ),
                  const Divider(height: 1),
                  if (hasAddon(widget.core, 'developer')) ...[
                    ValueListenableBuilder<bool>(
                      valueListenable: DevServer.active,
                      builder: (context, on, _) => SwitchListTile.adaptive(
                        key: const ValueKey('developer-mode'),
                        contentPadding: const EdgeInsets.symmetric(
                          horizontal: 20,
                          vertical: 6,
                        ),
                        secondary: const Icon(Icons.developer_mode_outlined),
                        title: const Text('Developer mode'),
                        subtitle: const Text(
                          'Lets this device\'s Termux and paired devices with Terminal and commands '
                          'read the app\'s logs and errors, see its screens and tap, type and scroll in it '
                          '(covey dev). Works in release builds. Turn off when you are done.',
                        ),
                        value: on,
                        onChanged: saving
                            ? null
                            : (value) => action(() async {
                                await DevServer.setMode(widget.core.run, value);
                                if (value && !DevServer.active.value) {
                                  throw StateError(
                                    'The developer server did not start; see Debug & flow log.',
                                  );
                                }
                              }),
                      ),
                    ),
                    const Divider(height: 1),
                  ],
                  toggle(
                    'verbose_logging',
                    'Verbose debug logging',
                    'More detail from the Go core and direct links',
                  ),
                  const Divider(height: 1),
                  ListTile(
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 20,
                      vertical: 6,
                    ),
                    leading: const Icon(Icons.bug_report_outlined),
                    title: const Text('Debug & flow log'),
                    subtitle: Text(
                      '${DebugTrace.instance.entries.length} events · ${DebugTrace.instance.errorCount} errors recorded',
                    ),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () async {
                      await Navigator.push(
                        context,
                        MaterialPageRoute<void>(
                          settings: const RouteSettings(name: 'DebugLogScreen'),
                          builder: (_) => const DebugLogScreen(),
                        ),
                      );
                      if (mounted) {
                        setState(() {});
                      }
                    },
                  ),
                  if (android) ...[
                    const Divider(height: 1),
                    ListTile(
                      leading: const Icon(Icons.battery_charging_full_outlined),
                      title: const Text('Battery & CPU diagnostics'),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: () => showDialog<void>(
                        context: context,
                        builder: (_) =>
                            _ResourceDiagnosticsDialog(core: widget.core),
                      ),
                    ),
                  ],
                ]),
                section('Go core libraries', Icons.memory_outlined, [
                  ListTile(
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 20,
                      vertical: 8,
                    ),
                    leading: const Icon(Icons.verified_outlined),
                    title: Text('Go core v$goVersion'),
                    subtitle: Text(
                      [
                        if (goToolchain.isNotEmpty) goToolchain,
                        if ('${goRuntime['arch'] ?? ''}'.isNotEmpty)
                          '${goRuntime['arch']}',
                        goHotCount > 0
                            ? '$goHotCount hot-swapped'
                            : 'All bundled libraries active',
                      ].join(' · '),
                    ),
                  ),
                  // A helper that came with no installed add-on is not a missing part.
                  for (final lib in goLibs.where(
                    (lib) => lib['role'] == 'core' || lib['available'] != false,
                  )) ...[
                    const Divider(height: 1),
                    ListTile(
                      contentPadding: const EdgeInsets.symmetric(
                        horizontal: 20,
                        vertical: 6,
                      ),
                      title: Text(() {
                        final ver = '${lib['version'] ?? 'unknown'}'.trim();
                        final verLabel =
                            ver.isEmpty ||
                                ver.startsWith('v') ||
                                !RegExp(r'^[0-9]').hasMatch(ver)
                            ? ver
                            : 'v$ver';
                        return '${lib['role']} · $verLabel (${lib['source'] ?? 'bundled'})';
                      }()),
                      subtitle: Text(
                        [
                          if ('${lib['xxh64'] ?? ''}'.isNotEmpty)
                            'xxh64:${'${lib['xxh64']}'.substring(0, ('${lib['xxh64']}'.length > 12 ? 12 : '${lib['xxh64']}'.length))}',
                          if ('${lib['size_bytes'] ?? ''}'.isNotEmpty &&
                              (lib['size_bytes'] as num? ?? 0) > 0)
                            '${((lib['size_bytes'] as num) / (1024 * 1024)).toStringAsFixed(1)} MiB',
                          if ('${lib['last_error'] ?? ''}'.isNotEmpty)
                            'Note: ${lib['last_error']}',
                        ].join(' · '),
                      ),
                      trailing:
                          android &&
                              (lib['role'] == 'core' || lib['role'] == 'sync')
                          ? TextButton(
                              onPressed: saving
                                  ? null
                                  : () => action(() async {
                                      final res = await widget.core
                                          .pickGoBinaryFile('${lib['role']}');
                                      await load();
                                      if (res != null && mounted) {
                                        setState(() {
                                          notice = res['activated'] == true
                                              ? 'Replaced ${lib['role']} library cleanly (previous binary removed).'
                                              : res['unchanged'] == true
                                              ? '${lib['role']} already matches the selected binary.'
                                              : '${res['error'] ?? 'Could not activate picked binary'}';
                                        });
                                      }
                                    }),
                              child: const Text('Replace…'),
                            )
                          : null,
                    ),
                  ],
                  if (android) ...[
                    const Divider(height: 1),
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 10, 16, 12),
                      child: Wrap(
                        spacing: 8,
                        runSpacing: 8,
                        children: [
                          FilledButton.tonalIcon(
                            onPressed: saving
                                ? null
                                : () => action(() async {
                                    final res = await widget.core
                                        .syncGoBinariesFromAssets();
                                    await load();
                                    if (mounted) {
                                      final sr =
                                          res['sync_results'] as Map? ??
                                          const {};
                                      final errs = sr.values
                                          .whereType<Map>()
                                          .map((m) => m['error'])
                                          .whereType<String>()
                                          .where((s) => s.isNotEmpty)
                                          .toList();
                                      setState(() {
                                        notice = errs.isNotEmpty ? errs.first : 'Checked Flutter assets and refreshed Go libraries.';
                                      });
                                    }
                                  }),
                            icon: const Icon(Icons.sync),
                            label: const Text('Reload from Flutter assets'),
                          ),
                          if (goHotCount > 0)
                            OutlinedButton.icon(
                              onPressed: saving
                                  ? null
                                  : () => action(() async {
                                      await widget.core.revertGoBinaries();
                                      await load();
                                      if (mounted) {
                                        setState(() {
                                          notice = 'Reverted to APK-bundled Go binaries.';
                                        });
                                      }
                                    }),
                              icon: const Icon(Icons.restore),
                              label: const Text('Revert to bundled'),
                            ),
                        ],
                      ),
                    ),
                  ],
                ]),
                if (android)
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 8),
                    child: Text(
                      'Standard mode works without Root or Shizuku using Android Wi-Fi & Nearby permissions. System partitions and boot settings are never changed.',
                      style: Theme.of(context).textTheme.bodySmall
                          ?.copyWith(color: cs.onSurfaceVariant),
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _ResourceDiagnosticsDialog extends StatefulWidget {
  const _ResourceDiagnosticsDialog({required this.core});

  final CoreBridge core;

  @override
  State<_ResourceDiagnosticsDialog> createState() =>
      _ResourceDiagnosticsDialogState();
}

class _ResourceDiagnosticsDialogState
    extends State<_ResourceDiagnosticsDialog> {
  late Future<Map<String, dynamic>> _sample = _read();

  Future<Map<String, dynamic>> _read() =>
      widget.core.runtimeStatus(includeResources: true);

  String _cpu(Object? value) =>
      value is num ? '${value.toStringAsFixed(1)}%' : 'Unavailable';

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('Battery & CPU diagnostics'),
    content: SizedBox(
      width: 400,
      child: FutureBuilder<Map<String, dynamic>>(
        future: _sample,
        builder: (context, snapshot) {
          if (snapshot.connectionState == ConnectionState.waiting) {
            return const Text('Sampling device usage…');
          }
          final data = snapshot.data?['resources'];
          if (data is! Map || data.isEmpty) {
            return const Text('Device usage data is unavailable.');
          }
          final diagnostics = data['battery_stats'] as Map? ?? const {};
          final current = data['device_current_ma'];
          final charge = diagnostics['estimated_mah'];
          final alarms = diagnostics['wakeup_alarms'];
          final locks = diagnostics['partial_wake_lock_ms'];
          return SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (current is num)
                  ListTile(
                    title: const Text('Battery current'),
                    trailing: Text('${current.toStringAsFixed(0)} mA'),
                  ),
                ListTile(
                  title: const Text('Covey CPU'),
                  trailing: Text(_cpu(data['app_cpu_percent'])),
                ),
                ListTile(
                  title: const Text('Go binaries & shell tools'),
                  trailing: Text(_cpu(data['child_cpu_percent'])),
                ),
                for (final process
                    in (data['processes'] as List? ?? const [])
                        .whereType<Map>())
                  ListTile(
                    title: Text('${process['name']}'),
                    trailing: Text(_cpu(process['cpu_percent'])),
                  ),
                if (diagnostics.isNotEmpty)
                  ListTile(
                    title: const Text('Android battery attribution'),
                    subtitle: Text(
                      [
                        if (charge is num)
                          '${charge.toStringAsFixed(2)} mAh estimated',
                        if (alarms is num) '${alarms.toInt()} wakeup alarms',
                        if (locks is num)
                          '${(locks / 1000).toStringAsFixed(1)} s partial wake lock',
                      ].join(' · '),
                    ),
                  ),
              ],
            ),
          );
        },
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => setState(() => _sample = _read()),
        child: const Text('Refresh'),
      ),
      FilledButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Close'),
      ),
    ],
  );
}

class _PrivilegeFeaturesPage extends StatefulWidget {
  const _PrivilegeFeaturesPage({
    required this.core,
    required this.title,
    required this.subtitle,
    required this.banner,
    required this.parentActive,
    required this.initialValues,
    required this.items,
    this.automatic = const [],
  });

  final CoreBridge core;
  final String title;
  final String subtitle;
  final String banner;
  final bool parentActive;
  final Map<String, dynamic> initialValues;
  final List<(String key, String title, String subtitle)> items;

  /// Features that use this access on their own, with no switch here.
  final List<(String title, String subtitle)> automatic;

  @override
  State<_PrivilegeFeaturesPage> createState() => _PrivilegeFeaturesPageState();
}

class _PrivilegeFeaturesPageState extends State<_PrivilegeFeaturesPage> {
  late Map<String, dynamic> values = Map<String, dynamic>.from(
    widget.initialValues,
  );
  bool saving = false;
  String? error;

  Future<void> _setKey(String key, bool val) async {
    setState(() {
      saving = true;
      error = null;
    });
    try {
      final updated = await widget.core.appSettings(update: {key: val});
      if (mounted) {
        setState(() => values = updated);
      }
    } catch (e) {
      if (mounted) {
        setState(() => error = plainError(e));
      }
    }
    if (mounted) {
      setState(() => saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    return Scaffold(
      appBar: AppBar(title: Text(widget.title)),
      body: ListView(
        padding: const EdgeInsets.all(20),
        children: [
          Container(
            padding: const EdgeInsets.all(14),
            margin: const EdgeInsets.only(bottom: 16),
            decoration: BoxDecoration(
              color: widget.parentActive
                  ? cs.primaryContainer
                  : cs.surfaceContainerHighest,
              borderRadius: BorderRadius.circular(14),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  widget.subtitle,
                  style: const TextStyle(fontWeight: FontWeight.w700),
                ),
                const SizedBox(height: 4),
                Text(widget.banner),
              ],
            ),
          ),
          if (saving) const LinearProgressIndicator(),
          if (error != null)
            Padding(
              padding: const EdgeInsets.only(bottom: 12),
              child: Text(error!, style: TextStyle(color: cs.error)),
            ),
          Card(
            margin: EdgeInsets.zero,
            child: Column(
              children: [
                for (var i = 0; i < widget.items.length; i++) ...[
                  if (i > 0) const Divider(height: 1),
                  SwitchListTile.adaptive(
                    title: Text(widget.items[i].$2),
                    subtitle: Text(widget.items[i].$3),
                    value:
                        widget.parentActive &&
                        values[widget.items[i].$1] == true,
                    onChanged: (!widget.parentActive || saving)
                        ? null
                        : (v) => _setKey(widget.items[i].$1, v),
                  ),
                ],
              ],
            ),
          ),
          if (widget.automatic.isNotEmpty) ...[
            Padding(
              padding: const EdgeInsets.fromLTRB(4, 20, 4, 8),
              child: Text(
                'Used automatically',
                style: Theme.of(context).textTheme.titleSmall,
              ),
            ),
            Card(
              margin: EdgeInsets.zero,
              child: Column(
                children: [
                  for (var i = 0; i < widget.automatic.length; i++) ...[
                    if (i > 0) const Divider(height: 1),
                    ListTile(
                      key: ValueKey('privilege-automatic-$i'),
                      leading: Icon(
                        widget.parentActive
                            ? Icons.check_circle_outline
                            : Icons.radio_button_unchecked,
                      ),
                      title: Text(widget.automatic[i].$1),
                      subtitle: Text(widget.automatic[i].$2),
                    ),
                  ],
                ],
              ),
            ),
          ],
        ],
      ),
    );
  }
}
