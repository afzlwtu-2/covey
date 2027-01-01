// A chat API with one question, a few requests and a compact size, for chat_requests_test.dart and tool/chat_requests_preview.dart.
import 'dart:async';

import 'package:covey/features/chat/chat_client.dart';

const fakeQuestion =
    'The release failed only in its checks on GitHub. Should I read the failed '
    'log once, fix what it names, and leave publishing to you?';

class FakeRequestsClient extends ChatClient {
  FakeRequestsClient() : super('/nonexistent/chat.sock');

  final calls = <String>[];
  final bodies = <String, Object?>{};
  Map<String, dynamic> extra = {};
  List<Map<String, dynamic>> items = [];
  Completer<dynamic>? nextEvents;
  int profileTokens = 0;
  bool offline = false;

  /// How many reads of the requests fail before one works.
  int failReads = 0;
  final queries = <String, Map<String, String>?>{};
  List<Map<String, dynamic>> feedbackReports = [];
  List<Map<String, dynamic>> background = [];
  List<Map<String, dynamic>> list = [
    {
      'id': 1,
      'title': 'Show the full question text in the question box',
      'status': 'done',
      'note': 'Checked at 360 dp',
      'updated': 5,
    },
    {
      'id': 2,
      'title': 'Stop the auto-answer timer when I type or pick an option',
      'detail': 'Attended mode only.',
      'status': 'in_progress',
      'chat_title': 'Question box',
      'updated': 6,
    },
    {
      'id': 3,
      'title': 'Fix the update prompt',
      'status': 'blocked',
      'note': 'May I push the new version to GitHub, so that Covey can offer it on your devices?',
      'options': ['Yes, push it', 'Not now'],
      'updated': 7,
    },
    {'id': 4, 'title': 'Change auto-compact size', 'status': 'pending'},
  ];

  /// Saved answers with their whole text; the list sends only how each begins.
  List<Map<String, dynamic>> answers = [];
  bool failAnswer = false;

  /// The MCP servers the project always has ready.
  final projectServers = {'flutter', 'waydroid'};

  Map<String, dynamic> get _lists => {
    'items': list,
    'answers': [
      for (final a in answers)
        if ('${a['answer']}'.length > 80)
          {
            ...a,
            'answer': '${'${a['answer']}'.substring(0, 80)}…',
            'more': true,
          }
        else
          a,
    ],
  };

