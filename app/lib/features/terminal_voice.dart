import 'covey_keyboard.dart';

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart' show EnterSubmitField;
import 'addons.dart';
import 'chat/chat_client.dart';
import 'chat/live_voice.dart' show AndroidEars;
import 'local_terminal.dart' show TerminalKeyboardConfig;
import 'terminal_font.dart';

Future<VoiceTypingResult?> showCoveyVoiceTyping(
  BuildContext context,
  CoreBridge core,
  TerminalKeyboardConfig config, {
  ValueChanged<String>? onLanguage,
}) async {
  if (!hasAddon(core, 'voice')) {
    await openAddons(context, core);
    if (!context.mounted || !hasAddon(core, 'voice')) return null;
  }
  final roman = config.voiceLanguage == TerminalKeyboardConfig.romanUrdu;
  return VoiceTypingSheet.show(
    context,
    core,
    language: roman ? 'ur-PK' : config.voiceLanguage,
    preferOffline: config.voicePreferOffline,
    autoRun: config.voiceAutoRun,
    engine: config.voiceEngine,
    romanUrdu: roman,
    onLanguage: onLanguage ?? (code) => saveVoiceLanguage(core, code),
  );
}

/// Saves the voice typing language picked in the voice box, for every place that
/// dictates (the Covey keyboard's config and the saved terminal keyboard settings).
Future<void> saveVoiceLanguage(CoreBridge core, String code) async {
  final service = CoveyKeyboardService.instance;
  service.configure(service.keyConfig.value.copyWith(voiceLanguage: code));
  await _saveVoiceSetting(core, 'voice_language', code);
}

/// Saves how Roman Urdu is heard ([TerminalKeyboardConfig.voiceRomanEngine]) everywhere.
Future<void> saveVoiceRomanEngine(CoreBridge core, String mode) async {
  final service = CoveyKeyboardService.instance;
  service.configure(service.keyConfig.value.copyWith(voiceRomanEngine: mode));
  await _saveVoiceSetting(core, 'voice_roman_engine', mode);
}

Future<void> _saveVoiceSetting(
  CoreBridge core,
  String key,
  String value,
) async {
  final service = CoveyKeyboardService.instance;
  try {
    final settings = await core.appSettings();
    final raw =
        (settings['terminal_keyboard_config'] ??
                settings['termux_keyboard_config'])
            as String?;
    final map = raw == null || raw.isEmpty
        ? service.keyConfig.value.toJson()
        : Map<String, dynamic>.from(jsonDecode(raw) as Map);
    map[key] = value;
    await core.appSettings(
      update: {'terminal_keyboard_config': jsonEncode(map)},
    );
  } catch (_) {}
}

/// Prompt box for the agent running in the current pane: typed with the Covey keyboard,
/// with Dictate for speech. The draft is reported through [onDraft] so closing the
/// box keeps it for next time.
Future<VoiceTypingResult?> showCoveyPromptBox(
  BuildContext context,
  CoreBridge core,
  TerminalKeyboardConfig config, {
  String draft = '',
  ValueChanged<String>? onDraft,
  ValueChanged<String>? onLanguage,
}) {
  final roman = config.voiceLanguage == TerminalKeyboardConfig.romanUrdu;
  return VoiceTypingSheet.show(
    context,
    core,
    language: roman ? 'ur-PK' : config.voiceLanguage,
    preferOffline: config.voicePreferOffline,
    engine: config.voiceEngine,
    romanUrdu: roman,
    onLanguage: onLanguage ?? (code) => saveVoiceLanguage(core, code),
    prompt: true,
    draft: draft,
    onDraft: onDraft,
  );
}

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
    this.engine = 'system',
    this.romanUrdu = false,
    this.onLanguage,
    this.prompt = false,
    this.draft = '',
    this.onDraft,
  });
  final CoreBridge core;

  /// Called with the voice language code (as in TerminalKeyboardConfig) when the
  /// English / Roman Urdu switch changes it.
  final ValueChanged<String>? onLanguage;

  /// Prompt box mode: starts with the text box focused instead of listening, and
  /// Dictate adds speech to what is already typed.
  final bool prompt;
  final String draft;
  final ValueChanged<String>? onDraft;

  /// Shows Urdu recognition results as Roman Urdu.
  final bool romanUrdu;
  final String language, engine;
  final bool preferOffline, autoRun;

  static const events = EventChannel('dev.covey/speech');

  static Future<VoiceTypingResult?> show(
    BuildContext context,
    CoreBridge core, {
    String language = '',
    bool preferOffline = true,
    bool autoRun = false,
    String engine = 'system',
    bool romanUrdu = false,
    ValueChanged<String>? onLanguage,
    bool prompt = false,
    String draft = '',
    ValueChanged<String>? onDraft,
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
        engine: engine,
        romanUrdu: romanUrdu,
        onLanguage: onLanguage,
        prompt: prompt,
        draft: draft,
        onDraft: onDraft,
      ),
    ),
  );

  @override
  State<VoiceTypingSheet> createState() => _VoiceTypingSheetState();
}

