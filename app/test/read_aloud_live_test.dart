// Tests Read aloud and Live mode for agent chats: what is spoken (never code, URLs or tool output), when the chat reader speaks, the listen → send → speak → listen loop, answering a question by voice, and the Live panel.
import 'dart:async';

import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/live_voice.dart';
import 'package:covey/features/read_aloud.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Thread extends ChatThread {
  _Thread(ChatClient c) : super(c, null, 'c1');
  void poke() => notifyListeners();
  void add(Map<String, dynamic> it) {
    items.add(it);
    notifyListeners();
  }

  set state(String s) {
    info = {...info, 'status': s};
    notifyListeners();
  }
}

class _Ears implements LiveEars {
  final ctl = StreamController<dynamic>.broadcast();
  int starts = 0, stops = 0;
  final languages = <String>[];
  @override
  Stream<dynamic> get events => ctl.stream;
  @override
  Future<Map<String, dynamic>> start(
    String language, {
    required bool romanUrdu,
  }) async {
    starts++;
    languages.add(romanUrdu ? 'roman' : language);
    return {'ok': true};
  }

  @override
  Future<void> stop({bool cancel = true}) async => stops++;
}

Future<void> _until(bool Function() ok, {String? what}) async {
  for (var i = 0; i < 200; i++) {
    if (ok()) return;
    await Future<void>.delayed(const Duration(milliseconds: 10));
  }
  fail('timed out waiting for ${what ?? 'condition'}');
}

