/// Live mode for agent chats: hands-free talk like a voice assistant. Covey listens, sends what was said, shows the agent's work on screen, reads its progress, questions and summary aloud, then listens again (English or Roman Urdu).
library;

import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart';
import '../covey_keyboard.dart';
import '../local_terminal.dart' show TerminalKeyboardConfig;
import '../read_aloud.dart';
import '../terminal_voice.dart';
import 'agents_style.dart';
import 'chat_client.dart';
import '../../core/ui_helpers.dart';

/// The speech recognizer Live mode listens with (Android's, through SpeechTyping.kt).
/// Tests replace it.
abstract class LiveEars {
  Stream<dynamic> get events;

  /// Starts one utterance: {ok: true} or {ok: false, error: microphone|unavailable|model|…}.
  Future<Map<String, dynamic>> start(
    String language, {
    required bool romanUrdu,
  });
  Future<void> stop({bool cancel = true});
}

/// Live mode needs Android's speech recognizer.
bool get liveVoiceSupported =>
    debugLiveEars != null || (!kIsWeb && Platform.isAndroid);

/// Tests listen with a fake recognizer (and see Live mode off Android).
@visibleForTesting
LiveEars Function()? debugLiveEars;

/// The recognizer Live mode uses here.
LiveEars liveEarsFor(CoreBridge? core, {Transcriber? transcribe}) =>
    debugLiveEars?.call() ?? AndroidEars(core, transcribe: transcribe);

/// Turns a recorded message into text: (audio, MIME type, language) → text.
typedef Transcriber = Future<String> Function(
  Uint8List audio,
  String mime,
  String language,
);

/// Android's recognizer for English. Roman Urdu is recorded (CloudDictation.kt) and turned
/// into text by [transcribe] (Gemini on the device with the owner's key): most phones'
/// recognizers have no Urdu, and write Urdu script when they do.
class AndroidEars implements LiveEars {
  AndroidEars(this.core, {this.transcribe});

  /// Asks for the microphone (null: through the channel directly).
  final CoreBridge? core;
  final Transcriber? transcribe;

  @override
  Stream<dynamic> get events {
    final raw = VoiceTypingSheet.events.receiveBroadcastStream();
    final t = transcribe;
    if (t == null) return raw;
    return raw.asyncExpand(
      (e) => e is Map && e['type'] == 'recorded'
          ? Stream.fromFuture(transcribed(e, t))
          : Stream.value(e),
    );
  }

  /// The recorded message as a final result, or an error event.
  static Future<Map<String, dynamic>> transcribed(Map e, Transcriber t) async {
    final file = File('${e['path']}');
    try {
      final text = await t(
        await file.readAsBytes(),
        '${e['mime'] ?? 'audio/aac'}',
        'roman',
      );
      return {'type': 'final', 'text': text.trim()};
    } catch (err) {
      return {
        'type': 'error',
        'code': -2,
        'message': err is ChatError
            ? err.message
            : 'Transcription failed: ${plainError(err)}',
      };
    } finally {
      unawaited(file.delete().then((_) {}, onError: (Object _) {}));
    }
  }

