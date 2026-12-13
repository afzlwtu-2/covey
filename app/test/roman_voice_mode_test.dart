// Tests how Roman Urdu is heard: the saved mode (Automatic, Offline only, Online only) survives a round trip, Live passes it to Android with each listen, and an offline-only listen without Android's Hindi pack explains what to do.
import 'dart:async';
import 'dart:typed_data';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/live_voice.dart';
import 'package:covey/features/covey_keyboard.dart';
import 'package:covey/features/local_terminal.dart';
import 'package:covey/features/read_aloud.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

class _NoPack implements LiveEars {
  @override
  Stream<dynamic> get events => const Stream.empty();
  @override
  Future<Map<String, dynamic>> start(
    String language, {
    required bool romanUrdu,
  }) async => {'ok': false, 'error': 'pack', 'pack': 'supported'};
  @override
  Future<void> stop({bool cancel = true}) async {}
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  test('the Roman Urdu speech mode is saved and defaults to Automatic', () {
    expect(const TerminalKeyboardConfig().voiceRomanEngine, 'auto');
    final offline = const TerminalKeyboardConfig().copyWith(
      voiceRomanEngine: 'offline',
    );
    expect(offline.toJson()['voice_roman_engine'], 'offline');
    expect(
      TerminalKeyboardConfig.fromJson(offline.toJson()).voiceRomanEngine,
      'offline',
    );
    expect(
      TerminalKeyboardConfig.fromJson({'voice_roman_engine': 'bogus'})
          .voiceRomanEngine,
      'auto',
    );
  });

  test('Live asks Android for Roman Urdu with the chosen mode', () async {
    final service = CoveyKeyboardService.instance;
    final before = service.keyConfig.value;
    service.configure(before.copyWith(voiceRomanEngine: 'offline'));
    addTearDown(() => service.configure(before));
    final calls = <MethodCall>[];
    final messenger =
        TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(LocalCore.channel, (call) async {
      calls.add(call);
      return switch (call.method) {
        'speechCapabilities' => {'microphone': true, 'available': true},
        'speechStart' => {'ok': true, 'roman_engine': 'offline'},
        _ => null,
      };
    });
    addTearDown(
      () => messenger.setMockMethodCallHandler(LocalCore.channel, null),
    );
    final ears = AndroidEars(
      null,
      transcribe: (Uint8List a, String m, String l) async => '',
    );
    final r = await ears.start('ur-PK-x-roman', romanUrdu: true);
    expect(r['ok'], isTrue);
    final start = calls.singleWhere((c) => c.method == 'speechStart');
    expect(start.arguments['engine'], 'cloud');
    expect(start.arguments['roman_urdu'], isTrue);
    expect(start.arguments['roman_mode'], 'offline');
  });

  test('offline-only Live without the Hindi pack says how to get it', () async {
    final client = ChatClient('/nonexistent/covey-roman.sock');
    addTearDown(client.close);
    final thread = ChatThread(client, null, 'c1')..loaded = true;
    ReadAloud.instance.debugSpeak = (_, _) {};
    ReadAloud.instance.debugBusy = () => false;
    addTearDown(() {
      ReadAloud.instance.debugSpeak = null;
      ReadAloud.instance.debugBusy = null;
    });
    final live = LiveVoice(
      thread: thread,
      ears: _NoPack(),
      language: TerminalKeyboardConfig.romanUrdu,
      send: (_) async => true,
      answer: (_) async {},
    );
    addTearDown(live.dispose);
    await live.begin();
    expect(live.phase, LivePhase.failed);
    expect(live.message, contains('offline Hindi speech pack'));
  });
}
