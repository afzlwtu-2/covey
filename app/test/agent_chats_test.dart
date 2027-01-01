// Tests the agent chats UI against a fake chat API: sections, the split view, answering a question and a permission, switching to YOLO, sending a message and starting a chat.
import 'dart:async';
import 'dart:io';
import 'dart:ui' as ui;

import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_controls.dart'
    show SigninsSheet, UsageSheet;
import 'package:covey/features/chat/chat_files.dart';
import 'package:covey/features/chat/agents_style.dart';
import 'package:covey/features/chat/chat_limits_panel.dart';
import 'package:covey/features/chat/chat_list.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/features/chat/agents_tab.dart';
import 'package:covey/features/chat/hub_seats.dart';
import 'package:covey/features/chat/projects_screen.dart';
import 'package:covey/features/chat/chat_usage_panel.dart' show UsagePill;
import 'package:covey/features/chat/live_voice.dart' show debugLiveEars;
import 'package:covey/features/appearance.dart' show AmoledStyleConfig;
import 'package:covey/features/circuit_theme.dart' show circuitTheme;
import 'package:covey/features/keyboard_decoration.dart';
import 'package:covey/features/read_aloud.dart' show ReadAloud;
import 'package:covey/features/local_terminal.dart'
    show
        TerminalKeyboardConfig,
        UnexpectedKeyboardLayer,
        UnexpectedTextKeyboard,
        coveyKeyboardKeyInset;
import 'package:flutter/gestures.dart';
import 'package:flutter/rendering.dart' show RenderRepaintBoundary;
import 'package:flutter/services.dart';
import 'package:covey/features/chat/chat_new.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'fake_requests_client.dart';

Future<void> _chooseModel(
  WidgetTester tester,
  String signin,
  String name,
) async {
  final chip = find.byKey(ValueKey('new-chat-model-$signin'));
  await tester.ensureVisible(chip);
  await tester.tap(chip);
  await tester.pumpAndSettle();
  await tester.tap(find.text(name).last);
  await tester.pumpAndSettle();
  await tester.tap(find.byKey(const ValueKey('model-use')));
  await tester.pumpAndSettle();
}

class _FakeClient extends ChatClient {
  bool qwen = false; // a device with Qwen Code installed
  Map<String, dynamic> lastChoices = const {};
  _FakeClient() : super('/nonexistent/chat.sock');

  final calls = <String>[];
  final bodies = <String, Object?>{};
  final queries = <String, Map<String, String>?>{};
  String? borrowedProjectStatus;

  /// When set, /quota numbers its readouts and holds requests that wait for a newer one.
  List<({String since, Completer<dynamic> reply})>? quotaWaits;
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

  /// Agent CLIs running in terminals on this device, and the chat one of them holds.
  List<Map<String, dynamic>> cliSessions = [];
  String? c2InTerminal;

  /// Answers c2's events too (the tmux keys test opens it).
  bool keysTest = false;
  bool savedHandoff = false;
  Completer<dynamic>? handoff;
  bool rejectRemove = false;
  Completer<void>? pendingPrompt;
  bool missingC2 = false;
  bool alreadyRemovedC2 = false;
  bool showC2 = true;
  Completer<void>? holdOverview;

  final removed = <String>[];

  /// Adds a quick chat (no project folder) to this device's chats.
  bool quickChat = false;
  bool remoteVault = false;

  /// Answers the POCO's usage limits when completed (null: answer at once).
  Completer<dynamic>? phoneQuota;
  Map<String, dynamic> extra = {};
  List<Map<String, dynamic>> additionalChats = [];
  final creates = <Object?>[];

  Map<String, dynamic> get info => {
    ...extra,
    if (savedHandoff) 'next': 'c2',
    'id': 'c1',
    'provider': 'claude',
    'provider_name': 'Claude Code',
    'title': 'Fruit chat',
    'cwd': '/home/u/proj',
    'status': status,
    'live': true,
    'model': extra['model'] ?? 'sonnet',
    'mode': 'default',
    'models':
        extra['models'] ??
        [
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
    // A test's own fields win over these defaults.
    if (extra.containsKey('limits')) 'limits': extra['limits'],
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
    queries[key] = query;
    switch ((method, path)) {
      case ('GET', '/seat-hub'):
        return {'devices': <Map>[]};
      case ('GET', '/feedback'):
        return {
          'reports': [
            {
              'kind': 'workflow',
              'project': 'Sample project',
              'title': 'Lost selected device',
              'detail': 'Open Projects and select another device.',
            },
          ],
        };
      case ('GET', '/dirs'):
        return {
          'path': '/home/u',
          'parent': '/home',
          'dirs': ['proj'],
        };
      case ('GET', '/dirs/find'):
        return {
          'folders': [
            if ('cov'.startsWith(query?['q'] ?? '-'))
              {
                'path': '/home/u/@Projects/mine/covey',
                'source': 'zoxide',
                'git': true,
              },
          ],
        };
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
      case ('GET', '/sessions/c1/instructions'):
        return {
          'note': 'Claude Code reads CLAUDE.md and AGENTS.md in this folder and every folder above it.',
          'files': [
            {
              'path': '/home/u/.claude/CLAUDE.md',
              'scope': 'user',
              'size': 40,
              'text': 'Your rules are in ~/AGENTS.md',
            },
            {
              'path': '/home/u/proj/AGENTS.md',
              'scope': 'project',
              'size': 2048,
              'text': '# Project rules\nRun the tests.',
            },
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
          'warmups_enabled': true,
          'smoke_enabled': true,
          'smoke': [
            {
              'provider': 'codex',
              'name': 'Codex',
              'version': '0.172.0',
              'at': DateTime.now().millisecondsSinceEpoch ~/ 1000 - 60,
              'ok': false,
              'error': 'first turn: no reply',
              'unknown': ['codex:remoteControl/status/changed ×1'],
            },
          ],
          'stuck': {
            'after': 3,
            'models': [
              {
                'provider': 'codex',
                'model': 'gpt-6.2-sol',
                'effort': 'high',
                'calls': 3019,
                'failed': 306,
                'stuck': 2,
              },
              {'provider': 'claude', 'model': 'opus', 'calls': 0},
            ],
            'recent': [],
          },
          'settings': {
            'logins': [
              {
                'provider': 'claude',
                'name': 'ch',
                'command': ['ch', 'run', '--'],
                'detected': true,
              },
            ],
          },
          'accounts': [
            if (qwen)
              {
                'provider': 'qwen',
                'account': '',
                'name': 'Qwen Code',
                'active': true,
              },
            {
              'provider': 'agy',
              'account': 'work',
              'name': 'Antigravity · work',
              'covey': true,
              'alerts': true,
              'no_more_seats': true,
              'seat_account': 'work',
              'seat': 1,
              'seats': 1,
            },
            {
              'provider': 'codex',
              'account': 'gem-2',
              'name': 'Codex · gem-2',
              'covey': true,
              'lendable': true,
              'lent_to': 'POCO',
              'hold_state': 'lent',
              'seat_account': 'gem',
              'seat': 2,
              'seats': 2,
            },
            {
              'provider': 'codex',
              'account': 'gem',
              'name': 'Codex · gem',
              'active': true,
              'covey': true,
              'lendable': true,
              'can_terminal': true,
              'warmup': true,
              'can_warmup': true,
              'alerts': true,
              'seat_account': 'gem',
              'seat': 1,
              'seats': 2,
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
        await holdOverview?.future;
        return {
          'host': 'box',
          'home': '/home/u',
          'providers': [
            {'id': 'claude', 'name': 'Claude Code', 'available': true},
            {
              'id': 'claude-acp',
              'name': 'Claude Code (ACP adapter)',
              'available': true,
            },
            {'id': 'codex', 'name': 'Codex', 'available': true, 'yolo': 'yolo'},
            {'id': 'gemini', 'name': 'Gemini CLI', 'available': false},
          ],
          'sessions': host == null
              ? [
                  {...info, 'models': null, 'modes': null},
                  ...additionalChats,
                  if (showC2)
                    {
                      'id': 'c2',
                      'provider': 'codex',
                      'provider_name': 'Codex',
                      'title': 'Old chat',
                      'cwd': savedHandoff ? '/home/u/proj' : '/home/u/other',
                      'status': 'sleeping',
                      'updated': 1000,
                      'in_terminal': ?c2InTerminal,
                    },
                  if (quickChat)
                    {
                      'id': 'q1',
                      'provider': 'claude',
                      'provider_name': 'Claude Code',
                      'title': 'Quick question',
                      'cwd': '/home/u/.local/share/covey/tmp/chat-id-q1',
                      'quick': true,
                      'status': 'sleeping',
                      'updated': 1200,
                    },
                ]
              : [
                  {
                    'id': 'p1',
                    'provider': 'codex',
                    'provider_name': 'Codex',
                    'title': 'Phone chat',
                    'cwd': '/data/home/app',
                    'status': 'sleeping',
                    'updated': 900,
                  },
                  {
                    'id': 'p2',
                    'provider': 'claude',
                    'provider_name': 'Claude Code',
                    'title': 'Started from here',
                    'cwd': '/data/home/app',
                    'status': 'sleeping',
                    'updated': 800,
                    'mine': true,
                  },
                ],
          'cli_sessions': host == null ? cliSessions : const [],
          'recent': ['/home/u/proj', '/home/u'],
          'workspaces': ['Personal', 'Teresol', 'Gymfi', 'Faisal'],
          'modes': {
            'claude': [
              {'id': 'default', 'name': 'Ask'},
              {'id': 'acceptEdits', 'name': 'Accept edits'},
              {'id': 'bypassPermissions', 'name': 'YOLO'},
            ],
          },
          'last_choices': lastChoices,
          'known_models': {
            'claude': {
              'models': [
                {
                  'id': 'sonnet',
                  'name': 'Sonnet',
                  'efforts': ['low', 'high'],
                },
                {'id': 'haiku', 'name': 'Haiku'},
              ],
              'model': 'sonnet',
            },
            'codex/gem': {
              'models': [
                {
                  'id': 'gpt-6',
                  'name': 'GPT-6',
                  'efforts': ['low', 'medium', 'high'],
                },
              ],
            },
          },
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
      case ('GET', '/quota') when quotaWaits != null:
        if (query?['since'] != null) {
          final c = Completer<dynamic>();
          quotaWaits!.add((since: query!['since']!, reply: c));
          return c.future;
        }
        return {
          'seq': 1,
          'quotas': [
            {
              'provider': 'codex',
              'account': 'gem',
              'name': 'Codex · gem',
              'updated': 1700000000,
              'limits': [
                {'window': '5h', 'used_percent': 40},
              ],
            },
          ],
        };
      case ('GET', '/quota') when host == 'phone' && phoneQuota != null:
        return phoneQuota!.future;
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
            {
              'provider': 'codex',
              'account': 'gem',
              'name': 'Codex · gem',
              'active': true,
              'limits': [
                {'window': '5h', 'used_percent': 40},
              ],
            },
          ],
        };
      case ('GET', '/sessions/c2/events') when keysTest:
        if (query?['after'] == '0') {
          return {
            'seq': 1,
            'reset': true,
            'info': {
              'id': 'c2',
              'provider': 'codex',
              'provider_name': 'Codex',
              'title': 'Old chat',
              'cwd': savedHandoff ? '/home/u/proj' : '/home/u/other',
              'status': 'idle',
              'updated': 1000,
            },
            'items': [
              {'id': 'u9', 'kind': 'user', 'text': 'old hello'},
            ],
          };
        }
        return Completer<dynamic>().future;
      case ('GET', '/sessions/credentials') when host == 'phone' && remoteVault:
        return {
          'status': {'exists': true},
        };
      case ('GET', '/hub/store') when host == 'phone' && remoteVault:
        return {
          'status': {'exists': true},
          'can_unlock_chat': true,
        };
      case ('POST', '/hub/store/unlock') when host == 'phone' && remoteVault:
        return {'ticket': 'pre-start-ticket'};
      case ('GET', '/sessions/q1/events') when quickChat:
        if (query?['after'] == '0') {
          return {
            'seq': 1,
            'reset': true,
            'info': {
              'id': 'q1',
              'title': 'Quick question',
              'provider': 'claude',
              'status': 'sleeping',
              'quick': true,
            },
          };
        }
        return Completer<dynamic>().future;
      case ('GET', '/sessions/c1/events'):
        if (query?['after'] == '0') {
          return {'seq': 5, 'reset': true, 'info': info, 'items': items};
        }
        final pending = handoff;
        handoff = null;
        return pending?.future ?? Completer<dynamic>().future;
      case ('GET', '/sessions/c2/events') when missingC2:
        throw ChatError('chat_gone', 'no such chat');
      case ('DELETE', '/sessions/c1'):
      case ('DELETE', '/sessions/c2'):
        if (path.endsWith('/c2') && alreadyRemovedC2) {
          throw ChatError('chat_gone', 'no such chat');
        }
        if (rejectRemove) throw StateError('Could not remove chat');
        removed.add(path.split('/').last);
        // Keep returning the old overview to exercise the stale list on reentry.
        return const {'status': 'ok'};
      case ('POST', '/accounts/agy-login'):
        if ((body as Map)['provider'] == 'qwen') {
          return {
            'id': 'L3',
            'provider': 'qwen',
            'account': body['account'],
            'url': 'https://chat.qwen.ai/authorize?user_code=QWEN-1',
            'code': 'QWEN-1',
            'needs_code': false,
          };
        }
        if (body['provider'] == 'codex') {
          return {
            'id': 'L2',
            'provider': 'codex',
            'account': body['account'],
            'url': 'https://auth.openai.com/codex/device',
            'code': 'ABCD-12345',
            'needs_code': false,
          };
        }
        return {
          'id': 'L1',
          'account': body['account'],
          'url': 'https://accounts.google.com/o/oauth2/auth?x=1',
          'needs_code': true,
        };
      case ('GET', '/projects'):
        return {
          'projects': [
            if (host != null)
              {'relative': 'work/sample'}
            else if (borrowedProjectStatus != null)
              {
                'id': 'project',
                'relative': 'work/sample',
                'peer_name': 'ProBook',
                'path': '/home/u/@Projects/.covey-borrowed/project/work/sample',
                'status': borrowedProjectStatus,
              },
          ],
        };
      case ('POST', '/projects/checkout'):
        borrowedProjectStatus = 'borrowed';
        return {'status': 'borrowed'};
      case ('POST', '/projects/return/project'):
        borrowedProjectStatus = 'returned';
        return {'status': 'returned'};
      case ('GET', '/signins/lendable'):
        return {
          'lendable': [
            {'provider': 'claude', 'name': 'max', 'can_hold': true},
          ],
        };
      case ('POST', '/sessions'):
        creates.add(body);
        return {...info, 'id': 'c1'};
      case ('POST', '/sessions/c1/prompt'):
        await pendingPrompt?.future;
        return {'status': 'ok'};
      case ('GET', '/sessions/c1/files'):
        final q = query?['q'] ?? '';
        return {
          'files': [
            for (final f in const [
              {'path': 'app/', 'dir': true},
              {'path': 'app/lib/features/chat/chat_thread.dart'},
              {'path': 'README.md'},
            ])
              if ('${f['path']}'.contains(q)) f,
          ],
        };
      case ('POST', '/sessions/c1/alerts'):
        return <Object>[];
      default:
        return {'status': 'ok'};
    }
  }

  final uploads = <String>[];

  @override
  Future<Map<String, dynamic>> upload(
    String? host,
    String id,
    File file,
    String name, {
    void Function(int sent, int total)? progress,
  }) async {
    uploads.add(name);
    final size = await file.length();
    progress?.call(size, size);
    return {
      'name': name,
      'path': '/state/agentchat/sessions/$id/attachments/0000-$name',
      'size': size,
      'mime': name.endsWith('.png') ? 'image/png' : 'text/plain',
      'image': name.endsWith('.png'),
    };
  }

  @override
  Future<Uint8List> attachment(String? host, String id, String path) async =>
      Uint8List(0);
}

/// The app's own commands: which paired devices' alerts this device follows.
class _FakeCore extends LocalCore {
  _FakeCore([this.following = const {}, this.started = const []]);
  final Map<String, String> following;

  /// Devices this one started chats on.
  final List<String> started;
  final runs = <List<String>>[];

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    runs.add(arguments);
    if (arguments.length == 1 && arguments.first == 'agents') {
      return {
        'following': [
          for (final e in following.entries) {'peer': e.key, 'state': e.value},
        ],
        'started': [
          for (final id in started) {'peer': id, 'at': 1},
        ],
      };
    }
    return {'subscription': 'on'};
  }
}

Widget _app(_FakeClient client, {LocalCore? core, ThemeData? theme}) =>
    MaterialApp(
      theme: theme,
      home: Scaffold(
        body: AgentChatsTab(
          core: core ?? LocalCore(),
          peers: const [
            {'id': 'phone', 'name': 'POCO', 'status': 'paired'},
          ],
          client: client,
        ),
      ),
    );

/// This device's own feedback comes from `covey feedback`, not from the chat server.
class _FeedbackCore extends LocalCore {
  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async =>
      arguments.first == 'feedback'
      ? {
          'reports': [
            {
              'id': 7,
              'kind': 'bug',
              'title': 'Lost selected device',
              'detail': 'Open Projects and select another device.',
            },
          ],
        }
      : super.run(arguments, input: input);
}

Widget _agentsApp(_FakeClient client, {LocalCore? core}) => MaterialApp(
  home: Scaffold(
    body: AgentsTab(
      core: core ?? LocalCore(),
      peers: const [
        {'id': 'phone', 'name': 'POCO', 'status': 'paired'},
      ],
      client: client,
    ),
  ),
);

Future<void> _openFolder(
  WidgetTester tester,
  String folder, {
  bool settle = true,
}) async {
  final target = find.byKey(ValueKey('project-list-$folder'));
  await tester.ensureVisible(target);
  final list = find.byKey(const ValueKey('agent-chats'));
  if (list.evaluate().isNotEmpty) {
    final pos = tester.getCenter(target);
    final size = tester.view.physicalSize / tester.view.devicePixelRatio;
    if (pos.dy > size.height - 100) {
      await tester.drag(list, const Offset(0, -160));
      await tester.pump();
    }
  }
  await tester.tap(target);
  if (settle) {
    await tester.pumpAndSettle();
  } else {
    for (var i = 0; i < 6; i++) {
      await tester.pump(const Duration(milliseconds: 50));
    }
  }
}

Future<void> _openChatRow(
  WidgetTester tester,
  String id, {
  String folder = 'null|/home/u/proj',
  bool settle = true,
}) async {
  if (find.byKey(ValueKey('chat-row-$id')).evaluate().isEmpty) {
    await _openFolder(tester, folder, settle: settle);
  }
  await tester.tap(find.byKey(ValueKey('chat-row-$id')));
  if (settle) {
    await tester.pumpAndSettle();
  } else {
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 100));
    }
  }
}

/// New chat waits for a project: nothing is picked for the owner.
Future<void> _chooseProject(WidgetTester tester) async {
  final row = find.byKey(const ValueKey('new-chat-recent-/home/u/proj'));
  await tester.ensureVisible(row);
  await tester.tap(row);
  await tester.pumpAndSettle();
}

