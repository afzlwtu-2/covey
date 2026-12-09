// Agents tab: subscribe to a paired device's agent alerts (pause, resume, stop), see each coding agent's status there and answer it.
import 'dart:async';
import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'home_dashboard.dart' show agentAlertAge;

/// Lists paired devices with their coding agents (Claude Code, Codex) and this device's
/// subscription to their alerts.
///
/// Subscribing asks the other device, which needs this one to hold its "Terminal and commands"
/// grant; it then installs the agent hooks itself and sends alerts only to subscribed devices,
/// directly when this one is reachable or through the relay, which wakes a dozing phone.
class AgentsTab extends StatefulWidget {
  const AgentsTab({
    super.key,
    required this.core,
    required this.peers,
    this.selfId,
    this.onOpenTerminal,
    this.pollEvery = const Duration(seconds: 10),
  });

  final CoreBridge core;
  final List peers;
  final String? selfId;

  /// Opens a terminal to a paired device.
  final void Function(Map<String, dynamic> peer)? onOpenTerminal;
  final Duration pollEvery;

  @override
  State<AgentsTab> createState() => _AgentsTabState();
}

class _AgentsTabState extends State<AgentsTab> {
  Map<String, String> following = {};
  final status = <String, Map<String, dynamic>>{};
  final errors = <String, String>{};
  final busy = <String>{};
  final loading = <String>{};

  /// Devices whose agents are shown without a subscription.
  final looking = <String>{};