enum _Phase { starting, listening, processing, done, failed, needsModel }

class _VoiceTypingSheetState extends State<VoiceTypingSheet> {
  final text = TextEditingController();
  StreamSubscription<dynamic>? events;
  Timer? watchdog;
  _Phase phase = _Phase.starting;
  double level = 0;
  bool edited = false, onDevice = false;
  String? message;

  /// Text typed before dictation started; speech is added after it.
  String base = '';

  /// The voice language as TerminalKeyboardConfig stores it ('' = device language).
  late String lang = widget.romanUrdu
      ? TerminalKeyboardConfig.romanUrdu
      : widget.language;

  /// What the English side of the switch means: the configured non-Urdu language.
  String get english =>
      widget.romanUrdu || _isUrdu(widget.language) ? '' : widget.language;

  static bool _isUrdu(String code) =>
      code == TerminalKeyboardConfig.romanUrdu || code.startsWith('ur');

  bool get _roman => lang == TerminalKeyboardConfig.romanUrdu;

  /// Roman Urdu is recorded and written down by Gemini on a device with the owner's key
  /// (Android's recognizers have no Urdu on most phones).
  bool get _cloud => _roman && widget.core is LocalCore;

  /// Urdu always uses the Android speech service (Parakeet has no Urdu).
  String get _engine => _isUrdu(lang) ? 'system' : widget.engine;

  /// Switches English ⇄ Roman Urdu, saves it, and listens again in the new language.
  void _setLanguage(String code) {
    if (code == lang) return;
    final wasListening = phase == _Phase.listening || phase == _Phase.starting;
    setState(() => lang = code);
    widget.onLanguage?.call(code);
    if (!Platform.isAndroid) return;
    if (wasListening) {
      unawaited(LocalCore.channel.invokeMethod('speechStop', {'cancel': true}));
    }
    if (wasListening || (!widget.prompt && text.text.trim().isEmpty)) {
      edited = false;
      unawaited(_listen());
    }
  }

  /// The switch is for Android, where voice typing runs.
  bool get _showSwitch => defaultTargetPlatform == TargetPlatform.android;

  Widget _languageSwitch() => Padding(
    padding: const EdgeInsets.only(top: 8),
    child: Wrap(
      spacing: 8,
      children: [
        ChoiceChip(
          key: const ValueKey('voice-lang-english'),
          label: const Text('English'),
          selected: !_isUrdu(lang),
          onSelected: (_) => _setLanguage(english),
        ),
        ChoiceChip(
          key: const ValueKey('voice-lang-roman-urdu'),
          label: const Text('Roman Urdu'),
          selected: _roman,
          onSelected: (_) => _setLanguage(TerminalKeyboardConfig.romanUrdu),
        ),
      ],
    ),
  );

