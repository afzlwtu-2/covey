import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_list.dart';
import 'package:covey/features/chat/folder_chat_tile.dart';
import 'package:covey/features/chat/project_inspect_sheet.dart';
import 'package:covey/features/chat/projects_screen.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _NoopCore extends LocalCore {
  @override
  Future<dynamic> run(List<String> args, {String? input}) async =>
      const <String, dynamic>{};
}

class _FakeInspectClient extends ChatClient {
  _FakeInspectClient() : super('/nonexistent/chat.sock');

  Map<String, dynamic>? lastCheckout;

  @override
  Future<Map<String, dynamic>> inspectProject(
    String? host,
    String path,
  ) async => {
    'path': path,
    'name': 'covey',
    'home_relative': '@Projects/mine/covey',
    'projects_relative': 'mine/covey',
    'can_borrow': true,
    'has_git': true,
    'git_branch': 'main',
    'docs': [
      {'name': 'AGENTS.md', 'relative': 'AGENTS.md', 'size': 4096},
      {'name': 'agents/INDEX.md', 'relative': 'agents/INDEX.md', 'size': 2048},
      {'name': 'PROGRESS.md', 'relative': 'PROGRESS.md', 'size': 8192},
      {'name': 'HANDOFF.md', 'relative': 'HANDOFF.md', 'size': 1024},
    ],
    'stacks': [
      {
        'kind': 'go',
        'label': 'Go',
        'subpath': '.',
        'manifest': 'go.mod',
        'name': 'covey',
        'toolchain': {'go': '1.24'},
        'deps': [
          {'name': 'github.com/cespare/xxhash/v2', 'version': 'v2.3.0'},
        ],
      },
      {
        'kind': 'android',
        'label': 'Android / Gradle',
        'subpath': 'app/android',
        'manifest': 'app/android/build.gradle.kts',
        'toolchain': {
          'compileSdk': '36',
          'ndk': '28.2.13676358',
          'gradle': '9.5.0',
        },
        'deps': [
          {'name': 'androidx.core:core-ktx', 'version': '1.15.0'},
        ],
      },
    ],
    'env_files': [
      {
        'relative': '.env',
        'kind': 'env',
        'size': 256,
        'included': true,
        'redactable': true,
      },
      {
        'relative': 'app/android/key.properties',
        'kind': 'signing_config',
        'size': 180,
        'included': true,
        'external_ref': '/home/afzl/release.jks',
        'external_ok': true,
        'warning': 'storeFile points outside project (release.jks)',
      },
    ],
    'borrow_options': [
      {
        'id': 'git:.git',
        'path': '.git',
        'label': '.git history (main)',
        'category': 'git',
        'bytes': 5242880,
        'files': 120,
        'default_include': true,
      },
      {
        'id': 'ext:/home/afzl/release.jks',
        'path': '/home/afzl/release.jks',
        'label': 'Release keystore (release.jks)',
        'category': 'external_credential',
        'bytes': 4096,
        'files': 1,
        'default_include': true,
        'warning':
            'Referenced by app/android/key.properties outside this folder',
      },
      {
        'id': 'pkg:web/node_modules',
        'path': 'web/node_modules',
        'label': 'web/node_modules (Node packages)',
        'category': 'packages',
        'bytes': 20971520,
        'files': 800,
        'default_include': false,
      },
      {
        'id': 'gen:app/build',
        'path': 'app/build',
        'label': 'app/build (generated)',
        'category': 'generated',
        'bytes': 52428800,
        'files': 450,
        'default_include': false,
      },
    ],
    'readiness': [
      {
        'severity': 'warn',
        'title': 'Android toolchain pins (app/android)',
        'detail': 'compileSdk 36 · NDK 28.2.13676358 · Gradle 9.5.0',
      },
    ],
    'loan': {'status': 'none'},
  };

