// Tests a chat's question box (the whole question, its countdown and what stops it), the owner's requests (side panel, phone sheet, mention) and the auto-compact size, at phone and desktop widths.
import 'dart:async';

import 'package:covey/features/chat/answer_timer.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_requests.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/features/chat/compact_size.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

const _question =
    'The release failed only in its checks on GitHub. Should I read the failed '
    'log once, fix what it names, and leave publishing to you?';

class _Client extends ChatClient {
  _Client() : super('/nonexistent/chat.sock');

  final calls = <String>[];
  final bodies = <String, Object?>{};
  Map<String, dynamic> extra = {};
  List<Map<String, dynamic>> items = [];
  int profileTokens = 0;
  bool offline = false;
  List<Map<String, dynamic>> list = [
    {
      'id': 1,
      'title': 'Show the full question text in the question box',
      'status': 'done',
      'note': 'Checked at 360 dp',
      'updated': 5,
    },
    {
      'id': 2,
      'title': 'Stop the auto-answer timer when I type or pick an option',
      'detail': 'Attended mode only.',
      'status': 'in_progress',
      'chat_title': 'Question box',
      'updated': 6,
    },
    {
      'id': 3,
      'title': 'Fix the update prompt',
      'status': 'blocked',
      'note': 'Needs your OK to publish a release',
      'updated': 7,
    },
    {'id': 4, 'title': 'Change auto-compact size', 'status': 'pending'},
  ];

  Map<String, dynamic> get info => {
    'id': 'c1',
    'provider': 'claude',
    'provider_name': 'Claude Code',
    'account': 'gymfi',
    'title': 'Covey work',
    'cwd': '/home/u/proj',
    'status': 'idle',
    'live': true,
    'usage': {'context_size': 1000000, 'context_used': 120000},
    ...extra,
  };

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    final key = '$method $path';
    calls.add(key);
    bodies[key] = body;
    switch (key) {
      case 'GET /sessions/c1/events':
        return query?['after'] == '0'
            ? {'seq': 5, 'reset': true, 'info': info, 'items': items}
            : Completer<dynamic>().future;
      case 'GET /sessions/c1/requests':
        return {'items': list};
      case 'POST /sessions/c1/requests':
        final c = ((body as Map)['items'] as List).single as Map;
        if (c['remove'] == true) {
          list = [
            for (final r in list)
              if (r['id'] != c['id']) r,
          ];
        } else {
          list = [
            for (final r in list) r['id'] == c['id'] ? {...r, ...c} : r,
          ];
        }
        return {'items': list};
      case 'GET /sessions/c1/files':
        return {
          'files': [
            {'path': 'README.md'},
          ],
        };
      case 'POST /sessions/c1/typing':
        if (offline) throw StateError('offline');
        return {'status': 'ok'};
      case 'GET /compact-limit':
        return {'profile': 'gymfi', 'tokens': profileTokens};
      case 'POST /compact-limit':
        profileTokens = (body as Map)['tokens'] as int;
        return {'profile': 'gymfi', 'tokens': profileTokens};
      case 'POST /sessions/c1/config':
        extra = {...extra, ...Map<String, dynamic>.from(body as Map)};
        return info;
      default:
        return {'status': 'ok'};
    }
  }
}

Map<String, dynamic> _ask({
  int left = 65,
  bool multi = false,
  bool held = false,
}) => {
  'id': 'r1',
  'kind': 'request',
  'request': {
    'kind': 'question',
    'title': 'Release logs',
    'state': 'open',
    if (!held)
      'answer_at': DateTime.now()
          .add(Duration(seconds: left))
          .millisecondsSinceEpoch,
    if (held) 'answer_held': true,
    'questions': [
      {
        'id': 'q1',
        'header': 'Release logs',
        'question': _question,
        'multi': multi,
        'options': [
          {'label': 'Read the log once', 'description': 'One lookup.'},
          {'label': 'Leave it'},
        ],
        'other': true,
      },
    ],
  },
};

const _counts = {
  'rev': 1,
  'open': 3,
  'in_progress': 1,
  'blocked': 1,
  'total': 4,
};

Future<ChatThread> _pump(
  WidgetTester tester,
  _Client client, {
  double width = 360,
}) async {
  tester.view.physicalSize = Size(width, 800);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  chatRequestsPanel.value = true;
  final t = ChatThread(client, null, 'c1');
  await tester.pumpWidget(
    MaterialApp(
      home: ChatThreadView(
        thread: t,
        hostName: (_) => 'laptop',
        onClose: () {},
      ),
    ),
  );
  for (var i = 0; i < 6; i++) {
    await tester.pump(const Duration(milliseconds: 100));
  }
  addTearDown(() async {
    await tester.pumpWidget(const SizedBox());
    t.dispose();
  });
  return t;
}

