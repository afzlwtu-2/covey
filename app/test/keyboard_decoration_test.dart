import 'dart:convert';
import 'dart:io';
import 'dart:ui' as ui;

import 'package:covey/core/bridge.dart';
import 'package:covey/features/appearance.dart';
import 'package:covey/features/covey_keyboard.dart';
import 'package:covey/features/covey_keyboard_settings.dart';
import 'package:covey/features/keyboard_decoration.dart';
import 'package:covey/features/keyboard_skin_store.dart';
import 'package:covey/features/local_terminal.dart'
    show
        TerminalKeyboardConfig,
        UnexpectedKeyboardLayer,
        UnexpectedTextKeyboard;
import 'package:flutter/rendering.dart' show RenderRepaintBoundary;
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  _Core({this.testDownloads});

  final Directory? testDownloads;
  String? exported;

  @override
  String get downloads => testDownloads?.path ?? super.downloads;

  @override
  Future<String?> saveDownload(String path) async => exported = path;

  final settings = <String, dynamic>{};
  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async {
    if (update != null) settings.addAll(update);
    return settings;
  }
}

/// Lets sheets and scrolls finish while the light keeps animating (pumpAndSettle never would).
Future<void> _settle(WidgetTester tester) async {
  for (var i = 0; i < 10; i++) {
    await tester.pump(const Duration(milliseconds: 100));
  }
}

/// Scrolls [list] until [target] is fully on screen, so a tap lands on it.
Future<void> _reveal(
  WidgetTester tester,
  Finder target,
  Finder list,
  double delta,
) async {
  await tester.scrollUntilVisible(
    target,
    delta,
    scrollable: find
        .descendant(of: list, matching: find.byType(Scrollable))
        .first,
  );
  await tester.ensureVisible(target);
  await _settle(tester);
}

/// No bundled skins: the screen tests see only the skins they import.
class _NoAssets extends AssetBundle {
  @override
  Future<ByteData> load(String key) async =>
      throw StateError('Unable to load asset: $key');

  @override
  Future<T> loadStructuredData<T>(
    String key,
    Future<T> Function(String value) parser,
  ) async => parser(await loadString(key));
}

