// Chats from devices: per paired device, whether its agent chats show here (Agents tab and Home) and alert this device, only the chats started here, or nothing (hidden locally); and the core error text helper.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';

/// The file listing the paired devices whose chats this device hides (one ID per line).
File? hiddenDevicesFile(CoreBridge core) =>
    core is LocalCore && core.stateDir.isNotEmpty
    ? File('${core.stateDir}/chat-hidden-devices')
    : null;

/// The paired devices whose chats this device hides everywhere (Agents tab, Home).
Future<Set<String>> readHiddenDevices(CoreBridge core) async {
  try {
    final f = hiddenDevicesFile(core);
    if (f == null || !await f.exists()) return {};
    return (await f.readAsLines())
        .map((l) => l.trim())
        .where((l) => l.isNotEmpty)
        .toSet();
  } catch (_) {
    return {};
  }
}

/// Saves the hide list (an empty file when none is hidden).
Future<void> writeHiddenDevices(CoreBridge core, Set<String> ids) async {
  final f = hiddenDevicesFile(core);
  if (f == null) return;
  final list = ids.toList()..sort();
  await f.writeAsString(list.isEmpty ? '' : '${list.join('\n')}\n');
}

/// What this device shows of a paired device's chats.
enum DeviceChats {
  /// Every chat, and its alerts ring here (subscription `on`).
  alerts('Chats and alerts', 'Every chat shows here and alerts this device'),

  /// Every chat, without alerts (subscription `paused`).
  chats('Chats only', 'Every chat shows here, with no alerts'),

  /// Only the chats this device started there (no subscription).
  started('Started here', 'Only chats you start there from this device'),

  /// Nothing: not listed, not checked (no subscription, hidden here).
  hidden('Hidden', 'None of its chats show here');

  const DeviceChats(this.label, this.detail);
  final String label;
  final String detail;
}

/// Lists paired devices with what this device shows of their chats.
///
/// Subscribing asks the other device, which needs this one to hold its "Terminal and commands"
/// grant; it then sends its agent chats' alerts and `covey notify` messages here, directly
/// when this device is reachable or through the relay, which wakes a dozing phone. Chats this
/// device starts there alert here without a subscription.
class DeviceAlertsScreen extends StatefulWidget {
  const DeviceAlertsScreen({
    super.key,
    required this.core,
    required this.peers,
    this.selfId,
  });

  final CoreBridge core;
  final List peers;
  final String? selfId;

  @override
  State<DeviceAlertsScreen> createState() => _DeviceAlertsScreenState();
}

class _DeviceAlertsScreenState extends State<DeviceAlertsScreen> {
  Map<String, String>? following;
  Set<String> hidden = {};
  final errors = <String, String>{};
  final busy = <String>{};

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  List<Map<String, dynamic>> get _paired {
    final out = [
      for (final p in widget.peers.whereType<Map>())
        if (p['status'] == 'paired' && p['id'] != widget.selfId)
          Map<String, dynamic>.from(p),
    ];
    int rank(Map p) => _choice('${p['id']}').index;
    out.sort((a, b) {
      final r = rank(a).compareTo(rank(b));
      return r != 0 ? r : '${a['name']}'.compareTo('${b['name']}');
    });
    return out;
  }

  DeviceChats _choice(String id) => hidden.contains(id)
      ? DeviceChats.hidden
      : switch (following?[id]) {
          'on' => DeviceChats.alerts,
          'paused' => DeviceChats.chats,
          _ => DeviceChats.started,
        };

  /// Shows [peer]'s chats as [to]: the subscription on both devices, and the local hide list.
  Future<void> _choose(String peer, DeviceChats to) async {
    final hide = to == DeviceChats.hidden;
    if (hide != hidden.contains(peer)) {
      final next = {...hidden};
      hide ? next.add(peer) : next.remove(peer);
      setState(() => hidden = next);
      unawaited(
        writeHiddenDevices(widget.core, next).catchError((Object e) {
          if (mounted) setState(() => errors[peer] = agentErrorText(e));
        }),
      );
    }
    final sub = switch (to) {
      DeviceChats.alerts => 'on',
      DeviceChats.chats => 'paused',
      _ => 'off',
    };
    if ((following?[peer] ?? 'off') != sub) await _subscribe(peer, sub);
  }

