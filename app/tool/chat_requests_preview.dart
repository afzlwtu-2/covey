// Shows the question box, the requests panel and the compact size on a device without an agent: flutter run -t tool/chat_requests_preview.dart (each row opens a chat).
import 'dart:async';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/addon_store.dart';
import 'package:covey/features/changelog.dart';
import 'package:covey/features/chat/accounts_screen.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_list.dart';
import 'package:covey/features/chat/chat_new.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/features/covey_feedback.dart';
import 'package:covey/features/home_dashboard.dart';
import 'package:covey/features/settings_screen.dart';
import 'package:material_ui/material_ui.dart';

import '../test/fake_requests_client.dart';

void main() => runApp(
  MaterialApp(
    theme: ThemeData(colorSchemeSeed: const Color(0xFF3F7D58)),
    darkTheme: ThemeData(
      colorSchemeSeed: const Color(0xFF3F7D58),
      brightness: Brightness.dark,
    ),
    home: const _Scenes(),
  ),
);

class _Scenes extends StatelessWidget {
  const _Scenes();

  @override
  Widget build(BuildContext context) {
    void open(FakeRequestsClient client) => Navigator.push(
      context,
      MaterialPageRoute<void>(
        builder: (c) => Scaffold(
          body: ChatThreadView(
            thread: ChatThread(client, null, 'c1'),
            hostName: (_) => 'laptop',
            onClose: () => Navigator.pop(c),
          ),
        ),
      ),
    );
    return Scaffold(
      body: SafeArea(
        child: ListView(
          children: [
            ListTile(
              title: const Text('Settings (Service & app)'),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => SettingsScreen(core: _StoreCore()),
                ),
              ),
            ),
            ListTile(
              title: const Text('Home'),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => Scaffold(
                    body: SafeArea(
                      child: HomeDashboard(
                        core: _StoreCore(),
                        identity: const {'id': 'me', 'name': 'laptop'},
                        peers: const [],
                        listenerState: null,
                        onOpenNetworks: () async {},
                        onGoToTab: (_) {},
                        onOpenWorkspace: () {},
                      ),
                    ),
                  ),
                ),
              ),
            ),
            ListTile(
              title: const Text('What is new'),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => const ChangelogScreen(),
                ),
              ),
            ),
            ListTile(
              title: const Text('Markdown prompts'),
              onTap: () => open(
                FakeRequestsClient()
                  ..extra = {'requests': fakeRequestCounts, 'status': 'waiting'}
                  ..items = [
                    {
                      'id': 'u-md',
                      'kind': 'user',
                      'text': '## Fixes\n- **PIN beep** on `credential_check`\n- Render *Markdown* prompts cleanly\n\n```bash\ngo test ./internal/agentchat\n```',
                    },
                    {
                      'id': 'r-1',
                      'kind': 'text',
                      'text': 'Done — both fixes are in and verified.',
                    },
                    {
                      'id': 'u-short',
                      'kind': 'user',
                      'text': 'Check **#24** and `secrets.go`',
                    },
                    {
                      'id': 'u-plain',
                      'kind': 'user',
                      'text': 'OK fix #24,25 and 26\nthen release',
                    },
                    {
                      'id': 'u-queued',
                      'kind': 'user',
                      'queued': true,
                      'text': '**Next:** run `scripts/check.sh`',
                    },
                    {
                      'id': 'ask-md',
                      'kind': 'request',
                      'request': {
                        'id': 'ask-md',
                        'kind': 'question',
                        'state': 'open',
                        'title': 'Release',
                        'questions': [
                          {
                            'id': 'q1',
                            'header': 'Confirm',
                            'question': 'Ready to build **v0.3.31** with `release_local.sh`?',
                            'options': [
                              {'label': 'Yes, release'},
                              {'label': 'Wait'},
                            ],
                          },
                        ],
                      },
                    },
                  ],
              ),
            ),
            ListTile(
              title: const Text('Missing credential'),
              onTap: () => open(
                FakeRequestsClient()
                  ..extra = {
                    'status': 'waiting',
                    'secret_wait': {
                      'name': 'ssh-creds/deploy@build.example_2222',
                      'add': true,
                    },
                  }
                  ..items = [
                    {'id': 'u1', 'kind': 'user', 'text': 'Deploy it.'},
                  ],
              ),
            ),
            ListTile(
              title: const Text('Question'),
              onTap: () => open(
                FakeRequestsClient()
                  ..extra = {'requests': fakeRequestCounts, 'status': 'waiting'}
                  ..items = [fakeAsk()],
              ),
            ),
            ListTile(
              title: const Text('Background chats'),
              onTap: () => open(
                FakeRequestsClient()
                  ..extra = {
                    ...fakeStuckRequest(),
                    'requests': fakeRequestCounts,
                    'title': 'Portfolio with several agents and a long title',
                  }
                  ..background = fakeBackgroundChats()
                  ..items = [
                    {'id': 'u1', 'kind': 'user', 'text': 'Build it.'},
                    {
                      'id': 'q0',
                      'kind': 'request',
                      'request': {
                        'kind': 'question',
                        'state': 'dismissed',
                        'title': 'Key',
                        'questions': [
                          {'id': 'q', 'question': 'May I use the key?'},
                        ],
                      },
                    },
                    for (final n in ['Review the map', 'Check the sound'])
                      {
                        'id': 't-$n',
                        'kind': 'tool',
                        'tool': {
                          'name': 'Task',
                          'title': 'Agent: $n',
                          'kind': 'agent',
                          'status': 'done',
                        },
                        'agent': {
                          'status': 'running',
                          'background': true,
                          'task': n,
                        },
                      },
                  ],
              ),
            ),
            for (final waiting in [false, true])
              ListTile(
                title: Text(waiting ? 'Waiting for the limit' : 'Limit hit'),
                onTap: () => open(
                  FakeRequestsClient()
                    ..extra = {
                      'status': 'idle',
                      if (waiting) 'wait_quota': true,
                      if (waiting)
                        'quota_wait': DateTime.now()
                            .add(const Duration(minutes: 2))
                            .millisecondsSinceEpoch,
                    }
                    ..items = [
                      {
                        'id': 'e1',
                        'kind': 'error',
                        'text': "You've hit your session limit · resets 3am",
                      },
                    ],
                ),
              ),
            ListTile(
              title: const Text('Switched model'),
              onTap: () => open(
                FakeRequestsClient()
                  ..items = []
                  ..extra = {
                    'cpu': 'default',
                    'model': 'opus',
                    'effort': 'high',
                    'resolved_model': 'claude-opus-4-8',
                    'model_switch': {
                      'from': 'claude-opus-5-6',
                      'to': 'claude-opus-4-8',
                      'why':
                          'A safety check flagged a message. The chat stays on '
                          'this model until you pick another.',
                    },
                    'models': [
                      for (final (id, name) in [
                        ('default', 'Default (recommended)'),
                        ('opus', 'Opus 5.6'),
                        ('sonnet', 'Sonnet 5.6'),
                        ('fable', 'Fable 5.2'),
                        ('haiku', 'Haiku 5.5'),
                        ('claude-opus-4-8', 'Opus 4.8'),
                      ])
                        {
                          'id': id,
                          'name': name,
                          'description': 'For complex work and everyday tasks',
                          'efforts': ['low', 'medium', 'high', 'xhigh', 'max'],
                        },
                    ],
                  },
              ),
            ),
            ListTile(
              title: const Text('Several choices'),
              onTap: () =>
                  open(FakeRequestsClient()..items = [fakeAsk(multi: true)]),
            ),
            ListTile(
              title: const Text('Profiles'),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => AccountsScreen(
                    client: FakeRequestsClient(),
                    host: null,
                    hostName: 'laptop',
                  ),
                ),
              ),
            ),
            ListTile(
              title: const Text('Requests'),
              onTap: () => open(
                FakeRequestsClient()
                  ..extra = {'requests': fakeRequestCounts, 'cpu': 'least'}
                  ..list.add({
                    'id': 133,
                    'title': 'Recommend the context size for automatic compaction in long chats',
                    'status': 'pending',
                    'reopened': 9,
                    'note': '200,000 tokens. Tell me when it is set and I tick this off.',
                  })
                  ..items = [
                    {'id': 'u1', 'kind': 'user', 'text': 'Fix all of these.'},
                    {'id': 't1', 'kind': 'text', 'text': 'On it.'},
                  ],
              ),
            ),
            for (final only in [false, true])
              ListTile(
                title: Text(only ? 'Answers alone' : 'Requests and answers'),
                onTap: () {
                  final client = FakeRequestsClient()
                    ..answers = fakeAnswers()
                    ..extra = {
                      'requests': {
                        ...fakeRequestCounts,
                        if (only) 'open': 0,
                        'answers': 2,
                      },
                    }
                    ..items = [
                      {
                        'id': 'u1',
                        'kind': 'user',
                        'text': 'Must Covey be rebuilt for a new add-on?',
                      },
                      {
                        'id': 't1',
                        'kind': 'text',
                        'text': 'No, only the add-on. See answer #2.',
                      },
                    ];
                  if (only) client.list = [];
                  open(client);
                },
              ),
            ListTile(
              title: const Text('New chat, free and paid profile'),
              onTap: () => showModalBottomSheet<void>(
                context: context,
                isScrollControlled: true,
                showDragHandle: true,
                builder: (_) => NewChatSheet(
                  client: _TwoPlansClient(),
                  host: const ChatHost(null, 'This device'),
                  hosts: const [ChatHost(null, 'This device')],
                  quick: true,
                ),
              ),
            ),
            ListTile(
              title: const Text('MCP servers'),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => Scaffold(
                    appBar: AppBar(title: const Text('Context')),
                    body: McpSheet(
                      client: FakeRequestsClient(),
                      host: null,
                      id: 'c1',
                      embedded: true,
                    ),
                  ),
                ),
              ),
            ),
            ListTile(
              title: const Text('Store with updates'),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => StoreScreen(core: _StoreCore()),
                ),
              ),
            ),
            ListTile(
              title: const Text('Covey feedback'),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => CoveyFeedbackScreen(
                    client: FakeRequestsClient()
                      ..feedbackReports = _previewFeedback(),
                    hosts: const [
                      ChatHost(null, 'This device'),
                      ChatHost('poco', 'POCO X6 Pro'),
                    ],
                    cache: <String?, List<Map<String, dynamic>>>{},
                  ),
                ),
              ),
            ),
            ListTile(
              title: const Text('Covey chat (@ feedback)'),
              onTap: () => open(
                FakeRequestsClient()
                  ..extra = {'cwd': '/home/u/@Projects/mine/covey'}
                  ..feedbackReports = _previewFeedback()
                  ..items = [
                    {
                      'id': 'u1',
                      'kind': 'user',
                      'text': 'Ready to fix Covey feedback items.',
                    },
                  ],
              ),
            ),
            ListTile(
              title: const Text('Chat tile menu'),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => Scaffold(
                    body: SafeArea(
                      child: AgentChatsTab(
                        core: LocalCore(),
                        peers: const [],
                        client: _PreviewListClient(),
                        onOpenTerminalPath: (_, path) async {
                          if (!context.mounted) return;
                          ScaffoldMessenger.maybeOf(context)?.showSnackBar(
                            SnackBar(content: Text('Terminal: $path')),
                          );
                        },
                        onOpenFiles: (_, path) {
                          ScaffoldMessenger.maybeOf(context)?.showSnackBar(
                            SnackBar(content: Text('Files: $path')),
                          );
                        },
                      ),
                    ),
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _PreviewListClient extends ChatClient {
  _PreviewListClient() : super('/nonexistent/chat.sock');

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (method == 'GET' && path == '') {
      final now = DateTime.now().millisecondsSinceEpoch;
      return {
        'sessions': [
          {
            'id': 'c1',
            'title': 'Add Open in terminal & Files to chat menu',
            'provider': 'claude',
            'provider_name': 'Claude Code',
            'account': 'gymfi',
            'cwd': '/home/afzl/@Projects/mine/covey',
            'status': 'idle',
            'live': true,
            'updated': now,
          },
          {
            'id': 'c2',
            'title': 'Check Android Termux workspace',
            'provider': 'codex',
            'provider_name': 'Codex',
            'cwd': '/home/afzl/@Projects/mine/covey',
            'status': 'working',
            'live': true,
            'updated': now - 60000,
          },
        ],
        'providers': const [
          {'id': 'claude', 'name': 'Claude Code', 'installed': true},
          {'id': 'codex', 'name': 'Codex', 'installed': true},
        ],
      };
    }
    // The next news never comes; an answer at once would keep the chat asking without a pause.
    if (path.endsWith('/events')) {
      if (query?['after'] != '0') return Completer<dynamic>().future;
      return {'seq': 1, 'reset': true, 'items': const <Object>[]};
    }
    if (method == 'GET' && path == '/quota') {
      return {'quotas': const <Object>[]};
    }
    return {'status': 'ok'};
  }
}

List<Map<String, dynamic>> _previewFeedback() => [
  {
    'id': 2,
    'kind': 'workflow',
    'title': 'Composer focus drops when status updates',
    'detail': 'Typing in the composer lost cursor focus whenever the live status strip rebuilt.',
    'project': 'covey',
    'created': 1700000010000,
  },
  {
    'id': 3,
    'kind': 'improvement',
    'title': 'Show Done state and delete option on Covey feedback tiles',
    'detail': 'Mark fixed bugs done on each tile, allow deleting items, and mention them in Covey chats.',
    'project': 'covey',
    'created': 1700000020000,
  },
  {
    'id': 1,
    'kind': 'bug',
    'title': "Owner's late answer to ask_user does not wake an idle chat",
    'detail': 'Answering ask_user after the turn ended left the chat idle until another message was sent.',
    'project': 'gymfi',
    'created': 1700000000000,
    'done': true,
    'resolution': 'Late ask_user answers now survive clean turn ends and auto-resume idle chats in 0.3.22.',
  },
];

/// A device with two plugins, both with a newer version, one with saved data.
class _StoreCore implements CoreBridge {
  @override
  Stream<Map<String, dynamic>> get transferProgress => const Stream.empty();

  @override
  Stream<Map<String, dynamic>> get networkEvents => const Stream.empty();

  final _plugins = [
    for (final (id, name, about, data) in [
      ('hello', 'Hello', 'Greets you in a terminal and on a page', 2300),
      (
        'tcplink',
        'TCP link over your own port',
        'Connects your devices over a port you choose, without a relay',
        0,
      ),
    ])
      <String, dynamic>{
        'id': id,
        'name': name,
        'about': about,
        'type': 'plugin',
        'repo': 'https://plugins.example',
        'repo_name': 'Samples',
        'key': 'aa',
        'version': '1.1.0',
        'installed': '1.0.0',
        'update': true,
        'on': true,
        'size': 2100000,
        'data': data,
        'page': true,
        'command': true,
      },
  ];

  Map<String, dynamic> _plugin(String id) =>
      _plugins.firstWhere((p) => p['id'] == id.split('/').last);

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    switch (arguments.first) {
      case 'store':
        return {
          'repos': [
            {
              'url': 'https://plugins.example',
              'name': 'Samples',
              'enabled': true,
            },
          ],
          'items': [
            {
              'id': 'files',
              'name': 'Files',
              'about': 'Browse and copy files between your devices',
              'type': 'addon',
              'repo_name': 'Covey',
              'version': '0.3.27',
              'size': 6400000,
              'on': false,
            },
            {
              'id': 'mcp',
              'name': 'Covey MCP',
              'about': 'Coding agents here (any CLI, VS Code, Cursor) can use your devices, browser, files and your other MCP servers',
              'type': 'addon',
              'repo_name': 'Covey',
              'installed': '0.3.28',
              'size': 6400000,
              'on': true,
            },
            ..._plugins,
          ],
        };
      case 'mcp':
        const server = {
          'covey': {
            'type': 'stdio',
            'command': '/home/u/.local/bin/covey',
            'args': ['mcp'],
          },
        };
        if (arguments[1] == 'config') {
          return {
            'vscode': {'servers': server},
            'json': {'mcpServers': server},
            'toml': '[mcp_servers.covey]\ncommand = "/home/u/.local/bin/covey"\nargs = ["mcp"]',
          };
        }
        return {
          'keys': [
            {'name': 'VS Code in a container', 'used': 1798700000},
          ],
        };
      case 'plugin-data':
        if (arguments[1] == 'delete') _plugin(arguments[2])['data'] = 0;
        return {'path': '/sdcard/Download/hello.coveydata'};
      case 'install' || 'remove':
        final p = _plugin(arguments[1]);
        p['on'] = arguments.first == 'install';
        p['installed'] = p['on'] == true ? p['version'] : '';
        p['update'] = false;
        return const {};
      case 'modules':
        return {
          'version': 1,
          'revision': 1,
          'enabled': const <String>[],
          'catalog': [
            {'id': 'files', 'name': 'Files', 'role': 'client'},
          ],
        };
    }
    throw StateError('not in the preview');
  }

  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async => {'android': true, 'verbose_logging': false, 'debug_mode': false};

  @override
  Future<Map<String, dynamic>> runtimeStatus({
    bool includeResources = false,
  }) async => const {};

  @override
  Future<void> restartAgent() async {}

  @override
  Future<void> restartApp() async {}

  @override
  Future<dynamic> runDownload(
    List<String> arguments,
    TransferProgressCallback onProgress,
  ) => run(arguments);

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnsupportedError('${invocation.memberName}');
}

