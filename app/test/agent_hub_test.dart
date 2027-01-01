// The Agent Hub lists a device's rules, memories, guides, MCP servers, credential names and sessions, opens Markdown in the shared viewer, and the viewer renders task lists, front matter and an outline.
import 'package:covey/features/chat/agent_hub.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/hub_secrets.dart';
import 'package:covey/features/chat/markdown.dart';
import 'package:covey/features/markdown_viewer.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _HubClient extends ChatClient {
  _HubClient() : super('/nonexistent/chat.sock');
  final calls = <String>[];
  bool migrated = false;

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    calls.add('$method ${host ?? ''}$path ${query?['path'] ?? ''}'.trim());
    if (path == '/hub') {
      return {
        'home': '/home/u',
        'rules': [
          {
            'name': 'AGENTS.md',
            'path': '/home/u/AGENTS.md',
            'size': 900,
            'updated': 1,
          },
        ],
        'memories': [
          {
            'name': 'MEMORIES.md',
            'path': '/home/u/AGENTSMD/MEMORIES.md',
            'size': 900,
            'updated': 1,
          },
        ],
        'guides': [
          {
            'name': 'flutter.md',
            'path': '/home/u/AGENTSMD/flutter.md',
            'size': 900,
            'updated': 1,
          },
          {
            'name': 'network-data.md',
            'path': '/home/u/AGENTSMD/network-data.md',
            'size': 900,
            'updated': 1,
          },
        ],
        'sessions': [
          {
            'slug': 'server-update',
            'path': '/home/u/@TempAgentSessions/server-update',
            'updated': 1,
            'next': 'verify the backup',
            'files': [
              {
                'name': 'PROGRESS.md',
                'path': '/home/u/@TempAgentSessions/server-update/PROGRESS.md',
                'size': 10,
                'updated': 1,
              },
            ],
          },
        ],
        'mcp': [
          {
            'agent': 'Claude Code',
            'name': 'appwrite',
            'kind': 'stdio',
            'target': 'mcp-appwrite',
          },
          {
            'agent': 'Codex',
            'name': 'appwrite',
            'kind': 'stdio',
            'target': 'mcp-appwrite',
          },
        ],
        'credentials': [
          {
            'name': 'ssh-creds/dev@192.0.2.14_2222',
            'kind': 'ssh',
            'user': 'dev',
            'host': '192.0.2.14',
            'port': '2222',
            'updated': 1,
          },
          {'name': 'cloudflare/dns-api-token', 'kind': 'token', 'updated': 1},
        ],
        'warnings': ['Readable by other users: cloudflare/dns-api-token'],
        'migration': {
          'migrated': migrated,
          'hub': '/home/u/.afzl-covey',
          if (!migrated) 'old_paths': ['/home/u/AGENTS.md'],
          'links': [
            {
              'agent': 'Codex',
              'path': '/home/u/.codex/AGENTS.md',
              'kind': 'symlink',
              'state': migrated ? 'ok' : 'old',
            },
          ],
        },
      };
    }
    if (path == '/hub/migrate' && method == 'GET') {
      return {
        'hub': '/home/u/.afzl-covey',
        'files': 4,
        'bytes': 4096,
        'moves': [
          {'kind': 'rules', 'from': '/home/u/AGENTS.md'},
          {'kind': 'memories', 'from': '/home/u/AGENTSMD/MEMORIES.md'},
          {'kind': 'guides', 'from': '/home/u/AGENTSMD/flutter.md'},
          {'kind': 'sessions', 'from': '/home/u/@TempAgentSessions/s/P.md'},
        ],
        'links': [
          {
            'agent': 'Codex',
            'kind': 'symlink',
            'state': 'old',
            'want': '../.afzl-covey/AGENTS.md',
          },
          {
            'agent': 'Claude Code',
            'kind': 'import',
            'state': 'old',
            'want': '@~/.afzl-covey/AGENTS.md',
          },
        ],
        'plaintext': ['/home/u/.config/agent-secrets'],
      };
    }
    if (path == '/hub/migrate' && method == 'POST') {
      migrated = true;
      return {'rollback': 'r1', 'scan': {}};
    }
    if (path == '/hub/file') {
      return {
        'path': query?['path'],
        'text': '# Flutter\n\n- [x] analyze\n- [ ] test\n\n## Launch\n\nUse `guides/x.md`.\n',
        'truncated': false,
      };
    }
    throw StateError('unexpected $method $path');
  }
}

