// Tests a chat's question box (the whole question, its countdown and what stops it), the owner's requests (side panel, phone sheet, mention) and the auto-compact size, at phone and desktop widths.

import 'dart:async';

import 'package:covey/features/chat/answer_timer.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/features/chat/chat_controls.dart';
import 'package:covey/features/chat/chat_requests.dart';
import 'package:covey/features/chat/compact_size.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'fake_requests_client.dart';

Future<ChatThread> _pump(
  WidgetTester tester,
  FakeRequestsClient client, {
  double width = 360,
}) async {
  tester.view.physicalSize = Size(width, 800);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  chatRequestsPanel.value = true;
  RequestsPanel.forget();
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

int _typing(FakeRequestsClient c) =>
    c.calls.where((k) => k == 'POST /sessions/c1/typing').length;

void main() {
  test('time left is rounded up and never negative', () {
    final now = DateTime.fromMillisecondsSinceEpoch(1000000);
    expect(answerTimeLeft(1000000 + 119500, now), '2:00');
    expect(answerTimeLeft(1000000 + 5000, now), '0:05');
    expect(answerTimeLeft(900000, now), '0:00');
  });

  testWidgets('a question shows in full with its countdown', (tester) async {
    final client = FakeRequestsClient()..items = [fakeAsk()];
    await _pump(tester, client);
    expect(find.text(fakeQuestion), findsOneWidget);
    expect(
      tester.renderObject<RenderBox>(find.text(fakeQuestion)).size.height,
      greaterThan(50),
      reason: 'the question wraps instead of being cut',
    );
    expect(find.text('Release logs'), findsOneWidget);
    // The countdown follows the real clock, which moves on while a busy computer lays this out.
    expect(
      find.textContaining(RegExp(r'Auto-answer in [01]:[0-5]\d')),
      findsOneWidget,
    );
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
    final client = FakeRequestsClient()..items = [fakeAsk(multi: true)];
    await _pump(tester, client);
    await tester.tap(find.text('Read the log once'));
    await tester.pump();
    expect(find.text('Waits for you'), findsOneWidget);
    expect(_typing(client), 1);
    await tester.pumpWidget(const SizedBox());

    final again = FakeRequestsClient()..items = [fakeAsk()];
    await _pump(tester, again);
    await tester.tap(find.textContaining('Auto-answer in'));
    await tester.pump();
    expect(_typing(again), 1);
    expect(find.text('Waits for you'), findsOneWidget);
  });

  testWidgets('one choice is marked, can change, and is sent by Answer', (
    tester,
  ) async {
    final client = FakeRequestsClient()..items = [fakeAsk()];
    await _pump(tester, client);
    int answers() =>
        client.calls.where((k) => k == 'POST /sessions/c1/answer').length;
    await tester.tap(find.byKey(const ValueKey('question-answer')));
    await tester.pump();
    expect(answers(), 0, reason: 'nothing chosen yet');
    await tester.tap(find.text('Leave it'));
    await tester.pump();
    expect(find.text('Waits for you'), findsOneWidget);
    expect(_typing(client), 1);
    expect(answers(), 0);
    expect(find.byIcon(Icons.radio_button_checked), findsOneWidget);
    // Typing replaces the choice, and choosing again replaces what was typed.
    await tester.enterText(find.byType(TextField).first, 'later');
    await tester.pump();
    expect(find.byIcon(Icons.radio_button_checked), findsNothing);
    await tester.tap(find.text('Read the log once'));
    await tester.pump();
    expect(find.byIcon(Icons.radio_button_checked), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('question-answer')));
    await _settle(tester);
    expect(answers(), 1);
    expect(client.bodies['POST /sessions/c1/answer'], {
      'request': 'r1',
      'answers': {
        'q1': ['Read the log once'],
      },
    });
  });

  testWidgets('a chat stopped at its limit can wait for the refresh', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..extra = {'status': 'idle'}
      ..items = [
        {'id': 'e1', 'kind': 'error', 'text': "You've hit your session limit"},
      ];
    await _pump(tester, client);
    await tester.tap(find.byKey(const ValueKey('chat-error-wait')));
    await _settle(tester);
    expect(client.bodies['POST /sessions/c1/config'], {'wait_quota': true});
    await tester.pumpWidget(const SizedBox());

    // Waiting shows without Loop too, and can be stopped there.
    final waits = FakeRequestsClient()
      ..extra = {
        'status': 'idle',
        'wait_quota': true,
        'quota_wait': DateTime.now()
            .add(const Duration(minutes: 2))
            .millisecondsSinceEpoch,
      }
      ..items = client.items;
    await _pump(tester, waits);
    expect(find.byKey(const ValueKey('chat-error-wait')), findsNothing);
    expect(find.textContaining('Waiting for quota'), findsOneWidget);
    await tester.tap(find.text('Stop waiting'));
    await _settle(tester);
    expect(waits.bodies['POST /sessions/c1/config'], {'wait_quota': false});
  });

  testWidgets('the sign-ins sheet has its own switch for one sign-in', (
    tester,
  ) async {
    Map<String, dynamic>? saved;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () async =>
                  saved = await showModalBottomSheet<Map<String, dynamic>>(
                    context: context,
                    isScrollControlled: true,
                    builder: (_) => const SigninsSheet(
                      info: {'provider': 'claude', 'account': 'ch'},
                      targets: [
                        {'provider': 'claude', 'account': 'ch', 'name': 'ch'},
                      ],
                    ),
                  ),
              child: const Text('open'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    final wait = find.byKey(const ValueKey('signins-wait-quota'));
    await tester.ensureVisible(wait);
    await tester.tap(wait);
    await tester.pumpAndSettle();
    await tester.ensureVisible(find.byKey(const ValueKey('signins-save')));
    await tester.tap(find.byKey(const ValueKey('signins-save')));
    await tester.pumpAndSettle();
    expect(saved?['wait_quota'], true);
    expect(saved?['failover'], false);
  });

  testWidgets('the countdown goes on when the agent did not hear', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..offline = true
      ..items = [fakeAsk()];
    await _pump(tester, client);
    await tester.tap(find.textContaining('Auto-answer in'));
    await _settle(tester);
    expect(find.textContaining('Auto-answer in'), findsOneWidget);
  });

  testWidgets('a held question and one without a timer', (tester) async {
    await _pump(tester, FakeRequestsClient()..items = [fakeAsk(held: true)]);
    expect(find.text('Waits for you'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    final none = fakeAsk();
    ((none['request'] as Map)).remove('answer_at');
    await _pump(tester, FakeRequestsClient()..items = [none]);
    expect(find.text('Waits for you'), findsNothing);
    expect(find.textContaining('Auto-answer'), findsNothing);
  });

  testWidgets('an answered question keeps what was asked', (tester) async {
    final it = fakeAsk();
    (it['request'] as Map)
      ..['state'] = 'answered'
      ..['answer'] = 'Read the log once';
    await _pump(tester, FakeRequestsClient()..items = [it]);
    expect(find.text('$fakeQuestion → Read the log once'), findsOneWidget);
  });

  testWidgets('wide: requests stand beside the chat and can be closed', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..extra = {'requests': fakeRequestCounts};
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
    final client = FakeRequestsClient()
      ..extra = {'requests': fakeRequestCounts};
    await _pump(tester, client);
    expect(find.byKey(const ValueKey('requests-panel')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('chat-requests')));
    await _settle(tester);
    expect(find.byKey(const ValueKey('requests-panel')), findsOneWidget);
    await tester.tap(find.text('Fix the update prompt'));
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

  testWidgets('a reopened request comes first, with its number', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..extra = {'requests': fakeRequestCounts};
    client.list = [
      ...client.list,
      {
        'id': 33,
        'title': 'Recommend the context size',
        'status': 'pending',
        'reopened': 9,
      },
    ];
    await _pump(tester, client, width: 1300);
    expect(client.queries['GET /sessions/c1/requests'], {'panel': '1'});
    expect(find.text('Reopened'), findsOneWidget);
    // Agents name a request by its number, so every row shows it.
    for (final n in ['#2', '#3', '#4', '#33']) {
      expect(find.text(n), findsOneWidget);
    }
    expect(
      tester.getTopLeft(find.text('#33')).dy,
      lessThan(tester.getTopLeft(find.text('#4')).dy),
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('a failed read is tried again', (tester) async {
    final client = FakeRequestsClient()
      ..extra = {'requests': fakeRequestCounts}
      ..failReads = 2;
    client.list = [
      {'id': 5, 'title': 'Added while offline', 'status': 'pending'},
    ];
    await _pump(tester, client, width: 1300);
    expect(find.textContaining('Could not read the requests'), findsOneWidget);
    expect(find.text('Added while offline'), findsNothing);
    await tester.pump(const Duration(seconds: 2));
    await tester.pump(const Duration(seconds: 4));
    await _settle(tester);
    expect(find.text('Added while offline'), findsOneWidget);
    expect(find.textContaining('Could not read'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a request that needs me is answered in the panel', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..extra = {'requests': fakeRequestCounts};
    await _pump(tester, client, width: 1300);
    // The whole question shows without opening the row.
    final q = find.textContaining('May I push the new version');
    expect(tester.widget<Text>(q).maxLines, isNull);
    // The connection drops: it still needs me, with its answers.
    client.offline = true;
    await tester.tap(find.text('Yes, push it'));
    await _settle(tester);
    expect(find.textContaining('Could not send your answer'), findsOneWidget);
    expect(find.text('Needs you'), findsOneWidget);
    expect(client.list[2]['status'], 'blocked');
    expect(client.list[2]['options'], ['Yes, push it', 'Not now']);
    client.offline = false;
    await tester.tap(find.text('Yes, push it'));
    await _settle(tester);
    expect(client.bodies['POST /sessions/c1/prompt'], {
      'text': 'About request #3 (Fix the update prompt): Yes, push it',
    });
    expect(client.list[2]['status'], 'pending');
    expect(
      '${client.list[2]['note']}',
      startsWith('Answer: Yes, push it\nMay I push'),
    );
    expect(find.text('Needs you'), findsNothing);
    expect(find.textContaining('Could not send'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('answer in Quick Chat refreshes the Requests side panel', (
    tester,
  ) async {
    final events = Completer<dynamic>();
    final question = fakeAsk(held: true);
    final client = FakeRequestsClient()
      ..extra = {'requests': fakeRequestCounts, 'quick': true}
      ..items = [question]
      ..nextEvents = events;
    await _pump(tester, client, width: 1300);
    final panel = find.byKey(const ValueKey('requests-panel'));
    final needsYou = find.descendant(
      of: panel,
      matching: find.text('Needs you'),
    );
    expect(needsYou, findsOneWidget);

    await tester.tap(find.text('Read the log once'));
    await tester.tap(find.byKey(const ValueKey('question-answer')));
    await _settle(tester);
    expect(client.calls, contains('POST /sessions/c1/answer'));

    client.list = [
      for (final r in client.list)
        if (r['id'] == 3)
          {...r, 'status': 'pending', 'note': 'Answer: Read the log once'}
        else
          r,
    ];
    events.complete({
      'seq': 6,
      'info': {
        ...client.info,
        'requests': {...fakeRequestCounts, 'rev': 2, 'blocked': 0},
      },
      'items': [
        {
          ...question,
          'request': {
            ...question['request'] as Map,
            'state': 'answered',
            'answer': 'Read the log once',
          },
        },
      ],
    });
    await _settle(tester);
    expect(panel, findsOneWidget);
    expect(needsYou, findsNothing);
    expect(find.text('Fix the update prompt'), findsOneWidget);
  });

  testWidgets('phone: my own answer to a request', (tester) async {
    final client = FakeRequestsClient()
      ..extra = {'requests': fakeRequestCounts};
    await _pump(tester, client);
    await tester.tap(find.byKey(const ValueKey('chat-requests')));
    await _settle(tester);
    // The box stays above the keyboard.
    tester.view.viewInsets = const FakeViewPadding(bottom: 300);
    await _settle(tester);
    final box = find.byKey(const ValueKey('request-answer-3'));
    await tester.ensureVisible(box);
    await tester.pump();
    expect(tester.getBottomLeft(box).dy, lessThan(500));
    await tester.enterText(box, 'Only after the tests pass');
    await tester.tap(find.byTooltip('Send your answer to the agent'));
    await _settle(tester);
    expect(client.bodies['POST /sessions/c1/prompt'], {
      'text':
          'About request #3 (Fix the update prompt): Only after the tests pass',
    });
    expect(tester.takeException(), isNull);
  });

  Map<String, dynamic> counts({int open = 3, int answers = 2, int rev = 1}) => {
    ...fakeRequestCounts,
    'open': open,
    'answers': answers,
    'rev': rev,
  };

  testWidgets('answers stand below the requests and open in full', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..extra = {'requests': counts()}
      ..answers = fakeAnswers();
    await _pump(tester, client, width: 1300);
    final heading = find.byKey(const ValueKey('answers-heading'));
    expect(
      tester.getTopLeft(heading).dy,
      greaterThan(
        tester.getTopLeft(find.byKey(const ValueKey('requests-finished'))).dy,
      ),
    );
    // The newest first, each with its number and the beginning of its answer.
    expect(
      tester.getTopLeft(find.byKey(const ValueKey('answer-2'))).dy,
      lessThan(tester.getTopLeft(find.byKey(const ValueKey('answer-1'))).dy),
    );
    expect(find.text('No. Covey restarts itself.'), findsOneWidget);
    expect(find.textContaining('No. Only the Agents program'), findsOneWidget);
    // Offline, it says so and closes, so that a tap tries again.
    client.failAnswer = true;
    final row = find.textContaining('Must Covey be rebuilt');
    await tester.ensureVisible(row);
    await tester.pump();
    await tester.tap(row);
    await _settle(tester);
    expect(find.textContaining('Could not read the answer'), findsOneWidget);
    expect(find.byKey(const ValueKey('answer-mention-2')), findsNothing);
    client.failAnswer = false;
    await tester.ensureVisible(row);
    await tester.pump();
    await tester.tap(row);
    await _settle(tester);
    expect(find.textContaining('Could not read the answer'), findsNothing);
    expect(
      find.textContaining('keeps running', findRichText: true),
      findsOneWidget,
    );
    final mention = find.byKey(const ValueKey('answer-mention-2'));
    await tester.ensureVisible(mention);
    await tester.pump();
    await tester.tap(mention);
    await _settle(tester);
    expect(
      tester.widget<TextField>(find.byType(TextField).last).controller!.text,
      endsWith(
        'answer #2 (Must Covey be rebuilt when only the Agents add-on changes?) ',
      ),
    );
    final remove = find.byKey(const ValueKey('answer-remove-2'));
    await tester.ensureVisible(remove);
    await tester.pump();
    await tester.tap(remove);
    await _settle(tester);
    expect(find.text('Remove this answer?'), findsOneWidget);
    await tester.tap(find.widgetWithText(FilledButton, 'Remove'));
    await _settle(tester);
    expect(client.bodies['POST /sessions/c1/answers'], {
      'id': 2,
      'remove': true,
    });
    expect(find.byKey(const ValueKey('answer-2')), findsNothing);
    expect(find.byKey(const ValueKey('answer-1')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a new answer opens by itself in the panel', (tester) async {
    final events = Completer<dynamic>();
    final client = FakeRequestsClient()
      ..extra = {'requests': counts(answers: 1)}
      ..answers = [fakeAnswers().first]
      ..nextEvents = events;
    await _pump(tester, client, width: 1300);
    expect(find.byKey(const ValueKey('answer-mention-1')), findsNothing);
    client.answers = fakeAnswers();
    events.complete({
      'seq': 6,
      'info': {...client.info, 'requests': counts(rev: 2)},
      'items': <Map<String, dynamic>>[],
    });
    await _settle(tester);
    expect(find.byKey(const ValueKey('answer-mention-2')), findsOneWidget);
    expect(
      find.textContaining('keeps running', findRichText: true),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('phone: answers alone have their chip and sheet', (tester) async {
    final client = FakeRequestsClient()
      ..extra = {'requests': counts(open: 0)}
      ..list = []
      ..answers = fakeAnswers();
    await _pump(tester, client);
    expect(find.text('2 answers'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('chat-requests')));
    await _settle(tester);
    await tester.tap(find.textContaining('Does the laptop need a restart'));
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('answer-mention-1')));
    await _settle(tester);
    expect(find.byKey(const ValueKey('requests-panel')), findsNothing);
    expect(
      tester.widget<TextField>(find.byType(TextField).first).controller!.text,
      endsWith('answer #1 (Does the laptop need a restart after an update?) '),
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('@ offers saved answers', (tester) async {
    final client = FakeRequestsClient()
      ..extra = {'requests': counts()}
      ..answers = fakeAnswers();
    await _pump(tester, client);
    await tester.enterText(find.byType(TextField).first, 'see @rebuilt');
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('mention-answer-2')));
    await tester.pump();
    expect(
      tester.widget<TextField>(find.byType(TextField).first).controller!.text,
      contains('see answer #2 (Must Covey'),
    );
  });

  testWidgets('@ offers requests before files', (tester) async {
    final client = FakeRequestsClient()
      ..extra = {'requests': fakeRequestCounts};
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
    await _pump(tester, FakeRequestsClient(), width: 1300);
    expect(find.byKey(const ValueKey('chat-requests')), findsNothing);
    expect(find.byKey(const ValueKey('requests-panel')), findsNothing);
  });

  testWidgets('auto-compact size for the chat and for its profile', (
    tester,
  ) async {
    final client = FakeRequestsClient();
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
