import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/screen_cache.dart';
import 'access_screen.dart';
import 'addons.dart';
import 'device_groups.dart';
import 'network_rules.dart';
import '../core/ui_helpers.dart';

/// What a paired device may use on this device, in plain words. Each row is one service; the
/// terminal row includes running commands. The first change turns what is allowed today into a
/// grant for this device alone, so nothing else shifts. Tags and ACL rules stay for setting many
/// devices at once, and a device with no grant of its own follows them.
class DeviceAccessCard extends StatefulWidget {
  const DeviceAccessCard({
    super.key,
    required this.core,
    required this.peerId,
    required this.deviceName,
    this.onChanged,
  });

  final CoreBridge core;
  final String peerId;
  final String deviceName;
  final VoidCallback? onChanged;

  @override
  State<DeviceAccessCard> createState() => _DeviceAccessCardState();
}

class _DeviceAccessCardState extends State<DeviceAccessCard> {
  bool _loading = true;
  bool _busy = false;
  bool _explicit = false;
  Set<String> _allowed = {};
  List<String> _tags = const [];
  String? _error;
  DeviceGroups? _groups;

  /// Agent SSH switched off under Networks → Services refuses every terminal,
  /// whatever this card grants.
  bool _agentSshOff = false;

  /// This device's relay class ('trusted', 'limited', 'off' or 'owner'), shown only when this
  /// device owns a relay and so decides who may use it.
  String? _relayClass;

  @override
  void initState() {
    super.initState();
    final core = widget.core;
    _groups = ScreenCache.read(core, 'device-groups');
    _relayClass = ScreenCache.read(core, 'relay-class:${widget.peerId}');
    _agentSshOff = ScreenCache.read<bool>(core, 'agent-ssh-off') ?? false;
    if (ScreenCache.read<Map>(core, 'access:${widget.peerId}') case final c?) {
      _read(c);
    }
    unawaited(_loadGroups());
    unawaited(_loadRelay());
    unawaited(_loadAgentSsh());
    _load();
  }

  Future<void> _loadAgentSsh() async {
    try {
      final rules = await NetworkRules.load(widget.core);
      final off = !rules.allows('agent_ssh');
      ScreenCache.write(widget.core, 'agent-ssh-off', off);
      if (mounted) setState(() => _agentSshOff = off);
    } catch (_) {
      /* Older cores have no network policy. */
    }
  }

  Future<void> _loadRelay() async {
    try {
      final reply = await widget.core.run(['relay', 'settings']);
      if (reply is! Map || reply['owner'] != true) return;
      final settings = reply['settings'] as Map? ?? const {};
      final relays = settings['relays'] as List? ?? const [];
      if (settings['enabled'] != true || relays.isEmpty) return;
      final owners = {
        for (final o in reply['owners'] as List? ?? const []) '$o',
      };
      final peers = settings['peers'] as Map? ?? const {};
      final relayClass = owners.contains(widget.peerId)
          ? 'owner'
          : '${peers[widget.peerId] ?? 'off'}';
      ScreenCache.write(
        widget.core,
        'relay-class:${widget.peerId}',
        relayClass,
      );
      if (mounted) setState(() => _relayClass = relayClass);
    } catch (_) {
      /* No relay set up, or an older core. */
    }
  }

