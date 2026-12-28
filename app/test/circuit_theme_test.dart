import 'package:covey/core/window_effects.dart';
import 'package:covey/features/appearance.dart' show mattePaperTheme;
import 'package:covey/features/circuit_theme.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  circuitTransitionTests();
  testWidgets('an unfocused window freezes its theme and becomes opaque', (
    tester,
  ) async {
    final binding = tester.binding;
    binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    final opacity = ValueNotifier<double>(0.65);
    addTearDown(opacity.dispose);
    addTearDown(
      () => binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed),
    );
    await tester.pumpWidget(
      MaterialApp(
        builder: (context, child) =>
            WindowEffects(opacity: opacity, child: child!),
        home: const CircuitBackdrop(motion: true),
      ),
    );
    final backdrop = find.byType(CircuitBackdrop);
    final context = tester.element(backdrop);
    final state = tester.state<CircuitBackdropState>(backdrop);
    final layer = find.ancestor(of: backdrop, matching: find.byType(Opacity));
    expect(state.animating, isTrue);
    expect(tester.widget<Opacity>(layer).opacity, 0.65);

    binding.handleAppLifecycleStateChanged(AppLifecycleState.inactive);
    await tester.pump();
    final phase = state.phase.value;
    await tester.pump(const Duration(seconds: 1));
    expect(state.phase.value, phase);
    expect(state.animating, isFalse);
    expect(TickerMode.valuesOf(context).enabled, isFalse);
    expect(MediaQuery.disableAnimationsOf(context), isTrue);
    expect(tester.widget<Opacity>(layer).opacity, 1);

    opacity.value = 0.8;
    await tester.pump();
    expect(tester.widget<Opacity>(layer).opacity, 1);
    binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    await tester.pump();
    expect(tester.state<CircuitBackdropState>(backdrop), same(state));
    expect(TickerMode.valuesOf(context).enabled, isTrue);
    expect(MediaQuery.disableAnimationsOf(context), isFalse);
    expect(state.animating, isTrue);
    expect(tester.widget<Opacity>(layer).opacity, 0.8);
    await tester.pumpWidget(const SizedBox());
  });
  testWidgets('settings subtitles transition from Matte to Circuit', (
    tester,
  ) async {
    Widget app(ThemeData theme) => MaterialApp(
      theme: theme,
      themeAnimationDuration: Duration.zero,
      home: const Scaffold(
        body: ListTile(title: Text('Theme'), subtitle: Text('Appearance')),
      ),
    );
    await tester.pumpWidget(app(mattePaperTheme()));
    await tester.pumpWidget(app(circuitTheme()));
    await tester.pump(const Duration(milliseconds: 100));
    expect(tester.takeException(), isNull);
    await tester.pumpAndSettle();
  });

  group('Circuit palette', () {
    const p = CircuitPalette.night;
    test('text and accents meet contrast targets on the void', () {
      expect(contrastRatio(p.text, p.void0), greaterThanOrEqualTo(7));
      expect(contrastRatio(p.text, p.void1), greaterThanOrEqualTo(7));
      expect(contrastRatio(p.muted, p.void1), greaterThanOrEqualTo(4.5));
      expect(contrastRatio(p.accent, p.void1), greaterThanOrEqualTo(4.5));
      expect(contrastRatio(p.onAccent, p.accent), greaterThanOrEqualTo(7));
      for (final c in [p.signal, p.warn, p.danger, p.info, p.accent2]) {
        expect(
          contrastRatio(c, p.void1),
          greaterThanOrEqualTo(4.5),
          reason: '$c',
        );
      }
    });

    test('theme carries the palette, fonts and dark scheme', () {
      final t = circuitTheme();
      expect(t.brightness, Brightness.dark);
      expect(t.colorScheme.primary, p.accent);
      expect(t.extension<CircuitPalette>(), p);
      expect(t.textTheme.titleLarge!.fontFamily, 'SpaceGrotesk');
      expect(t.textTheme.bodyMedium!.fontFamily, 'Inter');
      expect(t.scaffoldBackgroundColor, Colors.transparent);
    });

    test('config round-trips and tolerates bad input', () {
      const c = CircuitConfig(motion: false, haptics: true);
      final back = CircuitConfig.decode(c.encode());
      expect(back.motion, isFalse);
      expect(back.haptics, isTrue);
      expect(CircuitConfig.decode('not json').motion, isFalse);
      expect(CircuitConfig.decode(null).haptics, isTrue);
      expect(isCircuitTheme('circuit'), isTrue);
      expect(isCircuitTheme('matte'), isFalse);
    });
  });

  group('Circuit backdrop', () {
    Future<CircuitBackdropState> pump(
      WidgetTester tester, {
      bool motion = true,
      bool reduce = false,
    }) async {
      await tester.pumpWidget(
        MediaQuery(
          data: MediaQueryData(disableAnimations: reduce),
          child: CircuitBackdrop(motion: motion),
        ),
      );
      return tester.state<CircuitBackdropState>(find.byType(CircuitBackdrop));
    }

    testWidgets('animates only with motion on, resumed, animations allowed', (
      tester,
    ) async {
      var s = await pump(tester);
      expect(s.animating, isTrue);
      await tester.pump(const Duration(milliseconds: 300));
      expect(s.phase.value, greaterThan(0));

      tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.paused);
      expect(s.animating, isFalse, reason: 'stops in the background');
      tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
      expect(s.animating, isTrue);

      s = await pump(tester, motion: false);
      expect(s.animating, isFalse);
      s = await pump(tester, reduce: true);
      expect(s.animating, isFalse, reason: 'honours "remove animations"');
      await tester.pumpWidget(const SizedBox());
    });

    testWidgets('the default backdrop stays still and hidden motion pauses', (
      tester,
    ) async {
      await tester.pumpWidget(const MaterialApp(home: CircuitBackdrop()));
      final state = tester.state<CircuitBackdropState>(
        find.byType(CircuitBackdrop),
      );
      await tester.pump(const Duration(seconds: 2));
      expect(state.phase.value, 0);
      await tester.pumpWidget(
        const MaterialApp(
          home: TickerMode(
            enabled: false,
            child: CircuitBackdrop(motion: true),
          ),
        ),
      );
      final hidden = tester.state<CircuitBackdropState>(
        find.byType(CircuitBackdrop),
      );
      expect(hidden.animating, isFalse);
    });
  });

  group('Circuit tap haptics', () {
    late List<String> haptics;
    setUp(() {
      haptics = [];
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, (call) async {
            if (call.method == 'HapticFeedback.vibrate') {
              haptics.add(call.arguments as String);
            }
            return null;
          });
    });
    tearDown(() {
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null);
      CoveyHaptics.enabled = false;
    });

    Widget app({required bool enabled}) => MaterialApp(
      theme: circuitTheme(),
      home: CircuitTapHaptics(
        enabled: enabled,
        child: Scaffold(
          body: ListView(
            children: [
              FilledButton(
                key: const ValueKey('on'),
                onPressed: () {},
                child: const Text('Enabled'),
              ),
              const FilledButton(
                key: ValueKey('off'),
                onPressed: null,
                child: Text('Disabled'),
              ),
              const Text('Plain text', key: ValueKey('plain')),
              SwitchListTile(
                key: const ValueKey('switch'),
                value: false,
                onChanged: (_) {},
                title: const Text('Switch'),
              ),
              const SizedBox(height: 2000),
            ],
          ),
        ),
      ),
    );

    testWidgets('ticks on enabled controls only', (tester) async {
      await tester.pumpWidget(app(enabled: true));
      await tester.tap(find.byKey(const ValueKey('on')));
      expect(haptics, ['HapticFeedbackType.selectionClick']);
      await tester.tap(find.byKey(const ValueKey('switch')));
      expect(haptics, hasLength(2));

      haptics.clear();
      await tester.tap(find.byKey(const ValueKey('off')), warnIfMissed: false);
      await tester.tap(find.byKey(const ValueKey('plain')));
      expect(haptics, isEmpty);

      await tester.drag(
        find.byKey(const ValueKey('on')),
        const Offset(0, -200),
      );
      await tester.pumpAndSettle();
      expect(haptics, isEmpty, reason: 'a drag is not a tap');
    });

    testWidgets('screens can opt out', (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: CircuitTapHaptics(
            enabled: true,
            child: Scaffold(
              body: CircuitHapticsOptOut(
                child: Center(
                  child: FilledButton(
                    onPressed: () {},
                    child: const Text('Key'),
                  ),
                ),
              ),
            ),
          ),
        ),
      );
      await tester.tap(find.text('Key'));
      expect(haptics, isEmpty);
    });

    testWidgets('silent when turned off', (tester) async {
      await tester.pumpWidget(app(enabled: false));
      await tester.tap(find.byKey(const ValueKey('on')));
      expect(haptics, isEmpty);
    });
  });
}

