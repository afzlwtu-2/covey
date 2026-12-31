// The Add-ons store: everything the repositories offer with Install, Update and Remove, what is installed, and one page for each add-on or plugin with its extras and settings.
import 'dart:convert';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';
import 'addons.dart';
import 'linux_tray_settings.dart';
import 'mcp_connect.dart';
import 'packages.dart';
import 'repositories.dart';
import 'server_addons.dart';
import 'vaults.dart' show LocalPathPicker;

/// What `covey-core store` lists, shared by the store's screens so that reopening shows it at once.
class AddonStore extends ChangeNotifier {
  AddonStore._(this.core);
  final CoreBridge core;
  static final _devices = Expando<AddonStore>();
  static AddonStore of(CoreBridge core) =>
      _devices[core] ??= AddonStore._(core);

  List<Map> items = [];
  List<Map> repos = [];
  String? error;
  bool refreshing = false;

  /// The item being installed, updated or removed, and its download.
  String? working;
  Map? download;

  /// The item [failure] is about.
  String? failed;
  String? failure;

  /// Tells apart two repositories' plugins with the same name.
  static String keyOf(Map item) => '${item['id']}/${item['key'] ?? ''}';

  Map? find(String key) => items.where((i) => keyOf(i) == key).firstOrNull;

  /// Shows what is known, then asks the repositories.
  Future<void> open() async {
    await _read(const ['store']);
    await refresh();
  }

  /// Installed things a repository has a newer version of.
  List<Map> get updates => items.where(hasUpdate).toList();

  /// Reads the list for the note in Settings, and asks the repositories when they were last
  /// asked more than [_checkEvery] ago.
  Future<void> check() async {
    await _read(const ['store']);
    final asked = repos
        .where((r) => r['enabled'] == true)
        .map((r) => (r['seen'] as num?)?.toInt() ?? 0)
        .fold<int>(0, (a, b) => a > b ? a : b);
    final now = DateTime.now().millisecondsSinceEpoch;
    if (now - asked > _checkEvery.inMilliseconds && now - _checked > 600000) {
      _checked = now; // offline, not again at every visit
      await refresh();
    }
  }

  static const _checkEvery = Duration(hours: 12);
  int _checked = 0;

  Future<void> refresh() async {
    if (refreshing) return;
    refreshing = true;
    notifyListeners();
    await _read(const ['store', '--refresh']);
    refreshing = false;
    notifyListeners();
  }

  Future<void> _read(List<String> command) async {
    try {
      final reply = await core.run(command);
      if (reply is! Map || reply['items'] is! List) return;
      items = (reply['items'] as List).cast<Map>();
      // Only a refresh asks the repositories; until the next one their last problem stays shown.
      final problems = {
        if (!command.contains('--refresh'))
          for (final r in repos) r['url']: r['error'],
      };
      repos = [
        for (final r in (reply['repos'] as List? ?? const []).cast<Map>())
          {'error': ?problems[r['url']], ...r},
      ];
      error = null;
    } catch (e) {
      error = plainError(e);
    }
    notifyListeners();
  }

  Future<bool> install(Map item) {
    final id = '${item['id']}';
    final several = items.where((i) => i['id'] == id).length > 1;
    return _change(item, [
      'install',
      several ? '${item['repo_name']}/$id' : id,
    ]);
  }

  /// Installs every update that can be, until one fails.
  Future<void> updateAll() async {
    for (final item in updates) {
      if ('${item['refused'] ?? ''}'.isNotEmpty) continue;
      if (!await install(item)) return;
    }
  }

  /// Saves what a plugin keeps on this device as a file in [folder]; returns its path.
  Future<String?> exportData(Map item, String folder) async {
    final reply = await _data(item, ['export', '${item['id']}', folder]);
    return reply is Map ? '${reply['path']}' : null;
  }

  Future<bool> importData(Map item, String file) async =>
      await _data(item, ['import', '${item['id']}', file]) != null;

  Future<bool> deleteData(Map item) async =>
      await _data(item, ['delete', '${item['id']}']) != null;

