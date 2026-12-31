// Tests Markdown detection and rendered Markdown display for user prompts, queued prompts, and agent question prompts at 360 dp portrait and desktop widths.

import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_requests.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/features/chat/markdown.dart';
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
  chatRequestsPanel.value = false;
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

void main() {
  test('looksLikeMarkdown detects Markdown syntax without false positives', () {
    expect(looksLikeMarkdown('Please fix **this** now'), isTrue);
    expect(looksLikeMarkdown('Use *italic* or ~~strike~~'), isTrue);
    expect(looksLikeMarkdown('Check `app/lib/main.dart`'), isTrue);
    expect(looksLikeMarkdown('# Plan\n- First item\n- Second item'), isTrue);
    expect(looksLikeMarkdown('> Quoted prompt'), isTrue);
    expect(looksLikeMarkdown('```dart\nvoid main() {}\n```'), isTrue);
    expect(looksLikeMarkdown('Read [the guide](https://example.com)'), isTrue);

    expect(looksLikeMarkdown('OK fix #24,25 and 26 and release'), isFalse);
    expect(looksLikeMarkdown('check foo_bar_baz and a_b'), isFalse);
    expect(looksLikeMarkdown('2 * 3 * 4 = 24'), isFalse);
    expect(looksLikeMarkdown('line 1\nline 2\nline 3'), isFalse);
    expect(looksLikeMarkdown('https://example.com/status'), isFalse);
    expect(looksLikeMarkdown('   '), isFalse);
  });

  testWidgets('Markdown user prompts render in MarkdownView without raw symbols at 360 dp', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..items = [
        {
          'id': 'u-md',
          'kind': 'user',
          'text':
              '## Fixes\n- **PIN beep** on `credential_check`\n- Render *Markdown* prompts',
        },
        {
          'id': 'u-plain',
          'kind': 'user',
          'text': 'OK fix #24,25 and 26\nthen release',
        },
        {
          'id': 'u-queued',
          'kind': 'user',
          'queued': true,
          'text': '**Urgent:** check `secrets.go` next',
        },
        {
          'id': 'ask-md',
          'kind': 'request',
          'request': {
            'id': 'ask-md',
            'kind': 'question',
            'state': 'open',
            'title': 'Confirm',
            'questions': [
              {
                'id': 'q1',
                'header': 'Release',
                'question': 'Should I publish **v0.3.31** using `release_local.sh`?',
                'options': [
                  {'label': 'Yes'},
                  {'label': 'Wait'},
                ],
              },
            ],
          },
        },
      ];

    await _pump(tester, client, width: 360);

    // Markdown user prompt renders in MarkdownView without literal ** or ## markers.
    expect(find.byKey(const ValueKey('user-md-u-md')), findsOneWidget);
    expect(find.textContaining('**PIN beep**', findRichText: true), findsNothing);
    expect(find.textContaining('PIN beep', findRichText: true), findsOneWidget);
    expect(find.textContaining('Fixes', findRichText: true), findsOneWidget);

    // Plain user prompt stays plain Text (not MarkdownView) and keeps its newline.
    expect(find.byKey(const ValueKey('user-md-u-plain')), findsNothing);
    expect(find.text('OK fix #24,25 and 26\nthen release'), findsOneWidget);

    // Queued Markdown prompt strips raw ** markers.
    expect(find.byKey(const ValueKey('queued-u-queued')), findsOneWidget);
    expect(find.textContaining('**Urgent:**', findRichText: true), findsNothing);
    expect(find.textContaining('Urgent:', findRichText: true), findsOneWidget);

    // Open question prompt with Markdown renders inside MarkdownView without raw **.
    final qFinder = find.byKey(const ValueKey('question-text'));
    expect(qFinder, findsOneWidget);
    expect(tester.widget(qFinder), isA<MarkdownView>());
    expect(find.textContaining('**v0.3.31**', findRichText: true), findsNothing);
    expect(find.textContaining('v0.3.31', findRichText: true), findsOneWidget);

    expect(tester.takeException(), isNull);
  });

  testWidgets('short Markdown user bubble stays compact on desktop width', (
    tester,
  ) async {
    final client = FakeRequestsClient()
      ..items = [
        {
          'id': 'u-short',
          'kind': 'user',
          'text': 'Fix **#24**',
        },
      ];
    await _pump(tester, client, width: 1300);

    final bubble = tester.renderObject<RenderBox>(
      find.byKey(const ValueKey('user-u-short')),
    );
    expect(
      bubble.size.width,
      lessThan(220),
      reason: 'shrinkWrap keeps short Markdown bubbles compact instead of stretching to 560 dp',
    );
    expect(tester.takeException(), isNull);
  });
}
