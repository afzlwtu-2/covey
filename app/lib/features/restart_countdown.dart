/// Pausable countdown dialog and watcher shown before Covey restarts so the user can save work, adjust the timeout slider, pause, defer, or restart immediately.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/linux_shell.dart';

/// Shows a pausable restart countdown with a timeout slider so the user can save work,
/// pause the timer, defer the restart, or restart right away.
Future<bool> showRestartCountdown(
  BuildContext context, {
  String title = 'Restarting Covey',
  String? detail,
  int initialSeconds = 15,
  int minSeconds = 5,
  int maxSeconds = 120,
  required Future<void> Function() onRestart,
  ValueChanged<bool>? onPausedChanged,
  VoidCallback? onCancelled,
}) async {
  final result = await showDialog<bool>(
    context: context,
    barrierDismissible: false,
    builder: (_) => RestartCountdownDialog(
      title: title,
      detail: detail,
      initialSeconds: initialSeconds,
      minSeconds: minSeconds,
      maxSeconds: maxSeconds,
      onRestart: onRestart,
      onPausedChanged: onPausedChanged,
      onCancelled: onCancelled,
    ),
  );
  return result == true;
}

class RestartCountdownDialog extends StatefulWidget {
  const RestartCountdownDialog({
    super.key,
    required this.title,
    this.detail,
    this.initialSeconds = 15,
    this.minSeconds = 5,
    this.maxSeconds = 120,
    required this.onRestart,
    this.onPausedChanged,
    this.onCancelled,
  });

  final String title;
  final String? detail;
  final int initialSeconds;
  final int minSeconds;
  final int maxSeconds;
  final Future<void> Function() onRestart;
  final ValueChanged<bool>? onPausedChanged;
  final VoidCallback? onCancelled;

  @override
  State<RestartCountdownDialog> createState() => _RestartCountdownDialogState();
}

class _RestartCountdownDialogState extends State<RestartCountdownDialog> {
  late int _total;
  late int _remaining;
  bool _paused = false;
  bool _restarting = false;
  String? _error;
  Timer? _timer;

  @override
  void initState() {
    super.initState();
    _total = widget.initialSeconds.clamp(widget.minSeconds, widget.maxSeconds);
    _remaining = _total;
    _startTimer();
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  void _startTimer() {
    _timer?.cancel();
    _timer = Timer.periodic(const Duration(seconds: 1), (_) {
      if (!mounted || _paused || _restarting) return;
      if (_remaining <= 1) {
        setState(() => _remaining = 0);
        unawaited(_restartNow());
        return;
      }
      setState(() => _remaining -= 1);
    });
  }

  void _togglePause() {
    if (_restarting) return;
    setState(() => _paused = !_paused);
    widget.onPausedChanged?.call(_paused);
  }

  void _setTimeout(double value) {
    if (_restarting) return;
    final next = value.round().clamp(widget.minSeconds, widget.maxSeconds);
    setState(() {
      _remaining = next;
      if (next > _total) _total = next;
    });
  }

  Future<void> _restartNow() async {
    if (_restarting) return;
    _timer?.cancel();
    setState(() {
      _restarting = true;
      _error = null;
    });
    try {
      await widget.onRestart();
      if (mounted) Navigator.of(context).pop(true);
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _restarting = false;
        _paused = true;
        _error = 'Could not restart automatically: $e';
      });
    }
  }

  void _cancel() {
    if (_restarting) return;
    _timer?.cancel();
    widget.onCancelled?.call();
    Navigator.of(context).pop(false);
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final progress = _total <= 0 ? 0.0 : (_remaining / _total).clamp(0.0, 1.0);
    final sliderValue = _remaining
        .clamp(widget.minSeconds, widget.maxSeconds)
        .toDouble();
    final divisions = ((widget.maxSeconds - widget.minSeconds) ~/ 5).clamp(
      1,
      60,
    );
    return PopScope(
      canPop: false,
      child: AlertDialog(
        key: const ValueKey('restart-countdown-dialog'),
        title: Text(widget.title),
        content: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 400),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Text(
                _restarting
                    ? 'Restarting Covey…'
                    : _paused
                    ? 'Restart paused. Save your work, then resume or restart when ready.'
                    : 'Restarting in $_remaining s. Save your work or pause the timer.',
                key: const ValueKey('restart-countdown-status'),
              ),
              if (widget.detail != null && widget.detail!.trim().isNotEmpty) ...[
                const SizedBox(height: 6),
                Text(
                  widget.detail!.trim(),
                  style: TextStyle(fontSize: 13, color: cs.onSurfaceVariant),
                ),
              ],
              const SizedBox(height: 14),
              LinearProgressIndicator(
                key: const ValueKey('restart-countdown-progress'),
                value: _restarting ? null : progress,
                color: _paused ? cs.outline : cs.primary,
              ),
              if (!_restarting) ...[
                const SizedBox(height: 14),
                Row(
                  children: [
                    Text(
                      'Timeout',
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w500,
                        color: cs.onSurfaceVariant,
                      ),
                    ),
                    const Spacer(),
                    Text(
                      '$_remaining s',
                      key: const ValueKey('restart-timeout-label'),
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w600,
                        color: cs.onSurface,
                        fontFeatures: const [FontFeature.tabularFigures()],
                      ),
                    ),
                  ],
                ),
                Slider(
                  key: const ValueKey('restart-timeout-slider'),
                  min: widget.minSeconds.toDouble(),
                  max: widget.maxSeconds.toDouble(),
                  divisions: divisions,
                  value: sliderValue,
                  label: '$_remaining s',
                  onChanged: _setTimeout,
                ),
              ],
              if (_error != null) ...[
                const SizedBox(height: 8),
                Text(_error!, style: TextStyle(fontSize: 13, color: cs.error)),
              ],
            ],
          ),
        ),
        actions: [
          if (!_restarting) ...[
            TextButton(
              key: const ValueKey('restart-later'),
              onPressed: _cancel,
              child: const Text('Later'),
            ),
            OutlinedButton(
              key: const ValueKey('restart-pause'),
              onPressed: _togglePause,
              child: Text(_paused ? 'Resume' : 'Pause'),
            ),
            FilledButton(
              key: const ValueKey('restart-now'),
              onPressed: () => unawaited(_restartNow()),
              child: const Text('Restart now'),
            ),
          ],
        ],
      ),
    );
  }
}

