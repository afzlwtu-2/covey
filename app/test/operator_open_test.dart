// A page an agent opens with `covey operator open` reaches the chat screen once, only when it arrives live (not on the first load).
import 'dart:async';

import 'package:covey/features/chat/chat_client.dart';
import 'package:flutter_test/flutter_test.dart';

class _Events extends ChatClient {
  _Events() : super('/nonexistent/chat.sock');
  final replies = StreamController<Map<String, dynamic>>();
  late final _it = StreamIterator(replies.stream);

  @override
  Future<Map<String, dynamic>> events(
    String? host,
    String id,
    int after, {
    int wait = 25,
    bool focus = false,
    bool mobileHistory = false,
    bool shown = false,
  }) async {
    if (!await _it.moveNext()) throw StateError('done');
    return _it.current;
  }
}

void main() {
  test('only live open items are handed to the screen, once', () async {
    ChatPresence.debugShown = true;
    addTearDown(() => ChatPresence.debugShown = null);
    final client = _Events();
    final t = ChatThread(client, 'laptop', 'c1')..start();
    final now = DateTime.now().millisecondsSinceEpoch;
    client.replies.add({
      'seq': 1,
      'reset': true,
      'items': [
        {
          'id': 'o-old',
          'kind': 'open',
          'text': 'http://localhost:1/',
          'time': now,
        },
      ],
    });
    await pumpEventQueue();
    expect(t.items, hasLength(1));
    expect(t.takeOpens(), isEmpty);
    client.replies.add({
      'seq': 2,
      'items': [
        {
          'id': 'o-new',
          'kind': 'open',
          'text': 'http://localhost:3000/',
          'time': now,
          'target': 'poco',
        },
        {
          'id': 'o-stale',
          'kind': 'open',
          'text': 'http://localhost:4/',
          'time': now - 600000,
        },
      ],
    });
    await pumpEventQueue();
    final opens = t.takeOpens();
    expect(opens.map((o) => o['id']), ['o-new']);
    expect(opens.single['target'], 'poco');
    expect(t.takeOpens(), isEmpty);
    t.dispose();
    await client.replies.close();
  });
}
