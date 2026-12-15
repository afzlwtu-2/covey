import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/folder_chat_tile.dart';
import 'package:covey/features/chat/project_inspect_sheet.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _FakeInspectClient extends ChatClient {
  _FakeInspectClient() : super('/nonexistent/chat.sock');

  Map<String, dynamic>? lastCheckout;

  @override
  Future<Map<String, dynamic>> inspectProject(String? host, String path) async => {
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
        'warning': 'Referenced by app/android/key.properties outside this folder',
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
              hostId: null,
              hostName: 'probook-450-g9',
              folderPath: '/home/afzl/@Projects/mine/covey',
              localHostId: 'laptop-id',
              peers: const [
                ChatHost(null, 'This device'),
                ChatHost('poco', 'POCO X6 Pro 5G'),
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
      expect(client.lastCheckout!['target_host'], 'poco');
      expect(client.lastCheckout!['relative'], 'mine/covey');
      final opts = client.lastCheckout!['options'] as Map<String, dynamic>;
      expect(opts['include_git'], isTrue);
      expect(opts['include_paths'], ['web/node_modules']);
      expect(opts['include_external_refs'], ['/home/afzl/release.jks']);
    },
  );

  testWidgets('Lent FolderChatTile is locked and opens inspector instead of chat', (
    tester,
  ) async {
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
    expect(find.textContaining('Locked · Lent to POCO X6 Pro 5G'), findsOneWidget);
    expect(find.byIcon(Icons.add), findsNothing);
    expect(find.byIcon(Icons.chevron_right), findsNothing);

    await tester.tap(find.byKey(const ValueKey('project-covey')));
    await tester.pumpAndSettle();
    expect(tappedChat, isFalse);
    expect(tappedInspect, isTrue);
  });
}
