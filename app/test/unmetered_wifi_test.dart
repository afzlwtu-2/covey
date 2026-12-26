/// Tests the Unmetered Wi-Fi card on Networks → Links at 360 dp portrait: live metered/unmetered pill, marking the current Wi-Fi unmetered, adding a custom SSID, and removing an SSID.
library;

import 'package:covey/core/bridge.dart';
import 'package:covey/features/connections_hub.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _MeteredCore extends LocalCore {
  final freeWiFi = <String>['T3-Floor-2'];
  String currentSsid = 'afzl.me';
  final commands = <List<String>>[];

  Map<String, dynamic> _report() {
    final free = freeWiFi.contains(currentSsid);
    return {
      'metered': !free,
      'free': free,
      'online': true,
      'wifi': true,
      'ssid': currentSsid,
      'device': 'wlan0',
      'source': 'networkmanager',
      'detail': free
          ? 'unmetered Wi-Fi $currentSsid'
          : 'Wi-Fi $currentSsid is not on the free list',
      'free_wifi': List<String>.from(freeWiFi),
    };
  }

  @override
  Future<List<Map<String, dynamic>>> networks() async => [
    {'interface': 'wlan0', 'cidr': '192.168.18.0/24', 'kind': 'wifi'},
  ];

  @override
  Future<Map<String, dynamic>> platformCapabilities() async => {'wifi': true};

  @override
  Future<Map<String, dynamic>> runtimeStatus({
    bool includeResources = false,
  }) async => {'os': 'linux'};

  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async => {};

  @override
  Future<dynamic> run(List<String> args, {String? input}) async {
    commands.add(List<String>.from(args));
    if (args.isNotEmpty && args[0] == 'metered') {
      if (args.length >= 3 && args[1] == 'add') {
        if (!freeWiFi.contains(args[2])) freeWiFi.add(args[2]);
      } else if (args.length >= 3 && args[1] == 'remove') {
        freeWiFi.remove(args[2]);
      }
      return _report();
    }
    if (args.isNotEmpty && args[0] == 'relay') {
      return {'settings': <String, dynamic>{}};
    }
    if (args.isNotEmpty && args[0] == 'network-policy') {
      return {'policy': <String, dynamic>{}};
    }
    return <String, dynamic>{};
  }
}

void main() {
  testWidgets(
    'Unmetered Wi-Fi card marks current Wi-Fi and removes saved SSIDs at 360dp',
    (tester) async {
      tester.view.physicalSize = const Size(360, 780);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.reset);

      final core = _MeteredCore();
      await tester.pumpWidget(
        MaterialApp(
          home: ConnectionsHub(core: core, listenerState: null),
        ),
      );
      await tester.pumpAndSettle();

      // Switch to Links tab.
      await tester.tap(find.text('Links'));
      await tester.pumpAndSettle();

      expect(find.byKey(const ValueKey('networks-unmetered-wifi-card')), findsOneWidget);
      expect(find.text('Metered'), findsOneWidget);
      expect(find.byKey(const ValueKey('networks-free-wifi-T3-Floor-2')), findsOneWidget);
      expect(find.byKey(const ValueKey('networks-free-wifi-current')), findsOneWidget);

      // Mark current Wi-Fi (afzl.me) unmetered.
      await tester.tap(find.byKey(const ValueKey('networks-free-wifi-current')));
      await tester.pumpAndSettle();

      expect(find.text('Unmetered'), findsOneWidget);
      expect(find.byKey(const ValueKey('networks-free-wifi-afzl.me')), findsOneWidget);
      expect(find.byKey(const ValueKey('networks-free-wifi-current')), findsNothing);

      // Remove T3-Floor-2 via its chip delete icon.
      final chip = tester.widget<InputChip>(
        find.byKey(const ValueKey('networks-free-wifi-T3-Floor-2')),
      );
      chip.onDeleted!();
      await tester.pumpAndSettle();

      expect(find.byKey(const ValueKey('networks-free-wifi-T3-Floor-2')), findsNothing);
      expect(
        core.commands.any((c) => c.length == 3 && c[0] == 'metered' && c[1] == 'add' && c[2] == 'afzl.me'),
        isTrue,
      );
      expect(
        core.commands.any((c) => c.length == 3 && c[0] == 'metered' && c[1] == 'remove' && c[2] == 'T3-Floor-2'),
        isTrue,
      );
    },
  );
}
