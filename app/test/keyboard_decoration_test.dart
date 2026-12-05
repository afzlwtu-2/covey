import 'dart:ui' as ui;

import 'package:covey/core/bridge.dart';
import 'package:covey/features/appearance.dart';
import 'package:covey/features/covey_keyboard.dart';
import 'package:covey/features/keyboard_decoration.dart';
import 'package:flutter/rendering.dart' show RenderRepaintBoundary;
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  final settings = <String, dynamic>{};
  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async {
    if (update != null) settings.addAll(update);
    return settings;
  }
}

void main() {
  final service = KeyboardDecorService.instance;
  tearDown(() => service.decor.value = const KeyboardDecor());

  test('decoration settings round-trip, clamp and default to off', () {
    expect(KeyboardDecor.decode(null).enabled, isFalse);
    expect(KeyboardDecor.decode('not json').enabled, isFalse);
    const custom = KeyboardDecor(
      enabled: true,
      rgbBorders: true,
      breathing: true,
      shine: false,
      speed: 2,
      brightness: 0.4,
      glowWidth: 5,
      terminal: false,
    );
    expect(KeyboardDecor.decode(custom.encode()), custom);
    final wild = KeyboardDecor.fromJson({
      'speed': 99,
      'brightness': -1,
      'glow_width': 0,
      'enabled': 'yes',
    });
    expect(wild.speed, KeyboardDecor.maxSpeed);
    expect(wild.brightness, KeyboardDecor.minBrightness);
    expect(wild.glowWidth, KeyboardDecor.minGlow);
    expect(KeyboardDecor.fromJson({'rgb_edge': false}).rgbBorders, isFalse);
    expect(
      KeyboardDecor.fromJson({'rgb_edge': false, 'key_backlight': true})
          .rgbBorders,
      isTrue,
    );
    expect(wild.enabled, isFalse);
    expect(
      const KeyboardDecor(
        enabled: true,
        terminal: false,
      ).on(terminalKeyboard: true),
      isFalse,
    );
    expect(
      const KeyboardDecor(
        enabled: true,
        rgbBorders: false,
        shine: false,
      ).active,
      isFalse,
    );
  });

  testWidgets(
    'RGB, breathing and shine paint key borders while flicks still type',
    (tester) async {
      final kb = CoveyKeyboardService.instance;
      TextInput.setInputControl(kb);
      addTearDown(TextInput.restorePlatformInputControl);
      final controller = TextEditingController();
      addTearDown(controller.dispose);
      await tester.pumpWidget(
        MaterialApp(
          builder: (context, child) => Column(
            children: [
              Expanded(child: child!),
              const CoveyKeyboard(),
            ],
          ),
          home: Scaffold(
            body: TextField(controller: controller, autofocus: true),
          ),
        ),
      );
      await tester.pump();
      final deck = find.byKey(const ValueKey('covey-keyboard'));
      expect(deck, findsOneWidget);
      final key = find.descendant(
        of: deck,
        matching: find.byKey(const ValueKey('unexpected-key-q')),
      );
      final label = find.descendant(of: key, matching: find.text('q'));
      final labelStyle = DefaultTextStyle.of(tester.element(label)).style;
      expect(labelStyle.decoration, isNot(TextDecoration.underline));
      final borders = find.descendant(
        of: deck,
        matching: find.byType(KeyBorderDecoration),
      );
      expect(borders, findsAtLeastNWidgets(30));
      CustomPaint firstBorder() => tester.widget<CustomPaint>(
        find
            .descendant(of: borders.first, matching: find.byType(CustomPaint))
            .first,
      );
      expect(firstBorder().foregroundPainter, isNull);
      final bounds = tester.getRect(key);

      // Enable decorations while a finger is down. The same pointer still
      // resolves Q's north-east flick as 1.
      final flick = await tester.startGesture(bounds.center);
      service.decor.value = const KeyboardDecor(
        enabled: true,
        rgbBorders: true,
        breathing: true,
      );
      await tester.pump();
      expect(firstBorder().foregroundPainter, isNotNull);
      expect(tester.getRect(key), bounds);
      await flick.moveBy(const Offset(18, -18));
      await flick.up();
      await tester.pump(const Duration(milliseconds: 500));
      expect(controller.text, '1');

      service.decor.value = service.decor.value.copyWith(covey: false);
      await tester.pump();
      expect(firstBorder().foregroundPainter, isNull);
      await tester.tap(key);
      await tester.pump();
      expect(controller.text, '1q');
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets(
    'AMOLED red breathing and shine leave the deck and key fill alone',
    (tester) async {
      final sample = GlobalKey();
      final theme = amoledTheme(
        'amoled-red',
        config: AmoledStyleConfig.defaults(red: true),
      );
      Future<void> show(KeyboardDecor decor) => tester.pumpWidget(
        MaterialApp(
          theme: theme,
          home: Center(
            child: RepaintBoundary(
              key: sample,
              child: KeyboardDecorFrame(
                key: ValueKey(decor),
                appearance: 'amoled-red',
                decor: decor,
                child: const ColoredBox(
                  color: Colors.black,
                  child: Padding(
                    padding: EdgeInsets.all(10),
                    child: KeyBorderDecoration(
                      index: 0,
                      radius: 5,
                      child: ColoredBox(
                        color: Color(0xff151515),
                        child: SizedBox(width: 50, height: 30),
                      ),
                    ),
                  ),
                ),
              ),
            ),
          ),
        ),
      );
      Future<List<List<int>>> pixels() async {
        final box =
            sample.currentContext!.findRenderObject()! as RenderRepaintBoundary;
        final image = await box.toImage();
        try {
          final data = (await image.toByteData(
            format: ui.ImageByteFormat.rawRgba,
          ))!;
          return [
            for (final (x, y) in [(5, 25), (35, 25), (11, 25)])
              [
                for (var c = 0; c < 3; c++)
                  data.getUint8((y * image.width + x) * 4 + c),
              ],
          ];
        } finally {
          image.dispose();
        }
      }

      await show(const KeyboardDecor());
      final baseline = (await tester.runAsync(pixels))!;
      for (final decor in [
        const KeyboardDecor(
          enabled: true,
          rgbBorders: false,
          breathing: true,
          shine: false,
        ),
        const KeyboardDecor(enabled: true, rgbBorders: false, shine: true),
      ]) {
        await show(decor);
        for (var i = 0; i < 6; i++) {
          await tester.pump(const Duration(milliseconds: 100));
        }
        final painted = (await tester.runAsync(pixels))!;
        expect(painted.take(2), baseline.take(2));
        expect(painted.last[0], greaterThan(painted.last[1]));
        expect(painted.last[0], greaterThan(baseline.last[0]));
        await show(const KeyboardDecor());
      }
    },
  );

  testWidgets('the decoration screen applies at once and saves', (
    tester,
  ) async {
    final core = _Core();
    // Tall enough that every row is built and on screen.
    tester.view.physicalSize = const Size(900, 4000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(home: KeyboardDecorationScreen(core: core)),
    );
    // Off: effect switches are disabled.
    final shine = find.byKey(const ValueKey('decor-shine'));
    expect(tester.widget<SwitchListTile>(shine).onChanged, isNull);

    await tester.tap(find.byKey(const ValueKey('decor-enabled')));
    await tester.pump();
    expect(service.decor.value.enabled, isTrue);
    expect(tester.widget<SwitchListTile>(shine).onChanged, isNotNull);

    await tester.scrollUntilVisible(
      find.byKey(const ValueKey('decor-breathing')),
      100,
    );
    await tester.tap(find.byKey(const ValueKey('decor-breathing')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 600));
    expect(service.decor.value.breathing, isTrue);
    final saved = KeyboardDecor.decode(
      core.settings['keyboard_decoration'] as String?,
    );
    expect(saved.enabled, isTrue);
    expect(saved.breathing, isTrue);

    // Leaving before the save timer fires still saves.
    await tester.tap(find.byKey(const ValueKey('decor-terminal')));
    await tester.pump();
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
    expect(
      KeyboardDecor.decode(core.settings['keyboard_decoration'] as String?)
          .terminal,
      isFalse,
    );
  });

  testWidgets('Back closes an open keyboard before leaving the screen', (
    tester,
  ) async {
    final kb = CoveyKeyboardService.instance;
    final back = KeyboardBackHandler.instance;
    // As CoveyApp does: before the MaterialApp's Navigator registers.
    back.install();
    addTearDown(back.uninstall);
    final nav = GlobalKey<NavigatorState>();
    await tester.pumpWidget(
      MaterialApp(navigatorKey: nav, home: const Text('home')),
    );
    nav.currentState!.push(
      MaterialPageRoute<void>(builder: (_) => const Text('second')),
    );
    await tester.pumpAndSettle();

    kb.visible.value = true;
    expect(await tester.binding.handlePopRoute(), isTrue);
    await tester.pumpAndSettle();
    expect(kb.visible.value, isFalse);
    expect(find.text('second'), findsOneWidget);

    // The terminal's keyboard is asked next.
    var terminalKeyboard = true;
    final remove = back.add(() {
      if (!terminalKeyboard) return false;
      terminalKeyboard = false;
      return true;
    });
    addTearDown(remove);
    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();
    expect(terminalKeyboard, isFalse);
    expect(find.text('second'), findsOneWidget);

    // No keyboard open: Back leaves the screen as before.
    await tester.binding.handlePopRoute();
    await tester.pumpAndSettle();
    expect(find.text('second'), findsNothing);
    expect(find.text('home'), findsOneWidget);
  });
}