  Future<dynamic> _data(Map item, List<String> command) async {
    if (working != null) return null;
    working = keyOf(item);
    failed = failure = null;
    notifyListeners();
    try {
      final reply = await core.run(['plugin-data', ...command]);
      await _read(const ['store']);
      return reply;
    } catch (e) {
      failed = working;
      failure = plainError(e);
      return null;
    } finally {
      working = null;
      notifyListeners();
    }
  }

  Future<bool> remove(Map item) async {
    final done = await _change(item, ['remove', '${item['id']}']);
    // The app runs these two tunnels itself where the system has none.
    try {
      if (done && item['id'] == 'tailnet') await core.enableTailnet(false);
      if (done && item['id'] == 'wireguard') await core.enableWireguard(false);
    } catch (_) {
      // Nothing was running.
    }
    return done;
  }

  Future<bool> _change(Map item, List<String> command) async {
    if (working != null) return false;
    working = keyOf(item);
    failed = failure = null;
    notifyListeners();
    try {
      await core.runDownload(command, (event) {
        if (event['download'] case final Map progress when working != null) {
          download = progress;
          notifyListeners();
        }
      });
      await Addons.of(core).load();
      await _read(const ['store']);
      return true;
    } catch (e) {
      failed = working;
      failure = plainError(e);
      return false;
    } finally {
      working = download = null;
      notifyListeners();
    }
  }
}

String megabytes(Object? bytes) =>
    '${(((bytes as num?) ?? 0) / 1e6).toStringAsFixed(1)} MB';

/// The size of what a plugin saved: often only a few settings.
String dataSize(Object? bytes) {
  final n = (bytes as num?) ?? 0;
  return n < 100000 ? '${(n / 1000).ceil()} KB' : megabytes(n);
}

bool isInstalled(Map item) => item['on'] == true;

/// An offer newer than what is installed.
bool hasUpdate(Map item) => isInstalled(item) && item['update'] == true;

IconData storeIcon(Map item) => switch (item['type']) {
  'app' => Icons.desktop_windows_outlined,
  'addon' => addonIcon('${item['id']}'),
  _ when item['link'] == true => Icons.cable_outlined,
  _ => Icons.extension_outlined,
};

class StoreScreen extends StatefulWidget {
  const StoreScreen({super.key, required this.core, this.links = false});
  final CoreBridge core;

  /// Whether it opens with only what connects devices.
  final bool links;
  @override
  State<StoreScreen> createState() => _StoreScreenState();
}

enum _Show { all, installed, links }