  @override
  Future<Map<String, dynamic>> start(
    String language, {
    required bool romanUrdu,
  }) async {
    try {
      var caps = Map<String, dynamic>.from(
        await LocalCore.channel.invokeMethod('speechCapabilities') as Map,
      );
      if (caps['microphone'] != true) {
        final c = core;
        if (c != null) {
          await c.requestAppPermission('microphone');
        } else {
          await LocalCore.channel.invokeMethod('requestAppPermission', {
            'id': 'microphone',
          });
        }
        caps = Map<String, dynamic>.from(
          await LocalCore.channel.invokeMethod('speechCapabilities') as Map,
        );
      }
      if (caps['microphone'] != true) {
        return {'ok': false, 'error': 'microphone'};
      }
      if (romanUrdu && transcribe != null) {
        return Map<String, dynamic>.from(
          await LocalCore.channel.invokeMethod('speechStart', {
            'language': 'ur-PK',
            'engine': 'cloud',
            'roman_urdu': true,
            // Android's offline Hindi pack when installed, else recorded (CloudDictation.kt).
            'roman_mode':
                CoveyKeyboardService.instance.keyConfig.value.voiceRomanEngine,
          }) as Map,
        );
      }
      if (caps['available'] != true) {
        return {'ok': false, 'error': 'unavailable'};
      }
      final keys = CoveyKeyboardService.instance.keyConfig.value;
      final urdu = romanUrdu || language.startsWith('ur');
      return Map<String, dynamic>.from(
        await LocalCore.channel.invokeMethod('speechStart', {
          'language': romanUrdu ? 'ur-PK' : language,
          'prefer_offline': keys.voicePreferOffline,
          // Urdu always uses the Android speech service (Parakeet has no Urdu).
          'engine': urdu ? 'system' : keys.voiceEngine,
          'roman_urdu': romanUrdu,
        }) as Map,
      );
    } on PlatformException catch (e) {
      return {'ok': false, 'error': e.message ?? e.code};
    }
  }

  @override
  Future<void> stop({bool cancel = true}) async {
    try {
      await LocalCore.channel.invokeMethod('speechStop', {'cancel': cancel});
    } catch (_) {}
  }
}

enum LivePhase { listening, sending, working, speaking, asking, paused, failed }

/// One Live conversation with a chat: listen → send → the agent works (shown on screen,
/// read aloud by [ChatReader]) → its summary is read → listen again. The microphone is off
/// while Covey talks (no echo) and while the agent works (tap Talk to add a message).
class LiveVoice extends ChangeNotifier {
  LiveVoice({
    required this.thread,
    required this.send,
    required this.answer,
    required this.ears,
    this.language = '',
    this.onLanguage,
    this.tick = const Duration(milliseconds: 400),
    this.startGrace = const Duration(seconds: 12),
  });

  final ChatThread thread;
  final LiveEars ears;

  /// Sends a message to the agent; false when it was not sent.
  final Future<bool> Function(String text) send;

  /// Answers the agent's open question.
  final Future<void> Function(Map<String, dynamic> answer) answer;
  final Duration tick;

  /// Saves a language switched here (the voice typing setting everywhere).
  final ValueChanged<String>? onLanguage;

  /// How long a sent message may take to start the agent's turn.
  final Duration startGrace;

  /// The voice typing language as the keyboard config stores it ('' = device language,
  /// [TerminalKeyboardConfig.romanUrdu] = Roman Urdu).
  String language;

  LivePhase phase = LivePhase.paused;
  bool active = false;

  /// What was heard so far (shown big while listening) and the last message sent.
  String heard = '', sent = '';
  double level = 0;

  /// A Roman Urdu message is being turned into text.
  bool transcribing = false;
  String? message;

  late final reader = ChatReader(thread);
  StreamSubscription<dynamic>? _events;
  Timer? _timer;
  bool _starting = false, _stepping = false, _sawWorking = false;
  DateTime? _sentAt;
  int _idle = 0, _quiet = 0, _itemsAtSend = 0;

  /// The agent answered what was sent (a turn too quick for a tick to see it working).
  bool get _replied {
    final items = thread.items;
    for (var i = _itemsAtSend; i < items.length; i++) {
      if (items[i]['kind'] == 'text') return true;
    }
    return false;
  }

  /// After this many silent listens in a row the microphone pauses (battery, privacy).
  static const maxQuiet = 3;

  bool get _roman => language == TerminalKeyboardConfig.romanUrdu;

  Future<void> begin() async {
    if (active) return;
    active = true;
    message = null;
    reader.start();
    _events = ears.events.listen(_onEvent);
    _timer = Timer.periodic(tick, (_) => unawaited(_step()));
    unawaited(_screenOn(true));
    if (thread.working) {
      _sawWorking = true;
      _set(LivePhase.working);
    } else {
      await _listen();
    }
  }

