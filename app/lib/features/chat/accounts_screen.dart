/// Accounts & limits: each agent sign-in (aisw profiles included) with its 5-hour and weekly windows, warm-up and refill-alert switches, the device's answer mode and the failover order.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';
import 'provider_mark.dart';

/// Shows and edits one device's agent accounts and chat settings.
class AccountsScreen extends StatefulWidget {
  const AccountsScreen({
    super.key,
    required this.client,
    required this.host,
    required this.hostName,
  });

  final ChatClient client;
  final String? host;
  final String hostName;

  @override
  State<AccountsScreen> createState() => _AccountsScreenState();
}

class _AccountsScreenState extends State<AccountsScreen> {
  Map<String, dynamic>? data;
  String? error;
  bool loading = false;
  final warming = <String>{};

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load({bool refresh = false}) async {
    setState(() => loading = true);
    try {
      final d = await widget.client.accounts(widget.host, refresh: refresh);
      if (mounted) {
        setState(() {
          data = d;
          error = null;
        });
      }
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => loading = false);
    }
  }

  Map<String, dynamic> get _settings =>
      Map<String, dynamic>.from(data?['settings'] as Map? ?? const {});

  List<Map> get _accounts => [
    for (final a in (data?['accounts'] as List?) ?? const [])
      if (a is Map) a,
  ];

  Future<void> _save(Map<String, dynamic> settings) async {
    try {
      await widget.client.saveSettings(widget.host, settings);
      await _load();
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _setPref(Map a, String key, bool value) async {
    final s = _settings;
    final accts = Map<String, dynamic>.from(s['accounts'] as Map? ?? const {});
    final k = '${a['provider']}/${a['account']}';
    final pref = Map<String, dynamic>.from(accts[k] as Map? ?? const {});
    pref[key] = value;
    accts[k] = pref;
    s['accounts'] = accts;
    await _save(s);
  }

  Future<void> _warmup(Map a) async {
    final k = '${a['provider']}/${a['account']}';
    setState(() => warming.add(k));
    try {
      await widget.client.warmup(
        widget.host,
        '${a['provider']}',
        '${a['account']}',
      );
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          SnackBar(content: Text('${a['name']}: 5-hour window started')),
        );
      }
      await _load(refresh: true);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => warming.remove(k));
    }
  }

  Future<void> _setMode(String mode) async {
    try {
      await widget.client.setMode(widget.host, mode);
      final s = _settings..remove('interaction');
      await _save(s);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final d = data;
    final now = DateTime.now();
    final failover = [
      for (final t in (_settings['failover'] as List?) ?? const [])
        if (t is Map) t,
    ];
    return Scaffold(
      appBar: AppBar(
        title: Text('Accounts & limits · ${widget.hostName}'),
        actions: [
          IconButton(
            tooltip: 'Read the limits again',
            icon: loading
                ? const SizedBox.square(
                    dimension: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : const Icon(Icons.refresh),
            onPressed: loading ? null : () => unawaited(_load(refresh: true)),
          ),
        ],
      ),
      body: d == null && error == null
          ? const Center(child: CircularProgressIndicator(strokeWidth: 2))
          : ListView(
              padding: const EdgeInsets.only(bottom: 32),
              children: [
                if (error != null)
                  Padding(
                    padding: const EdgeInsets.all(16),
                    child: Text(error!, style: TextStyle(color: p.danger)),
                  ),
                const AgentsSectionHeader(label: 'Questions from agents'),
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  child: SegmentedButton<String>(
                    key: const ValueKey('device-mode'),
                    segments: const [
                      ButtonSegment(value: 'attended', label: Text('Attended')),
                      ButtonSegment(
                        value: 'unattended',
                        label: Text('Unattended'),
                      ),
                    ],
                    selected: {'${d?['mode'] ?? 'unattended'}'},
                    showSelectedIcon: false,
                    onSelectionChanged: (v) => unawaited(_setMode(v.first)),
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 6, 16, 0),
                  child: Text(
                    'Written to ~/.agent-mode, which terminal agents read too. Attended: a question waits '
                    '${(_settings['answer_after'] as num?)?.toInt() ?? 120} s for you, then gets the recommended '
                    'answer. Unattended: answered at once. Permissions always wait for you unless YOLO is on.',
                    style: TextStyle(fontSize: 12, color: p.muted),
                  ),
                ),
                const AgentsSectionHeader(label: 'Accounts'),
                for (final a in _accounts) _account(p, a, now),
                if (_accounts.isEmpty)
                  Padding(
                    padding: const EdgeInsets.all(16),
                    child: Text(
                      'No agent with usage limits is installed on this device.',
                      style: TextStyle(color: p.muted),
                    ),
                  ),
                const AgentsSectionHeader(label: 'Failover order'),
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
                  child: Text(
                    failover.isEmpty
                        ? 'Automatic: the same agent\'s other accounts first, then the other agents. '
                              'Chats with failover on move here when a 5-hour or weekly limit is reached; '
                              'the next agent gets "continue" in the same folder.'
                        : 'Chats with failover on move through these in order.',
                    style: TextStyle(fontSize: 12, color: p.muted),
                  ),
                ),
                if (failover.isNotEmpty)
                  ReorderableListView(
                    shrinkWrap: true,
                    physics: const NeverScrollableScrollPhysics(),
                    buildDefaultDragHandles: true,
                    onReorderItem: (from, to) {
                      final list = [...failover];
                      final item = list.removeAt(from);
                      list.insert(to, item);
                      unawaited(_save(_settings..['failover'] = list));
                    },
                    children: [
                      for (final (i, t) in failover.indexed)
                        ListTile(
                          key: ValueKey(
                            'failover-$i-${t['provider']}-${t['account']}',
                          ),
                          leading: ProviderMark(
                            providerId: '${t['provider']}',
                            size: 20,
                          ),
                          title: Text(
                            '${t['provider']}${'${t['account'] ?? ''}'.isEmpty ? '' : ' · ${t['account']}'}',
                          ),
                          trailing: IconButton(
                            icon: const Icon(Icons.close),
                            onPressed: () => unawaited(
                              _save(
                                _settings
                                  ..['failover'] = [...failover..removeAt(i)],
                              ),
                            ),
                          ),
                        ),
                    ],
                  ),
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 12),
                  child: Wrap(
                    spacing: 6,
                    runSpacing: 6,
                    children: [
                      for (final a in _accounts)
                        if (!failover.any(
                          (t) =>
                              t['provider'] == a['provider'] &&
                              '${t['account'] ?? ''}' == '${a['account']}',
                        ))
                          ActionChip(
                            avatar: const Icon(Icons.add, size: 16),
                            label: Text('${a['name']}'),
                            onPressed: () => unawaited(
                              _save(
                                _settings
                                  ..['failover'] = [
                                    ...failover,
                                    {
                                      'provider': a['provider'],
                                      'account': a['account'],
                                    },
                                  ],
                              ),
                            ),
                          ),
                      if (failover.isNotEmpty)
                        ActionChip(
                          avatar: const Icon(Icons.restart_alt, size: 16),
                          label: const Text('Automatic order'),
                          onPressed: () =>
                              unawaited(_save(_settings..remove('failover'))),
                        ),
                    ],
                  ),
                ),
              ],
            ),
    );
  }

  Widget _account(AgentsPalette p, Map a, DateTime now) {
    final q = a['quota'] is Map ? a['quota'] as Map : const {};
    final limits = [
      for (final l in (q['limits'] as List?) ?? const [])
        if (l is Map) l,
    ];
    final k = '${a['provider']}/${a['account']}';
    // Accounts that report limits without a 5-hour window have nothing to warm up.
    final canWarm =
        a['can_warmup'] == true &&
        (limits.isEmpty ||
            limits.any((l) => '${l['window']}'.startsWith('5h')));
    final warmUntil = (a['warmup_until'] as num?)?.toInt() ?? 0;
    final lastWarm = (a['last_warmup'] as num?)?.toInt() ?? 0;
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
      child: AgentsCard(
        padding: const EdgeInsets.fromLTRB(14, 12, 8, 8),
        child: Material(
          type: MaterialType.transparency,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  ProviderMark(providerId: '${a['provider']}', size: 22),
                  const SizedBox(width: 10),
                  Expanded(
                    child: Text(
                      '${a['name']}${a['active'] == true ? ' (active)' : ''}',
                      style: TextStyle(
                        fontWeight: FontWeight.w600,
                        color: p.foreground,
                      ),
                    ),
                  ),
                  if ('${q['plan'] ?? ''}'.isNotEmpty)
                    AgentsPill(label: '${q['plan']}', color: p.muted),
                ],
              ),
              const SizedBox(height: 8),
              for (final l in limits) _limit(p, l, now),
              if ('${q['error'] ?? ''}'.isNotEmpty)
                Text(
                  '${q['error']}',
                  style: TextStyle(fontSize: 12, color: p.warning),
                ),
              if ('${a['switch_blocked'] ?? ''}'.isNotEmpty)
                Text(
                  'aisw switch waits: ${a['switch_blocked']}',
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
              if (canWarm)
                SwitchListTile(
                  key: ValueKey('warmup-$k'),
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  value: a['warmup'] == true,
                  onChanged: (v) => unawaited(_setPref(a, 'warmup', v)),
                  title: const Text('Start the 5-hour window when it is free'),
                  subtitle: Text(
                    [
                      'One tiny prompt with the cheapest model',
                      if (warmUntil > 0 &&
                          warmUntil * 1000 > now.millisecondsSinceEpoch)
                        'running until ${_hm(warmUntil)}'
                      else if (lastWarm > 0)
                        'last ${_hm(lastWarm)}',
                      if ('${a['warmup_error'] ?? ''}'.isNotEmpty)
                        'failed: ${a['warmup_error']}',
                    ].join(' · '),
                  ),
                ),
              SwitchListTile(
                key: ValueKey('alerts-$k'),
                dense: true,
                contentPadding: EdgeInsets.zero,
                value: a['alerts'] == true,
                onChanged: (v) => unawaited(_setPref(a, 'alerts', v)),
                title: const Text('Notify when a window is full again'),
                subtitle: const Text(
                  'Including early or free resets of the 5-hour and weekly limits.',
                ),
              ),
              if (canWarm)
                Align(
                  alignment: Alignment.centerLeft,
                  child: TextButton.icon(
                    onPressed: warming.contains(k)
                        ? null
                        : () => unawaited(_warmup(a)),
                    icon: warming.contains(k)
                        ? const SizedBox.square(
                            dimension: 14,
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const Icon(Icons.local_fire_department_outlined),
                    label: const Text('Start the 5-hour window now'),
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _limit(AgentsPalette p, Map l, DateTime now) {
    final used = ((l['used_percent'] as num?)?.toDouble() ?? 0).clamp(0, 100);
    final reset = (l['resets_at'] as num?)?.toInt() ?? 0;
    final color = used >= 90
        ? p.danger
        : used >= 70
        ? p.warning
        : p.success;
    return Padding(
      padding: const EdgeInsets.only(bottom: 8, right: 8),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  '${l['window']}',
                  style: TextStyle(fontSize: 12, color: p.foreground),
                ),
              ),
              Text(
                [
                  '${(100 - used).round()}% left',
                  if (reset > 0)
                    agentsResetLabel(
                      DateTime.fromMillisecondsSinceEpoch(reset * 1000),
                      now,
                    )
                  else if (used < 1)
                    'not started',
                ].join(' · '),
                style: TextStyle(fontSize: 11, color: p.muted),
              ),
            ],
          ),
          const SizedBox(height: 4),
          ClipRRect(
            borderRadius: BorderRadius.circular(4),
            child: LinearProgressIndicator(
              value: used / 100,
              minHeight: 6,
              color: color,
              backgroundColor: p.subtle,
            ),
          ),
        ],
      ),
    );
  }
}

String _hm(int unixSeconds) {
  final t = DateTime.fromMillisecondsSinceEpoch(unixSeconds * 1000).toUtc();
  String two(int n) => n.toString().padLeft(2, '0');
  return '${two(t.hour)}:${two(t.minute)}Z';
}