  @override
  void initState() {
    super.initState();
    if (widget.prompt) {
      phase = _Phase.done;
      _setText(widget.draft);
      text.addListener(() => widget.onDraft?.call(text.text));
      if (Platform.isAndroid) {
        events = VoiceTypingSheet.events.receiveBroadcastStream().listen(
          _onEvent,
        );
      }
      return;
    }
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
    final typed = widget.prompt ? text.text : '';
    base = typed.isEmpty || RegExp(r'\s$').hasMatch(typed) ? typed : '$typed ';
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
      if (caps['available'] != true && !_cloud) {
        return _fail(
          'No speech service is installed. Install or enable a speech recognition app '
          '(for example Google Speech Services) in Android settings.',
        );
      }
      final started = Map<String, dynamic>.from(
        await LocalCore.channel.invokeMethod('speechStart', {
          'language': _roman ? 'ur-PK' : lang,
          'prefer_offline': widget.preferOffline,
          'engine': _cloud ? 'cloud' : _engine,
          // Converted to Roman Urdu on the Android side (RomanUrdu.kt, RomanHindi.kt).
          'roman_urdu': _roman,
          'roman_mode':
              CoveyKeyboardService.instance.keyConfig.value.voiceRomanEngine,
        }) as Map,
      );
      if (started['error'] == 'model') {
        if (mounted) setState(() => phase = _Phase.needsModel);
        return;
      }
      if (started['ok'] != true) {
        return _fail(
          started['error'] == 'pack'
              ? romanPackMessage('${started['pack']}')
              : started['error'] == 'audio'
              ? 'The microphone could not be opened.'
              : 'Voice typing could not start (${started['error']}).',
        );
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
    // Writing down a recorded message goes over the network: give it longer.
    _arm(Duration(seconds: _cloud ? 60 : 6), () {
      if (phase != _Phase.processing) return;
      unawaited(LocalCore.channel.invokeMethod('speechStop', {'cancel': true}));
      if (text.text.trim().length > base.trim().length) {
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
      case 'model':
        if (raw['state'] == 'installed' && phase == _Phase.needsModel) {
          unawaited(_listen());
        }
      case 'level':
        final db = (raw['level'] as num?)?.toDouble() ?? 0;
        setState(() => level = ((db + 2) / 12).clamp(0.0, 1.0));
      case 'partial':
        if (!edited) _setText('$base${raw['text'] ?? ''}');
      case 'processing':
        setState(() => phase = _Phase.processing);
      case 'recorded':
        unawaited(_transcribeRecorded(raw));
      case 'final':
        watchdog?.cancel();
        final heard = '${raw['text'] ?? ''}';
        if (!edited) _setText('$base$heard');
        setState(() {
          phase = _Phase.done;
          level = 0;
          if (heard.isEmpty && text.text.trim().isEmpty) {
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

  /// Sends a recorded Roman Urdu message to be written down, then shows the text.
  Future<void> _transcribeRecorded(Map raw) async {
    watchdog?.cancel();
    setState(() => phase = _Phase.processing);
    final core = widget.core;
    if (core is! LocalCore) return _fail('Roman Urdu needs Covey on Android.');
    final client = ChatClient('${core.stateDir}/chat.sock');
    try {
      final event = await AndroidEars.transcribed(
        raw,
        (audio, mime, language) =>
            client.transcribe(null, audio, mime: mime, language: language),
      );
      if (mounted) _onEvent(event);
    } finally {
      client.close();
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
    if (widget.prompt) return _buildPrompt(context);
    final cs = Theme.of(context).colorScheme;
    final listening = phase == _Phase.listening || phase == _Phase.starting;
    final status = switch (phase) {
      _Phase.starting => 'Starting…',
      _Phase.listening => 'Listening${onDevice ? ' · on device' : ''}',
      _Phase.processing => 'Recognizing…',
      _Phase.done => 'Review, then insert',
      _Phase.failed => 'Voice typing unavailable',
      _Phase.needsModel => 'Download the on-device model',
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
            if (_showSwitch) _languageSwitch(),
            if (phase == _Phase.needsModel) ...[
              const SizedBox(height: 8),
              const ParakeetModelTile(),
            ],
            const SizedBox(height: 12),
            EnterSubmitField(
              controller: text,
              onSubmit: () {
                if (canInsert) _finish(widget.autoRun);
              },
              builder: (context, focusNode) => TextField(
                key: const ValueKey('voice-typing-text'),
                controller: text,
                focusNode: focusNode,
                minLines: 2,
                maxLines: 6,
                textInputAction: TextInputAction.newline,
                onChanged: (_) => setState(() => edited = true),
                style: const TextStyle(fontFamily: kTerminalFontFamily),
                decoration: const InputDecoration(
                  hintText: 'Your words appear here',
                  border: OutlineInputBorder(),
                ),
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

  /// Prompt box: a multi-line box focused for typing, Dictate to add speech, and
  /// Send (paste and Enter) or Insert (paste only).
  Widget _buildPrompt(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final listening = phase == _Phase.listening || phase == _Phase.starting;
    final status = switch (phase) {
      _Phase.starting => 'Starting…',
      _Phase.listening => 'Listening${onDevice ? ' · on device' : ''}',
      _Phase.processing => 'Recognizing…',
      _Phase.needsModel => 'Download the on-device model',
      _ => 'Prompt',
    };
    final canSend = text.text.trim().isNotEmpty && !listening;
    return SafeArea(
      child: Padding(
        key: const ValueKey('prompt-box-sheet'),
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 16),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Icon(
                  listening ? Icons.mic : Icons.edit_note,
                  color: listening ? cs.primary : cs.onSurfaceVariant,
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Text(
                    status,
                    key: const ValueKey('prompt-box-status'),
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                if (listening)
                  TextButton(
                    key: const ValueKey('prompt-box-stop'),
                    onPressed: phase == _Phase.listening ? _done : null,
                    child: const Text('Done'),
                  )
                else if (Platform.isAndroid)
                  TextButton.icon(
                    key: const ValueKey('prompt-box-dictate'),
                    onPressed: phase == _Phase.processing
                        ? null
                        : () {
                            edited = false;
                            unawaited(_listen());
                          },
                    icon: const Icon(Icons.mic_none, size: 18),
                    label: const Text('Dictate'),
                  ),
              ],
            ),
            if (_showSwitch) _languageSwitch(),
            if (phase == _Phase.needsModel) ...[
              const SizedBox(height: 8),
              const ParakeetModelTile(),
            ],
            const SizedBox(height: 12),
            EnterSubmitField(
              controller: text,
              onSubmit: () {
                if (canSend) _finish(true);
              },
              builder: (context, focusNode) => TextField(
                key: const ValueKey('prompt-box-text'),
                controller: text,
                focusNode: focusNode,
                autofocus: true,
                minLines: 3,
                maxLines: 10,
                keyboardType: TextInputType.multiline,
                textInputAction: TextInputAction.newline,
                textCapitalization: TextCapitalization.sentences,
                onChanged: (_) => setState(() => edited = true),
                decoration: const InputDecoration(
                  hintText: 'Write to the program in this pane',
                  border: OutlineInputBorder(),
                ),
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
                  child: const Text('Close'),
                ),
                const SizedBox(width: 8),
                OutlinedButton(
                  key: const ValueKey('prompt-box-insert'),
                  onPressed: canSend ? () => _finish(false) : null,
                  child: const Text('Insert'),
                ),
                const SizedBox(width: 8),
                FilledButton.icon(
                  key: const ValueKey('prompt-box-send'),
                  onPressed: canSend ? () => _finish(true) : null,
                  icon: const Icon(Icons.send, size: 18),
                  label: const Text('Send'),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

/// Parakeet model status with Download, Cancel and Delete, fed by the speech
/// event stream ('model' events carry download progress).
class ParakeetModelTile extends StatefulWidget {
  const ParakeetModelTile({super.key});
  @override
  State<ParakeetModelTile> createState() => _ParakeetModelTileState();
}

class _ParakeetModelTileState extends State<ParakeetModelTile> {
  Map<String, dynamic>? status;
  StreamSubscription<dynamic>? events;
  int bytes = 0, total = 0;
  String? error;

  @override
  void initState() {
    super.initState();
    if (Platform.isAndroid) {
      events = VoiceTypingSheet.events.receiveBroadcastStream().listen((raw) {
        if (!mounted || raw is! Map || raw['type'] != 'model') return;
        setState(() {
          switch (raw['state']) {
            case 'downloading':
              bytes = (raw['bytes'] as num?)?.toInt() ?? bytes;
              total = (raw['total'] as num?)?.toInt() ?? total;
              status = {...?status, 'downloading': true};
            case 'installed':
              status = {...?status, 'installed': true, 'downloading': false};
            case 'failed':
              error = '${raw['message'] ?? 'Download failed.'}';
              status = {...?status, 'downloading': false};
          }
        });
      });
      unawaited(_call('status'));
    }
  }

  @override
  void dispose() {
    unawaited(events?.cancel());
    super.dispose();
  }

  Future<void> _call(String action) async {
    try {
      final next = await LocalCore.channel.invokeMapMethod<String, dynamic>(
        'speechModel',
        {'action': action},
      );
      if (mounted && next != null) {
        setState(() {
          status = next;
          if (action == 'download') error = null;
          final partial = (next['partial'] as num?)?.toInt() ?? 0;
          if (partial > 0 && bytes == 0) {
            bytes = partial;
            total = (next['size'] as num?)?.toInt() ?? 0;
          }
        });
      }
    } on PlatformException catch (e) {
      if (mounted) setState(() => error = e.message ?? e.code);
    }
  }

  String _mib(int n) => '${(n / (1024 * 1024)).toStringAsFixed(0)} MiB';

  @override
  Widget build(BuildContext context) {
    if (!Platform.isAndroid) {
      return const ListTile(
        dense: true,
        contentPadding: EdgeInsets.zero,
        title: Text('Parakeet runs on Android only.'),
      );
    }
    final installed = status?['installed'] == true;
    final downloading = status?['downloading'] == true;
    final size = (status?['size'] as num?)?.toInt() ?? 614261072;
    return Column(
      key: const ValueKey('parakeet-model-tile'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        ListTile(
          dense: true,
          contentPadding: EdgeInsets.zero,
          leading: Icon(
            installed
                ? Icons.check_circle
                : Icons.download_for_offline_outlined,
          ),
          title: Text(
            installed
                ? 'Parakeet model installed'
                : downloading
                ? 'Downloading Parakeet… ${_mib(bytes)} / ${_mib(total > 0 ? total : size)}'
                : 'Parakeet model not installed (${_mib(size)})',
          ),
          subtitle: Text(
            error ??
                (installed
                    ? 'Stored privately in the app and verified with XXH64.'
                    : 'Downloaded once from Hugging Face and verified with XXH64. '
                          'Weights by NVIDIA, CC-BY-4.0.'),
          ),
          trailing: installed
              ? TextButton(
                  key: const ValueKey('parakeet-model-delete'),
                  onPressed: () => _call('delete').then((_) => _call('status')),
                  child: const Text('Delete'),
                )
              : downloading
              ? TextButton(
                  onPressed: () => _call('cancel'),
                  child: const Text('Cancel'),
                )
              : FilledButton(
                  key: const ValueKey('parakeet-model-download'),
                  onPressed: () => _call('download'),
                  child: Text(bytes > 0 ? 'Resume' : 'Download'),
                ),
        ),
        if (downloading)
          LinearProgressIndicator(
            value: total > 0 ? (bytes / total).clamp(0.0, 1.0) : null,
          ),
      ],
    );
  }
}

/// Global Settings: the device-keyboard switch for Termux (stored in the
/// shared terminal configuration). Voice typing opens only from the Termux
/// keyboard (swipe up on Enter), as in termux-launcher; Covey installs no
/// system keyboard.
class KeyboardVoiceSettings extends StatefulWidget {
  const KeyboardVoiceSettings({super.key, required this.core});
  final CoreBridge core;
  @override
  State<KeyboardVoiceSettings> createState() => _KeyboardVoiceSettingsState();
}

class _KeyboardVoiceSettingsState extends State<KeyboardVoiceSettings> {
  Map<String, dynamic> terminal = {};

  @override
  void initState() {
    super.initState();
    unawaited(load());
  }

  Future<void> load() async {
    try {
      final settings = await widget.core.appSettings();
      final raw =
          (settings['terminal_keyboard_config'] ??
                  settings['termux_keyboard_config'])
              as String?;
      if (!mounted) return;
      setState(() {
        terminal = raw == null || raw.isEmpty
            ? {}
            : Map<String, dynamic>.from(jsonDecode(raw) as Map);
      });
    } catch (_) {}
  }

  Future<void> setSystemKeyboard(bool value) async {
    final next = {...terminal, 'use_system_keyboard': value};
    setState(() => terminal = next);
    CoveyKeyboardService.instance.useSystemKeyboard = value;
    await widget.core.appSettings(
      update: {'terminal_keyboard_config': jsonEncode(next)},
    );
  }

  @override
  Widget build(BuildContext context) {
    if (!Platform.isAndroid) return const SizedBox.shrink();
    return SwitchListTile(
      key: const ValueKey('settings-use-system-keyboard'),
      secondary: const Icon(Icons.keyboard_outlined),
      title: const Text('Use device keyboard'),
      subtitle: const Text(
        'Off: Covey\'s own keyboard opens in every text box and in Termux',
      ),
      value: terminal['use_system_keyboard'] == true,
      onChanged: setSystemKeyboard,
    );
  }
}

/// Why offline-only Roman Urdu cannot listen, from Android's Hindi pack [status].
String romanPackMessage(String status) => switch (status) {
  'pending' =>
    'Android is still downloading its offline Hindi speech pack. Try again when it finishes, '
        'or set Roman Urdu speech to Automatic.',
  'supported' =>
    'Download Android\'s offline Hindi speech pack in Settings → Voice (Roman Urdu speech), '
        'or set it to Automatic.',
  _ =>
    'This phone\'s speech service has no offline Hindi pack. Set Roman Urdu speech to Automatic '
        'or Online in Settings → Voice.',
};

/// Roman Urdu speech: Android's offline Hindi pack (spoken Hindi and Urdu are the same
/// everyday language; the Devanagari is converted to Roman letters on the phone, so no
/// Hindi script is ever shown) or a recording written down by Gemini or agy. Shows the
/// pack's status and asks Android to download it. With [value]/[onChanged] the caller
/// owns the setting; otherwise it is saved for every place that dictates.
class RomanVoiceSettings extends StatefulWidget {
  const RomanVoiceSettings({
    super.key,
    required this.core,
    this.value,
    this.onChanged,
    this.dense = false,
  });
  final CoreBridge core;
  final String? value;
  final ValueChanged<String>? onChanged;
  final bool dense;

  static const modes = {
    'auto': (
      'Automatic',
      'The offline Hindi pack when it is installed: Roman text appears as you speak, no '
          'internet. Otherwise your message is recorded and written down by Gemini or agy '
          'on a paired device.',
    ),
    'offline': (
      'Offline only',
      'Android\'s Hindi speech pack. Your voice never leaves the phone.',
    ),
    'online': (
      'Online only',
      'Recorded and written down by Gemini or agy. Best for Urdu words such as '
          'zaroorat or mushkil.',
    ),
  };

  @override
  State<RomanVoiceSettings> createState() => _RomanVoiceSettingsState();
}

class _RomanVoiceSettingsState extends State<RomanVoiceSettings> {
  String? pack;
  bool asked = false;

  String get mode =>
      widget.value ??
      CoveyKeyboardService.instance.keyConfig.value.voiceRomanEngine;

  @override
  void initState() {
    super.initState();
    unawaited(check());
  }

  Future<void> check() async {
    if (!Platform.isAndroid) return;
    try {
      final r = Map<String, dynamic>.from(
        await LocalCore.channel.invokeMethod('speechPack', {'action': 'status'})
            as Map,
      );
      if (mounted) setState(() => pack = '${r['status']}');
    } catch (_) {
      if (mounted) setState(() => pack = 'unknown');
    }
  }

  Future<void> download() async {
    setState(() => asked = true);
    try {
      await LocalCore.channel.invokeMethod('speechPack', {
        'action': 'download',
      });
    } catch (_) {}
    await Future<void>.delayed(const Duration(seconds: 4));
    await check();
  }

  String get packNote => switch (pack) {
    null => 'Checking Android\'s offline Hindi pack…',
    'installed' => 'Offline Hindi pack installed.',
    'pending' => 'Android is downloading the offline Hindi pack.',
    'supported' =>
      asked
          ? 'Download requested. Android may wait for Wi-Fi; check its notification.'
          : 'Offline Hindi pack not downloaded.',
    'unsupported' =>
      'No offline Hindi pack on this phone: Roman Urdu is written down online.',
    _ => 'Android did not say whether its offline Hindi pack is installed.',
  };

  Future<void> choose() async {
    final chosen = await showDialog<String>(
      context: context,
      builder: (d) => SimpleDialog(
        title: const Text('Roman Urdu speech'),
        children: [
          for (final e in RomanVoiceSettings.modes.entries)
            SimpleDialogOption(
              key: ValueKey('roman-voice-${e.key}'),
              onPressed: () => Navigator.pop(d, e.key),
              child: ListTile(
                contentPadding: EdgeInsets.zero,
                leading: Icon(
                  e.key == mode
                      ? Icons.radio_button_checked
                      : Icons.radio_button_unchecked,
                ),
                title: Text(e.value.$1),
                subtitle: Text(e.value.$2),
              ),
            ),
        ],
      ),
    );
    if (chosen == null || chosen == mode) return;
    final onChanged = widget.onChanged;
    if (onChanged != null) {
      onChanged(chosen);
    } else {
      await saveVoiceRomanEngine(widget.core, chosen);
    }
    if (mounted) setState(() {});
  }

  @override
  Widget build(BuildContext context) {
    if (!Platform.isAndroid) return const SizedBox.shrink();
    final label = RomanVoiceSettings.modes[mode]?.$1 ?? 'Automatic';
    return ListTile(
      key: const ValueKey('roman-voice-settings'),
      dense: widget.dense,
      contentPadding: widget.dense ? EdgeInsets.zero : null,
      leading: widget.dense ? null : const Icon(Icons.translate),
      title: const Text('Roman Urdu speech'),
      subtitle: Text('$label · always written in Roman letters\n$packNote'),
      isThreeLine: true,
      onTap: choose,
      trailing: pack == 'supported' && !asked
          ? TextButton(
              key: const ValueKey('roman-voice-download'),
              onPressed: download,
              child: const Text('Download'),
            )
          : const Icon(Icons.chevron_right, size: 18),
    );
  }
}
