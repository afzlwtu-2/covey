// Tests that animated chat glyphs share one wall-clock-aligned clock, so several on screen advance in the same frame, and that it stops when they leave.
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'package:covey/features/chat/provider_mark.dart';

void main() {
  testWidgets('glyphs on screen tick together and stop when gone', (
    tester,
  ) async {
    final phases = <String, List<double>>{'a': [], 'b': []};
    Widget glyph(String id) => ChatGlyphAnimation(
      period: const Duration(milliseconds: 1200),
      builder: (phase) {
        phases[id]!.add(phase);
        return const SizedBox.square(dimension: 10);
      },
    );
    await tester.pumpWidget(
      MaterialApp(home: Row(children: [glyph('a'), glyph('b')])),
    );
    for (var i = 0; i < 8; i++) {
      await tester.pump(const Duration(milliseconds: 125));
    }
    // Both rebuilt on the same ticks with the same phase.
    expect(phases['a']!.length, greaterThan(4));
    expect(phases['a']!.length, phases['b']!.length);
    for (var i = 0; i < phases['a']!.length; i++) {
      expect(phases['a']![i], closeTo(phases['b']![i], 0.02));
    }
    await tester.pumpWidget(const MaterialApp(home: SizedBox()));
    // No timer is left running.
    await tester.pump(const Duration(seconds: 1));
  });

  test('AlignedTimer fires and cancels', () async {
    var n = 0;
    final t = AlignedTimer(const Duration(milliseconds: 20), () => n++);
    for (var i = 0; n < 2 && i < 100; i++) {
      await Future<void>.delayed(const Duration(milliseconds: 50));
    }
    t.cancel();
    final seen = n;
    expect(seen, greaterThanOrEqualTo(2));
    await Future<void>.delayed(const Duration(milliseconds: 60));
    expect(n, seen);
  });
}
