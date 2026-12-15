/// Accounts & limits: each agent sign-in (Covey's own, borrowed from another device, or an advanced command/folder login such as `ch run`) with its 5-hour and weekly windows, warm-up and refill-alert switches, the terminal's sign-in, lending, the device's answer mode, the failover order and the protocol checks that run after CLI updates.
library;

import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../../core/ui_helpers.dart' show showCoveyConfirm;
import 'agent_tiles.dart' show isTargetLentOut;
import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_limits_panel.dart'
    show
        ChatProfileActions,
        LimitDetailBar,
        ProfileGroupSectionHeader,
        ProfileGroupStrip,
        groupProfiles,
        normalizeProfileGroups,
        resolveProfileGroup,
        showMoveProfileGroupSheet;
import 'provider_mark.dart';
import 'projects_screen.dart';

/// Shows and edits one device's agent accounts and chat settings.
class AccountsScreen extends StatefulWidget {
  const AccountsScreen({
    super.key,
    required this.client,
    required this.host,
    required this.hostName,
    this.peers = const [],
    this.openProject,
  });

  final ChatClient client;
  final String? host;
  final String hostName;

  /// The paired devices this one can borrow sign-ins from (when [host] is this device).
  final List<ChatHost> peers;
  final ValueChanged<String>? openProject;

  @override
  State<AccountsScreen> createState() => _AccountsScreenState();
}