  @override
  Future<Map<String, dynamic>> checkoutProject(
    String peer,
    String relative,
    List<String> secrets, {
    String? homeRelative,
    Map<String, dynamic>? options,
    String? targetHost,
  }) async {
    lastCheckout = {
      'peer': peer,
      'relative': relative,
      'secret_files': secrets,
      'home_relative': homeRelative,
      'options': options,
      'target_host': targetHost,
    };
    return {'id': 'loan1', 'status': 'borrowed'};
  }

  @override
  Future<List<Map>> projects([String? host]) async {
    if (host == 'laptop-id') {
      return [
        {
          'name': '@Firmawares',
          'relative': '@Firmawares',
          'path': '/home/afzl/@Projects/@Firmawares',
          'workspace': '@Firmawares',
          'is_workspace': true,
          'has_gitignore': false,
        },
        {
          'name': 'vivo-rom',
          'relative': '@Firmawares/vivo-rom',
          'path': '/home/afzl/@Projects/@Firmawares/vivo-rom',
          'workspace': '@Firmawares',
          'has_gitignore': true,
        },
        {
          'name': 'plain-notes',
          'relative': '@Firmawares/plain-notes',
          'path': '/home/afzl/@Projects/@Firmawares/plain-notes',
          'workspace': '@Firmawares',
          'has_gitignore': false,
        },
        {
          'name': 'covey',
          'relative': 'mine/covey',
          'path': '/home/afzl/@Projects/mine/covey',
          'workspace': 'mine',
          'has_gitignore': true,
        },
        {
          'name': 'app',
          'relative': 'mine/covey/app',
          'path': '/home/afzl/@Projects/mine/covey/app',
          'workspace': 'mine',
          'has_gitignore': true,
          'is_subproject': true,
          'parent_relative': 'mine/covey',
        },
        {
          'name': 'locked-repo',
          'relative': 'mine/locked-repo',
          'path': '/home/afzl/@Projects/mine/locked-repo',
          'workspace': 'mine',
          'has_gitignore': true,
          'status': 'lent',
          'lent_to': 'Vivo V50',
        },
      ];
    }
    return const [];
  }

  @override
  Future<Map<String, dynamic>> overview([String? host]) async => {
    'home': '/home/afzl',
    'mode': 'unattended',
    'sessions': [
      {
        'id': 'c1',
        'title': 'Fix status',
        'provider': 'agy',
        'status': 'idle',
        'cwd': '/home/afzl/@Projects/mine/covey',
        'created': 1700000000000,
        'updated': 1700000001000,
      },
    ],
    'projects': [
      {
        'name': '@Firmawares',
        'relative': '@Firmawares',
        'path': '/home/afzl/@Projects/@Firmawares',
        'workspace': '@Firmawares',
        'is_workspace': true,
      },
      {
        'name': 'vivo-rom',
        'relative': '@Firmawares/vivo-rom',
        'path': '/home/afzl/@Projects/@Firmawares/vivo-rom',
        'workspace': '@Firmawares',
        'has_gitignore': true,
      },
      {
        'name': '@Lab',
        'relative': '@Firmawares/@Lab',
        'path': '/home/afzl/@Projects/@Firmawares/@Lab',
        'workspace': '@Firmawares/@Lab',
        'is_workspace': true,
      },
      {
        'name': 'covey',
        'relative': 'mine/covey',
        'path': '/home/afzl/@Projects/mine/covey',
        'workspace': 'mine',
        'has_gitignore': true,
      },
      {
        'name': 'app',
        'relative': 'mine/covey/app',
        'path': '/home/afzl/@Projects/mine/covey/app',
        'workspace': 'mine',
        'has_gitignore': true,
        'is_subproject': true,
        'parent_relative': 'mine/covey',
      },
    ],
    // An older Covey also sent plain folders and deeper @ folders; neither is a workspace.
    'project_workspaces': [
      '@Firmawares',
      '@Firmawares/@Lab',
      'mine',
      'gymfi/@BE',
    ],
  };

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 30),
  }) async {
    if (method == 'GET' && path == '') {
      return await overview(host);
    }
    if (method == 'GET' && path == '/quota') {
      return {'accounts': const <Object>[]};
    }
    if (method == 'GET' && path == '/snapshot') {
      return null;
    }
    return const <String, dynamic>{};
  }

  @override
  Future<ChatSnapshot?> snapshot() async => null;
}

