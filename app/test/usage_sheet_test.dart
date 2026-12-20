// The chat's Usage sheet shows its tokens (input split into cache reads, cache writes and new, output and cost), context up to the auto-compact point, merged limits and the header rings.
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
    expect(find.text('1M'), findsOneWidget);
    expect(find.text('83%'), findsOneWidget);
    expect(find.text('150k'), findsOneWidget);
    expect(find.text('50k'), findsOneWidget); // new input
    expect(find.text('12k'), findsOneWidget);
    expect(find.text('US\$1.23'), findsOneWidget);
    expect(find.text('50k of 1M tokens'), findsOneWidget);
    expect(find.text('5% used'), findsOneWidget);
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
    'sidebar panel: context up to auto-compact, limits with resets, tokens',
    (tester) async {
      final resets =
          DateTime.now()
              .add(const Duration(hours: 2, minutes: 5, seconds: 30))
              .millisecondsSinceEpoch ~/
          1000;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SizedBox(
              width: 300,
              child: ChatUsagePanel(
                info: {
                  'provider': 'claude',
                  'account': 'me@example.com',
                  'usage': {
                    'context_used': 34000,
                    'context_size': 1000000,
                    'context_compact_at': 400000,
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
              ),
            ),
          ),
        ),
      );
      expect(find.text('9% used · 34k / 400k'), findsOneWidget);
      expect(find.text('38% used · ↻ 2h 05m'), findsOneWidget);
      expect(find.text('Weekly'), findsOneWidget);
      expect(find.text('75% used'), findsOneWidget);
      expect(
        find.text('100k in · 21k out · 900k cache read · \$2.50'),
        findsOneWidget,
      );
      expect(find.byIcon(Icons.compress), findsNothing);
    },
  );

  testWidgets('context counts up to the agent\'s auto-compact point', (
    tester,
  ) async {
    await tester.pumpWidget(
      const MaterialApp(
        home: Scaffold(
          body: SingleChildScrollView(
            child: UsageSheet(
              limits: [],
              usage: {
                'context_used': 234000,
                'context_size': 1000000,
                'context_compact_at': 400000,
              },
            ),
          ),
        ),
      ),
    );
    // Like the CLIs: 234k of a 400k auto-compact point is 59% used, not 23% of 1M.
    expect(find.text('59% used'), findsOneWidget);
    expect(
      find.text(
        '234k of 400k tokens; the agent compacts by itself at 400k (1M window)',
      ),
      findsOneWidget,
    );
  });

  test('a chat\'s limits: its sign-in\'s readout over its own report', () {
    final merged = chatLimitsOf(
      {
        'limits': [
          {'window': '5h', 'used_percent': 50},
        ],
        'account_limits': [
          {'window': '5h', 'used_percent': 10},
          {'window': 'week', 'used_percent': 26},
        ],
      },
      [
        {'window': 'month', 'used_percent': 3},
      ],
    );
    expect(
      {for (final l in merged) l['window']: l['used_percent']},
      {'month': 3, '5h': 10, 'week': 26},
    );
    expect(chatLimitsOf({}), isEmpty);
  });

  test(
    'composer uses the resolved model and preserves account-wide limits',
    () {
      const limits = <Map>[
        {'window': 'day'},
        {'window': 'week · Gemini'},
        {'window': 'week · Argon'},
        {'window': 'week · other models'},
        {'window': '5h · Opus'},
      ];
      Iterable<Object?> windows(String model, {String? resolved}) =>
          chatModelLimits({
            'model': model,
            'resolved_model': ?resolved,
          }, limits).map((l) => l['window']);

      expect(windows('default', resolved: 'Gemini-4-Neon'), [
        'day',
        'week · Gemini',
      ]);
      expect(windows('argon'), ['day', 'week · Argon']);
      expect(windows('claude-opus'), [
        'day',
        'week · other models',
        '5h · Opus',
      ]);
      expect(windows('default'), ['day']);
    },
  );

  testWidgets('a usage ring shows its number and caption', (tester) async {
    await tester.pumpWidget(
      const MaterialApp(
        home: Scaffold(
          body: Center(
            child: UsageRing(
              left: 74,
              label: '74',
              caption: 'wk',
              color: Colors.green,
            ),
          ),
        ),
      ),
    );
    expect(find.text('74'), findsOneWidget);
    expect(find.text('wk'), findsOneWidget);
  });
}