class _AccountsScreenState extends State<AccountsScreen> {
  Map<String, dynamic>? data;
  String? error;
  bool loading = false;
  final warming = <String>{};
  String? _selectedGroup;
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
    // The agent reads every sign-in's limits every two minutes while a device shows them;
    // pick up each new readout without the refresh button.
    _poll = Timer.periodic(const Duration(minutes: 2), (_) {
      if (!loading) unawaited(_load(quiet: true));
    });
  }

  @override
  void dispose() {
    _poll?.cancel();
    super.dispose();
  }

  Future<void> _load({bool refresh = false, bool quiet = false}) async {
    if (!quiet) setState(() => loading = true);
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

  List<String> get _profileGroups => normalizeProfileGroups(
    [
      for (final g in (data?['profile_groups'] as List?) ?? const [])
        if ('$g'.trim().isNotEmpty) '$g'.trim(),
    ],
    _accounts,
  );

  Future<String?> _addProfileGroup() async {
    final res = await ChatProfileActions.addGroup(
      context,
      client: widget.client,
      host: widget.host,
      currentGroups: _profileGroups,
    );
    if (res == null || !mounted) return null;
    setState(() {
      if (data != null) data!['profile_groups'] = res.groups;
    });
    return res.name;
  }

  Future<void> _moveAccountGroup(Map a) async {
    final groups = _profileGroups;
    final q = a['quota'] is Map ? a['quota'] as Map : null;
    final current = resolveProfileGroup(a, quota: q, groups: groups);
    final chosen = await showMoveProfileGroupSheet(
      context,
      profileName: '${a['name'] ?? a['provider']}',
      currentGroup: current,
      groups: groups,
      onAddGroup: _addProfileGroup,
    );
    if (chosen == null || !mounted) return;
    try {
      await ChatProfileActions.moveGroup(
        client: widget.client,
        host: widget.host,
        target: a,
        group: chosen,
      );
      await _load();
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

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
      // The mode lives in the settings now (no ~/.agent-mode): just reload them.
      await widget.client.setMode(widget.host, mode);
      await _load();
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  static const _grantScopes = [
    (
      'browser',
      'Browser',
      'Open pages in this device\'s browser and click through them (Covey\'s built-in browser on a phone, a headless one on a laptop)',
    ),
    (
      'accounts',
      'Signed-in browser',
      'On a laptop, let agents use your signed-in browser profiles (Chrome, Edge, Brave, Chromium, Firefox cookies) for pages that need a login',
    ),
    (
      'ports',
      'Ports',
      'Reach this device\'s localhost ports, and serve the chat device\'s dev servers here for apps and Chrome',
    ),
    (
      'dev',
      'Developer Mode',
      'Inspect and tap through Covey on this device (when Developer Mode is on)',
    ),
  ];

  /// What agents in chats this device operates on other devices may use here, through the
  /// short-lived token Covey sends with each message (operator grant).
  List<Widget> _operatorGrants(AgentsPalette p) {
    final set = _settings;
    final scopes = set.containsKey('operator_scopes')
        ? [for (final x in (set['operator_scopes'] as List?) ?? const []) '$x']
        : const ['browser', 'ports'];
    final hours = (set['operator_hours'] as num?)?.toInt() ?? 0;
    return [
      const AgentsSectionHeader(label: 'Chats I operate on other devices'),
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
        child: Text(
          'When this device sends a message to a chat on another device, its agent may use '
          'these here until the grant ends. Nothing else on this device opens to it.',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
      ),
      for (final (id, title, about) in _grantScopes)
        SwitchListTile(
          key: ValueKey('operator-scope-$id'),
          value: scopes.contains(id),
          title: Text(title),
          subtitle: Text(about),
          onChanged: (on) {
            final next = [
              for (final (x, _, _) in _grantScopes)
                if (x == id ? on : scopes.contains(x)) x,
            ];
            unawaited(_save(_settings..['operator_scopes'] = next));
          },
        ),
      ListTile(
        key: const ValueKey('operator-hours'),
        title: const Text('Grant lasts'),
        subtitle: const Text(
          'From the last message the chat got from this device',
        ),
        trailing: DropdownButton<int>(
          value: const [1, 4, 12, 24, 72].contains(hours) ? hours : 12,
          underline: const SizedBox.shrink(),
          items: [
            for (final h in const [1, 4, 12, 24, 72])
              DropdownMenuItem(
                value: h,
                child: Text(h == 1 ? '1 hour' : '$h hours'),
              ),
          ],
          onChanged: (h) {
            if (h != null) unawaited(_save(_settings..['operator_hours'] = h));
          },
        ),
      ),
    ];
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
        title: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            const Text('Accounts & limits'),
            if (widget.host != null)
              Text(
                widget.hostName,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
          ],
        ),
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
                if (widget.openProject != null)
                  ListTile(
                    key: const ValueKey('agent-projects'),
                    leading: const Icon(Icons.folder_outlined),
                    title: const Text('Projects'),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () async {
                      final directory = await Navigator.of(context)
                          .push<String>(
                            MaterialPageRoute(
                              builder: (_) => ProjectsScreen(
                                client: widget.client,
                                peers: widget.peers,
                              ),
                            ),
                          );
                      if (directory != null && context.mounted) {
                        Navigator.pop(context);
                        widget.openProject!(directory);
                      }
                    },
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
                    'Agents read it through Covey (the covey MCP\'s session_status, or `covey mode`). Attended: a question waits '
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
                if (_accounts.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 4),
                    child: ProfileGroupStrip(
                      groups: _profileGroups,
                      selected: _selectedGroup,
                      onSelect: (g) => setState(() => _selectedGroup = g),
                      onAddGroup: () async {
                        final added = await _addProfileGroup();
                        if (added != null && mounted) {
                          setState(() => _selectedGroup = added);
                        }
                      },
                      horizontalPadding: 16,
                      keyPrefix: 'accounts-profile',
                      wrap: true,
                    ),
                  ),
                ...() {
                  final groups = _profileGroups;
                  final grouped = groupProfiles<Map>(
                    items: _accounts,
                    groupOf: (a) => resolveProfileGroup(
                      a,
                      quota: a['quota'] is Map ? a['quota'] as Map : null,
                      groups: groups,
                    ),
                    groups: groups,
                    selectedGroup: _selectedGroup,
                  );
                  if (_accounts.isNotEmpty &&
                      grouped.isEmpty &&
                      _selectedGroup != null) {
                    return [
                      Padding(
                        padding: const EdgeInsets.all(16),
                        child: Text(
                          'No profiles in $_selectedGroup.',
                          style: TextStyle(color: p.muted),
                        ),
                      ),
                    ];
                  }
                  return [
                    for (final bucket in grouped) ...[
                      if (_selectedGroup == null)
                        ProfileGroupSectionHeader(
                          group: bucket.group,
                          count: bucket.items.length,
                          padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
                        ),
                      for (final a in bucket.items) _account(p, a, now),
                    ],
                  ];
                }(),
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
                        if (!isTargetLentOut(a) &&
                            !failover.any(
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
                const AgentsSectionHeader(label: 'Sign-ins'),
                ..._signins(p),
                const AgentsSectionHeader(label: 'Protocol checks'),
                ..._checks(p, now),
                ..._operatorGrants(p),
              ],
            ),
    );
  }

  List<Map> get _loginList => [
    for (final l in (_settings['logins'] as List?) ?? const [])
      if (l is Map) l,
  ];

  List<Widget> _signins(AgentsPalette p) {
    final installed = {for (final a in _accounts) '${a['provider']}'};
    return [
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
        child: Text(
          'Each sign-in keeps only its credentials apart. AGENTS.md and CLAUDE.md, MCP '
          'servers, skills, settings, memories, history, CLI tools and agent credentials '
          'stay shared by every sign-in on this device, and chats on different sign-ins '
          'run at once.',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
      ),
      Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12),
        child: Wrap(
          spacing: 4,
          children: [
            for (final id in kSigninAgentIds)
              if (installed.contains(id))
                TextButton.icon(
                  key: ValueKey(id == 'agy' ? 'agy-login' : 'signin-$id'),
                  onPressed: () => unawaited(_agyLogin(provider: id)),
                  icon: ProviderMark(providerId: id, size: 16),
                  label: Text('Sign in to ${agentDisplayName(id)}'),
                ),
            if (widget.host == null && widget.peers.isNotEmpty)
              TextButton.icon(
                key: const ValueKey('borrow-signin'),
                onPressed: () => unawaited(_borrow()),
                icon: const Icon(Icons.devices_other, size: 18),
                label: const Text('Borrow from another device'),
              ),
          ],
        ),
      ),
      Theme(
        data: Theme.of(context).copyWith(dividerColor: Colors.transparent),
        child: ExpansionTile(
          key: const ValueKey('advanced-logins'),
          tilePadding: const EdgeInsets.symmetric(horizontal: 16),
          title: Text(
            'Advanced: run through a command or folder',
            style: TextStyle(fontSize: 13, color: p.foreground),
          ),
          subtitle: Text(
            'For setups that cannot sign in here, such as `ch run --`',
            style: TextStyle(fontSize: 11, color: p.muted),
          ),
          children: [
            for (final l in _loginList)
              ListTile(
                key: ValueKey('login-${l['provider']}-${l['name']}'),
                dense: true,
                leading: ProviderMark(providerId: '${l['provider']}', size: 20),
                title: Text('${l['provider']} · ${l['label'] ?? l['name']}'),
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
                                  if (x['detected'] != true && !identical(x, l))
                                    x,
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
          ],
        ),
      ),
    ];
  }

  /// Takes a sign-in from another device and creates a local borrower profile.
  Future<void> _borrow() async {
    final offers = <(ChatHost, Map)>[];
    final problems = <String>[];
    await Future.wait([
      for (final h in widget.peers)
        if (h.id != null)
          widget.client
              .lendable(h.id)
              .then(
                (l) => offers.addAll([
                  for (final x in l)
                    if (x['can_hold'] == true) (h, x),
                ]),
              )
              .catchError((Object e) {
                problems.add('${h.name}: ${agentsErrorText(e)}');
              }),
    ]);
    if (!mounted) return;
    final pick = await showDialog<(ChatHost, Map)>(
      context: context,
      builder: (context) {
        final p = AgentsPalette.of(context);
        return AlertDialog(
          title: const Text('Borrow a sign-in'),
          content: SizedBox(
            width: 420,
            child: ListView(
              shrinkWrap: true,
              children: [
                Text(
                  'Choose a sign-in offered in Accounts → Lend to my devices. '
                  'Use it here until you return it. The other device waits for your return.',
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
                if (offers.isEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 12),
                    child: Text('No paired device lends a sign-in yet.'),
                  ),
                for (final (h, l) in offers)
                  ListTile(
                    key: ValueKey(
                      'borrow-${h.id}-${l['provider']}-${l['name']}',
                    ),
                    leading: ProviderMark(
                      providerId: '${l['provider']}',
                      size: 20,
                    ),
                    title: Text(
                      '${agentDisplayName('${l['provider']}')} · ${l['label'] ?? l['name']}',
                    ),
                    subtitle: Text(
                      [
                        'on ${h.name}',
                        if ('${l['lent_to'] ?? ''}'.isNotEmpty)
                          'with ${l['lent_to']} now',
                      ].join(' · '),
                    ),
                    enabled: '${l['lent_to'] ?? ''}'.isEmpty,
                    onTap: () => Navigator.pop(context, (h, l)),
                  ),
                for (final e in problems)
                  Text(e, style: TextStyle(fontSize: 12, color: p.warning)),
              ],
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: const Text('Cancel'),
            ),
          ],
        );
      },
    );
    if (pick == null) return;
    final (h, l) = pick;
    await _borrowWithForcePrompt(
      provider: '${l['provider']}',
      name: '${l['name']}',
      label: '${l['label'] ?? l['name']}',
      peerId: h.id!,
      peerName: h.name,
    );
  }

  bool _isSigninBusyError(Object e) {
    final s = '$e'.toLowerCase();
    return s.contains('signin_busy') ||
        s.contains('using this sign-in on the lending device') ||
        s.contains('close chats and terminal agents');
  }

  Future<void> _borrowWithForcePrompt({
    required String provider,
    required String name,
    required String label,
    required String peerId,
    required String peerName,
  }) async {
    try {
      await widget.client.borrowSignin(provider, name, peerId);
      await _load();
    } catch (e) {
      if (!mounted) return;
      if (_isSigninBusyError(e)) {
        final ok = await showCoveyConfirm(
          context,
          title: 'Sign-in is in use on $peerName',
          message:
              '${agentDisplayName(provider)} · $label is currently running a chat or terminal agent on $peerName. Force-stop it on $peerName and borrow this sign-in?',
          confirmLabel: 'Force stop & borrow',
          destructive: true,
        );
        if (ok && mounted) {
          try {
            await widget.client.borrowSignin(
              provider,
              name,
              peerId,
              force: true,
            );
            await _load();
            return;
          } catch (e2) {
            if (!mounted) return;
            await _load();
            if (mounted) setState(() => error = agentsErrorText(e2));
            return;
          }
        }
      }
      await _load();
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _accountAction(Map a, String action) async {
    final provider = '${a['provider']}';
    final name = '${a['account']}';
    try {
      switch (action) {
        case 'terminal':
          await widget.client.useInTerminal(widget.host, provider, name);
        case 'lend':
        case 'unlend':
          final key = '$provider/${name.isEmpty ? '~default' : name}';
          final lend = [
            for (final k in (_settings['lend'] as List?) ?? const [])
              if ('$k' != key) '$k',
            if (action == 'lend') key,
          ];
          await _save(_settings..['lend'] = lend);
          return;
        case 'takeback':
          await widget.client.takeBack(widget.host, provider, name);
        case 'return':
          await widget.client.returnSignin(provider, name);
        case 'retry-borrow':
          await _borrowWithForcePrompt(
            provider: provider,
            name: '${a['source_account']}',
            label: '${a['source_account'] ?? name}',
            peerId: '${a['peer']}',
            peerName: '${a['borrowed_from'] ?? a['peer']}',
          );
          return;
        case 'unborrow':
          await _save(
            _settings
              ..['borrow'] = [
                for (final b in (_settings['borrow'] as List?) ?? const [])
                  if (b is Map &&
                      !(b['provider'] == provider && b['local'] == name))
                    b,
              ],
          );
          return;
        case 'signout':
          await _removeSignin(a);
          return;
        case 'group':
          await _moveAccountGroup(a);
          return;
        case 'again':
          await _agyLogin(provider: provider, again: name);
          return;
      }
      await _load();
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _agyLogin({String provider = 'agy', String? again}) async {
    final added = await showSigninDialog(
      context,
      client: widget.client,
      host: widget.host,
      provider: provider,
      again: again,
    );
    if (added == null || !mounted) return;
    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
      SnackBar(
        content: Text(
          '${agentDisplayName(provider)}${added.isEmpty ? '' : ' · $added'} signed in',
        ),
      ),
    );
    await _load(refresh: true);
  }

  Future<void> _removeSignin(Map a) async {
    final name = '${a['account']}';
    final agent = agentDisplayName('${a['provider']}');
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('Sign out $agent · $name?'),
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
      await widget.client.removeSignin(widget.host, '${a['provider']}', name);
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
                    ButtonSegment(value: 'qwen', label: Text('Qwen')),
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
                    hintText: switch (provider) {
                      'claude' => '~/.claude-work',
                      'qwen' => '~/.qwen-work',
                      _ => '~/.codex-work',
                    },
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

  Widget _accountMenu(Map a) {
    final items = <PopupMenuEntry<String>>[
      const PopupMenuItem(value: 'group', child: Text('Move to group…')),
      if (a['can_terminal'] == true &&
          a['active'] != true &&
          !isTargetLentOut(a))
        const PopupMenuItem(
          value: 'terminal',
          child: Text('Use in new terminals'),
        ),
      if (a['lendable'] == true && a['lent'] != true)
        const PopupMenuItem(value: 'lend', child: Text('Lend to my devices')),
      if (a['lent'] == true)
        const PopupMenuItem(value: 'unlend', child: Text('Stop lending')),
      if ('${a['lent_to'] ?? ''}'.isNotEmpty && a['hold_state'] != 'lent')
        const PopupMenuItem(value: 'takeback', child: Text('Take back now')),
      if (widget.host == null && a['hold_state'] == 'pending')
        const PopupMenuItem(
          value: 'retry-borrow',
          child: Text('Retry borrowing'),
        ),
      if (widget.host == null &&
          ['pending', 'borrowed', 'returning'].contains(a['hold_state']))
        PopupMenuItem(
          value: 'return',
          child: Text(
            a['hold_state'] == 'pending' ? 'Cancel checkout' : 'Return sign-in',
          ),
        ),
      if ('${a['borrowed_from'] ?? ''}'.isNotEmpty && a['hold_state'] == null)
        const PopupMenuItem(value: 'unborrow', child: Text('Stop borrowing')),
      if (a['covey'] == true && a['hold_state'] != 'lent')
        const PopupMenuItem(value: 'again', child: Text('Sign in again')),
      if (a['covey'] == true && a['hold_state'] != 'lent')
        const PopupMenuItem(value: 'signout', child: Text('Sign out')),
    ];
    if (items.isEmpty) return const SizedBox.shrink();
    return PopupMenuButton<String>(
      key: ValueKey('account-menu-${a['provider']}-${a['account']}'),
      tooltip: 'Sign-in actions',
      icon: const Icon(Icons.more_vert, size: 18),
      onSelected: (v) => unawaited(_accountAction(a, v)),
      itemBuilder: (_) => items,
    );
  }

  String _expiry(Object? value) {
    if (value is! num || value <= 0) return 'at an unknown time';
    final utc = DateTime.fromMillisecondsSinceEpoch(
      value.toInt() * 1000,
      isUtc: true,
    );
    return '${utc.toIso8601String().substring(0, 16).replaceFirst('T', ' ')}Z';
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
                      '${a['name']}',
                      style: TextStyle(
                        fontWeight: FontWeight.w600,
                        color: p.foreground,
                      ),
                    ),
                  ),
                  if ('${q['plan'] ?? ''}'.isNotEmpty)
                    AgentsPill(label: '${q['plan']}', color: p.muted),
                  if (a['active'] == true)
                    Tooltip(
                      message: 'New terminals on this device use this sign-in',
                      child: AgentsPill(label: 'terminal', color: p.primary),
                    ),
                  _accountMenu(a),
                ],
              ),
              const SizedBox(height: 8),
              for (final l in limits) _limit(p, l, now),
              if (q['signin'] == true)
                SigninNeeded(
                  key: ValueKey('account-signin-$k'),
                  detail: '${q['error']}',
                  onSignIn: () => unawaited(
                    _agyLogin(
                      provider: '${a['provider']}',
                      again: '${a['account'] ?? ''}',
                    ),
                  ),
                )
              else if ('${q['error'] ?? ''}'.isNotEmpty)
                Text(
                  '${q['error']}',
                  style: TextStyle(fontSize: 12, color: p.warning),
                ),
              if ('${a['lent_to'] ?? ''}${a['borrowed_from'] ?? ''}'.isNotEmpty)
                Text(switch (a['hold_state']) {
                  'lent' => 'Lent to ${a['lent_to']} until they return it',
                  'pending' => 'Checkout pending from ${a['borrowed_from']}',
                  'returning' => 'Return pending to ${a['borrowed_from']}',
                  'borrowed' => 'Borrowed from ${a['borrowed_from']}',
                  _ when '${a['lent_to'] ?? ''}'.isNotEmpty =>
                    'Lent to ${a['lent_to']} while in use',
                  _ => 'Borrowed from ${a['borrowed_from']} while in use',
                }, style: TextStyle(fontSize: 12, color: p.muted)),
              if (['borrowed', 'returning', 'lent'].contains(a['hold_state']))
                Text(
                  'Access token expires ${_expiry(a['access_expires_at'])}\n'
                  'Refresh token expires ${_expiry(a['refresh_expires_at'])}',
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
                      'One tiny prompt with the cheapest model, sent by one '
                          'of your devices',
                      if (lastWarm > 0) 'last ping ${_hm(lastWarm)}',
                      if (warmUntil > 0 &&
                          warmUntil * 1000 > now.millisecondsSinceEpoch)
                        'window until ${_hm(warmUntil)}',
                      if ('${a['warmup_error'] ?? ''}'.isNotEmpty)
                        'failed: ${a['warmup_error']}',
                    ].join(' · '),
                  ),
                ),
              if (a['provider'] != 'qwen')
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
    final trailing = reset > 0
        ? agentsResetLabel(
            DateTime.fromMillisecondsSinceEpoch(reset * 1000),
            now,
          )
        : used < 1
        ? 'not started'
        : '';
    return LimitDetailBar(
      title: '${l['window']}',
      usedPercent: used.toDouble(),
      trailingDetail: trailing,
      padding: const EdgeInsets.only(bottom: 8, right: 8),
      titleStyle: TextStyle(fontSize: 12, color: p.foreground),
    );
  }
}

