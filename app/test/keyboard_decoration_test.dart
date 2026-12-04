import 'package:covey/core/bridge.dart';
import 'package:covey/features/covey_keyboard.dart';
import 'package:covey/features/keyboard_decoration.dart';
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
      keyBacklight: true,
      breathing: true,
      shine: false,
      color: 'rgb',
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
      'color': 'plaid',
      'enabled': 'yes',
    });
    expect(wild.speed, KeyboardDecor.maxSpeed);
    expect(wild.brightness, KeyboardDecor.minBrightness);
    expect(wild.glowWidth, KeyboardDecor.minGlow);
    expect(wild.color, 'theme');
    expect(wild.enabled, isFalse);
    expect(
      const KeyboardDecor(
        enabled: true,
        terminal: false,
      ).on(terminalKeyboard: true),
      isFalse,
    );
    expect(
      const KeyboardDecor(enabled: true, rgbEdge: false, shine: false).active,
      isFalse,
    );
  });

  testWidgets('the Covey keyboard paints the chosen effects and key lights', (
    tester,
  ) async {
    await tester.pumpWidget(
      const MaterialApp(
        home: Scaffold(
          body: Align(
            alignment: Alignment.bottomCenter,
            child: CoveyKeyboard(),
          ),
        ),
      ),
    );
    expect(find.byKey(const ValueKey('covey-keyboard')), findsOneWidget);
    expect(
      find.byKey(const ValueKey('covey-keyboard-decoration')),
      findsNothing,
    );

    service.decor.value = const KeyboardDecor(
      enabled: true,
      keyBacklight: true,
      breathing: true,
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    expect(
      find.byKey(const ValueKey('covey-keyboard-decoration')),
      findsOneWidget,
    );
    // Every key carries its own light.
    final lit = find.descendant(
      of: find.byType(KeyBacklight),
      matching: find.byType(CustomPaint),
    );
    expect(lit, findsAtLeastNWidgets(30));
    expect(tester.takeException(), isNull);

    // Text-box keyboard switched off in "Where": plain again.
    service.decor.value = service.decor.value.copyWith(covey: false);
    await tester.pump();
    expect(
      find.byKey(const ValueKey('covey-keyboard-decoration')),
      findsNothing,
    );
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
    await tester.tap(find.text('Rainbow'));
    await tester.pump(const Duration(milliseconds: 600));
    expect(service.decor.value.breathing, isTrue);
    expect(service.decor.value.color, 'rgb');
    final saved = KeyboardDecor.decode(
      core.settings['keyboard_decoration'] as String?,
    );
    expect(saved.enabled, isTrue);
    expect(saved.breathing, isTrue);
    expect(saved.color, 'rgb');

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
