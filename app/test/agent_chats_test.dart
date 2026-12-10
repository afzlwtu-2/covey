// Tests the agent chats UI against a fake chat API: sections, the split view, answering a question and a permission, switching to YOLO, sending a message and starting a chat.
import 'dart:async';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_list.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _FakeClient extends ChatClient {
  _FakeClient() : super('/nonexistent/chat.sock');

  final calls = <String>[];
  final bodies = <String, Object?>{};
  late List<Map<String, dynamic>> items = [
    {'id': 'u1', 'kind': 'user', 'text': 'Pick a fruit'},
    {'id': 'text-1', 'kind': 'text', 'text': 'Here is **my** plan.'},
    {
      'id': 't-1',
      'kind': 'tool',
      'tool': {
        'name': 'Edit',
        'title': 'Edit main.go',
        'kind': 'edit',
        'status': 'done',
        'diffs': [
          {
            'path': 'main.go',
            'patch': '@@ -1 +1 @@\n-a\n+b\n',
            'added': 1,
            'removed': 1,
          },
        ],
      },
    },
    open,
  ];
  Map<String, dynamic> open = {
    'id': 'r-1',
    'kind': 'request',
    'request': {
      'kind': 'question',
      'title': 'Which fruit?',
      'state': 'open',
      'questions': [
        {
          'id': 'q1',
          'question': 'Which fruit?',
          'options': [
            {'label': 'Mango', 'description': 'Sweet'},
            {'label': 'Apple'},
          ],
          'other': true,
        },
      ],
    },
  };

  Map<String, dynamic> get info => {
    'id': 'c1',
    'provider': 'claude',
    'provider_name': 'Claude Code',
    'title': 'Fruit chat',
    'cwd': '/home/u/proj',
    'status': 'waiting',
    'live': true,
    'model': 'sonnet',
    'mode': 'default',
    'models': [
      {
        'id': 'sonnet',
        'name': 'Sonnet',
        'efforts': ['low', 'high'],
      },
      {'id': 'haiku', 'name': 'Haiku'},
    ],
    'modes': [
      {'id': 'default', 'name': 'Ask'},
      {'id': 'bypassPermissions', 'name': 'YOLO'},
    ],
    'limits': [
      {'window': '5h', 'used_percent': 40, 'resets_at': 1900000000},
    ],
    'terminal': ['claude', '--resume', 'n1'],
    'updated': DateTime.now().millisecondsSinceEpoch,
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
    final key = '$method ${host ?? ''}$path';
    calls.add(key);
    bodies[key] = body;
    switch ((method, path)) {
      case ('GET', ''):
        return {
          'host': 'box',
          'home': '/home/u',
          'providers': [
            {'id': 'claude', 'name': 'Claude Code', 'available': true},
            {'id': 'codex', 'name': 'Codex', 'available': true, 'yolo': 'yolo'},
            {'id': 'gemini', 'name': 'Gemini CLI', 'available': false},
          ],
          'sessions': host == null
              ? [
                  {...info, 'models': null, 'modes': null},
                  {
                    'id': 'c2',
                    'provider': 'codex',
                    'provider_name': 'Codex',
                    'title': 'Old chat',
                    'cwd': '/home/u/other',
                    'status': 'sleeping',
                    'updated': 1000,
                  },
                ]
              : [],
          'recent': ['/home/u/proj', '/home/u'],
        };
      case ('GET', '/quota'):
        return {
          'quotas': [
            {
              'provider': 'codex',
              'name': 'Codex',
              'plan': 'plus',
              'limits': [
                {'window': '5h', 'used_percent': 12, 'resets_at': 1900000000},
                {'window': 'week', 'used_percent': 75, 'resets_at': 1900400000},
              ],
            },
          ],
        };
      case ('GET', '/sessions/c1/events'):
        if (query?['after'] == '0') {
          return {'seq': 5, 'reset': true, 'info': info, 'items': items};
        }
        return Completer<dynamic>().future; // long poll that never returns
      case ('POST', '/sessions'):
        return {...info, 'id': 'c1'};
      default:
        return {'status': 'ok'};
    }
  }
}