/// Watches `STATE/restart-pending.json` (written by local release/update scripts) and shows
/// [RestartCountdownDialog] before relaunching so an open window is never abruptly closed.
class RestartCountdownWatcher extends StatefulWidget {
  const RestartCountdownWatcher({
    super.key,
    required this.core,
    required this.child,
    this.stateDirOverride,
    this.pollInterval = const Duration(milliseconds: 1500),
    this.onRelaunch,
  });

  final CoreBridge core;
  final Widget child;

  @visibleForTesting
  final String? stateDirOverride;
  @visibleForTesting
  final Duration pollInterval;
  @visibleForTesting
  final Future<void> Function(String? executable)? onRelaunch;

  @override
  State<RestartCountdownWatcher> createState() =>
      _RestartCountdownWatcherState();
}

class _RestartCountdownWatcherState extends State<RestartCountdownWatcher> {
  Timer? _timer;
  bool _showing = false;

  String get _stateDir {
    if (widget.stateDirOverride != null) return widget.stateDirOverride!;
    final core = widget.core;
    return core is LocalCore ? core.stateDir : '';
  }

  File? get _signalFile {
    final dir = _stateDir;
    if (dir.isEmpty) return null;
    return File('$dir/restart-pending.json');
  }

  @override
  void initState() {
    super.initState();
    if (Platform.isLinux || widget.stateDirOverride != null) {
      _timer = Timer.periodic(widget.pollInterval, (_) => _check());
      WidgetsBinding.instance.addPostFrameCallback((_) => _check());
    }
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  void _writeState(File file, Map<String, dynamic> data, String state) {
    try {
      final updated = <String, dynamic>{
        ...data,
        'state': state,
        'pid': pid,
        'updated_ms': DateTime.now().millisecondsSinceEpoch,
      };
      file.writeAsStringSync(jsonEncode(updated));
    } catch (_) {}
  }

  void _check() {
    if (!mounted || _showing) return;
    final file = _signalFile;
    if (file == null || !file.existsSync()) return;
    Map<String, dynamic> data;
    try {
      final raw = jsonDecode(file.readAsStringSync());
      if (raw is! Map) return;
      data = Map<String, dynamic>.from(raw);
    } catch (_) {
      return;
    }
    if ('${data['state'] ?? 'pending'}' != 'pending') return;
    final created = (data['created_ms'] as num?)?.toInt() ?? 0;
    if (created > 0 &&
        DateTime.now().millisecondsSinceEpoch - created > 10 * 60 * 1000) {
      return; // stale marker left over from an earlier run
    }
    _showing = true;
    _writeState(file, data, 'acknowledged');
    final version = '${data['version'] ?? ''}'.trim();
    final reason = '${data['reason'] ?? ''}'.trim();
    final seconds = ((data['seconds'] as num?)?.toInt() ?? 15).clamp(5, 120);
    final executable = '${data['executable'] ?? ''}'.trim();
    unawaited(
      showRestartCountdown(
        context,
        title: version.isNotEmpty ? 'Covey $version is ready' : 'Restarting Covey',
        detail: reason.isNotEmpty
            ? reason
            : 'Covey has an update ready to apply.',
        initialSeconds: seconds,
        onPausedChanged: (paused) =>
            _writeState(file, data, paused ? 'paused' : 'acknowledged'),
        onCancelled: () => _writeState(file, data, 'cancelled'),
        onRestart: () async {
          try {
            if (file.existsSync()) file.deleteSync();
          } catch (_) {}
          final relaunch = widget.onRelaunch;
          if (relaunch != null) {
            await relaunch(executable.isEmpty ? null : executable);
          } else {
            await LinuxShell.relaunch(
              executable: executable.isEmpty ? null : executable,
            );
          }
        },
      ).whenComplete(() {
        _showing = false;
      }),
    );
  }

  @override
  Widget build(BuildContext context) => widget.child;
}
