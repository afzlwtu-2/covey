// Tests Home's Quick agent chats (shown at once from the agent's snapshot, newest first, only listed devices' chats, a tap opens the chat) and PathText keeping the last folder of a long path.

import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_list.dart';
import 'package:covey/features/chat/quick_chats.dart';
import 'package:covey/features/path_text.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Client extends ChatClient {
  _Client() : super('/nonexistent/chat.sock');

  int overviews = 0;

  Map<String, dynamic> session(
    String id,
    String title,
    int updated, {
    bool mine = false,
    String status = 'idle',
  }) => {
    'id': id,
    'title': title,
    'provider': 'claude',
    'provider_name': 'Claude Code',
    'status': status,
    'updated': updated,
    'mine': mine,
  };

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (path == '/snapshot') {
      return {
        'entries': {
          '|': {
            'at': 1,
            'body': {
              'sessions': [session('old', 'Old local chat', 100)],
            },
          },
          'laptop|': {
            'at': 1,
            'body': {
              'sessions': [
                session('l1', 'Laptop refactor', 300, status: 'working'),
                session('l2', 'Laptop docs', 200, status: 'waiting'),
              ],
            },
          },
          'tablet|': {
            'at': 1,
            'body': {
              'sessions': [
                session('t1', 'Not followed, not mine', 900),
                session('t2', 'Started from here', 50, mine: true),
              ],
            },
          },
        },
        'following': [
          {'peer': 'laptop', 'state': 'on'},
        ],
        'started': [
          {'peer': 'tablet', 'at': 1},
        ],
      };
    }
    if (path == '' && host == null) {
      overviews++;
      // The live read is slower than the snapshot.
      await Future<void>.delayed(const Duration(milliseconds: 50));
      return {
        'sessions': [session('new', 'Fresh local chat', 400)],
      };
    }
    return {};
  }
}

void main() {
  testWidgets(
    'Quick agent chats: snapshot first, newest three, tap opens the chat',
    (tester) async {
      final client = _Client();
      var opened = 0;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: QuickAgentChats(
              core: LocalCore(),
              client: client,
              selfId: 'me',
              peers: const [
                {'id': 'laptop', 'name': 'Laptop', 'status': 'paired'},
                {'id': 'tablet', 'name': 'Tablet', 'status': 'paired'},
              ],
              onOpenAgents: () => opened++,
            ),
          ),
        ),
      );
      await tester.pump();
      await tester.pump();
      // From the snapshot, before the live read answers.
      expect(find.text('Laptop refactor'), findsOneWidget);
      expect(find.text('Laptop docs'), findsOneWidget);
      expect(find.text('Old local chat'), findsOneWidget);
      expect(find.text('Not followed, not mine'), findsNothing);
      expect(find.textContaining('Needs you'), findsOneWidget);
      await tester.pump(const Duration(milliseconds: 60));
      // The live list of this device replaces its remembered one.
      expect(find.text('Fresh local chat'), findsOneWidget);
      expect(find.text('Old local chat'), findsNothing);
      await tester.tap(find.text('Laptop refactor'));
      expect(opened, 1);
      expect(chatOpenRequests.value?.host, 'laptop');
      expect(chatOpenRequests.value?.id, 'l1');
      chatOpenRequests.value = null;
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets('PathText drops leading folders, never the last one', (
    tester,
  ) async {
    const path = '~/@Projects/mine/covey/app/lib/features/chat';
    await tester.pumpWidget(
      const MaterialApp(
        home: Scaffold(
          body: Center(child: SizedBox(width: 140, child: PathText(path))),
        ),
      ),
    );
    final shown = tester.widget<Text>(find.byType(Text)).data!;
    expect(shown, startsWith('…/'));
    expect(shown, endsWith('/chat'));
    expect(shown.length, lessThan(path.length));
    await tester.pumpWidget(
      const MaterialApp(
        home: Scaffold(
          body: Center(child: SizedBox(width: 780, child: PathText(path))),
        ),
      ),
    );
    expect(tester.widget<Text>(find.byType(Text)).data, path);
  });
}
