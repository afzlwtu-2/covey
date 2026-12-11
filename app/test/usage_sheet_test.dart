// The chat's Usage sheet shows its tokens: input split into cache reads, cache writes and new, output and cost.
import 'package:covey/features/chat/chat_controls.dart';
import 'package:covey/features/chat/chat_usage_panel.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  testWidgets('usage shows cached tokens and cost', (tester) async {
    await tester.pumpWidget(
      const MaterialApp(
        home: Scaffold(
          body: SingleChildScrollView(
            child: UsageSheet(
              limits: [],
              usage: {
                'input_tokens': 1200000,
                'cache_read_tokens': 1000000,
                'cache_write_tokens': 150000,
                'output_tokens': 12000,
                'cost_usd': 1.234,
                'context_used': 50000,
                'context_size': 1000000,
              },
            ),
          ),
        ),
      ),
    );
    expect(find.text('Tokens in this chat'), findsOneWidget);
    expect(find.text('1.2M'), findsOneWidget);
    expect(find.text('1.0M'), findsOneWidget);
    expect(find.text('83%'), findsOneWidget);
    expect(find.text('150k'), findsOneWidget);
    expect(find.text('50k'), findsOneWidget); // new input
    expect(find.text('12k'), findsOneWidget);
    expect(find.text('US\$1.23'), findsOneWidget);
    expect(find.text('50k of 1.0M tokens used'), findsOneWidget);
  });

  testWidgets('no tokens yet: no token rows', (tester) async {
    await tester.pumpWidget(
      const MaterialApp(
        home: Scaffold(
          body: UsageSheet(limits: [], usage: {}),
        ),
      ),
    );
    expect(find.text('Tokens in this chat'), findsNothing);
  });

  testWidgets(
    'sidebar panel: context of the window, limits with resets, tokens',
    (tester) async {
      final resets =
          DateTime.now()
              .add(const Duration(hours: 2, minutes: 5, seconds: 30))
              .millisecondsSinceEpoch ~/
          1000;
      bool? next;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SizedBox(
              width: 300,
              child: ChatUsagePanel(
                info: {
                  'provider': 'claude',
                  'account': 'me@example.com',
                  'compact_at': 97,
                  'usage': {
                    'context_used': 34000,
                    'context_size': 200000,
                    'input_tokens': 1000000,
                    'cache_read_tokens': 900000,
                    'output_tokens': 21000,
                    'cost_usd': 2.5,
                  },
                },
                limits: [
                  {'window': '5h', 'used_percent': 38, 'resets_at': resets},
                  {'window': 'week', 'used_percent': 75},
                ],
                onCompactNext: (on) => next = on,
              ),
            ),
          ),
        ),
      );
      expect(find.text('34k / 200k · compacts at 97%'), findsOneWidget);
      expect(find.text('62% left · ↻ 2h 05m'), findsOneWidget);
      expect(find.text('Weekly'), findsOneWidget);
      expect(find.text('25% left'), findsOneWidget);
      expect(
        find.text('in 1.0M (90% cached) · out 21k · US\$2.50'),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('chat-usage-compact-next')));
      expect(next, isTrue);
    },
  );

  testWidgets('compaction controls send the choice', (tester) async {
    final changes = <Map<String, dynamic>>[];
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: SingleChildScrollView(
            child: CompactControls(
              info: const {
                'provider': 'codex',
                'usage': {'context_used': 50000, 'context_size': 100000},
              },
              onConfigure: (c) async => changes.add(c),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.byKey(const ValueKey('compact-next')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('compact-at-97')));
    await tester.pump();
    expect(changes, [
      {'compact_next': true},
      {'compact_at': 97},
    ]);
    expect(
      find.textContaining('47% of the context left until it compacts'),
      findsOneWidget,
    );
  });

  testWidgets('agents that cannot compact show no compaction settings', (
    tester,
  ) async {
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: CompactControls(
            info: const {'provider': 'gemini'},
            onConfigure: (_) async {},
          ),
        ),
      ),
    );
    expect(find.text('Compaction'), findsNothing);
  });
}
