/// Accounts & limits: each agent sign-in (aisw profiles and extra logins such as `ch run`) with its 5-hour and weekly windows, warm-up (global and per account) and refill-alert switches, the device's answer mode, the failover order and the protocol checks that run after CLI updates.
library;

import 'dart:async';

import 'package:flutter/services.dart';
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
                    'answer. Unattended: answered at once. Permissions wait for you unless YOLO is on; in YOLO, '
                    'the safety prompts an agent still raises are approved for you when unattended (after the same wait '
                    'when attended), except removing /, the home folder or a top-level folder.',
                    style: TextStyle(fontSize: 12, color: p.muted),
                  ),
                ),
                const AgentsSectionHeader(label: 'Accounts'),
                SwitchListTile(
                  key: const ValueKey('warmups-all'),
                  value: d?['warmups_enabled'] == true,
                  onChanged: (v) =>
                      unawaited(_save(_settings..['warmups'] = v)),
                  title: const Text('Warm-up pings'),
                  subtitle: const Text(
                    'Starts a free 5-hour window with one tiny prompt so its reset clock runs. '
                    'Off stops every account\'s pings; each account below has its own switch too.',
                  ),
                ),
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
                const AgentsSectionHeader(label: 'Logins'),
                ..._logins(p),
                const AgentsSectionHeader(label: 'Protocol checks'),
                ..._checks(p, now),
              ],
            ),
    );
  }

  List<Map> get _loginList => [
    for (final l in (_settings['logins'] as List?) ?? const [])
      if (l is Map) l,
  ];

  List<Widget> _logins(AgentsPalette p) => [
    Padding(
      padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
      child: Text(
        'Extra sign-ins that run side by side: an agent started through a wrapper '
        '(Claude through `ch run --`) or with its own configuration folder '
        '(CLAUDE_CONFIG_DIR, CODEX_HOME; sign in there once from a terminal). '
        'Antigravity accounts from aisw each get a private keyring, so they run at once too; '
        'you can also sign an Antigravity account in here, without aisw (on Android this needs '
        'pkg install dbus in the Terminal).',
        style: TextStyle(fontSize: 12, color: p.muted),
      ),
    ),
    for (final l in _loginList)
      ListTile(
        key: ValueKey('login-${l['provider']}-${l['name']}'),
        dense: true,
        leading: ProviderMark(providerId: '${l['provider']}', size: 20),
        title: Text('${l['provider']} · ${l['name']}'),
        subtitle: Text(
          [
            if ((l['command'] as List?)?.isNotEmpty ?? false)
              'runs ${(l['command'] as List).join(' ')}',
            if ('${l['config_dir'] ?? ''}'.isNotEmpty)
              'folder ${l['config_dir']}',
            if (l['detected'] == true) 'found on this device',
          ].join(' · '),
        ),
        trailing: l['detected'] == true
            ? null
            : IconButton(
                tooltip: 'Remove this login',
                icon: const Icon(Icons.close),
                onPressed: () => unawaited(
                  _save(
                    _settings
                      ..['logins'] = [
                        for (final x in _loginList)
                          if (x['detected'] != true && !identical(x, l)) x,
                      ],
                  ),
                ),
              ),
      ),
    Padding(
      padding: const EdgeInsets.symmetric(horizontal: 12),
      child: Align(
        alignment: Alignment.centerLeft,
        child: TextButton.icon(
          key: const ValueKey('add-login'),
          onPressed: () => unawaited(_addLogin()),
          icon: const Icon(Icons.person_add_alt),
          label: const Text('Add a login'),
        ),
      ),
    ),
    if (_accounts.any((a) => a['provider'] == 'agy'))
      Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12),
        child: Align(
          alignment: Alignment.centerLeft,
          child: TextButton.icon(
            key: const ValueKey('agy-login'),
            onPressed: () => unawaited(_agyLogin()),
            icon: const Icon(Icons.login),
            label: const Text('Sign in an Antigravity account'),
          ),
        ),
      ),
  ];

  Future<void> _agyLogin() async {
    final added = await showDialog<String>(
      context: context,
      barrierDismissible: false,
      builder: (context) =>
          _AgyLoginDialog(client: widget.client, host: widget.host),
    );
    if (added == null || !mounted) return;
    ScaffoldMessenger.maybeOf(
      context,
    )?.showSnackBar(SnackBar(content: Text('Antigravity · $added signed in')));
    await _load(refresh: true);
  }

  Future<void> _removeAgy(Map a) async {
    final name = '${a['account']}';
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('Sign out Antigravity · $name?'),
        content: const Text(
          'Covey forgets this sign-in. Chats on it stop working until you sign in again.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('Sign out'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await widget.client.removeAgyAccount(widget.host, name);
      await _load();
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _addLogin() async {
    final name = TextEditingController();
    final command = TextEditingController();
    final folder = TextEditingController();
    var provider = 'claude';
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => StatefulBuilder(
        builder: (context, setLocal) => AlertDialog(
          title: const Text('Add a login'),
          content: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                SegmentedButton<String>(
                  segments: const [
                    ButtonSegment(value: 'claude', label: Text('Claude Code')),
                    ButtonSegment(value: 'codex', label: Text('Codex')),
                  ],
                  selected: {provider},
                  showSelectedIcon: false,
                  onSelectionChanged: (v) => setLocal(() => provider = v.first),
                ),
                TextField(
                  key: const ValueKey('login-name'),
                  controller: name,
                  decoration: const InputDecoration(labelText: 'Name'),
                ),
                TextField(
                  key: const ValueKey('login-command'),
                  controller: command,
                  decoration: const InputDecoration(
                    labelText: 'Command (optional)',
                    hintText: 'ch run --',
                  ),
                ),
                TextField(
                  key: const ValueKey('login-folder'),
                  controller: folder,
                  decoration: InputDecoration(
                    labelText: 'Configuration folder (optional)',
                    hintText: provider == 'claude'
                        ? '~/.claude-work'
                        : '~/.codex-work',
                  ),
                ),
              ],
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              key: const ValueKey('login-save'),
              onPressed: () => Navigator.pop(context, true),
              child: const Text('Add'),
            ),
          ],
        ),
      ),
    );
    if (ok != true) return;
    final login = <String, dynamic>{
      'provider': provider,
      'name': name.text.trim(),
      if (command.text.trim().isNotEmpty)
        'command': command.text.trim().split(RegExp(r'\s+')),
      if (folder.text.trim().isNotEmpty) 'config_dir': folder.text.trim(),
    };
    await _save(
      _settings
        ..['logins'] = [
          for (final x in _loginList)
            if (x['detected'] != true) x,
          login,
        ],
    );
  }

  final checking = <String>{};

  List<Widget> _checks(AgentsPalette p, DateTime now) {
    final results = [
      for (final r in (data?['smoke'] as List?) ?? const [])
        if (r is Map) r,
    ];
    return [
      SwitchListTile(
        key: const ValueKey('smoke-checks'),
        value: data?['smoke_enabled'] == true,
        onChanged: (v) => unawaited(_save(_settings..['smoke_checks'] = v)),
        title: const Text('Check each agent after it updates'),
        subtitle: const Text(
          'When a CLI\'s version changes, Covey runs a two-turn chat on its cheapest model '
          'and notifies you if the chat protocol broke.',
        ),
      ),
      for (final r in results) _check(p, r, now),
    ];
  }

  Widget _check(AgentsPalette p, Map r, DateTime now) {
    final id = '${r['provider']}';
    final at = (r['at'] as num?)?.toInt() ?? 0;
    final unknown = [for (final u in (r['unknown'] as List?) ?? const []) '$u'];
    final running = r['running'] == true || checking.contains(id);
    final ok = r['ok'] == true;
    // Skipped: no login could run a turn (out of quota, signed out, service down).
    final skipped = r['skipped'] == true;
    return ListTile(
      key: ValueKey('check-$id'),
      leading: ProviderMark(providerId: id, size: 20),
      title: Text(
        '${r['name'] ?? id}${'${r['version'] ?? ''}'.isEmpty ? '' : ' ${r['version']}'}',
      ),
      subtitle: Text(
        [
          if (at == 0)
            'Not checked yet'
          else
            '${ok ? 'Passed' : (skipped ? 'Not checked (no login could run it)' : 'Failed')} ${agentsElapsed(now.difference(DateTime.fromMillisecondsSinceEpoch(at * 1000)))} ago'
                '${'${r['account'] ?? ''}'.isEmpty ? '' : ' with ${r['account']}'}',
          if (!ok && '${r['error'] ?? ''}'.isNotEmpty) '${r['error']}',
          if (unknown.isNotEmpty) 'Not handled yet: ${unknown.join(', ')}',
        ].join('\n'),
        style: TextStyle(
          color: at > 0 && !ok && !skipped ? p.danger : p.muted,
          fontSize: 12,
        ),
      ),
      trailing: running
          ? const SizedBox.square(
              dimension: 18,
              child: CircularProgressIndicator(strokeWidth: 2),
            )
          : TextButton(
              onPressed: () => unawaited(_runCheck(id)),
              child: const Text('Check now'),
            ),
    );
  }

  Future<void> _runCheck(String id) async {
    setState(() => checking.add(id));
    try {
      await widget.client.smoke(widget.host, id);
      // The check takes seconds to minutes; follow it until it ends.
      for (var i = 0; i < 60 && mounted; i++) {
        await Future<void>.delayed(const Duration(seconds: 5));
        await _load();
        final r = ((data?['smoke'] as List?) ?? const [])
            .whereType<Map>()
            .where((r) => r['provider'] == id);
        if (r.isNotEmpty && r.first['running'] != true) break;
      }
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => checking.remove(id));
    }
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
                  if (a['covey'] == true)
                    IconButton(
                      key: ValueKey('agy-remove-${a['account']}'),
                      tooltip: 'Sign out of this account',
                      visualDensity: VisualDensity.compact,
                      icon: const Icon(Icons.logout, size: 18),
                      onPressed: () => unawaited(_removeAgy(a)),
                    ),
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
                  value:
                      a['warmup'] == true && data?['warmups_enabled'] == true,
                  onChanged: data?['warmups_enabled'] == true
                      ? (v) => unawaited(_setPref(a, 'warmup', v))
                      : null,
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
              value: ((100 - used) / 100).clamp(0.0, 1.0),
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