  Future<void> end() async {
    if (!active) return;
    final listening = phase == LivePhase.listening;
    _stopAll();
    phase = LivePhase.paused;
    notifyListeners();
    if (listening) await ears.stop();
    await ReadAloud.instance.stop();
  }

  /// Ends at once without telling listeners (they are going away).
  void _stopAll() {
    active = false;
    _timer?.cancel();
    unawaited(_events?.cancel());
    _events = null;
    reader.stop();
    unawaited(_screenOn(false));
  }

  @override
  void dispose() {
    if (active) {
      final listening = phase == LivePhase.listening;
      _stopAll();
      if (listening) unawaited(ears.stop());
      unawaited(ReadAloud.instance.stop());
    }
    super.dispose();
  }

  /// Stops the microphone until [talk].
  Future<void> pause() async {
    if (phase == LivePhase.listening) await ears.stop();
    message = null;
    _set(LivePhase.paused);
  }

  /// Listens now: interrupts Covey's speech, resumes after a pause, or adds a message while
  /// the agent works.
  Future<void> talk() async {
    await ReadAloud.instance.stop();
    _quiet = 0;
    await _listen();
  }

  /// Switches English ⇄ Roman Urdu and listens again in it.
  Future<void> setLanguage(String code) async {
    if (code == language) return;
    language = code;
    onLanguage?.call(code);
    notifyListeners();
    if (phase == LivePhase.listening) {
      await ears.stop();
      await _listen();
    }
  }

  void _set(LivePhase next) {
    if (phase == next) return;
    phase = next;
    notifyListeners();
  }

  /// Decides what comes next while the microphone is off.
  Future<void> _step() async {
    if (!active || _stepping || _starting) return;
    if (phase == LivePhase.listening ||
        phase == LivePhase.sending ||
        phase == LivePhase.paused ||
        phase == LivePhase.failed) {
      return;
    }
    _stepping = true;
    try {
      if (thread.working) _sawWorking = true;
      if (await ReadAloud.instance.busy()) {
        _idle = 0;
        if (!thread.working || phase == LivePhase.speaking) {
          _set(LivePhase.speaking);
        }
        return;
      }
      final req = thread.openRequest;
      if (req != null) {
        final r = Map<String, dynamic>.from(req['request'] as Map);
        if (canAnswerByVoice(r)) {
          await _listen();
        } else {
          // Permissions and multi-part questions are answered on screen.
          _set(LivePhase.asking);
        }
        return;
      }
      final starting =
          _sentAt != null &&
          !_sawWorking &&
          !_replied &&
          DateTime.now().difference(_sentAt!) < startGrace;
      if (thread.working || starting) {
        _idle = 0;
        _set(LivePhase.working);
        return;
      }
      // Two quiet ticks in a row: the summary has been queued and read.
      if (++_idle >= 2) await _listen();
    } finally {
      _stepping = false;
    }
  }

  Future<void> _listen() async {
    if (!active) return;
    _starting = true;
    _idle = 0;
    heard = '';
    level = 0;
    message = null;
    _set(LivePhase.listening);
    notifyListeners();
    final r = await ears.start(language, romanUrdu: _roman);
    _starting = false;
    if (!active) return;
    if (r['ok'] != true) {
      message = switch ('${r['error']}') {
        'microphone' => 'Allow microphone access to use Live mode.',
        'unavailable' =>
          'No speech service is installed. Install or enable a speech recognition app '
              '(for example Google Speech Services).',
        'model' => 'Download the voice typing model in the Terminal keyboard settings first.',
        'audio' => 'The microphone could not be opened.',
        'pack' => romanPackMessage('${r['pack']}'),
        final e => 'Listening could not start ($e).',
      };
      _set(LivePhase.failed);
    }
  }