String _hm(int unixSeconds) {
  final t = DateTime.fromMillisecondsSinceEpoch(unixSeconds * 1000).toUtc();
  String two(int n) => n.toString().padLeft(2, '0');
  return '${two(t.hour)}:${two(t.minute)}Z';
}

/// Signs an account in through Covey: a name, then the sign-in page and its code (Antigravity,
/// Claude Code), or the page and a one-time code to enter there (Codex).
/// A sign-in that stopped working: "Signed out" and a Sign in button instead of the CLI's error
/// (the error stays in the tooltip).
class SigninNeeded extends StatelessWidget {
  const SigninNeeded({
    super.key,
    required this.onSignIn,
    this.detail = '',
    this.dense = false,
  });

  final VoidCallback onSignIn;
  final String detail;

  /// One small line for the limits lists.
  final bool dense;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final button = dense
        ? TextButton(
            style: TextButton.styleFrom(
              visualDensity: VisualDensity.compact,
              padding: const EdgeInsets.symmetric(horizontal: 8),
              minimumSize: const Size(0, 26),
              tapTargetSize: MaterialTapTargetSize.shrinkWrap,
              textStyle: const TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w600,
              ),
            ),
            onPressed: onSignIn,
            child: const Text('Sign in'),
          )
        : FilledButton.tonalIcon(
            style: FilledButton.styleFrom(visualDensity: VisualDensity.compact),
            onPressed: onSignIn,
            icon: const Icon(Icons.login, size: 16),
            label: const Text('Sign in'),
          );
    final note = Tooltip(
      message: detail.isEmpty ? 'The sign-in expired or was revoked' : detail,
      triggerMode: TooltipTriggerMode.tap,
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(
            Icons.lock_clock_outlined,
            size: dense ? 13 : 15,
            color: p.warning,
          ),
          const SizedBox(width: 4),
          Text(
            'Signed out',
            style: TextStyle(fontSize: dense ? 11 : 12, color: p.warning),
          ),
        ],
      ),
    );
    if (dense) {
      return Row(mainAxisSize: MainAxisSize.min, children: [note, button]);
    }
    return Row(children: [note, const Spacer(), button]);
  }
}