Future<void> _settle(WidgetTester tester) async {
  for (var i = 0; i < 8; i++) {
    await tester.pump(const Duration(milliseconds: 80));
  }
}

int _typing(_Client c) =>
    c.calls.where((k) => k == 'POST /sessions/c1/typing').length;

void main() {
  test('time left is rounded up and never negative', () {
    final now = DateTime.fromMillisecondsSinceEpoch(1000000);
    expect(answerTimeLeft(1000000 + 119500, now), '2:00');
    expect(answerTimeLeft(1000000 + 5000, now), '0:05');
    expect(answerTimeLeft(900000, now), '0:00');
  });

  testWidgets('a question shows in full with its countdown', (tester) async {
    final client = _Client()..items = [_ask()];
    await _pump(tester, client);
    expect(find.text(_question), findsOneWidget);
    expect(
      tester.renderObject<RenderBox>(find.text(_question)).size.height,
      greaterThan(50),
      reason: 'the question wraps instead of being cut',
    );
    expect(find.text('Release logs'), findsOneWidget);
    expect(find.textContaining('Auto-answer in 1:0'), findsOneWidget);
    expect(_typing(client), 0);
    // The first letter stops it at once, and later ones do not ask again.
    await tester.enterText(find.byType(TextField).first, 'n');
    await tester.pump();
    expect(find.text('Waits for you'), findsOneWidget);
    expect(_typing(client), 1);
    await tester.enterText(find.byType(TextField).first, 'no');
    await tester.pump();
    expect(_typing(client), 1);
    expect(tester.takeException(), isNull);
  });

  testWidgets('picking an option or tapping the timer stops it', (
    tester,
  ) async {
    final client = _Client()..items = [_ask(multi: true)];
    await _pump(tester, client);
    await tester.tap(find.text('Read the log once'));
    await tester.pump();
    expect(find.text('Waits for you'), findsOneWidget);
    expect(_typing(client), 1);
    await tester.pumpWidget(const SizedBox());

    final again = _Client()..items = [_ask()];
    await _pump(tester, again);
    await tester.tap(find.textContaining('Auto-answer in'));
    await tester.pump();
    expect(_typing(again), 1);
    expect(find.text('Waits for you'), findsOneWidget);
  });

  testWidgets('the countdown goes on when the agent did not hear', (
    tester,
  ) async {
    final client = _Client()
      ..offline = true
      ..items = [_ask()];
    await _pump(tester, client);
    await tester.tap(find.textContaining('Auto-answer in'));
    await _settle(tester);
    expect(find.textContaining('Auto-answer in'), findsOneWidget);
  });

  testWidgets('a held question and one without a timer', (tester) async {
    await _pump(tester, _Client()..items = [_ask(held: true)]);
    expect(find.text('Waits for you'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    final none = _ask();
    ((none['request'] as Map)).remove('answer_at');
    await _pump(tester, _Client()..items = [none]);
    expect(find.text('Waits for you'), findsNothing);
    expect(find.textContaining('Auto-answer'), findsNothing);
  });

  testWidgets('an answered question keeps what was asked', (tester) async {
    final it = _ask();
    (it['request'] as Map)
      ..['state'] = 'answered'
      ..['answer'] = 'Read the log once';
    await _pump(tester, _Client()..items = [it]);
    expect(find.text('$_question → Read the log once'), findsOneWidget);
  });

  testWidgets('wide: requests stand beside the chat and can be closed', (
    tester,
  ) async {
    final client = _Client()..extra = {'requests': _counts};
    await _pump(tester, client, width: 1300);
    final panel = find.byKey(const ValueKey('requests-panel'));
    expect(panel, findsOneWidget);
    expect(tester.getTopLeft(panel).dx, greaterThan(900));
    expect(find.text('3 open · 1 done'), findsOneWidget);
    // What waits for the owner comes first; finished ones are folded.
    double y(String s) => tester.getTopLeft(find.text(s)).dy;
    expect(y('Needs you'), lessThan(y('In progress')));
    expect(y('In progress'), lessThan(y('Pending')));
    expect(find.byKey(const ValueKey('request-1')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('requests-finished')));
    await tester.pump();
    expect(find.text('Checked at 360 dp'), findsOneWidget);
    // Ticking one tells the agent's list.
    await tester.tap(find.byKey(const ValueKey('request-check-4')));
    await _settle(tester);
    expect(client.bodies['POST /sessions/c1/requests'], {
      'items': [
        {'id': 4, 'status': 'done'},
      ],
    });
    expect(find.text('2 open · 2 done'), findsOneWidget);
    // Mentioning puts it into the message.
    await tester.tap(find.byKey(const ValueKey('request-2')));
    await tester.pump();
    expect(find.text('Attended only.'), findsNothing);
    expect(find.text('Attended mode only.'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('request-mention-2')));
    await _settle(tester);
    expect(
      tester.widget<TextField>(find.byType(TextField).first).controller!.text,
      'request #2 (Stop the auto-answer timer when I type or pick an option) ',
    );
    // (An unsent message stays as the chat's draft.)
    await tester.enterText(find.byType(TextField).first, '');
    await tester.tap(find.byKey(const ValueKey('requests-close')));
    await _settle(tester);
    expect(panel, findsNothing);
    await tester.tap(find.byKey(const ValueKey('chat-requests')));
    await _settle(tester);
    expect(panel, findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('phone: a chip opens the requests as a sheet', (tester) async {
    final client = _Client()..extra = {'requests': _counts};
    await _pump(tester, client);
    expect(find.byKey(const ValueKey('requests-panel')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('chat-requests')));
    await _settle(tester);
    expect(find.byKey(const ValueKey('requests-panel')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('request-3')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('request-mention-3')));
    await _settle(tester);
    expect(find.byKey(const ValueKey('requests-panel')), findsNothing);
    expect(
      tester.widget<TextField>(find.byType(TextField).first).controller!.text,
      'request #3 (Fix the update prompt) ',
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('@ offers requests before files', (tester) async {
    final client = _Client()..extra = {'requests': _counts};
    await _pump(tester, client);
    await tester.enterText(find.byType(TextField).first, 'see @update');
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('mention-request-3')));
    await tester.pump();
    expect(
      tester.widget<TextField>(find.byType(TextField).first).controller!.text,
      'see request #3 (Fix the update prompt) ',
    );
  });

  testWidgets('no requests: no chip and no panel', (tester) async {
    await _pump(tester, _Client(), width: 1300);
    expect(find.byKey(const ValueKey('chat-requests')), findsNothing);
    expect(find.byKey(const ValueKey('requests-panel')), findsNothing);
  });

  testWidgets('auto-compact size for the chat and for its profile', (
    tester,
  ) async {
    final client = _Client();
    await _pump(tester, client, width: 360);
    await tester.tap(find.byKey(const ValueKey('chat-usage')));
    await _settle(tester);
    expect(find.text("Agent's own"), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('usage-compact')));
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('compact-300000')));
    await _settle(tester);
    expect(client.bodies['POST /sessions/c1/config'], {
      'compact_tokens': 300000,
    });
    expect(find.byKey(const ValueKey('compact-size')), findsNothing);

    await tester.tap(find.byKey(const ValueKey('usage-compact')));
    await _settle(tester);
    await tester.tap(find.text('All on gymfi'));
    await _settle(tester);
    // Too small is refused before anything is sent.
    await tester.ensureVisible(find.byKey(const ValueKey('compact-other')));
    await tester.enterText(find.byKey(const ValueKey('compact-other')), '50');
    await tester.testTextInput.receiveAction(TextInputAction.done);
    await _settle(tester);
    expect(find.text('The smallest size is 70k.'), findsOneWidget);
    expect(client.calls, isNot(contains('POST /compact-limit')));
    await tester.enterText(find.byKey(const ValueKey('compact-other')), '250');
    await tester.testTextInput.receiveAction(TextInputAction.done);
    await _settle(tester);
    expect(client.bodies['POST /compact-limit'], {
      'provider': 'claude',
      'account': 'gymfi',
      'tokens': 250000,
    });
    expect(tester.takeException(), isNull);
  });

  test('what the compact row says', () {
    expect(compactSizeLabel({}), "Agent's own");
    expect(compactSizeLabel({'compact_limit': 200000}), '200k · profile');
    expect(
      compactSizeLabel({'compact_tokens': 300000, 'compact_limit': 300000}),
      '300k · this chat',
    );
    expect(compactSizeLabel({'compact_tokens': -1}), "Agent's own · this chat");
  });
}
