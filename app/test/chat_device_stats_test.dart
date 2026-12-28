// Tests the chat device's CPU/RAM/GPU hint in the empty message box: read only while empty, at the chosen interval, and never from a Covey without the endpoint.
import 'dart:async';
import 'dart:io';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_device_stats.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _FakeClient extends ChatClient {
  _FakeClient({this.old = false}) : super('/nonexistent.sock');
  final bool old;
  final hosts = <String?>[];

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    expect(path, '/system');
    hosts.add(host);
    if (old) throw const FormatException('404 page not found');
    return {
      'cpu_available': true,
      'cpu_percent': 12,
      'ram_available': true,
      'ram_percent': 48,
      'gpu_available': false,
    };
  }
}

class _SwitchingClient extends _FakeClient {
  final oldRequest = Completer<dynamic>();

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    hosts.add(host);
    if (host == 'older-phone') return oldRequest.future;
    return {'gpu_available': true, 'gpu_percent': 73};
  }
}

Future<TextEditingController> _pump(WidgetTester tester, ChatClient c) async {
  final input = TextEditingController();
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: SizedBox(
          width: 360,
          child: TextField(
            controller: input,
            decoration: InputDecoration(
              hint: ChatDeviceStatsHint(
                client: c,
                host: 'laptop',
                input: input,
                hint: 'Message',
                hintStyle: null,
                foreground: Colors.white,
                muted: Colors.grey,
                accent: Colors.blue,
              ),
            ),
          ),
        ),
      ),
    ),
  );
  await tester.pump();
  return input;
}

