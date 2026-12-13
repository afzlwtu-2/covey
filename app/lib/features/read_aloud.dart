/// Read aloud: Covey speaks agent chats (progress notes, questions and complete replies) and agents' `speak` requests, in English or Roman Urdu (Android text-to-speech; spd-say or espeak-ng on Linux). Code, commands, tables, links, paths and tool output are never read.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'chat/chat_client.dart';

/// The owner's Read aloud choices (setting `read_aloud_config`, read by Android too).
@immutable
class ReadAloudConfig {
  const ReadAloudConfig({
    this.chats = false,
    this.language = 'auto',
    this.rate = 1.0,
  });

  /// Agent chats: progress, questions and full replies (and agents' `speak`).
  final bool chats;

  /// auto, en (English voice) or roman (Roman Urdu, read with the Indian English voice).
  final String language;
  final double rate;

  static const languages = {
    'auto': 'Automatic (English or Roman Urdu)',
    'en': 'English',
    'roman': 'Roman Urdu',
  };

  ReadAloudConfig copyWith({bool? chats, String? language, double? rate}) =>
      ReadAloudConfig(
        chats: chats ?? this.chats,
        language: language ?? this.language,
        rate: rate ?? this.rate,
      );

  Map<String, dynamic> toJson() => {
    'chats': chats,
    'language': language,
    'rate': rate,
  };

  factory ReadAloudConfig.fromJson(Map<String, dynamic> j) => ReadAloudConfig(
    chats: j['chats'] == true,
    language: languages.containsKey(j['language'])
        ? '${j['language']}'
        : 'auto',
    rate: ((j['rate'] as num?)?.toDouble() ?? 1.0).clamp(0.5, 2.0),
  );
}

/// Speaks text and keeps the Read aloud settings.
class ReadAloud {
  ReadAloud._();
  static final instance = ReadAloud._();

  final config = ValueNotifier(const ReadAloudConfig());
  bool _loaded = false;

  /// Tests replace the speaker: (text, flush).
  @visibleForTesting
  void Function(String text, bool flush)? debugSpeak;

  /// Tests replace "still talking" (Live mode waits for it before listening).
  @visibleForTesting
  bool Function()? debugBusy;

  Future<void> load(CoreBridge core) async {
    if (_loaded) return;
    try {
      final raw = (await core.appSettings())['read_aloud_config'];
      if (raw is String && raw.isNotEmpty) {
        config.value = ReadAloudConfig.fromJson(
          Map<String, dynamic>.from(jsonDecode(raw) as Map),
        );
      }
      _loaded = true;
    } catch (_) {}
  }

  Future<void> save(CoreBridge? core, ReadAloudConfig next) async {
    config.value = next;
    _loaded = true;
    if (!next.chats) unawaited(stop());
    if (core == null) return;
    try {
      await core.appSettings(
        update: {'read_aloud_config': jsonEncode(next.toJson())},
      );
    } catch (_) {}
  }

  /// Says [text] (already cleaned for speech). [flush] drops what is still queued.
  Future<void> speak(String text, {bool flush = false}) async {
    final t = text.trim();
    if (t.isEmpty) return;
    if (debugSpeak != null) return debugSpeak!(t, flush);
    final c = config.value;
    try {
      if (Platform.isAndroid) {
        await LocalCore.channel.invokeMethod('speakText', {
          'text': t,
          'language': c.language,
          'flush': flush,
        });
      } else if (Platform.isLinux) {
        await _speakLinux(t, c, flush);
      }
    } catch (_) {}
  }

  /// Whether Covey is still talking or has speech queued.
  Future<bool> busy() async {
    if (debugBusy != null) return debugBusy!();
    try {
      if (Platform.isAndroid) {
        return await LocalCore.channel.invokeMethod<bool>('speakBusy') ?? false;
      }
      return _linuxDraining || _linuxQueue.isNotEmpty;
    } catch (_) {
      return false;
    }
  }

  Future<void> stop() async {
    _linuxQueue.clear();
    _linuxGeneration++;
    if (debugSpeak != null) return;
    try {
      if (Platform.isAndroid) {
        await LocalCore.channel.invokeMethod('speakStop');
      } else {
        _linux?.kill();
      }
    } catch (_) {}
  }

  /// The voices this device can use: {available, engine, english, roman, urdu} on Android,
  /// {available, engine} on Linux.
  Future<Map<String, dynamic>> status() async {
    try {
      if (Platform.isAndroid) {
        return Map<String, dynamic>.from(
          await LocalCore.channel.invokeMethod('speakStatus') as Map,
        );
      }
      final tool = await _linuxTool();
      return {'available': tool != null, 'engine': tool ?? ''};
    } catch (_) {
      return {'available': false};
    }
  }

