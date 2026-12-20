// Tests Home's Quick agent chats (the Agents tab's wide chat page keeps every Quick chat beside the open one, shown at once from the agent's snapshot, newest first, only listed devices' chats, followed devices read again by Home, stale ones not shown as working, a tap opens the chat) and PathText keeping the last folder of a long path.

import 'dart:async';
import 'dart:convert';
import 'dart:io';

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

  /// The laptop's own answers: its chat finished, or it cannot be reached.
  int laptopReads = 0;
  int tabletReads = 0;
  bool laptopDown = false;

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
    if (path == '' && host == 'tablet') {
      tabletReads++;
      return {
        'sessions': [session('t2', 'Started from here', 50, mine: true)],
      };
    }
    if (path == '' && host == 'laptop') {
      laptopReads++;
      if (laptopDown) throw ChatError('unreachable', 'no route');
      await Future<void>.delayed(const Duration(milliseconds: 50));
      return {
        'sessions': [
          session('l1', 'Laptop refactor', 300),
          session('l2', 'Laptop docs', 200, status: 'waiting'),
        ],
      };
    }
    return {};
  }
}

/// The agent is still starting: every request fails until [up].
class _StartingClient extends _Client {
  _StartingClient(String state) : _socket = '$state/chat.sock';
  final String _socket;
  bool up = false;

  @override
  String get socketPath => _socket;

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (!up) throw ChatError('agent_down', 'not running');
    if (path == '/snapshot') {
      return {
        'entries': {
          'laptop|': {
            'at': 2,
            'body': {
              'sessions': [session('l9', 'Laptop live chat', 500)],
            },
          },
        },
        'following': [
          {'peer': 'laptop', 'state': 'on'},
        ],
        'started': [],
      };
    }
    return {
      'sessions': [
        if (host == 'laptop') session('l9', 'Laptop live chat', 500),
      ],
    };
  }
}

/// This device's Quick chats only (the Agents tab).
class _QuickClient extends _Client {
  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    Map<String, dynamic> q(String id, String title, int updated) => {
      ...session(id, title, updated),
      'quick': true,
      'cwd': '/tmp/chat-id-$id',
    };
    final list = [
      for (var i = 1; i <= 7; i++) q('q$i', 'Quick question $i', 100 * i),
    ];
    if (path == '/snapshot') {
      return {
        'entries': {
          '|': {
            'at': 1,
            'body': {'sessions': list},
          },
        },
        'following': [],
        'started': [],
      };
    }
    if (path == '' && host == null) return {'sessions': list};
    if (path == '/quota') return {'quotas': []};
    // The open chat's reads and long polls wait (no timer is left pending).
    return Completer<dynamic>().future;
  }
}