void circuitTransitionTests() {
  group('Circuit page transitions', () {
    // A bright backdrop stands in for the Circuit backdrop behind the navigator. While a screen
    // is pushed, nothing opaque (the theme's near-black surface) may cover it.
    testWidgets('keep the backdrop visible while a screen opens', (
      tester,
    ) async {
      const backdrop = Color(0xFFFF0000);
      final key = GlobalKey();
      await tester.pumpWidget(
        RepaintBoundary(
          key: key,
          child: MaterialApp(
            theme: circuitTheme(),
            builder: (context, child) => Stack(
              fit: StackFit.expand,
              children: [
                const ColoredBox(color: backdrop),
                child!,
              ],
            ),
            home: Scaffold(
              body: Center(
                child: Builder(
                  builder: (context) => FilledButton(
                    onPressed: () => Navigator.of(context).push<void>(
                      MaterialPageRoute(
                        builder: (_) => const Scaffold(body: SizedBox.expand()),
                      ),
                    ),
                    child: const Text('Open'),
                  ),
                ),
              ),
            ),
          ),
        ),
      );
      await tester.tap(find.text('Open'));
      // Part-way through the transition, sample the bottom-left corner (empty on both pages).
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 200));
      final boundary =
          key.currentContext!.findRenderObject()! as RenderRepaintBoundary;
      final pixel = await tester.runAsync(() async {
        final image = await boundary.toImage();
        final data = (await image.toByteData())!;
        final offset = ((image.height - 4) * image.width + 4) * 4;
        return [
          data.getUint8(offset),
          data.getUint8(offset + 1),
          data.getUint8(offset + 2),
        ];
      });
      expect(
        pixel![0],
        greaterThan(200),
        reason: 'backdrop red shows through, got $pixel',
      );
      expect(pixel[1] + pixel[2], lessThan(60));
      await tester.pumpAndSettle();
    });
  });
}