/// Signs an Antigravity account in through Covey: a name, then the Google page and its code.
class _AgyLoginDialog extends StatefulWidget {
  const _AgyLoginDialog({required this.client, required this.host});

  final ChatClient client;
  final String? host;

  @override
  State<_AgyLoginDialog> createState() => _AgyLoginDialogState();
}

class _AgyLoginDialogState extends State<_AgyLoginDialog> {
  final name = TextEditingController();
  final code = TextEditingController();
  Map<String, dynamic>? login;
  String? error;
  bool busy = false;

  @override
  void dispose() {
    name.dispose();
    code.dispose();
    super.dispose();
  }

  Future<void> _start() async {
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final l = await widget.client.startAgyLogin(
        widget.host,
        name.text.trim(),
      );
      if (mounted) setState(() => login = l);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  Future<void> _finish() async {
    final l = login!;
    setState(() {
      busy = true;
      error = null;
    });
    try {
      await widget.client.finishAgyLogin(
        widget.host,
        '${l['id']}',
        code.text.trim(),
      );
      if (mounted) Navigator.pop(context, '${l['account']}');
    } catch (e) {
      // agy exits after a wrong code: start again from the name.
      if (mounted) {
        setState(() {
          error = agentsErrorText(e);
          login = null;
          code.clear();
        });
      }
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  void _cancel() {
    final l = login;
    if (l != null) {
      unawaited(
        widget.client
            .cancelAgyLogin(widget.host, '${l['id']}')
            .catchError((_) {}),
      );
    }
    Navigator.pop(context);
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final l = login;
    final url = '${l?['url'] ?? ''}';
    return AlertDialog(
      title: const Text('Sign in an Antigravity account'),
      content: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (l == null) ...[
              Text(
                'Covey keeps this sign-in in the account\'s own keyring, so it runs beside '
                'your other Antigravity accounts.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
              TextField(
                key: const ValueKey('agy-login-name'),
                controller: name,
                autofocus: true,
                enabled: !busy,
                decoration: const InputDecoration(
                  labelText: 'Name',
                  hintText: 'work',
                ),
                onSubmitted: (_) => busy ? null : unawaited(_start()),
              ),
            ] else ...[
              Text(
                '1. Open this page in a browser and sign in with the Google account:',
                style: TextStyle(fontSize: 13, color: p.foreground),
              ),
              const SizedBox(height: 6),
              SelectableText(
                url,
                key: const ValueKey('agy-login-url'),
                maxLines: 3,
                style: TextStyle(fontSize: 12, color: p.primary),
              ),
              Align(
                alignment: Alignment.centerLeft,
                child: TextButton.icon(
                  onPressed: () {
                    unawaited(Clipboard.setData(ClipboardData(text: url)));
                    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
                      const SnackBar(content: Text('Sign-in page copied')),
                    );
                  },
                  icon: const Icon(Icons.copy, size: 16),
                  label: const Text('Copy'),
                ),
              ),
              Text(
                '2. Paste the code Google shows (or the whole address it ends on):',
                style: TextStyle(fontSize: 13, color: p.foreground),
              ),
              TextField(
                key: const ValueKey('agy-login-code'),
                controller: code,
                autofocus: true,
                enabled: !busy,
                decoration: const InputDecoration(labelText: 'Code'),
                onSubmitted: (_) => busy ? null : unawaited(_finish()),
              ),
            ],
            if (error != null)
              Padding(
                padding: const EdgeInsets.only(top: 10),
                child: Text(error!, style: TextStyle(color: p.danger)),
              ),
          ],
        ),
      ),
      actions: [
        TextButton(onPressed: _cancel, child: const Text('Cancel')),
        FilledButton(
          key: const ValueKey('agy-login-next'),
          onPressed: busy
              ? null
              : () => unawaited(l == null ? _start() : _finish()),
          child: busy
              ? const SizedBox.square(
                  dimension: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : Text(l == null ? 'Next' : 'Sign in'),
        ),
      ],
    );
  }
}
