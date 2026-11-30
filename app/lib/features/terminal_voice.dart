import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';

/// Text from the dictation panel and whether to press Enter after it.
class VoiceTypingResult {
  const VoiceTypingResult(this.text, {required this.run});
  final String text;
  final bool run;
}

/// Speech-to-text panel opened from the Terminal keyboard (Enter ↑ by default).
/// The recognized text is shown for editing; nothing reaches the shell until
/// Insert or Insert & Run is pressed.
class VoiceTypingSheet extends StatefulWidget {
  const VoiceTypingSheet({
    super.key,
    required this.core,
    this.language = '',
    this.preferOffline = true,
    this.autoRun = false,
  });
  final CoreBridge core;
  final String language;
  final bool preferOffline, autoRun;

  static const events = EventChannel('dev.devicebridge/speech');

  static Future<VoiceTypingResult?> show(
    BuildContext context,
    CoreBridge core, {
    String language = '',
    bool preferOffline = true,
    bool autoRun = false,
  }) => showModalBottomSheet<VoiceTypingResult>(
    context: context,
    isScrollControlled: true,
    builder: (_) => Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: VoiceTypingSheet(
        core: core,
        language: language,
        preferOffline: preferOffline,
        autoRun: autoRun,
      ),
    ),
  );

  @override
  State<VoiceTypingSheet> createState() => _VoiceTypingSheetState();
}

enum _Phase { starting, listening, processing, done, failed }

class _VoiceTypingSheetState extends State<VoiceTypingSheet> {
  final text = TextEditingController();
  StreamSubscription<dynamic>? events;
  Timer? watchdog;
  _Phase phase = _Phase.starting;
  double level = 0;
  bool edited = false, onDevice = false;
  String? message;

  @override
  void initState() {
    super.initState();
    if (Platform.isAndroid) {
      events = VoiceTypingSheet.events.receiveBroadcastStream().listen(
        _onEvent,
      );
      unawaited(_listen());
    } else {
      phase = _Phase.failed;
      message = 'Voice typing uses the Android speech service.';
    }
  }

  @override
  void dispose() {
    watchdog?.cancel();
    unawaited(events?.cancel());
    if (Platform.isAndroid &&
        (phase == _Phase.listening || phase == _Phase.starting)) {
      unawaited(LocalCore.channel.invokeMethod('speechStop', {'cancel': true}));
    }
    text.dispose();
    super.dispose();
  }

  Future<void> _listen() async {
    setState(() {
      phase = _Phase.starting;
      message = null;
      level = 0;
    });
    try {
      var caps = Map<String, dynamic>.from(
        await LocalCore.channel.invokeMethod('speechCapabilities') as Map,
      );
      if (caps['microphone'] != true) {
        await widget.core.requestAppPermission('microphone');
        caps = Map<String, dynamic>.from(
          await LocalCore.channel.invokeMethod('speechCapabilities') as Map,
        );
      }
      if (caps['microphone'] != true) {
        return _fail('Allow microphone access to use voice typing.');
      }
      if (caps['available'] != true) {
        return _fail(
          'No speech service is installed. Install or enable a speech recognition app '
          '(for example Google Speech Services) in Android settings.',
        );
      }
      final started = Map<String, dynamic>.from(
        await LocalCore.channel.invokeMethod('speechStart', {
          'language': widget.language,
          'prefer_offline': widget.preferOffline,
        }) as Map,
      );
      if (started['ok'] != true) {
        return _fail('Voice typing could not start (${started['error']}).');
      }
      if (mounted) setState(() => onDevice = started['on_device'] == true);
      // Includes the engine's own on-device fallback (3.5 s).
      _arm(const Duration(seconds: 9), () {
        if (phase == _Phase.starting) {
          unawaited(
            LocalCore.channel.invokeMethod('speechStop', {'cancel': true}),
          );
          _fail(
            'The speech service did not respond. Check that a speech recognition app '
            '(for example Google Speech Services) is installed and enabled.',
          );
        }
      });
    } on PlatformException catch (e) {
      _fail(e.message ?? e.code);
    }
  }

  void _arm(Duration after, VoidCallback action) {
    watchdog?.cancel();
    watchdog = Timer(after, () {
      if (mounted) action();
    });
  }

  /// Ends listening; if the service never answers, keeps what was heard.
  void _done() {
    setState(() => phase = _Phase.processing);
    unawaited(LocalCore.channel.invokeMethod('speechStop', {'cancel': false}));
    _arm(const Duration(seconds: 6), () {
      if (phase != _Phase.processing) return;
      unawaited(LocalCore.channel.invokeMethod('speechStop', {'cancel': true}));
      if (text.text.trim().isNotEmpty) {
        setState(() {
          phase = _Phase.done;
          level = 0;
        });
      } else {
        _fail('No speech was recognized. Try again.');
      }
    });
  }

  void _fail(String why) {
    watchdog?.cancel();
    if (!mounted) return;
    setState(() {
      phase = _Phase.failed;
      message = why;
    });
  }