/// Two Codex profiles with different models; each needs a moment to name its own.
class _TwoPlansClient extends FakeRequestsClient {
  static Map<String, dynamic> _models(List<String> names) => {
    'model': names.first.toLowerCase(),
    'models': [
      for (final n in names)
        {
          'id': n.toLowerCase(),
          'name': n,
          'description': 'What the profile offers',
          'efforts': ['low', 'medium', 'high', 'xhigh'],
        },
    ],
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
    if (path == '/models') {
      await Future<void>.delayed(const Duration(seconds: 6));
      return query?['account'] == 'hrm'
          ? _models([
              'GPT-6.3-Astra',
              'GPT-6.2-Sol',
              'GPT-6.1-Terra',
              'GPT-6-Luna',
            ])
          : _models(['GPT-6-Luna']);
    }
    if (method == 'GET' && path.isEmpty) {
      return {
        'home': '/home/u',
        'providers': [
          {'id': 'codex', 'name': 'Codex', 'available': true},
        ],
        'accounts': [
          {
            'provider': 'codex',
            'account': '',
            'name': 'Codex · private',
            'group': 'Free Profiles',
          },
          {
            'provider': 'codex',
            'account': 'hrm',
            'name': 'Codex · hrm',
            'group': 'Paid Profiles',
          },
        ],
        'profile_groups': ['Paid Profiles', 'Free Profiles'],
        'known_models': {
          'codex': _models(['GPT-6-Luna']),
        },
        'last_profile': {'provider': 'codex', 'account': 'hrm'},
        'modes': <String, dynamic>{},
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
