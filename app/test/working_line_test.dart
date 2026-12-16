// Tests for the live working line: verbs for every agent, the command line, ticking time, token counts and the glyph animation.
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
    // Codex and Antigravity get the same verbs; what they run goes on its own line.
    final codex = {
      'provider': 'codex',
      'activity': '/usr/bin/bash -lc "cargo test\nmore"',
      'turn_started': now.millisecondsSinceEpoch - 5000,
    };
    expect(
      claudeVerbs.any((v) => workingText(codex, now) == '$v… (5s)'),
      isTrue,
    );
    expect(workingActivity(codex), 'cargo test');
    expect(
      claudeVerbs.map((v) => '$v…'),
      contains(workingText({'provider': 'agy', 'activity': 'Reading'}, now)),
    );
    expect(workingActivity({'provider': 'claude', 'activity': 'Thinking'}), '');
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

  test('a command shows without the shell that runs it', () {
    expect(
      bareCommand('/usr/bin/bash -lc "sed -n \'52,110p\' lib/chat.dart"'),
      "sed -n '52,110p' lib/chat.dart",
    );
    expect(bareCommand("bash -lc 'dart format lib'"), 'dart format lib');
    expect(bareCommand('ls -la'), 'ls -la');
  });

  testWidgets('a long Codex command keeps the time and tokens visible', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 640);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final now = DateTime.now();
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: WorkingLine(
            info: {
              'provider': 'codex',
              'activity': '/usr/bin/bash -lc "cat > server_test.go <<\'EOF\' and a great deal more text"',
              'turn_started': now
                  .subtract(const Duration(minutes: 3))
                  .millisecondsSinceEpoch,
              'turn_tokens': 19250,
            },
          ),
        ),
      ),
    );
    await tester.pump();
    final stats = tester.widget<Text>(
      find.byKey(const ValueKey('chat-working-stats')),
    );
    expect(stats.data, contains('↓ 19.3k tokens'));
    final box = tester.getRect(
      find.byKey(const ValueKey('chat-working-stats')),
    );
    expect(box.right, lessThanOrEqualTo(360));
    expect(
      tester
          .widget<Text>(find.byKey(const ValueKey('chat-working-activity')))
          .data,
      startsWith('cat > server_test.go'),
    );
    expect(
      tester.widget<Text>(find.byKey(const ValueKey('chat-working-text'))).data,
      endsWith('…'),
    );
  });

  test('background summary names each task and how long it ran', () {
    final now = DateTime.utc(2026, 12, 16, 10);
    expect(backgroundSummary({'background': 1}, now), '1 background task running');
    expect(
      backgroundSummary({
        'background': 2,
        'background_tasks': [
          {
            'name': 'sound agent',
            'since': now
                .subtract(const Duration(minutes: 12))
                .millisecondsSinceEpoch,
          },
          {'name': 'build'},
        ],
      }, now),
      startsWith('2 background tasks running: sound agent 12'),
    );
  });
}
