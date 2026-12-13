// Tests the voice box's English / Roman Urdu switch: it reports the picked language, saves it
// for the Covey keyboard and the terminal, and a later terminal save keeps it.
import 'dart:async';
import 'dart:convert';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/covey_keyboard.dart';
import 'package:covey/features/local_terminal.dart';
import 'package:covey/features/terminal_voice.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  _Core(this.saved);
  final frames = StreamController<String>();
  Map<String, dynamic> saved;
  final updates = <Map<String, dynamic>>[];

  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async {
    if (update != null) {
      updates.add(update);
      saved = {...saved, ...update};
    }
    return saved;
  }

  @override
  Future<LocalTerminalLink> openLocalTerminal(
    Map<String, dynamic> request,
  ) async => LocalTerminalLink(frames.stream, (_) async {}, () async {});
}

String _savedLanguage(_Core core) =>
    (jsonDecode(core.saved['terminal_keyboard_config'] as String)
            as Map)['voice_language']
        as String;

void main() {
  tearDown(() => debugDefaultTargetPlatformOverride = null);

  testWidgets('the switch picks Roman Urdu and back to the English setting', (
    tester,
  ) async {
    debugDefaultTargetPlatformOverride = TargetPlatform.android;
    final picked = <String>[];
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: VoiceTypingSheet(
            core: _Core(const {}),
            language: 'en-PK',
            onLanguage: picked.add,
          ),
        ),
      ),
    );
    await tester.pump();
    ChoiceChip chip(String key) =>
        tester.widget<ChoiceChip>(find.byKey(ValueKey(key)));
    expect(chip('voice-lang-english').selected, isTrue);
    expect(chip('voice-lang-roman-urdu').selected, isFalse);
    await tester.tap(find.byKey(const ValueKey('voice-lang-roman-urdu')));
    await tester.pump();
    expect(picked, [TerminalKeyboardConfig.romanUrdu]);
    expect(chip('voice-lang-roman-urdu').selected, isTrue);
    await tester.tap(find.byKey(const ValueKey('voice-lang-english')));
    await tester.pump();
    // English returns to the configured English variant, not the device language.
    expect(picked.last, 'en-PK');
    debugDefaultTargetPlatformOverride = null;
  });

  test('saveVoiceLanguage keeps the other keyboard settings', () async {
    final core = _Core({
      'terminal_keyboard_config': jsonEncode(
        const TerminalKeyboardConfig(
          fontPresets: [10, 20],
          voiceAutoRun: true,
        ).toJson(),
      ),
    });
    await saveVoiceLanguage(core, TerminalKeyboardConfig.romanUrdu);
    expect(_savedLanguage(core), TerminalKeyboardConfig.romanUrdu);
    final cfg = TerminalKeyboardConfig.fromJson(
      jsonDecode(core.saved['terminal_keyboard_config'] as String)
          as Map<String, dynamic>,
    );
    expect(cfg.fontPresets, [10, 20]);
    expect(cfg.voiceAutoRun, isTrue);
    expect(
      CoveyKeyboardService.instance.keyConfig.value.voiceLanguage,
      TerminalKeyboardConfig.romanUrdu,
    );
    await saveVoiceLanguage(core, '');
  });

  testWidgets(
    'the terminal saves the switch and keeps a choice made elsewhere',
    (tester) async {
      debugDefaultTargetPlatformOverride = TargetPlatform.android;
      final core = _Core({
        'terminal_keyboard_config': jsonEncode(
          const TerminalKeyboardConfig().toJson(),
        ),
      });
      addTearDown(core.frames.close);
      final key = GlobalKey<LocalTerminalScreenState>();
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: LocalTerminalScreen(key: key, core: core),
          ),
        ),
      );
      await tester.pumpAndSettle();
      unawaited(key.currentState!.openVoiceTyping());
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('voice-lang-roman-urdu')));
      await tester.pumpAndSettle();
      expect(_savedLanguage(core), TerminalKeyboardConfig.romanUrdu);
      Navigator.of(
        tester.element(find.byKey(const ValueKey('voice-typing-sheet'))),
      ).pop();
      await tester.pumpAndSettle();

      // A voice box opened from the Covey keyboard elsewhere picks English again;
      // the terminal's next save of something else must not bring Urdu back.
      await saveVoiceLanguage(core, '');
      key.currentState!.cycleFontPreset();
      await tester.pumpAndSettle();
      expect(_savedLanguage(core), '');
      debugDefaultTargetPlatformOverride = null;
      await tester.pump(const Duration(seconds: 2));
    },
  );
}
