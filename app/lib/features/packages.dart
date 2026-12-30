// Signed offline packages (Linux setup files and sync engines): install one from a file or a paired device, save it to a file, go back a version or remove it.
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';

/// What a package ID is for, in plain words.
String packageLabel(String id) {
  final parts = id.split('-');
  if (parts.length != 3) return id;
  final what = parts[2] == 'core' ? 'setup' : 'sync engine';
  final os = parts[0] == 'android' ? 'Android' : 'Linux';
  final arch = parts[1] == 'aarch64' ? 'ARM' : 'PC';
  return '$os $what ($arch)';
}

String _mib(Object? bytes) =>
    '${(((bytes as num?) ?? 0) / 1048576).toStringAsFixed(1)} MiB';

Future<void> openPackages(BuildContext context, CoreBridge core) =>
    Navigator.push<void>(
      context,
      MaterialPageRoute(builder: (_) => PackageScreen(core: core)),
    );

class PackageScreen extends StatefulWidget {
  const PackageScreen({super.key, required this.core});
  final CoreBridge core;
  @override
  State<PackageScreen> createState() => _PackageScreenState();
}

class _PackageScreenState extends State<PackageScreen> {
  Map _packages = {};
  bool _busy = false;
  bool? _supported;
  String? _error;

  @override
  void initState() {
    super.initState();
    _run(() => widget.core.run(['packages', 'list']));
  }

  Future<void> _run(Future<dynamic> Function() action) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final reply = await action();
      if (!mounted || reply is! Map || reply['packages'] is! Map) return;
      setState(() {
        _supported = reply['supported'] == true;
        _packages = reply['packages'] as Map;
      });
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _installFile() => _run(() async {
    final core = widget.core;
    if (core is LocalCore) {
      return core.withPickedFile(
        (path) => core.run(['packages', 'install', path]),
      );
    }
    final file = await core.pickShareFile();
    if (file == null) return null;
    return core.run(['packages', 'install', '${file['path']}']);
  });

  Future<void> _fromDevice() async {
    final choice = await showModalBottomSheet<(String, String)>(
      context: context,
      useSafeArea: true,
      builder: (_) => _OfferedPackages(core: widget.core),
    );
    if (choice == null || !mounted) return;
    await _run(() => widget.core.run(['packages-pull', choice.$1, choice.$2]));
  }

  Future<void> _change(String action, Map entry) async {
    final id = '${entry['id']}';
    if (action == 'remove') {
      final ok = await showDialog<bool>(
        context: context,
        builder: (c) => AlertDialog(
          title: Text('Remove ${packageLabel(id)}?'),
          content: Text(
            entry['previous'] == null
                ? 'Your folders and devices stay as they are.'
                : 'This also removes its earlier version. Your folders and devices stay as they are.',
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
      if (ok != true || !mounted) return;
    }
    await _run(() => widget.core.run(['packages', action, id]));
  }

  @override
  Widget build(BuildContext context) {
    final entries = _packages.values.whereType<Map>().toList();
    return Scaffold(
      appBar: AppBar(title: const Text('Offline packages')),
      body: SafeArea(
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 720),
            child: ListView(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 36),
              children: [
                Text(
                  _supported == false
                      ? 'This build carries its tools inside the app, so there is nothing to install here.'
                      : 'Files that setting up Linux computers and folder sync need. Covey accepts only packages signed by its publisher.',
                ),
                const SizedBox(height: 12),
                if (_supported == true) ...[
                  FilledButton.icon(
                    key: const ValueKey('package-file'),
                    onPressed: _busy ? null : _installFile,
                    icon: const Icon(Icons.file_open_outlined),
                    label: const Text('Install from a file'),
                  ),
                  const SizedBox(height: 8),
                  OutlinedButton.icon(
                    key: const ValueKey('package-device'),
                    onPressed: _busy ? null : _fromDevice,
                    icon: const Icon(Icons.devices_outlined),
                    label: const Text('Get from a paired device'),
                  ),
                ],
                if (_error case final error?)
                  Padding(
                    padding: const EdgeInsets.symmetric(vertical: 12),
                    child: Text(
                      error,
                      style: TextStyle(
                        color: Theme.of(context).colorScheme.error,
                      ),
                    ),
                  ),
                for (final entry in entries)
                  Card(
                    child: ListTile(
                      title: Text(packageLabel('${entry['id']}')),
                      subtitle: Text(
                        '${entry['version']} · ${_mib(entry['bytes'])}',
                      ),
                      trailing: PopupMenuButton<String>(
                        key: ValueKey('package-menu-${entry['id']}'),
                        enabled: !_busy,
                        onSelected: (action) => _change(action, entry),
                        itemBuilder: (_) => [
                          if (entry['previous'] != null)
                            const PopupMenuItem(
                              value: 'rollback',
                              child: Text('Go back to the earlier version'),
                            ),
                          const PopupMenuItem(
                            value: 'remove',
                            child: Text('Remove'),
                          ),
                        ],
                      ),
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Asks each paired device what it can hand on; the choice is (device ID, package ID).
class _OfferedPackages extends StatefulWidget {
  const _OfferedPackages({required this.core});
  final CoreBridge core;
  @override
  State<_OfferedPackages> createState() => _OfferedPackagesState();
}

class _OfferedPackagesState extends State<_OfferedPackages> {
  final _found = <(Map, Map)>[];
  bool _searching = true;

  @override
  void initState() {
    super.initState();
    _search();
  }

  Future<void> _search() async {
    try {
      final peers = (await widget.core.run(['peers']) as List)
          .whereType<Map>()
          .where((p) => p['status'] == 'paired');
      await Future.wait([
        for (final peer in peers)
          () async {
            try {
              final reply = await widget.core.run([
                'packages-offered',
                '${peer['id']}',
              ]) as Map;
              if (!mounted) return;
              setState(() {
                for (final pack
                    in (reply['packages'] as List).whereType<Map>()) {
                  _found.add((peer, pack));
                }
              });
            } catch (_) {
              // Off, out of reach or an earlier Covey: it offers nothing.
            }
          }(),
      ]);
    } catch (_) {
      // Without a device list there is nothing to offer.
    }
    if (mounted) setState(() => _searching = false);
  }

  @override
  Widget build(BuildContext context) => SafeArea(
    child: ListView(
      shrinkWrap: true,
      padding: const EdgeInsets.symmetric(vertical: 12),
      children: [
        if (_searching)
          const ListTile(
            leading: SizedBox.square(
              dimension: 20,
              child: CircularProgressIndicator(strokeWidth: 2),
            ),
            title: Text('Asking your devices…'),
          )
        else if (_found.isEmpty)
          const ListTile(
            title: Text('No connected device has a package to give.'),
          ),
        for (final (peer, pack) in _found)
          ListTile(
            title: Text(packageLabel('${pack['id']}')),
            subtitle: Text(
              '${peer['name']} · ${pack['version']} · ${_mib(pack['bytes'])}',
            ),
            onTap: () =>
                Navigator.pop(context, ('${peer['id']}', '${pack['id']}')),
          ),
      ],
    ),
  );
}
