/// Debug-only preview of Global Settings → Covey server sync and Project Secrets & Env menu icons/sheet for portrait Waydroid checks: flutter run -t tool/sync_secrets_preview.dart.
library;

import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/folder_chat_tile.dart';
import 'package:covey/features/chat/project_secrets_sheet.dart';
import 'package:covey/features/server_sync_screen.dart';
import 'package:material_ui/material_ui.dart';

class _PreviewCore extends LocalCore {
  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async => {'android': true};
}

class _PreviewChatClient extends ChatClient {
  _PreviewChatClient() : super('/tmp/preview-unused.sock');

  final _config = <String, bool>{
    'agent_hub': true,
    'mcp': true,
    'secrets': true,
    'unmetered_wifi': true,
  };
  int _lastSync = DateTime.now().millisecondsSinceEpoch - 180000;

  Map<String, dynamic> _syncPayload() => {
    'config': Map<String, bool>.from(_config),
    'server': {'id': 'dubai-1', 'name': 'dubai', 'server': true},
    'server_online': true,
    'last_sync_ms': _lastSync,
    'counts': {
      'agent_hub_files': 11,
      'mcp_files': 1,
      'secret_blobs': 18,
      'unmetered_wifi': 5,
    },
  };

  @override
  Future<Map<String, dynamic>> serverSyncStatus() async => _syncPayload();

  @override
  Future<Map<String, dynamic>> updateServerSync(
    Map<String, dynamic> patch,
  ) async {
    for (final e in patch.entries) {
      if (e.value is bool) _config[e.key] = e.value as bool;
    }
    return _syncPayload();
  }

  @override
  Future<Map<String, dynamic>> triggerServerSync() async {
    _lastSync = DateTime.now().millisecondsSinceEpoch;
    return _syncPayload();
  }

  @override
  Future<Map<String, dynamic>> inspectProject(String? host, String path) async =>
      {
        'path': path,
        'name': path.split('/').last,
        'env_files': [
          {'relative': '.env', 'kind': 'env', 'size': 412, 'included': true},
          {
            'relative': 'app/android/key.properties',
            'kind': 'signing_config',
            'size': 210,
            'included': true,
            'warning': 'References release keystore outside repo',
          },
        ],
        'project_secrets': [
          {
            'id': 'a1',
            'name': 'covey/firebase-admin',
            'kind': 'token',
            'size': 128,
            'note': 'FCM push sender key',
          },
          {
            'id': 'a2',
            'name': 'covey/dubai-ssh',
            'kind': 'ssh',
            'host': 'dubai',
            'user': 'ubuntu',
            'size': 64,
          },
        ],
        'all_secrets': [
          {
            'id': 'a1',
            'name': 'covey/firebase-admin',
            'kind': 'token',
            'size': 128,
            'note': 'FCM push sender key',
          },
          {
            'id': 'a2',
            'name': 'covey/dubai-ssh',
            'kind': 'ssh',
            'host': 'dubai',
            'user': 'ubuntu',
            'size': 64,
          },
          {
            'id': 'b1',
            'name': 'cloudflare/dns-token',
            'kind': 'token',
            'size': 48,
            'note': 'Zone DNS edit token',
          },
        ],
        'store_status': {'exists': true, 'unlocked': true, 'count': 3},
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
    'content': reveal
        ? 'FIREBASE_KEY=AIzaSyPreviewSecretValue\nAPI_BASE=https://covey.afzl.me\n'
        : 'FIREBASE_KEY=•••\nAPI_BASE=•••\n',
    'redacted': !reveal,
    'size': 72,
  };
}

class _PreviewHome extends StatefulWidget {
  const _PreviewHome();

  @override
  State<_PreviewHome> createState() => _PreviewHomeState();
}

class _PreviewHomeState extends State<_PreviewHome> {
  final _core = _PreviewCore();
  final _client = _PreviewChatClient();
  int _tab = 0;

  @override
  Widget build(BuildContext context) {
    final now = DateTime.now();
    const summary = FolderChatSummary(
      lastChatTitle: 'Sync Agent Hub and encrypted secrets to dubai',
      lastChatProvider: 'agy',
      lastChatWorking: true,
      lastRunMs: 95000,
      lastChatTotalMs: 320000,
      allChatsTotalMs: 740000,
      lastWorkedMs: 0,
      workingCount: 1,
      waitingCount: 0,
      chatCount: 4,
    );
    return Scaffold(
      body: _tab == 0
          ? ServerSyncScreen(core: _core, client: _client)
          : Scaffold(
              appBar: AppBar(title: const Text('Projects')),
              body: ListView(
                padding: const EdgeInsets.symmetric(vertical: 8),
                children: [
                  FolderChatsHeader(
                    folderName: 'covey',
                    fullPath: '/home/afzl/@Projects/mine/covey',
                    hostName: 'probook-450-g9',
                    summary: summary,
                    now: now,
                    onBack: () {},
                    onSecrets: () => showProjectSecretsSheet(
                      context,
                      client: _client,
                      hostId: null,
                      hostName: 'This device',
                      folderPath: '/home/afzl/@Projects/mine/covey',
                    ),
                    onNewChat: () {},
                    onTogglePin: () {},
                  ),
                  const Divider(height: 16),
                  FolderChatTile(
                    tileKey: const ValueKey('preview-tile-covey'),
                    secretsKey: const ValueKey('preview-secrets-covey'),
                    folderName: 'covey',
                    fullPath: '/home/afzl/@Projects/mine/covey',
                    hostName: 'probook-450-g9',
                    workspaceLabel: 'Personal',
                    summary: summary,
                    now: now,
                    isCurrentFolder: true,
                    onTap: () {},
                    onOpenList: () {},
                    onInspect: () {},
                    onSecrets: () => showProjectSecretsSheet(
                      context,
                      client: _client,
                      hostId: null,
                      hostName: 'This device',
                      folderPath: '/home/afzl/@Projects/mine/covey',
                    ),
                    onNewChat: () {},
                    onTogglePin: () {},
                  ),
                ],
              ),
            ),
      bottomNavigationBar: NavigationBar(
        selectedIndex: _tab,
        onDestinationSelected: (i) => setState(() => _tab = i),
        destinations: const [
          NavigationDestination(
            icon: Icon(Icons.cloud_sync_outlined),
            label: 'Server Sync',
          ),
          NavigationDestination(
            icon: Icon(Icons.folder_outlined),
            label: 'Projects',
          ),
        ],
      ),
    );
  }
}

void main() {
  runApp(
    MaterialApp(
      theme: ThemeData.dark(useMaterial3: true),
      home: const _PreviewHome(),
    ),
  );
}