  /// Agents (peer|key) whose reply box is open although they are not waiting.
  final replying = <String>{};
  final replies = <String, TextEditingController>{};
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
    _poll = Timer.periodic(widget.pollEvery, (_) => unawaited(_refreshAll()));
  }

  @override
  void dispose() {
    _poll?.cancel();
    for (final c in replies.values) {
      c.dispose();
    }
    super.dispose();
  }

  List<Map<String, dynamic>> get _paired {
    final out = [
      for (final p in widget.peers.whereType<Map>())
        if (p['status'] == 'paired' && p['id'] != widget.selfId)
          Map<String, dynamic>.from(p),
    ];
    int rank(Map p) => switch (following[p['id']]) {
      'on' => 0,
      'paused' => 1,
      _ => looking.contains(p['id']) ? 2 : 3,
    };
    out.sort((a, b) {
      final r = rank(a).compareTo(rank(b));
      return r != 0 ? r : '${a['name']}'.compareTo('${b['name']}');
    });
    return out;
  }

  Future<void> _load() async {
    await _readFollowing();
    await _refreshAll(readFollowing: false);
  }

  /// This device's own record of its subscriptions (it rolls back a refused one).
  Future<void> _readFollowing() async {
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
    } catch (_) {}
  }

  Future<void> _refreshAll({bool readFollowing = true}) async {
    final state = WidgetsBinding.instance.lifecycleState;
    if (!mounted || (state != null && state != AppLifecycleState.resumed)) {
      return;
    }
    if (readFollowing) await _readFollowing();
    if (!mounted) return;
    await Future.wait([
      for (final p in _paired)
        if (following.containsKey(p['id']) || looking.contains(p['id']))
          _refresh('${p['id']}'),
    ]);
  }

  Future<void> _refresh(String peer) async {
    if (loading.contains(peer)) return;
    loading.add(peer);
    try {
      final r = await widget.core.run(['agents', 'status', peer]);
      if (!mounted || r is! Map) return;
      setState(() {
        status[peer] = Map<String, dynamic>.from(r);
        errors.remove(peer);
        final sub = '${r['subscription'] ?? 'off'}';
        if (sub == 'off') {
          following.remove(peer);
        } else {
          following[peer] = sub;
        }
      });
    } catch (e) {
      if (mounted) setState(() => errors[peer] = agentErrorText(e));
    } finally {
      loading.remove(peer);
    }
  }

  Future<void> _subscribe(String peer, String to) async {
    setState(() {
      busy.add(peer);
      errors.remove(peer);
    });
    try {
      final r = await widget.core.run(['agents', 'subscribe', peer, to]);
      if (!mounted) return;
      setState(() {
        if (to == 'off') {
          following.remove(peer);
          status.remove(peer);
          looking.remove(peer);
        } else {
          following[peer] = to;
        }
      });
      final hooks = r is Map ? r['hooks'] : null;
      if (to == 'on' && hooks is Map) {
        final ready = [
          for (final e in hooks.entries)
            if (e.value is Map && (e.value as Map)['ready'] == true)
              _agentName('${e.key}'),
        ];
        final problems = [
          for (final e in hooks.entries)
            if (e.value is Map && '${(e.value as Map)['error'] ?? ''}' != '')
              '${_agentName('${e.key}')}: ${(e.value as Map)['error']}',
        ];
        if (problems.isNotEmpty) {
          setState(() => errors[peer] = problems.join('\n'));
        } else if (ready.isEmpty) {
          setState(
            () => errors[peer] =
                'Subscribed. Claude Code and Codex are not installed there yet; '
                'their hooks are added when they are.',
          );
        }
      }
      if (to != 'off') await _refresh(peer);
    } catch (e) {
      if (mounted) setState(() => errors[peer] = agentErrorText(e));
    } finally {
      if (mounted) setState(() => busy.remove(peer));
    }
  }

  Future<void> _answer(
    String peer,
    Map agent,
    Map<String, String> answer,
  ) async {
    final key = '${agent['key']}';
    setState(() {
      busy.add('$peer|$key');
      errors.remove(peer);
    });
    try {
      await widget.core.run([
        'agents',
        'answer',
        peer,
        '-',
      ], input: jsonEncode({'agent': key, ...answer}));
      replies['$peer|$key']?.clear();
      replying.remove('$peer|$key');
      await _refresh(peer);
    } catch (e) {
      if (mounted) setState(() => errors[peer] = agentErrorText(e));
    } finally {
      if (mounted) setState(() => busy.remove('$peer|$key'));
    }
  }

  static String _agentName(String source) => switch (source) {
    'claude' => 'Claude Code',
    'codex' => 'Codex',
    '' => 'Agent',
    _ => source,
  };

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final paired = _paired;
    return RefreshIndicator(
      onRefresh: _load,
      child: ListView(
        key: const ValueKey('agents-tab'),
        padding: const EdgeInsets.fromLTRB(12, 8, 12, 24),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(4, 4, 4, 10),
            child: Text(
              'Get alerts from a paired device\'s coding agents and answer them here. '
              'Subscribing needs Terminal and commands on that device; it sets up '
              'Claude Code and Codex by itself.',
              style: theme.textTheme.bodySmall,
            ),
          ),
          if (paired.isEmpty)
            const Padding(
              padding: EdgeInsets.all(24),
              child: Center(child: Text('Pair a device first.')),
            ),
          for (final peer in paired) _peerCard(theme, peer),
        ],
      ),
    );
  }

  Widget _peerCard(ThemeData theme, Map<String, dynamic> peer) {
    final id = '${peer['id']}';
    final sub = following[id] ?? 'off';
    final st = status[id];
    final agents = [
      for (final a in (st?['agents'] as List? ?? const []).whereType<Map>()) a,
    ];
    final counts = <String, int>{};
    for (final a in agents) {
      counts['${a['status']}'] = (counts['${a['status']}'] ?? 0) + 1;
    }
    final summary = [
      for (final s in const ['waiting', 'failed', 'working', 'done'])
        if ((counts[s] ?? 0) > 0) '${counts[s]} $s',
    ].join(' · ');
    final subtitle = switch (sub) {
      'on' => summary.isEmpty ? 'Alerts on' : 'Alerts on · $summary',
      'paused' => summary.isEmpty ? 'Paused' : 'Paused · $summary',
      _ => summary.isEmpty ? 'No alerts' : summary,
    };
    final showAgents = st != null && (sub != 'off' || looking.contains(id));
    return Card(
      key: ValueKey('agents-peer-$id'),
      margin: const EdgeInsets.only(bottom: 8),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 4),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            ListTile(
              dense: true,
              leading: Icon(
                sub == 'on'
                    ? Icons.notifications_active
                    : sub == 'paused'
                    ? Icons.notifications_paused
                    : Icons.notifications_none,
                color: sub == 'on' ? theme.colorScheme.primary : null,
              ),
              title: Text('${peer['name'] ?? 'Device'}'),
              subtitle: Text(subtitle),
              onTap: sub == 'off'
                  ? () {
                      setState(() {
                        if (!looking.remove(id)) looking.add(id);
                      });
                      if (looking.contains(id)) unawaited(_refresh(id));
                    }
                  : null,
              trailing: busy.contains(id)
                  ? const SizedBox.square(
                      dimension: 20,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : _subscriptionControl(id, sub),
            ),
            if (errors[id] != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
                child: Text(
                  errors[id]!,
                  key: ValueKey('agents-error-$id'),
                  style: theme.textTheme.bodySmall?.copyWith(
                    color: theme.colorScheme.error,
                  ),
                ),
              ),
            if (looking.contains(id) && st == null && errors[id] == null)
              const Padding(
                padding: EdgeInsets.all(8),
                child: Center(
                  child: SizedBox.square(
                    dimension: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                ),
              ),
            if (showAgents && agents.isEmpty)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
                child: Text(
                  'No agent running there. Agents report once Claude Code or Codex starts.',
                  style: theme.textTheme.bodySmall,
                ),
              ),
            if (showAgents)
              for (final a in agents) _agentRow(theme, peer, a),
          ],
        ),
      ),
    );
  }

  Widget _subscriptionControl(String id, String sub) {
    if (sub == 'off') {
      return FilledButton.tonal(
        key: ValueKey('agents-subscribe-$id'),
        onPressed: () => unawaited(_subscribe(id, 'on')),
        child: const Text('Get alerts'),
      );
    }
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        if (sub == 'on')
          IconButton(
            key: ValueKey('agents-pause-$id'),
            tooltip: 'Pause alerts',
            icon: const Icon(Icons.pause_circle_outline),
            onPressed: () => unawaited(_subscribe(id, 'paused')),
          )
        else
          IconButton(
            key: ValueKey('agents-resume-$id'),
            tooltip: 'Resume alerts',
            icon: const Icon(Icons.play_circle_outline),
            onPressed: () => unawaited(_subscribe(id, 'on')),
          ),
        IconButton(
          key: ValueKey('agents-stop-$id'),
          tooltip: 'Stop alerts',
          icon: const Icon(Icons.notifications_off_outlined),
          onPressed: () => unawaited(_subscribe(id, 'off')),
        ),
      ],
    );
  }

  Widget _agentRow(ThemeData theme, Map<String, dynamic> peer, Map a) {
    final id = '${peer['id']}';
    final key = '${a['key']}';
    final s = '${a['status']}';
    final (icon, color) = switch (s) {
      'waiting' => (Icons.front_hand, Colors.amber.shade700),
      'working' => (Icons.autorenew, theme.colorScheme.primary),
      'failed' => (Icons.error_outline, theme.colorScheme.error),
      _ => (Icons.check_circle_outline, Colors.green.shade600),
    };
    final project = '${a['cwd'] ?? ''}'
        .split('/')
        .lastWhere((p) => p.isNotEmpty, orElse: () => '');
    final where = [
      if ('${a['tmux_session'] ?? ''}'.isNotEmpty)
        '${a['tmux_session']}:${a['tmux_window'] ?? ''}',
      agentAlertAge(a['at']),
    ].where((e) => e.isNotEmpty).join(' · ');
    final options = [
      for (final o in (a['options'] as List? ?? const []).whereType<Map>()) o,
    ];
    final waiting = s == 'waiting';
    final open = waiting || replying.contains('$id|$key');
    final sending = busy.contains('$id|$key');
    final body = '${a['body'] ?? ''}'.trim();
    return Padding(
      key: ValueKey('agents-agent-$key'),
      padding: const EdgeInsets.fromLTRB(12, 0, 8, 6),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          InkWell(
            onTap: waiting
                ? null
                : () => setState(() {
                    if (!replying.remove('$id|$key')) replying.add('$id|$key');
                  }),
            child: Row(
              children: [
                Icon(icon, size: 18, color: color),
                const SizedBox(width: 8),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        [
                          _agentName('${a['source'] ?? ''}'),
                          if (project.isNotEmpty) project,
                        ].join(' · '),
                        style: theme.textTheme.bodyMedium,
                        overflow: TextOverflow.ellipsis,
                      ),
                      Text(
                        [s, if (where.isNotEmpty) where].join(' · '),
                        style: theme.textTheme.bodySmall,
                      ),
                    ],
                  ),
                ),
                if (widget.onOpenTerminal != null)
                  IconButton(
                    key: ValueKey('agents-terminal-$key'),
                    tooltip: 'Open terminal',
                    visualDensity: VisualDensity.compact,
                    icon: const Icon(Icons.terminal, size: 20),
                    onPressed: () => widget.onOpenTerminal!(peer),
                  ),
              ],
            ),
          ),
          if (waiting && '${a['prompt'] ?? ''}'.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(left: 26, top: 2),
              child: Text('${a['prompt']}', style: theme.textTheme.bodySmall),
            )
          else if (open && body.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(left: 26, top: 2),
              child: Text(
                body,
                maxLines: 3,
                overflow: TextOverflow.ellipsis,
                style: theme.textTheme.bodySmall,
              ),
            ),
          if (waiting && options.isNotEmpty)
            Padding(
              padding: const EdgeInsets.only(left: 22, top: 4),
              child: Wrap(
                spacing: 6,
                runSpacing: 4,
                children: [
                  for (final o in options)
                    ActionChip(
                      key: ValueKey('agents-option-$key-${o['key']}'),
                      visualDensity: VisualDensity.compact,
                      label: Text('${o['key']}. ${o['label']}'),
                      onPressed: sending
                          ? null
                          : () => unawaited(
                              _answer(id, a, {'option': '${o['key']}'}),
                            ),
                    ),
                ],
              ),
            ),
          if (open) _replyBox(id, a, waiting, sending),
        ],
      ),
    );
  }

  Widget _replyBox(String peer, Map a, bool waiting, bool sending) {
    final key = '${a['key']}';
    final controller = replies.putIfAbsent(
      '$peer|$key',
      TextEditingController.new,
    );
    void send() {
      final text = controller.text.trim();
      if (text.isEmpty || sending) return;
      unawaited(_answer(peer, a, {'text': text}));
    }

    return Padding(
      padding: const EdgeInsets.only(left: 22, top: 4),
      child: Row(
        children: [
          Expanded(
            child: TextField(
              key: ValueKey('agents-reply-$key'),
              controller: controller,
              enabled: !sending,
              decoration: InputDecoration(
                isDense: true,
                hintText: waiting ? 'Answer' : 'Next prompt',
                border: const OutlineInputBorder(),
              ),
              textInputAction: TextInputAction.send,
              onSubmitted: (_) => send(),
            ),
          ),
          IconButton(
            key: ValueKey('agents-send-$key'),
            tooltip: 'Send',
            icon: sending
                ? const SizedBox.square(
                    dimension: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : const Icon(Icons.send),
            onPressed: sending ? null : send,
          ),
          if (waiting)
            TextButton(
              key: ValueKey('agents-escape-$key'),
              onPressed: sending
                  ? null
                  : () => unawaited(_answer(peer, a, {'key': 'escape'})),
              child: const Text('Esc'),
            ),
        ],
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
