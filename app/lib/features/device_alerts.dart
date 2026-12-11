// Alerts from devices: which paired devices send this one their agent chats' alerts and `covey notify` messages (get, pause, stop), and the core error text helper.
import 'dart:async';
import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';

/// Lists paired devices with this device's subscription to their alerts.
///
/// Subscribing asks the other device, which needs this one to hold its "Terminal and commands"
/// grant; it then sends its agent chats' alerts and `covey notify` messages here, directly
/// when this device is reachable or through the relay, which wakes a dozing phone. Chats this
/// device starts there alert here without a subscription.
class DeviceAlertsScreen extends StatefulWidget {
  const DeviceAlertsScreen({super.key, required this.core, required this.peers, this.selfId});

  final CoreBridge core;
  final List peers;
  final String? selfId;

  @override
  State<DeviceAlertsScreen> createState() => _DeviceAlertsScreenState();
}

class _DeviceAlertsScreenState extends State<DeviceAlertsScreen> {
  Map<String, String>? following;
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
    int rank(Map p) => switch (following?[p['id']]) {
      'on' => 0,
      'paused' => 1,
      _ => 2,
    };
    out.sort((a, b) {
      final r = rank(a).compareTo(rank(b));
      return r != 0 ? r : '${a['name']}'.compareTo('${b['name']}');
    });
    return out;
  }

  /// This device's own record of its subscriptions (it rolls back a refused one).
  Future<void> _load() async {
    try {
      final r = await widget.core.run(['agents']);
      final list = r is Map && r['following'] is List ? r['following'] as List : const [];
      if (!mounted) return;
      setState(() {
        following = {
          for (final f in list.whereType<Map>()) '${f['peer']}': '${f['state']}',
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
              'A device you follow sends this one its agent chats\' alerts and the '
              'messages its programs send with covey notify. Chats you start there alert here anyway. '
              'Following needs Terminal and commands on that device.',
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
              child: Center(child: CircularProgressIndicator()),
            )
          else
            for (final peer in paired) _peerRow(theme, peer),
        ],
      ),
    );
  }

  Widget _peerRow(ThemeData theme, Map<String, dynamic> peer) {
    final id = '${peer['id']}';
    final sub = following?[id] ?? 'off';
    return Card(
      key: ValueKey('alerts-peer-$id'),
      margin: const EdgeInsets.only(bottom: 8),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          ListTile(
            dense: true,
            leading: Icon(
              switch (sub) {
                'on' => Icons.notifications_active,
                'paused' => Icons.notifications_paused,
                _ => Icons.notifications_none,
              },
              color: sub == 'on' ? theme.colorScheme.primary : null,
            ),
            title: Text('${peer['name'] ?? 'Device'}'),
            subtitle: Text(switch (sub) {
              'on' => 'Alerts on',
              'paused' => 'Paused',
              _ => 'Only chats started here',
            }),
            trailing: busy.contains(id)
                ? const SizedBox.square(
                    dimension: 20,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : _control(id, sub),
          ),
          if (errors[id] != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
              child: Text(
                errors[id]!,
                key: ValueKey('alerts-error-$id'),
                style: theme.textTheme.bodySmall?.copyWith(color: theme.colorScheme.error),
              ),
            ),
        ],
      ),
    );
  }

  Widget _control(String id, String sub) {
    if (sub == 'off') {
      return FilledButton.tonal(
        key: ValueKey('alerts-subscribe-$id'),
        onPressed: () => unawaited(_subscribe(id, 'on')),
        child: const Text('Follow'),
      );
    }
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        if (sub == 'on')
          IconButton(
            key: ValueKey('alerts-pause-$id'),
            tooltip: 'Pause alerts',
            icon: const Icon(Icons.pause_circle_outline),
            onPressed: () => unawaited(_subscribe(id, 'paused')),
          )
        else
          IconButton(
            key: ValueKey('alerts-resume-$id'),
            tooltip: 'Resume alerts',
            icon: const Icon(Icons.play_circle_outline),
            onPressed: () => unawaited(_subscribe(id, 'on')),
          ),
        IconButton(
          key: ValueKey('alerts-stop-$id'),
          tooltip: 'Stop following',
          icon: const Icon(Icons.notifications_off_outlined),
          onPressed: () => unawaited(_subscribe(id, 'off')),
        ),
      ],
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
