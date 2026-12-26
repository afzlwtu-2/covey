import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/folder_chat_tile.dart';
import 'package:covey/features/chat/project_secrets_sheet.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _FakeProjectSecretsClient extends ChatClient {
  _FakeProjectSecretsClient() : super('/tmp/unused-test.sock');

  @override
  Future<Map<String, dynamic>> inspectProject(String? host, String path) async =>
      {
        'path': path,
        'name': 'covey',
        'env_files': [
          {'relative': '.env', 'kind': 'env', 'size': 64, 'included': true},
        ],
        'project_secrets': [
          {
            'id': 'a1',
            'name': 'covey/firebase-key',
            'kind': 'token',
            'size': 32,
            'note': 'Firebase admin token',
          },
        ],
        'all_secrets': [
          {
            'id': 'a1',
            'name': 'covey/firebase-key',
            'kind': 'token',
            'size': 32,
            'note': 'Firebase admin token',
          },
          {
            'id': 'b2',
            'name': 'shared/cloudflare',
            'kind': 'token',
            'size': 40,
          },
        ],
        'store_status': {'exists': true, 'unlocked': true, 'count': 2},
      };

  @override
  Future<Map<String, dynamic>> readProjectFile(
    String? host,
    String path,
    String file, {
    bool reveal = false,
  }) async => {
    'path': '$path/$file',
    'relative': file,
    'content': reveal ? 'API_KEY=real-value-42\n' : 'API_KEY=•••\n',
    'redacted': !reveal,
    'size': 22,
  };
}

void main() {
  testWidgets(
    'FolderChatTile and FolderChatsHeader show direct secrets icon at 360dp portrait',
    (tester) async {
      tester.view.physicalSize = const Size(360, 780);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      var tileTapped = false;
      var headerTapped = false;
      final now = DateTime.now();
      const summary = FolderChatSummary(
        lastChatTitle: 'Fix sync and secrets menu',
        lastChatProvider: 'agy',
        lastChatWorking: true,
        lastRunMs: 42000,
        lastChatTotalMs: 120000,
        allChatsTotalMs: 240000,
        lastWorkedMs: 0,
        workingCount: 1,
        waitingCount: 0,
        chatCount: 3,
      );

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Column(
              children: [
                FolderChatsHeader(
                  folderName: 'covey',
                  fullPath: '/home/afzl/@Projects/mine/covey',
                  hostName: 'probook',
                  summary: summary,
                  now: now,
                  onBack: () {},
                  onSecrets: () => headerTapped = true,
                  onNewChat: () {},
                  onTogglePin: () {},
                ),
                FolderChatTile(
                  tileKey: const ValueKey('tile-covey'),
                  secretsKey: const ValueKey('tile-secrets-covey'),
                  folderName: 'covey',
                  fullPath: '/home/afzl/@Projects/mine/covey',
                  hostName: 'probook',
                  workspaceLabel: 'Personal',
                  summary: summary,
                  now: now,
                  onTap: () {},
                  onOpenList: () {},
                  onInspect: () {},
                  onSecrets: () => tileTapped = true,
                  onNewChat: () {},
                  onTogglePin: () {},
                ),
              ],
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey('tile-secrets-covey')));
      await tester.tap(find.byKey(const ValueKey('folder-secrets')));
      expect(tileTapped, isTrue);
      expect(headerTapped, isTrue);
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets(
    'ProjectSecretsSheet lists project env files, matched secrets, and reveals .env values',
    (tester) async {
      tester.view.physicalSize = const Size(360, 780);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final client = _FakeProjectSecretsClient();
      addTearDown(client.close);

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ProjectSecretsSheet(
              client: client,
              hostId: null,
              hostName: 'This device',
              folderPath: '/home/afzl/@Projects/mine/covey',
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const ValueKey('project-env-.env')), findsOneWidget);
      expect(
        find.byKey(const ValueKey('project-secret-covey/firebase-key')),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('project-other-secrets')), findsOneWidget);

      // Open .env file: redacted first, then reveal values.
      await tester.tap(find.byKey(const ValueKey('project-env-.env')));
      await tester.pumpAndSettle();
      expect(find.textContaining('API_KEY=•••'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('project-env-reveal')));
      await tester.pumpAndSettle();
      expect(find.textContaining('API_KEY=real-value-42'), findsOneWidget);
      expect(tester.takeException(), isNull);
    },
  );
}
