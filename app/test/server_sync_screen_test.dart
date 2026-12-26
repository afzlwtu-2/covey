import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/server_sync_screen.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _FakeBridge implements CoreBridge {
  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

class _FakeSyncClient extends ChatClient {
  _FakeSyncClient() : super('/tmp/unused-test.sock');

  final config = <String, bool>{
    'agent_hub': true,
    'mcp': true,
    'secrets': true,
    'unmetered_wifi': true,
  };
  int syncCalls = 0;
  int lastSyncMs = DateTime.now().millisecondsSinceEpoch - 120000;

  Map<String, dynamic> _payload() => {
    'config': Map<String, bool>.from(config),
    'server': {'id': 'dubai-1', 'name': 'dubai', 'server': true},
    'server_online': true,
    'last_sync_ms': lastSyncMs,
    'secrets_needs_recovery': true,
    'counts': {
      'agent_hub_files': 9,
      'mcp_files': 1,
      'secret_blobs': 14,
      'unmetered_wifi': 2,
    },
  };

  @override
  Future<Map<String, dynamic>> serverSyncStatus() async => _payload();

  @override
  Future<Map<String, dynamic>> updateServerSync(
    Map<String, dynamic> patch,
  ) async {
    for (final e in patch.entries) {
      if (e.value is bool) config[e.key] = e.value as bool;
    }
    return _payload();
  }

  @override
  Future<Map<String, dynamic>> triggerServerSync() async {
    syncCalls++;
    lastSyncMs = DateTime.now().millisecondsSinceEpoch;
    return _payload();
  }
}

void main() {
  testWidgets(
    'ServerSyncScreen displays status, toggles categories, and syncs at 360dp portrait',
    (tester) async {
      tester.view.physicalSize = const Size(360, 780);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      final client = _FakeSyncClient();
      addTearDown(client.close);

      await tester.pumpWidget(
        MaterialApp(
          home: ServerSyncScreen(core: _FakeBridge(), client: client),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('dubai'), findsOneWidget);
      expect(
        find.byKey(const ValueKey('server-sync-needs-recovery')),
        findsOneWidget,
      );
      expect(find.textContaining('9 files'), findsOneWidget);
      expect(find.textContaining('14 encrypted credentials'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('server-sync-now')));
      await tester.pumpAndSettle();
      expect(client.syncCalls, 1);
      expect(find.textContaining('Synced just now'), findsOneWidget);

      final secretsToggle = find.byKey(const ValueKey('sync-toggle-secrets'));
      await tester.scrollUntilVisible(secretsToggle, 200);
      await tester.pumpAndSettle();
      await tester.tap(secretsToggle);
      await tester.pumpAndSettle();
      expect(client.config['secrets'], isFalse);
      expect(tester.takeException(), isNull);
    },
  );
}
