// The signed packages on this device (add-on programs, helpers, files for setting up computers): what is installed, one from a file or a paired device, and the developer option for another download server.
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';
import 'addons.dart';

/// What a package ID is for, in plain words. [core] knows the names of add-ons.
String packageLabel(String id, [CoreBridge? core]) {
  final parts = id.split('-');
  if (parts.length != 3) return id;
  final kind = parts[2];
  final android = parts[0] == 'android';
  if (kind == 'core') {
    return 'Setup for ${android ? 'Termux' : 'Linux'} (${parts[1] == 'aarch64' ? 'ARM' : 'PC'})';
  }
  return switch (kind) {
    'syncthing' => 'Sync engine',
    'tailnet' => 'Built-in Tailscale',
    'wireguard' => 'Built-in WireGuard',
    'gpu' => 'GPU readings',
    'gui' => 'Covey app',
    _ => _addonName(kind, core) ?? kind,
  };
}

String? _addonName(String kind, CoreBridge? core) => core == null
    ? null
    : Addons.of(core).catalog.where((d) => d['id'] == kind).firstOrNull?['name']
          as String?;

/// Whether a package is not removed here: it goes with its add-on's switch, or is this app.
bool _followsSwitch(String id, CoreBridge core) =>
    id.endsWith('-gui') || _addonName(id.split('-').last, core) != null;

String _mb(Object? bytes) =>
    '${(((bytes as num?) ?? 0) / 1e6).toStringAsFixed(1)} MB';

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
  Map _source = {};
  final _address = TextEditingController();

  @override
  void initState() {
    super.initState();
    _run(() => widget.core.run(['packages', 'list']));
    _setSource(const []);
  }

  @override
  void dispose() {
    _address.dispose();
    super.dispose();
  }

  /// Reads or changes where packages come from.
  Future<void> _setSource(List<String> change) async {
    try {
      final reply = await widget.core.run(['packages', 'source', ...change]);
      if (!mounted || reply is! Map || reply['url'] == null) return;
      setState(() {
        _error = null;
        _source = reply;
        _address.text = reply['url'] == reply['default'] ? '' : reply['url'];
      });
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    }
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
          title: Text('Remove ${packageLabel(id, widget.core)}?'),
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
      appBar: AppBar(title: const Text('Packages')),
      body: SafeArea(
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 720),
            child: ListView(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 36),
              children: [
                Text(
                  _supported == false
                      ? 'This development build has everything inside, so there is nothing to install here.'
                      : 'What Covey downloaded for your add-ons and connections. It accepts only packages signed by its publisher.',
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
                      title: Text(packageLabel('${entry['id']}', widget.core)),
                      subtitle: Text(
                        '${entry['version']} · ${_mb(entry['bytes'])}',
                      ),
                      trailing: _followsSwitch('${entry['id']}', widget.core)
                          ? null
                          : PopupMenuButton<String>(
                              key: ValueKey('package-menu-${entry['id']}'),
                              enabled: !_busy,
                              onSelected: (action) => _change(action, entry),
                              itemBuilder: (_) => [
                                if (entry['previous'] != null)
                                  const PopupMenuItem(
                                    value: 'rollback',
                                    child: Text(
                                      'Go back to the earlier version',
                                    ),
                                  ),
                                const PopupMenuItem(
                                  value: 'remove',
                                  child: Text('Remove'),
                                ),
                              ],
                            ),
                    ),
                  ),
                if (_supported == true && _source.isNotEmpty) ...[
                  const SizedBox(height: 12),
                  SwitchListTile(
                    key: const ValueKey('any-server'),
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Any download server'),
                    subtitle: const Text(
                      'Developer option: also allows plain HTTP and this device. Packages must still be signed by Covey.',
                    ),
                    value: _source['any_server'] == true,
                    onChanged: (on) =>
                        _setSource(['any-server', on ? 'on' : 'off']),
                  ),
                  if (_source['any_server'] == true) const SizedBox(height: 12),
                  if (_source['any_server'] == true)
                    TextField(
                      key: const ValueKey('server-address'),
                      controller: _address,
                      keyboardType: TextInputType.url,
                      autocorrect: false,
                      decoration: InputDecoration(
                        labelText: 'Server address',
                        hintText: 'http://localhost:8740',
                        suffixIcon: IconButton(
                          tooltip: 'Save address',
                          icon: const Icon(Icons.check),
                          onPressed: _saveAddress,
                        ),
                      ),
                      onSubmitted: (_) => _saveAddress(),
                    ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }

  Future<void> _saveAddress() async {
    FocusScope.of(context).unfocus();
    final address = _address.text.trim();
    await _setSource(['any-server', 'on', if (address.isNotEmpty) address]);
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
            title: Text(packageLabel('${pack['id']}', widget.core)),
            subtitle: Text(
              '${peer['name']} · ${pack['version']} · ${_mb(pack['bytes'])}',
            ),
            onTap: () =>
                Navigator.pop(context, ('${peer['id']}', '${pack['id']}')),
          ),
      ],
    ),
  );
}