void main() {
  _signinsSheetMain();
  _agentsDevicesMain();

  for (final brightness in Brightness.values) {
    testWidgets(
      'Neon composer shows its quota and contrasting Live and Send in ${brightness.name}',
      (tester) async {
        tester.view.physicalSize = const Size(360, 900);
        tester.view.devicePixelRatio = 1;
        addTearDown(tester.view.reset);
        debugLiveEars = () =>
            throw StateError('The test does not use the microphone');
        addTearDown(() => debugLiveEars = null);
        final client = _FakeClient()
          ..status = 'idle'
          ..items = []
          ..extra = {
            'model': 'gemini-4-neon',
            'limits': [],
            'account_limits': [
              {'window': 'week · Gemini', 'used_percent': 14.43},
              {'window': '5h · Gemini', 'used_percent': 56.69},
              {'window': 'week · other models', 'used_percent': 100},
            ],
          };
        await tester.pumpWidget(
          _app(client, theme: ThemeData(brightness: brightness)),
        );
        await tester.pumpAndSettle();
        await _openChatRow(tester, 'c1');
        expect(find.text('wk 86'), findsOneWidget);
        expect(find.text('wk 0'), findsNothing);
        expect(find.text('5h 43'), findsOneWidget);

        final input = find.byKey(const ValueKey('chat-input'));
        final live = find.byKey(const ValueKey('chat-live'));
        final send = find.byKey(const ValueKey('chat-send'));
        final dark = brightness == Brightness.dark;
        final fill = dark ? Colors.white : Colors.black;
        final foreground = dark ? Colors.black : Colors.white;
        void expectAction(Finder button, IconData icon) {
          expect(tester.widget<Material>(button).color, fill);
          final mark = find.descendant(of: button, matching: find.byIcon(icon));
          expect(tester.widget<Icon>(mark).color, foreground);
        }

        expectAction(live, Icons.graphic_eq);
        expect(send, findsNothing);
        await tester.enterText(input, 'Continue');
        await tester.pump();
        expectAction(send, Icons.arrow_upward);
        expect(live, findsNothing);

        final pending = Completer<void>();
        client.pendingPrompt = pending;
        await tester.tap(send);
        await tester.enterText(input, '');
        await tester.pump();
        expect(live, findsNothing);
        final progress = find.descendant(
          of: send,
          matching: find.byType(CircularProgressIndicator),
        );
        expect(
          tester.widget<CircularProgressIndicator>(progress).color,
          foreground,
        );
        expect(tester.widget<Material>(send).color, fill);
        pending.complete();
        await tester.pumpAndSettle();
        expectAction(live, Icons.graphic_eq);
        await tester.pumpWidget(const SizedBox());
      },
    );
  }
  _composerBreathingMain();
  testWidgets(
    'composer shows the runtime model while the picker keeps aliases',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()
        ..status = 'idle'
        ..extra = {
          'model': 'default',
          'resolved_model': 'claude-opus-4-8',
          'models': [
            {'id': 'default', 'name': 'Default (Recommended)'},
            {'id': 'sonnet', 'name': 'Sonnet'},
          ],
        };
      (client.items[2]['tool'] as Map)
        ..remove('diffs')
        ..['title'] = 'Edit a/very/long/folder/path/for/the/portrait/screen/features/chat/chat_thread.dart';
      client.items.removeWhere((item) => item['kind'] == 'request');
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openChatRow(tester, 'c1');

      final chip = find.byKey(const ValueKey('pill-model'));
      final box = tester.getRect(find.byKey(const ValueKey('chat-box')));
      expect(box.left, coveyKeyboardKeyInset);
      expect(360 - box.right, coveyKeyboardKeyInset);
      final turn = tester.widget<Padding>(
        find
            .descendant(
              of: find.byKey(const ValueKey('chat-turn-text-1')),
              matching: find.byType(Padding),
            )
            .first,
      );
      expect(turn.padding.horizontal, coveyKeyboardKeyInset * 2);
      expect(find.textContaining('chat_thread.dart'), findsOneWidget);
      expect(
        find.descendant(of: chip, matching: find.text('claude-opus-4-8')),
        findsOneWidget,
      );
      expect(find.text('Default (Recommended)'), findsNothing);
      await tester.tap(chip);
      await tester.pumpAndSettle();
      expect(find.text('Default (Recommended)'), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    },
  );

  for (final turn in [false, true]) {
    testWidgets('the picker follows a model the agent switched to '
        '(${turn ? 'one turn' : 'until another is picked'})', (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()
        ..status = 'idle'
        ..extra = {
          'model': 'opus',
          'resolved_model': 'claude-opus-4-8',
          'model_switch': {
            'from': 'claude-opus-5-6',
            'to': 'claude-opus-4-8',
            'why': 'A safety check flagged a message.',
            'turn': turn,
          },
          'models': [
            {'id': 'opus', 'name': 'Opus 5.6'},
            {'id': 'claude-opus-4-8', 'name': 'Opus 4.8'},
          ],
        };
      client.items.removeWhere((item) => item['kind'] == 'request');
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openChatRow(tester, 'c1');

      final chip = find.byKey(const ValueKey('pill-model'));
      expect(
        find.descendant(of: chip, matching: find.byIcon(Icons.swap_horiz)),
        findsOneWidget,
      );
      await tester.tap(chip);
      await tester.pumpAndSettle();
      expect(
        find.text(
          'Opus 4.8 is answering instead of Opus 5.6. '
          'A safety check flagged a message.',
        ),
        findsOneWidget,
      );
      bool marked(String name) =>
          tester.widget<ListTile>(find.widgetWithText(ListTile, name)).selected;
      expect(marked('Opus 4.8'), !turn);
      expect(marked('Opus 5.6'), turn);
      final other = turn ? 'Opus 4.8' : 'Opus 5.6';
      await tester.tap(find.widgetWithText(ListTile, other));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('model-use')));
      await tester.pumpAndSettle();
      expect(client.bodies['POST /sessions/c1/config'], {
        'model': turn ? 'claude-opus-4-8' : 'opus',
      });
      await tester.pumpWidget(const SizedBox());
    });
  }

  testWidgets(
    'a chat stuck on the same error says so and offers a stronger model at 360 dp',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()
        ..status = 'working'
        ..extra = {
          'activity': 'Run the tests',
          'effort': 'low',
          'stuck': {
            'signature': '0123456789abcdef',
            'tool': 'Bash: flutter test',
            'error': '00:02 +3 -1: /home/u/proj/test/composer_test.dart: keeps the draft after a restart [E]',
            'count': 3,
            'since': 1,
            'at': 2,
          },
          'stuck_times': 1,
        };
      client.items.removeWhere((item) => item['kind'] == 'request');
      await tester.pumpWidget(_app(client));
      await tester.pump(const Duration(milliseconds: 500));
      await _openFolder(tester, 'null|/home/u/proj', settle: false);
      // The chat list says it too, once.
      expect(find.text('Repeats an error · Run the tests'), findsOneWidget);
      await _openChatRow(tester, 'c1', settle: false);
      final banner = find.byKey(const ValueKey('chat-stuck'));
      expect(banner, findsOneWidget);
      expect(
        find.descendant(
          of: banner,
          matching: find.textContaining('Same error 3 times: 00:02'),
        ),
        findsOneWidget,
      );
      // The button keeps its one line beside the text.
      final button = find.byKey(const ValueKey('chat-stuck-model'));
      expect(tester.getSize(button).height, lessThanOrEqualTo(48));
      expect(tester.getRect(button).right, lessThanOrEqualTo(360));
      expect(tester.takeException(), isNull);
      // It opens the model and effort sheet.
      await tester.tap(button);
      for (var i = 0; i < 6; i++) {
        await tester.pump(const Duration(milliseconds: 100));
      }
      expect(find.text('Haiku'), findsWidgets);
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'narrow: agent CLIs in terminals list read-only, chats they hold say so',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()
        ..status = 'idle'
        ..c2InTerminal = 'cli-2-2'
        ..cliSessions = [
          {
            'id': 'cli-1-1',
            'pid': 4242,
            'provider': 'claude',
            'provider_name': 'Claude Code',
            'account_label': 'hsaan',
            'cwd': '/home/u/@Projects/mine/a-long-project-folder-name',
            'title': 'Refactor the pairing flow',
            'permissions': 'yolo',
            'started': 2000,
          },
          // Continues the listed chat c2: shown on that chat's row instead.
          {
            'id': 'cli-2-2',
            'pid': 4343,
            'provider': 'codex',
            'provider_name': 'Codex',
            'cwd': '/home/u/other',
            'started': 1500,
          },
        ];
      client.items.removeWhere((item) => item['kind'] == 'request');
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();

      expect(find.text('In terminals · 1'), findsOneWidget);
      expect(
        find.byKey(const ValueKey('terminal-row-cli-1-1')),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('terminal-row-cli-2-2')), findsNothing);
      expect(
        find.text('a-long-project-folder-name · Claude Code · hsaan · YOLO'),
        findsOneWidget,
      );
      await _openFolder(tester, 'null|/home/u/other');
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('chat-row-c2')),
          matching: find.text('In terminal'),
        ),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('folder-back')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('terminal-row-cli-1-1')));
      await tester.pumpAndSettle();
      expect(find.text('YOLO (none)'), findsOneWidget);
      expect(find.text('4242'), findsOneWidget);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox());
    },
  );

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
    expect(find.text('Fruit chat'), findsWidgets);
    expect(find.text('Old chat'), findsOneWidget);
    // Nothing open: the agents to start a chat with show at once, not behind a button.
    expect(find.byKey(const ValueKey('agents-overview')), findsOneWidget);
    expect(find.byKey(const ValueKey('new-chat-agent-claude')), findsOneWidget);
    // The ACP adapter only repeats Claude Code's sign-ins while Claude Code is installed.
    expect(
      find.byKey(const ValueKey('new-chat-agent-claude-acp')),
      findsNothing,
    );
    expect(find.byKey(const ValueKey('new-chat-close')), findsNothing);

    await tester.tap(find.byKey(const ValueKey('chats-need-you')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('attention-chat-null|c1')));
    await tester.pumpAndSettle();
    expect(find.text('Pick a fruit'), findsOneWidget);
    expect(find.text('Edit main.go'), findsOneWidget);
    expect(find.text('Mango'), findsOneWidget);
    expect(client.calls, contains('POST /sessions/c1/read'));

    // Choosing only marks the option; Answer sends it.
    await tester.tap(find.text('Mango'));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/answer'], isNull);
    await tester.tap(find.byKey(const ValueKey('question-answer')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/answer'], {
      'request': 'r-1',
      'answers': {
        'q1': ['Mango'],
      },
    });

    // Permissions have no button in a chat: /permissions or New chat sets them.
    expect(find.byKey(const ValueKey('pill-mode')), findsNothing);

    // The question is still open in this fake, so the composer stays blocked.
    expect(find.text('Answer the agent above first'), findsOneWidget);

    await tester.pumpWidget(const SizedBox());
  });

  for (final width in [360.0, 1400.0]) {
    testWidgets('opening a chat focuses its composer at width $width', (
      tester,
    ) async {
      tester.view.physicalSize = Size(width, 850);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()
        ..status = 'sleeping'
        ..items = [];
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openChatRow(tester, 'c1');

      final composer = tester.widget<TextField>(
        find.byKey(const ValueKey('chat-input')),
      );
      expect(composer.focusNode!.hasFocus, isTrue);
      final editable = tester.state<EditableTextState>(
        find.descendant(
          of: find.byKey(const ValueKey('chat-input')),
          matching: find.byType(EditableText),
        ),
      );
      expect(editable.renderEditable.selection?.isValid, isTrue);
      expect(editable.renderEditable.selection?.isCollapsed, isTrue);
      final blinkBefore = editable.cursorCurrentlyVisible;
      await tester.pump(editable.cursorBlinkInterval);
      final blinkMid = editable.cursorCurrentlyVisible;
      await tester.pump(editable.cursorBlinkInterval);
      final blinkAfter = editable.cursorCurrentlyVisible;
      expect(
        blinkBefore != blinkMid && blinkAfter == blinkBefore,
        isTrue,
        reason:
            'before=$blinkBefore mid=$blinkMid after=$blinkAfter showCursor=${editable.widget.showCursor} renderShow=${editable.renderEditable.showCursor.value} color=${editable.renderEditable.cursorColor}',
      );
      expect(client.calls, isNot(contains('POST /sessions/c1/start')));

      final draft = 'Draft from the focused composer at $width';
      tester.testTextInput.enterText(draft);
      await tester.pump();
      expect(composer.controller!.text, draft);
      expect(client.calls, contains('POST /sessions/c1/start'));
      if (width == 1400) {
        composer.focusNode!.unfocus();
        await tester.pump();
        expect(composer.focusNode!.hasFocus, isFalse);
        await _openChatRow(tester, 'c1');
        expect(composer.focusNode!.hasFocus, isTrue);
        expect(composer.controller!.text, draft);

        await tester.tap(find.byKey(const ValueKey('folder-back')));
        await tester.pumpAndSettle();
        composer.focusNode!.unfocus();
        await tester.pump();
        expect(composer.focusNode!.hasFocus, isFalse);
        await tester.tap(
          find.byKey(const ValueKey('project-null|/home/u/proj')),
        );
        await tester.pumpAndSettle();
        expect(composer.focusNode!.hasFocus, isTrue);
        expect(composer.controller!.text, draft);
      }
      tester.testTextInput.enterText('');
      await tester.pump();
      await tester.pumpWidget(const SizedBox());
    });
  }

  testWidgets(
    'composer keeps focus and blinking cursor when WorkingLine and Requests panel appear mid-turn',
    (tester) async {
      tester.view.physicalSize = const Size(1400, 850);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final events = Completer<dynamic>();
      final client = FakeRequestsClient()
        ..extra = {}
        ..nextEvents = events;
      chatRequestsPanel.value = true;
      final thread = ChatThread(client, null, 'c1');
      await tester.pumpWidget(
        MaterialApp(
          home: ChatThreadView(
            thread: thread,
            hostName: (_) => 'laptop',
            onClose: () {},
          ),
        ),
      );
      addTearDown(() async {
        await tester.pumpWidget(const SizedBox());
        thread.dispose();
      });
      for (var i = 0; i < 6; i++) {
        await tester.pump(const Duration(milliseconds: 80));
      }

      final beforeEditable = tester.state<EditableTextState>(
        find.descendant(
          of: find.byKey(const ValueKey('chat-input')),
          matching: find.byType(EditableText),
        ),
      );
      expect(beforeEditable.widget.focusNode.hasFocus, isTrue);
      tester.testTextInput.enterText('Typing while agent updates');
      await tester.pump();

      // Now the agent starts working (WorkingLine appears) AND opens the Requests side panel!
      events.complete({
        'seq': 6,
        'info': {
          ...client.info,
          'status': 'working',
          'activity': 'Running tests',
          'requests': fakeRequestCounts,
        },
        'items': const [],
      });
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 100));

      expect(find.byKey(const ValueKey('requests-panel')), findsOneWidget);
      final afterEditable = tester.state<EditableTextState>(
        find.descendant(
          of: find.byKey(const ValueKey('chat-input')),
          matching: find.byType(EditableText),
        ),
      );
      // The exact same EditableTextState survived without unmounting or dropping focus!
      expect(identical(beforeEditable, afterEditable), isTrue);
      expect(afterEditable.widget.focusNode.hasFocus, isTrue);
      expect(afterEditable.renderEditable.selection?.isValid, isTrue);
      final b0 = afterEditable.cursorCurrentlyVisible;
      await tester.pump(afterEditable.cursorBlinkInterval);
      final b1 = afterEditable.cursorCurrentlyVisible;
      await tester.pump(afterEditable.cursorBlinkInterval);
      final b2 = afterEditable.cursorCurrentlyVisible;
      expect(b0 != b1 && b2 == b0, isTrue);
    },
  );

  testWidgets('blocked request marks its folder and chat at 360 dp', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient()
      ..status = 'sleeping'
      ..extra = {'needs_attention': true};
    final attention = find.byWidgetPredicate(
      (w) => w is ChatAttentionOutline && w.active,
    );
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    expect(
      find.ancestor(
        of: find.byKey(const ValueKey('project-null|/home/u/proj')),
        matching: attention,
      ),
      findsOneWidget,
    );

    await _openFolder(tester, 'null|/home/u/proj');
    final chat = find.byKey(const ValueKey('chat-row-c1'));
    expect(find.ancestor(of: chat, matching: attention), findsOneWidget);
    expect(find.text('Needs you · 1'), findsOneWidget);
    expect(find.text('Needs you'), findsNothing);
    client.extra = {};
    await tester.tap(find.byKey(const ValueKey('refresh-folder-chats')));
    await tester.pumpAndSettle();
    expect(find.ancestor(of: chat, matching: attention), findsNothing);
    expect(find.byKey(const ValueKey('chats-need-you')), findsNothing);
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox());
  });

  for (final width in [360.0, 1400.0]) {
    testWidgets(
      'one Needs you action stays visible while scrolling at $width',
      (tester) async {
        tester.view.physicalSize = Size(width, 800);
        tester.view.devicePixelRatio = 1;
        addTearDown(tester.view.reset);
        final client = _FakeClient()
          ..additionalChats = [
            {
              'id': 'blocked',
              'provider': 'claude',
              'title': 'Blocked request',
              'cwd': '/home/u/blocked',
              'status': 'sleeping',
              'needs_attention': true,
              'updated': 500,
            },
            for (var i = 0; i < 24; i++)
              {
                'id': 'older-$i',
                'provider': 'codex',
                'title': 'Archived chat $i',
                'cwd': width == 1400 ? '/home/u/proj' : '/home/u/archive-$i',
                'status': 'sleeping',
                'updated': 400 - i,
              },
          ];
        await tester.pumpWidget(_app(client));
        await tester.pumpAndSettle();

        final action = find.byKey(const ValueKey('chats-need-you'));
        expect(find.text('Needs you · 2'), findsOneWidget);
        expect(find.text('Needs you'), findsNothing);
        expect(find.byKey(const ValueKey('chat-row-c1')), findsNothing);
        if (width == 1400) await _openFolder(tester, 'null|/home/u/proj');
        final before = tester.getTopLeft(action);
        final scroll = tester.state<ScrollableState>(
          find
              .descendant(
                of: find.byKey(const ValueKey('agent-chats')),
                matching: find.byType(Scrollable),
              )
              .first,
        );
        expect(scroll.position.maxScrollExtent, greaterThan(0));
        scroll.position.jumpTo(scroll.position.maxScrollExtent);
        await tester.pumpAndSettle();

        expect(scroll.position.pixels, greaterThan(0));
        expect(tester.getTopLeft(action), before);
        await tester.tap(action);
        await tester.pumpAndSettle();
        expect(
          find.byKey(const ValueKey('attention-chat-null|blocked')),
          findsOneWidget,
        );
        await tester.tap(find.byKey(const ValueKey('attention-chat-null|c1')));
        await tester.pumpAndSettle();
        expect(find.text('Which fruit?'), findsWidgets);
        expect(client.calls, contains('POST /sessions/c1/read'));
        expect(tester.takeException(), isNull);
        await tester.pumpWidget(const SizedBox());
      },
    );
  }

  testWidgets('Agents shows feedback details and can switch devices', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_agentsApp(client, core: _FeedbackCore()));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agents-feedback')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Lost selected device'));
    await tester.pumpAndSettle();
    expect(
      find.text('Open Projects and select another device.'),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('feedback-host-phone')));
    await tester.pumpAndSettle();
    expect(client.calls, contains('GET phone/feedback'));
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'wide: sidebar keeps active folder promoted above idle folders stably',
    (tester) async {
      tester.view.physicalSize = const Size(1400, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient();
      // Fruit chat started first (created: 100) but is active now (waiting), so its folder
      // stays promoted above idle /home/u/other (created: 1000) instead of falling back.
      client.extra = {'created': 100};
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      final proj = tester.getTopLeft(
        find.byKey(const ValueKey('project-null|/home/u/proj')),
      );
      final other = tester.getTopLeft(
        find.byKey(const ValueKey('project-null|/home/u/other')),
      );
      expect(proj.dy, lessThan(other.dy));
      // The folder stays marked, and the single action can open its chat.
      expect(
        find.ancestor(
          of: find.byKey(const ValueKey('project-null|/home/u/proj')),
          matching: find.byWidgetPredicate(
            (w) => w is ChatAttentionOutline && w.active,
          ),
        ),
        findsOneWidget,
      );
      expect(find.text('Needs you · 1'), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    },
  );

  for (final width in [360.0, 1400.0]) {
    testWidgets('removing a group chat returns to the group at width $width', (
      tester,
    ) async {
      tester.view.physicalSize = Size(width, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()
        ..keysTest = true
        ..savedHandoff = true
        ..status = 'idle'
        ..rejectRemove = true;
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openFolder(tester, 'null|/home/u/proj');
      await tester.tap(
        find.descendant(
          of: find.byKey(const ValueKey('chat-row-c2')),
          matching: find.text('Old chat'),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('null|c2')), findsOneWidget);

      Future<void> removeChat() async {
        await tester.tap(find.byKey(const ValueKey('chat-menu')));
        await tester.pumpAndSettle();
        await tester.ensureVisible(find.text('Remove from Covey'));
        await tester.tap(find.text('Remove from Covey'));
        await tester.pumpAndSettle();
        await tester.tap(find.text('Remove'));
        await tester.pumpAndSettle();
      }

      await removeChat();
      expect(find.byKey(const ValueKey('null|c2')), findsOneWidget);
      client.rejectRemove = false;
      await removeChat();
      expect(client.removed, ['c2']);
      expect(find.byKey(const ValueKey('null|c2')), findsNothing);
      expect(find.byKey(const ValueKey('chat-row-c2')), findsNothing);
      await tester.tap(find.byKey(const ValueKey('chat-row-c1')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('null|c1')), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    });

    testWidgets('a missing chat returns to its group at width $width', (
      tester,
    ) async {
      tester.view.physicalSize = Size(width, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()
        ..savedHandoff = true
        ..status = 'idle'
        ..missingC2 = true;
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openFolder(tester, 'null|/home/u/proj');
      await tester.tap(find.byKey(const ValueKey('chat-row-c2')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('folder-back')), findsOneWidget);
      expect(find.byKey(const ValueKey('chat-row-c2')), findsNothing);
      expect(find.byKey(const ValueKey('null|c2')), findsNothing);
      expect(
        find.text('This chat is no longer on its device.'),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('chat-row-c1')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('null|c1')), findsOneWidget);
      expect(
        client.calls.where((c) => c == 'GET /sessions/c2/events'),
        hasLength(1),
      );
      await tester.pumpWidget(const SizedBox());
    });

    testWidgets('folder refresh keeps rows until it answers at width $width', (
      tester,
    ) async {
      tester.view.physicalSize = Size(width, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()..status = 'idle';
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openFolder(tester, 'null|/home/u/other');
      client.calls.clear();
      final pending = Completer<void>();
      client.holdOverview = pending;
      client.showC2 = false;
      final refresh = find.byKey(const ValueKey('refresh-folder-chats'));
      await tester.tap(refresh);
      await tester.pump();
      expect(find.byKey(const ValueKey('chat-row-c2')), findsOneWidget);
      expect(tester.widget<IconButton>(refresh).onPressed, isNull);
      pending.complete();
      await tester.pumpAndSettle();
      expect(client.calls.where((c) => c == 'GET '), hasLength(1));
      expect(client.calls, isNot(contains('GET phone')));
      expect(find.text('No chats in this folder.'), findsOneWidget);
      expect(tester.widget<IconButton>(refresh).onPressed, isNotNull);
      await tester.pumpWidget(const SizedBox());
    });

    testWidgets(
      'group removal counts folded chats and stays in the folder at width $width',
      (tester) async {
        tester.view.physicalSize = Size(width, 900);
        tester.view.devicePixelRatio = 1;
        addTearDown(tester.view.reset);
        final client = _FakeClient()
          ..savedHandoff = true
          ..status = 'idle'
          ..alreadyRemovedC2 = true;
        await tester.pumpWidget(_app(client));
        await tester.pumpAndSettle();
        await _openFolder(tester, 'null|/home/u/proj');
        await tester.tap(find.byTooltip('Manage proj'));
        await tester.pumpAndSettle();
        await tester.tap(find.text('Remove chats in this folder…'));
        await tester.pumpAndSettle();
        expect(find.text('Remove 2 chats from Covey?'), findsOneWidget);
        expect(client.removed, isEmpty);
        await tester.tap(find.text('Remove'));
        await tester.pumpAndSettle();
        expect(client.removed, ['c1']);
        expect(client.calls, contains('DELETE /sessions/c2'));
        expect(find.text('No chats in this folder.'), findsOneWidget);
        expect(find.textContaining('Could not finish removing'), findsNothing);
        await tester.pumpWidget(const SizedBox());
      },
    );

    testWidgets('opening an earlier project chat stays there at width $width', (
      tester,
    ) async {
      tester.view.physicalSize = Size(width, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final update = Completer<dynamic>();
      final client = _FakeClient()
        ..keysTest = true
        ..savedHandoff = true
        ..status = 'idle'
        ..handoff = update;
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openFolder(tester, 'null|/home/u/proj');
      await tester.tap(find.byKey(const ValueKey('chat-chain-c2')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('chat-row-c1')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('null|c1')), findsOneWidget);
      expect(find.byKey(const ValueKey('null|c2')), findsNothing);
      update.complete({'seq': 6, 'info': client.info});
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('null|c1')), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    });

    testWidgets('an open chat follows a failover at width $width', (
      tester,
    ) async {
      tester.view.physicalSize = Size(width, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final handoff = Completer<dynamic>();
      final client = _FakeClient()
        ..keysTest = true
        ..handoff = handoff;
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      final project = find.byKey(const ValueKey('project-null|/home/u/proj'));
      await tester.tap(project);
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('null|c1')), findsOneWidget);

      handoff.complete({
        'seq': 6,
        'info': {...client.info, 'next': 'c2'},
      });
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('null|c1')), findsNothing);
      expect(find.byKey(const ValueKey('null|c2')), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    });
  }

  testWidgets(
    'wide: one New chat, projects in the sidebar, New chat in the pane',
    (tester) async {
      tester.view.physicalSize = const Size(1400, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()..keysTest = true;
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      // A single New chat button, in the sidebar; the tools sit in its footer.
      expect(find.byKey(const ValueKey('agent-new-chat')), findsOneWidget);
      expect(find.byType(FloatingActionButton), findsNothing);
      // Accounts and the Agent Hub live in the Agents tab now.
      expect(find.byKey(const ValueKey('agent-accounts')), findsNothing);
      expect(find.byKey(const ValueKey('agent-hub')), findsNothing);
      expect(find.byKey(const ValueKey('agents-overview')), findsOneWidget);

      // Tapping a Folder Tile directly opens its last chat; only tapping ">" opens its chat list.
      final project = find.byKey(const ValueKey('project-null|/home/u/other'));
      expect(project, findsOneWidget);
      expect(find.text('Old chat'), findsOneWidget);
      expect(find.byKey(const ValueKey('chat-row-c2')), findsNothing);
      await tester.tap(
        find.descendant(of: project, matching: find.text('other')),
      );
      await tester.pumpAndSettle();
      // Directly opened last chat (c2) in the main pane without drilling into the folder list.
      expect(find.byKey(const ValueKey('chat-row-c2')), findsNothing);
      expect(find.byKey(const ValueKey('chat-input')), findsOneWidget);
      // Clicking ">" opens the folder's chat list.
      await tester.tap(
        find.byKey(const ValueKey('project-list-null|/home/u/other')),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('chat-row-c2')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('folder-back')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('chat-row-c2')), findsNothing);
      expect(
        find.descendant(of: project, matching: find.text('Old chat')),
        findsOneWidget,
      );

      // + on a project opens New chat in the main pane for that folder, not a modal.
      await tester.tap(find.byTooltip('New chat in other'));
      await tester.pumpAndSettle();
      expect(find.byType(BottomSheet), findsNothing);
      final sheet = tester.widget<NewChatSheet>(find.byType(NewChatSheet));
      expect(sheet.cwd, '/home/u/other');
      final folder = find.byKey(const ValueKey('new-chat-folder'));
      expect(
        find.descendant(of: folder, matching: find.text('~/other')),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('new-chat-change')));
      await tester.pumpAndSettle();
      expect(folder, findsNothing);
      await tester.ensureVisible(find.byKey(const ValueKey('new-chat-quick')));
      await tester.tap(find.byKey(const ValueKey('new-chat-quick')));
      await tester.pumpAndSettle();
      expect(
        find.descendant(of: folder, matching: find.text('Quick Chat')),
        findsOneWidget,
      );
      await tester.tap(find.byTooltip('New chat in other'));
      await tester.pumpAndSettle();
      expect(
        find.descendant(of: folder, matching: find.text('~/other')),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('new-chat-close')));
      await tester.pumpAndSettle();
      // Closing New chat returns cleanly to the opened chat in the main pane.
      expect(find.byKey(const ValueKey('new-chat-close')), findsNothing);
      expect(find.byKey(const ValueKey('chat-input')), findsOneWidget);

      // The sidebar's width follows a drag.
      final before = tester
          .getSize(find.byKey(const ValueKey('agent-chats')))
          .width;
      await tester.drag(
        find.byKey(const ValueKey('agents-sidebar-resize')),
        const Offset(80, 0),
      );
      await tester.pumpAndSettle();
      expect(
        tester.getSize(find.byKey(const ValueKey('agent-chats'))).width,
        greaterThan(before + 40),
      );

      // Ctrl+N opens it too; starting a chat opens that chat in the pane.
      await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
      await tester.sendKeyEvent(LogicalKeyboardKey.keyN);
      await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
      await tester.pumpAndSettle();
      expect(find.byType(NewChatSheet), findsOneWidget);
      await _chooseProject(tester);
      // Active profile starts selected automatically with an explicit model (no "Default").
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-gem-badge')),
        findsOneWidget,
      );
      expect(find.textContaining('Default'), findsNothing);
      await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-gem')));
      await tester.pump();
      await tester.tap(find.byKey(const ValueKey('new-chat-agent-claude')));
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey('new-chat-prompt')),
        'Hello',
      );
      await tester.ensureVisible(find.byKey(const ValueKey('new-chat-start')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('new-chat-start')));
      await tester.pumpAndSettle();
      expect(client.creates, hasLength(1));
      expect(find.byType(NewChatSheet), findsNothing);
      expect(find.text('Pick a fruit'), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    },
  );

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
    await _openChatRow(tester, 'c1');
    expect(find.text('Run rm -rf build?'), findsOneWidget);
    await tester.tap(find.text('Always allow'));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/answer'], {
      'request': 'r-2',
      'choice': 'always',
    });
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('narrow: usage limits strip, one line per sign-in', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(420, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.ensureVisible(find.text('Usage limits'));
    expect(find.text('88%'), findsOneWidget);
    expect(find.text('25%'), findsOneWidget);
    expect(find.byKey(const ValueKey('quota-codex-gem')), findsOneWidget);
    expect(find.text('60%'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('sidebar-limits-toggle')));
    await tester.pumpAndSettle();
    expect(
      find.textContaining('Usage limits · lowest 25% left', findRichText: true),
      findsOneWidget,
    );
    expect(find.byKey(const ValueKey('quota-codex-gem')), findsNothing);
    await tester.pumpWidget(const SizedBox());
  });

  for (final wide in [false, true]) {
    testWidgets(
      '${wide ? 'wide' : 'narrow'}: tmux keys switch, pick and close chats',
      (tester) async {
        tester.view.physicalSize = wide
            ? const Size(1400, 900)
            : const Size(420, 900);
        tester.view.devicePixelRatio = 1;
        addTearDown(tester.view.reset);
        final client = _FakeClient();
        client.items = [
          {'id': 'u1', 'kind': 'user', 'text': 'hello'},
        ];
        client.status = 'idle';
        client.keysTest = true;
        Future<void> settle() async {
          for (var i = 0; i < 12; i++) {
            await tester.pump(const Duration(milliseconds: 100));
          }
        }

        await tester.pumpWidget(_app(client));
        await settle();

        Future<void> prefix(LogicalKeyboardKey key) async {
          await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
          await tester.sendKeyEvent(LogicalKeyboardKey.keyB);
          await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
          await tester.pump();
          expect(
            find.byKey(const ValueKey('chat-prefix-hint')),
            findsOneWidget,
          );
          await tester.sendKeyEvent(key);
          await settle();
          expect(find.byKey(const ValueKey('chat-prefix-hint')), findsNothing);
        }

        final c1 = find.byKey(const ValueKey('null|c1'));
        final c2 = find.byKey(const ValueKey('null|c2'));

        // No chat open: n opens the first chat by start order (c2 started before c1).
        await prefix(LogicalKeyboardKey.keyN);
        expect(c2, findsOneWidget);
        await prefix(LogicalKeyboardKey.keyN);
        expect(c1, findsOneWidget);
        expect(c2, findsNothing);
        // Wraps around, both ways.
        await prefix(LogicalKeyboardKey.keyN);
        expect(c2, findsOneWidget);
        await prefix(LogicalKeyboardKey.keyP);
        expect(c1, findsOneWidget);
        // l goes back to the chat open before.
        await prefix(LogicalKeyboardKey.keyL);
        expect(c2, findsOneWidget);
        await prefix(LogicalKeyboardKey.digit1);
        expect(c1, findsOneWidget);

        // w: the picker, filtered by typing, opened with Enter.
        await prefix(LogicalKeyboardKey.keyW);
        expect(find.byKey(const ValueKey('chat-picker')), findsOneWidget);
        expect(find.byKey(const ValueKey('chat-picker-0')), findsOneWidget);
        await tester.enterText(
          find.byKey(const ValueKey('chat-picker-filter')),
          'old',
        );
        await tester.pump();
        expect(find.byKey(const ValueKey('chat-picker-1')), findsNothing);
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await settle();
        expect(find.byKey(const ValueKey('chat-picker')), findsNothing);
        expect(c2, findsOneWidget);

        // Keys after the prefix never reach the message box.
        await prefix(LogicalKeyboardKey.keyP);
        expect(c1, findsOneWidget);
        final input = find.byKey(const ValueKey('chat-input'));
        await tester.tap(input);
        await tester.pump();
        await tester.enterText(input, 'draft');
        // Ctrl+D with text in the box leaves the chat open.
        await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
        await tester.sendKeyEvent(LogicalKeyboardKey.keyD);
        await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
        await settle();
        expect(c1, findsOneWidget);
        // Switching away and back keeps the unsent message.
        await prefix(LogicalKeyboardKey.keyN);
        expect(c2, findsOneWidget);
        expect(find.text('draft'), findsNothing);
        await prefix(LogicalKeyboardKey.keyL);
        expect(c1, findsOneWidget);
        expect(find.text('draft'), findsOneWidget);
        await tester.enterText(input, '');
        await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
        await tester.sendKeyEvent(LogicalKeyboardKey.keyD);
        await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
        await settle();
        expect(c1, findsNothing);
        expect(
          find.byKey(const ValueKey('project-null|/home/u/other')),
          findsOneWidget,
        );

        // c: New chat (the pane on wide screens, the sheet on phones).
        await prefix(LogicalKeyboardKey.keyC);
        expect(
          find.byKey(const ValueKey('new-chat-agent-claude')),
          findsWidgets,
        );
        if (wide) {
          expect(find.byKey(const ValueKey('new-chat-close')), findsOneWidget);
          await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
          await tester.sendKeyEvent(LogicalKeyboardKey.keyD);
          await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
          await settle();
          expect(find.byKey(const ValueKey('new-chat-close')), findsNothing);
        }
        await tester.pumpWidget(const SizedBox());
      },
    );
  }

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
    await tester.tap(find.byKey(const ValueKey('chats-need-you')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('attention-chat-null|c1')));
    await tester.pumpAndSettle();
    expect(find.byTooltip('Back'), findsOneWidget);
    final send = find.byKey(const ValueKey('chat-send'));
    expect(
      tester
          .widget<InkWell>(
            find.descendant(of: send, matching: find.byType(InkWell)),
          )
          .onTap,
      isNull,
    );
    await tester.enterText(find.byKey(const ValueKey('chat-input')), 'Use Go');
    await tester.pump();
    await tester.tap(send);
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/prompt'], {'text': 'Use Go'});
    // /permissions opens the modes instead of going to the agent; YOLO then shows.
    client.bodies.remove('POST /sessions/c1/prompt');
    await tester.enterText(
      find.byKey(const ValueKey('chat-input')),
      '/permissions',
    );
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('chat-send')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/prompt'], isNull);
    await tester.tap(find.text('YOLO').last);
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/config'], {
      'mode': 'bypassPermissions',
    });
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
    await _chooseProject(tester);
    expect(find.text('Not installed: Gemini CLI'), findsOneWidget);
    // Active profile (codex-gem) starts selected; switch to Codex.
    expect(
      find.byKey(const ValueKey('new-chat-agent-codex-gem-badge')),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-gem')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex')));
    await tester.pumpAndSettle();
    await _chooseModel(tester, 'codex', 'GPT-6');
    expect(find.text('~/proj'), findsOneWidget);
    // YOLO, loop, failover, answers and parallel agents are set in the chat itself.
    for (final gone in [
      'YOLO',
      'Loop mode',
      'Questions',
      'Agents in parallel',
    ]) {
      expect(find.text(gone), findsNothing);
    }
    expect(find.byKey(const ValueKey('new-chat-more')), findsNothing);
    await tester.enterText(
      find.byKey(const ValueKey('new-chat-prompt')),
      'Fix the tests',
    );
    await tester.tap(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    // New chats default to High effort where the model offers it.
    expect(client.bodies['POST /sessions'], {
      'provider': 'codex',
      'cwd': '/home/u/proj',
      'prompt': 'Fix the tests',
      'model': 'gpt-6',
      'effort': 'high',
    });
    // The new chat opens.
    expect(find.text('Fruit chat'), findsWidgets);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('new chat: model and effort before it starts', (tester) async {
    tester.view.physicalSize = const Size(420, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agent-new-chat')));
    await tester.pumpAndSettle();
    await _chooseProject(tester);
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-gem')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-claude')));
    await tester.pumpAndSettle();
    final chip = find.byKey(const ValueKey('new-chat-model-claude'));
    // Known models auto-select an explicit model + high effort (never "Default" or "Choose model").
    expect(
      find.descendant(of: chip, matching: find.text('Sonnet · high')),
      findsOneWidget,
    );
    // New chats start in YOLO.
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('new-chat-mode')),
        matching: find.text('YOLO'),
      ),
      findsOneWidget,
    );
    await tester.tap(chip);
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('model-default')), findsNothing);
    await tester.tap(find.text('Sonnet'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('effort-high')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('model-use')));
    await tester.pumpAndSettle();
    expect(
      find.descendant(of: chip, matching: find.text('Sonnet · high')),
      findsOneWidget,
    );
    // Permissions are chosen here, before the chat starts.
    await tester.tap(find.byKey(const ValueKey('new-chat-mode')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Accept edits'));
    await tester.pumpAndSettle();
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('new-chat-mode')),
        matching: find.text('Accept edits'),
      ),
      findsOneWidget,
    );
    await tester.enterText(find.byKey(const ValueKey('new-chat-prompt')), 'Go');
    await tester.tap(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions'], {
      'provider': 'claude',
      'cwd': '/home/u/proj',
      'prompt': 'Go',
      'mode': 'acceptEdits',
      'model': 'sonnet',
      'effort': 'high',
    });
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('new chat: starts on the model and effort used last', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(420, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient()
      ..lastChoices = {
        'claude': {'model': 'sonnet', 'effort': 'high'},
      };
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agent-new-chat')));
    await tester.pumpAndSettle();
    await _chooseProject(tester);
    // Last used profile (claude) and its model/effort are auto-selected.
    expect(
      find.byKey(const ValueKey('new-chat-agent-claude-badge')),
      findsOneWidget,
    );
    final chip = find.byKey(const ValueKey('new-chat-model-claude'));
    expect(
      find.descendant(of: chip, matching: find.text('Sonnet · high')),
      findsOneWidget,
    );
    await tester.enterText(find.byKey(const ValueKey('new-chat-prompt')), 'Go');
    await tester.tap(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    final body = client.bodies['POST /sessions'] as Map;
    expect(body['model'], 'sonnet');
    expect(body['effort'], 'high');
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('new chat: each agent in the line keeps its own model', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(420, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agent-new-chat')));
    await tester.pumpAndSettle();
    await _chooseProject(tester);
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-gem')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-claude')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-gem')));
    await tester.pumpAndSettle();
    final codex = find.byKey(const ValueKey('new-chat-model-codex-gem'));
    expect(
      find.descendant(of: codex, matching: find.text('2 · GPT-6 · high')),
      findsOneWidget,
    );
    await tester.tap(codex);
    await tester.pumpAndSettle();
    expect(find.text('GPT-6'), findsOneWidget);
    // A model the agent has not listed yet, by its ID.
    await tester.enterText(
      find.byKey(const ValueKey('model-custom')),
      'gpt-6-mini',
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('model-use')));
    await tester.pumpAndSettle();
    expect(find.text('2 · gpt-6-mini'), findsOneWidget);
    await tester.ensureVisible(find.byKey(const ValueKey('new-chat-start')));
    await tester.tap(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    final body = client.bodies['POST /sessions']! as Map;
    expect((body['plan'] as Map)['targets'], [
      {'provider': 'claude', 'model': 'sonnet', 'effort': 'high'},
      {'provider': 'codex', 'account': 'gem', 'model': 'gpt-6-mini'},
    ]);
    expect(body.containsKey('model'), isFalse);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'the chat list turns a chat\'s alerts on this device on and off',
    (tester) async {
      tester.view.physicalSize = const Size(1400, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient();
      client.status = 'idle';
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openFolder(tester, 'null|/home/u/proj');
      // A chat started here alerts this device until someone changes its list.
      await tester.tap(
        find.byKey(const ValueKey('chat-row-c1')),
        buttons: kSecondaryMouseButton,
        kind: PointerDeviceKind.mouse,
      );
      await tester.pumpAndSettle();
      expect(find.text('Stop alerts on this device'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('chat-row-alerts')));
      await tester.pumpAndSettle();
      expect(client.bodies['POST /sessions/c1/alerts'], {
        'device': '',
        'on': false,
      });
      await tester.pumpWidget(const SizedBox());
    },
  );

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
    await _openChatRow(tester, 'c1');
    await tester.tap(find.byKey(const ValueKey('chat-context')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('context-mcp')));
    await tester.pumpAndSettle();
    expect(find.text('docs'), findsOneWidget);
    expect(
      tester.widget<Text>(find.byKey(const ValueKey('mcp-summary'))).data,
      startsWith('1 of 2 servers on · 1 tools.'),
    );
    // A server's tools open under it.
    expect(find.text('search'), findsNothing);
    await tester.tap(find.byKey(const ValueKey('mcp-tools-docs')));
    await tester.pumpAndSettle();
    expect(find.text('search'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('mcp-docs')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/mcp'], {
      'name': 'docs',
      'enabled': false,
    });
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('a loop that waits for quota shows when it checks again', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(400, 860);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    client.items = [
      {'id': 'u1', 'kind': 'user', 'text': 'hello'},
    ];
    client.status = 'idle';
    client.extra = {
      'loop': true,
      'quota_wait': DateTime.now()
          .add(const Duration(seconds: 90))
          .millisecondsSinceEpoch,
      'quota_why': 'Fake 5h full; Codex week full',
    };
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await _openFolder(tester, 'null|/home/u/proj');
    expect(find.textContaining('waiting for quota'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('chat-row-c1')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('chat-quota-wait')), findsOneWidget);
    expect(
      find.textContaining('Waiting for quota · checks again in'),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('chat-quota-check')));
    await tester.pumpAndSettle();
    expect(client.calls, contains('POST /sessions/c1/quota-check'));
    await tester.tap(find.byKey(const ValueKey('chat-quota-stop')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /sessions/c1/config'], {'loop': false});
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('the CPU button: shown where it works, chosen in its sheet', (
    tester,
  ) async {
    for (final size in const [Size(360, 760), Size(1400, 1000)]) {
      tester.view.physicalSize = size;
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient();
      client.status = 'idle';
      client.extra = {'cpu': 'default'};
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openChatRow(tester, 'c1');
      final pill = find.byKey(const ValueKey('pill-cpu'));
      await tester.ensureVisible(pill);
      await tester.pumpAndSettle();
      await tester.tap(pill);
      await tester.pumpAndSettle();
      expect(find.text('CPU for this chat'), findsOneWidget);
      // The choice it has changes nothing.
      await tester.tap(find.byKey(const ValueKey('cpu-default')));
      await tester.pumpAndSettle();
      expect(client.bodies['POST /sessions/c1/config'], isNull);
      await tester.tap(pill);
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('cpu-least')));
      await tester.pumpAndSettle();
      expect(client.bodies['POST /sessions/c1/config'], {'cpu': 'least'});
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox());
    }
    // Least stands out and says so.
    final least = _FakeClient()
      ..status = 'idle'
      ..extra = {'cpu': 'least'};
    await tester.pumpWidget(_app(least));
    await tester.pumpAndSettle();
    await _openChatRow(tester, 'c1');
    expect(find.text('CPU least'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    // A device that cannot do it, or with an older Covey.
    final client = _FakeClient()..status = 'idle';
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await _openChatRow(tester, 'c1');
    expect(find.byKey(const ValueKey('pill-cpu')), findsNothing);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'chat controls: limit windows, answers, loop settings, retries, instructions',
    (tester) async {
      tester.view.physicalSize = const Size(1400, 1000);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient();
      client.items = [
        {'id': 'u1', 'kind': 'user', 'text': 'hello'},
      ];
      client.status = 'idle';
      client.extra = {
        'limits': [
          {'window': '5h', 'used_percent': 40},
          {'window': 'week', 'used_percent': 75},
          {'window': 'month', 'used_percent': 95},
        ],
        'retrying': 2,
        'retry_limit': 4,
        'retry_at': DateTime.now()
            .add(const Duration(seconds: 50))
            .millisecondsSinceEpoch,
      };
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openChatRow(tester, 'c1');
      // Every limit window shows in the header, apart from the chat's settings.
      String label(String key) => tester
          .widget<Text>(
            find.descendant(
              of: find.byKey(ValueKey(key)),
              matching: find.byType(Text),
            ),
          )
          .data!;
      String text(String key) =>
          tester.widget<Text>(find.byKey(ValueKey(key))).data!;
      // What is left of each window, in one small button with tiny rings, 5-hour first.
      final rings = tester
          .widget<UsagePill>(find.byKey(const ValueKey('chat-usage')))
          .parts
          .map((r) => r.text)
          .toList();
      expect(rings, ['5h 60', 'wk 25', 'mo 5']);
      expect(find.byKey(const ValueKey('pill-limit-5h')), findsNothing);
      // The answer mode says what it is, even when it follows the device.
      expect(label('pill-answers'), 'Unattended · device');
      expect(label('pill-loop'), 'Loop off');
      expect(label('pill-retry'), 'Retrying');
      // Your messages are outlined in the accent colour.
      final bubble = tester.widget<Container>(
        find.byKey(const ValueKey('user-u1')),
      );
      expect((bubble.decoration! as BoxDecoration).border, isNotNull);

      // Usage opens from the gauge: each window with its bar.
      // The figures open a compact card: this chat, then every sign-in's windows.
      await tester.tap(find.byKey(const ValueKey('chat-usage')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('usage-card')), findsOneWidget);
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('usage-card')),
          matching: find.byType(AccountLimitsPanel),
        ),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('usage-card-details')));
      await tester.pumpAndSettle();
      // (the sidebar's usage panel shows the same windows; look inside the sheet)
      Finder inSheet(Finder f) =>
          find.descendant(of: find.byType(UsageSheet), matching: f);
      expect(inSheet(find.text('5-hour')), findsOneWidget);
      expect(inSheet(find.text('Monthly')), findsOneWidget);
      expect(inSheet(find.text('5% left')), findsOneWidget);
      await tester.tapAt(const Offset(700, 40));
      await tester.pumpAndSettle();

      // A pending retry can be stopped.
      expect(
        find.textContaining('Service error: retry 2 of 4'),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('chat-stop-retry')));
      await tester.pumpAndSettle();
      expect(client.calls, contains('POST /sessions/c1/stop-retry'));

      // Loop settings: message, how Covey calls you, kept for new chats. No retries here.
      await tester.tap(find.byKey(const ValueKey('pill-loop')));
      await tester.pumpAndSettle();
      expect(find.textContaining('LOOP-DONE'), findsOneWidget);
      expect(find.byKey(const ValueKey('retry-less')), findsNothing);
      await tester.tap(find.byKey(const ValueKey('loop-on')));
      await tester.enterText(
        find.byKey(const ValueKey('loop-message')),
        'continue with the next task',
      );
      await tester.ensureVisible(
        find.byKey(const ValueKey('loop-alert-notify')),
      );
      await tester.tap(find.byKey(const ValueKey('loop-alert-notify')));
      await tester.ensureVisible(find.byKey(const ValueKey('loop-save')));
      await tester.tap(find.byKey(const ValueKey('loop-save')));
      await tester.pumpAndSettle();
      expect(client.bodies['POST /sessions/c1/config'], {
        'loop': true,
        'loop_prompt': 'continue with the next task',
        'loop_alert': 'notify',
        'remember': true,
      });

      // Errors on their own: retries, and how Covey calls you when they run out.
      await tester.tap(find.byKey(const ValueKey('pill-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('loop-message')), findsNothing);
      expect(find.byKey(const ValueKey('retry-stop')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('retry-less')));
      await tester.pump();
      expect(text('retry-count'), '3×'); // the chat's 4, one fewer
      await tester.ensureVisible(
        find.byKey(const ValueKey('retry-alert-ring')),
      );
      await tester.tap(find.byKey(const ValueKey('retry-alert-ring')));
      await tester.ensureVisible(find.byKey(const ValueKey('retry-save')));
      await tester.tap(find.byKey(const ValueKey('retry-save')));
      await tester.pumpAndSettle();
      expect(client.bodies['POST /sessions/c1/config'], {
        'retry_limit': 3,
        'retry_alert': 'ring',
        'remember': true,
      });

      // Direct chat-screen controls replace duplicated/bloated overflow menu entries.
      expect(find.byKey(const ValueKey('chat-alerts-btn')), findsOneWidget);
      expect(find.byKey(const ValueKey('chat-context')), findsOneWidget);
      expect(find.byKey(const ValueKey('pill-signins')), findsOneWidget);
      expect(find.byKey(const ValueKey('chat-usage')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('chat-menu')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('menu-signins')), findsNothing);
      expect(find.byKey(const ValueKey('menu-usage')), findsNothing);
      expect(find.byKey(const ValueKey('menu-alerts')), findsNothing);
      expect(find.byKey(const ValueKey('menu-loop')), findsNothing);
      expect(find.byKey(const ValueKey('menu-retry')), findsNothing);
      expect(find.byKey(const ValueKey('menu-failover')), findsNothing);
      expect(find.byKey(const ValueKey('menu-instructions')), findsNothing);
      expect(find.byKey(const ValueKey('menu-mcp')), findsNothing);
      expect(find.byKey(const ValueKey('menu-copy')), findsOneWidget);
      await tester.tapAt(const Offset(10, 10));
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey('chat-usage')));
      await tester.pumpAndSettle();
      expect(
        find.descendant(
          of: find.byType(BottomSheet),
          matching: find.text('Weekly'),
        ),
        findsOneWidget,
      );
      await tester.tapAt(const Offset(10, 10));
      await tester.pumpAndSettle();

      // Instruction files the agent reads, with their text.
      await tester.tap(find.byKey(const ValueKey('chat-context')));
      await tester.pumpAndSettle();
      expect(find.textContaining('CLAUDE.md'), findsWidgets);
      expect(find.textContaining('your file for every folder'), findsOneWidget);
      await tester.tap(
        find.byKey(const ValueKey('instruction-/home/u/proj/AGENTS.md')),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('Run the tests.'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('context-mcp')));
      await tester.pumpAndSettle();
      expect(find.text('docs'), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    },
  );

  for (final wide in [true, false]) {
    testWidgets(
      'steps open ${wide ? 'beside the chat' : 'in a sheet'} and close with their button',
      (tester) async {
        tester.view.physicalSize = wide
            ? const Size(1500, 900)
            : const Size(400, 860);
        tester.view.devicePixelRatio = 1;
        addTearDown(tester.view.reset);
        final client = _FakeClient();
        client.status = 'idle';
        client.items = [
          {'id': 'u1', 'kind': 'user', 'text': 'run it'},
          {
            'id': 't-1',
            'kind': 'tool',
            'tool': {
              'name': 'Bash',
              'title': 'Run the tests',
              'kind': 'exec',
              'status': 'done',
              'input': 'go test ./...',
              'output': 'ok  covey/internal 1.2s',
            },
          },
          {'id': 'a1', 'kind': 'text', 'text': 'All green.'},
        ];
        await tester.pumpWidget(_app(client));
        await tester.pumpAndSettle();
        await _openChatRow(tester, 'c1');
        // The row never grows in the timeline: its output is not there.
        expect(find.text('ok  covey/internal 1.2s'), findsNothing);
        final reply = tester.getTopLeft(find.text('All green.'));
        await tester.tap(find.byKey(const ValueKey('tool-t-1')));
        await tester.pumpAndSettle();
        expect(find.byKey(const ValueKey('step-t-1')), findsOneWidget);
        expect(find.text('ok  covey/internal 1.2s'), findsOneWidget);
        expect(find.text('COMMAND'), findsOneWidget);
        expect(find.byType(BottomSheet), wide ? findsNothing : findsOneWidget);
        if (wide) {
          // The chat stays where it was, beside the step.
          expect(tester.getTopLeft(find.text('All green.')).dy, reply.dy);
          expect(find.byKey(const ValueKey('step-resize')), findsOneWidget);
        }
        await tester.tap(find.byKey(const ValueKey('step-close')));
        await tester.pumpAndSettle();
        expect(find.byKey(const ValueKey('step-t-1')), findsNothing);
        expect(find.text('All green.'), findsOneWidget);

        if (!wide) {
          // Phones: compact settings, direct Alerts/Context/Focus in app bar, Sign-ins & Usage in composer, lean overflow menu.
          expect(
            find.descendant(
              of: find.byKey(const ValueKey('pill-answers')),
              matching: find.byType(Text),
            ),
            findsNothing,
          );
          expect(find.byKey(const ValueKey('chat-alerts-btn')), findsOneWidget);
          expect(find.byKey(const ValueKey('chat-context')), findsOneWidget);
          expect(find.byKey(const ValueKey('pill-signins')), findsOneWidget);
          expect(find.byKey(const ValueKey('chat-usage')), findsOneWidget);
          final box = tester.getSize(find.byKey(const ValueKey('chat-box')));
          expect(box.height, lessThan(125));
          await tester.tap(find.byKey(const ValueKey('chat-menu')));
          await tester.pumpAndSettle();
          expect(find.byKey(const ValueKey('menu-instructions')), findsNothing);
          expect(find.byKey(const ValueKey('menu-signins')), findsNothing);
          expect(find.byKey(const ValueKey('menu-usage')), findsNothing);
          expect(find.byKey(const ValueKey('menu-alerts')), findsNothing);
          expect(find.byKey(const ValueKey('menu-copy')), findsOneWidget);
          expect(tester.takeException(), isNull);
        }
        await tester.pumpWidget(const SizedBox());
      },
    );
  }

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
      'activity': 'Thinking',
      'agent_retry': 2,
      'agent_retry_max': 10,
      'agent_retry_why': 'no connection',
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
    await _openChatRow(tester, 'c1', settle: false);
    // The subagent's text is inside its card, not in the timeline.
    expect(find.text('sub says hi'), findsNothing);
    expect(find.textContaining('Explore · background'), findsOneWidget);
    // The running helper shows above the composer (not as a count).
    expect(find.text('Running · 1 other step'), findsOneWidget);
    expect(find.text('1 background task still working'), findsOneWidget);
    expect(find.text('Loop on'), findsOneWidget);
    // The header says Working; what and how long is the working line's, and no bar runs under it.
    expect(find.text('Working'), findsWidgets);
    expect(find.textContaining('Thinking ·'), findsNothing);
    expect(
      find.byWidgetPredicate(
        (w) => w is LinearProgressIndicator && w.value == null,
      ),
      findsNothing,
    );
    // The agent's own retries show, and say what goes on meanwhile.
    expect(
      find.textContaining('No connection · retry 2 of 10'),
      findsOneWidget,
    );
    expect(find.byKey(const ValueKey('chat-agent-retry-now')), findsOneWidget);
    await tester.tap(find.text('Agent: dig').first);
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

    // A hardware keyboard: Shift+Enter starts a new line, Enter sends.
    await tester.enterText(find.byKey(const ValueKey('chat-input')), 'one');
    await tester.pump(const Duration(milliseconds: 300));
    await tester.sendKeyDownEvent(LogicalKeyboardKey.shiftLeft);
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await tester.sendKeyUpEvent(LogicalKeyboardKey.shiftLeft);
    await tester.pump();
    final input = tester.widget<TextField>(
      find.byKey(const ValueKey('chat-input')),
    );
    expect(input.controller!.text, 'one\n');
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await tester.pump(const Duration(milliseconds: 300));
    expect(client.bodies['POST /sessions/c1/prompt'], {'text': 'one'});
    expect(input.controller!.text, isEmpty);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('folder picker finds a folder by typing its name', (
    tester,
  ) async {
    final client = _FakeClient();
    String? picked;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () async =>
                  picked = await showModalBottomSheet<String>(
                    context: context,
                    isScrollControlled: true,
                    builder: (_) => FolderPicker(client: client, host: null),
                  ),
              child: const Text('pick'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('pick'));
    await tester.pumpAndSettle();
    expect(find.text('proj'), findsOneWidget);
    await tester.enterText(find.byKey(const ValueKey('folder-find')), 'cov');
    await tester.pump(const Duration(milliseconds: 300));
    await tester.pump();
    expect(client.queries['GET /dirs/find'], {'q': 'cov'});
    expect(find.text('covey'), findsOneWidget);
    expect(find.text('proj'), findsNothing);
    expect(find.text('Use covey'), findsOneWidget);
    await tester.testTextInput.receiveAction(TextInputAction.done);
    await tester.pumpAndSettle();
    expect(picked, '/home/u/@Projects/mine/covey');
  });

  testWidgets('a long run of steps folds into a summary until tapped', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    client.items = [
      {'id': 'u1', 'kind': 'user', 'text': 'Look around'},
      for (var i = 0; i < 6; i++)
        {
          'id': 's$i',
          'kind': 'tool',
          'tool': {
            'name': i < 4 ? 'Bash' : 'Read',
            'title': 'Step $i',
            'kind': i < 4 ? 'exec' : 'read',
            'status': i == 2 ? 'failed' : 'done',
            'input': 'echo $i',
          },
        },
    ];
    await tester.pumpWidget(_app(client));
    await tester.pump(const Duration(milliseconds: 500));
    await _openChatRow(tester, 'c1', settle: false);
    expect(
      find.text('6 steps · 4 commands, 2 reads · 1 failed'),
      findsOneWidget,
    );
    // Folded: only the failed step and the last one show.
    expect(find.byKey(const ValueKey('tool-s0')), findsNothing);
    expect(find.byKey(const ValueKey('tool-s2')), findsOneWidget);
    expect(find.byKey(const ValueKey('tool-s5')), findsOneWidget);
    expect(find.text('Show 4 more'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('tool-group-s0')));
    await tester.pump();
    for (var i = 0; i < 6; i++) {
      expect(find.byKey(ValueKey('tool-s$i')), findsOneWidget);
    }
    await tester.tap(find.byKey(const ValueKey('tool-group-s0')));
    await tester.pump();
    expect(find.byKey(const ValueKey('tool-s0')), findsNothing);
  });

  testWidgets('queued messages: edit, send now, Ctrl+Enter; running shells', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    client.status = 'working';
    final now = DateTime.now().millisecondsSinceEpoch;
    client.items = [
      {'id': 'u1', 'kind': 'user', 'text': 'Build it'},
      {
        'id': 't-sh',
        'kind': 'tool',
        'time': now - 75000,
        'tool': {
          'name': 'Bash',
          'title': 'Run a command',
          'kind': 'exec',
          'status': 'running',
          'input': 'npm run build\necho done',
        },
      },
      {
        'id': 't-bg',
        'kind': 'tool',
        'time': now - 5000,
        'tool': {
          'name': 'Bash',
          'title': 'Run a command',
          'kind': 'exec',
          'status': 'done',
          'input': 'tail -f server.log',
        },
        'agent': {'status': 'running', 'background': true},
      },
      {
        'id': 'u2',
        'kind': 'user',
        'text': 'also run the linter',
        'queued': true,
      },
    ];
    await tester.pumpWidget(_app(client));
    await tester.pump(const Duration(milliseconds: 500));
    await _openChatRow(tester, 'c1', settle: false);
    // Running shells, the background one tagged, with how long each has run.
    expect(find.byKey(const ValueKey('chat-running')), findsOneWidget);
    expect(find.text('Running · 2 shells'), findsOneWidget);
    Finder running(String text) => find.descendant(
      of: find.byKey(const ValueKey('chat-running')),
      matching: find.text(text),
    );
    expect(running('npm run build'), findsOneWidget);
    expect(running('background'), findsOneWidget);
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('chat-running')),
        matching: find.textContaining(RegExp(r'^1m \d{2}s$')),
      ),
      findsOneWidget,
    );
    // The queued message waits above the composer, not in the timeline.
    expect(find.byKey(const ValueKey('queued-u2')), findsOneWidget);
    expect(find.text('also run the linter'), findsOneWidget);
    expect(
      find.text('Queue a message · Ctrl+Enter sends it now'),
      findsOneWidget,
    );

    await tester.tap(find.byKey(const ValueKey('queued-now-u2')));
    await tester.pump();
    expect(client.bodies['POST /sessions/c1/queued/u2'], {'now': true});

    // Edit takes it back into the text box.
    await tester.tap(find.byKey(const ValueKey('queued-edit-u2')));
    await tester.pump();
    expect(client.bodies['POST /sessions/c1/queued/u2'], {'remove': true});
    final field = tester.widget<TextField>(
      find.byKey(const ValueKey('chat-input')),
    );
    expect(field.controller!.text, 'also run the linter');

    // Ctrl+Enter sends it with now.
    await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await tester.pump();
    expect(client.bodies['POST /sessions/c1/prompt'], {
      'text': 'also run the linter',
      'now': true,
    });
  });

  testWidgets('attachments: paste files, send them, mention files with @', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    client.status = 'idle';
    client.items = [
      {
        'id': 'u0',
        'kind': 'user',
        'text': '',
        'files': [
          {'name': 'notes.md', 'path': '/x/notes.md', 'size': 2048},
        ],
      },
    ];
    final dir = Directory.systemTemp.createTempSync('covey-attach-test-');
    addTearDown(() => dir.deleteSync(recursive: true));
    final notes = File('${dir.path}/log.txt')..writeAsStringSync('boom');
    ChatFiles.debugClipboard = () async => [LocalFile(notes.path)];
    addTearDown(() => ChatFiles.debugClipboard = null);
    await tester.pumpWidget(_app(client));
    await tester.pump(const Duration(milliseconds: 500));
    await _openChatRow(tester, 'c1', settle: false);
    // A sent message's files show under it.
    expect(find.byKey(const ValueKey('user-files-u0')), findsOneWidget);
    expect(find.text('notes.md'), findsOneWidget);
    expect(find.text('2 KB'), findsOneWidget);

    // Ctrl+V with a file on the clipboard attaches it instead of typing.
    await tester.tap(find.byKey(const ValueKey('chat-input')));
    await tester.pump();
    await tester.sendKeyDownEvent(LogicalKeyboardKey.controlLeft);
    await tester.sendKeyEvent(LogicalKeyboardKey.keyV);
    await tester.sendKeyUpEvent(LogicalKeyboardKey.controlLeft);
    await tester.runAsync(
      () => Future<void>.delayed(const Duration(milliseconds: 50)),
    );
    await tester.pump(const Duration(milliseconds: 100));
    expect(client.uploads, ['log.txt']);
    expect(find.byKey(const ValueKey('chat-attachment-0')), findsOneWidget);
    expect(find.text('log.txt'), findsOneWidget);

    // Enter sends the files with no text, once they are uploaded.
    await tester.runAsync(
      () => Future<void>.delayed(const Duration(milliseconds: 100)),
    );
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.text('4 B'), findsOneWidget);
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await tester.pump(const Duration(milliseconds: 300));
    expect(client.bodies['POST /sessions/c1/prompt'], {
      'text': '',
      'files': ['/state/agentchat/sessions/c1/attachments/0000-log.txt'],
    });
    expect(find.byKey(const ValueKey('chat-attachment-0')), findsNothing);

    // @ suggests files in the chat's folder; arrows and Enter pick one.
    await tester.enterText(
      find.byKey(const ValueKey('chat-input')),
      'see @cha',
    );
    await tester.pump(const Duration(milliseconds: 300));
    expect(client.queries['GET /sessions/c1/files'], {'q': 'cha'});
    expect(
      find.byKey(
        const ValueKey('mention-app/lib/features/chat/chat_thread.dart'),
      ),
      findsOneWidget,
    );
    await tester.sendKeyEvent(LogicalKeyboardKey.enter);
    await tester.pump(const Duration(milliseconds: 300));
    final input = tester.widget<TextField>(
      find.byKey(const ValueKey('chat-input')),
    );
    expect(
      input.controller!.text,
      'see @app/lib/features/chat/chat_thread.dart ',
    );
    expect(find.byKey(const ValueKey('chat-mentions')), findsNothing);
    // A folder stays open for its files; Escape closes the list.
    await tester.enterText(find.byKey(const ValueKey('chat-input')), '@ap');
    await tester.pump(const Duration(milliseconds: 300));
    await tester.tap(find.byKey(const ValueKey('mention-app/')));
    await tester.pump(const Duration(milliseconds: 300));
    expect(input.controller!.text, '@app/');
    expect(find.byKey(const ValueKey('chat-mentions')), findsOneWidget);
    await tester.sendKeyEvent(LogicalKeyboardKey.escape);
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.byKey(const ValueKey('chat-mentions')), findsNothing);
    // An email address is not a mention.
    await tester.enterText(
      find.byKey(const ValueKey('chat-input')),
      'mail a@b',
    );
    await tester.pump(const Duration(milliseconds: 300));
    expect(find.byKey(const ValueKey('chat-mentions')), findsNothing);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('new chat: two sign-ins make a work plan with an account', (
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
    await _chooseProject(tester);
    // Switch from auto-selected codex-gem to Claude first, then Codex's gem for a two-agent line.
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-gem')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-claude')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-gem')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('new-chat-mode')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('YOLO').last);
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('new-chat-prompt')),
      'Split the work',
    );
    await tester.ensureVisible(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    expect(client.creates, hasLength(1));
    final first = client.creates.first as Map;
    expect(first['mode'], 'bypassPermissions');
    expect(first.containsKey('loop'), isFalse);
    expect(first.containsKey('group'), isFalse);
    final targets = (first['plan'] as Map)['targets'] as List;
    expect(targets.map((t) => (t as Map)['account'] ?? ''), contains('gem'));
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('projects: borrow with a selected credential and return', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 720);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(
      MaterialApp(
        home: ProjectsScreen(
          client: client,
          peers: const [ChatHost('laptop', 'ProBook')],
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.text('This device'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('ProBook').last);
    await tester.pumpAndSettle();
    await tester.tap(find.text('sample'));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'service/dev.env');
    await tester.tap(find.text('Borrow'));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /projects/checkout'], {
      'peer': 'laptop',
      'relative': 'work/sample',
      'secret_files': ['service/dev.env'],
    });
    expect(find.textContaining('Borrowed from ProBook'), findsOneWidget);
    await tester.tap(find.text('Return'));
    await tester.pumpAndSettle();
    expect(find.textContaining('Returned to ProBook'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    client.close();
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
    await tester.pumpWidget(_agentsApp(client));
    await tester.pumpAndSettle();
    expect(find.text('Codex · gem'), findsOneWidget);
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('account-codex-gem')),
        matching: find.text('#1 here'),
      ),
      findsOneWidget,
    );
    expect(find.text('#2 → POCO'), findsOneWidget);
    // Compact card: the switches live in its Warm-up and alerts sheet.
    expect(find.byKey(const ValueKey('warmup-codex/gem')), findsNothing);
    await tester.ensureVisible(
      find.byKey(const ValueKey('account-options-codex/gem')),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('account-options-codex/gem')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('warmup-codex/gem')));
    await tester.pumpAndSettle();
    await tester.tapAt(const Offset(5, 5));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /settings'], {
      'logins': [
        {
          'provider': 'claude',
          'name': 'ch',
          'command': ['ch', 'run', '--'],
          'detected': true,
        },
      ],
      'accounts': {
        'codex/gem': {'warmup': false},
      },
    });
    await tester.tap(find.byKey(const ValueKey('agents-overflow')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agent-settings')));
    await tester.pumpAndSettle();
    expect(find.text('Agent settings'), findsOneWidget);
    await tester.scrollUntilVisible(
      find.byKey(const ValueKey('warmups-all')),
      200,
      scrollable: find.byType(Scrollable).last,
    );
    await tester.ensureVisible(find.byKey(const ValueKey('warmups-all')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('warmups-all')));
    await tester.pumpAndSettle();
    expect((client.bodies['POST /settings'] as Map)['warmups'], false);
    await tester.scrollUntilVisible(
      find.byKey(const ValueKey('check-codex')),
      200,
      scrollable: find.byType(Scrollable).last,
    );
    expect(find.textContaining('Failed'), findsOneWidget);
    expect(find.textContaining('remoteControl/status/changed'), findsOneWidget);
    // Repeated failures: the threshold, the note to the agent and each model's record.
    await tester.scrollUntilVisible(
      find.byKey(const ValueKey('stuck-codex-gpt-6.2-sol-high')),
      200,
      scrollable: find.byType(Scrollable).last,
    );
    expect(
      find.text('2 stuck in 3019 tool calls · 306 failed'),
      findsOneWidget,
    );
    expect(find.byKey(const ValueKey('stuck-claude-opus-null')), findsNothing);
    expect(find.text('3 times'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('stuck-note')));
    await tester.pumpAndSettle();
    expect((client.bodies['POST /settings'] as Map)['stuck_note'], true);
    expect(tester.takeException(), isNull);
    await tester.scrollUntilVisible(
      find.byKey(const ValueKey('advanced-logins')),
      -200,
      scrollable: find.byType(Scrollable).last,
    );
    await tester.ensureVisible(find.byKey(const ValueKey('advanced-logins')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('advanced-logins')));
    await tester.pumpAndSettle();
    expect(find.text('runs ch run -- · found on this device'), findsOneWidget);
    await tester.ensureVisible(find.text('Check now'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Check now'));
    await tester.pump();
    expect(client.bodies['POST /smoke'], {'provider': 'codex'});
    await tester.pump(const Duration(seconds: 6));
    await tester.scrollUntilVisible(
      find.text('Unattended'),
      -300,
      scrollable: find.byType(Scrollable).last,
    );
    await tester.tap(find.text('Unattended'));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /mode'], {'mode': 'unattended'});
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('accounts: delete a profile everywhere after confirming', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 1400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.pumpWidget(_agentsApp(client));
    await tester.pumpAndSettle();
    final options = find.byKey(const ValueKey('account-options-codex/gem'));
    await tester.ensureVisible(options);
    await tester.pumpAndSettle();
    await tester.tap(options);
    await tester.pumpAndSettle();
    final delete = find.byKey(const ValueKey('profile-delete-codex/gem'));
    await tester.ensureVisible(delete);
    await tester.pumpAndSettle();
    await tester.tap(delete);
    await tester.pumpAndSettle();
    // The confirmation says exactly what goes, and nothing is sent before it.
    expect(find.textContaining('every other device'), findsOneWidget);
    expect(client.bodies.containsKey('POST /profiles/delete'), isFalse);
    await tester.tap(find.byKey(const ValueKey('profile-delete-confirm')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /profiles/delete'], {
      'provider': 'codex',
      'account': 'gem',
    });
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('accounts: sign an Antigravity account in and out', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(420, 1400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.pumpWidget(_agentsApp(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agents-add-profile')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agy-login')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('agy-login-name')),
      'second',
    );
    await tester.tap(find.byKey(const ValueKey('agy-login-next')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /accounts/agy-login'], {
      'provider': 'agy',
      'account': 'second',
    });
    expect(
      find.text('https://accounts.google.com/o/oauth2/auth?x=1'),
      findsOneWidget,
    );
    await tester.enterText(
      find.byKey(const ValueKey('agy-login-code')),
      ' 4/abc ',
    );
    await tester.tap(find.byKey(const ValueKey('agy-login-next')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /accounts/agy-login/L1'], {'code': '4/abc'});
    expect(find.text('Antigravity · second signed in'), findsOneWidget);

    final menu = find.byKey(const ValueKey('seat-agy-work'));
    await tester.ensureVisible(menu);
    await tester.pumpAndSettle();
    await tester.tap(menu);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('seat-action-delete')));
    await tester.pumpAndSettle();
    expect(client.bodies.containsKey('POST /seats/delete'), isFalse);
    await tester.tap(find.byKey(const ValueKey('seat-delete-confirm')));
    await tester.pumpAndSettle();
    expect((client.bodies['POST /seats/delete'] as Map)['name'], 'work');
    expect((client.bodies['POST /seats/delete'] as Map)['provider'], 'agy');
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('accounts: a Qwen Code profile signs in on its page', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 1400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient()..qwen = true;
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.pumpWidget(_agentsApp(client));
    await tester.pumpAndSettle();
    final add = find.byKey(const ValueKey('agents-add-profile'));
    await tester.ensureVisible(add);
    await tester.pumpAndSettle();
    await tester.tap(add);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('signin-qwen')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('agy-login-name')),
      'home',
    );
    await tester.tap(find.byKey(const ValueKey('agy-login-next')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /accounts/agy-login'], {
      'provider': 'qwen',
      'account': 'home',
    });
    expect(find.text('QWEN-1'), findsOneWidget);
    expect(find.textContaining('Allow the sign-in there'), findsOneWidget);
    expect(find.byKey(const ValueKey('agy-login-code')), findsNothing);
    await tester.tap(find.text('I have signed in'));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /accounts/agy-login/L3'], {'code': ''});
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'accounts: Codex sign-in, terminal, no lend switch and borrowing',
    (tester) async {
      tester.view.physicalSize = const Size(420, 1400);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient();
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await tester.pumpWidget(_agentsApp(client));
      await tester.pumpAndSettle();
      Future<void> show(Finder f) async {
        await tester.scrollUntilVisible(
          f,
          200,
          scrollable: find.byType(Scrollable).last,
        );
        await tester.ensureVisible(f);
        await tester.pumpAndSettle();
      }

      // Codex: the page and a one-time code; nothing to paste back.
      await tester.tap(find.byKey(const ValueKey('agents-add-profile')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('signin-codex')));
      await tester.pumpAndSettle();
      expect(
        find.descendant(
          of: find.byType(AlertDialog),
          matching: find.text('Sign in to Codex'),
        ),
        findsOneWidget,
      );
      await tester.enterText(
        find.byKey(const ValueKey('agy-login-name')),
        'w2',
      );
      await tester.tap(find.byKey(const ValueKey('agy-login-next')));
      await tester.pumpAndSettle();
      expect(client.bodies['POST /accounts/agy-login'], {
        'provider': 'codex',
        'account': 'w2',
      });
      expect(find.text('ABCD-12345'), findsOneWidget);
      expect(find.byKey(const ValueKey('agy-login-code')), findsNothing);
      await tester.tap(find.text('I have signed in'));
      await tester.pumpAndSettle();
      expect(client.bodies['POST /accounts/agy-login/L2'], {'code': ''});
      expect(find.text('Codex · w2 signed in'), findsOneWidget);

      // Seats move by ownership: no lend switch and no borrow action.
      final menu = find.byKey(const ValueKey('seat-codex-gem'));
      await tester.ensureVisible(menu);
      await tester.pumpAndSettle();
      await tester.tap(menu);
      await tester.pumpAndSettle();
      expect(
        find.text('Use in new terminals'),
        findsNothing,
      ); // already the terminal's
      expect(find.text('Lend to my devices'), findsNothing);
      expect(find.text('Stop lending'), findsNothing);
      expect(find.byKey(const ValueKey('seat-action-lend')), findsNothing);
      expect(
        find.byKey(const ValueKey('seat-action-borrow-here')),
        findsNothing,
      );
      await tester.tapAt(const Offset(10, 10)); // close the sheet
      await tester.pumpAndSettle();

      // Every device owns seats: there is no borrowing a sign-in from another device.
      await tester.tap(find.byKey(const ValueKey('agents-overflow')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('borrow-signin')), findsNothing);
      await tester.tapAt(const Offset(10, 10));
      await tester.pumpAndSettle();

      // The command and folder logins sit under Advanced, in Agent settings.
      await tester.tap(find.byKey(const ValueKey('agents-overflow')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agent-settings')));
      await tester.pumpAndSettle();
      await show(find.byKey(const ValueKey('advanced-logins')));
      expect(find.byKey(const ValueKey('add-login')), findsNothing);
      await tester.tap(find.byKey(const ValueKey('advanced-logins')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('add-login')), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    },
  );

  for (final width in [360.0, 1400.0]) {
    testWidgets('Projects hosts Quick Chat at width $width', (tester) async {
      tester.view.physicalSize = Size(width, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()..quickChat = true;
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      expect(find.text('Quick question'), findsOneWidget);
      expect(find.text('Fruit chat'), findsWidgets);
      expect(find.byTooltip('Manage Quick Chat'), findsNothing);
      await tester.tap(find.byTooltip('New quick chat'));
      await tester.pumpAndSettle();
      expect(
        tester.widget<NewChatSheet>(find.byType(NewChatSheet)).quick,
        isTrue,
      );
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-gem-badge')),
        findsOneWidget,
      );
      if (width > 700) {
        expect(find.byType(BottomSheet), findsNothing);
        expect(find.byKey(const ValueKey('sidebar-limits')), findsOneWidget);
      }
      final start = find.byKey(const ValueKey('new-chat-start'));
      await tester.ensureVisible(start);
      await tester.tap(start);
      await tester.pumpAndSettle();
      expect((client.creates.single as Map)['quick'], isTrue);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox());
      await tester.pumpWidget(_agentsApp(client));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('quick-chats-card')), findsNothing);
      expect(find.text('Quick question'), findsNothing);
      expect(find.byKey(const ValueKey('agents-hub')), findsOneWidget);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox());
    });
  }

  testWidgets('Projects always offers a first quick chat', (tester) async {
    await tester.pumpWidget(_app(_FakeClient()));
    await tester.pumpAndSettle();
    expect(find.byTooltip('New quick chat'), findsOneWidget);
    await _openFolder(tester, 'null|__quick__');
    expect(find.byTooltip('New quick chat'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'Projects shows one Quick Chat card combining local and paired-device quick chats',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _PeerQuickClient();
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: AgentChatsTab(
              core: _FakeCore({'laptop': 'on'}),
              peers: const [
                {'id': 'laptop', 'name': 'ProBook', 'status': 'paired'},
              ],
              client: client,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
      // Only one Quick Chat tile on top, not one per paired device.
      expect(find.text('Quick Chat'), findsOneWidget);
      expect(find.byTooltip('New quick chat'), findsOneWidget);
      await _openFolder(tester, 'null|__quick__');
      expect(find.text('Quick question'), findsOneWidget);
      expect(find.text('Laptop quick'), findsOneWidget);
      expect(find.textContaining('ProBook'), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets('CLI tips, offers, warnings and alerts show in the chat thread', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient()
      ..status = 'idle'
      ..items = [
        {'id': 'u1', 'kind': 'user', 'text': 'Check status'},
        {
          'id': 'tip1',
          'kind': 'notice',
          'notice_kind': 'tip',
          'text': 'Use /review before committing.',
        },
        {
          'id': 'offer1',
          'kind': 'notice',
          'notice_kind': 'offer',
          'text': 'Extra usage available. [View details](https://example.com/plans)',
        },
        {
          'id': 'warn1',
          'kind': 'notice',
          'notice_kind': 'warning',
          'text': 'Approaching model usage limit.',
        },
        {
          'id': 'alert1',
          'kind': 'notice',
          'notice_kind': 'alert',
          'text': 'Service maintenance at 02:00 UTC.',
        },
        {'id': 'a1', 'kind': 'text', 'text': 'All good.'},
      ];
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await _openFolder(tester, 'null|/home/u/proj');
    await tester.tap(find.text('Fruit chat').first);
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
    for (final id in ['tip1', 'offer1', 'warn1', 'alert1']) {
      expect(find.byKey(ValueKey('cli-notice-$id')), findsOneWidget);
    }
    expect(find.text('Tip'), findsOneWidget);
    expect(find.text('Offer'), findsOneWidget);
    expect(find.text('Warning'), findsOneWidget);
    expect(find.text('Alert'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('New chat can unlock credentials on its selected remote host', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient()..remoteVault = true;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: NewChatSheet(
            client: client,
            host: const ChatHost(null, 'This device'),
            hosts: const [
              ChatHost(null, 'This device'),
              ChatHost('phone', 'Laptop'),
            ],
            quick: true,
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('new-chat-device')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Laptop').last);
    await tester.pumpAndSettle();
    final unlock = find.byKey(const ValueKey('new-chat-unlock'));
    await tester.ensureVisible(unlock);
    await tester.tap(unlock);
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const ValueKey('hub-pin')), '246810');
    await tester.tap(find.byKey(const ValueKey('hub-pin-go')));
    await tester.pumpAndSettle();
    expect(find.text('Credentials unlocked for this chat'), findsOneWidget);
    expect(client.calls, contains('POST phone/hub/store/unlock'));
  });

  testWidgets('agents: seats of one account, add a seat and move one', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.pumpWidget(_agentsApp(client));
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull); // nothing overflows at 360 dp
    // Both seats of gem sit on one card; the lent one says where it is.
    expect(find.byKey(const ValueKey('account-codex-gem')), findsOneWidget);
    expect(find.text('Codex · gem-2'), findsNothing);
    expect(find.text('#2 → POCO'), findsOneWidget);

    // Other devices filter keeps only accounts with a seat away.
    expect(find.byKey(const ValueKey('agents-filter-lent')), findsNothing);
    expect(find.byKey(const ValueKey('agents-filter-borrowed')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('agents-filter-other')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('account-agy-work')), findsNothing);
    expect(find.byKey(const ValueKey('account-codex-gem')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('agents-filter-all')));
    await tester.pumpAndSettle();

    // A profile the owner said gets no more seats offers no + Seat.
    expect(find.byKey(const ValueKey('add-seat-agy-work')), findsNothing);
    // + Seat signs in the same account again without asking for a name.
    final add = find.byKey(const ValueKey('add-seat-codex-gem'));
    await tester.ensureVisible(add);
    await tester.pumpAndSettle();
    await tester.tap(add);
    await tester.pumpAndSettle();
    expect(find.text('New seat: Codex · gem'), findsOneWidget);
    expect(find.byKey(const ValueKey('agy-login-name')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('agy-login-next')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /accounts/agy-login'], {
      'provider': 'codex',
      'account': '',
      'seat_of': 'gem',
    });
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();

    // Move seat 1 to the phone.
    final chip = find.byKey(const ValueKey('seat-codex-gem'));
    await tester.ensureVisible(chip);
    await tester.pumpAndSettle();
    await tester.tap(chip);
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('seat-action-cancel-move')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('seat-action-move')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('seat-device-phone')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /seats/move'], {
      'provider': 'codex',
      'name': 'gem',
      'to': 'phone',
    });
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('new chat: a work plan with metered agents and a fallback', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(420, 1600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agent-new-chat')));
    await tester.pumpAndSettle();
    await _chooseProject(tester);
    Finder tile(String k) => find.byKey(ValueKey('new-chat-agent-$k'));
    // Active profile codex-gem starts picked; clear it and add agents in a custom line.
    await tester.tap(tile('codex-gem'));
    await tester.pump();
    expect(
      find.byKey(const ValueKey('new-chat-agent-claude-badge')),
      findsNothing,
    );
    await tester.tap(tile('claude'));
    await tester.pump();
    expect(
      find.byKey(const ValueKey('new-chat-agent-claude-badge')),
      findsOneWidget,
    );
    await tester.tap(tile('codex-gem'));
    await tester.pump();
    await tester.tap(tile('codex'));
    await tester.pumpAndSettle();
    expect(
      (tester.widget(find.byKey(const ValueKey('agent-order'))) as Text).data,
      'In line: 1. Claude Code → 2. Codex · gem → 3. Codex',
    );
    // Touch: long press for the menu; make gem first in line.
    await tester.longPress(tile('codex-gem'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agent-menu-first')));
    await tester.pumpAndSettle();
    // Tap again takes an agent out.
    await tester.tap(tile('codex'));
    await tester.pumpAndSettle();
    // Mouse: right click Claude and make it the fallback.
    await tester.tap(
      tile('claude'),
      buttons: kSecondaryMouseButton,
      kind: PointerDeviceKind.mouse,
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('agent-menu-fallback')));
    await tester.pumpAndSettle();
    expect(
      find.text('In line: 1. Codex · gem · fallback: Claude Code'),
      findsOneWidget,
    );
    expect(find.text('fallback'), findsOneWidget);
    // The tile shows its limits.
    expect(
      find.descendant(of: tile('codex-gem'), matching: find.text('60%')),
      findsOneWidget,
    );
    await _chooseModel(tester, 'claude', 'Sonnet');
    await _chooseModel(tester, 'codex-gem', 'GPT-6');
    await tester.ensureVisible(find.byKey(const ValueKey('new-chat-start')));
    await tester.tap(find.byKey(const ValueKey('new-chat-start')));
    await tester.pumpAndSettle();
    final body = client.creates.single as Map;
    expect(body.containsKey('provider'), false);
    expect(body['plan'], {
      'targets': [
        {
          'provider': 'codex',
          'account': 'gem',
          'model': 'gpt-6',
          'effort': 'high',
        },
      ],
      'fallback': {'provider': 'claude', 'model': 'sonnet', 'effort': 'high'},
    });
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('a tapped chat notification opens that chat', (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient();
    // Tapped before the tab was built (the app was in the background).
    chatOpenRequests.value = const ChatOpenRequest(null, 'c1');
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    expect(chatOpenRequests.value, isNull);
    expect(find.text('Pick a fruit'), findsOneWidget);

    // Tapped while the tab shows: a chat on a device that is no longer paired.
    chatOpenRequests.value = const ChatOpenRequest('gone', 'x9');
    await tester.pumpAndSettle();
    expect(
      find.text('That device is no longer paired with this one.'),
      findsOneWidget,
    );
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('requests say whether the owner is here', (tester) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    addTearDown(() => ChatPresence.debugActive = null);
    final client = _FakeClient();
    ChatPresence.debugActive = true;
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    expect(client.queries['GET '], {'active': '1'});
    await _openChatRow(tester, 'c1');
    expect(client.queries['GET /sessions/c1/events']?['active'], '1');

    ChatPresence.debugActive = false;
    await tester.pump(const Duration(seconds: 5));
    expect(client.queries['GET '], {'active': '0'});
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'no device chips: one list of this device and the followed devices, with their device',
    (tester) async {
      tester.view.physicalSize = const Size(500, 1600);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient();
      await tester.pumpWidget(_app(client, core: _FakeCore()));
      await tester.pumpAndSettle();
      // No device is picked: no "All devices" and no chip for This device or POCO.
      expect(find.text('All devices'), findsNothing);
      expect(find.widgetWithText(ChoiceChip, 'This device'), findsNothing);
      expect(find.widgetWithText(ChoiceChip, 'POCO'), findsNothing);
      // Not following POCO: its chats are not listed.
      expect(find.text('Phone chat'), findsNothing);
      expect(find.byKey(const ValueKey('chat-notify-phone')), findsNothing);
      expect(find.text('Needs you · 1'), findsOneWidget);
      // This device's usage limits show, never another device's.
      expect(find.byKey(const ValueKey('quota-codex-gem')), findsOneWidget);
      await tester.pumpWidget(const SizedBox());

      // Following POCO: its folder tile joins the list, labeled with POCO.
      await tester.pumpWidget(
        _app(_FakeClient(), core: _FakeCore({'phone': 'on'})),
      );
      await tester.pumpAndSettle();
      expect(find.text('Phone chat'), findsOneWidget);
      expect(
        find.byKey(const ValueKey('project-phone|/data/home/app')),
        findsOneWidget,
      );
      await _openFolder(tester, 'phone|/data/home/app');
      expect(find.text('app · POCO'), findsOneWidget);
      expect(find.byKey(const ValueKey('chat-device-p1')), findsNothing);
      await tester.tap(find.byKey(const ValueKey('folder-back')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('chats-need-you')));
      await tester.pumpAndSettle();
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('attention-chat-null|c1')),
          matching: find.textContaining('This device'),
        ),
        findsOneWidget,
      );
      await tester.pumpWidget(const SizedBox());

      // Paused: its chats stay listed and a line offers to resume alerts, with no chip to pick.
      await tester.pumpWidget(
        _app(_FakeClient(), core: _FakeCore({'phone': 'paused'})),
      );
      await tester.pumpAndSettle();
      expect(find.text('Phone chat'), findsOneWidget);
      expect(find.text('Alerts from POCO are paused here'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('chat-notify-skip-phone')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('chat-notify-phone')), findsNothing);
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'chats started on an unfollowed device are listed, and only those',
    (tester) async {
      tester.view.physicalSize = const Size(500, 1600);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      await tester.pumpWidget(
        _app(_FakeClient(), core: _FakeCore(const {}, const ['phone'])),
      );
      await tester.pumpAndSettle();
      expect(find.text('Started from here'), findsOneWidget);
      expect(find.text('Phone chat'), findsNothing);
      await _openFolder(tester, 'phone|/data/home/app');
      expect(find.text('app · POCO'), findsOneWidget);
      expect(find.byKey(const ValueKey('chat-device-p2')), findsNothing);
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets('limits update when their device reads them again', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(500, 1600);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _FakeClient()..quotaWaits = [];
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    String gem() => tester
        .widget<Tooltip>(
          find.ancestor(
            of: find.byKey(const ValueKey('quota-codex-gem')),
            matching: find.byType(Tooltip),
          ),
        )
        .message!;
    expect(gem(), contains('5h: 60% left'));
    // The tab waits on the device for its next readout instead of asking it to read.
    expect(client.quotaWaits, hasLength(1));
    expect(client.quotaWaits!.single.since, '1');
    expect(client.queries['GET /quota']?['refresh'], isNull);
    client.quotaWaits!.single.reply.complete({
      'seq': 2,
      'quotas': [
        {
          'provider': 'codex',
          'account': 'gem',
          'name': 'Codex · gem',
          'updated': 1700000120,
          'limits': [
            {'window': '5h', 'used_percent': 55},
          ],
        },
      ],
    });
    await tester.pumpAndSettle();
    expect(gem(), contains('5h: 45% left'));
    // And waits again, for the readout after that.
    expect(client.quotaWaits, hasLength(2));
    expect(client.quotaWaits!.last.since, '2');
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('copy a prompt, a reply or the whole conversation', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    String? copied;
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async {
        if (call.method == 'Clipboard.setData') {
          copied = (call.arguments as Map)['text'] as String?;
        }
        return null;
      },
    );
    final client = _FakeClient();
    // The agent answered in two pieces: they read as one reply.
    client.items.insert(1, {'id': 'text-0', 'kind': 'text', 'text': 'First,'});
    await tester.pumpWidget(_app(client));
    await tester.pumpAndSettle();
    await _openChatRow(tester, 'c1');
    expect(find.byKey(const ValueKey('reply-text-0')), findsOneWidget);
    expect(find.byKey(const ValueKey('reply-text-1')), findsNothing);
    // Touch screen (no mouse): no buttons under messages; a long press copies a prompt.
    expect(find.byKey(const ValueKey('copy-button')), findsNothing);
    await tester.longPress(find.byKey(const ValueKey('user-u1')));
    await tester.pump();
    expect(copied, 'Pick a fruit');
    await tester.pump(const Duration(seconds: 2));
    // One copy button ends the agent's turn and copies the whole reply.
    expect(find.byTooltip('Copy reply'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('turn-copy-t-1')));
    await tester.pump();
    expect(copied, 'First,\n\nHere is **my** plan.');
    await tester.pump(const Duration(seconds: 2));

    // Read aloud this reply alone, as prose; the same button stops it.
    final spoken = <String>[];
    var talking = false;
    ReadAloud.instance.debugSpeak = (text, flush) {
      spoken.add(text);
      talking = true;
    };
    ReadAloud.instance.debugBusy = () => talking;
    addTearDown(() {
      ReadAloud.instance.debugSpeak = null;
      ReadAloud.instance.debugBusy = null;
    });
    await tester.tap(find.byKey(const ValueKey('turn-speak-t-1')));
    await tester.pump();
    expect(spoken.single, isNot(contains('**')));
    expect(spoken.single, contains('my plan'));
    expect(find.byTooltip('Stop reading'), findsOneWidget);
    talking = false;
    await tester.pump(const Duration(seconds: 2));
    expect(find.byTooltip('Read aloud'), findsOneWidget);

    // Select text opens the whole reply as plain, selectable text with Copy all.
    await tester.tap(find.byKey(const ValueKey('turn-select-t-1')));
    await tester.pumpAndSettle();
    final body = tester.widget<SelectableText>(
      find.byKey(const ValueKey('select-text-body')),
    );
    expect(body.data, 'First,\n\nHere is **my** plan.');
    await tester.tap(find.byKey(const ValueKey('select-text-copy')));
    await tester.pump();
    expect(copied, 'First,\n\nHere is **my** plan.');
    await tester.pump(const Duration(seconds: 2));
    await tester.pageBack();
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('More'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Copy conversation'));
    await tester.pumpAndSettle();
    expect(
      copied,
      '**You:** Pick a fruit\n\n**Claude Code:** First,\n\nHere is **my** plan.',
    );
    await tester.pumpWidget(const SizedBox());
  });

  test('limit labels say the window and the model group', () {
    expect(agentsWindowLabel('5h'), '5h');
    expect(agentsWindowLabel('week'), 'wk');
    expect(agentsWindowLabel('week · Gemini'), 'wk Gem');
    expect(agentsWindowLabel('5h · other models'), '5h other');
    expect(agentsWindowLabel('month'), 'mo');
  });

  testWidgets(
    'composer holds usage gauge with context tooltip, consecutive commands share one Run a command header, and quota error offers profile continue',
    (tester) async {
      tester.view.physicalSize = const Size(1400, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient();
      client.status = 'error';
      client.extra = {
        'usage': {
          'context_used': 120000,
          'context_size': 400000,
          'input_tokens': 120000,
          'output_tokens': 4500,
        },
        'limits': [
          {'window': '5h', 'used_percent': 25},
          {'window': 'week', 'used_percent': 40},
        ],
      };
      client.items = [
        {'id': 'u1', 'kind': 'user', 'text': 'Check the repo'},
        {
          'id': 't1',
          'kind': 'tool',
          'tool': {
            'kind': 'exec',
            'title': 'Run a command',
            'input': 'git status -s',
            'status': 'done',
          },
        },
        {
          'id': 't2',
          'kind': 'tool',
          'tool': {
            'kind': 'exec',
            'title': 'Run a command',
            'input': 'go test ./...',
            'status': 'done',
          },
        },
        {
          'id': 't3',
          'kind': 'tool',
          'tool': {
            'kind': 'exec',
            'title': 'Run a command',
            'input': 'flutter test',
            'status': 'done',
          },
        },
        {
          'id': 'e1',
          'kind': 'error',
          'text': 'You’ve hit your usage limit. Try again later.',
        },
      ];
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      await _openChatRow(tester, 'c1');

      // Composer carries the usage pill (not duplicated under Limits on the left).
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('chat-box')),
          matching: find.byKey(const ValueKey('chat-usage')),
        ),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('usage-panel-c1')), findsNothing);
      final tipWidget = tester.widget<Tooltip>(
        find
            .ancestor(
              of: find.byKey(const ValueKey('chat-usage')),
              matching: find.byType(Tooltip),
            )
            .first,
      );
      expect(tipWidget.message, contains('Context: 30% used'));
      expect(tipWidget.message, contains('Tokens:'));

      // Three consecutive "Run a command" steps show ONE heading and wrap all commands below it.
      expect(find.text('Run a command'), findsOneWidget);
      expect(find.text('git status -s'), findsOneWidget);
      expect(find.text('go test ./...'), findsOneWidget);
      expect(find.text('flutter test'), findsOneWidget);

      // Quota error offers direct switching to another profile.
      expect(find.byKey(const ValueKey('chat-error-switch')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('chat-error-switch')));
      await tester.pumpAndSettle();
      expect(find.text('Continue'), findsAtLeastNWidgets(1));
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'narrow phone groups chats by directory, filters default workspaces, aligns composer limits right, and previews collapsed thoughts',
    (tester) async {
      tester.view.physicalSize = const Size(360, 780);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient();
      client.status = 'idle';
      client.extra = {
        'usage': {'context_used': 120000, 'context_size': 400000},
        'limits': [
          {'window': '5h', 'used_percent': 25},
          {'window': 'week', 'used_percent': 40},
        ],
      };
      client.items = [
        {'id': 'u1', 'kind': 'user', 'text': 'Inspect the mirror'},
        {
          'id': 'th1',
          'kind': 'thought',
          'text': 'Checking Termux apt mirror configuration for 404 responses.',
        },
      ];
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();

      // The strip shows the owner's workspaces.
      for (final w in const ['Personal', 'Teresol', 'Gymfi', 'Faisal']) {
        expect(find.byKey(ValueKey('workspace-chip-$w')), findsOneWidget);
      }
      // Directory grouping header appears on narrow phone too.
      expect(
        find.byKey(const ValueKey('project-null|/home/u/proj')),
        findsOneWidget,
      );

      // Filtering to Gymfi hides the Personal folder tile; tapping All brings it back.
      await tester.ensureVisible(
        find.byKey(const ValueKey('workspace-chip-Gymfi')),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('workspace-chip-Gymfi')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('project-null|/home/u/proj')),
        findsNothing,
      );
      await tester.ensureVisible(
        find.byKey(const ValueKey('workspace-chip-all')),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('workspace-chip-all')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('project-null|/home/u/proj')),
        findsOneWidget,
      );

      // Drill into the folder tile and open the chat: collapsed thought shows its preview line, and composer limits align right.
      await _openChatRow(tester, 'c1');
      expect(
        find.text(
          'Checking Termux apt mirror configuration for 404 responses.',
        ),
        findsOneWidget,
      );
      final boxRight = tester
          .getTopRight(find.byKey(const ValueKey('chat-box')))
          .dx;
      final usageBox = tester.getRect(
        find
            .ancestor(
              of: find.byKey(const ValueKey('chat-usage')),
              matching: find.byType(SingleChildScrollView),
            )
            .first,
      );
      final modelRight = tester
          .getTopRight(find.byKey(const ValueKey('pill-model')))
          .dx;
      expect(usageBox.left, greaterThanOrEqualTo(modelRight));
      expect((boxRight - usageBox.right).abs(), lessThan(20));
      await tester.pumpWidget(const SizedBox());
    },
  );
}

void _signinsSheetMain() {
  testWidgets(
    'sign-ins sheet fits at 360 dp and says unticking moves the chat',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      Map<String, dynamic>? result;
      final now = DateTime.now();
      int at(Duration d) => now.add(d).millisecondsSinceEpoch ~/ 1000;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Builder(
              builder: (context) => TextButton(
                onPressed: () async {
                  result = await showModalBottomSheet<Map<String, dynamic>>(
                    context: context,
                    isScrollControlled: true,
                    builder: (_) => SigninsSheet(
                      info: const {
                        'provider': 'claude',
                        'account': 'hsaan',
                        'status': 'working',
                      },
                      targets: const [
                        {
                          'provider': 'claude',
                          'account': 'hsaan',
                          'name': 'Claude Code · hsaan',
                        },
                        {
                          'provider': 'agy',
                          'account': 'gymfi',
                          'name': 'Antigravity · gymfi',
                        },
                        {
                          'provider': 'agy',
                          'account': 'gemsharing',
                          'name': 'Antigravity · gemsharing',
                          'borrowed_from': 'POCO',
                          'hold_state': 'borrowed',
                        },
                      ],
                      quotas: [
                        {
                          'provider': 'claude',
                          'account': 'hsaan',
                          'plan': 'pro',
                          'limits': [
                            {
                              'window': '5h',
                              'used_percent': 25,
                              'resets_at': at(const Duration(hours: 2)),
                            },
                            {'window': 'week', 'used_percent': 10},
                          ],
                        },
                        const {
                          'provider': 'agy',
                          'account': 'gymfi',
                          'limits': [
                            {'window': '5h · Gemini', 'used_percent': 5},
                          ],
                        },
                        const {
                          'provider': 'agy',
                          'account': 'gemsharing',
                          'borrowed_from': 'POCO',
                          'hold_state': 'borrowed',
                          'limits': [
                            {'window': '5h · Gemini', 'used_percent': 40},
                          ],
                        },
                      ],
                    ),
                  );
                },
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );
      await tester.tap(find.text('open'));
      await tester.pumpAndSettle();
      expect(
        find.textContaining(
          'unticking the one running now moves the chat on Save',
        ),
        findsOneWidget,
      );
      // Uses the shared ProfileLimitTile and ProfileGroupStrip widgets with live limits.
      expect(find.byType(ProfileLimitTile), findsNWidgets(3));
      expect(find.text('75%'), findsOneWidget);
      expect(find.text('95%'), findsOneWidget);
      expect(find.text('60%'), findsOneWidget);
      expect(find.text('Paid Profiles · 1'), findsOneWidget);
      expect(find.text('Free Profiles · 2'), findsOneWidget);
      expect(find.text('Borrowed Profiles · 1'), findsNothing);
      // Filtering by Paid Profiles shows only the paid profile, then All restores all.
      final paidChip = find.byKey(
        const ValueKey('signins-profile-group-Paid Profiles'),
      );
      await tester.ensureVisible(paidChip);
      await tester.pumpAndSettle();
      await tester.tap(paidChip);
      await tester.pumpAndSettle();
      expect(find.byType(ProfileLimitTile), findsOneWidget);
      final allChip = find.byKey(const ValueKey('signins-profile-group-all'));
      await tester.ensureVisible(allChip);
      await tester.pumpAndSettle();
      await tester.tap(allChip);
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('signin-claude/hsaan')));
      await tester.tap(find.byKey(const ValueKey('signin-agy/gymfi')));
      await tester.tap(find.byKey(const ValueKey('signin-agy/gemsharing')));
      await tester.pump();
      final saveBtn = find.byKey(const ValueKey('signins-save'));
      await tester.scrollUntilVisible(
        saveBtn,
        200,
        scrollable: find.byType(Scrollable).first,
      );
      await tester.ensureVisible(saveBtn);
      await tester.pumpAndSettle();
      await tester.tap(saveBtn);
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
      final targets = (result!['plan'] as Map)['targets'] as List;
      expect(targets.map((t) => '${t['provider']}/${t['account']}'), [
        'agy/gymfi',
        'agy/gemsharing',
      ]);
    },
  );

  testWidgets(
    'wide sidebar always shows open chat profile limits and New chat uses shared ProfileLimitTile with groups',
    (tester) async {
      tester.view.physicalSize = const Size(1400, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient()..keysTest = true;
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();
      // Overview shows New chat using shared ProfileLimitTile + ProfileGroupStrip.
      expect(
        find.byKey(const ValueKey('new-chat-profile-groups')),
        findsOneWidget,
      );
      expect(find.byType(ProfileLimitTile), findsWidgets);
      // Open a chat: sidebar limits panel MUST keep hideHighlightedLimits false and show all limits.
      await _openChatRow(tester, 'c1');
      final panel = tester.widget<AccountLimitsPanel>(
        find.byType(AccountLimitsPanel),
      );
      expect(panel.hideHighlightedLimits, isFalse);
      expect(
        find.descendant(
          of: find.byType(AccountLimitsPanel),
          matching: find.byKey(const ValueKey('sidebar-limit-codex-')),
        ),
        findsOneWidget,
      );
      expect(
        find.descendant(
          of: find.byType(AccountLimitsPanel),
          matching: find.byKey(const ValueKey('sidebar-limit-codex-gem')),
        ),
        findsOneWidget,
      );
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'SigninsSheet reuses TargetModelChips to pick model and effort for plan targets and Switch',
    (tester) async {
      tester.view.physicalSize = const Size(360, 780);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);

      Map<String, dynamic>? result;
      final knownModels = {
        'claude': {
          'model': 'sonnet',
          'models': [
            {
              'id': 'sonnet',
              'name': 'Sonnet',
              'efforts': ['low', 'medium', 'high'],
            },
            {
              'id': 'opus',
              'name': 'Opus',
              'efforts': ['medium', 'high'],
            },
          ],
        },
        'codex': {
          'model': 'gpt-6',
          'models': [
            {
              'id': 'gpt-6',
              'name': 'GPT-6',
              'efforts': ['low', 'medium', 'high'],
            },
          ],
        },
      };

      Future<void> openSheet() async {
        result = null;
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: Builder(
                builder: (context) => TextButton(
                  onPressed: () async {
                    result = await showModalBottomSheet<Map<String, dynamic>>(
                      context: context,
                      isScrollControlled: true,
                      showDragHandle: true,
                      builder: (_) => SigninsSheet(
                        info: const {
                          'provider': 'claude',
                          'account': 'hsaan',
                          'model': 'sonnet',
                          'effort': 'medium',
                        },
                        knownModels: knownModels,
                        targets: const [
                          {
                            'provider': 'claude',
                            'account': 'hsaan',
                            'name': 'Claude Code · hsaan',
                            'group': 'Paid Profiles',
                          },
                          {
                            'provider': 'codex',
                            'account': 'osama',
                            'name': 'Codex · osama',
                            'group': 'Paid Profiles',
                          },
                        ],
                      ),
                    );
                  },
                  child: const Text('open'),
                ),
              ),
            ),
          ),
        );
        await tester.tap(find.text('open'));
        await tester.pumpAndSettle();
      }

      // 1. Pick model & effort for a ticked sign-in via the shared TargetModelChips and Save.
      await openSheet();
      await tester.tap(find.byKey(const ValueKey('signin-codex/osama')));
      await tester.pumpAndSettle();

      final codexChip = find.byKey(const ValueKey('signin-model-codex-osama'));
      await tester.ensureVisible(codexChip);
      await tester.pumpAndSettle();
      await tester.tap(codexChip);
      await tester.pumpAndSettle();
      await tester.tap(find.text('GPT-6'));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('effort-high')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('model-use')));
      await tester.pumpAndSettle();

      expect(
        find.descendant(of: codexChip, matching: find.text('2 · GPT-6 · high')),
        findsOneWidget,
      );
      final saveBtn = find.byKey(const ValueKey('signins-save'));
      await tester.ensureVisible(saveBtn);
      await tester.tap(saveBtn);
      await tester.pumpAndSettle();

      expect(result?['plan'], {
        'targets': [
          {
            'provider': 'claude',
            'account': 'hsaan',
            'model': 'sonnet',
            'effort': 'medium',
          },
          {
            'provider': 'codex',
            'account': 'osama',
            'model': 'gpt-6',
            'effort': 'high',
          },
        ],
      });

      // 2. Pick model & effort for an unticked profile via its ⋮ menu, then Switch immediately.
      await openSheet();
      await tester.tap(find.byKey(const ValueKey('signin-menu-codex/osama')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Model & effort…'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('GPT-6'));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('effort-high')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('model-use')));
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey('signin-switch-codex/osama')));
      await tester.pumpAndSettle();
      expect(result?['switch'], {
        'provider': 'codex',
        'account': 'osama',
        'model': 'gpt-6',
        'effort': 'high',
      });
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets(
    'SigninsSheet disables lent-out profiles and wide sidebar pins the current working folder stably above others',
    (tester) async {
      // 1. Lent-out profile cannot be selected or switched to in SigninsSheet.
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SigninsSheet(
              info: const {'provider': 'claude', 'account': 'hsaan'},
              targets: const [
                {
                  'provider': 'claude',
                  'account': 'hsaan',
                  'name': 'Claude Code · hsaan',
                },
                {
                  'provider': 'codex',
                  'account': 'hrm',
                  'name': 'Codex · hrm',
                  'lent_to': 'POCO',
                  'hold_state': 'lent',
                },
              ],
              quotas: const [
                {
                  'provider': 'codex',
                  'account': 'hrm',
                  'lent_to': 'POCO',
                  'hold_state': 'lent',
                },
              ],
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('On POCO'), findsOneWidget);
      expect(
        find.byKey(const ValueKey('signin-switch-codex/hrm')),
        findsNothing,
      );
      expect(find.byKey(const ValueKey('signin-menu-codex/hrm')), findsNothing);
      final cb = tester.widget<Checkbox>(
        find.descendant(
          of: find.byKey(const ValueKey('signin-codex/hrm')),
          matching: find.byType(Checkbox),
        ),
      );
      expect(cb.onChanged, isNull);
      expect(cb.value, isFalse);

      // 2. Wide sidebar promotes working folders AND the opened folder above idle folders.
      tester.view.physicalSize = const Size(1400, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _FakeClient();
      client.status = 'working';
      client.extra = {'created': 100};
      await tester.pumpWidget(_app(client));
      await tester.pumpAndSettle();

      // Even before opening any chat, working /home/u/proj (created 100) stays above
      // idle /home/u/other (created 1000) instead of falling back to its original position.
      expect(
        tester
            .getTopLeft(find.byKey(const ValueKey('project-null|/home/u/proj')))
            .dy,
        lessThan(
          tester
              .getTopLeft(
                find.byKey(const ValueKey('project-null|/home/u/other')),
              )
              .dy,
        ),
      );

      // When both folders are idle, the one worked in last stays on top: /home/u/proj was
      // updated after /home/u/other, so it keeps its place instead of falling back.
      await tester.pumpWidget(const SizedBox());
      final idleClient = _FakeClient()
        ..status = 'idle'
        ..extra = {'created': 100};
      await tester.pumpWidget(_app(idleClient));
      await tester.pumpAndSettle();
      expect(
        tester
            .getTopLeft(find.byKey(const ValueKey('project-null|/home/u/proj')))
            .dy,
        lessThan(
          tester
              .getTopLeft(
                find.byKey(const ValueKey('project-null|/home/u/other')),
              )
              .dy,
        ),
      );
      await tester.tap(
        find.byKey(const ValueKey('project-list-null|/home/u/proj')),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('folder-back')));
      await tester.pumpAndSettle();
      expect(
        tester
            .getTopLeft(find.byKey(const ValueKey('project-null|/home/u/proj')))
            .dy,
        lessThan(
          tester
              .getTopLeft(
                find.byKey(const ValueKey('project-null|/home/u/other')),
              )
              .dy,
        ),
      );
      await tester.pumpWidget(const SizedBox());
      expect(tester.takeException(), isNull);
    },
  );
}

/// The Agents tab shows the Hub's accounts: a Server Agent (dubai) owns the seats, the tablet
/// is its backup, and the tablet refuses its agents to this device until it is allowed.
class _DevicesClient extends _FakeClient {
  /// The Hub as this device reads it; changed by the test.
  Map<String, dynamic> seatHubState = {
    'hub': {'id': 'dubai', 'name': 'dubai', 'server': true},
    'backup': {'id': 'tablet', 'name': 'Tab'},
    'serving': {'id': 'dubai', 'name': 'dubai', 'server': true},
    'is_hub': false,
    'devices': [
      {'id': 'self', 'name': 'probook', 'self': true},
      {'id': 'dubai', 'name': 'dubai', 'server': true},
      {'id': 'tablet', 'name': 'Tab'},
    ],
  };

  /// The next reads of the Hub's accounts that fail (a slow relay, the Hub restarting).
  int hubFailures = 0;
  bool readHolder = false;

  /// Accounts this device holds besides the fake's own (a seat borrowed from the Hub).
  List<Map<String, dynamic>> localExtra = const [];

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (path == '/seat-hub') {
      calls.add('$method ${host ?? ''}$path');
      bodies['$method ${host ?? ''}$path'] = body;
      return seatHubState;
    }
    if (method == 'POST' && path == '/borrow/signin') {
      calls.add('$method $path');
      bodies['$method $path'] = body;
      return {'local': 'borrower-9'};
    }
    if (method == 'POST' && path == '/seat-hub/quota') {
      calls.add('$method $path');
      bodies['$method $path'] = body;
      return {
        'updated': DateTime.now().millisecondsSinceEpoch ~/ 1000,
        'limits': [
          {'window': '5h', 'used_percent': 30},
        ],
      };
    }
    if (method == 'GET' && path == '/accounts' && host == null) {
      final r = Map<String, dynamic>.from(
        await super.request(method, host, path, query: query, timeout: timeout)
            as Map,
      );
      return {
        ...r,
        'accounts': [...(r['accounts'] as List), ...localExtra],
      };
    }
    if (method == 'GET' && path.isEmpty && host == null) {
      final r = await super.request(
        method,
        host,
        path,
        query: query,
        timeout: timeout,
      ) as Map;
      return {
        ...r,
        'accounts': [...(r['accounts'] as List), ...localExtra],
      };
    }
    if (method == 'GET' && path == '/accounts' && host != null) {
      calls.add('$method $host$path');
      if (host == 'tablet') {
        throw ChatError(
          'ssh_approval_required',
          'Turn on Terminal and commands for this device on the other one first.',
        );
      }
      if (hubFailures > 0) {
        hubFailures--;
        throw ChatError(
          'peer_unreachable',
          'Cannot reach the device: relay: device unreachable',
        );
      }
      return {
        'settings': <String, dynamic>{},
        if (readHolder) 'read_holder': true,
        'accounts': [
          {
            'provider': 'claude',
            'account': 'max',
            'name': 'Claude Code · max',
            'covey': true,
            'lendable': true,
            'assignable': true,
            'seat_account': 'max',
            'seat': 1,
            'seats': 1,
            'quota': {
              'provider': 'claude',
              'account': 'max',
              'plan': 'Max',
              'updated': DateTime.now().millisecondsSinceEpoch ~/ 1000 - 600,
              'reported_by_name': 'probook',
              'stale': true,
              'limits': [
                {'window': '5h', 'used_percent': 30},
                {'window': 'week', 'used_percent': 55},
              ],
            },
          },
          {
            'provider': 'codex',
            'account': 'work',
            'name': 'Codex · work',
            'covey': true,
            'lendable': true,
            'assignable': true,
            'lent_to': 'Tab',
            'in_chat': true,
            'hold_state': 'lent',
            'seat_account': 'work',
            'seat': 1,
            'seats': 1,
          },
          {
            'provider': 'codex',
            'account': 'spare',
            'name': 'Codex · spare',
            'covey': true,
            'lendable': true,
            'assignable': true,
            'seat_account': 'spare',
            'seat_id': 'id-spare',
            'seat': 1,
            'seats': 1,
          },
        ],
      };
    }
    return super.request(
      method,
      host,
      path,
      body: body,
      query: query,
      timeout: timeout,
    );
  }
}

void _agentsDevicesMain() {
  setUp(HubSeatsCache.clear);

  /// Scrolls the Agents tab's list until [finder] is built (it builds only what shows).
  Future<Finder> reveal(WidgetTester tester, Finder finder) async {
    await tester.scrollUntilVisible(
      finder,
      200,
      scrollable: find.byType(Scrollable).first,
    );
    await tester.pumpAndSettle();
    return finder;
  }

  Future<void> open(WidgetTester tester, _DevicesClient client) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: AgentsTab(
            core: LocalCore(),
            peers: const [
              {'id': 'dubai', 'name': 'dubai', 'status': 'paired'},
              {'id': 'tablet', 'name': 'Tab', 'status': 'paired'},
              {'id': 'old', 'name': 'Old', 'status': 'revoked'},
            ],
            client: client,
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(tester.takeException(), isNull);
  }

  testWidgets(
    'agents tab: the Hub\'s seats with their limits, one tap to own one here',
    (tester) async {
      final client = _DevicesClient();
      await open(tester, client);
      // The Agent Hub row and the Hub card sit above the seats.
      expect(find.byKey(const ValueKey('agents-hub')), findsOneWidget);
      expect(find.byKey(const ValueKey('hub-card')), findsOneWidget);
      expect(find.text('Seat Hub · backup Tab'), findsOneWidget);
      // No device strip: this device's own accounts and the Hub's seats are one list.
      expect(find.byKey(const ValueKey('agents-host-local')), findsNothing);
      expect(find.byKey(const ValueKey('agents-host-dubai')), findsNothing);
      expect(client.calls, contains('GET dubai/accounts'));
      expect(client.calls, contains('GET /accounts'));
      await reveal(tester, find.byKey(const ValueKey('account-codex-gem')));
      await reveal(tester, find.byKey(const ValueKey('account-claude-max')));
      // The Hub's limits come as the last borrower read them, with their age.
      final read = tester.widget<Text>(
        find.byKey(const ValueKey('hub-read-claude/max')),
      );
      expect(read.data, 'Read 10m ago by probook');
      expect(tester.takeException(), isNull);

      // A free seat is "Own here": one tap makes this device its owner.
      final seat = find.byKey(const ValueKey('seat-claude-max'));
      await tester.ensureVisible(seat);
      await tester.pumpAndSettle();
      expect(
        find.descendant(of: seat, matching: find.text('Own here')),
        findsOneWidget,
      );
      await tester.tap(seat);
      await tester.pumpAndSettle();
      expect(client.bodies['POST /borrow/signin'], {
        'provider': 'claude',
        'name': 'max',
        'peer': 'dubai',
        'assign': true,
      });

      // Every agent the Hub keeps can be owned here: Codex too.
      final spare = await reveal(
        tester,
        find.byKey(const ValueKey('seat-codex-spare')),
      );
      await tester.ensureVisible(spare);
      await tester.pumpAndSettle();
      await tester.tap(spare);
      await tester.pumpAndSettle();
      expect(client.bodies['POST /borrow/signin'], {
        'provider': 'codex',
        'name': 'spare',
        'peer': 'dubai',
        'assign': true,
      });

      // A seat an open chat on its owner uses stays there: it says so and offers nothing.
      final kept = await reveal(
        tester,
        find.byKey(const ValueKey('seat-codex-work')),
      );
      await tester.ensureVisible(kept);
      await tester.pumpAndSettle();
      expect(
        find.descendant(of: kept, matching: find.text('in a chat on Tab')),
        findsOneWidget,
      );
      client.bodies.remove('POST /borrow/signin');
      await tester.tap(kept);
      await tester.pumpAndSettle();
      expect(
        find.textContaining('A chat on Tab uses it, so it stays there'),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey('seat-action-assign-here')),
        findsNothing,
      );
      expect(find.byKey(const ValueKey('seat-action-move')), findsNothing);
      expect(client.bodies['POST /borrow/signin'], isNull);
      await tester.tapAt(const Offset(10, 10));
      await tester.pumpAndSettle();
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'agents tab: a signed-out Hub seat can be signed in again or deleted alone',
    (tester) async {
      Map<String, dynamic> seat(String account, String source, String id) => {
        'provider': 'codex',
        'account': account,
        'name': 'Codex · hrm',
        'borrowed_from': 'dubai',
        'peer': 'dubai',
        'source_account': source,
        'hold_state': 'borrowed',
        'assigned': true,
        'seat_account': 'hrm',
        'seat_id': id,
      };
      final client = _DevicesClient()
        ..localExtra = [
          {
            ...seat('borrower-bad', 'hrm', 'id-bad'),
            'signed_out': true,
            'quota': {'error': '401 Unauthorized'},
          },
          {...seat('borrower-good', 'hrm-2', 'id-good'), 'seat': 2, 'seats': 2},
        ];
      await open(tester, client);
      final bad = await reveal(
        tester,
        find.byKey(const ValueKey('seat-codex-borrower-bad')),
      );
      await tester.ensureVisible(bad);
      await tester.pumpAndSettle();
      expect(
        find.descendant(of: bad, matching: find.text('Signed out')),
        findsOneWidget,
      );
      await tester.tap(bad);
      await tester.pumpAndSettle();
      expect(find.text('Sign in again'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('seat-action-delete')));
      await tester.pumpAndSettle();
      expect(
        find.text('Delete the signed-out Codex · hrm seat?'),
        findsOneWidget,
      );
      expect(find.textContaining('other seat stays'), findsOneWidget);
      expect(client.bodies.containsKey('POST /seats/delete'), isFalse);
      await tester.tap(find.byKey(const ValueKey('seat-delete-confirm')));
      await tester.pumpAndSettle();
      expect(client.bodies['POST /seats/delete'], {
        'provider': 'codex',
        'name': 'borrower-bad',
        'seat_id': 'id-bad',
        'account': 'hrm',
      });
      expect(client.bodies.containsKey('POST /profiles/delete'), isFalse);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets('agents tab: a free Hub seat is deleted from its own button', (
    tester,
  ) async {
    final client = _DevicesClient();
    await open(tester, client);
    final more = await reveal(
      tester,
      find.byKey(const ValueKey('seat-more-codex-spare')),
    );
    await tester.ensureVisible(more);
    await tester.pumpAndSettle();
    await tester.tap(more);
    await tester.pumpAndSettle();
    // Opening the options must not take the seat.
    expect(client.bodies['POST /borrow/signin'], isNull);
    expect(
      find.byKey(const ValueKey('seat-action-assign-here')),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('seat-action-delete')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('seat-delete-confirm')));
    await tester.pumpAndSettle();
    final sent = client.bodies['POST /seats/delete'] as Map;
    expect(sent['provider'], 'codex');
    expect(sent.containsKey('name'), isFalse);
    expect(sent['seat_id'], 'id-spare');
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'agents tab: a seat an older device holds is released from the list',
    (tester) async {
      final client = _DevicesClient()
        ..localExtra = [
          {
            'provider': 'claude',
            'account': 'borrower-1',
            'name': 'Claude Code · Borrower · max',
            'covey': true,
            'borrowed_from': 'dubai',
            'peer': 'dubai',
            'source_account': 'max',
            'hold_state': 'borrowed',
            'seat_account': 'max',
            'seat': 1,
            'seats': 1,
          },
        ];
      await open(tester, client);
      // The borrowed copy is the seat: the Hub's own row for it is not listed again.
      expect(
        find.byKey(const ValueKey('seat-claude-borrower-1')),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('seat-claude-max')), findsNothing);
      final seat = find.byKey(const ValueKey('seat-claude-borrower-1'));
      await tester.ensureVisible(seat);
      await tester.pumpAndSettle();
      await tester.tap(seat);
      await tester.pumpAndSettle();
      expect(find.text('Release to dubai'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('seat-action-return')));
      await tester.pumpAndSettle();
      expect(client.calls, contains('DELETE /borrow/signin/claude/borrower-1'));
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'agents tab: a Hub that does not answer keeps its last seats and asks again',
    (tester) async {
      HubSeatsCache.clear();
      // One failed read while the link comes up: no notice, a quick quiet retry.
      final client = _DevicesClient()..hubFailures = 1;
      await open(tester, client);
      expect(find.byKey(const ValueKey('hub-note')), findsNothing);
      expect(find.byKey(const ValueKey('agents-error')), findsNothing);
      await tester.pump(const Duration(seconds: 4));
      await tester.pumpAndSettle();
      expect(client.calls.where((c) => c == 'GET dubai/accounts').length, 2);
      expect(find.byKey(const ValueKey('hub-note')), findsNothing);
      await reveal(tester, find.byKey(const ValueKey('account-claude-max')));
      await tester.pumpWidget(const SizedBox());

      // A Hub that stays unreachable is named after about 20 s, in plain words, while the
      // last reading stays on screen.
      final slow = _DevicesClient()..hubFailures = 50;
      await open(tester, slow);
      expect(find.byKey(const ValueKey('hub-note')), findsNothing);
      for (var i = 0; i < 8; i++) {
        await tester.pump(const Duration(seconds: 3));
      }
      await tester.pump();
      final note = tester.widget<Text>(
        find.descendant(
          of: find.byKey(const ValueKey('hub-note')),
          matching: find.byType(Text),
        ),
      );
      expect(
        note.data,
        startsWith(
          'dubai did not answer. Showing its seats as last read; trying again.',
        ),
      );
      await reveal(tester, find.byKey(const ValueKey('account-claude-max')));
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'agents tab: refreshes a held profile through its Hub without taking the seat',
    (tester) async {
      final client = _DevicesClient()..readHolder = true;
      await open(tester, client);
      final refresh = await reveal(
        tester,
        find.byKey(const ValueKey('refresh-limits-codex/work')),
      );
      await tester.ensureVisible(refresh);
      await tester.tap(refresh);
      await tester.pumpAndSettle();
      expect(client.bodies['POST /seat-hub/quota'], {
        'provider': 'codex',
        'name': 'work',
        'peer': 'dubai',
        'ask_holder': true,
      });
      expect(client.calls, isNot(contains('POST /borrow/signin')));
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'new chat: no device strip; a Hub seat is listed and owned here when the chat starts',
    (tester) async {
      tester.view.physicalSize = const Size(420, 1800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _DevicesClient();
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: NewChatSheet(
              client: client,
              host: const ChatHost(null, 'This device'),
              cwd: '/home/u/covey',
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      // The chat runs on this device: nothing to choose.
      expect(find.text('Device'), findsNothing);
      // This device's own sign-in and the Hub's free Codex seat sit in one picker; a seat an
      // open chat on its owner uses is not offered.
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-gem')),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-hub:work')),
        findsNothing,
      );
      final hubSeat = find.byKey(
        const ValueKey('new-chat-agent-codex-hub:spare'),
      );
      await tester.ensureVisible(hubSeat);
      await tester.pumpAndSettle();
      expect(client.calls, contains('GET dubai/accounts'));
      // Deselect auto-selected local codex-gem so only the Hub seat is borrowed & used.
      await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-gem')));
      await tester.pump();
      await tester.tap(hubSeat);
      await tester.pumpAndSettle();
      await _chooseModel(tester, 'codex-hub:spare', 'GPT-6');
      await tester.enterText(
        find.byKey(const ValueKey('new-chat-prompt')),
        'Go',
      );
      await tester.ensureVisible(find.byKey(const ValueKey('new-chat-start')));
      await tester.tap(find.byKey(const ValueKey('new-chat-start')));
      await tester.pumpAndSettle();
      // This device takes ownership of the seat first; the chat then runs on it.
      expect(client.bodies['POST /borrow/signin'], {
        'provider': 'codex',
        'name': 'spare',
        'peer': 'dubai',
        'assign': true,
      });
      expect(client.creates, hasLength(1));
      final first = client.creates.first as Map;
      expect(first['account'], 'borrower-9');
      expect(first['provider'], 'codex');
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'new chat: All uses the local copy of a seat this device already borrowed',
    (tester) async {
      tester.view.physicalSize = const Size(420, 1800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _DevicesClient()
        ..localExtra = [
          {
            'provider': 'codex',
            'account': 'borrower-work',
            'name': 'Codex · Borrower · work',
            'peer': 'dubai',
            'source_account': 'work',
            'borrowed_from': 'dubai',
            'hold_state': 'borrowed',
            'group': 'Borrowed Profiles',
          },
        ];
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: NewChatSheet(
              client: client,
              host: const ChatHost(null, 'This device'),
              cwd: '/home/u/covey',
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(client.calls, contains('GET dubai/accounts'));
      expect(
        find.byKey(const ValueKey('new-chat-agent-codex-hub:work')),
        findsNothing,
      );
      await tester.tap(find.byKey(const ValueKey('new-chat-agent-codex-gem')));
      await tester.pump();
      final held = find.byKey(
        const ValueKey('new-chat-agent-codex-borrower-work'),
      );
      await tester.ensureVisible(held);
      await tester.tap(held);
      await tester.pumpAndSettle();
      await _chooseModel(tester, 'codex-borrower-work', 'GPT-6');
      final start = find.byKey(const ValueKey('new-chat-start'));
      await tester.ensureVisible(start);
      await tester.tap(start);
      await tester.pumpAndSettle();
      expect((client.creates.single as Map)['account'], 'borrower-work');
      expect(client.calls, isNot(contains('POST /borrow/signin')));
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets(
    'agents tab: a Hub that is down shows its backup, with what to do',
    (tester) async {
      HubSeatsCache.clear();
      final client = _DevicesClient()
        ..seatHubState = {
          'hub': {'id': 'dubai', 'name': 'dubai', 'server': true},
          'backup': {'id': 'tablet', 'name': 'Tab'},
          'serving': {'id': 'tablet', 'name': 'Tab'},
          'down': true,
          'devices': const [],
        };
      await open(tester, client);
      expect(find.text('Tab is serving'), findsOneWidget);
      expect(find.text('dubai is not answering'), findsOneWidget);
      expect(find.byIcon(Icons.cloud_off), findsWidgets);
      expect(client.calls, contains('GET tablet/accounts'));
      final text = tester.widget<Text>(
        find.descendant(
          of: find.byKey(const ValueKey('hub-note')),
          matching: find.byType(Text),
        ),
      );
      expect(text.data, contains('Tab does not share its seats'));
      expect(text.data, contains('turn on Terminal and commands'));
      expect(text.data, isNot(contains('ssh_approval_required')));
      await tester.pumpWidget(const SizedBox());
    },
  );

  testWidgets('agents tab: one tap uses a paired Server Agent as the Hub', (
    tester,
  ) async {
    final client = _DevicesClient()
      ..seatHubState = {
        'offer': {'id': 'dubai', 'name': 'dubai', 'server': true},
        'devices': const [],
      };
    await open(tester, client);
    expect(find.text('Use dubai as your seat Hub'), findsOneWidget);
    expect(find.byKey(const ValueKey('agents-host-dubai')), findsNothing);
    expect(find.byKey(const ValueKey('account-codex-gem')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('hub-offer-use')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /seat-hub'], {'hub': 'dubai', 'backup': ''});
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('agents tab: the Hub sheet picks the Hub and a backup', (
    tester,
  ) async {
    final client = _DevicesClient();
    await open(tester, client);
    await tester.tap(find.byKey(const ValueKey('hub-card')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('backup-pick-self')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('hub-save')));
    await tester.pumpAndSettle();
    expect(client.bodies['POST /seat-hub'], {'hub': 'dubai', 'backup': 'self'});
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'agents tab: hides empty local defaults and Add profile signs in new seats by name',
    (tester) async {
      HubSeatsCache.clear();
      final client = _DevicesClient()
        ..localExtra = const [
          {
            'provider': 'codex',
            'account': '',
            'name': 'Codex',
            'seat_account': 'Default',
            'signed_out': true,
            'quota': {
              'provider': 'codex',
              'error': 'not signed in to Codex here: sign in to add a seat',
              'signin': true,
            },
          },
          {
            'provider': 'agy',
            'account': '',
            'name': 'Antigravity',
            'seat_account': 'Default',
            'signed_out': true,
            'quota': {
              'provider': 'agy',
              'error': 'not signed in to Antigravity here',
              'signin': true,
            },
          },
        ];
      await open(tester, client);
      // Codex is already served by dubai, so the empty local Codex default card stays hidden.
      expect(find.byKey(const ValueKey('account-codex-default')), findsNothing);
      // An empty default is no profile, even with no Hub seat for it (owner, 2026-12-17):
      // Antigravity's stays hidden and Add profile signs a named one in.
      expect(find.byKey(const ValueKey('account-signin-agy/')), findsNothing);
      expect(find.byKey(const ValueKey('account-agy-default')), findsNothing);
      final add = await reveal(
        tester,
        find.byKey(const ValueKey('agents-add-profile')),
      );
      await tester.tap(add);
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agy-login')));
      await tester.pumpAndSettle();
      // Named sign-in asks for an account name (not an unnamed local default sign-in).
      expect(find.byType(TextField), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
    },
  );
}

void _composerBreathingMain() {
  testWidgets(
    'the chat box and Send button breathe with the Covey keys, on their clock and depth',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final decor = KeyboardDecorService.instance;
      addTearDown(() => decor.decor.value = const KeyboardDecor());
      final client = _FakeClient()..status = 'idle';
      client.items.removeWhere((item) => item['kind'] == 'request');
      final shot = GlobalKey();
      // As on the phone: the app-wide host drives the shared clock and the Covey text-box
      // keyboard sits under the chat.
      await tester.pumpWidget(
        RepaintBoundary(
          key: shot,
          child: MaterialApp(
            theme: circuitTheme(),
            builder: (context, child) => KeyboardDecorHost(
              appearance: 'circuit',
              child: Column(
                children: [
                  Expanded(child: child!),
                  UnexpectedTextKeyboard(
                    config: const TerminalKeyboardConfig(
                      rowHeight: 40,
                      showKeyPopup: false,
                    ),
                    appearance: 'circuit',
                    amoled: AmoledStyleConfig.defaults(),
                    layer: UnexpectedKeyboardLayer.qwerty,
                    shift: false,
                    capsLock: false,
                    ctrl: false,
                    fn: false,
                    onKey: (_, {isRepeat = false}) {},
                    onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
                  ),
                ],
              ),
            ),
            home: Scaffold(
              body: AgentChatsTab(
                core: LocalCore(),
                peers: const [
                  {'id': 'phone', 'name': 'POCO', 'status': 'paired'},
                ],
                client: client,
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      await _openChatRow(tester, 'c1');
      await tester.enterText(find.byKey(const ValueKey('chat-input')), 'hi');
      await tester.pumpAndSettle();

      // The owner's setting on the POCO X6 Pro: breathing only, theme colors.
      decor.decor.value = const KeyboardDecor(
        enabled: true,
        rgbBorders: false,
        breathing: true,
        shine: false,
      );
      await tester.pump();

      final box = tester.getRect(find.byKey(const ValueKey('chat-box')));
      final send = tester.getRect(find.byKey(const ValueKey('chat-send')));
      final key = tester.getRect(
        find.byKey(const ValueKey('unexpected-key-q')),
      );
      // Each border's left edge and a pixel just inside it, at mid height.
      final points = <(int, int)>[
        (box.left.round(), box.center.dy.round()),
        (box.left.round() + 4, box.center.dy.round()),
        (send.left.round(), send.center.dy.round()),
        (send.left.round() + 5, send.center.dy.round()),
        (key.left.round(), key.center.dy.round()),
        (key.left.round() + 3, key.center.dy.round()),
      ];
      Future<List<int>> sample() async {
        final boundary =
            shot.currentContext!.findRenderObject()! as RenderRepaintBoundary;
        final image = await boundary.toImage();
        try {
          final data = (await image.toByteData(
            format: ui.ImageByteFormat.rawRgba,
          ))!;
          // How far each border's color stands out from what is just inside it.
          int distance((int, int) a, (int, int) b) {
            final i = (a.$2 * image.width + a.$1) * 4;
            final j = (b.$2 * image.width + b.$1) * 4;
            var sum = 0;
            for (var c = 0; c < 3; c++) {
              sum += (data.getUint8(i + c) - data.getUint8(j + c)).abs();
            }
            return sum;
          }

          return [
            for (var i = 0; i < points.length; i += 2)
              distance(points[i], points[i + 1]),
          ];
        } finally {
          image.dispose();
        }
      }

      // One 4 s breath, sampled every 200 ms. The clock takes at most 100 ms a frame, so
      // pump in 100 ms frames, as on a phone that draws often.
      final frames = <List<int>>[];
      for (var i = 0; i < 20; i++) {
        await tester.pump(const Duration(milliseconds: 100));
        await tester.pump(const Duration(milliseconds: 100));
        frames.add((await tester.runAsync(sample))!);
      }
      int peak(int series) {
        var best = 0;
        for (var i = 1; i < frames.length; i++) {
          if (frames[i][series] > frames[best][series]) best = i;
        }
        return best;
      }

      int low(int series) =>
          frames.map((f) => f[series]).reduce((a, b) => a < b ? a : b);
      int high(int series) =>
          frames.map((f) => f[series]).reduce((a, b) => a > b ? a : b);

      // In step: the chat box, Send and the keys peak on the same frame.
      expect(
        (peak(0) - peak(2)).abs(),
        lessThanOrEqualTo(1),
        reason: '$frames',
      );
      expect(
        (peak(1) - peak(2)).abs(),
        lessThanOrEqualTo(1),
        reason: '$frames',
      );
      // The chat box lights as brightly as the keys at the top of a breath.
      expect(high(0), greaterThan(high(2) * 0.8), reason: '$frames');
      // Same depth: like the keys, each border fades to a faint outline between breaths
      // instead of staying lit.
      for (var series = 0; series < 3; series++) {
        expect(high(series), greaterThan(0), reason: 'series $series lit');
        expect(
          low(series) / high(series),
          lessThan(0.35),
          reason: 'series $series fades between breaths: $frames',
        );
      }

      await tester.pumpWidget(const SizedBox());
      await tester.pump();
    },
  );

  testWidgets(
    'agents tab: shows profile groups, uses multi-column desktop grid, and enables + Seat on Claude',
    (tester) async {
      tester.view.physicalSize = const Size(1280, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);

      final client = _DevicesClient()
        ..localExtra = [
          {
            'provider': 'claude',
            'account': 'ch',
            'name': 'Claude Code · ch',
            'covey': false,
            'group': 'Paid Profiles',
            'seat_account': 'ch',
            'seat': 1,
            'seats': 1,
          },
          {
            'provider': 'agy',
            'account': 'free-acct',
            'name': 'Antigravity · free-acct',
            'covey': true,
            'group': 'Free Profiles',
            'seat_account': 'free-acct',
            'seat': 1,
            'seats': 1,
          },
        ];
      await tester.pumpWidget(_agentsApp(client));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);

      // Wide desktop layout puts Agent Hub and Seat Hub side-by-side (same top Y) and avoids
      // full-width stretched account tiles.
      final agentHubTop = tester
          .getTopLeft(find.byKey(const ValueKey('agents-hub')))
          .dy;
      final seatHubCard = find.byKey(const ValueKey('hub-card'));
      expect(seatHubCard, findsOneWidget);
      expect(
        (tester.getTopLeft(seatHubCard).dy - agentHubTop).abs(),
        lessThan(24),
      );

      final claudeCard = find.byKey(const ValueKey('account-claude-ch'));
      expect(claudeCard, findsOneWidget);
      expect(tester.getSize(claudeCard).width, lessThan(600));

      // + Seat is shown for Claude external logins too and sends canonical seat_of.
      final claudeAdd = find.byKey(const ValueKey('add-seat-claude-ch'));
      expect(claudeAdd, findsOneWidget);

      // Profile group filter chips appear on the Agents tab and filter accounts cleanly.
      expect(
        find.byKey(const ValueKey('agents-profile-group-all')),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey('agents-profile-group-Paid Profiles')),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey('agents-profile-group-Free Profiles')),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey('agents-profile-group-add')),
        findsOneWidget,
      );

      // Filter to Free Profiles hides Paid Profiles (claude-ch) and shows agy-free-acct.
      await tester.tap(
        find.byKey(const ValueKey('agents-profile-group-Free Profiles')),
      );
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('account-agy-free-acct')),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('account-claude-ch')), findsNothing);

      // Back to All shows both again without overflow.
      await tester.tap(find.byKey(const ValueKey('agents-profile-group-all')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('account-claude-ch')), findsOneWidget);
      expect(tester.takeException(), isNull);
      await tester.pumpWidget(const SizedBox());
    },
  );
}

class _PeerQuickClient extends _FakeClient {
  _PeerQuickClient() {
    quickChat = true;
  }

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    final res = await super.request(
      method,
      host,
      path,
      body: body,
      query: query,
      timeout: timeout,
    );
    if (method == 'GET' && path == '' && host == 'laptop' && res is Map) {
      return {
        ...res,
        'sessions': [
          ...(res['sessions'] as List),
          {
            'id': 'lq1',
            'provider': 'codex',
            'provider_name': 'Codex',
            'title': 'Laptop quick',
            'cwd': '/tmp/chat-id-lq1',
            'quick': true,
            'status': 'sleeping',
            'updated': 1500,
          },
        ],
      };
    }
    return res;
  }
}
