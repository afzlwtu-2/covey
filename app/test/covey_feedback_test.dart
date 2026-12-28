// Tests Covey feedback done/reopen toggles, deletion confirmation, mention action, and @ feedback mentions in chats at 360 dp portrait.
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/features/chat/covey_feedback.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'fake_requests_client.dart';

List<Map<String, dynamic>> _sampleFeedback() => [
  {
    'id': 1,
    'kind': 'bug',
    'title': 'Late ask_user answer does not wake idle chat',
    'detail': 'Answering after turn end left the chat idle.',
    'project': 'gymfi',
    'created': 1700000000000,
    'done': true,
    'resolution': 'Auto-resumes idle chat in 0.3.22',
  },
  {
    'id': 2,
    'kind': 'workflow',
    'title': 'Composer focus drops while typing',
    'detail': 'Status strip rebuilds unmounted the input box.',
    'project': 'covey',
    'created': 1700000010000,
  },
];

Future<void> _settle(WidgetTester tester) async {
  for (var i = 0; i < 6; i++) {
    await tester.pump(const Duration(milliseconds: 80));
  }
}

void main() {
  setUp(CoveyFeedbackScreen.clearCache);
  tearDown(CoveyFeedbackScreen.clearCache);

  testWidgets('feedback screen shows done state, toggles done/reopen, mentions, and deletes', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    String? copied;
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(SystemChannels.platform, (call) async {
          if (call.method == 'Clipboard.setData') {
            copied = (call.arguments as Map)['text'] as String?;
          }
          return null;
        });
    addTearDown(
      () => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null),
    );

    final client = FakeRequestsClient()..feedbackReports = _sampleFeedback();
    final cache = <String?, List<Map<String, dynamic>>>{};

    await tester.pumpWidget(
      MaterialApp(
        home: CoveyFeedbackScreen(
          client: client,
          hosts: const [ChatHost(null, 'This device')],
          cache: cache,
        ),
      ),
    );
    await _settle(tester);

    // Open item appears before done item, and done item shows a Done badge.
    final openY = tester
        .getTopLeft(find.text('Composer focus drops while typing'))
        .dy;
    final doneY = tester
        .getTopLeft(find.text('Late ask_user answer does not wake idle chat'))
        .dy;
    expect(openY, lessThan(doneY));
    expect(find.byKey(const ValueKey('feedback-done-badge-1')), findsOneWidget);
    expect(find.byKey(const ValueKey('feedback-done-badge-2')), findsNothing);

    // Expand the done item to see the resolution note.
    await tester.tap(find.text('Late ask_user answer does not wake idle chat'));
    await _settle(tester);
    expect(
      find.text('Fixed: Auto-resumes idle chat in 0.3.22'),
      findsOneWidget,
    );

    // Mark open item #2 done, then reopen it.
    await tester.tap(find.byKey(const ValueKey('feedback-done-2')));
    await _settle(tester);
    expect(client.bodies['POST /feedback/2'], {'done': true});
    expect(find.byKey(const ValueKey('feedback-done-badge-2')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('feedback-done-2')));
    await _settle(tester);
    expect(client.bodies['POST /feedback/2'], {'done': false});
    expect(find.byKey(const ValueKey('feedback-done-badge-2')), findsNothing);

    // Expand item #2, mention it (copies reference), then delete with confirmation.
    await tester.tap(find.text('Composer focus drops while typing'));
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('feedback-mention-2')));
    await _settle(tester);
    expect(copied, 'feedback #2 (Composer focus drops while typing)');

    await tester.tap(find.byKey(const ValueKey('feedback-delete-2')));
    await _settle(tester);
    expect(find.text('Delete feedback #2?'), findsOneWidget);
    expect(
      find.text(
        '"Composer focus drops while typing" will be removed from Covey feedback.',
      ),
      findsOneWidget,
    );
    await tester.tap(find.text('Cancel'));
    await _settle(tester);
    expect(find.text('Composer focus drops while typing'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('feedback-delete-2')));
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('feedback-delete-confirm-2')));
    await _settle(tester);
    expect(client.calls, contains('DELETE /feedback/2'));
    expect(find.text('Composer focus drops while typing'), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('@ offers open feedback in Covey project chats and inserts mention', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    final client = FakeRequestsClient()
      ..extra = {'cwd': '/home/u/@Projects/mine/covey'}
      ..feedbackReports = _sampleFeedback();
    final thread = ChatThread(client, null, 'c1');
    await tester.pumpWidget(
      MaterialApp(
        home: ChatThreadView(
          thread: thread,
          hostName: (_) => 'laptop',
          onClose: () {},
        ),
      ),
    );
    await _settle(tester);
    addTearDown(() async {
      await tester.pumpWidget(const SizedBox());
      thread.dispose();
    });

    // Bare @ in a Covey project chat offers open feedback #2 (not done #1).
    await tester.enterText(find.byType(TextField).first, 'fix @');
    await _settle(tester);
    expect(find.byKey(const ValueKey('mention-feedback-2')), findsOneWidget);
    expect(find.byKey(const ValueKey('mention-feedback-1')), findsNothing);

    await tester.tap(find.byKey(const ValueKey('mention-feedback-2')));
    await tester.pump();
    expect(
      tester.widget<TextField>(find.byType(TextField).first).controller!.text,
      'fix feedback #2 (Composer focus drops while typing) ',
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('@ in other projects only offers feedback when queried', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    final client = FakeRequestsClient()
      ..extra = {'cwd': '/home/u/other-app'}
      ..feedbackReports = _sampleFeedback();
    final thread = ChatThread(client, null, 'c1');
    await tester.pumpWidget(
      MaterialApp(
        home: ChatThreadView(
          thread: thread,
          hostName: (_) => 'laptop',
          onClose: () {},
        ),
      ),
    );
    await _settle(tester);
    addTearDown(() async {
      await tester.pumpWidget(const SizedBox());
      thread.dispose();
    });

    await tester.enterText(find.byType(TextField).first, '@');
    await _settle(tester);
    expect(find.byKey(const ValueKey('mention-feedback-2')), findsNothing);

    await tester.enterText(find.byType(TextField).first, '@feedback');
    await _settle(tester);
    expect(find.byKey(const ValueKey('mention-feedback-2')), findsOneWidget);
    expect(find.byKey(const ValueKey('mention-feedback-1')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('mention-feedback-1')));
    await tester.pump();
    expect(
      tester.widget<TextField>(find.byType(TextField).first).controller!.text,
      'feedback #1 (Late ask_user answer does not wake idle chat) ',
    );
    expect(tester.takeException(), isNull);
  });
}