  void _onEvent(dynamic raw) {
    if (!active || raw is! Map || phase != LivePhase.listening) return;
    if (raw['type'] == 'final' || raw['type'] == 'error') transcribing = false;
    switch (raw['type']) {
      case 'processing':
        transcribing = true;
        level = 0;
        notifyListeners();
      case 'level':
        final db = (raw['level'] as num?)?.toDouble() ?? 0;
        level = ((db + 2) / 12).clamp(0.0, 1.0);
        notifyListeners();
      case 'partial':
        heard = '${raw['text'] ?? ''}';
        notifyListeners();
      case 'final':
        final text = '${raw['text'] ?? ''}'.trim();
        unawaited(text.isEmpty ? _silence() : _deliver(text));
      case 'error':
        final code = (raw['code'] as num?)?.toInt() ?? 0;
        if (heard.trim().isNotEmpty) {
          unawaited(_deliver(heard.trim()));
        } else if (code == 6 || code == 7 || code == 5 || code == 8) {
          // Speech timeout, no match, a client restart or a busy service: listen again.
          unawaited(_silence());
        } else {
          message = '${raw['message'] ?? 'Listening stopped.'}';
          _set(LivePhase.failed);
        }
    }
  }

  Future<void> _silence() async {
    level = 0;
    if (++_quiet >= maxQuiet) {
      message = 'Paused: nothing was heard. Tap Talk to speak.';
      _set(LivePhase.paused);
      return;
    }
    await Future<void>.delayed(const Duration(milliseconds: 250));
    if (active && phase == LivePhase.listening) await _listen();
  }

  Future<void> _deliver(String text) async {
    _quiet = 0;
    level = 0;
    heard = text;
    final req = thread.openRequest;
    if (req != null) {
      final r = Map<String, dynamic>.from(req['request'] as Map);
      final reply = voiceAnswer('${req['id']}', r, text);
      if (reply != null) {
        _set(LivePhase.sending);
        sent = text;
        _itemsAtSend = thread.items.length;
        await answer(reply);
        _sentAt = DateTime.now();
        _sawWorking = false;
        _set(LivePhase.working);
        return;
      }
      if (!canAnswerByVoice(r)) {
        _set(LivePhase.asking);
        return;
      }
      // Not one of the choices: say them again and listen.
      await ReadAloud.instance.speak(
        'Please say one of the choices. ${ChatReader.question(r)}',
        flush: true,
      );
      _set(LivePhase.speaking);
      return;
    }
    _set(LivePhase.sending);
    _itemsAtSend = thread.items.length;
    final ok = await send(text);
    if (!active) return;
    if (!ok) {
      message = 'The message was not sent. Tap Talk to try again.';
      _set(LivePhase.failed);
      return;
    }
    sent = text;
    heard = '';
    _sentAt = DateTime.now();
    _sawWorking = thread.working;
    _set(LivePhase.working);
  }

  Future<void> _screenOn(bool on) async {
    if (kIsWeb || !Platform.isAndroid) return;
    try {
      await LocalCore.channel.invokeMethod('liveScreenOn', {'on': on});
    } catch (_) {}
  }

  /// Questions Live mode can take by voice: one question with a single answer (a choice, or
  /// free text). Permission requests are always approved on screen.
  static bool canAnswerByVoice(Map r) {
    if (r['kind'] == 'permission') return false;
    final qs = (r['questions'] as List?) ?? const [];
    return qs.length == 1 &&
        qs.first is Map &&
        (qs.first as Map)['multi'] != true;
  }

  static const _ordinals = [
    ['first', 'one', '1', 'pehla', 'pehli', 'pehle', 'pahla', 'pahli'],
    [
      'second',
      'two',
      '2',
      'doosra',
      'dusra',
      'doosri',
      'dusri',
      'doosre',
      'dusre',
    ],
    ['third', 'three', '3', 'teesra', 'tisra', 'teesri', 'teesre'],
    ['fourth', 'four', '4', 'chautha', 'chotha', 'chauthi', 'chothi'],
  ];

