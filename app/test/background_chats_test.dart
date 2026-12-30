// Tests a stuck request's banner (helpers named, Retry now, Stop everything confirmed), background chats' button and sheet, and a question closed without an answer, at phone width.
import 'package:covey/features/chat/background_chats.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'fake_requests_client.dart';

final _opened = <Object?>[];

Future<void> _settle(WidgetTester tester) async {
  for (var i = 0; i < 8; i++) {
    await tester.pump(const Duration(milliseconds: 80));
  }
}

Future<void> _pump(WidgetTester tester, FakeRequestsClient client) async {
  tester.view.physicalSize = const Size(360, 800);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  _opened.clear();
  final t = ChatThread(client, null, 'c1');
  await tester.pumpWidget(
    MaterialApp(
      home: ChatThreadView(
        thread: t,
        hostName: (_) => 'laptop',
        onClose: () {},
        onOpenChat: (i) => _opened.add(i['id']),
      ),
    ),
  );
  await _settle(tester);
  addTearDown(() async {
    await tester.pumpWidget(const SizedBox());
    t.dispose();
  });
}

Finder _key(String k) => find.byKey(ValueKey(k));

void main() {
  test('what still runs is named in plain words', () {
    final info = fakeStuckRequest();
    expect(helpersText(info), '4 helpers, 1 background task');
    expect(alsoStops(info), '4 helpers, 1 background task, 2 background chats');
    expect(helpersText({'background': 1}), '1 background task');
    expect(alsoStops({'background': 0}), '');
    expect(backgroundChatCounts({'children': null}), isNull);
  });

  testWidgets('a stuck request keeps its helpers unless all is stopped', (
    tester,
  ) async {
    final client = FakeRequestsClient()..extra = fakeStuckRequest();
    await _pump(tester, client);
    expect(
      find.text('No answer from the service · retry 2 of 10'),
      findsOneWidget,
    );
    expect(
      find.text('4 helpers, 1 background task still working'),
      findsOneWidget,
    );
    expect(find.byIcon(Icons.wifi_off), findsNothing);
    await tester.tap(_key('chat-agent-retry-now'));
    await _settle(tester);
    expect(client.calls, contains('POST /sessions/c1/retry-now'));

    await tester.tap(_key('chat-agent-retry-stop-all'));
    await _settle(tester);
    expect(
      find.textContaining('4 helpers, 1 background task, 2 background chats'),
      findsOneWidget,
    );
    await tester.tap(find.text('Cancel'));
    await _settle(tester);
    expect(client.calls, isNot(contains('POST /sessions/c1/stop-all')));
    await tester.tap(_key('chat-agent-retry-stop-all'));
    await _settle(tester);
    await tester.tap(_key('stop-everything'));
    await _settle(tester);
    expect(client.calls, contains('POST /sessions/c1/stop-all'));
    expect(client.calls, isNot(contains('POST /sessions/c1/cancel')));
    expect(tester.takeException(), isNull);
  });

  testWidgets('without helpers the banner only offers Retry now', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..extra = {'status': 'working', 'agent_retry': 1, 'agent_retry_max': 10};
    await _pump(tester, client);
    expect(_key('chat-agent-retry-now'), findsOneWidget);
    expect(_key('chat-agent-retry-stop-all'), findsNothing);
    expect(_key('chat-background-chats'), findsNothing);
    expect(_key('chat-context'), findsOneWidget);
  });

  testWidgets('one helper stops on its own', (tester) async {
    final client = FakeRequestsClient()
      ..extra = {'status': 'working'}
      ..items = [
        {
          'id': 't-1',
          'kind': 'tool',
          'tool': {'title': 'Agent: map', 'kind': 'agent', 'status': 'done'},
          'agent': {'status': 'running', 'background': true, 'task': 'a1'},
        },
      ];
    await _pump(tester, client);
    expect(tester.getSize(_key('running-stop-a1')).width, 40);
    await tester.tap(_key('running-stop-a1'));
    await _settle(tester);
    expect(client.calls, contains('POST /sessions/c1/tasks/a1/stop'));
  });

  testWidgets('background chats open from the app bar, stay or go', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..extra = {
        'children': {'total': 3, 'working': 1, 'waiting': 1},
      }
      ..background = fakeBackgroundChats();
    await _pump(tester, client);
    // At most three buttons beside the menu; the third moved into it.
    expect(_key('chat-context'), findsNothing);
    await tester.tap(_key('chat-menu'));
    await tester.pumpAndSettle();
    expect(_key('menu-instructions'), findsOneWidget);
    expect(_key('menu-stop-all'), findsOneWidget);
    await tester.tapAt(const Offset(5, 780));
    await tester.pumpAndSettle();

    await tester.tap(_key('chat-background-chats'));
    await _settle(tester);
    expect(find.textContaining('Working · Codex · work'), findsOneWidget);
    expect(
      find.textContaining('Waiting for you · Antigravity'),
      findsOneWidget,
    );
    expect(find.textContaining('Finished · Claude Code'), findsOneWidget);

    await tester.tap(_key('background-chat-menu-b-3'));
    await _settle(tester);
    await tester.tap(find.text('Keep as normal chat'));
    await _settle(tester);
    expect(client.calls, contains('POST /sessions/b-3/keep'));
    expect(_key('background-chat-b-3'), findsNothing);

    await tester.tap(_key('background-chat-menu-b-2'));
    await _settle(tester);
    await tester.tap(find.text('Delete'));
    await _settle(tester);
    expect(find.textContaining('“Review the texts”'), findsOneWidget);
    await tester.tap(_key('background-chat-delete'));
    await _settle(tester);
    expect(client.calls, contains('DELETE /sessions/b-2'));
    expect(_key('background-chat-b-2'), findsNothing);

    await tester.tap(_key('background-chat-b-1'));
    await _settle(tester);
    expect(_opened, ['b-1']);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a background chat leads back and can be kept', (tester) async {
    final client = FakeRequestsClient()..extra = {'parent': 'p1'};
    await _pump(tester, client);
    await tester.tap(_key('chat-parent'));
    expect(_opened, ['p1']);
    await tester.tap(_key('chat-menu'));
    await tester.pumpAndSettle();
    await tester.tap(_key('menu-keep'));
    await _settle(tester);
    expect(client.calls, contains('POST /sessions/c1/keep'));
  });

  testWidgets('a question closed without an answer never reads as answered', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..items = [
        for (final (id, state, answer) in [
          ('r1', 'dismissed', ''),
          ('r2', 'answered', ''),
          ('r3', 'answered', 'Yes'),
        ])
          {
            'id': id,
            'kind': 'request',
            'request': {
              'kind': 'question',
              'title': 'Key',
              'state': state,
              'answer': answer,
              'questions': [
                {'id': 'q', 'question': 'Question $id?'},
              ],
            },
          },
      ];
    await _pump(tester, client);
    expect(
      find.text('Question r1? (closed without an answer)'),
      findsOneWidget,
    );
    expect(
      find.text('Question r2? (closed without an answer)'),
      findsOneWidget,
    );
    expect(find.text('Question r3? → Yes'), findsOneWidget);
  });
}