class _StoreScreenState extends State<StoreScreen> {
  late final _store = AddonStore.of(widget.core);
  late final _addons = Addons.of(widget.core);
  final _search = TextEditingController();
  late _Show _show = widget.links ? _Show.links : _Show.all;
  String? _repo;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addPostFrameCallback((_) => _store.open());
  }

  @override
  void dispose() {
    _search.dispose();
    super.dispose();
  }

  /// The chosen repository, unless it was removed or turned off meanwhile.
  String? get _from =>
      _store.items.any((i) => i['repo'] == _repo) ? _repo : null;

  List<Map> get _visible {
    final words = _search.text.toLowerCase().split(' ')
      ..removeWhere((w) => w.isEmpty);
    return [
      for (final i in _store.items)
        if ((_from == null || i['repo'] == _from) &&
            switch (_show) {
              _Show.all => true,
              _Show.installed => isInstalled(i),
              _Show.links => i['link'] == true,
            } &&
            words.every(
              '${i['id']} ${i['name']} ${i['about']}'.toLowerCase().contains,
            ))
          i,
    ];
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: Listenable.merge([_store, _addons, _search]),
    builder: (context, _) {
      final problems = _store.repos.where(
        (r) => r['enabled'] == true && '${r['error'] ?? ''}'.isNotEmpty,
      );
      return Scaffold(
        appBar: AppBar(
          title: const Text('Add-ons'),
          actions: [
            IconButton(
              onPressed: _store.refreshing ? null : _store.refresh,
              icon: const Icon(Icons.refresh),
              tooltip: 'Look for new add-ons',
            ),
            PopupMenuButton<void>(
              key: const ValueKey('store-menu'),
              itemBuilder: (_) => [
                PopupMenuItem(
                  onTap: () => openPackages(context, widget.core),
                  child: const Text('Downloaded packages'),
                ),
              ],
            ),
          ],
        ),
        body: SafeArea(
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 720),
              child: RefreshIndicator(
                onRefresh: _store.refresh,
                child: ListView(
                  padding: const EdgeInsets.fromLTRB(16, 8, 16, 36),
                  children: [
                    if (_addons.catalog.isEmpty && _addons.error != null)
                      ..._recovery(context)
                    else ...[
                      TextField(
                        key: const ValueKey('store-search'),
                        controller: _search,
                        textInputAction: TextInputAction.search,
                        decoration: InputDecoration(
                          prefixIcon: const Icon(Icons.search),
                          hintText: 'Search add-ons and plugins',
                          suffixIcon: _search.text.isEmpty
                              ? null
                              : IconButton(
                                  tooltip: 'Clear',
                                  icon: const Icon(Icons.close),
                                  onPressed: _search.clear,
                                ),
                        ),
                      ),
                      const SizedBox(height: 8),
                      _filters(),
                      ListTile(
                        key: const ValueKey('repositories'),
                        contentPadding: const EdgeInsets.symmetric(
                          horizontal: 4,
                        ),
                        leading: const Icon(Icons.source_outlined),
                        title: const Text('Repositories'),
                        subtitle: Text(
                          {
                            for (final r in _store.repos)
                              if (r['enabled'] == true) '${r['name']}',
                          }.join(', '),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        ),
                        trailing: const Icon(Icons.chevron_right),
                        onTap: () => openRepositories(context, widget.core),
                      ),
                      if (_store.error case final error?) _Problem(error),
                      for (final r in problems)
                        _Problem('${r['name']}: ${r['error']}'),
                      ..._updates(context),
                      for (final i in _visible)
                        if (!hasUpdate(i))
                          _ItemCard(core: widget.core, item: i),
                      if (_visible.isEmpty &&
                          _store.items.isNotEmpty &&
                          !_store.refreshing)
                        const Padding(
                          padding: EdgeInsets.symmetric(vertical: 32),
                          child: Center(child: Text('Nothing found')),
                        ),
                      if (_addons.catalog.isNotEmpty &&
                          _search.text.isEmpty &&
                          _from == null &&
                          _show != _Show.links)
                        ServerAddonRows(
                          key: const ValueKey('servers'),
                          core: widget.core,
                        ),
                    ],
                  ],
                ),
              ),
            ),
          ),
        ),
      );
    },
  );

  /// What has a newer version stands first, under its own heading.
  List<Widget> _updates(BuildContext context) {
    final updates = _visible.where(hasUpdate).toList();
    if (updates.isEmpty) return const [];
    final titles = Theme.of(context).textTheme.titleSmall;
    return [
      Padding(
        key: const ValueKey('store-updates'),
        padding: const EdgeInsets.fromLTRB(4, 8, 4, 4),
        child: Row(
          children: [
            Expanded(child: Text('Updates · ${updates.length}', style: titles)),
            if (updates.length > 1)
              TextButton(
                key: const ValueKey('update-all'),
                onPressed: _store.working != null ? null : _store.updateAll,
                child: const Text('Update all'),
              ),
          ],
        ),
      ),
      for (final i in updates) _ItemCard(core: widget.core, item: i),
      if (updates.length < _visible.length)
        Padding(
          padding: const EdgeInsets.fromLTRB(4, 16, 4, 4),
          child: Text('Everything else', style: titles),
        ),
    ];
  }

  List<Widget> _recovery(BuildContext context) => [
    _Problem(_addons.error!),
    const SizedBox(height: 8),
    OutlinedButton(
      onPressed: _addons.busy
          ? null
          : () async {
              await _addons.recover();
              await _store.open();
            },
      child: const Text('Restore previous choices'),
    ),
  ];

  Widget _filters() {
    final offering = {for (final i in _store.items) i['repo']};
    final repos = [
      for (final r in _store.repos)
        if (offering.contains(r['url'])) r,
    ];
    return SingleChildScrollView(
      scrollDirection: Axis.horizontal,
      child: Row(
        spacing: 8,
        children: [
          for (final (show, label) in [
            (_Show.all, 'All'),
            (_Show.installed, 'Installed'),
            (_Show.links, 'Connections'),
          ])
            ChoiceChip(
              key: ValueKey('show-${show.name}'),
              label: Text(label),
              selected: _show == show,
              onSelected: (_) => setState(() => _show = show),
            ),
          if (repos.length > 1)
            for (final r in repos)
              FilterChip(
                key: ValueKey('repo-${r['url']}'),
                label: Text('${r['name']}'),
                selected: _from == r['url'],
                onSelected: (on) =>
                    setState(() => _repo = on ? '${r['url']}' : null),
              ),
        ],
      ),
    );
  }
}

