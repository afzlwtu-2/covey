import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/screen_cache.dart';

/// Optional Covey relay servers (docs/RELAY.md). Without a relay Covey stays local-only:
/// direct LAN, Tailscale and WireGuard routes. Any device can add a relay by its domain
/// or IP; the owner device also decides which paired devices may use it.
class RelayScreen extends StatefulWidget {
  const RelayScreen({super.key, required this.core});
  final CoreBridge core;

  @override
  State<RelayScreen> createState() => _RelayScreenState();
}

class _RelayScreenState extends State<RelayScreen> {
  final _hostCtrl = TextEditingController();
  final _ownerCtrl = TextEditingController();
  bool _loading = true;
  bool _busy = false;
  String? _error;
  bool _owner = false;
  String _deviceId = '';
  List<String> _owners = const [];
  Map<String, dynamic> _settings = const {};
  Map<String, dynamic> _agent = const {};
  Map<String, dynamic> _relayErrors = const {};
  List<Map<String, dynamic>> _peers = const [];
  // Every paired device by ID, so a non-owner can name the owner it is waiting on.
  Map<String, String> _pairedNames = const {};
  // Owner picker: a paired device chosen from the list, or a typed device ID.
  String? _ownerPick;
  bool _typeOwnerId = false;

  List<Map<String, dynamic>> get _relays => [
    for (final r in _settings['relays'] as List? ?? const [])
      Map<String, dynamic>.from(r as Map),
  ];

  @override
  void initState() {
    super.initState();
    if (ScreenCache.read<List>(widget.core, 'relay') case final cached?) {
      _applySettings(cached[0] as Map<String, dynamic>, cached[1] as List);
    }
    if (ScreenCache.read<Map>(widget.core, 'relay-status') case final live?) {
      _applyStatus(live);
    }
    unawaited(_load());
  }

  void _applySettings(Map<String, dynamic> res, List paired) {
    final owner = res['owner'] == true;
    _owner = owner;
    _deviceId = '${res['device'] ?? ''}';
    _owners = [for (final o in res['owners'] as List? ?? const []) '$o'];
    _settings = Map<String, dynamic>.from(res['settings'] as Map? ?? {});
    _peers = owner ? paired.cast<Map<String, dynamic>>() : const [];
    _pairedNames = {for (final p in paired) '${p['id']}': '${p['name']}'};
    _loading = false;
  }

  void _applyStatus(Map res) {
    _agent = Map<String, dynamic>.from(res['agent'] as Map? ?? {});
    _relayErrors = Map<String, dynamic>.from(res['relay_errors'] as Map? ?? {});
  }

