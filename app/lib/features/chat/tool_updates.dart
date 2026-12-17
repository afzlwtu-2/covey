/// Agent CLI and Termux updates: the compact "N updates" line under the Agents tab's header and the sheet behind it (each tool installed → newest, update now, automatic on unmetered networks, LAN copies from paired devices, free Wi-Fi names, holds).
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/debug_trace.dart';
import 'agents_style.dart';
import 'chat_client.dart';
import 'folder_chat_tile.dart' show formatLastWorkedAgo;

/// One device's update status as the agent reports it (`GET /v1/chat/updates`).
class ToolUpdates {
  ToolUpdates(this.raw);

  final Map<String, dynamic> raw;

  List<Map<String, dynamic>> get tools => [
    for (final t in (raw['tools'] as List?) ?? const [])
      if (t is Map) Map<String, dynamic>.from(t),
  ];

  /// Tools with something newer that Covey will update.
  List<Map<String, dynamic>> get pending => [
    for (final t in tools)
      if (t['update'] == true && t['state'] != 'skipped') t,
  ];

  List<Map<String, dynamic>> get failed => [
    for (final t in tools)
      if (t['state'] == 'failed') t,
  ];

  String get plan => '${raw['plan'] ?? ''}';
  String get running => '${raw['running'] ?? ''}';
  bool get free => raw['free'] == true;
  String get why => '${raw['why'] ?? ''}';

  Map<String, dynamic> get network =>
      Map<String, dynamic>.from((raw['network'] as Map?) ?? const {});

  Map<String, dynamic> get settings =>
      Map<String, dynamic>.from((raw['settings'] as Map?) ?? const {});

  /// Missing switches are on (the agent leaves defaults out).
  bool setting(String key) => settings[key] != false;

  List<String> get freeWiFi => [
    for (final n in (settings['free_wifi'] as List?) ?? const []) '$n',
  ];

  List<String> get skip => [
    for (final n in (settings['skip'] as List?) ?? const []) '$n',
  ];

  List<Map<String, dynamic>> get holds => [
    for (final h in (raw['holds'] as List?) ?? const [])
      if (h is Map) Map<String, dynamic>.from(h),
  ];

  /// The updates activity, newest first: Covey's own updates and CLIs that updated themselves.
  List<Map<String, dynamic>> get events => [
    for (final e in ((raw['events'] as List?) ?? const []).reversed)
      if (e is Map) Map<String, dynamic>.from(e),
  ];

  int get seenAt => (raw['seen_at'] as num?)?.toInt() ?? 0;

  /// What the owner should look at: a CLI that updated itself on a metered network (a
  /// download Covey did not start), not seen yet.
  List<Map<String, dynamic>> get alerts => [
    for (final e in events)
      if (e['alert'] == true && ((e['at'] as num?)?.toInt() ?? 0) > seenAt) e,
  ];

  /// Worth a line in the list: something to install, installing, failed or an alert.
  bool get notable =>
      pending.isNotEmpty ||
      running.isNotEmpty ||
      failed.isNotEmpty ||
      alerts.isNotEmpty;

  /// Updates that are held until an unmetered network: nothing is downloading now.
  bool get waiting {
    if (pending.isEmpty || running.isNotEmpty || free || !setting('auto')) {
      return false;
    }
    final fromPeer = pending.any((t) => '${t['peer'] ?? ''}'.isNotEmpty);
    return !(fromPeer && setting('from_peers'));
  }

  /// The line's short text, its state first so a narrow screen never cuts it off:
  /// "Waiting for unmetered Wi-Fi · 3 updates".
  String get summary {
    final alert = alerts.firstOrNull;
    if (alert != null) return '${alert['text']}';
    if (running.isNotEmpty) return 'Updating $running…';
    final n = pending.length;
    final count = n == 1 ? '1 update' : '$n updates';
    final failedPart = failed.isEmpty ? null : '${failed.length} failed';
    if (n == 0) return failedPart ?? '';
    final fromPeer = pending
        .map((t) => '${t['peer'] ?? ''}')
        .firstWhere((p) => p.isNotEmpty, orElse: () => '');
    final String state;
    if (fromPeer.isNotEmpty && setting('from_peers')) {
      state = 'Copying from $fromPeer';
    } else if (!setting('auto')) {
      state = 'Automatic updates off';
    } else if (free) {
      state = 'Installing on this network';
    } else {
      state = 'Waiting for unmetered Wi-Fi';
    }
    return [state, count, ?failedPart].join(' · ');
  }
}