  Process? _linux;
  bool _linuxDraining = false;
  int _linuxGeneration = 0;
  final _linuxQueue = <String>[];
  String? _tool;

  Future<String?> _linuxTool() async {
    if (_tool != null) return _tool!.isEmpty ? null : _tool;
    for (final t in ['spd-say', 'espeak-ng']) {
      final r = await Process.run('sh', ['-c', 'command -v $t']);
      if (r.exitCode == 0) return _tool = t;
    }
    _tool = '';
    return null;
  }

  Future<void> _speakLinux(String text, ReadAloudConfig c, bool flush) async {
    final tool = await _linuxTool();
    if (tool == null) return;
    if (flush) {
      _linuxQueue.clear();
      _linuxGeneration++;
      _linux?.kill();
    }
    _linuxQueue.addAll(_speechChunks(text));
    if (_linuxDraining) return;
    _linuxDraining = true;
    try {
      while (_linuxQueue.isNotEmpty) {
        final next = _linuxQueue.removeAt(0);
        final generation = _linuxGeneration;
        final args = tool == 'spd-say'
            ? [
                '--wait',
                '-r',
                '${((c.rate - 1) * 100).round().clamp(-100, 100)}',
                '--',
                next,
              ]
            : ['-s', '${(175 * c.rate).round()}', '--', next];
        final p = _linux = await Process.start(tool, args);
        if (generation != _linuxGeneration) p.kill();
        await p.exitCode;
        _linux = null;
      }
    } catch (_) {
      _linuxQueue.clear();
    } finally {
      _linux = null;
      _linuxDraining = false;
    }
  }

  /// Keep subprocess arguments bounded, including for a single run of Unicode text.
  Iterable<String> _speechChunks(String text) sync* {
    const limit = 3500;
    var start = 0;
    while (start < text.length) {
      var end = start + limit;
      if (end >= text.length) {
        yield text.substring(start);
        break;
      }
      final space = text.lastIndexOf(' ', end);
      if (space > start) {
        yield text.substring(start, space);
        start = space + 1;
      } else {
        final unit = text.codeUnitAt(end);
        if (unit >= 0xdc00 && unit <= 0xdfff) end--;
        yield text.substring(start, end);
        start = end;
      }
    }
  }
}

final _codeBlock = RegExp(r'```[\s\S]*?(?:```|$)');
final _link = RegExp(r'!?\[([^\]]*)\]\([^)]*\)');
final _url = RegExp(r'https?://\S+');
final _inlineCode = RegExp(r'`([^`\n]*)`');
final _path = RegExp(r'(?:~|\.{1,2})?(?:/[\w.@+-]+){2,}/?');
final _heading = RegExp(r'^\s{0,3}#{1,6}\s*', multiLine: true);
final _bullet = RegExp(r'^\s*(?:[-*+•]|\d+[.)])\s+', multiLine: true);
final _bold = RegExp(r'(\*\*|__)(.+?)\1');
final _em = RegExp(r'(?<![\w*])\*(?!\s)([^*\n]+?)\*(?!\w)');
final _space = RegExp(r'\s+');
final _sentenceEnd = RegExp(r'(?<=[.!?…])\s+');

/// Converts Markdown to spoken prose. Only a caller that supplies [max] gets an excerpt.
String spokenText(String markdown, {int? max}) {
  var s = markdown.replaceAll(_codeBlock, '\n');
  s = s
      .split('\n')
      .where(
        (l) => !l.trimLeft().startsWith('|') && !l.trimLeft().startsWith('>'),
      )
      .join('\n');
  s = s.replaceAllMapped(_link, (m) => m[1] ?? '');
  s = s.replaceAll(_url, 'a link');
  s = s.replaceAllMapped(_inlineCode, (m) {
    final c = m[1] ?? '';
    return c.length <= 24 && !c.contains('/') ? c : '';
  });
  s = s.replaceAllMapped(_path, (m) {
    final parts = m[0]!.split('/').where((p) => p.isNotEmpty).toList();
    return parts.isEmpty ? '' : parts.last;
  });
  s = s.replaceAll(_heading, '').replaceAll(_bullet, '');
  s = s.replaceAllMapped(_bold, (m) => m[2] ?? '');
  s = s.replaceAllMapped(_em, (m) => m[1] ?? '');
  s = s.replaceAll('*', '').replaceAll('`', '');
  // Each remaining line is a sentence of its own.
  final lines = [
    for (final l in s.split('\n'))
      if (l.trim().isNotEmpty)
        RegExp(r'[.!?:;…]$').hasMatch(l.trim()) ? l.trim() : '${l.trim()}.',
  ];
  final text = lines.join(' ').replaceAll(_space, ' ').trim();
  if (max == null || text.length <= max) return text;
  final out = StringBuffer();
  for (final sentence in text.split(_sentenceEnd)) {
    if (out.length + sentence.length + 1 > max) break;
    if (out.isNotEmpty) out.write(' ');
    out.write(sentence);
  }
  if (out.isNotEmpty) return out.toString();
  final cut = text.substring(0, max);
  final space = cut.lastIndexOf(' ');
  return '${space > max ~/ 2 ? cut.substring(0, space) : cut}…';
}