void main() {
  mcpTests();
  test('task items, front matter and the outline parse', () {
    final blocks = parseMarkdown(
      '---\ntitle: Notes\n---\n# One\n- [x] done\n- [ ] open\n## Two\n',
    );
    expect(blocks.first, isA<MdFrontMatter>());
    final list = blocks.whereType<MdList>().single;
    expect(list.items.map((i) => (i.text, i.checked)), [
      ('done', true),
      ('open', false),
    ]);
    expect(markdownOutline(blocks).map((h) => h.$3), ['One', 'Two']);
    expect(isMarkdownPath('docs/AGENT_HUB_PLAN.md'), isTrue);
    expect(isMarkdownPath('not a path.md'), isFalse);
  });

  testWidgets('the viewer shows rendered text, an outline and the source', (
    tester,
  ) async {
    final opened = <String>[];
    await tester.pumpWidget(
      MaterialApp(
        home: MarkdownViewerScreen(
          title: 'flutter.md',
          load: () async => (
            text: '# Flutter\n\n- [x] analyze\n\n## Launch\n\nSee `guides/x.md`.\n',
            truncated: true,
          ),
          onOpenPath: opened.add,
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.byIcon(Icons.check_box), findsOneWidget);
    expect(find.textContaining('preview limit'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('md-outline-button')));
    await tester.pumpAndSettle();
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('md-outline')),
        matching: find.text('Launch'),
      ),
      findsOneWidget,
    );
    await tester.tap(
      find.descendant(
        of: find.byKey(const ValueKey('md-outline')),
        matching: find.text('Launch'),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('md-source-toggle')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('md-source')), findsOneWidget);
  });

  testWidgets(
    'the viewer edits and saves a hub file, and asks before discarding',
    (tester) async {
      var text = '# Memories\n- old\n';
      final saved = <String>[];
      await tester.pumpWidget(
        MaterialApp(
          home: MarkdownViewerScreen(
            title: 'MEMORIES.md',
            load: () async => (text: text, truncated: false),
            onSave: (t) async {
              saved.add(t);
              text = t;
            },
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('md-edit')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('md-outline-button')), findsNothing);
      await tester.enterText(
        find.byKey(const ValueKey('md-editor')),
        '# Memories\n- old\n- new\n',
      );
      // Cancel with changes asks first; Keep editing stays.
      await tester.tap(find.byKey(const ValueKey('md-cancel')));
      await tester.pumpAndSettle();
      expect(find.text('Discard your changes?'), findsOneWidget);
      await tester.tap(find.text('Keep editing'));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('md-save')));
      await tester.pumpAndSettle();
      expect(saved, ['# Memories\n- old\n- new\n']);
      expect(find.byKey(const ValueKey('md-editor')), findsNothing);
      expect(find.text('new'), findsOneWidget);
    },
  );

  testWidgets('no Edit for a cut-short or read-only file', (tester) async {
    await tester.pumpWidget(
      MaterialApp(
        home: MarkdownViewerScreen(
          title: 'big.md',
          load: () async => (text: 'x', truncated: true),
          onSave: (_) async {},
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('md-edit')), findsNothing);
  });

  testWidgets(
    'MarkdownView inline code uses translucent background so text selection remains visible',
    (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SelectionArea(
              child: MarkdownViewerScreen(
                title: 'note.md',
                load: () async => (
                  text: '`dubai` is configured as a Hub (`role: "cloud"`, `backup: probook`).',
                  truncated: false,
                ),
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      final richTexts = tester.widgetList<RichText>(find.byType(RichText));
      var foundInlineCode = false;
      void walk(InlineSpan span) {
        if (span is TextSpan) {
          if (span.text == 'dubai' && span.style?.backgroundColor != null) {
            foundInlineCode = true;
            expect(span.style!.backgroundColor!.a, lessThan(1.0));
          }
          for (final c in span.children ?? const <InlineSpan>[]) {
            walk(c);
          }
        }
      }

      for (final rt in richTexts) {
        walk(rt.text);
      }
      expect(foundInlineCode, isTrue);
    },
  );

  testWidgets(
    'phone: sections with counts, warnings, credentials and a guide',
    (tester) async {
      tester.view.physicalSize = const Size(393, 800);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _HubClient();
      await tester.pumpWidget(
        MaterialApp(
          home: AgentHubScreen(
            client: client,
            hosts: const [
              ChatHost(null, 'This device'),
              ChatHost('lap', 'laptop'),
            ],
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('hub-warnings')), findsOneWidget);
      expect(find.text('1 SSH · 1 other · not encrypted'), findsOneWidget);
      expect(
        find.text('server-update · next: verify the backup'),
        findsOneWidget,
      );

      await tester.tap(find.byKey(const ValueKey('hub-section-credentials')));
      await tester.pumpAndSettle();
      expect(find.text('Stored as plain files'), findsOneWidget);
      expect(find.byKey(const ValueKey('hub-setup')), findsOneWidget);
      expect(find.text('dev@192.0.2.14:2222'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('hub-kind-token')));
      await tester.pumpAndSettle();
      expect(find.text('dev@192.0.2.14:2222'), findsNothing);
      await tester.tap(find.byKey(const ValueKey('hub-kind-ssh')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('dev@192.0.2.14:2222'));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('hub-copy-ssh')), findsOneWidget);
      expect(
        sshCommand({'user': 'dev', 'host': '192.0.2.14', 'port': '2222'}),
        'ssh -p 2222 dev@192.0.2.14',
      );
      await tester.tapAt(const Offset(200, 40));
      await tester.pumpAndSettle();
      await tester.pageBack();
      await tester.pumpAndSettle();

      // Rules is one file: it opens straight in the viewer.
      await tester.tap(find.byKey(const ValueKey('hub-section-rules')));
      await tester.pumpAndSettle();
      expect(find.byType(MarkdownViewerScreen), findsOneWidget);
      expect(client.calls, contains('GET /hub/file /home/u/AGENTS.md'));
      await tester.pageBack();
      await tester.pumpAndSettle();

      // Another device's hub.
      await tester.tap(find.byKey(const ValueKey('hub-host-lap')));
      await tester.pumpAndSettle();
      expect(client.calls, contains('GET lap/hub'));
    },
  );

  testWidgets('move into one folder: review, then move (no undo)', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(393, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _HubClient();
    await tester.pumpWidget(
      MaterialApp(
        home: AgentHubScreen(
          client: client,
          hosts: const [ChatHost(null, 'This device')],
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('hub-migration')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('hub-migration-review')));
    await tester.pumpAndSettle();
    expect(find.text('Move into ~/.afzl-covey'), findsOneWidget);
    expect(find.text('Session files · 1'), findsOneWidget);
    expect(find.text('imports @~/.afzl-covey/AGENTS.md'), findsOneWidget);
    expect(
      find.textContaining('Credentials in ~/.config/agent-secrets'),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('hub-migrate-move')));
    await tester.pumpAndSettle();
    expect(client.calls, contains('POST /hub/migrate'));
    // Moved: nothing left to say, and no Undo anywhere.
    expect(find.byKey(const ValueKey('hub-migration')), findsNothing);
    expect(find.text('Undo'), findsNothing);
  });

  testWidgets('wide: rail, list and the guide beside it', (tester) async {
    tester.view.physicalSize = const Size(1300, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(
      MaterialApp(
        home: AgentHubScreen(
          client: _HubClient(),
          hosts: const [ChatHost(null, 'This device')],
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('hub-section-guides')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('hub-item-network-data.md')));
    await tester.pumpAndSettle();
    expect(
      find.byKey(const ValueKey('hub-md-/home/u/AGENTSMD/network-data.md')),
      findsOneWidget,
    );
    expect(find.text('Launch'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('hub-section-mcp')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('hub-mcp-detail')), findsOneWidget);
    expect(find.text('Codex'), findsWidgets);
  });

  testWidgets('a terminal unlocked with covey secret shell shows and locks', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(393, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _StoreClient()..terminals = 1;
    await tester.pumpWidget(
      MaterialApp(
        home: AgentHubScreen(
          client: client,
          hosts: const [ChatHost(null, 'This device')],
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('hub-section-credentials')));
    await tester.pumpAndSettle();
    expect(find.textContaining('1 terminal unlocked'), findsOneWidget);
    expect(find.textContaining('Agents ask for your PIN'), findsNothing);
    expect(find.byTooltip('Lock now'), findsOneWidget);
  });

  testWidgets('encrypted store: locked list, Reveal behind the PIN', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(393, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _StoreClient();
    await tester.pumpWidget(
      MaterialApp(
        home: AgentHubScreen(
          client: client,
          hosts: const [ChatHost(null, 'This device')],
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('1 SSH · 1 other · locked'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('hub-section-credentials')));
    await tester.pumpAndSettle();
    expect(find.text('Encrypted · locked'), findsOneWidget);
    expect(find.textContaining('Agents ask for your PIN'), findsOneWidget);
    await tester.tap(find.text('gymfi/appwrite/api-key'));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('hub-store-detail')), findsOneWidget);
    expect(find.textContaining('••••••••'), findsOneWidget);
    expect(
      find.text('covey secret get gymfi/appwrite/api-key'),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('hub-reveal')));
    await tester.pumpAndSettle();
    // Locked: the PIN sheet opens with durations.
    expect(find.byKey(const ValueKey('hub-for-60')), findsOneWidget);
    await tester.enterText(find.byKey(const ValueKey('hub-pin')), '111111');
    await tester.tap(find.byKey(const ValueKey('hub-pin-go')));
    await tester.pumpAndSettle();
    expect(find.text('Wrong PIN'), findsOneWidget);
    await tester.enterText(find.byKey(const ValueKey('hub-pin')), '246810');
    await tester.tap(find.byKey(const ValueKey('hub-pin-go')));
    await tester.pumpAndSettle();
    expect(find.text('APPWRITE-KEY'), findsOneWidget);
    expect(client.unlocks.last, {'pin': '246810', 'minutes': 5});
  });

  testWidgets('Manage can unlock a laptop from the Agent Hub for a time', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _StoreClient()..remoteManage = true;
    await tester.pumpWidget(
      MaterialApp(
        home: AgentHubScreen(
          client: client,
          host: 'laptop',
          hosts: const [
            ChatHost(null, 'This device'),
            ChatHost('laptop', 'Laptop'),
          ],
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('hub-section-credentials')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('hub-lock-toggle')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('hub-for-0')), findsNothing);
    await tester.enterText(find.byKey(const ValueKey('hub-pin')), '246810');
    await tester.tap(find.byKey(const ValueKey('hub-pin-go')));
    await tester.pumpAndSettle();
    expect(client.calls, contains('POST laptop/hub/store/unlock'));
    expect(client.unlocks.single, {'pin': '246810', 'minutes': 60});
    expect(tester.takeException(), isNull);
  });

  testWidgets('set-up wizard: PIN twice, recovery key typed back, import', (
    tester,
  ) async {
    final client = _StoreClient()..exists = false;
    await tester.pumpWidget(
      MaterialApp(
        home: HubSetupScreen(
          client: client,
          host: null,
          hostName: 'laptop',
          importFrom: '/home/u/.config/agent-secrets',
          importCount: 2,
        ),
      ),
    );
    await tester.enterText(
      find.byKey(const ValueKey('hub-setup-pin')),
      '246810',
    );
    await tester.enterText(
      find.byKey(const ValueKey('hub-setup-again')),
      '246811',
    );
    await tester.tap(find.byKey(const ValueKey('hub-setup-next')));
    await tester.pumpAndSettle();
    expect(find.text('The two PINs differ'), findsOneWidget);
    await tester.enterText(
      find.byKey(const ValueKey('hub-setup-again')),
      '246810',
    );
    await tester.tap(find.byKey(const ValueKey('hub-setup-next')));
    await tester.pumpAndSettle();
    expect(
      find.text('ABCD-EFGH-IJKL-MNOP-\nQRST-UVWX-YZ23-4567'),
      findsOneWidget,
    );
    final next = find.byKey(const ValueKey('hub-recovery-next'));
    expect(tester.widget<FilledButton>(next).onPressed, isNull);
    await tester.enterText(
      find.byKey(const ValueKey('hub-recovery-typed')),
      'abcd efgh ijkl mnop qrst uvwx yz23 4567',
    );
    await tester.pump();
    await tester.tap(next);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('hub-import')));
    await tester.pumpAndSettle();
    expect(find.textContaining('2 imported'), findsOneWidget);
    expect(client.calls, contains('POST /hub/secrets/import'));
  });

  testWidgets('a chat waiting for the PIN sends it for its own chat', (
    tester,
  ) async {
    final client = _StoreClient();
    late BuildContext ctx;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (c) {
              ctx = c;
              return SecretWaitCard(
                wait: const {
                  'name': 'cf/token',
                  'device': 'vivo-id',
                  'device_name': 'Vivo',
                },
                agent: 'Codex',
                onEnter: () => unlockHubChat(
                  ctx,
                  client: client,
                  host: 'lap',
                  hostName: 'ProBook',
                  chat: 'c1',
                  device: 'vivo-id',
                  deviceName: 'Vivo',
                  need: 'cf/token',
                ),
              );
            },
          ),
        ),
      ),
    );
    expect(find.text('Codex needs a credential'), findsOneWidget);
    expect(find.text('cf/token on Vivo'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('chat-secret-pin')));
    await tester.pumpAndSettle();
    expect(
      find.textContaining('Enter the Agent Hub PIN for Vivo'),
      findsOneWidget,
    );
    expect(find.byKey(const ValueKey('hub-for-60')), findsNothing);
    await tester.enterText(find.byKey(const ValueKey('hub-pin')), '246810');
    await tester.tap(find.byKey(const ValueKey('hub-pin-go')));
    await tester.pumpAndSettle();
    expect(client.unlocks.last, {'pin': '246810', 'device': 'vivo-id'});
    expect(client.calls, contains('POST lap/sessions/c1/credentials'));
  });

  testWidgets('a credential the Hub lacks is added by name from the chat', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _StoreClient();
    late BuildContext ctx;
    const name = 'ssh-creds/dev@192.0.2.14_2222';
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (c) {
              ctx = c;
              return SecretWaitCard(
                wait: const {'name': name, 'add': true},
                agent: 'Codex',
                onEnter: () => showCredentialEditor(
                  ctx,
                  client: client,
                  host: null,
                  initialName: name,
                  initialKind: credentialKindFor(name),
                  fixedName: true,
                ),
              );
            },
          ),
        ),
      ),
    );
    expect(find.text('Codex needs a new credential'), findsOneWidget);
    expect(find.text('Enter PIN'), findsNothing);
    await tester.tap(find.text('Add'));
    await tester.pumpAndSettle();
    final nameField = tester.widget<TextField>(
      find.byKey(const ValueKey('hub-edit-name')),
    );
    expect(nameField.controller!.text, name);
    expect(nameField.readOnly, isTrue);
    expect(find.text('192.0.2.14'), findsOneWidget); // filled from the name
    await tester.enterText(
      find.byKey(const ValueKey('hub-edit-value')),
      'fixture',
    );
    await tester.tap(find.byKey(const ValueKey('hub-edit-save')));
    await tester.pumpAndSettle();
    expect(client.saved.single, {
      'name': name,
      'kind': 'ssh',
      'host': '192.0.2.14',
      'port': '2222',
      'user': 'dev',
    });
    expect(tester.takeException(), isNull);
  });

  test('the kind of a credential follows from its name', () {
    expect(credentialKindFor('ssh-creds/a@b'), 'ssh');
    expect(credentialKindFor('servers/a@b_22'), 'ssh');
    expect(credentialKindFor('gymfi/prod.env'), 'env');
    expect(credentialKindFor('cf/token'), 'token');
  });

  test('ssh passwords and binary values', () {
    expect(sshPasswordOf('pw\n'), 'pw');
    expect(sshPasswordOf('user: a\npassword: p2'), 'p2');
    expect(secretText([0x61, 0, 0x62]), isNull);
    expect(secretText('héllo'.codeUnits.map((c) => c & 0xff).toList()), isNull);
  });
}