/// Copies new updates activity into the app's debug trace (Settings → Diagnostics), once per
/// event, so what the agent saw sits next to what the app did.
final _tracedUpTo = <String?, int>{};

void traceToolEvents(String? host, String hostName, ToolUpdates u) {
  final since = _tracedUpTo[host] ?? 0;
  var newest = since;
  for (final e in u.events.reversed) {
    final at = (e['at'] as num?)?.toInt() ?? 0;
    if (at <= since) continue;
    newest = at > newest ? at : newest;
    final text = '$hostName: ${e['text']}';
    if (e['alert'] == true) {
      DebugTrace.logError('Tool updates', text);
    } else {
      DebugTrace.logFlow('Tool updates', text);
    }
  }
  _tracedUpTo[host] = newest;
}

/// "installed → latest" or just the version.
String toolVersionText(Map<String, dynamic> t) {
  final have = '${t['installed'] ?? ''}';
  final latest = '${t['latest'] ?? ''}';
  if (t['id'] == 'termux') {
    final n = (t['packages'] as num?)?.toInt() ?? 0;
    return n == 0 ? 'up to date' : '$n packages to upgrade';
  }
  if (have.isEmpty) return 'not installed';
  if (t['update'] == true && latest.isNotEmpty) return '$have → $latest';
  return have;
}

/// The compact line in the Agents tab: one row per device with something to install.
class ToolUpdatesStrip extends StatelessWidget {
  const ToolUpdatesStrip({
    super.key,
    required this.updates,
    required this.hostName,
    required this.onOpen,
  });

  /// Device (null = this one) → its status; devices without the updates API are absent.
  final Map<String?, ToolUpdates> updates;
  final String Function(String? host) hostName;
  final void Function(String? host) onOpen;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final rows = [
      for (final e in updates.entries)
        if (e.value.notable) e,
    ];
    if (rows.isEmpty) return const SizedBox.shrink();
    final many = updates.length > 1;
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
      child: AgentsCard(
        padding: const EdgeInsets.symmetric(vertical: 2),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            for (final e in rows)
              InkWell(
                key: ValueKey('tool-updates-${e.key ?? 'local'}'),
                onTap: () => onOpen(e.key),
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(14, 8, 10, 8),
                  child: Row(
                    children: [
                      e.value.running.isNotEmpty && e.value.alerts.isEmpty
                          ? const SizedBox.square(
                              dimension: 14,
                              child: CircularProgressIndicator(
                                strokeWidth: 1.6,
                              ),
                            )
                          : Icon(
                              e.value.alerts.isNotEmpty ||
                                      e.value.failed.isNotEmpty
                                  ? Icons.error_outline
                                  : e.value.waiting
                                  // Held, not downloading: a clock, not an arrow.
                                  ? Icons.schedule
                                  : Icons.system_update_alt,
                              size: 16,
                              color:
                                  e.value.alerts.isNotEmpty ||
                                      e.value.failed.isNotEmpty
                                  ? p.danger
                                  : e.value.waiting
                                  ? p.muted
                                  : p.primary,
                            ),
                      const SizedBox(width: 8),
                      Expanded(
                        child: Text.rich(
                          TextSpan(
                            children: [
                              if (many)
                                TextSpan(
                                  text: '${hostName(e.key)} · ',
                                  style: const TextStyle(
                                    fontWeight: FontWeight.w600,
                                  ),
                                ),
                              TextSpan(
                                text: e.value.summary,
                                style: e.value.alerts.isNotEmpty
                                    ? TextStyle(color: p.danger)
                                    : null,
                              ),
                            ],
                          ),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 13, color: p.foreground),
                        ),
                      ),
                      Text(
                        _names(e.value),
                        style: TextStyle(fontSize: 11, color: p.tertiary),
                      ),
                      Icon(Icons.chevron_right, size: 18, color: p.muted),
                    ],
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }

  static String _names(ToolUpdates u) {
    final names = [for (final t in u.pending) '${t['name'] ?? t['id']}'];
    if (names.length > 2) {
      return '${names.take(2).join(', ')} +${names.length - 2}';
    }
    return names.join(', ');
  }
}

/// The sheet: tools, the network and the settings of one device.
class ToolUpdatesSheet extends StatefulWidget {
  const ToolUpdatesSheet({
    super.key,
    required this.client,
    required this.host,
    required this.hostName,
    this.initial,
    this.pollEvery = const Duration(seconds: 3),
  });