class _Problem extends StatelessWidget {
  const _Problem(this.text);
  final String text;
  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.symmetric(vertical: 6, horizontal: 4),
    child: Text(
      text,
      style: TextStyle(color: Theme.of(context).colorScheme.error),
    ),
  );
}

/// "Covey · 6.2 MB", or that it is installed and which of its extras are on.
String _origin(Map item, Addons addons) => [
  // First, so that a narrow screen never cuts the new version off.
  if (hasUpdate(item)) '${item['installed']} → ${item['version']}',
  if ('${item['repo_name'] ?? ''}'.isNotEmpty)
    '${item['repo_name']}'
  else if (item['type'] == 'addon' && !isInstalled(item))
    'Included, nothing to download',
  if (isInstalled(item) && !hasUpdate(item)) ...[
    'Installed',
    if (item['type'] == 'addon') ?_extrasOn('${item['id']}', addons),
  ] else if (!isInstalled(item) && (item['size'] as num? ?? 0) > 0)
    megabytes(item['size']),
].join(' · ');

String? _extrasOn(String id, Addons addons) {
  final extras = addons.catalog.where((d) => d['parent'] == id);
  if (extras.isEmpty) return null;
  final on = extras.where((d) => addons.has('${d['id']}'));
  return on.isEmpty ? 'choose extras' : on.map((d) => d['name']).join(', ');
}

class _ItemCard extends StatelessWidget {
  const _ItemCard({required this.core, required this.item});
  final CoreBridge core;
  final Map item;
  @override
  Widget build(BuildContext context) {
    final store = AddonStore.of(core);
    final key = AddonStore.keyOf(item);
    final small = Theme.of(context).textTheme.bodySmall;
    return Card(
      clipBehavior: Clip.antiAlias,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          ListTile(
            key: ValueKey('item-${item['id']}'),
            leading: Icon(storeIcon(item)),
            title: Text('${item['name']}'),
            subtitle: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  '${item['about'] ?? ''}',
                  maxLines: 3,
                  overflow: TextOverflow.ellipsis,
                ),
                const SizedBox(height: 2),
                Text(
                  _origin(item, Addons.of(core)),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: small,
                ),
              ],
            ),
            trailing: _InstallButton(core: core, item: item),
            onTap: () => Navigator.push<void>(
              context,
              MaterialPageRoute(
                builder: (_) => StoreItemScreen(core: core, itemKey: key),
              ),
            ),
          ),
          _Progress(store: store, itemKey: key),
          if (item['id'] == 'tray' && isInstalled(item))
            LinuxTrayHint(core: core),
        ],
      ),
    );
  }
}

/// Install or Update; nothing for what is installed and current.
class _InstallButton extends StatelessWidget {
  const _InstallButton({required this.core, required this.item});
  final CoreBridge core;
  final Map item;
  @override
  Widget build(BuildContext context) {
    final store = AddonStore.of(core);
    if (isInstalled(item) && !hasUpdate(item)) {
      return const Icon(Icons.chevron_right);
    }
    return FilledButton.tonal(
      key: ValueKey('install-${item['id']}'),
      onPressed: store.working != null || '${item['refused'] ?? ''}'.isNotEmpty
          ? null
          : () => store.install(item),
      child: Text(hasUpdate(item) ? 'Update' : 'Install'),
    );
  }
}