void main() {
  testWidgets(
    'ProjectInspectSheet shows docs, multi-framework deps, env warnings, and borrow options at 360 dp',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final client = _FakeInspectClient();
      addTearDown(client.close);

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ProjectInspectSheet(
              client: client,
              hostId: 'laptop-id',
              hostName: 'probook-450-g9',
              folderPath: '/home/afzl/@Projects/mine/covey',
              localHostId: 'poco-id',
              peers: const [
                ChatHost(null, 'This device'),
                ChatHost('laptop-id', 'probook-450-g9'),
              ],
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // Tab 1: Docs & Env
      expect(find.text('AGENTS.md'), findsOneWidget);
      expect(find.text('agents/INDEX.md'), findsOneWidget);
      expect(find.text('PROGRESS.md'), findsOneWidget);
      expect(find.text('HANDOFF.md'), findsOneWidget);
      expect(find.text('.env'), findsOneWidget);
      expect(find.text('app/android/key.properties'), findsOneWidget);

      // Tab 2: Dependencies
      await tester.tap(find.byKey(const ValueKey('inspect-tab-deps')));
      await tester.pumpAndSettle();
      expect(find.text('Go · covey'), findsOneWidget);
      expect(find.text('Android / Gradle'), findsOneWidget);

      // Tab 3: Borrow & Offline
      await tester.tap(find.byKey(const ValueKey('inspect-tab-borrow')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Android toolchain pins'), findsOneWidget);
      expect(find.text('.git history (main)'), findsOneWidget);
      expect(find.text('Release keystore (release.jks)'), findsOneWidget);

      // Opt into web/node_modules while keeping generated app/build unchecked, then borrow.
      await tester.scrollUntilVisible(
        find.byKey(const ValueKey('project-borrow-submit')),
        200,
        scrollable: find.byType(Scrollable).last,
      );
      await tester.tap(find.text('web/node_modules (Node packages)'));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('project-borrow-submit')));
      await tester.pumpAndSettle();

      expect(client.lastCheckout, isNotNull);
      expect(client.lastCheckout!['peer'], 'laptop-id');
      expect(client.lastCheckout!['target_host'], isNull);
      expect(client.lastCheckout!['relative'], 'mine/covey');
      final opts = client.lastCheckout!['options'] as Map<String, dynamic>;
      expect(opts['include_git'], isTrue);
      expect(opts['include_paths'], ['web/node_modules']);
      expect(opts['include_external_refs'], ['/home/afzl/release.jks']);
    },
  );

  testWidgets(
    'Lent FolderChatTile is locked and opens inspector instead of chat',
    (tester) async {
      var tappedChat = false;
      var tappedInspect = false;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: FolderChatTile(
              tileKey: const ValueKey('project-covey'),
              inspectKey: const ValueKey('project-inspect-covey'),
              folderName: 'covey',
              fullPath: '/home/afzl/@Projects/mine/covey',
              summary: const FolderChatSummary(
                lastChatTitle: 'Fix status',
                lastChatProvider: 'agy',
                lastChatWorking: false,
                lastRunMs: 0,
                lastChatTotalMs: 0,
                allChatsTotalMs: 0,
                lastWorkedMs: 0,
                workingCount: 0,
                waitingCount: 0,
                chatCount: 2,
              ),
              now: DateTime(2026, 12, 15, 16),
              loanStatus: 'lent',
              loanPeerName: 'POCO X6 Pro 5G',
              onTap: () => tappedChat = true,
              onNewChat: () => tappedChat = true,
              onOpenList: () => tappedChat = true,
              onInspect: () => tappedInspect = true,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Lent'), findsOneWidget);
      expect(
        find.textContaining('Locked · Lent to POCO X6 Pro 5G'),
        findsOneWidget,
      );
      expect(find.byIcon(Icons.add), findsNothing);
      expect(find.byIcon(Icons.chevron_right), findsNothing);

      await tester.tap(find.byKey(const ValueKey('project-covey')));
      await tester.pumpAndSettle();
      expect(tappedChat, isFalse);
      expect(tappedInspect, isTrue);
    },
  );

  testWidgets(
    'Local ProjectInspectSheet does not default to pushing to a peer device',
    (tester) async {
      final client = _FakeInspectClient();
      addTearDown(client.close);

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ProjectInspectSheet(
              client: client,
              hostId: null,
              hostName: 'This device',
              folderPath: '/home/afzl/@Projects/mine/covey',
              peers: const [
                ChatHost(null, 'This device'),
                ChatHost('poco-id', 'POCO X6 Pro 5G'),
              ],
              initialTab: 2,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(
        find.text('Ready to be borrowed from another device'),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('project-borrow-submit')), findsNothing);
      expect(find.textContaining('POCO X6 Pro 5G'), findsNothing);
    },
  );

  testWidgets(
    'ProjectsScreen borrowMode browses lending device .gitignore projects and @ workspaces',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final client = _FakeInspectClient();
      addTearDown(client.close);

      await tester.pumpWidget(
        MaterialApp(
          home: ProjectsScreen(
            client: client,
            borrowMode: true,
            peers: const [
              ChatHost(null, 'This device'),
              ChatHost('laptop-id', 'probook-450-g9'),
            ],
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Borrow project'), findsOneWidget);
      // .gitignore filter is ON by default; sub-projects are OFF by default.
      expect(find.text('vivo-rom'), findsOneWidget);
      expect(find.text('covey'), findsOneWidget);
      expect(find.text('plain-notes'), findsNothing);
      expect(find.text('app'), findsNothing);
      // Lent project shows locked state instead of Borrow button.
      expect(find.text('locked-repo'), findsOneWidget);
      expect(find.text('Lent'), findsOneWidget);

      // Filter by the @Firmawares workspace chip (shown without its @).
      await tester.ensureVisible(find.text('Firmawares'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Firmawares'));
      await tester.pumpAndSettle();
      expect(find.text('vivo-rom'), findsOneWidget);
      expect(find.text('covey'), findsNothing);

      // Clear workspace filter and enable Sub-projects chip.
      await tester.ensureVisible(find.text('Firmawares'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Firmawares'));
      await tester.pumpAndSettle();
      await tester.ensureVisible(find.text('Sub-projects'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Sub-projects'));
      await tester.pumpAndSettle();
      expect(find.text('app'), findsOneWidget);
    },
  );

  testWidgets(
    'Projects tab merges ~/@Projects catalog with @ workspaces without duplicating chat folders',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final client = _FakeInspectClient();
      addTearDown(client.close);

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: AgentChatsTab(
              core: _NoopCore(),
              client: client,
              peers: const [
                {'id': 'laptop-id', 'name': 'probook-450-g9'},
              ],
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Projects'), findsOneWidget);
      expect(find.text('New chat'), findsOneWidget);
      // One overflow menu button opens Create project folder and Borrow.
      expect(find.byKey(const ValueKey('project-button')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('project-button')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('project-menu-new')), findsOneWidget);
      expect(find.text('Create project folder'), findsOneWidget);
      expect(find.text('Borrow from a device'), findsOneWidget);
      await tester.tapAt(const Offset(5, 5));
      await tester.pumpAndSettle();
      // @Firmawares appears in the workspace filter strip, named without its @; the plain
      // folder mine and gymfi/@BE (inside a plain folder) are not workspaces.
      expect(
        find.byKey(const ValueKey('workspace-chip-@Firmawares')),
        findsOneWidget,
      );
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('workspace-chip-@Firmawares')),
          matching: find.text('Firmawares'),
        ),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('workspace-chip-mine')), findsNothing);
      expect(
        find.byKey(const ValueKey('workspace-chip-gymfi/@BE')),
        findsNothing,
      );
      // covey (which has a chat AND is in ~/@Projects) appears once, not duplicated.
      expect(
        find.byKey(
          const ValueKey('project-null|/home/afzl/@Projects/mine/covey'),
        ),
        findsOneWidget,
      );
      // vivo-rom inside @Firmawares appears even with 0 chats; subproject app stays collapsed.
      expect(
        find.byKey(
          const ValueKey(
            'project-null|/home/afzl/@Projects/@Firmawares/vivo-rom',
          ),
        ),
        findsOneWidget,
      );
      expect(
        find.byKey(
          const ValueKey('project-null|/home/afzl/@Projects/mine/covey/app'),
        ),
        findsNothing,
      );

      // Tapping @Firmawares filters to projects inside @Firmawares.
      await tester.tap(
        find.byKey(const ValueKey('workspace-chip-@Firmawares')),
      );
      await tester.pumpAndSettle();
      expect(
        find.byKey(
          const ValueKey(
            'project-null|/home/afzl/@Projects/@Firmawares/vivo-rom',
          ),
        ),
        findsOneWidget,
      );
      expect(
        find.byKey(
          const ValueKey('project-null|/home/afzl/@Projects/mine/covey'),
        ),
        findsNothing,
      );

      // Edit, pinned beside the chips, opens every workspace with what it holds.
      await tester.tap(find.byKey(const ValueKey('workspaces-edit')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('workspaces-sheet')), findsOneWidget);
      expect(tester.takeException(), isNull);
      await tester.tapAt(const Offset(5, 5));
      await tester.pumpAndSettle();

      // The empty subworkspace @Firmawares/@Lab has a card titled Lab, badged with the
      // workspace it belongs to, never with its own name.
      final labChip = find.byKey(
        const ValueKey('workspace-chip-@Firmawares/@Lab'),
      );
      await tester.ensureVisible(labChip);
      await tester.pumpAndSettle();
      expect(
        find.descendant(of: labChip, matching: find.text('Firmawares/Lab')),
        findsOneWidget,
      );
      await tester.tap(labChip);
      await tester.pumpAndSettle();
      final labCard = find.byKey(
        const ValueKey('project-null|/home/afzl/@Projects/@Firmawares/@Lab'),
      );
      expect(labCard, findsOneWidget);
      expect(
        find.descendant(of: labCard, matching: find.text('Lab')),
        findsOneWidget,
      );
      expect(
        find.descendant(of: labCard, matching: find.text('Firmawares')),
        findsOneWidget,
      );
      expect(find.text('@Lab'), findsNothing);

      // Search: back to all workspaces, then only folders whose path or chats match.
      await tester.tap(labChip);
      await tester.pumpAndSettle();
      await tester.enterText(
        find.descendant(
          of: find.byKey(const ValueKey('projects-search')),
          matching: find.byType(TextField),
        ),
        'vivo',
      );
      await tester.pumpAndSettle();
      expect(
        find.byKey(
          const ValueKey(
            'project-null|/home/afzl/@Projects/@Firmawares/vivo-rom',
          ),
        ),
        findsOneWidget,
      );
      expect(
        find.byKey(
          const ValueKey('project-null|/home/afzl/@Projects/mine/covey'),
        ),
        findsNothing,
      );
      await tester.enterText(
        find.descendant(
          of: find.byKey(const ValueKey('projects-search')),
          matching: find.byType(TextField),
        ),
        'zzz-nothing',
      );
      await tester.pumpAndSettle();
      expect(find.textContaining('No project or chat matches'), findsOneWidget);
    },
  );
}
