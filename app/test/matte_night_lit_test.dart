import 'package:covey/features/appearance.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('only some flowers carry their own light at night, stably', () {
    final items = defaultMatteItems();
    final flowers = items.where((i) => i.kind != 'bird').toList();
    final lit = matteLitFlowers(items);
    expect(lit, isNotEmpty);
    expect(lit.every((i) => i.kind != 'bird'), isTrue);
    if (flowers.length >= 3) {
      expect(lit.length, lessThan(flowers.length), reason: 'some stay dark');
    }
    expect(matteLitFlowers(items), lit, reason: 'same choice every time');
  });

  test('a single flower is lit rather than none', () {
    final one = defaultMatteItems()
        .where((i) => i.kind != 'bird')
        .take(1)
        .toList();
    expect(matteLitFlowers(one), hasLength(one.isEmpty ? 0 : 1));
  });

  test('larger meadows light about a third', () {
    final base = defaultMatteItems().firstWhere((i) => i.kind != 'bird');
    final many = [
      for (var i = 0; i < 60; i++)
        base.copyWith(x: (i % 10) / 10, y: (i ~/ 10) / 6),
    ];
    final n = matteLitFlowers(many).length;
    expect(n, inInclusiveRange(10, 32));
  });
}
