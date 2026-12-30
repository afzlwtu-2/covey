// Per-device service choices shared by the shell, settings, nested extensions and deep links.
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';
import 'linux_tray_settings.dart';
import 'packages.dart';
import 'server_addons.dart';

class Addons extends ChangeNotifier {
  Addons._(this.core);
  final CoreBridge core;
  static final _devices = Expando<Addons>();
  static Addons of(CoreBridge core) => _devices[core] ??= Addons._(core);
  List<Map> catalog = [];
  Set<String>? _enabled;
  int revision = 0;

  /// The saved theme, which startup reads together with the choices.
  String? theme;
  String? error;
  bool busy = false;

  /// The add-on that is being turned on, and what is downloaded for it: name, done and total bytes.
  String? adding;

  /// The add-on [error] is about; null when it is about the whole list.
  String? failed;
  Map? download;
  bool has(String id) =>
      _enabled?.contains(id) ?? (id != 'monitor' && id != 'monitor.host');

  /// Whether any main service (one with its own tab) is on.
  bool get anyService => catalog.any(
    (d) =>
        d['parent'] == null && d['role'] == 'client' && has(d['id'] as String),
  );

  /// Whether any extra of [parent] is on (an earlier core has no list and offers all of them).
  bool hasChild(String parent) =>
      catalog.isEmpty && has(parent) ||
      catalog.any((d) => d['parent'] == parent && has(d['id'] as String));
  bool get supported => catalog.isNotEmpty || error != null;
  Future<void> load({bool bootstrap = false}) =>
      _request([bootstrap ? 'bootstrap' : 'list']);
  Future<void> change(String id, bool enable) {
    if (!busy && enable) adding = id;
    return _request([
      enable ? 'enable' : 'disable',
      '--revision=$revision',
      id,
    ]);
  }

  Future<void> disableTree(String id) {
    final ids = {id};
    for (final d in catalog) {
      if (ids.contains(d['parent'])) ids.add(d['id'] as String);
    }
    return _request(['disable', '--revision=$revision', ...ids]);
  }

  Future<void> recover() => _request(['restore']);
  Future<void> _request(List<String> args) async {
    if (busy) return;
    busy = true;
    if (adding != null) error = failed = null;
    notifyListeners();
    try {
      final data = await core.runDownload(['modules', ...args], (event) {
        if (event['download'] case final Map progress when busy) {
          download = progress;
          notifyListeners();
        }
      }) as Map;
      if (data['version'] != 1) {
        throw StateError(
          'This service inventory needs a newer version of Covey.',
        );
      }
      catalog = (data['catalog'] as List).cast<Map>();
      revision = data['revision'] as int;
      theme = data['theme'] as String? ?? theme;
      _enabled = (data['enabled'] as List).cast<String>().toSet();
      error = failed = null;
    } catch (e) {
      if (catalog.isEmpty) _enabled = {};
      error = plainError(e);
      failed = catalog.isEmpty ? null : adding;
    } finally {
      busy = false;
      adding = download = null;
      notifyListeners();
    }
  }
}

bool hasAddon(CoreBridge core, String id) => Addons.of(core).has(id);

/// For screens that can run without a core (previews and tests): everything is available there.
bool addonOn(CoreBridge? core, String id) => core == null || hasAddon(core, id);

IconData addonIcon(String id) => switch (id) {
  'files' => Icons.folder_outlined,
  'files.host' => Icons.folder_shared_outlined,
  'files.receive' => Icons.download_outlined,
  'sync' => Icons.sync,
  'vaults' => Icons.lock_outline,
  'media' => Icons.play_circle_outline,
  'public' => Icons.public,
  'share' => Icons.send_outlined,
  'share.receive' => Icons.move_to_inbox_outlined,
  'agents' => Icons.psychology_outlined,
  'agents.host' => Icons.smart_toy_outlined,
  'monitor' => Icons.monitor_heart_outlined,
  'monitor.host' => Icons.sensors,
  'terminal' => Icons.terminal,
  'desktop' => Icons.desktop_windows_outlined,
  'actions' => Icons.notifications_active_outlined,
  'tray' => Icons.dock_outlined,
  'setup' => Icons.dns_outlined,
  'backup' => Icons.backup_outlined,
  'voice' => Icons.record_voice_over_outlined,
  'developer' => Icons.developer_mode_outlined,
  _ => Icons.extension_outlined,
};

Future<void> openAddons(
  BuildContext context,
  CoreBridge core, {
  String? parent,
}) => Navigator.push<void>(
  context,
  MaterialPageRoute(
    builder: (_) => AddonsScreen(core: core, parent: parent),
  ),
);

/// Opens the list of agent CLIs this device may run.
class ChooseAgentsButton extends StatelessWidget {
  const ChooseAgentsButton({super.key, required this.core, this.onReturn});
  final CoreBridge core;
  final VoidCallback? onReturn;
  @override
  Widget build(BuildContext context) => TextButton.icon(
    onPressed: () async {
      await openAddons(context, core, parent: 'agents.host');
      onReturn?.call();
    },
    icon: const Icon(Icons.extension_outlined),
    label: const Text('Choose agents for this device'),
  );
}