  /// The answer [text] gives to the question [r] (item [id]), or null when it does not.
  static Map<String, dynamic>? voiceAnswer(String id, Map r, String text) {
    if (!canAnswerByVoice(r)) return null;
    final q = (r['questions'] as List).first as Map;
    final qid = '${q['id']}';
    final labels = [
      for (final o in (q['options'] as List?) ?? const [])
        if (o is Map && '${o['label'] ?? ''}'.trim().isNotEmpty)
          '${o['label']}'.trim(),
    ];
    String norm(String s) => s
        .toLowerCase()
        .replaceAll(RegExp(r'[^a-z0-9؀-ۿ ]'), ' ')
        .replaceAll(RegExp(r'\s+'), ' ')
        .trim();
    final said = norm(text);
    final words = said.split(' ').toSet();
    Map<String, dynamic> pick(String label) => {
      'request': id,
      'answers': {
        qid: [label],
      },
    };
    for (final l in labels) {
      if (norm(l) == said) return pick(l);
    }
    // The longest label said within the sentence ("yes, use the cache" → "Use the cache").
    final within = [
      for (final l in labels)
        if (norm(l).length >= 2 && ' $said '.contains(' ${norm(l)} ')) l,
    ]..sort((a, b) => b.length.compareTo(a.length));
    if (within.isNotEmpty) return pick(within.first);
    for (var i = 0; i < labels.length && i < _ordinals.length; i++) {
      if (_ordinals[i].any(words.contains)) return pick(labels[i]);
    }
    if (q['other'] == true || labels.isEmpty) return pick(text.trim());
    return null;
  }
}

/// The Live panel that takes the message box's place: what is heard, the state of the turn,
/// English ⇄ Roman Urdu, Talk (interrupt), Pause and End. The chat above keeps showing the
/// agent's text, commands and steps.
class LivePanel extends StatelessWidget {
  const LivePanel({
    super.key,
    required this.live,
    required this.onEnd,
    this.onStopAgent,
  });

  final LiveVoice live;
  final VoidCallback onEnd;