void main() {
  setUp(() => chatStatsIntervalMs.value = 1000);

  testWidgets('the empty box shows the chat device and pauses while typing', (
    tester,
  ) async {
    final c = _FakeClient();
    final input = await _pump(tester, c);
    expect(c.hosts, ['laptop']);
    expect(find.text('Message'), findsOneWidget);
    expect(find.byKey(const ValueKey('chat-device-stats')), findsOneWidget);
    expect(find.textContaining('12%', findRichText: true), findsOneWidget);
    expect(find.textContaining('GPU', findRichText: true), findsNothing);

    await tester.pump(const Duration(milliseconds: 1100));
    expect(c.hosts.length, 2);

    // Typing: no more reads.
    input.text = 'hello';
    await tester.pump(const Duration(seconds: 5));
    expect(c.hosts.length, 2);

    // Sent (the box empties): reading resumes at once.
    input.clear();
    await tester.pump();
    expect(c.hosts.length, 3);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('Off in Settings reads nothing and shows only the hint', (
    tester,
  ) async {
    chatStatsIntervalMs.value = 0;
    final c = _FakeClient();
    await _pump(tester, c);
    await tester.pump(const Duration(seconds: 3));
    expect(c.hosts, isEmpty);
    expect(find.byKey(const ValueKey('chat-device-stats')), findsNothing);
    expect(find.text('Message'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('a Covey without the endpoint is asked once', (tester) async {
    final c = _FakeClient(old: true);
    await _pump(tester, c);
    await tester.pump(const Duration(seconds: 4));
    expect(c.hosts.length, 1);
    expect(find.byKey(const ValueKey('chat-device-stats')), findsNothing);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'switching hosts reads the new GPU while the old request finishes',
    (tester) async {
      final client = _SwitchingClient();
      final input = TextEditingController();
      addTearDown(input.dispose);
      Future<void> show(String host) async {
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: ChatDeviceStatsHint(
                client: client,
                host: host,
                input: input,
                hint: 'Message',
                hintStyle: null,
                foreground: Colors.white,
                muted: Colors.grey,
                accent: Colors.blue,
              ),
            ),
          ),
        );
        await tester.pump();
      }

      await show('older-phone');
      await show('laptop');
      expect(client.hosts, ['older-phone', 'laptop']);
      expect(find.textContaining('73%', findRichText: true), findsOneWidget);
      client.oldRequest.completeError(
        const FormatException('404 page not found'),
      );
      await tester.pump(const Duration(milliseconds: 1100));
      expect(client.hosts, ['older-phone', 'laptop', 'laptop']);
      expect(find.textContaining('73%', findRichText: true), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets('pauses remote device polling when owner is inactive', (
    tester,
  ) async {
    addTearDown(() => ChatPresence.debugActive = null);
    ChatPresence.debugActive = true;
    final c = _FakeClient();
    await _pump(tester, c);
    expect(c.hosts, ['laptop']);

    ChatPresence.debugActive = false;
    ChatPresence.changes.value++;
    await tester.pump(const Duration(seconds: 4));
    expect(c.hosts, ['laptop']);

    ChatPresence.debugActive = true;
    ChatPresence.changes.value++;
    await tester.pump();
    expect(c.hosts.length, 2);
    await tester.pumpWidget(const SizedBox());
  });

  test('desktop appSettings persists chat stats, focus, panel, limits and terminal keys', () async {
    final dir = Directory.systemTemp.createTempSync('covey-stats-persist-');
    addTearDown(() {
      resetChatStatsIntervalForTest();
      if (dir.existsSync()) dir.deleteSync(recursive: true);
    });
    resetChatStatsIntervalForTest();

    final firstCore = LocalCore.withStateForTest(dir.path);
    await Future.wait([
      saveChatStatsInterval(firstCore, 0),
      LocalCore.withStateForTest(dir.path)
          .appSettings(update: {'chat_focus_mode': '1'}),
    ]);
    expect(chatStatsIntervalMs.value, 0);

    // Simulate reopening Covey with fresh in-memory state and a new LocalCore.
    resetChatStatsIntervalForTest();
    expect(chatStatsIntervalMs.value, 2000);
    final reopenedCore = LocalCore.withStateForTest(dir.path);
    await loadChatStatsInterval(reopenedCore);
    expect(chatStatsIntervalMs.value, 0);
    expect((await reopenedCore.appSettings())['chat_focus_mode'], '1');

    // Other desktop settings that previously threw Unsupported desktop setting also persist.
    await reopenedCore.appSettings(
      update: {
        'chat_focus_mode': '1',
        'chat_requests_panel': '0',
        'show_other_model_limits': true,
        'linux_external_terminal': false,
        'linux_terminal_emulator': 'alacritty -e',
      },
    );
    final thirdCore = LocalCore.withStateForTest(dir.path);
    final saved = await thirdCore.appSettings();
    expect(saved['chat_stats_interval_ms'], '0');
    expect(saved['chat_focus_mode'], '1');
    expect(saved['chat_requests_panel'], '0');
    expect(saved['show_other_model_limits'], true);
    expect(saved['linux_external_terminal'], false);
    expect(saved['linux_terminal_emulator'], 'alacritty -e');

    await expectLater(
      thirdCore.appSettings(update: {'chat_stats_interval_ms': 'not-a-number'}),
      throwsArgumentError,
    );
    await expectLater(
      thirdCore.appSettings(update: {'unknown_setting': true}),
      throwsArgumentError,
    );
  });

  testWidgets(
    'ChatStatsSettings shows Off after reopening with saved Off setting',
    (tester) async {
      final dir = Directory.systemTemp.createTempSync('covey-stats-widget-');
      addTearDown(() {
        resetChatStatsIntervalForTest();
        if (dir.existsSync()) dir.deleteSync(recursive: true);
      });
      resetChatStatsIntervalForTest();

      await tester.runAsync(() async {
        final firstCore = LocalCore.withStateForTest(dir.path);
        await saveChatStatsInterval(firstCore, 0);
      });
      resetChatStatsIntervalForTest();
      final reopenedCore = LocalCore.withStateForTest(dir.path);
      await tester.runAsync(() async {
        applyChatStatsSettings(await reopenedCore.startupSettings());
      });

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: ChatStatsSettings(core: reopenedCore)),
        ),
      );
      await tester.pumpAndSettle();

      expect(chatStatsIntervalMs.value, 0);
      expect(find.text('Off'), findsOneWidget);
    },
  );
}