/// Signs an account in (or, with [again], an existing sign-in anew; an empty [again] is the
/// device's own Claude Code or Codex sign-in). Returns the account's name once it is signed in.
Future<String?> showSigninDialog(
  BuildContext context, {
  required ChatClient client,
  required String? host,
  required String provider,
  String? again,
}) => showDialog<String>(
  context: context,
  barrierDismissible: false,
  builder: (context) => SigninDialog(
    client: client,
    host: host,
    provider: provider,
    agentName: agentDisplayName(provider),
    again: again,
  ),
);

/// The sign-in steps: a name, the page to open, and the code it shows.
class SigninDialog extends StatefulWidget {
  const SigninDialog({
    super.key,
    required this.client,
    required this.host,
    this.provider = 'agy',
    this.agentName = 'Antigravity',
    this.again,
  });

  final ChatClient client;
  final String? host;
  final String provider;
  final String agentName;

  /// An existing sign-in to sign in anew (its token expired or was revoked).
  final String? again;

  @override
  State<SigninDialog> createState() => _SigninDialogState();
}

class _SigninDialogState extends State<SigninDialog> {
  late final name = TextEditingController(text: widget.again ?? '');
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
        provider: widget.provider,
        again: widget.again != null,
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
      // The CLI exits after a wrong code: start again from the name.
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
    final deviceCode = '${l?['code'] ?? ''}';
    final needsCode = l?['needs_code'] != false;
    return AlertDialog(
      title: Text(
        widget.again == null
            ? 'Sign in to ${widget.agentName}'
            : widget.again!.isEmpty
            ? 'Sign in again: ${widget.agentName}'
            : 'Sign in again: ${widget.agentName} · ${widget.again}',
      ),
      content: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (l == null && widget.again == '') ...[
              Text(
                'This device\'s own ${widget.agentName} sign-in, the one terminals use. '
                'Its old sign-in has expired or was revoked.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ] else if (l == null) ...[
              Text(
                widget.provider == 'agy'
                    ? 'Covey keeps this sign-in in the account\'s own keyring, so it runs beside '
                          'your other Antigravity accounts.'
                    : 'Covey keeps only this account\'s credentials apart; it shares this '
                          'device\'s instructions, MCP servers, skills and memories.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
              TextField(
                key: const ValueKey('agy-login-name'),
                controller: name,
                autofocus: true,
                enabled: !busy && widget.again == null,
                decoration: const InputDecoration(
                  labelText: 'Name',
                  hintText: 'work',
                ),
                onSubmitted: (_) => busy ? null : unawaited(_start()),
              ),
            ] else ...[
              Text(
                widget.provider == 'agy'
                    ? '1. Open this page in a browser and sign in with the Google account:'
                    : '1. Open this page in a browser and sign in:',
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
              if (needsCode) ...[
                Text(
                  '2. Paste the code the page shows (or the whole address it ends on):',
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
              ] else ...[
                Text(
                  '2. Enter this one-time code there, then come back:',
                  style: TextStyle(fontSize: 13, color: p.foreground),
                ),
                const SizedBox(height: 6),
                SelectableText(
                  deviceCode,
                  key: const ValueKey('signin-device-code'),
                  style: TextStyle(
                    fontSize: 22,
                    fontWeight: FontWeight.w600,
                    letterSpacing: 2,
                    color: p.foreground,
                  ),
                ),
              ],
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
              : Text(
                  l == null
                      ? 'Next'
                      : needsCode
                      ? 'Sign in'
                      : 'I have signed in',
                ),
        ),
      ],
    );
  }
}