void main() {
  late ChatClient client;
  late _Thread thread;
  final spoken = <(String, bool)>[];
  var busy = false;

  setUp(() {
    client = ChatClient('/nonexistent/covey-test.sock');
    thread = _Thread(client)..loaded = true;
    spoken.clear();
    busy = false;
    ReadAloud.instance.debugSpeak = (t, f) => spoken.add((t, f));
    ReadAloud.instance.debugBusy = () => busy;
  });
  tearDown(() {
    ReadAloud.instance.debugSpeak = null;
    ReadAloud.instance.debugBusy = null;
    client.close();
  });

  test('spoken text leaves out code, links, tables and folders', () {
    final said = spokenText('''
## Done
**All 12 tests pass.** See [the report](https://example.com/r) at https://ci.example.com/x.
```dart
void main() {}
```
| a | b |
|---|---|
- Fixed `parse()` in /home/me/proj/lib/parser.dart
''');
    expect(said, contains('All 12 tests pass.'));
    expect(said, contains('the report'));
    expect(said, contains('a link'));
    expect(said, contains('parse()'));
    expect(said, contains('parser.dart'));
    for (final gone in [
      '```',
      'void main',
      '|',
      '/home/me',
      'https',
      '**',
      '##',
    ]) {
      expect(said, isNot(contains(gone)), reason: gone);
    }
    final long = spokenText(
      List.generate(30, (i) => 'Sentence number $i is here.').join(' '),
      max: 100,
    );
    expect(long.length, lessThanOrEqualTo(100));
    expect(long, endsWith('.'));
  });

  test(
    'read aloud keeps the full reply when several paragraphs arrive together',
    () {
      final reader = ChatReader(thread)..start();
      addTearDown(reader.stop);
      final reply = List.generate(
        75,
        (i) => 'Paragraph $i remains audible.',
      ).join(' ');
      thread.items.addAll([
        {'id': 'user', 'kind': 'user', 'text': 'Tell me what changed.'},
        {'id': 'first', 'kind': 'text', 'text': reply},
        {'id': 'last', 'kind': 'text', 'text': 'Final paragraph.'},
      ]);
      thread.state = 'idle';
      expect(spoken, [(reply, false), ('Final paragraph.', false)]);
      reader.readLast();
      expect(spoken.last, ('$reply Final paragraph.', true));
    },
  );

  test(
    'the chat reader reads progress, questions, and replies after it starts',
    () async {
      thread.items.add({'id': 'old', 'kind': 'text', 'text': 'Old reply.'});
      final reader = ChatReader(thread)..start();
      addTearDown(reader.stop);
      thread.state = 'working';
      thread.add({'id': 'u1', 'kind': 'user', 'text': 'run the tests'});
      thread.add({
        'id': 't1',
        'kind': 'text',
        'text': 'Running the tests now.',
      });
      expect(spoken, [
        ('Running the tests now.', false),
      ], reason: 'complete text is read at once, even as the last item');
      thread.add({
        'id': 'x1',
        'kind': 'tool',
        'tool': {'title': 'flutter test'},
      });
      expect(spoken, [('Running the tests now.', false)]);
      thread.add({
        'id': 'r1',
        'kind': 'request',
        'request': {
          'kind': 'question',
          'state': 'open',
          'questions': [
            {
              'id': 'q',
              'question': 'Which database?',
              'options': [
                {'label': 'Postgres'},
                {'label': 'SQLite'},
              ],
            },
          ],
        },
      });
      expect(
        spoken.last.$1,
        'The agent asks: Which database? Postgres or SQLite.',
      );
      thread.add({
        'id': 't2',
        'kind': 'text',
        'text': 'All tests pass.\n```\nlog\n```',
        'streaming': true,
      });
      thread.state = 'idle';
      expect(spoken.length, 2, reason: 'streaming text is not read');
      thread.items.last.remove('streaming');
      thread.poke();
      expect(spoken.last, ('All tests pass.', false));
      expect(spoken.where((s) => s.$1.contains('Old')), isEmpty);
    },
  );

  test(
    'the newest complete reply is read at once, while the agent still works',
    () {
      final reader = ChatReader(thread)..start();
      addTearDown(reader.stop);
      thread.state = 'working';
      thread.add({'id': 'u1', 'kind': 'user', 'text': 'fix it'});
      // Focus mode hides tool runs, so a progress note stays the last item while tools run.
      thread.add({
        'id': 'p1',
        'kind': 'text',
        'text': 'Looking at the parser.',
      });
      expect(spoken, [('Looking at the parser.', false)]);
      // Streamed text is read once, when it is complete, even as the last item.
      thread.add({
        'id': 'p2',
        'kind': 'text',
        'text': 'Found',
        'streaming': true,
      });
      thread.items.last['text'] = 'Found the bug.';
      thread.poke();
      expect(spoken.length, 1, reason: 'still streaming');
      thread.items.last.remove('streaming');
      thread.poke();
      thread.poke();
      expect(spoken.map((s) => s.$1), [
        'Looking at the parser.',
        'Found the bug.',
      ]);
      // The turn's last reply, while the chat goes straight on working (loop, a queued
      // message or a follow-up): no idle status in between, and nothing after it yet.
      thread.items.add({
        'id': 'r1',
        'kind': 'text',
        'text': 'Fixed and tested.',
      });
      thread.state = 'working';
      expect(spoken.last, ('Fixed and tested.', false));
      expect(spoken.length, 3);
    },
  );

  test('a reply is read when the owner\'s next message lands after it', () {
    final reader = ChatReader(thread)..start();
    addTearDown(reader.stop);
    thread.state = 'working';
    thread.add({'id': 'u1', 'kind': 'user', 'text': 'run the tests'});
    thread.add({
      'id': 'q1',
      'kind': 'user',
      'text': 'and lint',
      'queued': true,
    });
    // One poll: the whole reply arrives, the turn ends and the queued message is sent at once
    // (it moves after the reply), so the chat is working again.
    final q = thread.items.removeAt(1)..remove('queued');
    thread.items.addAll([
      {'id': 'r1', 'kind': 'text', 'text': 'Tests pass.'},
      q,
    ]);
    thread.state = 'working';
    expect(spoken, [('Tests pass.', false)]);
    // A message steered into the running turn (Codex) lands after a reply still streaming.
    thread.add({'id': 'r2', 'kind': 'text', 'text': 'Lint', 'streaming': true});
    thread.add({'id': 'u2', 'kind': 'user', 'text': 'also format'});
    thread.items[thread.items.length - 2]
      ..['text'] = 'Lint is clean.'
      ..remove('streaming');
    thread.poke();
    expect(spoken.last, ('Lint is clean.', false));
    // Replies the owner already answered, arriving together later (another device), are not.
    thread.items.addAll([
      {'id': 'r3', 'kind': 'text', 'text': 'Formatted.'},
      {'id': 'u3', 'kind': 'user', 'text': 'thanks'},
      {'id': 'r4', 'kind': 'text', 'text': 'You are welcome.'},
    ]);
    thread.state = 'idle';
    expect(spoken.map((s) => s.$1), [
      'Tests pass.',
      'Lint is clean.',
      'You are welcome.',
    ]);
  });

  test('opening a chat reads nothing it already holds, only new replies', () {
    thread.loaded = false;
    final reader = ChatReader(thread)..start();
    addTearDown(reader.stop);
    // The first page arrives after the reader started (no user message in it).
    thread.items.addAll([
      {'id': 'a1', 'kind': 'text', 'text': 'First old reply.'},
      {'id': 'a2', 'kind': 'text', 'text': 'Second old reply.'},
    ]);
    thread.loaded = true;
    thread.state = 'idle';
    expect(spoken, isEmpty);
    // Scrolling up loads an older page before them.
    thread.items.insertAll(0, [
      {'id': 'z1', 'kind': 'text', 'text': 'Much older reply.'},
    ]);
    thread.poke();
    expect(spoken, isEmpty);
    thread.add({'id': 'u9', 'kind': 'user', 'text': 'and now?'});
    thread.add({'id': 'n1', 'kind': 'text', 'text': 'A new reply.'});
    thread.state = 'idle';
    thread.add({
      'id': 'n2',
      'kind': 'tool',
      'tool': {'title': 'ls'},
    });
    expect(spoken, [('A new reply.', false)]);
  });

  test('voice answers pick a choice by name or order, never a permission', () {
    final q = {
      'kind': 'question',
      'questions': [
        {
          'id': 'q',
          'question': 'Which?',
          'options': [
            {'label': 'Use the cache'},
            {'label': 'Rebuild'},
          ],
        },
      ],
    };
    expect(LiveVoice.voiceAnswer('r', q, 'yes, use the cache please'), {
      'request': 'r',
      'answers': {
        'q': ['Use the cache'],
      },
    });
    expect(LiveVoice.voiceAnswer('r', q, 'doosra wala')!['answers'], {
      'q': ['Rebuild'],
    });
    expect(LiveVoice.voiceAnswer('r', q, 'the first one')!['answers'], {
      'q': ['Use the cache'],
    });
    expect(LiveVoice.voiceAnswer('r', q, 'something else'), isNull);
    final free = {
      'kind': 'question',
      'questions': [
        {'id': 'name', 'question': 'Name it?', 'options': <Map>[]},
      ],
    };
    expect(LiveVoice.voiceAnswer('r', free, 'covey live')!['answers'], {
      'name': ['covey live'],
    });
    expect(
      LiveVoice.voiceAnswer('r', {...q, 'kind': 'permission'}, 'yes'),
      isNull,
    );
  });

  test('Live listens, sends, waits, speaks and listens again', () async {
    final ears = _Ears();
    final sent = <String>[];
    final answers = <Map<String, dynamic>>[];
    final live = LiveVoice(
      thread: thread,
      ears: ears,
      tick: const Duration(milliseconds: 15),
      startGrace: const Duration(milliseconds: 300),
      send: (t) async {
        sent.add(t);
        thread.add({'id': 'u${sent.length}', 'kind': 'user', 'text': t});
        return true;
      },
      answer: (a) async => answers.add(a),
    );
    addTearDown(live.dispose);
    await live.begin();
    expect(live.phase, LivePhase.listening);
    expect(ears.starts, 1);

    ears.ctl.add({'type': 'partial', 'text': 'check the'});
    await _until(() => live.heard == 'check the');
    ears.ctl.add({'type': 'final', 'text': 'check the tests'});
    await _until(() => sent.isNotEmpty, what: 'send');
    expect(sent, ['check the tests']);
    expect(live.phase, LivePhase.working);

    thread.state = 'working';
    thread.add({'id': 'a1', 'kind': 'text', 'text': 'Checking.'});
    thread.add({'id': 'a2', 'kind': 'tool', 'tool': {}});
    thread.add({'id': 'a3', 'kind': 'text', 'text': 'Everything passes.'});
    await Future<void>.delayed(const Duration(milliseconds: 60));
    expect(ears.starts, 1, reason: 'no listening while the agent works');
    busy = true;
    thread.state = 'idle';
    expect(spoken.map((s) => s.$1), ['Checking.', 'Everything passes.']);
    await _until(() => live.phase == LivePhase.speaking, what: 'speaking');
    expect(ears.starts, 1, reason: 'no listening while Covey talks');
    busy = false;
    await _until(() => ears.starts == 2, what: 'listening again');
    expect(live.phase, LivePhase.listening);

    // A question with choices is answered by voice.
    thread.add({
      'id': 'r1',
      'kind': 'request',
      'request': {
        'kind': 'question',
        'state': 'open',
        'questions': [
          {
            'id': 'q',
            'question': 'Which?',
            'options': [
              {'label': 'Postgres'},
              {'label': 'SQLite'},
            ],
          },
        ],
      },
    });
    ears.ctl.add({'type': 'final', 'text': 'doosra'});
    await _until(() => answers.isNotEmpty, what: 'answer');
    expect(answers.single, {
      'request': 'r1',
      'answers': {
        'q': ['SQLite'],
      },
    });
    (thread.items.last['request'] as Map)['state'] = 'answered';
    thread.poke();
    await _until(() => ears.starts == 3, what: 'listening after the answer');

    // Silence pauses the microphone after a few tries.
    for (var i = 0; i < LiveVoice.maxQuiet; i++) {
      final before = ears.starts;
      ears.ctl.add({'type': 'error', 'code': 7, 'message': 'No match'});
      if (i < LiveVoice.maxQuiet - 1) {
        await _until(() => ears.starts == before + 1, what: 'retry $i');
      }
    }
    await _until(() => live.phase == LivePhase.paused, what: 'paused');
    expect(live.message, contains('Tap Talk'));
    await live.talk();
    expect(live.phase, LivePhase.listening);
    await live.setLanguage('ur-PK-x-roman');
    expect(ears.languages.last, 'roman');
    await live.end();
    expect(live.active, isFalse);
  });

  testWidgets('the Live panel shows what is heard and its controls', (
    tester,
  ) async {
    final ears = _Ears();
    LivePanel.debugLiveLanguageSwitch = true;
    addTearDown(() => LivePanel.debugLiveLanguageSwitch = false);
    final live = LiveVoice(
      thread: thread,
      ears: ears,
      send: (_) async => true,
      answer: (_) async {},
    );
    var ended = false;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Align(
            alignment: Alignment.bottomCenter,
            child: SizedBox(
              width: 360,
              child: LivePanel(live: live, onEnd: () => ended = true),
            ),
          ),
        ),
      ),
    );
    await tester.runAsync(live.begin);
    live.heard = 'kya tests pass ho gaye';
    live.notifyListeners();
    await tester.pump();
    expect(find.text('Listening…'), findsOneWidget);
    expect(find.text('kya tests pass ho gaye'), findsOneWidget);
    expect(find.byKey(const ValueKey('chat-live-pause')), findsOneWidget);
    expect(find.byKey(const ValueKey('chat-live-roman')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('chat-live-end')));
    expect(ended, isTrue);
    await tester.runAsync(live.end);
    live.dispose();
  });
}
