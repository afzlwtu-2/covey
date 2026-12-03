import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'acl_screen.dart';
import 'device_groups.dart';

/// One place for what paired devices may do here: groups (where a device is placed when it
/// pairs) and tags with ACL rules (for many devices at once). A single device's own access
/// stays on its page, under Access.
class AccessScreen extends StatelessWidget {
  const AccessScreen({super.key, required this.core, this.initialTab = 0});

  final CoreBridge core;

  /// 0 opens Groups, 1 opens Tags & rules.
  final int initialTab;

  @override
  Widget build(BuildContext context) => DefaultTabController(
    length: 2,
    initialIndex: initialTab,
    child: Scaffold(
      appBar: AppBar(
        title: const Text('Access'),
        bottom: const TabBar(
          tabs: [
            Tab(key: ValueKey('access-groups-tab'), text: 'Groups'),
            Tab(key: ValueKey('access-acl-tab'), text: 'Tags & rules'),
          ],
        ),
      ),
      body: TabBarView(
        children: [
          DeviceGroupsScreen(core: core, embedded: true),
          AclScreen(core: core, embedded: true),
        ],
      ),
    ),
  );
}
