import 'package:devicebridge/features/appearance.dart';
import 'package:devicebridge/features/matte_editor.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  test('night Matte is a dark theme with dark cards', () {
    final day = mattePaperTheme();
    final night = mattePaperTheme(night: true);
    expect(day.brightness, Brightness.light);
    expect(night.brightness, Brightness.dark);
    final card = night.cardTheme.color!;
    expect(card.computeLuminance(), lessThan(0.05));
    expect(night.colorScheme.onSurface.computeLuminance(), greaterThan(0.6));
  });

  testWidgets('the Matte editor saves the Night choice', (tester) async {
    tester.view.physicalSize = const Size(1280, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    bool? saved;
    await tester.pumpWidget(
      MaterialApp(
        theme: mattePaperTheme(),
        home: MatteThemeEditor(
          initialItems: defaultMatteItems(),
          onSave: (items, night) async => saved = night,
        ),
      ),
    );
    await tester.tap(find.text('Night'));
    await tester.pump();
    expect(
      Theme.of(tester.element(find.text('Matte editor'))).brightness,
      Brightness.dark,
    );
    await tester.tap(find.text('Done'));
    await tester.pumpAndSettle();
    expect(saved, isTrue);
  });
}
