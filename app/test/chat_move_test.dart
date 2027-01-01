// Tests "Move to project…": which chats offer it, that the picker leaves out Quick Chat and the chat's own folder, and what is sent or said.
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_move.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Client extends ChatClient {
  _Client({this.old = false}) : super('/nonexistent/chat.sock');

  final bool old;
  final sent = <String, Object?>{};

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (method == 'POST') {
      if (old) throw ChatError('not_found', 'too old for agent chats');
      sent['$host $path'] = body;
      return {'id': 'c1'};
    }
    if (path == '/dirs') {
      return {'path': '/h', 'parent': '/', 'dirs': <String>[]};
    }
    return {
      'home': '/h',
      'recent': ['/h/here', '/h', '/h/target'],
    };
  }
}

void main() {
  Future<Object?> run(
    WidgetTester tester,
    _Client client, {
    String status = 'idle',
    bool pick = true,
  }) async {
    tester.view.physicalSize = const Size(360, 760);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    Object? error;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () async {
                try {
                  await moveChatToProject(context, client, 'peer', {
                    'id': 'c1',
                    'cwd': '/h/here',
                    'status': status,
                  });
                } catch (e) {
                  error = e;
                }
              },
              child: const Text('move'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('move'));
    await tester.pumpAndSettle();
    if (pick) {
      expect(find.textContaining('Quick Chat'), findsNothing);
      expect(find.text('Move to project'), findsOneWidget);
      expect(find.text('here'), findsNothing);
      await tester.tap(find.text('target'));
      await tester.pumpAndSettle();
    }
    return error;
  }

  testWidgets('the picked folder is sent to the chat’s device', (tester) async {
    final client = _Client();
    expect(await run(tester, client), isNull);
    expect(client.sent, {
      'peer /sessions/c1/move': {'cwd': '/h/target'},
    });
  });

  testWidgets('a working chat says so before a folder is chosen', (
    tester,
  ) async {
    final client = _Client();
    final error = await run(tester, client, status: 'working', pick: false);
    expect('$error', contains('still working'));
    expect(find.byType(BottomSheet), findsNothing);
    expect(client.sent, isEmpty);
  });

  testWidgets('a device with an older Covey is named as the reason', (
    tester,
  ) async {
    expect(
      '${await run(tester, _Client(old: true))}',
      contains('needs a newer Covey'),
    );
  });

  test('chats tied to their folder do not offer it', () {
    expect(canMoveChat({'id': 'a'}), isTrue);
    for (final k in ['parent', 'worktree', 'next']) {
      expect(canMoveChat({'id': 'a', k: 'x'}), isFalse, reason: k);
    }
  });
}