/// How far an item's download is, or what went wrong with it.
class _Progress extends StatelessWidget {
  const _Progress({required this.store, required this.itemKey});
  final AddonStore store;
  final String itemKey;
  @override
  Widget build(BuildContext context) {
    if (store.failed == itemKey && store.failure != null) {
      return Padding(
        key: const ValueKey('addon-error'),
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 14),
        child: Text(
          store.failure!,
          style: TextStyle(color: Theme.of(context).colorScheme.error),
        ),
      );
    }
    if (store.working != itemKey || store.download == null) {
      return const SizedBox.shrink();
    }
    return DownloadRow(store.download!);
  }
}

/// One add-on or plugin.
class StoreItemScreen extends StatelessWidget {
  const StoreItemScreen({super.key, required this.core, required this.itemKey});
  final CoreBridge core;
  final String itemKey;

  Future<void> _remove(BuildContext context, Map item) async {
    final addons = Addons.of(core);
    final going = [
      for (final d in addons.catalog)
        if (d['parent'] == item['id'] && addons.has('${d['id']}')) d['name'],
    ];
    final size = (item['data'] as num?) ?? 0;
    var data = false;
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('Remove ${item['name']}?'),
        content: StatefulBuilder(
          builder: (_, setState) => Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                [
                  if (going.isNotEmpty)
                    'This also turns off ${going.join(', ')}.',
                  if (item['link'] == true) 'Devices you reach only this way are out of reach until you install it again.',
                  if (data)
                    'Everything it saved here is deleted and cannot be brought back.'
                  else
                    'Your data stays on this device.',
                ].join(' '),
              ),
              if (size > 0)
                CheckboxListTile(
                  key: const ValueKey('remove-data'),
                  contentPadding: EdgeInsets.zero,
                  controlAffinity: ListTileControlAffinity.leading,
                  value: data,
                  onChanged: (v) => setState(() => data = v == true),
                  title: Text('Delete its data (${dataSize(size)})'),
                ),
            ],
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Remove'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    final store = AddonStore.of(core);
    if (await store.remove(item) && data) await store.deleteData(item);
  }

  Future<void> _export(BuildContext context, Map item) async {
    final messenger = ScaffoldMessenger.of(context);
    final folder = await LocalPathPicker.show(
      context,
      core,
      title: 'Save the data of ${item['name']} in',
      pickFolder: true,
    );
    if (folder == null || folder.isEmpty) return;
    final path = await AddonStore.of(core).exportData(item, folder.first);
    if (path != null) {
      messenger.showSnackBar(
        SnackBar(
          duration: const Duration(seconds: 4),
          content: Text('Saved as $path. It can contain passwords.'),
        ),
      );
    }
  }

  Future<void> _import(BuildContext context, Map item) async {
    final messenger = ScaffoldMessenger.of(context);
    final picked = await LocalPathPicker.show(
      context,
      core,
      title: 'Exported data (.coveydata)',
    );
    if (picked == null || picked.isEmpty || !context.mounted) return;
    if (((item['data'] as num?) ?? 0) > 0 &&
        !await _sure(
          context,
          'Replace the data of ${item['name']}?',
          'Its settings and everything it saved on this device are replaced by '
              '${picked.first.split('/').last}.',
          'Replace',
        )) {
      return;
    }
    if (await AddonStore.of(core).importData(item, picked.first)) {
      messenger.showSnackBar(
        SnackBar(
          duration: const Duration(seconds: 4),
          content: Text('${item['name']} has the imported data.'),
        ),
      );
    }
  }

  Future<void> _delete(BuildContext context, Map item) async {
    if (await _sure(
      context,
      'Delete the data of ${item['name']}?',
      'Its settings and everything it saved on this device '
          '(${dataSize(item['data'])}) are deleted and cannot be brought back.',
      'Delete',
    )) {
      await AddonStore.of(core).deleteData(item);
    }
  }

  Future<bool> _sure(
    BuildContext context,
    String title,
    String text,
    String action,
  ) async =>
      await showDialog<bool>(
        context: context,
        builder: (c) => AlertDialog(
          title: Text(title),
          content: Text(text),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(c, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(c, true),
              child: Text(action),
            ),
          ],
        ),
      ) ==
      true;

  @override
  Widget build(BuildContext context) {
    final store = AddonStore.of(core);
    final addons = Addons.of(core);
    return ListenableBuilder(
      listenable: Listenable.merge([store, addons]),
      builder: (context, _) {
        final item = store.find(itemKey);
        if (item == null) {
          return Scaffold(
            appBar: AppBar(),
            body: const Center(child: Text('This is no longer offered.')),
          );
        }
        final id = '${item['id']}';
        final on = isInstalled(item);
        final plugin = item['type'] == 'plugin';
        final refused = '${item['refused'] ?? ''}';
        final theme = Theme.of(context);
        final data = (item['data'] as num?) ?? 0;
        return Scaffold(
          appBar: AppBar(
            title: Text('${item['name']}'),
            actions: [
              if (plugin && (on || data > 0))
                PopupMenuButton<void>(
                  key: const ValueKey('plugin-data-menu'),
                  enabled: store.working == null,
                  itemBuilder: (_) => [
                    if (on && data > 0)
                      PopupMenuItem(
                        onTap: () => _export(context, item),
                        child: const Text('Export data…'),
                      ),
                    if (on)
                      PopupMenuItem(
                        onTap: () => _import(context, item),
                        child: const Text('Import data…'),
                      ),
                    if (!on)
                      PopupMenuItem(
                        onTap: () => _delete(context, item),
                        child: const Text('Delete its data…'),
                      ),
                  ],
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
                    Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      spacing: 16,
                      children: [
                        Icon(storeIcon(item), size: 40),
                        Expanded(child: Text('${item['about'] ?? ''}')),
                      ],
                    ),
                    const SizedBox(height: 16),
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      children: [
                        if (!on || hasUpdate(item))
                          _InstallButton(core: core, item: item),
                        if (on && item['page'] == true)
                          _OpenPage(core: core, id: id),
                        // The window does not remove itself (`covey remove gui` does).
                        if (on && item['type'] != 'app')
                          OutlinedButton(
                            key: ValueKey('remove-$id'),
                            onPressed: store.working != null
                                ? null
                                : () => _remove(context, item),
                            child: const Text('Remove'),
                          ),
                      ],
                    ),
                    const SizedBox(height: 8),
                    _Progress(store: store, itemKey: itemKey),
                    if (refused.isNotEmpty)
                      _Problem('Cannot be installed: it $refused.'),
                    for (final (label, value) in [
                      ('From', '${item['repo_name'] ?? ''}'),
                      ('Installed version', '${item['installed'] ?? ''}'),
                      if (!on || hasUpdate(item))
                        ('Version', '${item['version'] ?? ''}'),
                      if ((item['size'] as num? ?? 0) > 0)
                        ('Download', megabytes(item['size'])),
                      if (plugin && data > 0)
                        (
                          'Data',
                          on
                              ? dataSize(data)
                              : '${dataSize(data)} from before; used again when you install it',
                        ),
                      ('Website', '${item['website'] ?? ''}'),
                    ])
                      if (value.isNotEmpty) _Fact(label, value),
                    if (plugin) ...[
                      const SizedBox(height: 8),
                      for (final (has, icon, text) in [
                        (
                          item['command'],
                          Icons.terminal,
                          'Adds commands: covey run $id',
                        ),
                        (
                          item['background'],
                          Icons.autorenew,
                          'Works in the background while it is installed',
                        ),
                        (
                          item['link'],
                          Icons.cable_outlined,
                          'Connects your devices in its own way. Install it on both.',
                        ),
                      ])
                        if (has == true)
                          ListTile(
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            leading: Icon(icon),
                            title: Text(text),
                          ),
                      Text(
                        'Not made by Covey. It runs with Covey’s own rights and can read your files.',
                        style: theme.textTheme.bodySmall,
                      ),
                      if (on) _PluginSettings(core: core, id: id),
                    ],
                    if (on && !plugin) ..._extras(context, addons, id),
                    if (on && id == 'mcp') McpConnect(core: core),
                  ],
                ),
              ),
            ),
          ),
        );
      },
    );
  }

  List<Widget> _extras(BuildContext context, Addons addons, String id) {
    final extras = addons.catalog.where((d) => d['parent'] == id).toList();
    if (extras.isEmpty) return const [];
    return [
      Padding(
        padding: const EdgeInsets.fromLTRB(4, 20, 4, 4),
        child: Text('Extras', style: Theme.of(context).textTheme.titleSmall),
      ),
      for (final d in extras) AddonSwitchCard(core: core, addon: d),
    ];
  }
}

