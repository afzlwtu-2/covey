import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import 'bridge.dart';
import 'debug_trace.dart';

/// Linux desktop integration: pages requested by the tray indicator (or
/// `--page=`), the tray itself, self-updates and terminal resource use.
class LinuxShell {
  static const _channel = MethodChannel('dev.covey/linux_shell');
  static final _pages = StreamController<String>.broadcast();
  static bool _listening = false;

  /// Pages: devices, share, agents, settings, device:ID, files:ID, desktop:ID,
  /// terminal:ID, chat:DEVICE|CHAT (DEVICE empty for this one).
  static Stream<String> get pages => _pages.stream;

  /// Starts listening and returns a page requested before the app was ready.
  static Future<String?> ready() async {
    if (!Platform.isLinux) return null;
    if (!_listening) {
      _listening = true;
      _channel.setMethodCallHandler((call) async {
        if (call.method == 'openPage' && call.arguments is String) {
          _pages.add(call.arguments as String);
        }
        return null;
      });
    }
    try {
      return await _channel.invokeMethod<String>('ready');
    } on MissingPluginException {
      return null;
    } on PlatformException {
      return null;
    }
  }

  static String _decorationsFile(LocalCore core) =>
      '${core.stateDir}/window-decorations';

  /// "on", "off", or null when left to the window manager (tiling ones get no title bar).
  static String? windowDecorationsSetting(LocalCore core) {
    try {
      final text = File(_decorationsFile(core)).readAsStringSync().trim();
      return text == 'on' || text == 'off' ? text : null;
    } catch (_) {
      return null;
    }
  }

  /// Whether the window has a title bar right now.
  static Future<bool> windowDecorated() async {
    try {
      return await _channel.invokeMethod<bool>('decorated') ?? true;
    } on MissingPluginException {
      return true;
    } on PlatformException {
      return true;
    }
  }

  /// Shows or hides the title bar now and remembers it for the next start. [value] null goes
  /// back to the automatic choice.
  static Future<void> setWindowDecorations(LocalCore core, bool? value) async {
    final file = File(_decorationsFile(core));
    if (value == null) {
      if (file.existsSync()) file.deleteSync();
    } else {
      file.writeAsStringSync(value ? 'on' : 'off');
    }
    if (value != null) {
      try {
        await _channel.invokeMethod<void>('setDecorated', value);
      } on MissingPluginException {
        // No native window (a test): nothing to change.
      } on PlatformException {
        // The saved choice still applies at the next start.
      }
    }
  }

  static String _opacityFile(LocalCore core) =>
      '${core.stateDir}/window-opacity';

  /// The window's opacity (0.3 to 1): below 1 the wallpaper shows through the background, and
  /// compositors that blur translucent windows (Hyprland, KWin) frost it.
  static final windowOpacity = ValueNotifier<double>(1);

  /// Reads the saved opacity into [windowOpacity].
  static void loadWindowOpacity(LocalCore core) {
    if (!Platform.isLinux) return;
    try {
      final v = double.tryParse(
        File(_opacityFile(core)).readAsStringSync().trim(),
      );
      if (v != null) windowOpacity.value = v.clamp(0.3, 1.0);
    } catch (_) {
      // Not set: opaque.
    }
  }

  /// Whether the window can show what is behind it (it started with a transparent opacity on a
  /// compositing desktop).
  static Future<bool> windowTranslucent() async {
    try {
      return await _channel.invokeMethod<bool>('translucent') ?? false;
    } on MissingPluginException {
      return false;
    } on PlatformException {
      return false;
    }
  }

  /// Changes the window's opacity now and remembers it for the next start.
  static Future<void> setWindowOpacity(LocalCore core, double value) async {
    final v = value.clamp(0.3, 1.0);
    windowOpacity.value = v;
    final file = File(_opacityFile(core));
    try {
      if (v >= 1) {
        if (file.existsSync()) file.deleteSync();
      } else {
        await file.writeAsString(v.toStringAsFixed(2));
      }
    } on FileSystemException catch (error) {
      DebugTrace.logCore('Window', 'could not save the opacity: $error');
    }
  }

  static String get bundleDir => File(Platform.resolvedExecutable).parent.path;

  /// The version Flutter wrote into this bundle.
  static Future<String?> installedVersion() async {
    try {
      // A small file; a synchronous read also works inside widget tests.
      final raw = File('$bundleDir/data/flutter_assets/version.json')
          .readAsStringSync();
      final version = (jsonDecode(raw) as Map)['version'];
      return version is String && version.isNotEmpty ? version : null;
    } catch (_) {
      return null;
    }
  }

  static Future<Map<String, dynamic>> trayStatus(CoreBridge core) async =>
      Map<String, dynamic>.from(await core.run(['tray', 'status']) as Map);

  /// Starts the indicator unless it already runs (the CLI exits at once).
  static Future<void> startTray(LocalCore core) async {
    try {
      await Process.start(core.binaryPath, [
        '--state',
        core.stateDir,
        'tray',
        '--app',
        Platform.resolvedExecutable,
      ], mode: ProcessStartMode.detached);
    } catch (error) {
      DebugTrace.logCore('Tray', 'could not start: $error');
    }
  }

