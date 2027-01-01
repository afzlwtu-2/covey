// Checks that list rows keep their place under the pointer and move once it leaves.
import 'package:covey/features/chat/steady_order.dart';
import 'package:flutter/gestures.dart';
import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  testWidgets('rows hold under the mouse, for a touch and until released', (
    tester,
  ) async {
    var released = 0;
    final steady = SteadyOrder(() => released++);
    addTearDown(steady.dispose);
    await tester.pumpWidget(
      MaterialApp(
        home: Align(
          alignment: Alignment.topLeft,
          child: SizedBox(
            width: 200,
            height: 200,
            child: steady.region(child: const SizedBox.expand()),
          ),
        ),
      ),
    );
    // No pointer: the newest order shows.
    expect(steady.apply('x', ['a', 'b', 'c']), ['a', 'b', 'c']);
    expect(steady.apply('x', ['b', 'a', 'c']), ['b', 'a', 'c']);

    final mouse = await tester.createGesture(kind: PointerDeviceKind.mouse);
    addTearDown(mouse.removePointer);
    await mouse.addPointer(location: const Offset(400, 400));
    await mouse.moveTo(const Offset(50, 50));
    await tester.pump();
    expect(steady.held, isTrue);
    // c starts working, b is gone, d is new: nothing moves up under the pointer.
    expect(steady.apply('x', ['c', 'd', 'a']), ['a', 'c', 'd']);
    // Another filter is another list.
    expect(steady.apply('y', ['c', 'a']), ['c', 'a']);
    // A button above the rows neither appears nor goes meanwhile.
    expect(steady.keep('needs', false), isFalse);
    expect(steady.keep('needs', true), isFalse);

    await mouse.moveTo(const Offset(400, 400));
    await tester.pump();
    expect(released, 1);
    expect(steady.apply('x', ['c', 'd', 'a']), ['c', 'd', 'a']);
    expect(steady.keep('needs', true), isTrue);

    // A finger: the rows stay for a moment after the tap, then move by themselves.
    await tester.tapAt(const Offset(50, 50));
    expect(steady.apply('x', ['a', 'c', 'd']), ['c', 'd', 'a']);
    await tester.pump(SteadyOrder.touchHold);
    expect(released, 2);
    expect(steady.apply('x', ['a', 'c', 'd']), ['a', 'c', 'd']);
  });
}
