// The chat's Usage sheet shows its tokens: input split into cache reads, cache writes and new, output and cost.
import 'package:covey/features/chat/chat_controls.dart';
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
        home: Scaffold(body: UsageSheet(limits: [], usage: {})),
      ),
    );
    expect(find.text('Tokens in this chat'), findsNothing);
  });
}