  Future<void> _setRelayClass(String value) async {
    if (_busy || value == _relayClass) return;
    setState(() => _busy = true);
    try {
      await widget.core.run(['relay', 'approve', widget.peerId, value]);
      if (mounted) setState(() => _relayClass = value);
      if (value == 'trusted' || value == 'limited') {
        // A device paired outside a relay invitation has no relays yet: hand it
        // ours now if it is reachable; otherwise the next connection does.
        unawaited(
          widget.core
              .run(['relay-offer', widget.peerId])
              .then<void>((_) {}, onError: (Object _) {}),
        );
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          SnackBar(content: Text('Could not save: ${plainError(e)}')),
        );
      }
      await _loadRelay();
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _loadGroups() async {
    try {
      final g = await DeviceGroups.load(widget.core);
      ScreenCache.write(widget.core, 'device-groups', g);
      if (mounted) setState(() => _groups = g);
    } catch (_) {
      /* Older cores have no groups. */
    }
  }

  Future<void> _changeGroup() async {
    final current = _groups?.of(widget.peerId)?.id ?? 'owner';
    final id = await askDeviceGroup(
      context,
      widget.core,
      deviceId: widget.peerId,
      deviceName: widget.deviceName,
      initial: current,
    );
    if (id == null) return;
    await _loadGroups();
    await _load();
    widget.onChanged?.call();
  }

  Future<void> _load() async {
    try {
      _apply(await widget.core.run(['access', widget.peerId]));
    } catch (e) {
      if (mounted) {
        setState(() {
          _loading = false;
          _error = plainError(e);
        });
      }
    }
  }

  void _apply(Object? reply) {
    if (reply is! Map) return;
    ScreenCache.write(widget.core, 'access:${widget.peerId}', reply);
    if (mounted) setState(() => _read(reply));
  }

  void _read(Map reply) {
    final decisions = (reply['decisions'] as List? ?? const [])
        .whereType<Map>();
    _loading = false;
    _error = null;
    _explicit = reply['explicit'] == true;
    _allowed = {
      for (final d in decisions)
        if (d['allowed'] == true) '${d['resource']}',
    };
    _tags = [for (final t in reply['tags'] as List? ?? const []) '$t'];
  }

  Future<void> _write(Set<String> next) async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      if (!_explicit) {
        await widget.core.run(['access', widget.peerId, 'start']);
      }
      final list = next.isEmpty ? 'none' : next.join(',');
      _apply(await widget.core.run(['access', widget.peerId, 'set', list]));
      widget.onChanged?.call();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          SnackBar(content: Text('Could not save: ${plainError(e)}')),
        );
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _reset() async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      _apply(await widget.core.run(['access', widget.peerId, 'reset']));
      widget.onChanged?.call();
    } catch (_) {
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  /// Turns the resources of one row on or off, keeping everything else.
  Set<String> _with(
    Set<String> on,
    Iterable<String> group,
    Set<String> value,
  ) => {...on.difference(group.toSet()), ...value};

  Widget _switchRow({
    required String key,
    required IconData icon,
    required String title,
    required String subtitle,
    required Set<String> resources,
  }) {
    final on = resources.every(_allowed.contains);
    return SwitchListTile(
      key: ValueKey('access-$key'),
      secondary: Icon(icon),
      title: Text(title),
      subtitle: Text(subtitle),
      value: on,
      onChanged: _busy
          ? null
          : (v) => _write(_with(_allowed, resources, v ? resources : {})),
    );
  }

  Widget _levelRow({
    required String key,
    required IconData icon,
    required String title,
    required String subtitle,
    required List<(String, String, Set<String>)> levels, // label, id, resources
  }) {
    var current = levels.first.$2;
    for (final l in levels) {
      if (l.$3.isNotEmpty && l.$3.every(_allowed.contains)) current = l.$2;
    }
    final all = {for (final l in levels) ...l.$3};
    final choice = DropdownButton<String>(
      key: ValueKey('access-$key-level'),
      value: current,
      onChanged: _busy
          ? null
          : (v) {
              if (v == null) return;
              final level = levels.firstWhere((l) => l.$2 == v);
              _write(_with(_allowed, all, level.$3));
            },
      items: [
        for (final l in levels)
          DropdownMenuItem(value: l.$2, child: Text(l.$1)),
      ],
    );
    // Beside a wide choice the text has no room on a phone, so the choice goes below it.
    return LayoutBuilder(
      builder: (context, box) {
        final narrow = box.maxWidth < 420;
        return ListTile(
          key: ValueKey('access-$key'),
          leading: Icon(icon),
          title: Text(title),
          subtitle: narrow
              ? Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [Text(subtitle), choice],
                )
              : Text(subtitle),
          trailing: narrow ? null : choice,
        );
      },
    );
  }

  bool _has(String scope) => accessAvailable(widget.core, scope);

  /// Follows the add-ons: a permission shows only while this device has what it is for.
  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: Addons.of(widget.core),
    builder: (context, _) => _card(context),
  );

  Widget _card(BuildContext context) {
    final name = widget.deviceName;
    final anyService = accessAddons.keys.any(_has);
    return Card(
      key: const ValueKey('device-access-card'),
      margin: const EdgeInsets.symmetric(vertical: 8),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 8),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
              child: Text(
                'What $name can use on this device',
                style: Theme.of(context).textTheme.titleMedium,
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
              child: Text(
                !anyService
                    ? 'This device has no add-on that others can use yet. What they can use shows here once you install one, such as Files or Remote terminal.'
                    : _explicit
                    ? 'Set for this device. Tags and ACL rules do not apply to it.'
                    : 'Following tags and ACL rules. Change anything here to decide for this device alone.',
                key: const ValueKey('access-mode'),
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ),
            if (_groups != null)
              ListTile(
                key: const ValueKey('access-group'),
                dense: true,
                leading: const Icon(Icons.group_work_outlined),
                title: Text(_groups!.of(widget.peerId)?.name ?? 'No group'),
                subtitle: const Text(
                  'Changing the group sets this device’s access to the group’s.',
                ),
                trailing: TextButton(
                  key: const ValueKey('access-group-change'),
                  onPressed: _busy ? null : _changeGroup,
                  child: const Text('Change'),
                ),
              ),
            if (_loading)
              const SizedBox.shrink()
            else if (_error != null)
              Padding(
                padding: const EdgeInsets.all(16),
                child: Text('Could not load: $_error'),
              )
            else ...[
              if (_has('files:browse'))
                _levelRow(
                  key: 'files',
                  icon: Icons.folder_outlined,
                  title: 'Files',
                  subtitle: 'Browse and download what this device shares.',
                  levels: const [
                    ('Off', 'off', <String>{}),
                    ('Browse', 'browse', {'files:browse'}),
                    (
                      'Browse & download',
                      'read',
                      {'files:browse', 'files:read'},
                    ),
                  ],
                ),
              if (_has('desktop:view'))
                _levelRow(
                  key: 'desktop',
                  icon: Icons.screen_share_outlined,
                  title: 'Remote desktop',
                  subtitle: 'See this screen, or see and control it.',
                  levels: const [
                    ('Off', 'off', <String>{}),
                    ('View', 'view', {'desktop:view'}),
                    ('Control', 'control', {'desktop:view', 'desktop:control'}),
                  ],
                ),
              if (_has('hub:names'))
                _levelRow(
                  key: 'hub',
                  icon: Icons.hub_outlined,
                  title: 'Agent Hub',
                  subtitle:
                      'Rules, memories, guides, sessions and credentials of the agents here. '
                      'Read still asks for this device’s PIN before a credential opens.',
                  levels: const [
                    ('Off', 'off', <String>{}),
                    ('Names only', 'names', {'hub:names'}),
                    ('Read', 'read', {'hub:names', 'hub:read'}),
                    (
                      'Manage',
                      'manage',
                      {'hub:names', 'hub:read', 'hub:manage'},
                    ),
                  ],
                ),
              if (_has('ssh'))
                _switchRow(
                  key: 'ssh',
                  icon: Icons.terminal,
                  title: 'SSH',
                  subtitle: _agentSshOff
                      ? 'Agent SSH is off on this device (Networks → Services), so no terminal opens.'
                      : 'Open a terminal and run commands. Allowing it allows both.',
                  resources: const {'ssh'},
                ),
              if (_has('share:text') || _has('share:file'))
                _switchRow(
                  key: 'share',
                  icon: Icons.send_outlined,
                  title: 'Quick Share',
                  subtitle: !_has('share:file')
                      ? 'Send text here.'
                      : !_has('share:text')
                      ? 'Send files and folders here.'
                      : 'Send text, files and folders here.',
                  resources: {
                    if (_has('share:text')) 'share:text',
                    if (_has('share:file')) 'share:file',
                  },
                ),
              if (_has('sync'))
                _switchRow(
                  key: 'sync',
                  icon: Icons.sync,
                  title: 'Folder sync',
                  subtitle: 'Keep folders in step with this device.',
                  resources: const {'sync'},
                ),
              if (_relayClass case final relayClass?
                  when hasAddon(widget.core, 'relay'))
                ListTile(
                  key: const ValueKey('access-relay'),
                  leading: const Icon(Icons.cloud_sync_outlined),
                  title: const Text('Covey relay'),
                  subtitle: Text(switch (relayClass) {
                    'owner' => 'A relay owner, like this device.',
                    'trusted' =>
                      'Reaches every approved device through the relays.',
                    'limited' => 'Reaches only the owners through the relays.',
                    _ => 'Cannot use the relays.',
                  }),
                  trailing: relayClass == 'owner'
                      ? null
                      : DropdownButton<String>(
                          key: const ValueKey('access-relay-level'),
                          value: relayClass,
                          onChanged: _busy
                              ? null
                              : (v) {
                                  if (v != null) _setRelayClass(v);
                                },
                          items: const [
                            DropdownMenuItem(value: 'off', child: Text('Off')),
                            DropdownMenuItem(
                              value: 'limited',
                              child: Text('Limited'),
                            ),
                            DropdownMenuItem(
                              value: 'trusted',
                              child: Text('Trusted'),
                            ),
                          ],
                        ),
                ),
              ExpansionTile(
                key: const ValueKey('access-more'),
                title: const Text('More'),
                children: [
                  if (_has('termux'))
                    _switchRow(
                      key: 'termux',
                      icon: Icons.folder_special_outlined,
                      title: 'Termux files',
                      subtitle: 'Reach Termux’s own files on a phone.',
                      resources: const {'termux'},
                    ),
                  if (_has('actions'))
                    _switchRow(
                      key: 'actions',
                      icon: Icons.bolt_outlined,
                      title: 'Agent actions',
                      subtitle: 'Let it trigger actions on this device.',
                      resources: const {'actions'},
                    ),
                  _switchRow(
                    key: 'link',
                    icon: Icons.link,
                    title: 'Direct link setup',
                    subtitle: 'Let it start hotspot and Wi-Fi Direct links.',
                    resources: const {'link'},
                  ),
                  _switchRow(
                    key: 'introduce',
                    icon: Icons.group_add_outlined,
                    title: 'Introduce my other devices',
                    subtitle: 'Let it pair my other devices with this one. They get no more than it has here.',
                    resources: const {'introduce'},
                  ),
                ],
              ),
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 16),
                child: Wrap(
                  spacing: 8,
                  runSpacing: 4,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    for (final t in _tags) Chip(label: Text(t)),
                    if (_explicit)
                      TextButton(
                        key: const ValueKey('access-reset'),
                        onPressed: _busy ? null : _reset,
                        child: const Text('Use tags and rules instead'),
                      ),
                    TextButton.icon(
                      key: const ValueKey('device-manage-acl'),
                      onPressed: () async {
                        await Navigator.push<void>(
                          context,
                          MaterialPageRoute(
                            builder: (_) =>
                                AccessScreen(core: widget.core, initialTab: 1),
                          ),
                        );
                        if (!mounted) return;
                        await _loadGroups();
                        await _load();
                      },
                      icon: const Icon(Icons.security_outlined),
                      label: const Text('Groups, tags & rules'),
                    ),
                  ],
                ),
              ),
            ],
          ],
        ),
      ),
    );
  }
}