/// Reads the chat's replies and requests while it is shown. Tool output and history before
/// this reader started stay out of the speech queue.
class ChatReader {
  ChatReader(this.thread);

  final ChatThread thread;
  final _done = <String>{};
  // Every item this reader has seen; older history loaded later lands before them.
  final _seen = <String>{};
  // The owner's messages seen waiting in the agent's queue.
  final _queuedUser = <String>{};
  bool _started = false;
  bool _primed = false;

  void start() {
    if (_started) return;
    _started = true;
    if (thread.loaded) _prime();
    thread.addListener(_changed);
  }

  /// What the chat already holds when it opens is never read: only replies that arrive later.
  void _prime() {
    _primed = true;
    for (final it in thread.items) {
      _seen.add('${it['id']}');
      if (it['kind'] == 'user' && it['queued'] == true) {
        _queuedUser.add('${it['id']}');
      }
      final req = it['request'];
      // An open question stays readable once; everything else is history.
      if (it['streaming'] != true && !(req is Map && req['state'] == 'open')) {
        _done.add('${it['id']}');
      }
    }
  }

  void stop() {
    if (!_started) return;
    _started = false;
    thread.removeListener(_changed);
  }

  /// Reads the last reply now (the owner turned Read aloud on, or asked).
  void readLast() {
    final replies = <String>[];
    for (final it in thread.items.reversed) {
      if (it['kind'] == 'user' && it['queued'] != true) break;
      if (it['kind'] == 'text' && it['streaming'] != true) {
        _done.add('${it['id']}');
        replies.add('${it['text'] ?? ''}');
      }
    }
    if (replies.isNotEmpty) {
      unawaited(
        ReadAloud.instance.speak(
          spokenText(replies.reversed.join('\n')),
          flush: true,
        ),
      );
    }
  }

  void _changed() {
    if (!thread.loaded) return;
    if (!_primed) {
      _prime();
      return;
    }
    final items = thread.items;
    // Older pages loaded while scrolling up come before the first item seen so far.
    final firstSeen = items.indexWhere((it) => _seen.contains('${it['id']}'));
    for (var i = 0; i < firstSeen; i++) {
      _done.add('${items[i]['id']}');
    }
    // Items that arrived with this change (a catch-up can bring several exchanges at once).
    final fresh = <String>{};
    for (final it in items) {
      final id = '${it['id']}';
      if (_seen.add(id)) fresh.add(id);
      if (it['kind'] == 'user' && it['queued'] == true) _queuedUser.add(id);
    }
    // The owner's latest message. One seen waiting in the queue was sent while the agent
    // worked: when the agent reads it, it moves after replies the owner has not heard yet.
    final lastUser = items.lastIndexWhere(
      (it) =>
          it['kind'] == 'user' &&
          it['queued'] != true &&
          !_queuedUser.contains('${it['id']}'),
    );
    for (var i = 0; i < items.length; i++) {
      final it = items[i];
      final id = '${it['id']}';
      if (_done.contains(id)) continue;
      final req = it['request'];
      if (req is Map && req['state'] == 'open') {
        _done.add(id);
        unawaited(ReadAloud.instance.speak(question(req)));
        continue;
      }
      if (it['kind'] != 'text') continue;
      // A reply that arrives already answered by the owner is history, not news.
      if (i <= lastUser && fresh.contains(id)) {
        _done.add(id);
        continue;
      }
      // Text is complete once the agent stops streaming it (every driver marks streamed
      // text and finishes it), so the newest reply is read at once: it need not wait for a
      // later item or for the turn to end.
      if (it['streaming'] == true) continue;
      _done.add(id);
      unawaited(ReadAloud.instance.speak(spokenText('${it['text'] ?? ''}')));
    }
    // Anything else that arrived (user messages, tools) is not for reading.
    for (final it in items) {
      final k = it['kind'];
      if (k != 'text' && it['request'] == null) _done.add('${it['id']}');
    }
  }