  void _onEvent(dynamic raw) {
    if (!mounted || raw is! Map) return;
    switch (raw['type']) {
      case 'ready':
      case 'speaking':
        if (phase == _Phase.starting) watchdog?.cancel();
        setState(() {
          phase = _Phase.listening;
          if (raw['on_device'] is bool) onDevice = raw['on_device'] == true;
        });
      case 'fallback':
        setState(() => onDevice = false);
      case 'level':
        final db = (raw['level'] as num?)?.toDouble() ?? 0;
        setState(() => level = ((db + 2) / 12).clamp(0.0, 1.0));
      case 'partial':
        if (!edited) _setText('${raw['text'] ?? ''}');
      case 'processing':
        setState(() => phase = _Phase.processing);
      case 'final':
        watchdog?.cancel();
        final heard = '${raw['text'] ?? ''}';
        if (!edited) _setText(heard);
        setState(() {
          phase = _Phase.done;
          level = 0;
          if (heard.isEmpty && text.text.isEmpty) {
            message = 'Nothing was heard. Tap Listen again.';
          }
        });
      case 'error':
        if (text.text.isNotEmpty) {
          setState(() {
            phase = _Phase.done;
            level = 0;
          });
        } else {
          _fail('${raw['message'] ?? 'Voice typing stopped.'}');
        }
    }
  }

  void _setText(String value) {
    text.value = TextEditingValue(
      text: value,
      selection: TextSelection.collapsed(offset: value.length),
    );
  }

  void _finish(bool run) {
    final value = text.text;
    if (value.trim().isEmpty) return;
    Navigator.pop(context, VoiceTypingResult(value, run: run));
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final listening = phase == _Phase.listening || phase == _Phase.starting;
    final status = switch (phase) {
      _Phase.starting => 'Starting…',
      _Phase.listening => 'Listening${onDevice ? ' · on device' : ''}',
      _Phase.processing => 'Recognizing…',
      _Phase.done => 'Review, then insert',
      _Phase.failed => 'Voice typing unavailable',
    };
    final canInsert = text.text.trim().isNotEmpty && !listening;
    return SafeArea(
      child: Padding(
        key: const ValueKey('voice-typing-sheet'),
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 16),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                AnimatedContainer(
                  duration: const Duration(milliseconds: 120),
                  width: 40 + 16 * level,
                  height: 40 + 16 * level,
                  decoration: BoxDecoration(
                    shape: BoxShape.circle,
                    color: listening
                        ? cs.primary.withValues(alpha: 0.18 + 0.5 * level)
                        : cs.surfaceContainerHighest,
                  ),
                  child: Icon(
                    listening ? Icons.mic : Icons.mic_none,
                    color: listening ? cs.primary : cs.onSurfaceVariant,
                  ),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Text(
                    status,
                    key: const ValueKey('voice-typing-status'),
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                if (listening)
                  TextButton(
                    key: const ValueKey('voice-typing-stop'),
                    onPressed: phase == _Phase.listening ? _done : null,
                    child: const Text('Done'),
                  )
                else
                  TextButton.icon(
                    key: const ValueKey('voice-typing-again'),
                    onPressed: Platform.isAndroid
                        ? () {
                            edited = false;
                            unawaited(_listen());
                          }
                        : null,
                    icon: const Icon(Icons.refresh, size: 18),
                    label: const Text('Listen again'),
                  ),
              ],
            ),
            const SizedBox(height: 12),
            TextField(
              key: const ValueKey('voice-typing-text'),
              controller: text,
              minLines: 2,
              maxLines: 6,
              onChanged: (_) => setState(() => edited = true),
              style: const TextStyle(fontFamily: 'MesloLGS NF'),
              decoration: const InputDecoration(
                hintText: 'Your words appear here',
                border: OutlineInputBorder(),
              ),
            ),
            if (message != null)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Text(message!, style: TextStyle(color: cs.error)),
              ),
            const SizedBox(height: 12),
            Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: [
                TextButton(
                  onPressed: () => Navigator.pop(context),
                  child: const Text('Cancel'),
                ),
                const SizedBox(width: 8),
                if (widget.autoRun) ...[
                  OutlinedButton(
                    key: const ValueKey('voice-typing-insert'),
                    onPressed: canInsert ? () => _finish(false) : null,
                    child: const Text('Insert'),
                  ),
                  const SizedBox(width: 8),
                  FilledButton(
                    key: const ValueKey('voice-typing-run'),
                    onPressed: canInsert ? () => _finish(true) : null,
                    child: const Text('Insert & Run'),
                  ),
                ] else ...[
                  OutlinedButton(
                    key: const ValueKey('voice-typing-run'),
                    onPressed: canInsert ? () => _finish(true) : null,
                    child: const Text('Insert & Run'),
                  ),
                  const SizedBox(width: 8),
                  FilledButton(
                    key: const ValueKey('voice-typing-insert'),
                    onPressed: canInsert ? () => _finish(false) : null,
                    child: const Text('Insert'),
                  ),
                ],
              ],
            ),
          ],
        ),
      ),
    );
  }
}