Widget _app(_FakeClient client) => MaterialApp(
  home: Scaffold(
    body: AgentChatsTab(
      core: LocalCore(),
      peers: const [
        {'id': 'phone', 'name': 'POCO', 'status': 'paired'},
      ],
      client: client,
    ),
  ),
);

void main() {
  testWidgets('wide: sections, open a chat, answer a question, YOLO, send', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();

    expect(find.text('Needs you · 1'), findsOneWidget);
    expect(find.text('Fruit chat'), findsOneWidget);
    expect(find.text('Old chat'), findsOneWidget);
    expect(find.text('Usage limits'), findsOneWidget);
    expect(find.textContaining('88% left'), findsOneWidget);
    expect(find.text('Pick a chat or start a new one'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('chat-row-c1')));
    await tester.pumpAndSettle();
    expect(find.text('Pick a fruit'), findsOneWidget);
    expect(find.text('Edit main.go'), findsOneWidget);
    expect(find.text('Mango'), findsOneWidget);
    expect(client.calls, contains('POST /sessions/c1/read'));

    // A single-choice question answers on the first tap.
    await tester.tap(find.text('Mango'));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/answer'], {
      'request': 'r-1',
      'answers': {
        'q1': ['Mango'],
      },
    });

    // Switch to YOLO from the mode pill.
    await tester.tap(find.text('Ask'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('YOLO').last);
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/config'], {
      'mode': 'bypassPermissions',
    });

    // The question is still open in this fake, so the composer stays blocked.
    expect(find.text('Answer the agent above first'), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('permission choices answer with the choice id', (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    client.open = {
      'id': 'r-2',
      'kind': 'request',
      'request': {
        'kind': 'permission',
        'title': 'Run rm -rf build?',
        'detail': 'rm -rf build',
        'state': 'open',
        'choices': [
          {'id': 'allow', 'label': 'Allow', 'kind': 'allow'},
          {'id': 'always', 'label': 'Always allow', 'kind': 'allow_always'},
          {'id': 'deny', 'label': 'Deny', 'kind': 'deny'},
        ],
      },
    };
    client.items = [client.open];
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('chat-row-c1')));
    await tester.pumpAndSettle();
    expect(find.text('Run rm -rf build?'), findsOneWidget);
    await tester.tap(find.text('Always allow'));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/answer'], {
      'request': 'r-2',
      'choice': 'always',
    });
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('narrow: send a message after the agent is idle', (tester) async {
    tester.view.physicalSize = const Size(420, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    client.items = [
      {'id': 'u1', 'kind': 'user', 'text': 'hello'},
    ];
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('chat-row-c1')));
    await tester.pumpAndSettle();
    expect(find.byTooltip('Back'), findsOneWidget);
    await tester.enterText(find.byKey(const ValueKey('chat-input')), 'Use Go');
    await tester.tap(find.byKey(const ValueKey('chat-send')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/prompt'], {'text': 'Use Go'});
    await tester.tap(find.byTooltip('Back'));
    await tester.pumpAndSettle();
    expect(find.text('Old chat'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('new chat: agent, folder and first message', (tester) async {
    tester.view.physicalSize = const Size(420, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agent-new-chat')));
    await tester.pumpAndSettle();
    expect(find.text('Gemini CLI (not installed)'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex')));
    await tester.pumpAndSettle();
    expect(find.text('/home/u/proj'), findsOneWidget);
    await tester.tap(find.text('YOLO'));
    await tester.enterText(
      find.byKey(const ValueKey('new-chat-prompt')),
      'Fix the tests',
    );
    await tester.tap(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions'], {
      'provider': 'codex',
      'cwd': '/home/u/proj',
      'mode': 'yolo',
      'prompt': 'Fix the tests',
    });
    // The new chat opens.
    expect(find.text('Fruit chat'), findsWidgets);
    await tester.pumpWidget(const SizedBox());
  });
}