  /// What the agent asks, with its choices when there are a few (Live mode answers by voice).
  static String question(Map req) {
    final list = [
      for (final q in (req['questions'] as List?) ?? const [])
        if (q is Map) q,
    ];
    final qs = [
      for (final q in list)
        if ('${q['question'] ?? ''}'.trim().isNotEmpty) '${q['question']}',
    ];
    final title = '${req['title'] ?? ''}'.trim();
    var body = qs.isNotEmpty ? qs.join(' ') : title;
    if (list.length == 1) {
      final options = [
        for (final o in (list.first['options'] as List?) ?? const [])
          if (o is Map && '${o['label'] ?? ''}'.trim().isNotEmpty)
            '${o['label']}'.trim(),
      ];
      if (options.isNotEmpty && options.length <= 4) {
        final said = options.length == 1
            ? options.first
            : '${options.sublist(0, options.length - 1).join(', ')} or ${options.last}';
        body = '${body.replaceAll(RegExp(r'[.?!:]+$'), '')}? $said.';
      }
    }
    final kind = req['kind'] == 'permission'
        ? 'The agent asks permission'
        : 'The agent asks';
    return spokenText('$kind: $body');
  }
}

/// Read aloud choices (Settings → Voice): agent chats, the voice and its speed, with a check
/// of which voices the device has.
class ReadAloudSettings extends StatefulWidget {
  const ReadAloudSettings({super.key, required this.core});
  final CoreBridge core;

  @override
  State<ReadAloudSettings> createState() => _ReadAloudSettingsState();
}

class _ReadAloudSettingsState extends State<ReadAloudSettings> {
  final ra = ReadAloud.instance;
  Map<String, dynamic>? voices;

  @override
  void initState() {
    super.initState();
    unawaited(ra.load(widget.core));
    unawaited(
      ra.status().then((v) {
        if (mounted) setState(() => voices = v);
      }),
    );
  }

  String get _voiceNote {
    final v = voices;
    if (v == null) return 'Checking the voices…';
    if (v['available'] != true) {
      return Platform.isLinux
          ? 'Install speech-dispatcher (spd-say) or espeak-ng to hear Covey on this computer.'
          : 'No text-to-speech engine is ready. Install or enable one in Android settings.';
    }
    if (!Platform.isAndroid) return 'Speaks with ${v['engine']}.';
    final missing = [
      if (v['english'] != true) 'English',
      if (v['roman'] != true) 'Indian English (for Roman Urdu)',
    ];
    return missing.isEmpty
        ? 'English uses the US voice and Roman Urdu the Indian English voice.'
        : 'Download ${missing.join(' and ')} in Android\'s text-to-speech settings for the best voice.';
  }

  @override
  Widget build(BuildContext context) => ValueListenableBuilder<ReadAloudConfig>(
    valueListenable: ra.config,
    builder: (context, c, _) => Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        SwitchListTile(
          key: const ValueKey('read-aloud-chats'),
          secondary: const Icon(Icons.record_voice_over_outlined),
          title: const Text('Read agent chats aloud'),
          subtitle: const Text(
            'Progress notes, questions and complete replies. '
            'Code, commands, tables and long output are never read.',
          ),
          value: c.chats,
          onChanged: (v) =>
              unawaited(ra.save(widget.core, c.copyWith(chats: v))),
        ),
        ListTile(
          key: const ValueKey('read-aloud-language'),
          leading: const Icon(Icons.translate),
          title: const Text('Voice'),
          subtitle: Text(
            '${ReadAloudConfig.languages[c.language]}\n$_voiceNote',
          ),
          isThreeLine: true,
          trailing: const Icon(Icons.chevron_right, size: 18),
          onTap: () async {
            final chosen = await showDialog<String>(
              context: context,
              builder: (d) => SimpleDialog(
                title: const Text('Read aloud voice'),
                children: [
                  for (final e in ReadAloudConfig.languages.entries)
                    SimpleDialogOption(
                      key: ValueKey('read-aloud-language-${e.key}'),
                      onPressed: () => Navigator.pop(d, e.key),
                      child: Text(e.value),
                    ),
                ],
              ),
            );
            if (chosen != null) {
              await ra.save(widget.core, c.copyWith(language: chosen));
            }
          },
        ),
        ListTile(
          key: const ValueKey('read-aloud-rate'),
          leading: const Icon(Icons.speed),
          title: Text('Speed ${c.rate.toStringAsFixed(1)}×'),
          subtitle: Slider(
            value: c.rate,
            min: 0.5,
            max: 2,
            divisions: 6,
            label: '${c.rate.toStringAsFixed(1)}×',
            onChanged: (v) => ra.config.value = c.copyWith(rate: v),
            onChangeEnd: (v) =>
                unawaited(ra.save(widget.core, c.copyWith(rate: v))),
          ),
          trailing: IconButton(
            key: const ValueKey('read-aloud-test'),
            tooltip: 'Hear a sample',
            icon: const Icon(Icons.play_arrow),
            onPressed: () => unawaited(
              ra.speak(
                c.language == 'roman'
                    ? 'Kaam mukammal ho gaya. Sab tests pass ho gaye hain.'
                    : 'The task is done. All tests pass.',
                flush: true,
              ),
            ),
          ),
        ),
      ],
    ),
  );
}
