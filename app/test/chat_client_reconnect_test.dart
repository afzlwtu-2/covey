// Tests ChatClient reconnect and wake-hook retries when chat.sock binds slightly after app resume.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:covey/features/chat/chat_client.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  late Directory tempDir;

  setUp(() {
    tempDir = Directory.systemTemp.createTempSync('covey-chat-reconnect-');
    ChatClient.onAgentDown = null;
    ChatClient.debugConnectRetryDelays = null;
  });

  tearDown(() {
    ChatClient.onAgentDown = null;
    ChatClient.debugConnectRetryDelays = null;
    if (tempDir.existsSync()) {
      tempDir.deleteSync(recursive: true);
    }
  });

  test(
    'refresh interrupts the current poll and keeps the timeline until reset',
    () async {
      final sockPath = '${tempDir.path}/chat.sock';
      final server = await HttpServer.bind(
        InternetAddress(sockPath, type: InternetAddressType.unix),
        0,
      );
      final polling = Completer<void>();
      final refreshing = Completer<void>();
      final reply = Completer<void>();
      var snapshots = 0;
      server.listen((req) async {
        if (req.uri.queryParameters['after'] != '0') {
          if (!polling.isCompleted) polling.complete();
          return;
        }
        final seq = ++snapshots;
        if (seq == 2) {
          refreshing.complete();
          await reply.future;
        }
        req.response.write(
          jsonEncode({
            'seq': seq,
            'reset': true,
            'items': [
              {'id': 'reply', 'text': 'Snapshot $seq'},
            ],
          }),
        );
        await req.response.close();
      });
      final client = ChatClient(sockPath);
      final thread = ChatThread(client, null, 'chat');
      final applied = Completer<void>();
      thread.addListener(() {
        if (thread.byId('reply')?['text'] == 'Snapshot 2') applied.complete();
      });
      const deadline = Duration(seconds: 3);
      try {
        thread.start();
        await polling.future.timeout(deadline);
        thread.resync();
        await refreshing.future.timeout(deadline);
        expect(thread.items.single['text'], 'Snapshot 1');
        reply.complete();
        await applied.future.timeout(deadline);
        expect(thread.items.single['text'], 'Snapshot 2');
      } finally {
        if (!reply.isCompleted) reply.complete();
        thread.dispose();
        client.close();
        await server.close(force: true);
      }
    },
  );

  test('POST wakes Android agent hook and succeeds once chat.sock binds', () async {
    final sockPath = '${tempDir.path}/chat.sock';
    HttpServer? server;
    var wakeCalls = 0;

    ChatClient.debugConnectRetryDelays = const [
      Duration(milliseconds: 50),
      Duration(milliseconds: 100),
      Duration(milliseconds: 150),
    ];
    ChatClient.onAgentDown = () async {
      wakeCalls++;
      // Simulate libcovey_core.so binding chat.sock shortly after ensureAgent.
      await Future<void>.delayed(const Duration(milliseconds: 80));
      server = await HttpServer.bind(
        InternetAddress(sockPath, type: InternetAddressType.unix),
        0,
      );
      server!.listen((req) async {
        req.response.headers.contentType = ContentType.json;
        req.response.write(jsonEncode({'ok': true, 'method': req.method}));
        await req.response.close();
      });
    };

    final client = ChatClient(sockPath);
    try {
      final res = await client.request(
        'POST',
        null,
        '/accounts/agy-login',
        body: const {'provider': 'claude', 'account': 'work'},
      );
      expect(wakeCalls, 1);
      expect(res, {'ok': true, 'method': 'POST'});
    } finally {
      client.close();
      await server?.close(force: true);
    }
  });

  test(
    'POST does not retry after the socket connected and dropped mid-response',
    () async {
      final sockPath = '${tempDir.path}/chat.sock';
      var hits = 0;
      final rawServer = await ServerSocket.bind(
        InternetAddress(sockPath, type: InternetAddressType.unix),
        0,
      );
      rawServer.listen((socket) {
        hits++;
        socket.destroy();
      });

      final client = ChatClient(sockPath);
      try {
        await expectLater(
          () => client.request('POST', null, '/sessions', body: const {}),
          throwsA(isA<ChatError>().having((e) => e.code, 'code', 'agent_down')),
        );
        expect(hits, 1);
      } finally {
        client.close();
        await rawServer.close();
      }
    },
  );

  test(
    'an older Covey without a route says to update it, not a parse error',
    () async {
      final sockPath = '${tempDir.path}/chat.sock';
      final server = await HttpServer.bind(
        InternetAddress(sockPath, type: InternetAddressType.unix),
        0,
      );
      server.listen((req) async {
        req.response.statusCode = HttpStatus.notFound;
        req.response.write('404 page not found');
        await req.response.close();
      });
      final client = ChatClient(sockPath);
      try {
        await expectLater(
          client.projectTargets('peer'),
          throwsA(
            isA<ChatError>()
                .having((e) => e.code, 'code', 'too_old')
                .having((e) => e.message, 'message', contains('update it')),
          ),
        );
      } finally {
        client.close();
        await server.close(force: true);
      }
    },
  );
  test(
    'a dropped link to another device says so and a read asks again',
    () async {
      final sockPath = '${tempDir.path}/chat.sock';
      var hits = 0;
      final rawServer = await ServerSocket.bind(
        InternetAddress(sockPath, type: InternetAddressType.unix),
        0,
      );
      rawServer.listen((socket) {
        hits++;
        socket.destroy(); // the agent cut its relay link mid-request
      });
      final client = ChatClient(sockPath);
      try {
        await expectLater(
          () => client.request('GET', 'peer', ''),
          throwsA(
            isA<ChatError>()
                .having((e) => e.code, 'code', 'peer_link')
                .having((e) => e.message, 'message', contains('that device')),
          ),
        );
        expect(hits, 2);
      } finally {
        client.close();
        await rawServer.close();
      }
    },
  );
}
