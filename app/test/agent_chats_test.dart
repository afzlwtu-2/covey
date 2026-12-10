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

  String status = 'waiting';
  Map<String, dynamic> extra = {};
  final creates = <Object?>[];

  Map<String, dynamic> get info => {
    ...extra,
    'id': 'c1',
    'provider': 'claude',
    'provider_name': 'Claude Code',
    'title': 'Fruit chat',
    'cwd': '/home/u/proj',
    'status': status,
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
      case ('GET', '/sessions/c1/mcp'):
        return {
          'can_toggle': true,
          'note': 'Changes apply to this folder.',
          'servers': [
            {
              'name': 'docs',
              'status': 'connected',
              'enabled': true,
              'transport': 'http',
              'tools': ['search'],
            },
            {'name': 'off', 'status': 'disabled', 'enabled': false},
          ],
        };
      case ('POST', '/sessions/c1/mcp'):
        return {
          'can_toggle': true,
          'servers': [
            {'name': 'docs', 'status': 'disabled', 'enabled': false},
            {'name': 'off', 'status': 'disabled', 'enabled': false},
          ],
        };
      case ('GET', '/accounts'):
        return {
          'mode': 'attended',
          'settings': {},
          'accounts': [
            {
              'provider': 'codex',
              'account': 'gem',
              'name': 'Codex · gem',
              'active': true,
              'warmup': true,
              'can_warmup': true,
              'alerts': true,
              'quota': {
                'limits': [
                  {'window': '5h', 'used_percent': 0},
                  {
                    'window': 'week',
                    'used_percent': 40,
                    'resets_at': 1900000000,
                  },
                ],
              },
            },
          ],
        };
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
          'mode': 'unattended',
          'accounts': [
            {'provider': 'codex', 'account': '', 'name': 'Codex'},
            {
              'provider': 'codex',
              'account': 'gem',
              'name': 'Codex · gem',
              'active': true,
            },
          ],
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
        creates.add(body);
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

  testWidgets('MCP servers: list and turn one off', (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    client.items = [
      {'id': 'u1', 'kind': 'user', 'text': 'hello'},
    ];
    client.status = 'idle';
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('chat-row-c1')));
    await tester.pumpAndSettle();
    await tester.tap(find.byTooltip('More'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('MCP servers'));
    await tester.pumpAndSettle();
    expect(find.text('docs'), findsOneWidget);
    expect(find.textContaining('1 tools'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('mcp-docs')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/mcp'], {
      'name': 'docs',
      'enabled': false,
    });
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('working: send into the turn, slash commands, subagents', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    client.status = 'working';
    client.extra = {
      'background': 1,
      'loop': true,
      'commands': [
        {'name': 'compact', 'description': 'Free context'},
        {'name': 'review', 'description': 'Review changes'},
      ],
    };
    client.items = [
      {'id': 'u1', 'kind': 'user', 'text': 'dig'},
      {
        'id': 't-9',
        'kind': 'tool',
        'tool': {
          'name': 'Task',
          'title': 'Agent: dig',
          'kind': 'agent',
          'status': 'done',
        },
        'agent': {'type': 'Explore', 'status': 'running', 'background': true},
      },
      {'id': 's1', 'kind': 'text', 'text': 'sub says hi', 'parent': 't-9'},
    ];
    await tester.pumpWidget(_app(client));
    await tester.pump(const Duration(milliseconds: 500));
    await tester.tap(find.byKey(const ValueKey('chat-row-c1')));
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 100));
    }
    // The subagent's text is inside its card, not in the timeline.
    expect(find.text('sub says hi'), findsNothing);
    expect(find.textContaining('Explore · background'), findsOneWidget);
    expect(find.textContaining('1 background task running'), findsOneWidget);
    expect(find.text('Loop on'), findsOneWidget);
    await tester.tap(find.text('Agent: dig'));
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.text('sub says hi'), findsOneWidget);

    // Slash commands are suggested.
    await tester.enterText(find.byKey(const ValueKey('chat-input')), '/co');
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.byKey(const ValueKey('slash-compact')), findsOneWidget);
    expect(find.byKey(const ValueKey('slash-review')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('slash-compact')));
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.byKey(const ValueKey('chat-stop')), findsOneWidget);

    // While the agent works, a message still goes out.
    await tester.enterText(
      find.byKey(const ValueKey('chat-input')),
      'also add tests',
    );
    await tester.pump(const Duration(milliseconds: 300));
    await tester.tap(find.byKey(const ValueKey('chat-send')));
    await tester.pump(const Duration(milliseconds: 300));
    expect(client.bodies['POST /sessions/c1/prompt'], {
      'text': 'also add tests',
    });
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('new chat: three agents in parallel with loop and an account', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(420, 1400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agent-new-chat')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('new-chat-account-gem')));
    await tester.tap(find.byKey(const ValueKey('new-chat-more')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('3'));
    await tester.ensureVisible(find.byKey(const ValueKey('new-chat-loop')));
    await tester.tap(find.byKey(const ValueKey('new-chat-loop')));
    await tester.enterText(
      find.byKey(const ValueKey('new-chat-prompt')),
      'Split the work',
    );
    await tester.ensureVisible(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    expect(find.text('Start 3 agents'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    expect(client.creates, hasLength(3));
    final first = client.creates.first as Map;
    expect(first['account'], 'gem');
    expect(first['loop'], true);
    expect(first['worktree'], true);
    expect(first['title'], 'Split the work · 1/3');
    expect((client.creates.last as Map)['group'], first['group']);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('accounts: limits, warm-up switch and device mode', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(420, 1200);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    expect(find.byTooltip(RegExp('^Unattended')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('agent-accounts')));
    await tester.pumpAndSettle();
    expect(find.text('Codex · gem (active)'), findsOneWidget);
    expect(find.textContaining('not started'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('warmup-codex/gem')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /settings'], {
      'accounts': {
        'codex/gem': {'warmup': false},
      },
    });
    await tester.tap(find.text('Unattended'));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /mode'], {'mode': 'unattended'});
    await tester.pumpWidget(const SizedBox());
  });
}