class _Fact extends StatelessWidget {
  const _Fact(this.label, this.value);
  final String label;
  final String value;
  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.symmetric(vertical: 4),
    child: Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        SizedBox(
          width: 136,
          child: Text(label, style: Theme.of(context).textTheme.bodySmall),
        ),
        Expanded(child: SelectableText(value)),
      ],
    ),
  );
}

class _OpenPage extends StatelessWidget {
  const _OpenPage({required this.core, required this.id});
  final CoreBridge core;
  final String id;
  @override
  Widget build(BuildContext context) => FilledButton(
    key: ValueKey('open-$id'),
    onPressed: () async {
      final messenger = ScaffoldMessenger.of(context);
      try {
        final reply = await core.run(['open', id]) as Map;
        await core.openPage('${reply['url']}');
      } catch (e) {
        messenger.showSnackBar(SnackBar(content: Text(plainError(e))));
      }
    },
    child: const Text('Open'),
  );
}

/// The settings of a plugin that has any, as the JSON it reads.
class _PluginSettings extends StatefulWidget {
  const _PluginSettings({required this.core, required this.id});
  final CoreBridge core;
  final String id;
  @override
  State<_PluginSettings> createState() => _PluginSettingsState();
}

class _PluginSettingsState extends State<_PluginSettings> {
  Object? _settings;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final reply = await widget.core.run(['run', widget.id, 'config', 'get']);
      if (mounted) setState(() => _settings = reply);
    } catch (_) {
      // It has no settings.
    }
  }

  @override
  Widget build(BuildContext context) => _settings == null
      ? const SizedBox.shrink()
      : ListTile(
          key: const ValueKey('plugin-settings'),
          contentPadding: EdgeInsets.zero,
          leading: const Icon(Icons.tune),
          title: const Text('Settings'),
          trailing: const Icon(Icons.chevron_right),
          onTap: () async {
            final text = await editSettings(
              context,
              title: 'Settings',
              settings: _settings,
              save: (text) => widget.core.run([
                'run',
                widget.id,
                'config',
                'set',
              ], input: text),
            );
            if (text != null) await _load();
          },
        );
}

