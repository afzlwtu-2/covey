// Tests that a chat scrolled up holds still while the newest turn grows, and follows new output at the bottom.
import 'package:covey/features/chat/keep_reading_place.dart';
import 'package:flutter/widgets.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  Future<ValueNotifier<double>> pumpList(
    WidgetTester tester,
    ReadingAnchor anchor,
  ) async {
    final newest = ValueNotifier<double>(600);
    await tester.pumpWidget(
      Directionality(
        textDirection: TextDirection.ltr,
        child: SizedBox(
          height: 400,
          child: ListView.builder(
            controller: anchor.controller,
            physics: anchor.physics,
            reverse: true,
            itemCount: 20,
            itemBuilder: (context, i) => KeepReadingPlace(
              key: ValueKey('turn-$i'),
              anchor: anchor,
              enabled: i == 0,
              child: i == 0
                  ? ValueListenableBuilder<double>(
                      valueListenable: newest,
                      builder: (context, h, _) =>
                          SizedBox(height: h, child: const Text('newest turn')),
                    )
                  : SizedBox(height: 100, child: Text('turn $i')),
            ),
          ),
        ),
      ),
    );
    return newest;
  }

  testWidgets(
    'scrolled up: the text being read holds still while the newest turn grows',
    (tester) async {
      final anchor = ReadingAnchor();
      final scroll = anchor.controller;
      final newest = await pumpList(tester, anchor);
      // Read the top of the long newest turn, as when scrolling up during a reply.
      scroll.jumpTo(300);
      await tester.pump();
      final before = tester.getTopLeft(find.text('newest turn')).dy;
      final older = tester.getTopLeft(find.text('turn 1')).dy;
      for (var i = 0; i < 10; i++) {
        newest.value += 37; // a streamed line
        await tester.pump();
        expect(tester.getTopLeft(find.text('newest turn')).dy, before);
        expect(tester.getTopLeft(find.text('turn 1')).dy, older);
      }
      expect(scroll.offset, 300 + 370);
    },
  );

  testWidgets('at the bottom the list follows the new output', (tester) async {
    final anchor = ReadingAnchor();
    final scroll = anchor.controller;
    final newest = await pumpList(tester, anchor);
    expect(scroll.offset, 0);
    newest.value += 200;
    await tester.pump();
    expect(scroll.offset, 0);
  });
  testWidgets(
    'scrolled up: a panel showing and hiding under the list moves nothing being read',
    (tester) async {
      final anchor = ReadingAnchor();
      final panel = ValueNotifier<bool>(false);
      await tester.pumpWidget(
        Directionality(
          textDirection: TextDirection.ltr,
          child: SizedBox(
            height: 500,
            child: ValueListenableBuilder<bool>(
              valueListenable: panel,
              builder: (context, show, _) => Column(
                children: [
                  Expanded(
                    child: ListView.builder(
                      controller: anchor.controller,
                      physics: anchor.physics,
                      reverse: true,
                      itemCount: 30,
                      itemBuilder: (context, i) => KeepReadingPlace(
                        key: ValueKey('turn-$i'),
                        anchor: anchor,
                        enabled: i == 0,
                        child: SizedBox(height: 100, child: Text('turn $i')),
                      ),
                    ),
                  ),
                  // A running command's panel, as under the chat.
                  if (show) const SizedBox(height: 72),
                ],
              ),
            ),
          ),
        ),
      );
      anchor.controller.jumpTo(900);
      await tester.pump();
      final reading = tester.getTopLeft(find.text('turn 12')).dy;
      for (var i = 0; i < 4; i++) {
        panel.value = !panel.value;
        await tester.pump();
        expect(tester.getTopLeft(find.text('turn 12')).dy, reading);
      }
      // At the bottom the newest output stays in view instead.
      anchor.controller.jumpTo(0);
      await tester.pump();
      panel.value = true;
      await tester.pump();
      expect(anchor.controller.offset, 0);
    },
  );
}