  /// Shows or hides the indicator now and at login.
  static Future<void> setTray(LocalCore core, bool enabled) async {
    await core.run([
      'tray',
      'autostart',
      enabled ? 'on' : 'off',
      '--app',
      Platform.resolvedExecutable,
    ]);
    if (enabled) {
      await startTray(core);
    } else {
      await core.run(['tray', 'quit']);
    }
  }

  /// On launch: keeps the Covey launcher, icon, tray login entry and agent
  /// service current, and moves installs from before the Covey rename
  /// (covey.desktop, covey-agent.service). Development builds
  /// leave the desktop alone.
  static Future<void> integrate(LocalCore core) async {
    if (!Platform.isLinux || !kReleaseMode) return;
    try {
      final result = await core.run([
        'linux-integrate',
        '--app',
        Platform.resolvedExecutable,
      ]);
      DebugTrace.logCore('Desktop', 'integration: $result');
    } catch (error) {
      DebugTrace.logCore('Desktop', 'integration failed: $error');
    }
  }

  /// On launch: starts the agent service if it is installed but stopped. Update migrations ran
  /// on screen before this window opened (UpdateGate); the service, which is what serves other
  /// devices, also migrates on its own start when no app was opened (a headless install).
  static Future<void> ensureDaemon(LocalCore core) async {
    if (!Platform.isLinux) return;
    try {
      final service = await core.run(['agent-service', 'ensure']);
      DebugTrace.logCore('Daemon', 'agent service: $service');
    } catch (error) {
      DebugTrace.logCore('Daemon', 'could not check the agent service: $error');
    }
  }

  /// On launch: keep the indicator running when the user has it on.
  static Future<void> ensureTray(LocalCore core) async {
    if (!Platform.isLinux) return;
    try {
      final settings = await core.appSettings();
      if (settings['linux_tray'] == false) return;
      final status = await trayStatus(core);
      if (status['autostart'] != true) {
        await core.run([
          'tray',
          'autostart',
          'on',
          '--app',
          Platform.resolvedExecutable,
        ]);
      }
      if (status['running'] != true) await startTray(core);
    } catch (error) {
      DebugTrace.logCore('Tray', 'not started: $error');
    }
  }

  static Future<Map<String, dynamic>> checkUpdate(CoreBridge core) async =>
      Map<String, dynamic>.from(
        await core.run(['app-update', 'check', '--dir', bundleDir]) as Map,
      );

  /// Installs [version] over this bundle (and the agent service binaries) without restarting yet.
  static Future<void> installUpdate(CoreBridge core, String version) async {
    await core.run([
      'app-update',
      'install',
      '--dir',
      bundleDir,
      '--version',
      version,
      '--agent',
    ]);
  }

  /// Installs [version] over this bundle (and the agent service binaries),
  /// then starts the new bundle once this process has exited.
  static Future<void> installUpdateAndRestart(
    CoreBridge core,
    String version,
  ) async {
    await installUpdate(core, version);
    await relaunch();
  }

  static Future<void> relaunch({String? executable}) async {
    final target = (executable != null && executable.trim().isNotEmpty)
        ? executable.trim()
        : Platform.resolvedExecutable;
    await Process.start('sh', [
      '-c',
      'while kill -0 "\$1" 2>/dev/null; do sleep 0.2; done; exec "\$2"',
      'covey-relaunch',
      '$pid',
      target,
    ], mode: ProcessStartMode.detached);
    exit(0);
  }
}

/// CPU and memory use of this computer for the terminal status line, read
/// from /proc like `top`.
class LinuxResourceSampler {
  List<int>? _last;

  Future<Map<String, dynamic>> sample() async {
    final out = <String, dynamic>{
      'rooted': false,
      'shizuku': false,
      'cpu_available': false,
      'ram_available': false,
      'gpu_available': false,
    };
    try {
      final line = (await File(
        '/proc/stat',
      ).readAsLines()).firstWhere((l) => l.startsWith('cpu '));
      final fields = line.split(RegExp(r'\s+')).skip(1).map(int.parse).toList();
      final idle = fields[3] + (fields.length > 4 ? fields[4] : 0);
      final total = fields.fold<int>(0, (a, b) => a + b);
      final last = _last;
      _last = [idle, total];
      if (last != null && total > last[1]) {
        final busy = 1 - (idle - last[0]) / (total - last[1]);
        out['cpu_available'] = true;
        out['cpu_percent'] = (busy * 100).round().clamp(0, 100);
        out['cpu_source'] = '/proc/stat';
      }
    } catch (_) {}
    try {
      final info = <String, int>{};
      for (final l in await File('/proc/meminfo').readAsLines()) {
        final m = RegExp(r'^(\w+):\s+(\d+)').firstMatch(l);
        if (m != null) info[m[1]!] = int.parse(m[2]!);
      }
      final total = info['MemTotal'] ?? 0;
      final available = info['MemAvailable'] ?? 0;
      if (total > 0) {
        final used = total - available;
        out['ram_available'] = true;
        out['ram_percent'] = (used * 100 / total).round();
        out['ram_used_gb'] = used / (1024 * 1024);
        out['ram_total_gb'] = total / (1024 * 1024);
      }
    } catch (_) {}
    return out;
  }
}
