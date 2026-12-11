// Tests for the live working line: text per agent, ticking time, token counts and the glyph animation.
import 'package:covey/features/chat/working_line.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  test('working text: activity or verb, elapsed time and turn tokens', () {
    final now = DateTime.fromMillisecondsSinceEpoch(1_000_000_000);
    final started = now.subtract(const Duration(minutes: 16, seconds: 19));
    expect(
      workingText({
        'provider': 'claude',
        'turn_started': started.millisecondsSinceEpoch,
        'turn_tokens': 84321,
      }, now),
      matches(RegExp(r'^\w+… \(16m 19s · ↓ 84\.3k tokens\)$')),
    );
    expect(
      workingText({
        'provider': 'codex',
        'activity': 'Running cargo test',
        'turn_started': now.millisecondsSinceEpoch - 5000,
      }, now),
      'Running cargo test… (5s)',
    );
    expect(
      workingText({'provider': 'agy', 'activity': 'Reading…'}, now),
      'Reading…',
    );
    // Claude shows its terminal's verbs, not its generic activity.
    final claude = workingText({
      'provider': 'claude',
      'activity': 'Thinking',
      'turn_started': now.millisecondsSinceEpoch - 3000,
    }, now);
    expect(claudeVerbs.any((v) => claude.startsWith('$v… (3s)')), isTrue);
    expect(claudeVerbs, containsAll(['Befuddling', 'Kneading']));
    expect(tokenCount(999), '999');
    expect(tokenCount(1250000), '1.3M');
    expect(framesFor('claude-acp'), framesFor('claude'));
    expect(framesFor('codex'), isNot(framesFor('claude')));
    expect(framesFor('something-new'), isNotEmpty);
  });

  testWidgets('the glyph animates through the agent\'s frames', (tester) async {
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: WorkingLine(
            info: {
              'provider': 'claude',
              'turn_started': DateTime.now().millisecondsSinceEpoch,
              'turn_tokens': 1200,
            },
          ),
        ),
      ),
    );
    String glyph() => (tester.widget<Text>(
      find
          .descendant(
            of: find.byKey(const ValueKey('chat-working-line')),
            matching: find.byType(Text),
          )
          .first,
    )).data!;
    final seen = <String>{glyph()};
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 150));
      seen.add(glyph());
    }
    expect(seen.length, greaterThan(2));
    expect(seen.every(framesFor('claude').contains), isTrue);
    expect(find.textContaining('↓ 1.2k tokens'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
  });
}