  Map<String, dynamic> get info => {
    'id': 'c1',
    'provider': 'claude',
    'provider_name': 'Claude Code',
    'account': 'gymfi',
    'title': 'Covey work',
    'cwd': '/home/u/proj',
    'status': 'idle',
    'live': true,
    'usage': {'context_size': 1000000, 'context_used': 120000},
    ...extra,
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
    final key = '$method $path';
    calls.add(key);
    bodies[key] = body;
    queries[key] = query;
    switch (key) {
      case 'GET /sessions/c1/events':
        if (query?['after'] == '0') {
          return {'seq': 5, 'reset': true, 'info': info, 'items': items};
        }
        final next = nextEvents;
        nextEvents = null;
        return next?.future ?? Completer<dynamic>().future;
      case 'GET /accounts':
        return {
          'mode': 'attended',
          'warmups_enabled': true,
          'settings': <String, dynamic>{},
          'accounts': [
            {
              'provider': 'claude',
              'account': 'gymfi',
              'name': 'Claude Code · gymfi',
              'active': true,
              'can_warmup': true,
              'compact_tokens': profileTokens,
              'seat_account': 'gymfi',
              'seat': 1,
              'seats': 1,
            },
            {'provider': 'qwen', 'account': '', 'name': 'Qwen Code'},
          ],
        };
      case 'POST /accounts/agy-login':
        return {
          'id': 'L1',
          'provider': (body as Map)['provider'],
          'account': body['account'],
          'url': 'https://chat.qwen.ai/authorize?user_code=QWEN-1234&client=qwen-code',
          'code': 'QWEN-1234',
          'needs_code': false,
        };
      case 'GET /sessions/c1/requests':
        if (failReads > 0) {
          failReads--;
          throw StateError('offline');
        }
        return _lists;
      case 'POST /sessions/c1/requests':
        final c = ((body as Map)['items'] as List).single as Map;
        if (c['remove'] == true) {
          list = [
            for (final r in list)
              if (r['id'] != c['id']) r,
          ];
        } else {
          list = [
            for (final r in list) r['id'] == c['id'] ? {...r, ...c} : r,
          ];
        }
        return _lists;
      case 'POST /sessions/c1/answers':
        answers = [
          for (final a in answers)
            if (a['id'] != (body as Map)['id']) a,
        ];
        return _lists;
      case 'GET /sessions/c1/mcp':
        return {
          'can_toggle': true,
          'note': 'Changes apply to this folder\'s Claude Code settings.',
          'servers': [
            {
              'name': 'covey',
              'status': 'connected',
              'enabled': true,
              'transport': 'stdio',
              'scope': 'user',
              'tools': ['session_start', 'requests', 'mcp', 'ask_user'],
            },
          ],
        };
      case 'GET /sessions/c1/mcp/project' || 'POST /sessions/c1/mcp/project':
        if (body is Map) {
          body['on'] == true
              ? projectServers.add('${body['name']}')
              : projectServers.remove('${body['name']}');
        }
        return {
          'folder': '/home/u/proj',
          'connectors': projectServers.contains('claude.ai'),
          'servers': [
            for (final (name, about, tools) in [
              ('firebase', 'Firebase projects, messages and rules', 29),
              ('flutter', 'Run, inspect and test Flutter apps', 24),
              ('rea', 'Reverse engineering of apps and binaries', 160),
              ('waydroid', 'Android test devices on this laptop', 11),
            ])
              {
                'name': name,
                'about': about,
                'tools': tools,
                'on': projectServers.contains(name),
              },
          ],
        };
      case 'GET /sessions/c1/files':
        return {
          'files': [
            {'path': 'README.md'},
          ],
        };
      case 'POST /sessions/c1/prompt':
        if (offline) throw StateError('offline');
        return {'status': 'ok'};
      case 'POST /sessions/c1/typing':
        if (offline) throw StateError('offline');
        return {'status': 'ok'};
      case 'GET /compact-limit':
        return {'profile': 'gymfi', 'tokens': profileTokens};
      case 'POST /compact-limit':
        profileTokens = (body as Map)['tokens'] as int;
        return {'profile': 'gymfi', 'tokens': profileTokens};
      case 'GET /feedback':
        return {'reporting_enabled': true, 'reports': feedbackReports};
      case 'POST /sessions/c1/config':
        extra = {...extra, ...Map<String, dynamic>.from(body as Map)};
        return info;
      case 'GET ':
        return {
          'home': '/home/u',
          'recent': ['/home/u/proj', '/home/u/@Projects/mine/covey'],
        };
      case 'GET /dirs':
        return {
          'path': '/home/u',
          'parent': '/home',
          'dirs': ['@Projects', 'Documents'],
        };
      case 'POST /sessions/c1/move':
        extra = {...extra, 'cwd': (body as Map)['cwd']};
        return info;
      case 'GET /sessions/c1/children':
        return background;
      default:
        if (path.startsWith('/sessions/c1/answers/')) {
          if (failAnswer) throw StateError('offline');
          return answers.firstWhere(
            (a) => '${a['id']}' == path.split('/').last,
          );
        }
        final child = path.split('/').elementAtOrNull(2);
        if (method == 'DELETE' && path.startsWith('/sessions/') ||
            method == 'POST' && path.endsWith('/keep')) {
          background = [
            for (final c in background)
              if (c['id'] != child) c,
          ];
          return {'status': 'ok'};
        }
        if (method == 'POST' && path.startsWith('/feedback/')) {
          final id = int.tryParse(path.substring('/feedback/'.length));
          final upd = body is Map ? body : const {};
          feedbackReports = [
            for (final r in feedbackReports)
              if (r['id'] == id)
                {
                  ...r,
                  if (upd.containsKey('done')) 'done': upd['done'] == true,
                  if (upd['done'] == false && !upd.containsKey('resolution'))
                    'resolution': '',
                  if (upd.containsKey('resolution'))
                    'resolution': upd['resolution'],
                }
              else
                r,
          ];
          return {'reporting_enabled': true, 'reports': feedbackReports};
        }
        if (method == 'DELETE' && path.startsWith('/feedback/')) {
          final id = int.tryParse(path.substring('/feedback/'.length));
          feedbackReports = [
            for (final r in feedbackReports)
              if (r['id'] != id) r,
          ];
          return {'reporting_enabled': true, 'reports': feedbackReports};
        }
        return {'status': 'ok'};
    }
  }
}

