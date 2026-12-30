// The services a paired Server Agent runs: they follow this and other devices' add-ons, and the owner can change them here.
import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';
import 'addons.dart';
import 'device_kind.dart';

Future<void> openServerAddons(
  BuildContext context,
  CoreBridge core,
  String peer,
  String name,
) => Navigator.push<void>(
  context,
  MaterialPageRoute(
    builder: (_) => ServerAddonsScreen(core: core, peer: peer, name: name),
  ),
);

/// One row per paired Server Agent, with what keeps it from following this device's add-ons.
class ServerAddonRows extends StatefulWidget {
  const ServerAddonRows({super.key, required this.core});
  final CoreBridge core;
  @override
  State<ServerAddonRows> createState() => _ServerAddonRowsState();
}

class _ServerAddonRowsState extends State<ServerAddonRows>
    with AutomaticKeepAliveClientMixin {
  @override
  bool get wantKeepAlive => true; // scrolling does not ask the servers again

  late final _addons = Addons.of(widget.core);
  late int _revision = _addons.revision;
  List<Map> _servers = const [];
  int _asked = 0;
  Timer? _later;

  @override
  void initState() {
    super.initState();
    _addons.addListener(_changed);
    _load(retry: true);
  }

  @override
  void dispose() {
    _later?.cancel();
    _addons.removeListener(_changed);
    super.dispose();
  }

  void _changed() {
    if (_addons.revision == _revision) return;
    _revision = _addons.revision;
    _load(settle: true);
  }

  /// Reads the list. The agent delivers a change in the background, so it is read once more
  /// a little later while something may still be on its way.
  Future<void> _load({bool retry = false, bool settle = false}) async {
    final ask = ++_asked;
    Future<bool> read(List<String> command) async {
      try {
        final reply = await widget.core.run(command);
        if (!mounted || ask != _asked || reply is! Map) return false;
        setState(
          () => _servers = (reply['servers'] as List? ?? const []).cast<Map>(),
        );
        return true;
      } catch (_) {
        return false; // an earlier core has no server list
      }
    }

    if (!await read(['server-addons'])) return;
    final waiting = _servers.any((s) => s['problem'] != null);
    if (_servers.isEmpty || !settle && !(retry && waiting)) return;
    if (retry && waiting && !await read(['server-addons', 'retry'])) return;
    _later?.cancel();
    _later = Timer(const Duration(seconds: 4), () {
      if (ask == _asked) read(['server-addons']);
    });
  }

  @override
  Widget build(BuildContext context) {
    super.build(context);
    return Column(
      children: [
        for (final s in _servers)
          ListTile(
            key: ValueKey('server-addons-${s['peer']}'),
            leading: const Icon(serverAgentIcon),
            title: Text('${s['name']}'),
            subtitle: Text(switch (s['problem']) {
              'offline' => 'Offline. It gets your changes when it is back.',
              'denied' =>
                'Allow this device Terminal and commands on ${s['name']} so it can follow your add-ons.',
              _ => 'Server. Follows the add-ons on your devices.',
            }),
            trailing: const Icon(Icons.chevron_right),
            onTap: () => openServerAddons(
              context,
              widget.core,
              '${s['peer']}',
              '${s['name']}',
            ),
          ),
      ],
    );
  }
}

class ServerAddonsScreen extends StatefulWidget {
  const ServerAddonsScreen({
    super.key,
    required this.core,
    required this.peer,
    required this.name,
  });
  final CoreBridge core;
  final String peer;
  final String name;
  @override
  State<ServerAddonsScreen> createState() => _ServerAddonsScreenState();
}

class _ServerAddonsScreenState extends State<ServerAddonsScreen> {
  // The last answer per server, so reopening shows it at once.
  static final _last = Expando<Map<String, List<Map>>>();
  late final _cache = _last[widget.core] ??= {};
  late List<Map>? _addons = _cache[widget.peer];
  bool _busy = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _run(const []);
  }

  Future<void> _run(List<String> change) async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      final reply = await widget.core.run([
        'server-addons',
        widget.peer,
        ...change,
      ]) as Map;
      _addons = _cache[widget.peer] = (reply['addons'] as List).cast<Map>();
      _error = null;
    } catch (e) {
      final text = plainError(e);
      _error = text.contains('server_addons_denied')
          ? 'Allow this device Terminal and commands on ${widget.name} to change its services.'
          : text.contains('remote 404')
          ? '${widget.name} runs an earlier Covey with every service on. Update it to choose.'
          : 'Could not reach ${widget.name}.';
    }
    if (mounted) setState(() => _busy = false);
  }

  Future<void> _toggle(Map a, bool on) async {
    final users = (a['used_by'] as List? ?? const []).join(', ');
    if (!on && users.isNotEmpty) {
      final ok = await showDialog<bool>(
        context: context,
        builder: (c) => AlertDialog(
          title: Text('Turn off ${a['name']}?'),
          content: Text(
            'Used by $users. What it saved stays on ${widget.name}.',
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
      if (ok != true || !mounted) return;
    }
    await _run([on ? 'on' : 'off', '${a['id']}']);
  }

  @override
  Widget build(BuildContext context) {
    final addons = _addons;
    return Scaffold(
      appBar: AppBar(
        title: Text('${widget.name} services'),
        actions: [
          IconButton(
            onPressed: _busy ? null : () => _run(const []),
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
                  'A service comes with an add-on on one of your devices and leaves with the last one. What you turn on here stays.',
                ),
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
                if (addons == null && _error == null)
                  const Padding(
                    padding: EdgeInsets.all(32),
                    child: Center(child: LateProgress()),
                  ),
                for (final a in addons ?? const <Map>[])
                  Card(
                    child: SwitchListTile(
                      key: ValueKey('server-addon-${a['id']}'),
                      secondary: Icon(addonIcon('${a['id']}')),
                      title: Text('${a['name']}'),
                      subtitle: Text(
                        [
                          '${a['about']}',
                          if ((a['used_by'] as List? ?? const []).isNotEmpty)
                            'Used by ${(a['used_by'] as List).join(', ')}',
                        ].join('\n'),
                      ),
                      value: a['on'] == true,
                      onChanged: _busy || _error != null
                          ? null
                          : (v) => _toggle(a, v),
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
