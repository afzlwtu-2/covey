// Tests that a chat's long poll restarts with the owner's new presence (active=1/0) over a real Unix socket, and counts as watched only while a view shows it in front.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:covey/features/chat/chat_client.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('a presence change restarts the open poll with active=0', () async {
    final dir = await Directory.systemTemp.createTemp('covey-presence');
    addTearDown(() => dir.delete(recursive: true));
    addTearDown(() => ChatPresence.debugActive = null);
    final path = '${dir.path}/chat.sock';
    final server = await HttpServer.bind(
      InternetAddress(path, type: InternetAddressType.unix),
      0,
    );
    addTearDown(() => server.close(force: true));
    final polls = StreamController<Map<String, String>>();
    server.listen((req) async {
      final q = req.uri.queryParameters;
      if (q['after'] == '0') {
        req.response.write(
          jsonEncode({
            'seq': 1,
            'info': {'id': 'c1'},
          }),
        );
        await req.response.close();
        return;
      }
      polls.add(q);
      // Long poll: answers only when the client gives up.
    });

    ChatPresence.debugActive = true;
    final client = ChatClient(path);
    addTearDown(client.close);
    final view = Object();
    final thread = ChatThread(client, null, 'c1')
      ..setView(view, true)
      ..start();
    addTearDown(thread.dispose);
    final seen = StreamIterator(polls.stream);
    expect(await seen.moveNext(), isTrue);
    expect(seen.current['active'], '1');

    ChatPresence.debugActive = false;
    ChatPresence.changes.value++;
    expect(await seen.moveNext().timeout(const Duration(seconds: 5)), isTrue);
    expect(seen.current['active'], '0');
    expect(thread.error, isNull);

    // Owner active again, but another screen (New chat) covers the chat: not watched, so
    // a question there still notifies and chimes.
    ChatPresence.debugActive = true;
    ChatPresence.changes.value++;
    expect(await seen.moveNext().timeout(const Duration(seconds: 5)), isTrue);
    expect(seen.current['active'], '1');
    thread.setView(view, false);
    expect(await seen.moveNext().timeout(const Duration(seconds: 5)), isTrue);
    expect(seen.current['active'], '0');
    // Back in front, then closed: no view left shows it.
    thread.setView(view, true);
    expect(await seen.moveNext().timeout(const Duration(seconds: 5)), isTrue);
    expect(seen.current['active'], '1');
    thread.removeView(view);
    expect(await seen.moveNext().timeout(const Duration(seconds: 5)), isTrue);
    expect(seen.current['active'], '0');
  });

  test(
    'an idle remote chat pauses long polling when owner is inactive',
    () async {
      final dir = await Directory.systemTemp.createTemp(
        'covey-presence-remote',
      );
      addTearDown(() => dir.delete(recursive: true));
      addTearDown(() => ChatPresence.debugActive = null);
      final path = '${dir.path}/chat.sock';
      final server = await HttpServer.bind(
        InternetAddress(path, type: InternetAddressType.unix),
        0,
      );
      addTearDown(() => server.close(force: true));
      var remotePolls = 0;
      server.listen((req) async {
        final q = req.uri.queryParameters;
        if (q['after'] == '0') {
          req.response.write(
            jsonEncode({
              'seq': 1,
              'info': {'id': 'c1', 'status': 'idle'},
            }),
          );
          await req.response.close();
          return;
        }
        remotePolls++;
      });

      ChatPresence.debugActive = false;
      final client = ChatClient(path);
      addTearDown(client.close);
      final thread = ChatThread(client, 'poco', 'c1')..start();
      addTearDown(thread.dispose);
      await Future<void>.delayed(const Duration(milliseconds: 300));
      // Initial sync ran once, then paused because the remote chat is idle and owner is inactive.
      expect(thread.loaded, isTrue);
      expect(remotePolls, 0);
    },
  );
}
