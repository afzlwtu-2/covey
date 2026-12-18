/// Finishes an app update in the foreground before Covey opens: the state migrations and, on
/// Android, carrying the installed Termux forward to the new APK.
library;

import 'dart:async';
import 'dart:io';

import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';

import '../core/bridge.dart';
import '../core/debug_trace.dart';
import '../core/ui_helpers.dart';

enum _StepState { waiting, running, done, failed }

class _Step {
  _Step(this.id, this.label);
  final String id;
  final String label;
  _StepState state = _StepState.waiting;
  String? detail;
}

/// Shows [child] once nothing from an update is left to run. When something is, it runs it
/// here, on screen, and the app opens only after it finishes (or the user continues past a
/// failure, which is retried at the next launch).
class UpdateGate extends StatefulWidget {
  const UpdateGate({
    super.key,
    required this.core,
    required this.child,
    this.terminalRefreshNeeded,
    this.terminalRefresh,
  });

  /// Android's Termux refresh; null where there is none.
  static UpdateGate platform({
    Key? key,
    required CoreBridge core,
    required Widget child,
  }) {
    if (!Platform.isAndroid) {
      return UpdateGate(key: key, core: core, child: child);
    }
    return UpdateGate(
      key: key,
      core: core,
      terminalRefreshNeeded: () async =>
          await LocalCore.channel.invokeMethod<bool>(
            'updateTerminalRefreshNeeded',
          ) ==
          true,
      terminalRefresh: () =>
          const EventChannel('dev.covey/update')
              .receiveBroadcastStream()
              .map((e) => Map<String, dynamic>.from(e as Map)),
      child: child,
    );
  }

  final CoreBridge core;
  final Widget child;
  final Future<bool> Function()? terminalRefreshNeeded;
  final Stream<Map<String, dynamic>> Function()? terminalRefresh;

  @override
  State<UpdateGate> createState() => _UpdateGateState();
}

class _UpdateGateState extends State<UpdateGate> {
  static const _terminalId = 'terminal';
  bool _open = false;
  bool _running = false;
  String _version = '';
  List<_Step> _steps = const [];

  @override
  void initState() {
    super.initState();
    unawaited(_check());
  }

  Future<void> _check() async {
    final steps = <_Step>[];
    try {
      final core = widget.core;
      if (core is LocalCore) await core.prepare();
      final pending = await core.run(['migrate', '--pending']);
      if (pending is Map && pending['fresh'] == true) {
        // A fresh install has nothing to carry forward: record the steps against the empty
        // state before opening, with nothing to show.
        DebugTrace.logCore('Update', 'migrate: ${await core.run(['migrate'])}');
      } else if (pending is Map) {
        _version = '${pending['version'] ?? ''}';
        for (final raw in (pending['pending'] as List? ?? const [])) {
          final step = Map<String, dynamic>.from(raw as Map);
          steps.add(_Step('${step['id']}', _sentence('${step['info']}')));
        }
      }
    } catch (error) {
      DebugTrace.logError(
        'Update',
        'could not list pending migrations',
        error: '$error',
      );
    }
    try {
      if (await widget.terminalRefreshNeeded?.call() == true) {
        steps.add(
          _Step(
            _terminalId,
            'Carry the terminal (Termux) forward to this version',
          ),
        );
      }
    } catch (error) {
      DebugTrace.logError(
        'Update',
        'could not check the terminal',
        error: '$error',
      );
    }
    if (!mounted) return;
    if (steps.isEmpty) {
      setState(() => _open = true);
      return;
    }
    setState(() => _steps = steps);
    await _run();
  }

  static String _sentence(String text) {
    final t = text.trim();
    if (t.isEmpty) return t;
    return t[0].toUpperCase() + t.substring(1);
  }