class _StoreClient extends _HubClient {
  bool exists = true;
  bool open = false;
  bool remoteManage = false;
  int terminals = 0;
  final unlocks = <Map>[];
  final saved = <Map>[];

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    switch (path) {
      case '/hub':
        final hub = Map<String, dynamic>.from(
          await super.request(method, host, path) as Map,
        );
        hub['store'] = {
          'exists': exists,
          'unlocked': open,
          'count': 2,
          'terminals': terminals,
        };
        hub['can_unlock_store'] = remoteManage;
        return hub;
      case '/hub/secrets':
        calls.add('$method ${host ?? ''}$path');
        return {
          'entries': [
            {
              'name': 'ssh-creds/dev@192.0.2.14_2222',
              'kind': 'ssh',
              'user': 'dev',
              'host': '192.0.2.14',
              'port': '2222',
              'size': 8,
            },
            {'name': 'gymfi/appwrite/api-key', 'kind': 'token', 'size': 12},
          ],
          'leases': [],
        };
      case '/hub/secrets/item' when method == 'POST':
        saved.add((body as Map)['entry'] as Map);
        return {'status': 'ok'};
      case '/hub/secrets/item' when method == 'GET':
        if (!open) throw ChatError('hub_locked', 'locked');
        return {
          'entry': {'name': query?['name'], 'kind': 'token'},
          'value': 'QVBQV1JJVEUtS0VZ', // APPWRITE-KEY
        };
      case '/sessions/c1/credentials':
      case '/hub/store/unlock':
        calls.add('$method ${host ?? ''}$path');
        final b = Map<String, dynamic>.from(body as Map);
        unlocks.add(b);
        if (b['pin'] != '246810') throw ChatError('wrong_pin', 'wrong PIN');
        open = true;
        return {'status': {}};
      case '/hub/store/setup':
        return {'recovery_key': 'ABCD-EFGH-IJKL-MNOP-QRST-UVWX-YZ23-4567'};
      case '/hub/secrets/import':
        calls.add('$method ${host ?? ''}$path');
        return {
          'added': ['a', 'b'],
          'skipped': [],
        };
    }
    return super.request(method, host, path, body: body, query: query);
  }
}

