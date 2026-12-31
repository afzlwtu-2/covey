// Per-device service choices shared by the shell, settings, nested extensions and deep links.
import 'dart:async';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/links.dart';
import '../core/ui_helpers.dart';
import 'addon_store.dart';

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
  StreamSubscription<FileSystemEvent>? _following;
  Timer? _changedElsewhere;

  /// Rereads the choices when something else changes them (`covey install` in a terminal, a
  /// paired device), so the open app never shows an add-on that is gone or hides a new one.
  /// The core writes into [folder] at each change.
  void follow(String folder) {
    if (_following != null) return;
    try {
      final dir = Directory(folder)..createSync(recursive: true);
      _following = dir
          .watch(events: FileSystemEvent.create | FileSystemEvent.modify)
          .listen((_) {
            if (busy) return; // this app's own change
            _changedElsewhere?.cancel();
            _changedElsewhere = Timer(
              const Duration(milliseconds: 500),
              () => unawaited(load()),
            );
          }, onError: (_) => _following = null);
    } on FileSystemException {
      // Without the watch, opening Add-ons or starting Covey reads them again.
    }
  }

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
      final plugins = {
        for (final e in (data['plugin_links'] as Map? ?? const {}).entries)
          '${e.key}': '${e.value}',
      };
      DeviceLinks.of(core)
        ..enabled = _enabled
        ..plugins = plugins;
      nameLinks(plugins);
      await _tellAndroid();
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

  /// Android's own services (Tailscale SSH, sshd, automatic permission grants) follow the
  /// add-ons as well, also when they start before this app has read them.
  Future<void> _tellAndroid() async {
    if (!Platform.isAndroid) return;
    final on = (_enabled!.toList()..sort()).join(',');
    if (on == _told) return;
    try {
      await core.appSettings(update: {'addons_on': on});
      _told = on;
    } catch (_) {
      // Tried again with the next change or start.
    }
  }

  String? _told;
}

/// Android permissions no add-on that is on uses: phone storage and the microphone.
Set<String> unusedPermissionIds(CoreBridge core) => {
  if (!hasAddon(core, 'files') && !hasAddon(core, 'agents.host')) 'storage',
  if (!hasAddon(core, 'voice')) 'microphone',
};

bool hasAddon(CoreBridge core, String id) => Addons.of(core).has(id);

/// For screens that can run without a core (previews and tests): everything is available there.
bool addonOn(CoreBridge? core, String id) => core == null || hasAddon(core, id);

/// The add-on behind each thing a paired device can be allowed to do here. A scope that is not
/// listed belongs to Covey itself. Go decides the same way (`routeModule` in
/// internal/server/modules.go): without the add-on the request is refused whatever is allowed.
const accessAddons = {
  'files:browse': 'files.host',
  'files:read': 'files.host',
  'termux': 'files.host',
  'ssh': 'terminal',
  'desktop': 'desktop',
  'desktop:view': 'desktop',
  'desktop:control': 'desktop',
  'share:text': 'share.receive',
  'share:file': 'files.receive',
  'sync': 'sync',
  'actions': 'actions',
  'hub:names': 'agents.host',
  'hub:read': 'agents.host',
  'hub:manage': 'agents.host',
};

/// Whether this device has what [scope] gives access to. What was allowed before stays saved
/// while the add-on is off, so it counts again when the add-on returns.
bool accessAvailable(CoreBridge core, String scope) =>
    switch (accessAddons[scope]) {
      final id? => hasAddon(core, id),
      null => true,
    };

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
  'mcp' => Icons.electrical_services_outlined,
  'monitor' => Icons.monitor_heart_outlined,
  'monitor.host' => Icons.sensors,
  'terminal' => Icons.terminal,
  'desktop' => Icons.desktop_windows_outlined,
  'actions' => Icons.notifications_active_outlined,
  'tray' => Icons.dock_outlined,
  'setup' => Icons.dns_outlined,
  'backup' => Icons.backup_outlined,
  'voice' => Icons.record_voice_over_outlined,
  'relay' => Icons.cell_tower,
  'tailnet' => Icons.hub_outlined,
  'wireguard' => Icons.vpn_lock_outlined,
  'developer' => Icons.developer_mode_outlined,
  _ => Icons.extension_outlined,
};

/// Opens the store (only what connects devices with [links]), or the extras of [parent].
Future<void> openAddons(
  BuildContext context,
  CoreBridge core, {
  String? parent,
  bool links = false,
}) => Navigator.push<void>(
  context,
  MaterialPageRoute(
    builder: (_) => parent == null
        ? StoreScreen(core: core, links: links)
        : AddonsScreen(core: core, parent: parent),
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

/// The extras of [parent], each with its switch.
class AddonsScreen extends StatelessWidget {
  const AddonsScreen({super.key, required this.core, required this.parent});
  final CoreBridge core;
  final String parent;
  @override
  Widget build(BuildContext context) {
    final model = Addons.of(core);
    return ListenableBuilder(
      listenable: model,
      builder: (context, _) {
        final title = model.catalog
            .where((e) => e['id'] == parent)
            .firstOrNull?['name'];
        return Scaffold(
          appBar: AppBar(
            title: Text(
              parent == 'agents.host'
                  ? 'Agents on this device'
                  : '${title ?? 'Add-on'} extras',
            ),
          ),
          body: SafeArea(
            child: Center(
              child: ConstrainedBox(
                constraints: const BoxConstraints(maxWidth: 720),
                child: ListView(
                  padding: const EdgeInsets.fromLTRB(16, 12, 16, 36),
                  children: [
                    if (model.error != null && model.failed == null)
                      Padding(
                        padding: const EdgeInsets.symmetric(vertical: 12),
                        child: Text(
                          model.error!,
                          style: TextStyle(
                            color: Theme.of(context).colorScheme.error,
                          ),
                        ),
                      ),
                    for (final d in model.catalog.where(
                      (e) => e['parent'] == parent,
                    ))
                      AddonSwitchCard(core: core, addon: d),
                  ],
                ),
              ),
            ),
          ),
        );
      },
    );
  }
}

/// One extra with its switch, its download and the way to its own extras.
class AddonSwitchCard extends StatelessWidget {
  const AddonSwitchCard({super.key, required this.core, required this.addon});
  final CoreBridge core;
  final Map addon;
  @override
  Widget build(BuildContext context) {
    final model = Addons.of(core);
    final d = addon;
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
            DownloadRow(model.download!)
          else if (id == model.failed && model.error != null)
            Padding(
              key: const ValueKey('addon-error'),
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 14),
              child: Text(
                model.error!,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            ),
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
class DownloadRow extends StatelessWidget {
  const DownloadRow(this.download, {super.key});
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