/// Lets real file reads finish and the widget's follow-up steps run, a few times over.
Future<void> _settleIo(WidgetTester tester) async {
  for (var i = 0; i < 10; i++) {
    await tester.runAsync(
      () => Future<void>.delayed(const Duration(milliseconds: 50)),
    );
    await tester.pump();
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
      await _settleIo(tester);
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
      // Home's own read of the laptop finishes.
      await tester.pump(const Duration(milliseconds: 60));
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'Quick agent chats: Home reads followed devices itself, and an unreachable one stops showing work',
    (tester) async {
      Future<void> show(_Client client) async {
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: QuickAgentChats(
                core: LocalCore(),
                client: client,
                selfId: 'me',
                peers: const [
                  {'id': 'laptop', 'name': 'Laptop', 'status': 'paired'},
                ],
                onOpenAgents: () {},
              ),
            ),
          ),
        );
        await _settleIo(tester);
        for (var i = 0; i < 6; i++) {
          await tester.pump(const Duration(milliseconds: 60));
          await _settleIo(tester);
        }
      }

      String detail(String id) =>
          (tester
                      .widget<ListTile>(
                        find.byKey(ValueKey('home-quick-chat-$id')),
                      )
                      .subtitle!
                  as Text)
              .data!;

      // The snapshot (read long ago) says working; the laptop says the chat finished.
      // An idle remote peer (tablet) is never woken on Home's background refresh.
      final client = _Client();
      await show(client);
      expect(client.laptopReads, 1);
      expect(client.tabletReads, 0);
      expect(detail('l1'), contains('Claude Code'));
      expect(detail('l2'), contains('Needs you'));

      // The laptop cannot be reached: its old "working" is not shown as work.
      await tester.pumpWidget(const SizedBox());
      final down = _Client()..laptopDown = true;
      await show(down);
      expect(down.laptopReads, 1);
      expect(detail('l1'), startsWith('Not heard from for'));
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'Quick agent chats: the agent\'s saved copy while it starts, live once it answers',
    (tester) async {
      final dir = (await tester.runAsync(
        () => Directory.systemTemp.createTemp('covey-quick'),
      ))!;
      addTearDown(() => dir.deleteSync(recursive: true));
      await tester.runAsync(() async {
        await Directory('${dir.path}/cache').create();
        await Directory('${dir.path}/alerts').create();
        await File('${dir.path}/cache/chat-snapshot.json').writeAsString(
          jsonEncode({
            'laptop|': {
              'at': 1,
              'body': {
                'sessions': [
                  {
                    'id': 'l1',
                    'title': 'Saved laptop chat',
                    'provider': 'claude',
                    'provider_name': 'Claude Code',
                    'status': 'idle',
                    'updated': 300,
                  },
                ],
              },
            },
          }),
        );
        await File('${dir.path}/alerts/following.json').writeAsString(
          jsonEncode({
            'laptop': {'state': 'on', 'changed': 1},
          }),
        );
      });
      final client = _StartingClient(dir.path);
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: QuickAgentChats(
              core: LocalCore(),
              client: client,
              selfId: 'me',
              peers: const [
                {'id': 'laptop', 'name': 'Laptop', 'status': 'paired'},
              ],
              onOpenAgents: () {},
            ),
          ),
        ),
      );
      await _settleIo(tester);
      expect(find.text('Saved laptop chat'), findsOneWidget);
      // The agent answers: the next look (every 2 s while it starts) shows its live copy.
      client.up = true;
      for (
        var i = 0;
        i < 3 && find.text('Laptop live chat').evaluate().isEmpty;
        i++
      ) {
        await tester.pump(const Duration(seconds: 2));
        await _settleIo(tester);
      }
      expect(find.text('Laptop live chat'), findsOneWidget);
      expect(find.text('Saved laptop chat'), findsNothing);
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'Agents tab: a Quick chat opened on a wide screen keeps every Quick chat beside it',
    (tester) async {
      await tester.binding.setSurfaceSize(const Size(1280, 800));
      addTearDown(() => tester.binding.setSurfaceSize(null));
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SingleChildScrollView(
              child: QuickAgentChats(
                core: LocalCore(),
                client: _QuickClient(),
                selfId: 'me',
                peers: const [],
                quickOnly: true,
                count: 5,
              ),
            ),
          ),
        ),
      );
      await _settleIo(tester);
      // The card lists the newest five.
      expect(find.text('Quick question 7'), findsOneWidget);
      expect(find.text('Quick question 1'), findsNothing);
      await tester.tap(find.text('Quick question 7'));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 400));
      await _settleIo(tester);
      final side = find.byKey(const ValueKey('quick-chats-sidebar'));
      expect(side, findsOneWidget);
      // All seven, with the open one selected.
      expect(
        find.descendant(of: side, matching: find.text('Quick question 1')),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('null|q7')), findsOneWidget);
      await tester.tap(
        find.descendant(of: side, matching: find.text('Quick question 3')),
      );
      await tester.pump();
      await _settleIo(tester);
      expect(find.byKey(const ValueKey('null|q3')), findsOneWidget);
      expect(find.byKey(const ValueKey('null|q7')), findsNothing);
      expect(tester.takeException(), isNull);

      // On a phone the chat keeps the whole screen.
      await tester.binding.setSurfaceSize(const Size(360, 780));
      await tester.pump();
      await _settleIo(tester);
      expect(find.byKey(const ValueKey('quick-chats-sidebar')), findsNothing);
      expect(find.byKey(const ValueKey('null|q3')), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
      await _settleIo(tester);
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