class _McpClient extends _HubClient {
  final agents = <String, bool>{'claude': true, 'codex': false};
  bool applied = false;

  Map<String, dynamic> get state => {
    'editable': true,
    'path': '/home/u/.afzl-covey/mcp/servers.json',
    'registry': {
      'version': 1,
      'servers': {
        'flutter': {
          'command': 'dart',
          'args': ['mcp-server'],
          'env': {'APPWRITE_API_KEY': '••••••'},
          'agents': Map<String, bool>.from(agents),
        },
      },
    },
    'plan': {
      'targets': [
        {
          'id': 'claude',
          'label': 'Claude Code',
          'path': '/home/u/.claude.json',
        },
        {'id': 'codex', 'label': 'Codex', 'path': '/home/u/.codex/config.toml'},
      ],
      'changes': [
        if (agents['codex'] == true && !applied)
          {
            'target': 'codex',
            'label': 'Codex',
            'server': 'flutter',
            'op': 'add',
          },
      ],
      'unmanaged': [],
      'inline': {
        'flutter': ['APPWRITE_API_KEY'],
      },
    },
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
    switch (path) {
      case '/hub/mcp':
        return state;
      case '/hub/mcp/agent':
        calls.add('$method $path');
        final b = body as Map;
        agents['${b['target']}'] = b['on'] == true;
        applied = false;
        return state;
      case '/hub/mcp/apply':
        calls.add('$method $path');
        applied = true;
        return {
          'written': ['codex'],
          'changes': [],
        };
    }
    return super.request(method, host, path, body: body, query: query);
  }
}