  @override
  void dispose() {
    _hostCtrl.dispose();
    _ownerCtrl.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final res = Map<String, dynamic>.from(
        await widget.core.run(['relay', 'settings']) as Map,
      );
      final paired = [
        for (final p in await widget.core.run(['peers']) as List)
          if ((p as Map)['status'] == 'paired') Map<String, dynamic>.from(p),
      ];
      ScreenCache.write(widget.core, 'relay', [res, paired]);
      if (!mounted) return;
      setState(() => _applySettings(res, paired));
      // Live state needs the network; load it without blocking the screen.
      unawaited(_loadStatus());
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = _message(e);
          _loading = false;
        });
      }
    }
  }

  Future<void> _loadStatus() async {
    try {
      final res = Map<String, dynamic>.from(
        await widget.core.run(['relay', 'status']) as Map,
      );
      ScreenCache.write(widget.core, 'relay-status', res);
      if (!mounted) return;
      setState(() => _applyStatus(res));
    } catch (_) {}
  }

  /// Wake on demand: the agent drops its relay connections when idle and the relay wakes
  /// it with a push when a paired device connects (relay doze on|off).
  Widget _wakeOnDemand(bool relaysOn) {
    final on = _settings['doze'] == true;
    final registered = _agent['push_registered'] == true;
    final idle = (_settings['doze_idle'] as num?)?.toInt() ?? 120;
    final String subtitle;
    if (!registered) {
      subtitle =
          'Waiting for a push token. It needs Google Play services; without '
          'it this device stays always online.';
    } else if (!on) {
      subtitle =
          'Always online: relay connections stay open. Turn on to drop them '
          'after ${idle ~/ 60} min without use and be woken by a push when a '
          'paired device connects. Saves battery on mobile data.';
    } else if (_agent['dozing'] == true) {
      subtitle =
          'Dozing: no relay connections. A paired device that connects wakes '
          'this device within a few seconds. Direct LAN stays reachable.';
    } else {
      subtitle =
          'Awake: relay connections close after ${idle ~/ 60} min without '
          'use.';
    }
    return SwitchListTile(
      key: const ValueKey('relay-doze-switch'),
      contentPadding: EdgeInsets.zero,
      value: on,
      title: const Text('Wake on demand'),
      subtitle: Text(subtitle),
      onChanged: _busy || !relaysOn || (!registered && !on)
          ? null
          : (v) => _run(['relay', 'doze', v ? 'on' : 'off']),
    );
  }

  String _message(Object e) {
    final s = e.toString();
    final m = RegExp(r'"message":"([^"]+)"').firstMatch(s);
    return m?.group(1) ?? s;
  }

  Future<void> _run(List<String> args) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await widget.core.run(args);
      await _load();
    } catch (e) {
      if (mounted) setState(() => _error = _message(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  String _state(String name) {
    final relays = Map<String, dynamic>.from(_agent['relays'] as Map? ?? {});
    final raw = relays[name] is String
        ? relays[name] as String
        : _relayErrors[name] is String
        ? _relayErrors[name] as String
        : null;
    if (raw != null) {
      if (raw.contains('not_approved') ||
          raw.contains('waiting for owner approval')) {
        return 'waiting for owner approval';
      }
      if (raw == 'connected') return raw;
      if (raw.contains('unreachable') || raw.contains('dial')) {
        return 'cannot reach the relay';
      }
      return raw;
    }
    return _agent.isEmpty ? 'checking…' : 'not connected';
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final relays = _relays;
    final enabled = _settings['enabled'] == true;
    final peerClasses = Map<String, dynamic>.from(
      _settings['peers'] as Map? ?? {},
    );
    final waiting = [
      for (final p in _peers)
        if (peerClasses['${p['id']}'] == null) p,
    ];
    final approved = [
      for (final p in _peers)
        if (peerClasses['${p['id']}'] != null) p,
    ];
    return Scaffold(
      appBar: AppBar(
        title: const Text('Relays'),
        actions: [
          IconButton(
            tooltip: 'Refresh',
            onPressed: _busy ? null : () => unawaited(_load()),
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: _loading
          ? const SizedBox.shrink()
          : ListView(
              padding: const EdgeInsets.all(16),
              children: [
                Text(
                  'Optional. Without a relay Covey stays local-only and uses '
                  'direct, Tailscale and WireGuard routes. A relay joins '
                  'encrypted streams between your devices when no direct route '
                  'works, such as mobile data to a home computer. It cannot read '
                  'them.',
                  style: theme.textTheme.bodyMedium,
                ),
                const SizedBox(height: 16),
                Row(
                  children: [
                    Expanded(
                      child: TextField(
                        key: const ValueKey('relay-host-field'),
                        controller: _hostCtrl,
                        enabled: !_busy,
                        decoration: const InputDecoration(
                          labelText: 'Relay domain or IP',
                          hintText: 'relay.example.com',
                        ),
                        onSubmitted: (_) => _add(),
                      ),
                    ),
                    const SizedBox(width: 8),
                    FilledButton(
                      key: const ValueKey('relay-add-button'),
                      onPressed: _busy ? null : _add,
                      child: const Text('Add'),
                    ),
                  ],
                ),
                if (_busy) const LinearProgressIndicator(),
                if (_error != null)
                  Padding(
                    padding: const EdgeInsets.only(top: 8),
                    child: Text(
                      _error!,
                      key: const ValueKey('relay-error'),
                      style: TextStyle(color: theme.colorScheme.error),
                    ),
                  ),
                const SizedBox(height: 12),
                if (relays.isEmpty)
                  const ListTile(
                    contentPadding: EdgeInsets.zero,
                    leading: Icon(Icons.cloud_off_outlined),
                    title: Text('No relay'),
                    subtitle: Text('Covey is local-only.'),
                  )
                else ...[
                  SwitchListTile(
                    key: const ValueKey('relay-enabled-switch'),
                    contentPadding: EdgeInsets.zero,
                    value: enabled,
                    title: const Text('Use relays'),
                    onChanged: _busy
                        ? null
                        : (v) => _run(['relay', v ? 'enable' : 'disable']),
                  ),
                  for (final r in relays)
                    ListTile(
                      key: ValueKey('relay-${r['name']}'),
                      contentPadding: EdgeInsets.zero,
                      leading: Icon(
                        _state('${r['name']}') == 'connected'
                            ? Icons.cloud_done_outlined
                            : Icons.cloud_queue_outlined,
                      ),
                      title: Text('${r['name']}'),
                      subtitle: Text(
                        '${Uri.tryParse('${r['url']}')?.host ?? r['url']} · '
                        '${enabled ? _state('${r['name']}') : 'off'}',
                      ),
                      trailing: IconButton(
                        tooltip: 'Remove ${r['name']}',
                        onPressed: _busy
                            ? null
                            : () => _run(['relay', 'remove', '${r['name']}']),
                        icon: const Icon(Icons.delete_outline),
                      ),
                    ),
                  if (_agent['push'] != null || _settings['doze'] == true)
                    _wakeOnDemand(enabled),
                  if (!_owner && _settings['fleet'] is String)
                    _ownerNote(theme, _settings['fleet'] as String),
                  if (_deviceId.isNotEmpty)
                    ListTile(
                      key: const ValueKey('relay-device-id'),
                      contentPadding: EdgeInsets.zero,
                      title: const Text('This device ID'),
                      subtitle: SelectableText(
                        _deviceId,
                        style: theme.textTheme.bodySmall,
                      ),
                      trailing: IconButton(
                        tooltip: 'Copy device ID',
                        icon: const Icon(Icons.copy_outlined),
                        onPressed: () => unawaited(
                          Clipboard.setData(ClipboardData(text: _deviceId)),
                        ),
                      ),
                    ),
                ],
                if (_owner && relays.isNotEmpty) ...[
                  const SizedBox(height: 16),
                  Text('Devices', style: theme.textTheme.titleMedium),
                  Text(
                    'What a device may do through the relays (a relay only '
                    'carries traffic between paired devices):',
                    style: theme.textTheme.bodySmall,
                  ),
                  const _RelayClassHelp(),
                  for (final p in waiting)
                    Card(
                      key: ValueKey('relay-waiting-${p['id']}'),
                      margin: const EdgeInsets.only(top: 8),
                      child: Padding(
                        padding: const EdgeInsets.all(12),
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Row(
                              children: [
                                const Icon(Icons.hourglass_top_outlined),
                                const SizedBox(width: 8),
                                Expanded(
                                  child: Text(
                                    '${p['name']} is waiting for your approval',
                                    style: theme.textTheme.titleSmall,
                                  ),
                                ),
                              ],
                            ),
                            const SizedBox(height: 4),
                            Text(
                              'Approve it to let this device use the relays.',
                              style: theme.textTheme.bodySmall,
                            ),
                            const SizedBox(height: 8),
                            Wrap(
                              spacing: 8,
                              runSpacing: 8,
                              children: [
                                FilledButton(
                                  key: ValueKey(
                                    'relay-approve-limited-${p['id']}',
                                  ),
                                  onPressed: _busy
                                      ? null
                                      : () => _run([
                                          'relay',
                                          'approve',
                                          '${p['id']}',
                                          'limited',
                                        ]),
                                  child: const Text('Approve as limited'),
                                ),
                                OutlinedButton(
                                  key: ValueKey(
                                    'relay-approve-trusted-${p['id']}',
                                  ),
                                  onPressed: _busy
                                      ? null
                                      : () => _run([
                                          'relay',
                                          'approve',
                                          '${p['id']}',
                                          'trusted',
                                        ]),
                                  child: const Text('Approve as trusted'),
                                ),
                              ],
                            ),
                          ],
                        ),
                      ),
                    ),
                  for (final p in approved)
                    ListTile(
                      key: ValueKey('relay-peer-${p['id']}'),
                      contentPadding: EdgeInsets.zero,
                      title: Text('${p['name']}'),
                      trailing: DropdownButton<String>(
                        value: peerClasses['${p['id']}'] as String? ?? 'off',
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
                        onChanged: _busy
                            ? null
                            : (v) => _run([
                                'relay',
                                'approve',
                                '${p['id']}',
                                v ?? 'off',
                              ]),
                      ),
                    ),
                  if (_peers.isEmpty)
                    const Text(
                      'No paired devices yet. Pair a device first, then approve it here.',
                    ),
                  const SizedBox(height: 16),
                  Text('Owners', style: theme.textTheme.titleMedium),
                  Text(
                    'An owner approves devices and can make another device an '
                    'owner or remove one. Owners see every device on the relays '
                    'but never pair with each other, so they cannot reach each '
                    "other's files, terminals or desktops.",
                    style: theme.textTheme.bodySmall,
                  ),
                  for (final o in _owners)
                    ListTile(
                      key: ValueKey('relay-owner-$o'),
                      contentPadding: EdgeInsets.zero,
                      leading: const Icon(Icons.verified_user_outlined),
                      title: Text(
                        o == _deviceId
                            ? 'This device'
                            : '${o.substring(0, 12)}…',
                      ),
                      subtitle: o == _deviceId
                          ? null
                          : Text(o, style: theme.textTheme.bodySmall),
                      trailing: IconButton(
                        key: ValueKey('relay-owner-remove-$o'),
                        tooltip: 'Remove owner',
                        icon: const Icon(Icons.person_remove_outlined),
                        onPressed: _busy || _owners.length < 2
                            ? null
                            : () => _run(['relay', 'owner', 'remove', o]),
                      ),
                    ),
                  _ownerPicker(theme),
                  const SizedBox(height: 12),
                  ListTile(
                    contentPadding: EdgeInsets.zero,
                    title: const Text('New invitations'),
                    subtitle: const Text(
                      'Relay access given to a device that pairs with an invitation: Off = none, Limited = reaches only the owners, Trusted = reaches every approved device',
                    ),
                    trailing: DropdownButton<String>(
                      key: const ValueKey('relay-invite-class'),
                      value: _settings['invite_class'] as String? ?? 'limited',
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
                      onChanged: _busy
                          ? null
                          : (v) =>
                                _run(['relay', 'invite-class', v ?? 'limited']),
                    ),
                  ),
                ],
              ],
            ),
    );
  }

  /// Makes another device an owner: pick one of the paired devices, or type an ID for a device
  /// that is not paired here.
  Widget _ownerPicker(ThemeData theme) {
    final candidates = [
      for (final p in _peers)
        if (!_owners.contains('${p['id']}')) p,
    ];
    final typing = _typeOwnerId || candidates.isEmpty;
    final picked = candidates.any((p) => '${p['id']}' == _ownerPick)
        ? _ownerPick
        : null;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Expanded(
              child: typing
                  ? TextField(
                      key: const ValueKey('relay-owner-field'),
                      controller: _ownerCtrl,
                      enabled: !_busy,
                      decoration: const InputDecoration(
                        labelText: 'Make a device an owner',
                        hintText: 'Device ID shown on that device',
                      ),
                      onSubmitted: (_) => _addOwner(),
                    )
                  : DropdownButtonFormField<String>(
                      key: const ValueKey('relay-owner-pick'),
                      initialValue: picked,
                      isExpanded: true,
                      decoration: const InputDecoration(
                        labelText: 'Make a paired device an owner',
                      ),
                      items: [
                        for (final p in candidates)
                          DropdownMenuItem(
                            value: '${p['id']}',
                            child: Text(
                              '${p['name']}',
                              overflow: TextOverflow.ellipsis,
                            ),
                          ),
                      ],
                      onChanged: _busy
                          ? null
                          : (v) => setState(() => _ownerPick = v),
                    ),
            ),
            const SizedBox(width: 8),
            FilledButton(
              key: const ValueKey('relay-owner-add'),
              onPressed: _busy || (!typing && picked == null)
                  ? null
                  : _addOwner,
              child: const Text('Add owner'),
            ),
          ],
        ),
        if (candidates.isNotEmpty)
          Align(
            alignment: AlignmentDirectional.centerStart,
            child: TextButton(
              key: const ValueKey('relay-owner-toggle-id'),
              onPressed: _busy
                  ? null
                  : () => setState(() => _typeOwnerId = !_typeOwnerId),
              child: Text(
                typing
                    ? 'Choose from paired devices'
                    : 'Use a device ID instead',
              ),
            ),
          ),
      ],
    );
  }

  /// Tells a device that is waiting which device can approve it, by name.
  Widget _ownerNote(ThemeData theme, String fleet) {
    final name = _pairedNames[fleet];
    final short = '${fleet.substring(0, 12)}…';
    final text = name != null
        ? 'Waiting devices are approved on $name. Open Covey there, go to '
              'Networks → Transports → Covey relay → Manage relays, and approve this device. To approve devices '
              'yourself, an owner can add this device as an owner using the '
              'device ID below.'
        : 'An owner ($short) approves devices on these relays. Pair with an '
              'owner and approve this device there from Networks → Transports → '
              'Covey relay → Manage relays, or '
              'ask an owner to add this device as an owner with the device ID '
              'below. If every owner is gone, the relay server needs a new '
              'first owner.';
    return Padding(
      padding: const EdgeInsets.only(top: 4),
      child: Text(
        text,
        key: const ValueKey('relay-owner-note'),
        style: theme.textTheme.bodySmall,
      ),
    );
  }

  void _addOwner() {
    final typing = _typeOwnerId || _peers.isEmpty;
    final id = typing
        ? _ownerCtrl.text.trim().toLowerCase()
        : (_ownerPick ?? '');
    if (id.isEmpty) return;
    unawaited(
      _run(['relay', 'owner', 'add', id]).then((_) {
        if (!mounted || _error != null) return;
        _ownerCtrl.clear();
        setState(() => _ownerPick = null);
      }),
    );
  }

  void _add() {
    final host = _hostCtrl.text.trim();
    if (host.isEmpty) return;
    unawaited(
      _run(['relay', 'add', host]).then((_) {
        if (mounted && _error == null) _hostCtrl.clear();
      }),
    );
  }
}

/// What Off, Limited and Trusted mean, shown wherever a device's relay access is chosen.
class _RelayClassHelp extends StatelessWidget {
  const _RelayClassHelp();

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    Widget row(String name, String text) => Padding(
      padding: const EdgeInsets.only(top: 4),
      child: Text.rich(
        TextSpan(
          children: [
            TextSpan(
              text: '$name  ',
              style: const TextStyle(fontWeight: FontWeight.w700),
            ),
            TextSpan(text: text),
          ],
        ),
        style: theme.textTheme.bodySmall,
      ),
    );
    return Column(
      key: const ValueKey('relay-class-help'),
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        row('Off', 'cannot use the relays at all.'),
        row(
          'Limited',
          'can use the relays, but sees and reaches only the owners. Good for '
              'a new device: it can pair and be reached by you when no direct '
              'connection works.',
        ),
        row(
          'Trusted',
          'sees and reaches every approved device, so it can connect to your '
              'other devices through the relays too. Give it only to devices '
              'you own.',
        ),
      ],
    );
  }
}
