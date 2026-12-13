// Debug-only preview of an agent chat with Live mode and Read aloud, served by canned data (no agent, pairing or download), for portrait Waydroid checks: flutter run -t tool/live_chat_preview.dart.
// ignore_for_file: invalid_use_of_visible_for_testing_member
import 'dart:async';

import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/live_voice.dart';
import 'package:covey/features/read_aloud.dart';
import 'package:covey/features/terminal_voice.dart';
import 'package:flutter_driver/driver_extension.dart';
import 'package:material_ui/material_ui.dart';

/// Real Android speech recognition instead of the scripted one (shows its failure states).
const _realEars = bool.fromEnvironment('PREVIEW_REAL_EARS');

late _Thread _thread;

class _Client extends ChatClient {
  _Client() : super('/nonexistent/covey-preview.sock');

  int _n = 0;

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (path.endsWith('/prompt') && body is Map) {
      _thread.add({
        'id': 'u${++_n}',
        'kind': 'user',
        'text': '${body['text']}',
      });
      unawaited(_turn());
      return {};
    }
    if (path.endsWith('/quota')) return {'quotas': const []};
    if (path == '/system') {
      // The chat device's use, as `GET /v1/chat/system` reports it.
      final t = DateTime.now().second;
      return {
        'cpu_available': true,
        'cpu_percent': 10 + t % 40,
        'ram_available': true,
        'ram_percent': 52,
        'ram_used_gb': 4.1,
        'ram_total_gb': 7.8,
        'gpu_available': true,
        'gpu_percent': 3 + t % 7,
      };
    }
    return {};
  }

  Future<void> _turn() async {
    Future<void> wait(int ms) =>
        Future<void>.delayed(Duration(milliseconds: ms));
    await wait(500);
    _thread.state = 'working';
    await wait(900);
    _thread.add({
      'id': 'p$_n',
      'kind': 'text',
      'text': 'Theek hai, main tests chala raha hoon.',
    });
    await wait(700);
    _thread.add({
      'id': 'x$_n',
      'kind': 'tool',
      'tool': {
        'title': 'flutter test test/read_aloud_live_test.dart',
        'kind': 'execute',
        'status': 'completed',
        'output': '00:01 +5: All tests passed!',
      },
    });
    await wait(1500);
    _thread.add({
      'id': 'f$_n',
      'kind': 'text',
      'text':
          '**Sab 5 tests pass ho gaye.** Live mode ab sunta hai, bhejta hai aur jawab parh kar '
          'sunata hai.\n\n```\n00:01 +5: All tests passed!\n```\n\n'
          '- Changed `/home/afzl/proj/lib/features/chat/live_voice.dart`',
    });
    _thread.state = 'idle';
  }
}

class _Thread extends ChatThread {
  _Thread(super.client, super.host, super.id);

  @override
  void start() {}

  void add(Map<String, dynamic> it) {
    items.add(it);
    notifyListeners();
  }

  set state(String s) {
    info = {...info, 'status': s};
    notifyListeners();
  }
}

/// Hears a Roman Urdu request the first time, then waits (the screen shows Listening…).
class _ScriptEars implements LiveEars {
  final _ctl = StreamController<dynamic>.broadcast();
  int _starts = 0;

  @override
  Stream<dynamic> get events => _ctl.stream;

  @override
  Future<Map<String, dynamic>> start(
    String language, {
    required bool romanUrdu,
  }) async {
    final n = ++_starts;
    if (n == 1) {
      Timer(const Duration(milliseconds: 1200), () {
        _ctl.add({'type': 'level', 'level': 6});
        _ctl.add({'type': 'partial', 'text': 'tests chala'});
      });
      Timer(const Duration(milliseconds: 2600), () {
        _ctl.add({'type': 'partial', 'text': 'tests chala ke batao kya hua'});
      });
      Timer(const Duration(milliseconds: 5000), () {
        _ctl.add({'type': 'final', 'text': 'tests chala ke batao kya hua'});
      });
    } else {
      Timer(const Duration(milliseconds: 900), () {
        _ctl.add({'type': 'partial', 'text': 'shukriya, ab commit kar do'});
      });
    }
    return {'ok': true};
  }

  @override
  Future<void> stop({bool cancel = true}) async {}
}

void main() {
  enableFlutterDriverExtension();
  WidgetsFlutterBinding.ensureInitialized();
  if (!_realEars) debugLiveEars = _ScriptEars.new;
  final client = _Client();
  _thread = _Thread(client, null, 'preview')
    ..loaded = true
    ..info = {
      'id': 'preview',
      'title': 'Live mode preview',
      'provider': 'claude',
      'provider_name': 'Claude Code',
      'status': 'idle',
      'model': 'opus',
      'cwd': '/data/data/com.termux/files/home/covey',
    }
    ..items.addAll([
      {'id': 'u0', 'kind': 'user', 'text': 'Live mode ka preview dikhao'},
      {
        'id': 't0',
        'kind': 'text',
        'text': 'Yeh chat preview hai. Wave button dabayein aur bolein.',
      },
    ]);
  runApp(
    MaterialApp(
      debugShowCheckedModeBanner: false,
      theme: ThemeData(useMaterial3: true),
      darkTheme: ThemeData(useMaterial3: true, brightness: Brightness.dark),
      home: Builder(
        builder: (context) => Scaffold(
          floatingActionButtonLocation: FloatingActionButtonLocation.centerTop,
          floatingActionButton: FloatingActionButton.small(
            key: const ValueKey('preview-voice-settings'),
            tooltip: 'Settings → Voice',
            onPressed: () => Navigator.of(context).push(
              MaterialPageRoute<void>(
                builder: (_) => Scaffold(
                  appBar: AppBar(title: const Text('Voice')),
                  body: ListView(
                    children: [
                      ReadAloudSettings(core: LocalCore()),
                      const Divider(height: 1),
                      RomanVoiceSettings(core: LocalCore()),
                    ],
                  ),
                ),
              ),
            ),
            child: const Icon(Icons.settings_voice),
          ),
          body: ChatThreadView(
            thread: _thread,
            hostName: (_) => 'This phone',
            onClose: () {},
          ),
        ),
      ),
    ),
  );
}