/// Edits a plugin's settings as JSON. [save] may refuse them; the text is returned once it did not.
Future<String?> editSettings(
  BuildContext context, {
  required String title,
  required Object? settings,
  required Future<dynamic> Function(String text) save,
}) => showDialog<String>(
  context: context,
  builder: (_) => _SettingsDialog(title: title, settings: settings, save: save),
);

class _SettingsDialog extends StatefulWidget {
  const _SettingsDialog({
    required this.title,
    required this.settings,
    required this.save,
  });
  final String title;
  final Object? settings;
  final Future<dynamic> Function(String text) save;
  @override
  State<_SettingsDialog> createState() => _SettingsDialogState();
}

class _SettingsDialogState extends State<_SettingsDialog> {
  late final _text = TextEditingController(
    text: const JsonEncoder.withIndent('  ').convert(widget.settings),
  );
  String? _error;
  bool _saving = false;

  @override
  void dispose() {
    _text.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      await widget.save(_text.text);
      if (mounted) Navigator.pop(context, _text.text);
    } catch (e) {
      if (mounted) {
        setState(() {
          _saving = false;
          _error = plainError(e);
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text(widget.title),
    content: SizedBox(
      width: 480,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Flexible(
            child: TextField(
              key: const ValueKey('settings-text'),
              controller: _text,
              maxLines: null,
              minLines: 4,
              autocorrect: false,
              enableSuggestions: false,
              keyboardType: TextInputType.multiline,
              inputFormatters: [LengthLimitingTextInputFormatter(1 << 20)],
              style: const TextStyle(fontFamily: 'monospace', fontSize: 13),
            ),
          ),
          if (_error case final error?) _Problem(error),
        ],
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        onPressed: _saving ? null : _save,
        child: const Text('Save'),
      ),
    ],
  );
}