void main() {
  final service = KeyboardDecorService.instance;
  final skins = KeyboardSkinStore.instance;
  late Directory skinDir;
  // Screens read the skin folder: give them an empty one, never the real one.
  setUp(() {
    skinDir = Directory.systemTemp.createTempSync('covey-decor-skins-');
    skins.bundleOverride = _NoAssets();
    skins.folderOverride = skinDir;
  });
  tearDown(() {
    service.decor.value = const KeyboardDecor();
    skins.folderOverride = null;
    skins.bundleOverride = null;
    skinDir.deleteSync(recursive: true);
  });

  test('decoration settings round-trip, clamp and default to off', () {
    expect(KeyboardDecor.decode(null).enabled, isFalse);
    expect(KeyboardDecor.decode('not json').enabled, isFalse);
    final custom =
        const KeyboardDecor(
              enabled: true,
              staticColor: 0xffff4081,
              speed: 2,
              brightness: 0.4,
              glowWidth: 5,
              terminal: false,
              window: false,
            )
            .withEffect(KeyboardLightEffect.waterfall)
            .withDirection(KeyboardLightDirection.topToBottom);
    expect(KeyboardDecor.decode(custom.encode()), custom);
    expect(KeyboardDecor.decode(custom.encode()).staticColor, 0xffff4081);
    expect(KeyboardDecor.decode(custom.encode()).window, isFalse);
    expect(
      KeyboardDecor.decode(custom.encode()).effect,
      KeyboardLightEffect.waterfall,
    );
    expect(
      KeyboardDecor.decode(custom.encode()).direction,
      KeyboardLightDirection.topToBottom,
    );
    // One effect at a time: settings from before the single list keep the one that showed
    // most (a pattern, then breathing, rainbow, shine, steady), and a breathing color of its
    // own becomes the light color.
    final combo = KeyboardDecor.fromJson({
      'enabled': true,
      'static_border': true,
      'rgb_borders': true,
      'breathing': true,
      'breathing_color': 0xffb49cff,
      'shine': true,
    });
    expect(combo.effect, KeyboardLightEffect.breathing);
    expect(combo.staticBorder || combo.rgbBorders || combo.shine, isFalse);
    expect(combo.staticColor, 0xffb49cff);
    final rgbShine = KeyboardDecor.fromJson({
      'enabled': true,
      'rgb_borders': true,
      'shine': true,
    });
    expect(rgbShine.effect, KeyboardLightEffect.rainbow);
    expect(rgbShine.shine, isFalse);
    // The Rainbow wave pattern duplicated RGB key borders and loads as that one effect.
    final wave = KeyboardDecor.fromJson({
      'rgb_borders': false,
      'shine': false,
      'pattern': 'rainbowWave',
    });
    expect(wave.effect, KeyboardLightEffect.rainbow);
    expect(wave.rgbBorders, isTrue);
    expect(wave.pattern, KeyboardLightPattern.none);
    // The default is one effect: the rainbow, with no shine on top, in the theme's color.
    expect(const KeyboardDecor().effect, KeyboardLightEffect.rainbow);
    expect(const KeyboardDecor().shine, isFalse);
    expect(const KeyboardDecor().staticColor, 0);
    // Older builds saved cyan as the default color: it loads as the theme's color, and a
    // color the owner picked stays.
    expect(KeyboardDecor.fromJson({'static_color': 0xff00e5ff}).staticColor, 0);
    expect(
      KeyboardDecor.fromJson({'static_color': 0xffff4081}).staticColor,
      0xffff4081,
    );
    // Settings saved before patterns existed, or with a pattern this build does not know, load
    // with no pattern and the default pattern direction.
    final old = KeyboardDecor.fromJson({'enabled': true, 'breathing': true});
    expect(old.pattern, KeyboardLightPattern.none);
    expect(old.patternDirection, KeyboardLightDirection.leftToRight);
    expect(
      KeyboardDecor.fromJson({'pattern': 'visualizer'}).pattern,
      KeyboardLightPattern.none,
    );
    // A pattern alone is an animated effect.
    const patternOnly = KeyboardDecor(
      enabled: true,
      rgbBorders: false,
      shine: false,
      pattern: KeyboardLightPattern.starlight,
    );
    expect(patternOnly.active, isTrue);
    expect(patternOnly.needsAnimation, isTrue);
    expect(patternOnly.replacesBase, isFalse);
    expect(
      patternOnly.copyWith(pattern: KeyboardLightPattern.spiral).replacesBase,
      isTrue,
    );
    expect(keyboardDecorSummary(patternOnly), 'Starlight');
    // Away from the keyboard only a steady glow stays; animated effects rest.
    final steady = custom.withEffect(KeyboardLightEffect.steady);
    expect(steady.resting.staticBorder, isTrue);
    expect(custom.resting.effect, KeyboardLightEffect.none);
    expect(custom.resting.needsAnimation, isFalse);
    expect(
      const KeyboardDecor(
        enabled: true,
        staticBorder: true,
        rgbBorders: false,
        breathing: false,
        shine: false,
      ).needsAnimation,
      isFalse,
    );
    expect(
      keyboardDecorSummary(
        const KeyboardDecor(
          enabled: true,
          staticBorder: true,
          rgbBorders: false,
          shine: false,
        ),
      ),
      'Steady glow',
    );
    // Settings saved before the terminal window switch light the window too.
    expect(KeyboardDecor.fromJson({'enabled': true}).window, isTrue);
    final wild = KeyboardDecor.fromJson({
      'speed': 99,
      'brightness': -1,
      'glow_width': 0,
      'enabled': 'yes',
    });
    expect(wild.speed, KeyboardDecor.maxSpeed);
    expect(wild.brightness, KeyboardDecor.minBrightness);
    expect(wild.glowWidth, KeyboardDecor.minGlow);
    expect(wild.rgbDirection, KeyboardLightDirection.keyOrder);
    expect(
      KeyboardDecor.fromJson({'shine_direction': 'old'}).shineDirection,
      KeyboardLightDirection.keyOrder,
    );
    const left = Offset(0.2, 0.5);
    const right = Offset(0.8, 0.5);
    expect(
      KeyboardLightDirection.leftToRight.position(left),
      lessThan(KeyboardLightDirection.leftToRight.position(right)),
    );
    expect(
      KeyboardLightDirection.rightToLeft.position(left),
      greaterThan(KeyboardLightDirection.rightToLeft.position(right)),
    );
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
    'AMOLED red breathing, rgbBorders and shine leave the deck and key fill alone',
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
            for (final (x, y) in [(5, 25), (35, 25), (10, 25), (11, 25)])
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

      await show(
        const KeyboardDecor(
          enabled: true,
          rgbBorders: false,
          breathing: true,
          shine: false,
          glowWidth: 5.0,
        ),
      );
      for (var i = 0; i < 6; i++) {
        await tester.pump(const Duration(milliseconds: 100));
      }
      final breathPixels = (await tester.runAsync(pixels))!;
      expect(breathPixels.take(2), baseline.take(2));
      // 1 px breathing border paints at x=10 and leaves x=11 at key fill even when glowWidth=5.
      expect(breathPixels[2][0], greaterThan(breathPixels[2][1]));
      expect(breathPixels[2][0], greaterThan(baseline[2][0]));
      expect(breathPixels[3], baseline[3]);

      await show(
        const KeyboardDecor(
          enabled: true,
          rgbBorders: true,
          breathing: false,
          shine: false,
          glowWidth: 5.0,
        ),
      );
      for (var i = 0; i < 6; i++) {
        await tester.pump(const Duration(milliseconds: 100));
      }
      final rgbPixels = (await tester.runAsync(pixels))!;
      expect(rgbPixels.take(2), baseline.take(2));
      // 1 px RGB border paints at x=10 and leaves interior x=11 at key fill.
      expect(rgbPixels[2], isNot(baseline[2]));
      expect(rgbPixels[3], baseline[3]);

      await show(
        const KeyboardDecor(
          enabled: true,
          rgbBorders: false,
          breathing: false,
          shine: true,
          glowWidth: 5.0,
        ),
      );
      for (var i = 0; i < 6; i++) {
        await tester.pump(const Duration(milliseconds: 100));
      }
      final shinePixels = (await tester.runAsync(pixels))!;
      expect(shinePixels.take(2), baseline.take(2));
      // 1 px pure accent shine paints at x=10 without white washout and leaves x=11 untouched.
      expect(shinePixels[2][0], greaterThan(shinePixels[2][1]));
      expect(shinePixels[2][0], greaterThan(baseline[2][0]));
      // Static color paints the exact chosen color steadily with zero animation.
      await show(
        const KeyboardDecor(
          enabled: true,
          staticBorder: true,
          staticColor: 0xffff4081,
          rgbBorders: false,
          breathing: false,
          shine: false,
          brightness: 1.0,
        ),
      );
      final staticPixels1 = (await tester.runAsync(pixels))!;
      expect(staticPixels1.take(2), baseline.take(2));
      expect(staticPixels1[2], [255, 64, 129]);
      expect(staticPixels1[3], baseline[3]);
      await tester.pump(const Duration(seconds: 1));
      final staticPixels2 = (await tester.runAsync(pixels))!;
      expect(staticPixels2[2], staticPixels1[2]);
    },
  );

  testWidgets(
    'Keyboard breathing keeps the faint outline and strengthens the peak',
    (tester) async {
      final sample = GlobalKey();
      final theme = ThemeData.dark(useMaterial3: true);
      Future<void> show(KeyboardDecor decor) => tester.pumpWidget(
        MaterialApp(
          theme: theme,
          home: Scaffold(
            body: Center(
              child: SizedBox(
                width: 420,
                child: RepaintBoundary(
                  key: sample,
                  child: UnexpectedTextKeyboard(
                    config: const TerminalKeyboardConfig(
                      rowHeight: 40,
                      showKeyPopup: false,
                    ),
                    appearance: 'dark',
                    amoled: AmoledStyleConfig.defaults(),
                    layer: UnexpectedKeyboardLayer.qwerty,
                    shift: false,
                    capsLock: false,
                    ctrl: false,
                    fn: false,
                    previewDecor: decor,
                    onKey: (_, {isRepeat = false}) {},
                    onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
                  ),
                ),
              ),
            ),
          ),
        ),
      );

      await show(const KeyboardDecor());
      final qKey = find.byKey(const ValueKey('unexpected-key-q'));
      final keyRect = tester.getRect(qKey);
      final repOrigin = tester.getTopLeft(find.byKey(sample));
      final relLeft = keyRect.left - repOrigin.dx;
      final relCenterY = (keyRect.center.dy - repOrigin.dy).round();
      // 1 px border pixel vs 2 px interior pixel (would be covered if fat 5 px border were drawn).
      final borderX = relLeft.round();
      final insideX = (relLeft + 2).round();

      Future<(List<int>, List<int>)> sampleKey() async {
        final box =
            sample.currentContext!.findRenderObject()! as RenderRepaintBoundary;
        final image = await box.toImage();
        try {
          final data = (await image.toByteData(
            format: ui.ImageByteFormat.rawRgba,
          ))!;
          List<int> px(int x) => [
            for (var c = 0; c < 3; c++)
              data.getUint8((relCenterY * image.width + x) * 4 + c),
          ];
          return (px(borderX), px(insideX));
        } finally {
          image.dispose();
        }
      }

      final (baseBorder, baseInside) = (await tester.runAsync(sampleKey))!;
      const breathing = KeyboardDecor(
        enabled: true,
        rgbBorders: false,
        breathing: true,
        shine: false,
        brightness: KeyboardDecor.minBrightness,
        glowWidth: 5.0,
      );
      await show(breathing);
      final (dimBorder, dimInside) = (await tester.runAsync(sampleKey))!;
      expect(dimInside, baseInside);
      for (var c = 0; c < 3; c++) {
        final contrast = (baseBorder[c] - baseInside[c]).abs();
        final dimContrast = (dimBorder[c] - dimInside[c]).abs();
        expect(dimContrast, greaterThanOrEqualTo(contrast * 0.4));
        expect(dimContrast, lessThan(contrast));
      }

      await show(breathing.copyWith(brightness: 1.0));
      // Advance 2.0s (half of 4s period) so cos = -1 -> peak breathing level.
      for (var i = 0; i < 20; i++) {
        await tester.pump(const Duration(milliseconds: 100));
      }
      final (breathBorder, breathInside) = (await tester.runAsync(sampleKey))!;
      expect(breathInside, baseInside);
      expect(
        breathBorder.reduce((a, b) => a + b),
        greaterThan(baseBorder.reduce((a, b) => a + b) + 80),
      );

      await show(breathing.copyWith(brightness: 1, breathingColor: 0xff00e5ff));
      final (cyanBorder, cyanInside) = (await tester.runAsync(sampleKey))!;
      expect(cyanInside, baseInside);
      expect(cyanBorder[2], greaterThan(cyanBorder[0] + 100));

      await show(
        breathing.copyWith(enabled: false, breathingColor: 0xff00e5ff),
      );
      final (steadyBorder, steadyInside) = (await tester.runAsync(sampleKey))!;
      expect(steadyBorder, [0, 229, 255]);
      expect(steadyInside, baseInside);
      await tester.pump(const Duration(seconds: 1));
      expect((await tester.runAsync(sampleKey))!.$1, steadyBorder);
    },
  );

  testWidgets(
    'the composer and text boxes follow the decoration only while the Covey keyboard is on screen',
    (tester) async {
      bool? plain;
      Widget app({required bool keyboard}) => MaterialApp(
        builder: (context, child) => KeyboardDecorHost(
          appearance: 'dark',
          child: child ?? const SizedBox.shrink(),
        ),
        home: Scaffold(
          body: Column(
            children: [
              KeyboardLitBorder(
                key: const ValueKey('box'),
                radius: 20,
                builder: (context, p) {
                  plain = p;
                  return const SizedBox(height: 60, width: 300);
                },
              ),
              const Padding(
                padding: EdgeInsets.all(8),
                child: TextField(
                  key: ValueKey('regular-field'),
                  decoration: InputDecoration(labelText: 'Any screen text box'),
                ),
              ),
              if (keyboard)
                SizedBox(
                  width: 360,
                  child: UnexpectedTextKeyboard(
                    config: const TerminalKeyboardConfig(
                      rowHeight: 40,
                      showKeyPopup: false,
                    ),
                    appearance: 'dark',
                    amoled: AmoledStyleConfig.defaults(),
                    layer: UnexpectedKeyboardLayer.qwerty,
                    shift: false,
                    capsLock: false,
                    ctrl: false,
                    fn: false,
                    onKey: (_, {isRepeat = false}) {},
                    onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
                  ),
                ),
            ],
          ),
        ),
      );
      CustomPaint paint() => tester.widget<CustomPaint>(
        find
            .descendant(
              of: find.byKey(const ValueKey('box')),
              matching: find.byType(CustomPaint),
            )
            .first,
      );
      InputDecorationThemeData fieldTheme() =>
          Theme.of(tester.element(find.byKey(const ValueKey('regular-field'))))
              .inputDecorationTheme;
      Future<void> show({required bool keyboard}) async {
        await tester.pumpWidget(app(keyboard: keyboard));
        // The keyboard publishes its light after the frame.
        await tester.pump();
        await tester.pump(const Duration(milliseconds: 50));
      }

      // An animated decoration without static color.
      service.decor.value = const KeyboardDecor(
        enabled: true,
        rgbBorders: true,
        shine: false,
        pattern: KeyboardLightPattern.ripple,
      );
      await show(keyboard: true);
      expect(paint().foregroundPainter, isNotNull);
      expect(plain, isFalse);
      expect(fieldTheme().enabledBorder, isA<KeyboardDecorInputBorder>());
      expect(fieldTheme().focusedBorder, isA<KeyboardDecorInputBorder>());

      // The keyboard closes (or a hardware or system keyboard is used): plain borders again.
      await show(keyboard: false);
      expect(paint().foregroundPainter, isNull);
      expect(plain, isTrue);
      expect(
        fieldTheme().enabledBorder,
        isNot(isA<KeyboardDecorInputBorder>()),
      );

      // With static color on, the boxes keep that steady color while the keyboard is away, and
      // none of the animated effects.
      service.decor.value = const KeyboardDecor(
        enabled: true,
        staticBorder: true,
        staticColor: 0xff00e5ff,
        rgbBorders: false,
        shine: true,
        pattern: KeyboardLightPattern.starlight,
      );
      await show(keyboard: false);
      expect(paint().foregroundPainter, isNotNull);
      expect(plain, isFalse);
      final away = fieldTheme().enabledBorder! as KeyboardDecorInputBorder;
      expect(away.decor.staticBorder, isTrue);
      expect(away.decor.needsAnimation, isFalse);
      await show(keyboard: true);
      final shown = fieldTheme().enabledBorder! as KeyboardDecorInputBorder;
      expect(shown.decor.shine, isTrue);
      expect(shown.decor.pattern, KeyboardLightPattern.starlight);

      // Turning "Text boxes & composer" (chat) off returns both composer and TextFields to plain.
      service.decor.value = service.decor.value.copyWith(chat: false);
      await show(keyboard: true);
      expect(paint().foregroundPainter, isNull);
      expect(plain, isTrue);
      expect(
        fieldTheme().enabledBorder,
        isNot(isA<KeyboardDecorInputBorder>()),
      );
      expect(KeyboardDecor.decode(service.decor.value.encode()).chat, isFalse);
      expect(KeyboardDecor.fromJson({'enabled': true}).chat, isTrue);
      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets('every light pattern paints a 360 dp keyboard and composer', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 640);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final sample = GlobalKey();
    Widget app(KeyboardDecor decor) => MaterialApp(
      theme: ThemeData.dark(useMaterial3: true),
      home: Scaffold(
        body: Column(
          mainAxisAlignment: MainAxisAlignment.end,
          children: [
            KeyboardLitBorder(
              key: const ValueKey('composer'),
              radius: 20,
              decor: decor,
              borderColor: Colors.grey,
              builder: (context, plain) =>
                  const SizedBox(height: 48, width: 340),
            ),
            RepaintBoundary(
              key: sample,
              child: UnexpectedTextKeyboard(
                key: ValueKey(decor),
                config: const TerminalKeyboardConfig(
                  rowHeight: 40,
                  showKeyPopup: false,
                ),
                appearance: 'dark',
                amoled: AmoledStyleConfig.defaults(),
                layer: UnexpectedKeyboardLayer.qwerty,
                shift: false,
                capsLock: false,
                ctrl: false,
                fn: false,
                previewDecor: decor,
                onKey: (_, {isRepeat = false}) {},
                onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
              ),
            ),
          ],
        ),
      ),
    );
    for (final pattern in KeyboardLightPattern.values) {
      final decor = KeyboardDecor(
        enabled: true,
        rgbBorders: false,
        shine: false,
        brightness: 1,
        pattern: pattern,
        patternDirection: KeyboardLightDirection.topLeftToBottomRight,
      );
      await tester.pumpWidget(app(decor));
      final qKey = find.byKey(const ValueKey('unexpected-key-q'));
      await tester.tap(qKey);
      await tester.tap(find.byKey(const ValueKey('unexpected-key-g')));
      for (var i = 0; i < 12; i++) {
        await tester.pump(const Duration(milliseconds: 100));
      }
      expect(tester.takeException(), isNull, reason: pattern.name);
      final borders = find.byType(KeyBorderDecoration);
      expect(borders, findsAtLeastNWidgets(30), reason: pattern.name);
    }

    // Reactive: a pressed key's border lights up and then fades back.
    Future<List<int>> qBorder() async {
      final box =
          sample.currentContext!.findRenderObject()! as RenderRepaintBoundary;
      final origin = tester.getTopLeft(find.byKey(sample));
      final rect = tester.getRect(
        find.byKey(const ValueKey('unexpected-key-q')),
      );
      final x = (rect.left - origin.dx).round();
      final y = (rect.center.dy - origin.dy).round();
      final image = await box.toImage();
      try {
        final data = (await image.toByteData(
          format: ui.ImageByteFormat.rawRgba,
        ))!;
        return [
          for (var c = 0; c < 3; c++)
            data.getUint8((y * image.width + x) * 4 + c),
        ];
      } finally {
        image.dispose();
      }
    }

    const reactive = KeyboardDecor(
      enabled: true,
      rgbBorders: false,
      shine: false,
      brightness: 1,
      staticColor: 0xffff1738,
      pattern: KeyboardLightPattern.reactive,
    );
    await tester.pumpWidget(app(reactive));
    await tester.pump(const Duration(milliseconds: 100));
    final rest = (await tester.runAsync(qBorder))!;
    final press = await tester.startGesture(
      tester.getCenter(find.byKey(const ValueKey('unexpected-key-q'))),
    );
    await tester.pump(const Duration(milliseconds: 16));
    await press.up();
    await tester.pump(const Duration(milliseconds: 16));
    final lit = (await tester.runAsync(qBorder))!;
    expect(lit[0], greaterThan(rest[0] + 60));
    for (var i = 0; i < 12; i++) {
      await tester.pump(const Duration(milliseconds: 100));
    }
    expect((await tester.runAsync(qBorder))!, rest);
  });

  test('key textures save, load and are off for older settings', () {
    for (final texture in KeyboardKeyTexture.values) {
      final d = KeyboardDecor(enabled: true, texture: texture);
      expect(KeyboardDecor.fromJson(d.toJson()).texture, texture);
    }
    expect(
      KeyboardDecor.fromJson(const {'enabled': true}).texture,
      KeyboardKeyTexture.none,
    );
    expect(
      KeyboardDecor.fromJson(const {'texture': 'lace'}).texture,
      KeyboardKeyTexture.none,
    );
    // A texture alone is an effect: the keys get decorated without any light.
    expect(
      const KeyboardDecor(
        enabled: true,
        rgbBorders: false,
        shine: false,
        texture: KeyboardKeyTexture.spiderWeb,
      ).active,
      isTrue,
    );
  });

  testWidgets('spider web, broken glass and spill are drawn on the keycaps', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 640);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final sample = GlobalKey();
    Future<List<int>> shot(KeyboardKeyTexture texture) async {
      final decor = KeyboardDecor(
        enabled: true,
        rgbBorders: false,
        shine: false,
        staticBorder: true,
        staticColor: 0xff39ff14,
        texture: texture,
      );
      await tester.pumpWidget(
        MaterialApp(
          theme: ThemeData.dark(useMaterial3: true),
          home: Scaffold(
            body: Align(
              alignment: Alignment.bottomCenter,
              child: RepaintBoundary(
                key: sample,
                child: UnexpectedTextKeyboard(
                  key: ValueKey(decor),
                  config: const TerminalKeyboardConfig(
                    rowHeight: 40,
                    showKeyPopup: false,
                  ),
                  appearance: 'dark',
                  amoled: AmoledStyleConfig.defaults(),
                  layer: UnexpectedKeyboardLayer.qwerty,
                  shift: false,
                  capsLock: false,
                  ctrl: false,
                  fn: false,
                  previewDecor: decor,
                  onKey: (_, {isRepeat = false}) {},
                  onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
                ),
              ),
            ),
          ),
        ),
      );
      await tester.pump(const Duration(milliseconds: 50));
      expect(tester.takeException(), isNull, reason: texture.name);
      return (await tester.runAsync(() async {
        final box =
            sample.currentContext!.findRenderObject()! as RenderRepaintBoundary;
        final image = await box.toImage();
        try {
          final data = (await image.toByteData(
            format: ui.ImageByteFormat.rawRgba,
          ))!;
          return data.buffer.asUint8List().toList();
        } finally {
          image.dispose();
        }
      }))!;
    }

    final plain = await shot(KeyboardKeyTexture.none);
    for (final texture in [
      KeyboardKeyTexture.spiderWeb,
      KeyboardKeyTexture.brokenGlass,
      KeyboardKeyTexture.spill,
    ]) {
      final drawn = await shot(texture);
      var changed = 0;
      for (var i = 0; i < plain.length && i < drawn.length; i += 4) {
        if ((drawn[i] - plain[i]).abs() > 30) changed++;
      }
      // Lines cover a visible share of the keyboard, not one stray key.
      expect(changed, greaterThan(800), reason: texture.name);
    }
  });

  testWidgets('a skin restyles the keys and paints its light and texture', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 640);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final sample = GlobalKey();
    await tester.runAsync(
      () => skins.import(r"""
{"covey_keyboard_skin": 1, "id": "red-keys", "name": "Red keys",
 "colors": {"key": "#ff0000", "action_key": "#ff0000", "space_key": "#ff0000", "deck": "#000000"},
 "key_radius": 0,
 "light": {"color": "#00ff00", "level": "1", "fill": {"strength": 0.4, "from": "bottom", "reach": 0.6}},
 "texture": {"scope": "key", "layers": [{"paths": ["M 0 0.5 L 1 0.5"], "stroke": "#0000ff", "alpha": 1, "width": 3}]}}
"""),
    );
    Future<List<int>> shot(KeyboardDecor decor) async {
      await tester.pumpWidget(
        MaterialApp(
          theme: ThemeData.dark(useMaterial3: true),
          home: Scaffold(
            body: Align(
              alignment: Alignment.bottomCenter,
              child: RepaintBoundary(
                key: sample,
                child: UnexpectedTextKeyboard(
                  key: ValueKey(decor),
                  config: const TerminalKeyboardConfig(
                    rowHeight: 40,
                    showKeyPopup: false,
                  ),
                  appearance: 'dark',
                  amoled: AmoledStyleConfig.defaults(),
                  layer: UnexpectedKeyboardLayer.qwerty,
                  shift: false,
                  capsLock: false,
                  ctrl: false,
                  fn: false,
                  previewDecor: decor,
                  onKey: (_, {isRepeat = false}) {},
                  onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
                ),
              ),
            ),
          ),
        ),
      );
      await tester.pump(const Duration(milliseconds: 50));
      expect(tester.takeException(), isNull);
      return (await tester.runAsync(() async {
        final box =
            sample.currentContext!.findRenderObject()! as RenderRepaintBoundary;
        final image = await box.toImage();
        try {
          final data = (await image.toByteData(
            format: ui.ImageByteFormat.rawRgba,
          ))!;
          return data.buffer.asUint8List().toList();
        } finally {
          image.dispose();
        }
      }))!;
    }

    int count(List<int> px, bool Function(int r, int g, int b) test) {
      var n = 0;
      for (var i = 0; i + 2 < px.length; i += 4) {
        if (test(px[i], px[i + 1], px[i + 2])) n++;
      }
      return n;
    }

    const plain = KeyboardDecor(enabled: true, rgbBorders: false);
    final skinned = plain.copyWith(skin: 'red-keys');
    final before = await shot(plain);
    final after = await shot(skinned);
    bool red(int r, int g, int b) => r > 200 && g < 90 && b < 60;
    bool green(int r, int g, int b) => g > 150 && g > r + 60 && b < 120;
    bool blue(int r, int g, int b) => b > 180 && b > r + 80 && g < 100;
    expect(count(before, red), lessThan(50));
    // The keys take the skin's color, its light lights the borders, its texture is drawn.
    expect(count(after, red), greaterThan(5000));
    expect(count(after, green), greaterThan(800));
    expect(count(after, blue), greaterThan(800));
  });

  test('wing flap mirrors around the middle and flaps up then down as in the reference video', () {
    final wing = const KeyboardDecor(enabled: true)
        .withEffect(KeyboardLightEffect.wingFlap);
    expect(wing.effect.usesColor, isTrue);
    expect(wing.effect.usesDirection, isFalse);
    double at(double x, double y, double t) =>
        keyboardPatternLevel(wing, Offset(x, y), t);
    // The two wings are mirror images at every moment.
    for (final t in [0.1, 0.4, 0.9, 1.3]) {
      for (final (x, y) in [(0.1, 0.2), (0.3, 0.5), (0.05, 0.9), (0.4, 0.7)]) {
        expect(at(x, y, t), closeTo(at(1 - x, y, t), 1e-9));
      }
    }
    // As in the owner's reference video: the wings go up (the upper rows light together),
    // then come down (the lower rows light together), and each flap reaches the wing tips
    // about half a beat after the middle columns. Find when each key peaks in a 0.92 s beat.
    double peak(double x, double y) {
      var best = -1.0, top = 0.0;
      for (var t = 0.0; t < 0.92; t += 0.005) {
        final l = at(x, y, t);
        if (l > best) (best, top) = (l, t);
      }
      return top;
    }

    double after(double a, double b) => ((b - a) / 0.92) % 1.0;
    final up = peak(0.5, 0.05);
    // Upper rows together, lower rows together, half a beat apart: up, then down.
    expect(after(up, peak(0.5, 0.3)), closeTo(0, 0.02));
    expect(after(up, peak(0.5, 0.95)), closeTo(0.5, 0.02));
    expect(after(peak(0.5, 0.7), peak(0.5, 0.95)), closeTo(0, 0.02));
    // The flap travels out to the tips.
    expect(after(up, peak(0.25, 0.05)), closeTo(0.24, 0.02));
    expect(after(up, peak(0.02, 0.05)), closeTo(0.46, 0.02));
    // While the wings are up the lower rows are dim, and the other way round.
    expect(at(0.5, 0.05, up), closeTo(1, 0.01));
    expect(at(0.5, 0.95, up), lessThan(0.25));
    // Keys stay softly lit.
    for (final t in [0.0, 0.2, 0.5, 0.8]) {
      expect(at(0.3, 0.5, t), greaterThanOrEqualTo(0.19));
    }
  });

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
    // Off: the effect row is disabled, and there is no glow-width slider.
    final effect = find.byKey(const ValueKey('decor-effect'));
    expect(tester.widget<ListTile>(effect).enabled, isFalse);
    expect(find.byKey(const ValueKey('decor-glow-width')), findsNothing);
    // One place for effects: no toggles beside the list.
    for (final gone in [
      'decor-static-border',
      'decor-rgb-borders',
      'decor-breathing',
      'decor-shine',
      'decor-pattern',
    ]) {
      expect(find.byKey(ValueKey(gone)), findsNothing, reason: gone);
    }

    await tester.tap(find.byKey(const ValueKey('decor-enabled')));
    await tester.pump();
    expect(service.decor.value.enabled, isTrue);
    expect(tester.widget<ListTile>(effect).enabled, isTrue);

    // The default rainbow has one direction.
    await tester.tap(find.byKey(const ValueKey('decor-direction')));
    await tester.pump(const Duration(milliseconds: 300));
    await tester.tap(find.text('Left center → right center').last);
    await tester.pump(const Duration(milliseconds: 300));

    // Breathing replaces it and uses the one light color.
    await tester.tap(effect);
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('decor-effect-breathing')));
    await _settle(tester);
    expect(find.byKey(const ValueKey('decor-direction')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('decor-static-swatch-violet')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 600));
    final saved = KeyboardDecor.decode(
      core.settings['keyboard_decoration'] as String?,
    );
    expect(saved.enabled, isTrue);
    expect(saved.effect, KeyboardLightEffect.breathing);
    expect(saved.rgbBorders, isFalse);
    expect(saved.breathingColor, 0xffb49cff);
    expect(saved.staticColor, 0xffb49cff);
    // The direction carries over to the next effect that moves.
    expect(saved.patternDirection, KeyboardLightDirection.leftToRight);

    // Leaving before the save timer fires still saves.
    await tester.tap(effect);
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('decor-effect-steady')));
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('decor-static-swatch-pink')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('decor-terminal')));
    await tester.pump();
    await tester.pumpWidget(const SizedBox());
    await tester.pump();
    final finalSaved = KeyboardDecor.decode(
      core.settings['keyboard_decoration'] as String?,
    );
    expect(finalSaved.terminal, isFalse);
    expect(finalSaved.effect, KeyboardLightEffect.steady);
    expect(finalSaved.staticColor, 0xffff4081);
    expect(finalSaved.breathing, isFalse);
  });

  testWidgets('the decoration screen fits 360 dp and picks any effect', (
    tester,
  ) async {
    final core = _Core();
    tester.view.physicalSize = const Size(360, 720);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    service.decor.value = const KeyboardDecor(enabled: true)
        .withEffect(KeyboardLightEffect.colorWave);
    await tester.pumpWidget(
      MaterialApp(home: KeyboardDecorationScreen(core: core)),
    );
    await tester.pump();
    final list = find.byKey(const ValueKey('decor-list'));
    // Direction and color show for an effect that uses them; scrolling the whole screen at
    // 360 dp finds no overflow.
    bool shown(String key) => find.byKey(ValueKey(key)).evaluate().isNotEmpty;
    var sawDirection = false, sawColor = false;
    for (var i = 0; i < 30; i++) {
      sawDirection |= shown('decor-direction');
      sawColor |= shown('decor-static-color');
      await tester.drag(list, const Offset(0, -200));
      await tester.pump();
    }
    expect(sawDirection, isTrue);
    expect(sawColor, isTrue);
    expect(tester.takeException(), isNull);

    Future<void> pick(KeyboardLightEffect e) async {
      await _reveal(
        tester,
        find.byKey(const ValueKey('decor-effect')),
        list,
        -200,
      );
      await tester.tap(find.byKey(const ValueKey('decor-effect')));
      await _settle(tester);
      await _reveal(
        tester,
        find.byKey(ValueKey('decor-effect-${e.name}')),
        find.byKey(const ValueKey('decor-effect-list')),
        150,
      );
      expect(tester.takeException(), isNull);
      await tester.tap(find.byKey(ValueKey('decor-effect-${e.name}')));
      await _settle(tester);
      expect(service.decor.value.effect, e);
    }

    // Every effect is in the one list, Wing flap included.
    await pick(KeyboardLightEffect.spiral);
    expect(
      service.decor.value.breathing || service.decor.value.rgbBorders,
      isFalse,
    );
    expect(find.byKey(const ValueKey('decor-direction')), findsNothing);
    expect(find.byKey(const ValueKey('decor-static-color')), findsNothing);
    await pick(KeyboardLightEffect.wingFlap);
    expect(service.decor.value.pattern, KeyboardLightPattern.wingFlap);
    await pick(KeyboardLightEffect.ripple);
    await tester.pump(const Duration(milliseconds: 500));
    final saved = KeyboardDecor.decode(
      core.settings['keyboard_decoration'] as String?,
    );
    expect(saved.effect, KeyboardLightEffect.ripple);
    // Ripple can be tried on the preview keys.
    await _reveal(
      tester,
      find.byKey(const ValueKey('unexpected-key-g')),
      list,
      -200,
    );
    await tester.tap(find.byKey(const ValueKey('unexpected-key-g')));
    await tester.pump(const Duration(milliseconds: 300));
    expect(tester.takeException(), isNull);
  });

  testWidgets(
    'the keyboard settings fit 360 dp and reset only after confirming',
    (tester) async {
      final core = _Core();
      tester.view.physicalSize = const Size(360, 720);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      CoveyKeyboardSettingsScreen.debugIsAndroid = true;
      addTearDown(() => CoveyKeyboardSettingsScreen.debugIsAndroid = null);
      final kb = CoveyKeyboardService.instance;
      final before = kb.keyConfig.value;
      addTearDown(() => kb.keyConfig.value = before);
      kb.keyConfig.value = before.copyWith(rowHeight: 56);
      await tester.pumpWidget(
        MaterialApp(home: CoveyKeyboardSettingsScreen(core: core)),
      );
      await tester.pump();
      // Cached settings show at once, without a loading bar.
      expect(find.byType(LinearProgressIndicator), findsNothing);
      expect(find.text('56 dp'), findsOneWidget);
      final list = find.byKey(const ValueKey('covey-keyboard-settings-list'));
      await _reveal(
        tester,
        find.byKey(const ValueKey('keyboard-advanced')),
        list,
        200,
      );
      await tester.tap(find.byKey(const ValueKey('keyboard-advanced')));
      await tester.pumpAndSettle();
      await _reveal(
        tester,
        find.byKey(const ValueKey('keyboard-reset')),
        list,
        200,
      );
      expect(tester.takeException(), isNull);
      await tester.tap(find.byKey(const ValueKey('keyboard-reset')));
      await tester.pumpAndSettle();
      expect(find.text('Reset keyboard settings?'), findsOneWidget);
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(kb.keyConfig.value.rowHeight, 56);
      await tester.tap(find.byKey(const ValueKey('keyboard-reset')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('keyboard-reset-confirm')));
      await tester.pumpAndSettle();
      expect(
        kb.keyConfig.value.rowHeight,
        const TerminalKeyboardConfig().rowHeight,
      );
      expect(tester.takeException(), isNull);
    },
  );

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

  test('a skin is saved by id and counts as an effect', () {
    const d = KeyboardDecor(
      enabled: true,
      rgbBorders: false,
      skin: 'spill-wings',
    );
    expect(d.hasSkin, isTrue);
    expect(d.active, isTrue);
    final back = KeyboardDecor.decode(d.encode());
    expect(back.skin, 'spill-wings');
    expect(back, isNot(back.copyWith(skin: 'other')));
    expect(const KeyboardDecor().toJson(), isNot(contains('skin')));
    expect(d.copyWith(skin: '').hasSkin, isFalse);
    // An id that could not name a file is dropped.
    expect(
      KeyboardDecor.fromJson({'enabled': true, 'skin': '../x'}).skin,
      isEmpty,
    );
  });

  testWidgets('the decoration screen imports and chooses a skin at 360 dp', (
    tester,
  ) async {
    final downloads = Directory.systemTemp.createTempSync('covey-skin-export-');
    addTearDown(() => downloads.deleteSync(recursive: true));
    final core = _Core(testDownloads: downloads);
    tester.view.physicalSize = const Size(360, 720);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    // A broken file in the folder is listed with its reason.
    File('${skinDir.path}/broken.json').writeAsStringSync('{ "id": ');
    await tester.runAsync(skins.refresh);
    await tester.pumpWidget(
      MaterialApp(home: KeyboardDecorationScreen(core: core)),
    );
    await tester.pump();

    /// Lets file reads and writes finish (each step needs real time) until [done].
    Future<void> io(bool Function() done) async {
      for (var i = 0; i < 100 && !done(); i++) {
        await tester.runAsync(
          () => Future<void>.delayed(const Duration(milliseconds: 10)),
        );
        await tester.pump(const Duration(milliseconds: 20));
      }
      await tester.pump(const Duration(milliseconds: 300));
    }

    final row = find.byKey(const ValueKey('decor-skin'));
    expect(row, findsOneWidget);
    expect(find.text('Skin: none'), findsOneWidget);
    expect(
      find.text('Import a keyboard look from a file or text'),
      findsOneWidget,
    );

    await tester.tap(row);
    await _settle(tester);
    expect(find.byKey(const ValueKey('decor-skin-list')), findsOneWidget);
    expect(find.byKey(const ValueKey('decor-skin-none')), findsOneWidget);
    expect(
      find.byKey(const ValueKey('decor-skin-problem-broken.json')),
      findsOneWidget,
    );
    expect(
      find.textContaining('broken.json: This is not valid JSON'),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
    await tester.tap(find.byKey(const ValueKey('decor-skin-import')));
    await _settle(tester);

    // Invalid JSON: the reason shows in the dialog, which stays open.
    final field = find.byKey(const ValueKey('decor-skin-import-text'));
    await tester.enterText(field, '{ "covey_keyboard_skin": 1, ');
    final error = find.byKey(const ValueKey('decor-skin-import-error'));
    await tester.tap(find.byKey(const ValueKey('decor-skin-import-apply')));
    await io(() => error.evaluate().isNotEmpty);
    expect(error, findsOneWidget);
    expect(tester.widget<Text>(error).data, contains('not valid JSON'));
    expect(find.byType(SnackBar), findsNothing);

    // The example from the guide imports, is chosen and turns decorations on.
    final guide = File('assets/keyboard_skins/GUIDE.md').readAsStringSync();
    final start = guide.indexOf('```json\n') + '```json\n'.length;
    final example = guide.substring(start, guide.indexOf('```', start));
    expect(jsonDecode(example), isA<Map<String, dynamic>>());
    await tester.enterText(field, example);
    await tester.pump();
    expect(error, findsNothing);
    await tester.tap(find.byKey(const ValueKey('decor-skin-import-apply')));
    await io(() => field.evaluate().isEmpty);
    expect(field, findsNothing);
    expect(File('${skinDir.path}/spill-wings.json').existsSync(), isTrue);
    expect(service.decor.value.skin, 'spill-wings');
    expect(service.decor.value.enabled, isTrue);
    expect(find.text('Skin: Spill wings'), findsOneWidget);
    expect(keyboardDecorSummary(service.decor.value), 'Spill wings skin');
    await tester.tap(row);
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('decor-skin-export')));
    await io(() => core.exported != null);
    expect(File(core.exported!).uri.pathSegments.last, 'spill-wings.json');
    expect(File(core.exported!).readAsStringSync(), example.trim());

    // The skin's light and texture replace the chosen ones, so those rows say so.
    final effect = find.byKey(const ValueKey('decor-effect'));
    expect(tester.widget<ListTile>(effect).enabled, isFalse);
    expect(
      find.descendant(of: effect, matching: find.text('Set by the skin')),
      findsOneWidget,
    );
    expect(find.byKey(const ValueKey('decor-direction')), findsNothing);
    final texture = find.byKey(const ValueKey('decor-texture'));
    final list = find.byKey(const ValueKey('decor-list'));
    await _reveal(tester, texture, list, 200);
    expect(tester.widget<ListTile>(texture).enabled, isFalse);
    expect(
      find.descendant(of: texture, matching: find.text('Set by the skin')),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
    await tester.pump(const Duration(milliseconds: 500));
    expect(
      KeyboardDecor.decode(core.settings['keyboard_decoration'] as String?)
          .skin,
      'spill-wings',
    );

    // The sheet lists the imported skin with a delete button; None turns the skin off.
    await _reveal(tester, row, list, -200);
    await tester.tap(row);
    await _settle(tester);
    expect(tester.takeException(), isNull);
    // Deleting says which file goes; Cancel keeps it.
    await tester.tap(
      find.byKey(const ValueKey('decor-skin-delete-spill-wings')),
    );
    await _settle(tester);
    expect(
      find.textContaining('${skinDir.path}/spill-wings.json'),
      findsOneWidget,
    );
    await tester.tap(find.text('Cancel'));
    await _settle(tester);
    expect(File('${skinDir.path}/spill-wings.json').existsSync(), isTrue);
    await tester.tap(find.byKey(const ValueKey('decor-skin-none')));
    await _settle(tester);
    expect(service.decor.value.skin, isEmpty);
    expect(find.text('Skin: none'), findsOneWidget);
    expect(tester.widget<ListTile>(effect).enabled, isTrue);
  });
}
