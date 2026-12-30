// Defines primary workspace destinations and the local navigation preference shared by both shells.
import 'package:material_ui/material_ui.dart';

enum WorkspaceModule {
  home('Home', Icons.home_outlined, Icons.home, fixed: true),
  devices('Devices', Icons.devices_outlined, Icons.devices, fixed: true),
  files('Files', Icons.folder_outlined, Icons.folder),
  agents('Agents', Icons.psychology_outlined, Icons.psychology),
  share('Share', Icons.send_outlined, Icons.send),
  monitor('Monitor', Icons.monitor_heart_outlined, Icons.monitor_heart);

  const WorkspaceModule(
    this.label,
    this.icon,
    this.selectedIcon, {
    this.fixed = false,
  });
  final String label;
  final IconData icon, selectedIcon;
  final bool fixed;

  static const preference = 'hidden_modules';
  static Set<WorkspaceModule> hiddenFrom(Object? value) {
    final ids = value is String ? value.split(',') : const <String>[];
    return {
      for (final m in values)
        if (!m.fixed && ids.contains(m.name)) m,
    };
  }

  // Explicit share intents and notification links can temporarily open an unpinned tab.
  static List<WorkspaceModule> destinations(
    Set<WorkspaceModule> hidden,
    WorkspaceModule active, {
    bool Function(WorkspaceModule)? available,
  }) => [
    for (final m in values)
      if (m.fixed ||
          (available?.call(m) ?? m != WorkspaceModule.monitor) &&
              (m == active || !hidden.contains(m)))
        m,
  ];
}

/// Parent-owned actions never participate in the primary navigation list.
enum ModuleAction {
  sync(WorkspaceModule.files, 'Synced folders', Icons.sync),
  vaults(WorkspaceModule.files, 'Vaults', Icons.shield_outlined),
  accounts(
    WorkspaceModule.agents,
    'Profiles & Agent Hub',
    Icons.manage_accounts_outlined,
  );

  const ModuleAction(this.parent, this.label, this.icon);
  final WorkspaceModule parent;
  final String label;
  final IconData icon;

  static Iterable<ModuleAction> forParent(WorkspaceModule parent) =>
      values.where((action) => action.parent == parent);
}

Future<Set<WorkspaceModule>?> chooseNavigation(
  BuildContext context,
  Set<WorkspaceModule> hidden, {
  required bool Function(WorkspaceModule) available,
}) {
  final draft = {...hidden};
  return showDialog<Set<WorkspaceModule>>(
    context: context,
    builder: (context) => StatefulBuilder(
      builder: (context, refresh) => AlertDialog(
        title: const Text('Navigation'),
        content: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              const Text(
                'Choose shortcuts alongside Home and Devices. Hiding a shortcut keeps its services and permissions active.',
              ),
              for (final m in WorkspaceModule.values.where(
                (m) => !m.fixed && available(m),
              ))
                CheckboxListTile(
                  key: ValueKey('pin-${m.name}'),
                  contentPadding: EdgeInsets.zero,
                  secondary: Icon(m.icon),
                  title: Text(m.label),
                  value: !draft.contains(m),
                  onChanged: (visible) => refresh(() {
                    if (visible == true) {
                      draft.remove(m);
                    } else {
                      draft.add(m);
                    }
                  }),
                ),
            ],
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, draft),
            child: const Text('Save'),
          ),
        ],
      ),
    ),
  );
}
