// Tests chat history paging: a mobile peer chat fetches one bounded batch on scroll and keeps the reading position; this device's own chat loads earlier pages by itself, without a button.
import 'dart:async';

import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _HistoryClient extends ChatClient {
  _HistoryClient() : super('/nonexistent/chat.sock');

  final earlier = Completer<Map<String, dynamic>>();
  final nextEvents = Completer<Map<String, dynamic>>();
  final historyQueries = <Map<String, String>>[];
  String? initialKeep;

  static List<Map<String, dynamic>> messages(int first, int last) => [
    for (var i = first; i < last; i++)
      {
        'id': 'u-$i',
        'kind': 'user',
        'text': 'Message $i picked for the previous conversation.',
      },
  ];

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (path.endsWith('/events')) {
      if (initialKeep != null) return nextEvents.future;
      initialKeep = query?['keep'];
      return {
        'seq': 1,
        'reset': true,
        'more': true,
        'info': {'id': 'test', 'provider': 'codex', 'status': 'working'},
        'items': messages(10, 40),
      };
    }
    if (path.endsWith('/items')) {
      historyQueries.add(query!);
      return earlier.future;
    }
    return <String, dynamic>{};
  }
}

/// Answers each history page at once: 100 older messages, five pages in all.
class _LocalClient extends _HistoryClient {
  int pages = 0;

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (path.endsWith('/items')) {
      historyQueries.add(query!);
      pages++;
      final first = 1000 - pages * 100;
      return {
        'items': _HistoryClient.messages(first, first + 100),
        'more': pages < 5,
      };
    }
    if (path.endsWith('/events') && initialKeep == null) {
      initialKeep = query?['keep'] ?? '';
      return {
        'seq': 1,
        'reset': true,
        'more': true,
        'info': {'id': 'test', 'provider': 'codex', 'status': 'working'},
        'items': _HistoryClient.messages(1000, 1120),
      };
    }
    return super.request(method, host, path, query: query, timeout: timeout);
  }
}

void main() {
  testWidgets('this device\'s chat loads earlier pages without a button', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    ChatPresence.debugShown = true;
    addTearDown(() => ChatPresence.debugShown = null);
    final client = _LocalClient();
    final thread = ChatThread(client, null, 'test', mobileHistory: true);
    await tester.pumpWidget(
      MaterialApp(
        home: ChatThreadView(thread: thread, hostName: (_) => 'This device'),
      ),
    );
    for (var i = 0; i < 6; i++) {
      await tester.pump();
    }
    // Two pages right after opening, the rest as the owner scrolls up.
    expect(client.initialKeep, '');
    expect(client.pages, 2);
    expect(thread.items, hasLength(320));
    expect(find.text('Show earlier messages'), findsNothing);

    await tester.pumpWidget(const SizedBox());
    thread.dispose();
    client.nextEvents.complete({});
    client.close();
    await tester.pump();
  });

  testWidgets('mobile scroll loads a page of earlier messages once', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    ChatPresence.debugShown = true;
    addTearDown(() => ChatPresence.debugShown = null);
    final client = _HistoryClient();
    final thread = ChatThread(client, 'laptop', 'test', mobileHistory: true);
    await tester.pumpWidget(
      MaterialApp(
        home: ChatThreadView(thread: thread, hostName: (_) => 'Laptop'),
      ),
    );
    await tester.pump();
    await tester.pump();
    expect(client.initialKeep, '48');
    expect(client.historyQueries, isEmpty);

    final list = tester.widget<ListView>(find.byType(ListView).first);
    final position = list.controller!.position;
    final closeToEarlier = position.maxScrollExtent - 40;
    position.jumpTo(closeToEarlier);
    await tester.pump();
    position.jumpTo(closeToEarlier + 10);
    await tester.pump(const Duration(milliseconds: 400));
    expect(client.historyQueries, [
      {'before': 'u-10', 'limit': '96', 'messages': '16'},
    ]);
    expect(find.text('Loading earlier messages…'), findsOneWidget);
    final offset = position.pixels;
    client.earlier.complete({
      'items': _HistoryClient.messages(0, 10),
      'more': false,
    });
    await tester.pump();
    await tester.pump();
    expect(thread.items.first['id'], 'u-0');
    expect(thread.items, hasLength(40));
    expect(position.pixels, closeTo(offset, 1));

    await tester.pumpWidget(const SizedBox());
    thread.dispose();
    client.nextEvents.complete({});
    client.close();
    await tester.pump();
  });
}