  Future<void> _run() async {
    setState(() {
      _running = true;
      for (final step in _steps) {
        if (step.state != _StepState.done) {
          step
            ..state = _StepState.waiting
            ..detail = null;
        }
      }
    });
    final state = _steps.where(
      (s) => s.id != _terminalId && s.state != _StepState.done,
    );
    if (state.isNotEmpty) {
      setState(() {
        for (final step in state) {
          step.state = _StepState.running;
        }
      });
      try {
        final report = await widget.core.run(['migrate']);
        final failed = report is Map
            ? Map<String, dynamic>.from(report['failed'] as Map? ?? const {})
            : const <String, dynamic>{};
        DebugTrace.logCore('Update', 'migrate: $report');
        setState(() {
          for (final step in state) {
            final error = failed[step.id];
            step
              ..state = error == null ? _StepState.done : _StepState.failed
              ..detail = error?.toString();
          }
        });
      } catch (error) {
        setState(() {
          for (final step in state) {
            step
              ..state = _StepState.failed
              ..detail = plainError(error);
          }
        });
      }
    }
    final terminal = _steps.where(
      (s) => s.id == _terminalId && s.state != _StepState.done,
    );
    if (terminal.isNotEmpty && widget.terminalRefresh != null) {
      final step = terminal.first;
      setState(() => step.state = _StepState.running);
      try {
        await for (final event in widget.terminalRefresh!()) {
          if (!mounted) return;
          setState(() {
            if (event['message'] != null) step.detail = '${event['message']}';
            if (event['done'] == true) {
              step
                ..state = _StepState.done
                ..detail = null;
            }
            if (event['error'] != null) {
              step
                ..state = _StepState.failed
                ..detail = '${event['error']}';
            }
          });
        }
      } catch (error) {
        setState(() {
          step
            ..state = _StepState.failed
            ..detail = plainError(error);
        });
      }
      if (step.state == _StepState.running) {
        setState(() => step.state = _StepState.done);
      }
    }
    if (!mounted) return;
    setState(() => _running = false);
    if (_steps.every((s) => s.state == _StepState.done)) {
      await Future<void>.delayed(const Duration(milliseconds: 500));
      if (mounted) setState(() => _open = true);
    }
  }

  @override
  Widget build(BuildContext context) {
    if (_open) return widget.child;
    if (_steps.isEmpty) return const Scaffold(body: SizedBox.shrink());
    final theme = Theme.of(context);
    final failed = _steps.any((s) => s.state == _StepState.failed);
    return PopScope(
      canPop: false,
      child: Scaffold(
        key: const ValueKey('update-gate'),
        body: SafeArea(
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 520),
              child: Card(
                margin: const EdgeInsets.all(16),
                child: ListView(
                  shrinkWrap: true,
                  padding: const EdgeInsets.all(24),
                  children: [
                    Text(
                      'Finishing the update',
                      style: theme.textTheme.headlineSmall,
                    ),
                    const SizedBox(height: 8),
                    Text(
                      failed
                          ? 'Something could not be updated. Retry, or continue and Covey tries again next time it opens.'
                          : 'Covey ${_version.isEmpty ? '' : '$_version '}opens when these are done. Keep it open.',
                      style: theme.textTheme.bodyMedium,
                    ),
                    const SizedBox(height: 16),
                    for (final step in _steps)
                      ListTile(
                        key: ValueKey('update-step-${step.id}'),
                        contentPadding: EdgeInsets.zero,
                        leading: switch (step.state) {
                          _StepState.waiting => const Icon(
                            Icons.radio_button_unchecked,
                          ),
                          _StepState.running => const SizedBox.square(
                            dimension: 24,
                            child: Padding(
                              padding: EdgeInsets.all(2),
                              child: CircularProgressIndicator(
                                strokeWidth: 2.5,
                              ),
                            ),
                          ),
                          _StepState.done => Icon(
                            Icons.check_circle,
                            color: theme.colorScheme.primary,
                          ),
                          _StepState.failed => Icon(
                            Icons.error,
                            color: theme.colorScheme.error,
                          ),
                        },
                        title: Text(step.label),
                        subtitle: step.detail == null
                            ? null
                            : Text(
                                step.detail!,
                                maxLines: 3,
                                overflow: TextOverflow.ellipsis,
                              ),
                      ),
                    if (failed && !_running) ...[
                      const SizedBox(height: 16),
                      Wrap(
                        spacing: 12,
                        children: [
                          FilledButton(
                            key: const ValueKey('update-retry'),
                            onPressed: _run,
                            child: const Text('Retry'),
                          ),
                          OutlinedButton(
                            key: const ValueKey('update-continue'),
                            onPressed: () => setState(() => _open = true),
                            child: const Text('Continue'),
                          ),
                        ],
                      ),
                    ],
                  ],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
