/// Token counts and running time read like the agents' own CLIs.
library;

import 'package:covey/features/chat/chat_usage_panel.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('token counts print like the CLIs', () {
    expect(chatTokens(980), '980');
    expect(chatTokens(9560), '9.6k');
    expect(chatTokens(19000), '19k');
    expect(chatTokens(94200), '94.2k');
    expect(chatTokens(367000), '367k');
    expect(chatTokens(1240000), '1.2M');
  });

  test('each agent reports tokens in its own terms', () {
    // Claude Code /cost: input, output, cache read, cache write, cost.
    expect(
      chatTokenLine({
        'provider': 'claude',
        'usage': {
          'input_tokens': 29279, // 2 new + 9560 read + 19717 written
          'cache_read_tokens': 9560,
          'cache_write_tokens': 19717,
          'output_tokens': 4,
          'cost_usd': 0.0040412,
        },
      }),
      r'2 in · 4 out · 9.6k cache read · 19.7k cache write · $0.004',
    );
    // Codex "Token usage": total without cached input, cached apart, reasoning apart.
    expect(
      chatTokenLine({
        'provider': 'codex',
        'usage': {
          'input_tokens': 60000,
          'cache_read_tokens': 50000,
          'output_tokens': 2345,
          'reasoning_tokens': 1000,
        },
      }),
      'total 12.3k · in 10k (+50k cached) · out 2.3k (reasoning 1k)',
    );
    expect(
      chatTokenLine({
        'provider': 'agy',
        'usage': {
          'input_tokens': 40000,
          'cache_read_tokens': 10000,
          'output_tokens': 500,
        },
      }),
      'in 40k · cached 10k (25%) · out 500',
    );
  });

  test('running time adds the turn at work', () {
    final now = DateTime.fromMillisecondsSinceEpoch(10 * 60 * 1000);
    final d = chatWorked({
      'worked_ms': 65 * 60 * 1000,
      'turn_started': now.millisecondsSinceEpoch - 2 * 60 * 1000,
    }, now);
    expect(chatDuration(d), '1h 7m');
    expect(chatDuration(const Duration(seconds: 260)), '4m 20s');
    expect(chatDuration(const Duration(seconds: 45)), '45s');
  });
}
