/// Debug-only preview of ConnectionsHub (Networks → Links → Unmetered Wi-Fi) with canned data for portrait Waydroid checks: flutter run -t tool/networks_preview.dart.
library;

import 'package:covey/core/bridge.dart';
import 'package:covey/features/connections_hub.dart';
import 'package:material_ui/material_ui.dart';

class _PreviewCore extends LocalCore {
  final freeWiFi = <String>[
    'T3-Floor-2',
    'T3-Floor-2 (5G)',
    'T3-Floor-4 (5G)',
    'T-Guest',
    'afzl.me',
  ];
  String currentSsid = 'afzl.me';

  Map<String, dynamic> _report() {
    final free = freeWiFi.contains(currentSsid);
    return {
      'metered': !free,
      'free': free,
      'online': true,
      'wifi': true,
      'ssid': currentSsid,
      'device': 'wlan0',
      'source': 'android',
      'detail': free
          ? 'unmetered Wi-Fi $currentSsid'
          : 'Wi-Fi $currentSsid is not on the free list',
      'free_wifi': List<String>.from(freeWiFi),
    };
  }

  @override
  Future<List<Map<String, dynamic>>> networks() async => [
    {'interface': 'wlan0', 'cidr': '192.168.18.11/24', 'kind': 'wifi'},
  ];

  @override
  Future<Map<String, dynamic>> platformCapabilities() async => {
    'os': 'android',
    'wifi': true,
    'cellular': true,
  };

  @override
  Future<Map<String, dynamic>> runtimeStatus({
    bool includeResources = false,
  }) async => {'os': 'android'};

  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async => {'android': true};

  @override
  Future<dynamic> run(List<String> args, {String? input}) async {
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
  runApp(
    MaterialApp(
      theme: ThemeData.dark(useMaterial3: true),
      home: ConnectionsHub(core: _PreviewCore(), listenerState: null),
    ),
  );
}
