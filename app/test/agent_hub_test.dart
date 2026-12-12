// The Agent Hub lists a device's rules, memories, guides, MCP servers, credential names and sessions, opens Markdown in the shared viewer, and the viewer renders task lists, front matter and an outline.
import 'package:covey/features/chat/agent_hub.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/markdown.dart';
import 'package:covey/features/markdown_viewer.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _HubClient extends ChatClient {
  _HubClient() : super('/nonexistent/chat.sock');
  final calls = <String>[];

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
      };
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
      expect(find.text('1 SSH · 1 other'), findsOneWidget);
      expect(
        find.text('server-update · next: verify the backup'),
        findsOneWidget,
      );

      await tester.tap(find.byKey(const ValueKey('hub-section-credentials')));
      await tester.pumpAndSettle();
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
}