  /// Stops the agent's turn (shown while it works).
  final VoidCallback? onStopAgent;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return ListenableBuilder(
      listenable: live,
      builder: (context, _) {
        final phase = live.phase;
        final listening = phase == LivePhase.listening;
        final status = switch (phase) {
          LivePhase.listening when live.transcribing => 'Writing it down…',
          LivePhase.listening => 'Listening…',
          LivePhase.sending => 'Sending…',
          LivePhase.working => 'The agent is working',
          LivePhase.speaking => 'Speaking · tap Talk to interrupt',
          LivePhase.asking => 'The agent asks: answer above',
          LivePhase.paused => 'Paused',
          LivePhase.failed => 'Stopped',
        };
        final color = switch (phase) {
          LivePhase.listening => p.primary,
          LivePhase.failed => p.danger,
          LivePhase.asking => p.warning,
          _ => p.muted,
        };
        final shown = listening
            ? (live.heard.isEmpty
                  ? (live.transcribing ? '' : 'Say something…')
                  : live.heard)
            : (live.message ?? (live.sent.isEmpty ? '' : '“${live.sent}”'));
        final roman = live.language == TerminalKeyboardConfig.romanUrdu;
        final english = roman ? _englishFallback : live.language;
        return Container(
          key: const ValueKey('chat-live-panel'),
          margin: const EdgeInsets.fromLTRB(10, 4, 10, 8),
          padding: const EdgeInsets.fromLTRB(14, 10, 8, 8),
          decoration: BoxDecoration(
            color: p.card,
            borderRadius: BorderRadius.circular(22),
            border: Border.all(
              width: 1.5,
              color: listening ? p.primary.withValues(alpha: 0.8) : p.border,
            ),
          ),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  _Pulse(on: listening, level: live.level, color: color),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      status,
                      key: const ValueKey('chat-live-status'),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w600,
                        color: color,
                      ),
                    ),
                  ),
                  if (!kIsWeb && Platform.isAndroid ||
                      debugLiveLanguageSwitch) ...[
                    _langChip(
                      p,
                      key: 'chat-live-english',
                      label: 'EN',
                      tooltip: 'English',
                      selected: !roman && !live.language.startsWith('ur'),
                      onTap: () => unawaited(live.setLanguage(english)),
                    ),
                    const SizedBox(width: 4),
                    _langChip(
                      p,
                      key: 'chat-live-roman',
                      label: 'Roman Urdu',
                      tooltip: 'Roman Urdu',
                      selected: roman,
                      onTap: () => unawaited(
                        live.setLanguage(TerminalKeyboardConfig.romanUrdu),
                      ),
                    ),
                  ],
                ],
              ),
              if (shown.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 6, right: 6),
                  child: Text(
                    shown,
                    key: const ValueKey('chat-live-heard'),
                    maxLines: 4,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: listening ? 17 : 14,
                      height: 1.3,
                      color: listening && live.heard.isEmpty
                          ? p.muted
                          : p.foreground,
                    ),
                  ),
                ),
              const SizedBox(height: 6),
              Row(
                children: [
                  if (phase == LivePhase.working && onStopAgent != null)
                    TextButton.icon(
                      key: const ValueKey('chat-live-stop-agent'),
                      onPressed: onStopAgent,
                      icon: Icon(Icons.stop, size: 18, color: p.danger),
                      label: Text(
                        'Stop agent',
                        style: TextStyle(color: p.danger),
                      ),
                    ),
                  const Spacer(),
                  if (listening)
                    TextButton.icon(
                      key: const ValueKey('chat-live-pause'),
                      onPressed: () => unawaited(live.pause()),
                      icon: const Icon(Icons.mic_off_outlined, size: 18),
                      label: const Text('Pause'),
                    )
                  else
                    FilledButton.icon(
                      key: const ValueKey('chat-live-talk'),
                      onPressed: () => unawaited(live.talk()),
                      icon: const Icon(Icons.mic, size: 18),
                      label: const Text('Talk'),
                    ),
                  const SizedBox(width: 6),
                  IconButton(
                    key: const ValueKey('chat-live-end'),
                    tooltip: 'End Live mode',
                    onPressed: onEnd,
                    icon: const Icon(Icons.close),
                  ),
                ],
              ),
            ],
          ),
        );
      },
    );
  }

  /// English when Roman Urdu is chosen: the device language.
  static const _englishFallback = '';

  /// Tests show the switch off Android.
  @visibleForTesting
  static bool debugLiveLanguageSwitch = false;

  Widget _langChip(
    AgentsPalette p, {
    required String key,
    required String label,
    required String tooltip,
    required bool selected,
    required VoidCallback onTap,
  }) => Tooltip(
    message: tooltip,
    child: InkWell(
      key: ValueKey(key),
      borderRadius: BorderRadius.circular(12),
      onTap: onTap,
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
        decoration: BoxDecoration(
          color: selected ? p.primary.withValues(alpha: 0.14) : null,
          borderRadius: BorderRadius.circular(12),
          border: Border.all(color: selected ? p.primary : p.border),
        ),
        child: Text(
          label,
          style: TextStyle(
            fontSize: 12,
            fontWeight: FontWeight.w600,
            color: selected ? p.primary : p.muted,
          ),
        ),
      ),
    ),
  );
}

/// A dot that grows with the voice level while listening.
class _Pulse extends StatelessWidget {
  const _Pulse({required this.on, required this.level, required this.color});
  final bool on;
  final double level;
  final Color color;

  @override
  Widget build(BuildContext context) => SizedBox.square(
    dimension: 22,
    child: Center(
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 120),
        width: on ? 10 + 12 * level : 10,
        height: on ? 10 + 12 * level : 10,
        decoration: BoxDecoration(
          color: color.withValues(alpha: on ? 0.9 : 0.5),
          shape: BoxShape.circle,
        ),
      ),
    ),
  );
}