class AddonsScreen extends StatelessWidget {
  const AddonsScreen({super.key, required this.core, this.parent});
  final CoreBridge core;
  final String? parent;
  @override
  Widget build(BuildContext context) {
    final model = Addons.of(core);
    return ListenableBuilder(
      listenable: model,
      builder: (context, _) {
        final title = model.catalog
            .where((e) => e['id'] == parent && parent != null)
            .firstOrNull?['name'];
        return Scaffold(
          appBar: AppBar(
            title: Text(switch (parent) {
              'agents.host' => 'Agents on this device',
              _ => title == null ? 'Add-ons' : '$title add-ons',
            }),
            actions: [
              IconButton(
                onPressed: model.busy ? null : () => model.load(),
                icon: const Icon(Icons.refresh),
                tooltip: 'Refresh services',
              ),
            ],
          ),
          body: SafeArea(
            child: Center(
              child: ConstrainedBox(
                constraints: const BoxConstraints(maxWidth: 720),
                child: ListView(
                  padding: const EdgeInsets.fromLTRB(16, 12, 16, 36),
                  children: [
                    const Text(
                      'Covey downloads a service when you turn it on and deletes it when you turn it off. Your data and permissions stay.',
                    ),
                    if (model.error != null && model.failed == null) ...[
                      Padding(
                        padding: const EdgeInsets.symmetric(vertical: 12),
                        child: Text(
                          model.error!,
                          style: TextStyle(
                            color: Theme.of(context).colorScheme.error,
                          ),
                        ),
                      ),
                      if (model.catalog.isEmpty)
                        OutlinedButton(
                          onPressed: model.busy ? null : model.recover,
                          child: const Text('Restore previous choices'),
                        ),
                    ],
                    for (final d in model.catalog.where(
                      (e) => e['parent'] == parent,
                    ))
                      _entry(context, model, d),
                    if (parent == null && model.catalog.isNotEmpty)
                      ServerAddonRows(core: core),
                    if (parent == null)
                      ListTile(
                        key: const ValueKey('packages'),
                        leading: const Icon(Icons.inventory_2_outlined),
                        title: const Text('Packages'),
                        trailing: const Icon(Icons.chevron_right),
                        onTap: () => openPackages(context, core),
                      ),
                  ],
                ),
              ),
            ),
          ),
        );
      },
    );
  }

  Widget _entry(BuildContext context, Addons model, Map d) {
    final id = d['id'] as String;
    final children = model.catalog.where((e) => e['parent'] == id).toList();
    final enabled = model.has(id);
    final active = children.where((e) => model.has(e['id'])).toList();
    final toggle = Switch(
      key: ValueKey('addon-$id'),
      value: enabled,
      onChanged: model.busy
          ? null
          : (v) async {
              if (!v && active.isNotEmpty) {
                final disable = await showDialog<bool>(
                  context: context,
                  builder: (c) => AlertDialog(
                    title: Text('Turn off ${d['name']}?'),
                    content: Text(
                      'This also turns off ${active.map((d) => d['name']).join(', ')}. Your data stays on this device.',
                    ),
                    actions: [
                      TextButton(
                        onPressed: () => Navigator.pop(c, false),
                        child: const Text('Cancel'),
                      ),
                      FilledButton(
                        onPressed: () => Navigator.pop(c, true),
                        child: const Text('Turn off'),
                      ),
                    ],
                  ),
                );
                if (disable == true) {
                  await model.disableTree(id);
                }
                return;
              }
              await model.change(id, v);
            },
    );
    return Card(
      child: Column(
        children: [
          ListTile(
            leading: Icon(addonIcon(id)),
            title: Text(d['name'] as String),
            subtitle: Text('${d['about'] ?? ''}'),
            trailing: toggle,
          ),
          if (id == model.adding && model.download != null)
            _DownloadRow(model.download!)
          else if (id == model.failed && model.error != null)
            Padding(
              key: const ValueKey('addon-error'),
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 14),
              child: Text(
                model.error!,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            ),
          if (id == 'tray' && enabled) LinuxTrayHint(core: core),
          if (children.isNotEmpty && enabled)
            ListTile(
              key: ValueKey('children-$id'),
              leading: const SizedBox(width: 24),
              title: Text(
                active.isEmpty
                    ? 'Choose extras'
                    : active.map((d) => d['name']).join(', '),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
              trailing: const Icon(Icons.chevron_right),
              onTap: () => openAddons(context, core, parent: id),
            ),
        ],
      ),
    );
  }
}

/// How far the download of an add-on is.
class _DownloadRow extends StatelessWidget {
  const _DownloadRow(this.download);
  final Map download;
  @override
  Widget build(BuildContext context) {
    final done = (download['done'] as num? ?? 0) / 1e6;
    final total = (download['total'] as num? ?? 0) / 1e6;
    return Padding(
      key: const ValueKey('addon-download'),
      padding: const EdgeInsets.fromLTRB(16, 0, 16, 14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        spacing: 6,
        children: [
          LinearProgressIndicator(
            value: total > 0 ? (done / total).clamp(0, 1).toDouble() : null,
          ),
          Text(
            'Downloading ${download['name']} · ${done.toStringAsFixed(1)} of ${total.toStringAsFixed(1)} MB',
            style: Theme.of(context).textTheme.bodySmall,
          ),
        ],
      ),
    );
  }
}