  final ChatClient client;
  final String? host;
  final String hostName;
  final ToolUpdates? initial;
  final Duration pollEvery;

  @override
  State<ToolUpdatesSheet> createState() => _ToolUpdatesSheetState();
}

class _ToolUpdatesSheetState extends State<ToolUpdatesSheet> {
  ToolUpdates? _u;
  String? _error;
  bool _checking = false;
  bool _saving = false;
  bool _settingsOpen = false;
  bool _activityOpen = false;
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    _u = widget.initial;
    unawaited(_load());
  }

  @override
  void dispose() {
    _poll?.cancel();
    super.dispose();
  }

  bool _markedSeen = false;

  void _take(Map<String, dynamic> raw) {
    final u = ToolUpdates(raw);
    traceToolEvents(widget.host, widget.hostName, u);
    // Opening the sheet shows the alerts: they stop being red on the Projects tab.
    if (!_markedSeen && u.alerts.isNotEmpty) {
      _markedSeen = true;
      widget.client.seeUpdateEvents(widget.host).catchError((_) => raw);
    }
    setState(() {
      _u = u;
      _error = null;
    });
    // Follow an update while it runs.
    _poll?.cancel();
    if (u.running.isNotEmpty) {
      _poll = Timer(widget.pollEvery, () => unawaited(_load()));
    }
  }

  Future<void> _load() async {
    try {
      final r = await widget.client.updates(widget.host);
      if (mounted) _take(r);
    } catch (e) {
      if (mounted) setState(() => _error = agentsErrorText(e));
    }
  }

