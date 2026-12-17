import 'dart:async';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/local_terminal.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  final frames = StreamController<String>();
  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async => const {};
  @override
  Future<LocalTerminalLink> openLocalTerminal(
    Map<String, dynamic> request,
  ) async => LocalTerminalLink(frames.stream, (_) async {}, () async {});
}

void main() {
  test('the keyboard gear key opens keyboard settings, also after an update', () {
    expect(const TerminalKeyboardConfig().configKeyAction, 'keyboard_settings');
    // Before version 3 "terminal_settings" was labelled Covey Keyboard Settings.
    final old = TerminalKeyboardConfig.fromJson({
      'config_version': 2,
      'config_key_action': 'terminal_settings',
      'space_north_action': 'termux_settings',
    });
    expect(old.configKeyAction, 'keyboard_settings');
    expect(old.spaceNorthAction, 'keyboard_settings');
    // Chosen under the new labels: the terminal sheet stays the terminal sheet.
    final chosen = TerminalKeyboardConfig.fromJson({
      'config_version': 3,
      'config_key_action': 'terminal_settings',
    });
    expect(chosen.configKeyAction, 'terminal_settings');
    expect(
      TerminalKeyboardConfig.fromJson(
        const TerminalKeyboardConfig(configKeyAction: 'app_settings').toJson(),
      ).configKeyAction,
      'app_settings',
    );
  });

  test('Enter-up migrates to voice typing only from the old default', () {
    final legacy = TerminalKeyboardConfig.fromJson({
      'enter_north_action': 'command_palette',
    });
    expect(legacy.enterNorthAction, 'voice_typing');
    final custom = TerminalKeyboardConfig.fromJson({
      'enter_north_action': 'paste',
    });
    expect(custom.enterNorthAction, 'paste');
    final chosenLater = TerminalKeyboardConfig.fromJson({
      'config_version': 2,
      'enter_north_action': 'command_palette',
    });
    expect(chosenLater.enterNorthAction, 'command_palette');
    final roundTrip = TerminalKeyboardConfig.fromJson(
      const TerminalKeyboardConfig(
        fontPresets: [10, 20],
        voiceLanguage: 'ur-PK',
        voiceAutoRun: true,
      ).toJson(),
    );
    expect(roundTrip.fontPresets, [10, 20]);
    expect(roundTrip.voiceLanguage, 'ur-PK');
    expect(roundTrip.voiceAutoRun, isTrue);
    expect(roundTrip.voicePreferOffline, isTrue);
    expect(roundTrip.voiceEngine, 'system');
    expect(
      TerminalKeyboardConfig.fromJson(
        const TerminalKeyboardConfig(voiceEngine: 'parakeet').toJson(),
      ).voiceEngine,
      'parakeet',
    );
    expect(
      TerminalKeyboardConfig.fromJson({'voice_engine': 'cloud'}).voiceEngine,
      'system',
    );
  });

  test('font presets parse, sort, dedupe and reject bad input', () {
    expect(TerminalKeyboardConfig.parseFontPresets('17, 11 13.5 11'), [
      11.0,
      13.5,
      17.0,
    ]);
    expect(TerminalKeyboardConfig.parseFontPresets('12'), isNull);
    expect(TerminalKeyboardConfig.parseFontPresets('4, 40'), isNull);
    expect(TerminalKeyboardConfig.parseFontPresets([9, 14.26]), [9.0, 14.5]);
  });

  testWidgets('Aa cycles presets and voice typing opens its panel', (
    tester,
  ) async {
    final core = _Core();
    addTearDown(core.frames.close);
    final key = GlobalKey<LocalTerminalScreenState>();
    final sizes = <double>[];
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: LocalTerminalScreen(
            key: key,
            core: core,
            onConfigChanged: (c) => sizes.add(c.fontSize),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    key.currentState!.cycleFontPreset();
    await tester.pump();
    key.currentState!.cycleFontPreset();
    await tester.pump();
    key.currentState!.cycleFontPreset();
    await tester.pump();
    expect(sizes.where((s) => s != 13.5).take(2), [17.0, 11.0]);
    expect(sizes.last, 13.5);
    await tester.pump(const Duration(seconds: 2));

    unawaited(key.currentState!.openVoiceTyping());
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('voice-typing-sheet')), findsOneWidget);
    // Off Android the panel explains why and offers nothing to insert.
    expect(find.text('Voice typing unavailable'), findsOneWidget);
    final insert = tester.widget<ButtonStyleButton>(
      find.byKey(const ValueKey('voice-typing-insert')),
    );
    expect(insert.onPressed, isNull);
  });

  test('device keyboard and Roman Urdu settings round-trip', () {
    final defaults = TerminalKeyboardConfig.fromJson(const {});
    expect(defaults.useSystemKeyboard, isFalse);
    final cfg = TerminalKeyboardConfig.fromJson({
      ...defaults.toJson(),
      'use_system_keyboard': true,
      'voice_language': TerminalKeyboardConfig.romanUrdu,
    });
    expect(cfg.useSystemKeyboard, isTrue);
    expect(cfg.voiceLanguage, TerminalKeyboardConfig.romanUrdu);
    final again = TerminalKeyboardConfig.fromJson(cfg.toJson());
    expect(again.useSystemKeyboard, isTrue);
    expect(voiceLanguageLabel(again.voiceLanguage), 'Urdu → Roman Urdu');
    expect(voiceLanguageLabel(''), 'Device language');
    expect(voiceLanguageLabel('de-DE'), 'de-DE');
  });
}