  /// This device's own record of its subscriptions (it rolls back a refused one).
  Future<void> _load() async {
    unawaited(
      readHiddenDevices(widget.core).then((h) {
        if (mounted) setState(() => hidden = h);
      }),
    );
    try {
      final r = await widget.core.run(['agents']);
      final list = r is Map && r['following'] is List
          ? r['following'] as List
          : const [];
      if (!mounted) return;
      setState(() {
        following = {
          for (final f in list.whereType<Map>())
            '${f['peer']}': '${f['state']}',
        };
      });
    } catch (_) {
      if (mounted) setState(() => following ??= {});
    }
  }

  Future<void> _subscribe(String peer, String to) async {
    setState(() {
      busy.add(peer);
      errors.remove(peer);
    });
    try {
      await widget.core.run(['agents', 'subscribe', peer, to]);
      if (!mounted) return;
      setState(() {
        final next = {...?following};
        if (to == 'off') {
          next.remove(peer);
        } else {
          next[peer] = to;
        }
        following = next;
      });
    } catch (e) {
      if (mounted) setState(() => errors[peer] = agentErrorText(e));
    } finally {
      if (mounted) setState(() => busy.remove(peer));
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final paired = _paired;
    return RefreshIndicator(
      onRefresh: _load,
      child: ListView(
        key: const ValueKey('device-alerts'),
        padding: const EdgeInsets.fromLTRB(12, 8, 12, 24),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(4, 4, 4, 10),
            child: Text(
              'Choose what this device shows of each paired device\'s agent chats, in the Agents '
              'tab and on Home. Alerts include the messages its programs send with covey notify. '
              'Showing every chat needs Terminal and commands on that device.',
              style: theme.textTheme.bodySmall,
            ),
          ),
          if (paired.isEmpty)
            const Padding(
              padding: EdgeInsets.all(24),
              child: Center(child: Text('Pair a device first.')),
            )
          else if (following == null)
            const Padding(
              padding: EdgeInsets.all(24),
              child: Center(child: LateProgress()),
            )
          else
            for (final peer in paired) _peerRow(theme, peer),
        ],
      ),
    );
  }

  Widget _peerRow(ThemeData theme, Map<String, dynamic> peer) {
    final id = '${peer['id']}';
    final choice = _choice(id);
    return Card(
      key: ValueKey('alerts-peer-$id'),
      margin: const EdgeInsets.only(bottom: 8),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(14, 10, 14, 12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Icon(
                  switch (choice) {
                    DeviceChats.alerts => Icons.notifications_active,
                    DeviceChats.chats => Icons.notifications_paused,
                    DeviceChats.started => Icons.notifications_none,
                    DeviceChats.hidden => Icons.visibility_off_outlined,
                  },
                  size: 20,
                  color: choice == DeviceChats.alerts
                      ? theme.colorScheme.primary
                      : theme.colorScheme.onSurfaceVariant,
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '${peer['name'] ?? 'Device'}',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.titleSmall,
                      ),
                      Text(choice.detail, style: theme.textTheme.bodySmall),
                    ],
                  ),
                ),
                if (busy.contains(id))
                  const SizedBox.square(
                    dimension: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
              ],
            ),
            const SizedBox(height: 8),
            Wrap(
              spacing: 6,
              runSpacing: 4,
              children: [
                for (final c in DeviceChats.values)
                  ChoiceChip(
                    key: ValueKey('device-chats-$id-${c.name}'),
                    label: Text(c.label),
                    selected: choice == c,
                    onSelected: busy.contains(id)
                        ? null
                        : (_) => unawaited(_choose(id, c)),
                  ),
              ],
            ),
            if (errors[id] != null)
              Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Text(
                  errors[id]!,
                  key: ValueKey('alerts-error-$id'),
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: theme.colorScheme.error,
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

/// The message of a core error (its JSON "message"), or the error itself.
String agentErrorText(Object e) {
  var s = e.toString();
  final m = RegExp(r'"(?:message|error)":("(?:[^"\\]|\\.)*")').firstMatch(s);
  if (m != null) {
    try {
      return jsonDecode(m.group(1)!) as String;
    } catch (_) {}
  }
  s = s.replaceFirst(RegExp(r'^(PlatformException|Exception)\(?[^,]*,\s*'), '');
  return s.replaceAll(RegExp(r',\s*null,\s*null\)$'), '').trim();
}