  Future<void> _check() async {
    setState(() => _checking = true);
    try {
      final r = await widget.client.checkUpdates(widget.host);
      if (mounted) _take(r);
    } catch (e) {
      if (mounted) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _checking = false);
    }
  }

  Future<void> _update(Map<String, dynamic> t) async {
    final u = _u;
    if (u == null) return;
    final fromPeer = '${t['peer'] ?? ''}'.isNotEmpty && u.setting('from_peers');
    if (!u.free && !fromPeer) {
      final ok = await showDialog<bool>(
        context: context,
        builder: (c) => AlertDialog(
          title: Text('Update ${t['name'] ?? t['id']} now?'),
          content: Text(
            '${widget.hostName} is on a ${u.why.isEmpty ? 'metered network' : u.why}. '
            'The download can be hundreds of megabytes. Covey would wait for '
            'unmetered Wi-Fi or a paired device on the same network.',
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(c, false),
              child: const Text('Wait'),
            ),
            FilledButton(
              key: const ValueKey('tool-update-metered-ok'),
              onPressed: () => Navigator.pop(c, true),
              child: const Text('Download now'),
            ),
          ],
        ),
      );
      if (ok != true || !mounted) return;
    }
    try {
      await widget.client.updateTool(widget.host, '${t['id']}');
      await _load();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)
            ?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
      }
    }
  }

  Future<void> _save(Map<String, dynamic> change) async {
    final u = _u;
    if (u == null) return;
    final next = {...u.settings, ...change};
    setState(() {
      _saving = true;
      _u = ToolUpdates({...u.raw, 'settings': next});
    });
    try {
      _take(await widget.client.saveUpdateSettings(widget.host, next));
    } catch (e) {
      if (mounted) {
        setState(() => _u = u);
        ScaffoldMessenger.maybeOf(context)
            ?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
      }
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _addWiFi() async {
    final u = _u;
    if (u == null) return;
    final ctl = TextEditingController(text: '${u.network['ssid'] ?? ''}');
    final name = await showDialog<String>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('Free Wi-Fi network'),
        content: TextField(
          key: const ValueKey('tool-updates-wifi-name'),
          controller: ctl,
          autofocus: true,
          decoration: const InputDecoration(labelText: 'Network name (SSID)'),
          onSubmitted: (v) => Navigator.pop(c, v),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('tool-updates-wifi-add'),
            onPressed: () => Navigator.pop(c, ctl.text),
            child: const Text('Add'),
          ),
        ],
      ),
    );
    final n = name?.trim() ?? '';
    if (n.isEmpty || u.freeWiFi.contains(n)) return;
    await _save({
      'free_wifi': [...u.freeWiFi, n],
    });
  }

  /// One activity line: when, what, and red when it was a download Covey did not start on
  /// a metered network.
  Widget _eventRow(
    AgentsPalette p,
    ToolUpdates u,
    Map<String, dynamic> e,
    DateTime now,
  ) {
    final at = (e['at'] as num?)?.toInt() ?? 0;
    final alert = e['alert'] == true;
    final icon = switch ('${e['kind']}') {
      'self_updated' => alert ? Icons.error_outline : Icons.info_outline,
      'failed' => Icons.error_outline,
      'updated' => Icons.check_circle_outline,
      _ => Icons.system_update_alt,
    };
    final red = alert || e['kind'] == 'failed';
    return Padding(
      key: ValueKey('tool-event-$at-${e['tool']}-${e['kind']}'),
      padding: const EdgeInsets.fromLTRB(20, 4, 20, 4),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(icon, size: 16, color: red ? p.danger : p.muted),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              '${e['text']}',
              style: TextStyle(
                fontSize: 13,
                color: red ? p.danger : p.foreground,
              ),
            ),
          ),
          const SizedBox(width: 8),
          Text(
            at == 0 ? '' : formatLastWorkedAgo(at * 1000, now),
            style: TextStyle(fontSize: 11, color: p.tertiary),
          ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final u = _u;
    final now = DateTime.now();
    final checkedAt = (u?.raw['checked_at'] as num?)?.toInt();
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.85,
        ),
        child: ListView(
          key: const ValueKey('tool-updates-sheet'),
          shrinkWrap: true,
          padding: const EdgeInsets.fromLTRB(0, 0, 0, 16),
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 8, 0),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      'Tool updates · ${widget.hostName}',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 17,
                        fontWeight: FontWeight.w700,
                        color: p.foreground,
                      ),
                    ),
                  ),
                  if (checkedAt != null)
                    Text(
                      agentsRelativeTime(
                        DateTime.fromMillisecondsSinceEpoch(checkedAt * 1000),
                        now,
                      ),
                      style: TextStyle(fontSize: 11, color: p.tertiary),
                    ),
                  IconButton(
                    key: const ValueKey('tool-updates-check'),
                    tooltip: 'Check for updates',
                    onPressed: _checking ? null : () => unawaited(_check()),
                    icon: _checking
                        ? const SizedBox.square(
                            dimension: 16,
                            child: CircularProgressIndicator(strokeWidth: 1.6),
                          )
                        : const Icon(Icons.refresh),
                  ),
                ],
              ),
            ),
            if (_error != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 4, 20, 4),
                child: Text(_error!, style: TextStyle(color: p.warning)),
              ),
            if (u == null && _error == null)
              const Padding(
                padding: EdgeInsets.all(24),
                child: Center(child: CircularProgressIndicator()),
              ),
            if (u != null) ...[
              _networkLine(p, u),
              const SizedBox(height: 4),
              for (final t in u.tools) _toolRow(p, u, t),
              if (u.tools.isEmpty)
                Padding(
                  padding: const EdgeInsets.all(20),
                  child: Text(
                    'No agent CLIs found on this device yet.',
                    style: TextStyle(color: p.muted),
                  ),
                ),
              if (u.events.isNotEmpty) ...[
                AgentsSectionHeader(
                  label: 'Activity',
                  expanded: _activityOpen || u.alerts.isNotEmpty,
                  onToggle: () =>
                      setState(() => _activityOpen = !_activityOpen),
                ),
                if (_activityOpen || u.alerts.isNotEmpty)
                  for (final e in u.events.take(20)) _eventRow(p, u, e, now),
              ],
              AgentsSectionHeader(
                label: 'Settings',
                expanded: _settingsOpen,
                onToggle: () => setState(() => _settingsOpen = !_settingsOpen),
                trailing: _saving
                    ? const SizedBox.square(
                        dimension: 12,
                        child: CircularProgressIndicator(strokeWidth: 1.4),
                      )
                    : null,
              ),
              if (_settingsOpen) ..._settings(p, u),
            ],
          ],
        ),
      ),
    );
  }

  Widget _networkLine(AgentsPalette p, ToolUpdates u) {
    final n = u.network;
    final ssid = '${n['ssid'] ?? ''}';
    final where = n['online'] == false
        ? 'Offline'
        : [
            if (ssid.isNotEmpty)
              'Wi-Fi $ssid'
            else if (n['wifi'] == true)
              'Wi-Fi',
            u.free ? 'unmetered' : 'metered',
          ].join(' · ');
    return Padding(
      padding: const EdgeInsets.fromLTRB(20, 0, 20, 0),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(
                u.free ? Icons.wifi : Icons.signal_cellular_alt,
                size: 14,
                color: u.free ? p.success : p.warning,
              ),
              const SizedBox(width: 6),
              Expanded(
                child: Text(
                  where,
                  key: const ValueKey('tool-updates-network'),
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
              ),
            ],
          ),
          const SizedBox(height: 2),
          Text(
            u.plan,
            key: const ValueKey('tool-updates-plan'),
            style: TextStyle(fontSize: 13, color: p.foreground),
          ),
        ],
      ),
    );
  }

  Widget _toolRow(AgentsPalette p, ToolUpdates u, Map<String, dynamic> t) {
    final id = '${t['id']}';
    final state = '${t['state'] ?? ''}';
    final skipped = state == 'skipped';
    final updating = u.running == id || state == 'updating';
    final failed = state == 'failed';
    final peer = '${t['peer'] ?? ''}';
    final canUpdate =
        t['update'] == true && !skipped && !updating && u.running.isEmpty;
    final sub = <String>[
      toolVersionText(t),
      if (peer.isNotEmpty && t['update'] == true) 'on $peer',
      if (state == 'updated') 'updated',
      if (skipped) 'Covey leaves it alone',
    ].join(' · ');
    return InkWell(
      key: ValueKey('tool-update-$id'),
      onLongPress: () => unawaited(_toolMenu(t)),
      onSecondaryTapUp: (_) => unawaited(_toolMenu(t)),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(20, 6, 8, 6),
        child: Row(
          children: [
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    '${t['name'] ?? id}',
                    style: TextStyle(
                      fontSize: 14,
                      fontWeight: FontWeight.w600,
                      color: skipped ? p.muted : p.foreground,
                    ),
                  ),
                  Text(
                    sub,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 12,
                      color: t['update'] == true && !skipped
                          ? p.primary
                          : p.muted,
                    ),
                  ),
                  if (failed && '${t['error'] ?? ''}'.isNotEmpty)
                    Text(
                      '${t['error']}',
                      maxLines: 3,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11, color: p.danger),
                    ),
                ],
              ),
            ),
            if (updating)
              const Padding(
                padding: EdgeInsets.all(12),
                child: SizedBox.square(
                  dimension: 18,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
              )
            else if (canUpdate)
              IconButton(
                key: ValueKey('tool-update-$id-now'),
                tooltip: peer.isNotEmpty && u.setting('from_peers')
                    ? 'Copy from $peer now'
                    : 'Update now',
                onPressed: () => unawaited(_update(t)),
                icon: Icon(
                  peer.isNotEmpty && u.setting('from_peers')
                      ? Icons.devices
                      : Icons.download,
                  color: p.primary,
                ),
              )
            else if (state == 'current' || state == 'updated')
              Padding(
                padding: const EdgeInsets.all(12),
                child: Icon(Icons.check, size: 18, color: p.success),
              ),
            IconButton(
              key: ValueKey('tool-update-$id-menu'),
              tooltip: 'More',
              visualDensity: VisualDensity.compact,
              onPressed: () => unawaited(_toolMenu(t)),
              icon: Icon(Icons.more_vert, size: 18, color: p.muted),
            ),
          ],
        ),
      ),
    );
  }

  Future<void> _toolMenu(Map<String, dynamic> t) async {
    final u = _u;
    if (u == null) return;
    final id = '${t['id']}';
    final skipped = u.skip.contains(id);
    final v = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (s) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            if ('${t['path'] ?? ''}'.isNotEmpty)
              ListTile(
                dense: true,
                leading: const Icon(Icons.folder_outlined),
                title: Text('${t['path']}'),
                subtitle: Text('${t['kind'] ?? ''}'),
              ),
            if (t['update'] == true && !skipped)
              ListTile(
                key: const ValueKey('tool-menu-update'),
                leading: const Icon(Icons.download),
                title: const Text('Update now'),
                onTap: () => Navigator.pop(s, 'update'),
              ),
            ListTile(
              key: const ValueKey('tool-menu-skip'),
              leading: Icon(skipped ? Icons.update : Icons.block),
              title: Text(
                skipped
                    ? 'Let Covey update it again'
                    : 'Never update with Covey',
              ),
              onTap: () => Navigator.pop(s, 'skip'),
            ),
          ],
        ),
      ),
    );
    if (!mounted || v == null) return;
    if (v == 'update') return _update(t);
    await _save({
      'skip': skipped
          ? [
              for (final s in u.skip)
                if (s != id) s,
            ]
          : [...u.skip, id],
    });
  }

  List<Widget> _settings(AgentsPalette p, ToolUpdates u) {
    final ssid = '${u.network['ssid'] ?? ''}';
    final holdsFailed = [
      for (final h in u.holds)
        if (h['done'] != true) h,
    ];
    return [
      SwitchListTile(
        key: const ValueKey('tool-updates-auto'),
        dense: true,
        title: const Text('Install by itself on unmetered networks'),
        subtitle: const Text('Never on mobile data or a tethered phone'),
        value: u.setting('auto'),
        onChanged: (v) => unawaited(_save({'auto': v})),
      ),
      SwitchListTile(
        key: const ValueKey('tool-updates-peers'),
        dense: true,
        title: const Text('Copy from paired devices on the same network'),
        subtitle: const Text(
          'A newer install on a paired device nearby is copied over the LAN, '
          'checked with XXH64, on any network',
        ),
        value: u.setting('from_peers'),
        onChanged: (v) => unawaited(_save({'from_peers': v})),
      ),
      SwitchListTile(
        key: const ValueKey('tool-updates-hold'),
        dense: true,
        title: const Text('Stop the CLIs updating themselves'),
        subtitle: Text(
          holdsFailed.isEmpty
              ? 'Covey decides when they update'
              : 'Could not hold: ${holdsFailed.map((h) => h['tool']).join(', ')}',
          style: holdsFailed.isEmpty ? null : TextStyle(color: p.warning),
        ),
        value: u.setting('hold'),
        onChanged: (v) => unawaited(_save({'hold': v})),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
        child: Text(
          u.freeWiFi.isEmpty
              ? 'Free Wi-Fi: the system decides which networks are metered.'
              : 'Free Wi-Fi: only these networks count as unmetered.',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 4, 16, 0),
        child: Wrap(
          spacing: 6,
          runSpacing: 4,
          children: [
            for (final n in u.freeWiFi)
              InputChip(
                key: ValueKey('tool-updates-wifi-$n'),
                label: Text(n),
                visualDensity: VisualDensity.compact,
                onDeleted: () => unawaited(
                  _save({
                    'free_wifi': [
                      for (final w in u.freeWiFi)
                        if (w != n) w,
                    ],
                  }),
                ),
              ),
            if (ssid.isNotEmpty && !u.freeWiFi.contains(ssid))
              ActionChip(
                key: const ValueKey('tool-updates-wifi-current'),
                avatar: const Icon(Icons.add, size: 16),
                label: Text('$ssid (this one)'),
                visualDensity: VisualDensity.compact,
                onPressed: () => unawaited(
                  _save({
                    'free_wifi': [...u.freeWiFi, ssid],
                  }),
                ),
              ),
            ActionChip(
              key: const ValueKey('tool-updates-wifi-new'),
              avatar: const Icon(Icons.add, size: 16),
              label: const Text('Add'),
              visualDensity: VisualDensity.compact,
              onPressed: () => unawaited(_addWiFi()),
            ),
          ],
        ),
      ),
    ];
  }
}