void mcpTests() {
  testWidgets('MCP registry: switch an agent on, review, apply', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(393, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _McpClient();
    await tester.pumpWidget(
      MaterialApp(
        home: AgentHubScreen(
          client: client,
          hosts: const [ChatHost(null, 'This device')],
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('hub-section-mcp')));
    await tester.pumpAndSettle();
    expect(find.text('Every agent config matches the hub'), findsOneWidget);
    expect(find.text('Claude Code · dart'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('hub-item-flutter')));
    await tester.pumpAndSettle();
    expect(find.text('dart mcp-server'), findsOneWidget);
    expect(
      find.textContaining('APPWRITE_API_KEY stays in each agent'),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('hub-mcp-agent-codex')));
    await tester.pumpAndSettle();
    expect(client.calls, contains('POST /hub/mcp/agent'));
    expect(find.text('Added at the next apply'), findsOneWidget);
    // Close the sheet: the strip now offers the review.
    await tester.tapAt(const Offset(200, 40));
    await tester.pumpAndSettle();
    expect(find.text('1 change to write into agent configs'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('hub-mcp-review')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('hub-mcp-apply-sheet')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('hub-mcp-apply')));
    await tester.pumpAndSettle();
    expect(client.calls, contains('POST /hub/mcp/apply'));
    expect(find.text('Updated Codex'), findsOneWidget);
    expect(find.text('Every agent config matches the hub'), findsOneWidget);
  });
}