Map<String, dynamic> fakeAsk({
  int left = 65,
  bool multi = false,
  bool held = false,
}) => {
  'id': 'r1',
  'kind': 'request',
  'request': {
    'kind': 'question',
    'title': 'Release logs',
    'state': 'open',
    if (!held)
      'answer_at': DateTime.now()
          .add(Duration(seconds: left))
          .millisecondsSinceEpoch,
    if (held) 'answer_held': true,
    'questions': [
      {
        'id': 'q1',
        'header': 'Release logs',
        'question': fakeQuestion,
        'multi': multi,
        'options': [
          {'label': 'Read the log once', 'description': 'One lookup.'},
          {'label': 'Leave it'},
        ],
        'other': true,
      },
    ],
  },
};

/// A chat whose request is stuck while helpers and background chats work.
Map<String, dynamic> fakeStuckRequest() => {
  'status': 'working',
  'agent_retry': 2,
  'agent_retry_max': 10,
  'agent_retry_why': 'no answer from the service',
  'background': 5,
  'background_tasks': [
    for (final n in ['Review the map', 'Check the sound', 'Read docs', 'Test'])
      {'id': n, 'name': n, 'kind': 'helper'},
    {'id': 'b1', 'name': 'build', 'kind': 'shell'},
  ],
  'children': {'total': 3, 'working': 1, 'waiting': 1},
};

List<Map<String, dynamic>> fakeBackgroundChats() => [
  {
    'id': 'b-1',
    'provider': 'codex',
    'provider_name': 'Codex',
    'account_label': 'work',
    'title': 'Second opinion on the portfolio’s first page and its colours',
    'status': 'working',
    'quick': true,
  },
  {
    'id': 'b-2',
    'provider': 'agy',
    'provider_name': 'Antigravity',
    'title': 'Review the texts',
    'status': 'waiting',
    'quick': true,
  },
  {
    'id': 'b-3',
    'provider': 'claude',
    'provider_name': 'Claude Code',
    'account_label': 'gymfi',
    'title': 'Speed check',
    'status': 'idle',
  },
];

const fakeRequestCounts = {
  'rev': 1,
  'open': 3,
  'in_progress': 1,
  'blocked': 1,
  'total': 4,
};

/// Two answers to plain questions, one longer than the list carries.
List<Map<String, dynamic>> fakeAnswers() => [
  {
    'id': 1,
    'question': 'Does the laptop need a restart after an update?',
    'answer': 'No. Covey restarts itself.',
    'chat_title': 'Updates',
    'updated': 10,
  },
  {
    'id': 2,
    'question': 'Must Covey be rebuilt when only the Agents add-on changes?',
    'answer':
        '**No.** Only the Agents program is built, signed and installed.\n\n'
        '- Chats that work finish their turn first.\n'
        '- A change of a screen needs the app package, see `docs/PLUGINS.md`.\n\n'
        'The rest of Covey keeps running.',
    'chat_title': 'Covey work',
    'updated': 20,
  },
];
