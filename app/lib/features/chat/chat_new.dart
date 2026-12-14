/// Starting a chat: the new-chat sheet (device, agent, folder, permissions, first message), the folder picker and the history of each agent's saved sessions to resume.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/ui_helpers.dart' show EnterSubmitField;
import 'agent_tiles.dart';
import 'agents_style.dart';
import 'chat_attachments.dart' show tailPath;
import 'chat_client.dart';
import 'chat_limits_panel.dart'
    show
        ChatProfileActions,
        HostChipStrip,
        findProfileQuota,
        normalizeProfileGroups;
import 'chat_pair_editing.dart';
import 'chat_thread.dart' show ModeSheet, ModelSheet, isYoloMode;
import 'hub_secrets.dart' show showHubPinSheet;
import 'provider_mark.dart';

/// What a sheet asks the chats pane to open: a chat on [host].
class OpenChat {
  const OpenChat(this.host, this.info);
  final String? host;
  final Map<String, dynamic> info;
}

/// New chat: pick the device, the agent, the folder and the permissions, then write the first message.
class NewChatSheet extends StatefulWidget {
  const NewChatSheet({
    super.key,
    required this.client,
    required this.hosts,
    required this.host,
    this.cwd,
    this.provider,
    this.quotas = const [],
    this.profileGroups = const [],
    this.onProfileGroupsChanged,
    this.onOpen,
    this.onClose,
  });

  final ChatClient client;
  final List<ChatHost> hosts;
  final ChatHost host;
  final String? cwd;
  final String? provider;

  /// Set when the sheet sits in a pane instead of a modal: called with the new chat.
  final void Function(OpenChat open)? onOpen;

  /// Set with [onOpen]: closes the pane.
  final VoidCallback? onClose;

  /// Usage limits per sign-in on [host] (from the Agents tab), shown on the agent chips.
  final List<Map<String, dynamic>> quotas;

  /// Profile workspaces on [host] (Paid Profiles, Free Profiles, Borrowed Profiles…).
  final List<String> profileGroups;

  /// Notifies the host tab when a profile group is added or an account is moved.
  final VoidCallback? onProfileGroupsChanged;

  @override
  State<NewChatSheet> createState() => _NewChatSheetState();
}

class _NewChatSheetState extends State<NewChatSheet> {
  late ChatHost host = widget.host;
  Map<String, dynamic>? overview;
  String? provider;
  String? cwd;
  String account = '';
  // The picked sign-ins in order (the first is first in line) and an optional fallback; more
  // than one, or a fallback, makes a work plan (Target maps).
  final plan = <Map<String, dynamic>>[];
  Map<String, dynamic>? fallback;
  bool get planOn => plan.length > 1 || fallback != null;

  /// Model and effort per picked sign-in (key provider/account); missing is the agent's default.
  final choices = <String, Map<String, String>>{};

  /// The permission mode for a single-agent chat; empty is the agent's default. Changed later
  /// only with /permissions in the chat.
  String mode = '';
  late List<Map<String, dynamic>> quotas = widget.quotas;
  late List<String> profileGroups = widget.profileGroups;
  bool quotasLoading = false;
  bool busy = false;
  String? error;
  final prompt = TextEditingController();

  /// The device's credential store (null: none, or an older Covey) and the unlock the owner
  /// gave for the chat this sheet starts.
  Map? hubStore;
  String? hubTicket;

  @override
  void initState() {
    super.initState();
    provider = widget.provider;
    cwd = widget.cwd;
    unawaited(_load());
  }

  @override
  void didUpdateWidget(covariant NewChatSheet oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (host == widget.host) {
      if (widget.quotas.isNotEmpty && widget.quotas != oldWidget.quotas) {
        quotas = widget.quotas;
        quotasLoading = false;
      }
      if (widget.profileGroups.isNotEmpty &&
          widget.profileGroups != oldWidget.profileGroups) {
        profileGroups = widget.profileGroups;
      }
    }
  }

  @override
  void dispose() {
    prompt.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    final forHost = host;
    final fetchQuotasUpfront = host != widget.host || quotas.isEmpty;
    setState(() {
      overview = null;
      error = null;
      hubStore = null;
      hubTicket = null;
      if (fetchQuotasUpfront) quotasLoading = true;
    });
    unawaited(
      widget.client
          .hubStore(forHost.id)
          .then((r) {
            final st = r['status'];
            if (mounted &&
                host == forHost &&
                st is Map &&
                st['exists'] == true) {
              setState(() => hubStore = st);
            }
          })
          .catchError((_) {}),
    );

    var quotaStarted = false;
    void fetchQuotas() {
      if (quotaStarted) return;
      quotaStarted = true;
      if (mounted && host == forHost && !quotasLoading) {
        setState(() => quotasLoading = true);
      }
      unawaited(
        widget.client
            .quotaRead(forHost.id)
            .then((q) {
              if (!mounted || host != forHost) return;
              setState(() {
                if (q.quotas.isNotEmpty || quotas.isEmpty) quotas = q.quotas;
                if (q.profileGroups.isNotEmpty) profileGroups = q.profileGroups;
                quotasLoading = false;
              });
            })
            .catchError((_) {
              if (mounted && host == forHost) {
                setState(() => quotasLoading = false);
              }
            }),
      );
    }

    if (fetchQuotasUpfront) fetchQuotas();

    try {
      final o = await widget.client.overview(forHost.id);
      if (!mounted || host != forHost) return;
      final available = _providers(o).where((p) => p['available'] == true);
      final rawGroups = [
        for (final g in (o['profile_groups'] as List?) ?? const [])
          if ('$g'.trim().isNotEmpty) '$g'.trim(),
      ];
      final cachedQuotas = [
        for (final q in (o['quotas'] as List?) ?? const [])
          if (q is Map) Map<String, dynamic>.from(q),
      ];
      setState(() {
        overview = o;
        if (quotas.isEmpty && cachedQuotas.isNotEmpty) {
          quotas = cachedQuotas;
        }
        if (rawGroups.isNotEmpty) profileGroups = rawGroups;
        // Only pre-select an agent when the caller explicitly requested one; otherwise
        // leave agent selection empty so the user picks the profile(s) consciously.
        if (widget.provider != null &&
            available.any((p) => p['id'] == widget.provider)) {
          provider = widget.provider;
          _defaultAccount();
          if (plan.isEmpty && fallback == null && provider != null) {
            plan.add(
              _targets.firstWhere(
                (t) => t['provider'] == provider && '${t['account']}' == account,
                orElse: () => _targets.firstWhere(
                  (t) => t['provider'] == provider,
                  orElse: () => _targets.first,
                ),
              ),
            );
            _sync();
          }
        } else if (provider != null &&
            !available.any((p) => p['id'] == provider)) {
          provider = null;
          account = '';
        }
        final recent = [
          for (final r in (o['recent'] as List?) ?? const []) '$r',
        ];
        cwd ??= recent.isNotEmpty ? recent.first : '${o['home'] ?? ''}';
      });
      // If any installed profile on this host still lacks a quota readout (e.g. initial
      // prop quotas were stale or partial), fetch fresh quotas for this host.
      final missingQuota = _targets.any(
        (t) => findProfileQuota(quotas, t) == null,
      );
      if (missingQuota) fetchQuotas();
    } catch (e) {
      if (mounted && host == forHost) {
        setState(() {
          error = agentsErrorText(e);
          quotasLoading = false;
        });
      }
    }
  }

  List<String> get _effectiveProfileGroups =>
      normalizeProfileGroups(profileGroups, [..._targets, ...quotas]);

  Future<String?> _addProfileGroup() async {
    final res = await ChatProfileActions.addGroup(
      context,
      client: widget.client,
      host: host.id,
      currentGroups: _effectiveProfileGroups,
    );
    if (res == null || !mounted) return null;
    setState(() => profileGroups = res.groups);
    widget.onProfileGroupsChanged?.call();
    return res.name;
  }

  Future<void> _moveProfileGroup(AgentTarget target, String group) async {
    try {
      final res = await ChatProfileActions.moveGroup(
        client: widget.client,
        host: host.id,
        target: target,
        group: group,
      );
      if (!mounted) return;
      setState(() {
        if (res.profileGroups.isNotEmpty) profileGroups = res.profileGroups;
        final accts = overview?['accounts'];
        if (accts is List) {
          for (final a in accts) {
            if (a is Map &&
                '${a['provider'] ?? ''}' == '${target['provider'] ?? ''}' &&
                '${a['account'] ?? ''}' == '${target['account'] ?? ''}') {
              a['group'] = res.group;
            }
          }
        }
        quotas = ChatProfileActions.withUpdatedGroup(quotas, target, res.group);
      });
      widget.onProfileGroupsChanged?.call();
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  /// Signs a signed-out sign-in in again, then reads the limits anew.
  Future<void> _signIn(Map q) async {
    final added = await ChatProfileActions.reSignIn(
      context,
      client: widget.client,
      host: host.id,
      quota: q,
    );
    if (added == null || !mounted) return;
    try {
      final fresh = await widget.client.quota(host.id, refresh: true);
      if (mounted) setState(() => quotas = fresh);
    } catch (_) {}
  }

  /// The chat's agent: the first in line (a plan may move it later).
  void _sync() {
    final first = plan.isNotEmpty ? plan.first : fallback;
    provider = first == null ? null : '${first['provider']}';
    account = first == null ? '' : '${first['account']}';
  }

  static List<Map> _providers(Map o) => [
    for (final p in (o['providers'] as List?) ?? const [])
      if (p is Map) p,
  ];

  /// An agent whose sign-ins are all named profiles (aisw) starts on the active one.
  void _defaultAccount() {
    final accts = [
      for (final a in (overview?['accounts'] as List?) ?? const [])
        if (a is Map && a['provider'] == provider) a,
    ];
    if (accts.isEmpty || accts.any((a) => '${a['account']}' == account)) {
      return;
    }
    account =
        '${(accts.firstWhere((a) => a['active'] == true, orElse: () => accts.first))['account']}';
  }

  /// Every sign-in a plan can use (see [signinTargets]).
  List<Map<String, dynamic>> get _targets => signinTargets(overview);

  static String _key(Map t) =>
      '${t['provider']}'
      '${'${t['account'] ?? ''}'.isEmpty ? '' : '/${t['account']}'}';

  Map<String, dynamic> _target(Map t) {
    final c = choices[_key(t)] ?? const {};
    final effort = _effort(t);
    return {
      'provider': t['provider'],
      if ('${t['account']}'.isNotEmpty) 'account': t['account'],
      if ((c['model'] ?? '').isNotEmpty) 'model': c['model'],
      if (effort.isNotEmpty) 'effort': effort,
    };
  }

  /// The picked effort, else High when the model offers it (the owner's default for new
  /// chats, 2026-12-13), else empty (the agent's default).
  String _effort(Map t) {
    final c = choices[_key(t)] ?? const {};
    if ((c['effort'] ?? '').isNotEmpty) return c['effort']!;
    final k = _known(t);
    final model = (c['model'] ?? '').isNotEmpty
        ? c['model']!
        : '${k['model'] ?? ''}';
    final models = [
      for (final m in (k['models'] as List?) ?? const [])
        if (m is Map) m,
    ];
    // The agent's default model when none is known by name; a custom model gets no default.
    final m = models.firstWhere(
      (m) => m['id'] == model,
      orElse: () =>
          model.isEmpty && models.isNotEmpty ? models.first : const {},
    );
    final efforts = [for (final e in (m['efforts'] as List?) ?? const []) '$e'];
    return efforts.contains('high') ? 'high' : '';
  }

  /// The sign-in's models from its last chat here, else the agent's default sign-in's.
  Map<String, dynamic> _known(Map t) {
    final all = (overview?['known_models'] as Map?) ?? const {};
    final k = all[_key(t)] ?? all['${t['provider']}'];
    if (k is Map) return Map<String, dynamic>.from(k);
    // Another sign-in of the same agent offers the same models.
    for (final e in all.entries) {
      if ('${e.key}'.split('/').first == '${t['provider']}' && e.value is Map) {
        return {...Map<String, dynamic>.from(e.value as Map), 'model': ''};
      }
    }
    return const {};
  }

  String _choiceLabel(Map t) {
    final c = choices[_key(t)] ?? const {};
    final model = c['model'] ?? '';
    final models = (_known(t)['models'] as List?) ?? const [];
    var name = model.isEmpty ? 'default model' : model;
    for (final m in models) {
      if (m is Map && m['id'] == model && '${m['name'] ?? ''}'.isNotEmpty) {
        name = '${m['name']}';
      }
    }
    final effort = _effort(t);
    return effort.isEmpty ? name : '$name · $effort';
  }

  Future<void> _pickModel(Map t) async {
    final k = _known(t);
    final c = choices[_key(t)] ?? const {};
    final r = await showModalBottomSheet<Map<String, String>>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (_) => ModelSheet(
        title: 'Model · ${t['name'] ?? t['provider']}',
        models: [
          for (final m in (k['models'] as List?) ?? const [])
            if (m is Map) m,
        ],
        model: c['model'] ?? '',
        effort: _effort(t),
        offerDefault: true,
        defaultModel: '${k['model'] ?? ''}',
        offerCustom: true,
      ),
    );
    if (r == null || !mounted) return;
    setState(() {
      if ((r['model'] ?? '').isEmpty && (r['effort'] ?? '').isEmpty) {
        choices.remove(_key(t));
      } else {
        choices[_key(t)] = {
          'model': r['model'] ?? '',
          'effort': r['effort'] ?? '',
        };
      }
    });
  }

  /// The permission modes [id] offers (Claude Code's and Codex's always; an ACP agent's
  /// from its last chat on that device).
  List<Map> _modes(String? id) => [
    for (final m in ((overview?['modes'] as Map?)?[id] as List?) ?? const [])
      if (m is Map) m,
  ];

  /// The chosen mode if the picked agent offers it, else its YOLO mode (the owner's default
  /// for new chats, 2026-12-13), else empty (the agent's default).
  String get _mode {
    final modes = _modes(provider);
    if (modes.any((m) => m['id'] == mode)) return mode;
    return '${modes.firstWhere(isYoloMode, orElse: () => const {})['id'] ?? ''}';
  }

  Future<void> _pickMode() async {
    final picked = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (_) => ModeSheet(modes: _modes(provider), mode: _mode),
    );
    if (picked != null && mounted) setState(() => mode = picked);
  }

  Widget? _modeChip(AgentsPalette p) {
    final modes = _modes(provider);
    if (modes.isEmpty) return null;
    final current = _mode;
    final m = modes.firstWhere(
      (m) => m['id'] == current,
      orElse: () => const {},
    );
    final name = '${m['name'] ?? ''}';
    final yolo = isYoloMode(m.isEmpty ? {'id': current} : m);
    return ActionChip(
      key: const ValueKey('new-chat-mode'),
      visualDensity: VisualDensity.compact,
      avatar: Icon(
        yolo ? Icons.bolt : Icons.shield_outlined,
        size: 16,
        color: yolo ? p.danger : null,
      ),
      tooltip: 'What the agent may do without asking',
      label: Text(
        current.isEmpty ? 'Default permissions' : name,
        style: yolo ? TextStyle(color: p.danger) : null,
      ),
      onPressed: () => unawaited(_pickMode()),
    );
  }

  /// One chip per agent in the line: its model and effort, tap to change.
  Widget _modelRow(AgentsPalette p) {
    final line = [...plan, ?fallback];
    if (line.isEmpty) return const SizedBox.shrink();
    return Padding(
      padding: const EdgeInsets.only(top: 8),
      child: Wrap(
        spacing: 6,
        runSpacing: 6,
        children: [
          for (final (i, t) in line.indexed)
            ActionChip(
              key: ValueKey('new-chat-model-${_key(t).replaceAll('/', '-')}'),
              visualDensity: VisualDensity.compact,
              avatar: ProviderMark(providerId: '${t['provider']}', size: 16),
              tooltip: 'Model and effort for ${t['name'] ?? t['provider']}',
              label: Text(
                [
                  if (line.length > 1) t == fallback ? 'fallback' : '${i + 1}',
                  _choiceLabel(t),
                ].join(' · '),
              ),
              onPressed: () => unawaited(_pickModel(t)),
            ),
          ?_modeChip(p),
        ],
      ),
    );
  }

  Future<void> _start() async {
    if (plan.isEmpty && fallback == null) return;
    if (provider == null || (cwd ?? '').isEmpty || busy) return;
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final text = prompt.text.trim();
      final first = await widget.client.create(host.id, {
        if (!planOn) 'provider': provider,
        if (planOn)
          'plan': {
            'targets': [for (final t in plan) _target(t)],
            'fallback': ?(fallback == null ? null : _target(fallback!)),
          },
        'cwd': cwd,
        if (text.isNotEmpty) 'prompt': text,
        'hub_ticket': ?hubTicket,
        if (account.isNotEmpty && !planOn) 'account': account,
        if (_mode.isNotEmpty) 'mode': _mode,
        if (!planOn) ...{
          for (final e in _target(
            plan.isNotEmpty ? plan.first : fallback!,
          ).entries)
            if (e.key == 'model' || e.key == 'effort') e.key: e.value,
        },
      });
      if (!mounted) return;
      final open = OpenChat(host.id, first);
      if (widget.onOpen != null) {
        widget.onOpen!(open);
      } else {
        Navigator.pop(context, open);
      }
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  /// Credentials for the new chat: locked (agents ask) or unlocked now, so it runs unattended.
  Widget _credentialsRow(AgentsPalette p) {
    final open = hubTicket != null;
    final deviceOpen = hubStore?['unlocked'] == true;
    return Material(
      color: p.subtle.withValues(alpha: 0.6),
      borderRadius: BorderRadius.circular(14),
      child: ListTile(
        key: const ValueKey('new-chat-credentials'),
        dense: true,
        leading: Icon(
          open ? Icons.lock_open : Icons.key_outlined,
          color: open ? p.primary : null,
        ),
        title: Text(
          open
              ? 'Credentials unlocked for this chat'
              : deviceOpen
              ? 'Credentials open on this device'
              : 'Credentials locked',
        ),
        subtitle: Text(
          open
              ? 'The agent reads them without asking until the chat stops'
              : deviceOpen
              ? 'Unlock this chat too, so it keeps reading after they lock'
              : 'The agent asks for your PIN when it needs one',
          maxLines: 2,
          overflow: TextOverflow.ellipsis,
        ),
        trailing: TextButton(
          key: const ValueKey('new-chat-unlock'),
          onPressed: () async {
            if (open) {
              setState(() => hubTicket = null);
              return;
            }
            final forHost = host;
            await showHubPinSheet(
              context,
              title: 'Unlock credentials for this chat',
              subtitle:
                  'On ${host.name == 'This device' ? 'this device' : host.name}. It lasts until the chat stops or you lock it.',
              submit: (pin, _) async {
                final r = await widget.client.hubUnlock(
                  forHost.id,
                  pin: pin,
                  ticket: true,
                );
                if (mounted && host == forHost) {
                  setState(() => hubTicket = '${r['ticket']}');
                }
              },
              fingerprint: forHost.id == null,
            );
          },
          child: Text(open ? 'Undo' : 'Unlock'),
        ),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
      ),
    );
  }

  Future<void> _pickFolder() async {
    final picked = await showModalBottomSheet<String>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => FolderPicker(
        client: widget.client,
        host: host.id,
        start: cwd,
        recent: [
          for (final r in (overview?['recent'] as List?) ?? const []) '$r',
        ],
      ),
    );
    if (picked != null) setState(() => cwd = picked);
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final o = overview;
    final providers = o == null ? const <Map>[] : _providers(o);
    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      'New chat',
                      style: Theme.of(context).textTheme.titleLarge,
                    ),
                  ),
                  if (widget.onClose != null)
                    IconButton(
                      key: const ValueKey('new-chat-close'),
                      tooltip: 'Close',
                      icon: const Icon(Icons.close),
                      onPressed: widget.onClose,
                    ),
                ],
              ),
              if (widget.hosts.length > 1) ...[
                const SizedBox(height: 14),
                _label(p, 'Device'),
                HostChipStrip(
                  hosts: widget.hosts,
                  selectedHostId: host.id,
                  wrap: true,
                  onSelect: (h) {
                    if (h == host) return;
                    setState(() {
                      host = h;
                      cwd = null;
                      // A plan names that device's sign-ins.
                      plan.clear();
                      fallback = null;
                      quotas = const [];
                    });
                    unawaited(_load());
                  },
                ),
              ],
              const SizedBox(height: 14),
              _label(
                p,
                planOn
                    ? 'Agents (work moves down the line at each limit)'
                    : 'Agent',
              ),
              if (o == null && error == null)
                const Padding(
                  padding: EdgeInsets.all(12),
                  child: Center(
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                )
              else
                AgentTiles(
                  targets: _targets,
                  order: [for (final t in plan) t],
                  fallback: fallback,
                  quotas: quotas,
                  quotasLoading: quotasLoading,
                  profileGroups: _effectiveProfileGroups,
                  onAddGroup: _addProfileGroup,
                  onMoveGroup: _moveProfileGroup,
                  onSignIn: (q) => unawaited(_signIn(q)),
                  active: [
                    for (final a in (o?['accounts'] as List?) ?? const [])
                      if (a is Map && a['active'] == true)
                        {'provider': a['provider'], 'account': a['account']},
                  ],
                  unavailable: [
                    for (final pr in providers)
                      if (pr['available'] != true) '${pr['name']}',
                  ],
                  onChanged: (order, f) => setState(() {
                    plan
                      ..clear()
                      ..addAll(order);
                    fallback = f;
                    _sync();
                  }),
                ),
              if (o != null) _modelRow(p),
              const SizedBox(height: 14),
              _label(p, 'Folder'),
              Material(
                color: p.subtle.withValues(alpha: 0.6),
                borderRadius: BorderRadius.circular(14),
                child: ListTile(
                  key: const ValueKey('new-chat-folder'),
                  dense: true,
                  leading: const Icon(Icons.folder_outlined),
                  title: Text(
                    (cwd ?? '').isEmpty ? 'Choose a folder' : cwd!,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                  ),
                  trailing: const Icon(Icons.chevron_right),
                  shape: RoundedRectangleBorder(
                    borderRadius: BorderRadius.circular(14),
                  ),
                  onTap: o == null ? null : _pickFolder,
                ),
              ),
              if (hubStore != null) ...[
                const SizedBox(height: 8),
                _credentialsRow(p),
              ],
              const SizedBox(height: 10),
              EnterSubmitField(
                controller: prompt,
                onSubmit: () => unawaited(_start()),
                builder: (context, focusNode) => TextField(
                  key: const ValueKey('new-chat-prompt'),
                  controller: prompt,
                  focusNode: focusNode,
                  minLines: 2,
                  maxLines: 8,
                  textInputAction: TextInputAction.newline,
                  inputFormatters: const [ChatPairEditing()],
                  decoration: InputDecoration(
                    hintText: 'What should the agent do? (optional)',
                    border: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(14),
                    ),
                  ),
                ),
              ),
              if (error != null)
                Padding(
                  padding: const EdgeInsets.only(top: 10),
                  child: Text(error!, style: TextStyle(color: p.danger)),
                ),
              const SizedBox(height: 14),
              FilledButton.icon(
                key: const ValueKey('new-chat-start'),
                onPressed:
                    (plan.isEmpty && fallback == null) ||
                        (cwd ?? '').isEmpty ||
                        busy
                    ? null
                    : _start,
                icon: busy
                    ? const SizedBox.square(
                        dimension: 16,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.arrow_upward),
                label: const Text('Start'),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

Widget _label(AgentsPalette p, String text) => Padding(
  padding: const EdgeInsets.only(bottom: 6),
  child: Text(
    text,
    style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: p.muted),
  ),
);

/// Browses a device's folders; recent chat folders come first.
class FolderPicker extends StatefulWidget {
  const FolderPicker({
    super.key,
    required this.client,
    required this.host,
    this.start,
    this.recent = const [],
  });

  final ChatClient client;
  final String? host;
  final String? start;
  final List<String> recent;

  @override
  State<FolderPicker> createState() => _FolderPickerState();
}

class _FolderPickerState extends State<FolderPicker> {
  Map<String, dynamic>? dir;
  String? error;
  bool moved = false; // recent folders show until the owner browses
  final _find = TextEditingController();
  // The New folder dialog's name; kept here, since the dialog still shows it while it closes.
  final _newDir = TextEditingController();
  List<Map<String, dynamic>>? hits; // the search's folders (null: browsing)
  Timer? _wait;
  int _gen = 0;

  @override
  void initState() {
    super.initState();
    unawaited(_open(widget.start));
  }

  @override
  void dispose() {
    _wait?.cancel();
    _find.dispose();
    _newDir.dispose();
    super.dispose();
  }

  /// Finds folders as the owner types, like zoxide's `z words`.
  void _search(String q) {
    _wait?.cancel();
    final gen = ++_gen;
    if (q.trim().isEmpty) {
      setState(() => hits = null);
      return;
    }
    _wait = Timer(const Duration(milliseconds: 200), () async {
      try {
        final found = await widget.client.findDirs(widget.host, q.trim());
        if (!mounted || gen != _gen) return;
        setState(() {
          hits = found;
          error = null;
        });
      } catch (e) {
        if (!mounted || gen != _gen) return;
        setState(() => error = agentsErrorText(e));
      }
    });
  }

  /// Creates [name] in the folder being browsed and opens it.
  Future<void> _makeDir(String name) async {
    final parent = '${dir?['path'] ?? ''}';
    if (parent.isEmpty || name.trim().isEmpty) return;
    try {
      final d = await widget.client.makeDir(widget.host, parent, name.trim());
      if (!mounted) return;
      _find.clear();
      _gen++;
      setState(() {
        dir = d;
        hits = null;
        moved = true;
        error = null;
      });
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  /// Asks for a new folder's name.
  Future<void> _askNewDir() async {
    final name = _newDir..clear();
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('New folder'),
        content: TextField(
          key: const ValueKey('folder-new-name'),
          controller: name,
          autofocus: true,
          decoration: InputDecoration(
            hintText: 'name or path/inside',
            helperText: 'In ${tailPath('${dir?['path'] ?? ''}', 30)}',
            helperMaxLines: 2,
          ),
          onSubmitted: (_) => Navigator.pop(c, true),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('folder-new-create'),
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Create'),
          ),
        ],
      ),
    );
    if (ok == true) await _makeDir(name.text);
  }

  Widget _hits(AgentsPalette p, List<Map<String, dynamic>> found) {
    final typed = _find.text.trim();
    final here = '${dir?['path'] ?? ''}';
    // A name with no match can be made right here.
    final create = typed.isNotEmpty && !typed.contains(' ') && here.isNotEmpty
        ? ListTile(
            key: const ValueKey('folder-create-typed'),
            dense: true,
            leading: const Icon(Icons.create_new_folder_outlined),
            title: Text('Create "$typed"'),
            subtitle: Text(
              'in ${tailPath(here, 48)}',
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
            onTap: () => unawaited(_makeDir(typed)),
          )
        : null;
    if (found.isEmpty) {
      return ListView(
        children: [
          ?create,
          Padding(
            padding: const EdgeInsets.all(20),
            child: Text(
              'No folder matches. Type part of its name; more words narrow it '
              '(the last one is the folder\'s own name).',
              style: TextStyle(color: p.muted),
            ),
          ),
        ],
      );
    }
    return ListView(
      key: const ValueKey('folder-hits'),
      children: [
        for (final f in found)
          ListTile(
            key: ValueKey('folder-hit-${f['path']}'),
            dense: true,
            leading: Icon(
              f['source'] == 'home' ? Icons.folder_outlined : Icons.history,
            ),
            title: Text(
              '${f['path']}'
                  .split('/')
                  .lastWhere((s) => s.isNotEmpty, orElse: () => '/'),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
            subtitle: Text(
              tailPath('${f['path']}', 56),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(fontFamily: kAgentsMono, fontSize: 12),
            ),
            trailing: f['git'] == true
                ? AgentsPill(label: 'git', color: p.success)
                : null,
            onTap: () => Navigator.pop(context, '${f['path']}'),
          ),
      ],
    );
  }

  Future<void> _open(String? path) async {
    try {
      final d = await widget.client.dirs(widget.host, path);
      if (!mounted) return;
      setState(() {
        dir = d;
        error = null;
      });
    } catch (e) {
      if (!mounted) return;
      if (path != null && dir == null) return _open(null);
      setState(() => error = agentsErrorText(e));
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final d = dir;
    final path = '${d?['path'] ?? ''}';
    final dirs = [for (final s in (d?['dirs'] as List?) ?? const []) '$s'];
    return SafeArea(
      child: SizedBox(
        height: MediaQuery.sizeOf(context).height * 0.75,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
              child: TextField(
                key: const ValueKey('folder-find'),
                controller: _find,
                onChanged: _search,
                onSubmitted: (_) {
                  final first = hits?.firstOrNull;
                  if (first != null) Navigator.pop(context, '${first['path']}');
                },
                decoration: InputDecoration(
                  isDense: true,
                  prefixIcon: const Icon(Icons.search, size: 20),
                  hintText: 'Find a folder by name, like zoxide',
                  suffixIcon: _find.text.isEmpty
                      ? null
                      : IconButton(
                          tooltip: 'Clear',
                          icon: const Icon(Icons.close, size: 18),
                          onPressed: () {
                            _find.clear();
                            _search('');
                          },
                        ),
                  border: const OutlineInputBorder(),
                ),
              ),
            ),
            if (hits == null)
              Padding(
                padding: const EdgeInsets.fromLTRB(8, 0, 12, 4),
                child: Row(
                  children: [
                    IconButton(
                      tooltip: 'Up',
                      icon: const Icon(Icons.arrow_upward),
                      onPressed: d == null || d['parent'] == path
                          ? null
                          : () {
                              moved = true;
                              unawaited(_open('${d['parent']}'));
                            },
                    ),
                    Expanded(
                      child: Text(
                        path,
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          fontFamily: kAgentsMono,
                          fontSize: 13,
                        ),
                      ),
                    ),
                    if (d?['git'] == true)
                      Padding(
                        padding: const EdgeInsets.only(left: 6),
                        child: AgentsPill(label: 'git', color: p.success),
                      ),
                    IconButton(
                      key: const ValueKey('folder-new'),
                      tooltip: 'New folder here',
                      icon: const Icon(Icons.create_new_folder_outlined),
                      onPressed: d == null ? null : _askNewDir,
                    ),
                  ],
                ),
              ),
            if (error != null)
              Padding(
                padding: const EdgeInsets.all(12),
                child: Text(error!, style: TextStyle(color: p.danger)),
              ),
            Expanded(
              child: hits != null
                  ? _hits(p, hits!)
                  : d == null && error == null
                  ? const Center(
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : ListView(
                      children: [
                        if (!moved && widget.recent.isNotEmpty) ...[
                          const AgentsSectionHeader(label: 'Recent'),
                          for (final r in widget.recent)
                            ListTile(
                              dense: true,
                              leading: const Icon(Icons.history),
                              title: Text(
                                r,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                              ),
                              onTap: () => Navigator.pop(context, r),
                            ),
                          const AgentsSectionHeader(label: 'Folders'),
                        ],
                        for (final name in dirs)
                          ListTile(
                            dense: true,
                            leading: const Icon(Icons.folder_outlined),
                            title: Text(name),
                            onTap: () {
                              moved = true;
                              unawaited(
                                _open(
                                  path.endsWith('/')
                                      ? '$path$name'
                                      : '$path/$name',
                                ),
                              );
                            },
                          ),
                        if (dirs.isEmpty && d != null)
                          Padding(
                            padding: const EdgeInsets.all(20),
                            child: Text(
                              'No folders here',
                              style: TextStyle(color: p.muted),
                            ),
                          ),
                      ],
                    ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
              child: FilledButton(
                key: const ValueKey('folder-use'),
                onPressed: hits != null
                    ? (hits!.isEmpty
                          ? null
                          : () => Navigator.pop(
                              context,
                              '${hits!.first['path']}',
                            ))
                    : d == null
                    ? null
                    : () => Navigator.pop(context, path),
                child: Text(
                  'Use ${(hits != null ? '${hits!.firstOrNull?['path'] ?? ''}' : path).split('/').where((s) => s.isNotEmpty).lastOrNull ?? path}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Every agent's saved sessions on a device, including ones started in a terminal; picking one resumes it as a Covey chat.
class HistorySheet extends StatefulWidget {
  const HistorySheet({
    super.key,
    required this.client,
    required this.hosts,
    required this.host,
  });

  final ChatClient client;
  final List<ChatHost> hosts;
  final ChatHost host;

  @override
  State<HistorySheet> createState() => _HistorySheetState();
}

class _HistorySheetState extends State<HistorySheet> {
  late ChatHost host = widget.host;
  List<Map<String, dynamic>>? entries;
  Map errors = const {};
  String? error;
  String? provider;
  String query = '';
  String? opening;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load({bool refresh = false}) async {
    setState(() {
      error = null;
      if (!refresh) entries = null;
    });
    try {
      final r = await widget.client.history(host.id, refresh: refresh);
      if (!mounted) return;
      setState(() {
        entries =
            [
              for (final e in (r['entries'] as List?) ?? const [])
                if (e is Map) Map<String, dynamic>.from(e),
            ]..sort(
              (a, b) => ((b['updated'] as num?) ?? 0).compareTo(
                (a['updated'] as num?) ?? 0,
              ),
            );
        errors = r['errors'] is Map ? r['errors'] as Map : const {};
      });
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _resume(Map<String, dynamic> e) async {
    final chat = '${e['chat'] ?? ''}';
    if (chat.isNotEmpty) {
      Navigator.pop(
        context,
        OpenChat(host.id, {
          'id': chat,
          'provider': e['provider'],
          'title': e['title'],
        }),
      );
      return;
    }
    setState(() => opening = '${e['native_id']}');
    try {
      final info = await widget.client.create(host.id, {
        'provider': e['provider'],
        'cwd': '${e['cwd'] ?? ''}',
        'resume': e['native_id'],
        'title': e['title'],
      });
      if (mounted) Navigator.pop(context, OpenChat(host.id, info));
    } catch (err) {
      if (mounted) setState(() => error = agentsErrorText(err));
    } finally {
      if (mounted) setState(() => opening = null);
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final all = entries;
    final providers = <String>{
      for (final e in all ?? const <Map>[]) '${e['provider']}',
    };
    final q = query.toLowerCase();
    final shown = [
      for (final e in all ?? const <Map<String, dynamic>>[])
        if ((provider == null || e['provider'] == provider) &&
            (q.isEmpty ||
                '${e['title']}'.toLowerCase().contains(q) ||
                '${e['cwd']}'.toLowerCase().contains(q)))
          e,
    ];
    final now = DateTime.now();
    return SafeArea(
      child: SizedBox(
        height: MediaQuery.sizeOf(context).height * 0.85,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 8, 4),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      'Resume a session',
                      style: Theme.of(context).textTheme.titleLarge,
                    ),
                  ),
                  IconButton(
                    tooltip: 'Refresh',
                    icon: const Icon(Icons.refresh),
                    onPressed: () => unawaited(_load(refresh: true)),
                  ),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
              child: Text(
                'Sessions saved by each agent on ${host.id == null ? 'this device' : host.name}, including those started in a terminal.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ),
            HostChipStrip(
              hosts: widget.hosts,
              selectedHostId: host.id,
              horizontalPadding: 16,
              height: 44,
              onSelect: (h) {
                if (h == host) return;
                setState(() => host = h);
                unawaited(_load());
              },
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
              child: TextField(
                decoration: InputDecoration(
                  isDense: true,
                  prefixIcon: const Icon(Icons.search),
                  hintText: 'Search titles and folders',
                  border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(14),
                  ),
                ),
                onChanged: (v) => setState(() => query = v),
              ),
            ),
            if (providers.length > 1)
              SizedBox(
                height: 44,
                child: ListView(
                  scrollDirection: Axis.horizontal,
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  children: [
                    Padding(
                      padding: const EdgeInsets.only(right: 6),
                      child: ChoiceChip(
                        label: const Text('All'),
                        selected: provider == null,
                        onSelected: (_) => setState(() => provider = null),
                      ),
                    ),
                    for (final id in providers)
                      Padding(
                        padding: const EdgeInsets.only(right: 6),
                        child: ChoiceChip(
                          avatar: ProviderMark(providerId: id, size: 16),
                          label: Text(providerFallbackLabel(id)),
                          selected: provider == id,
                          onSelected: (_) => setState(() => provider = id),
                        ),
                      ),
                  ],
                ),
              ),
            if (error != null)
              Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 20,
                  vertical: 6,
                ),
                child: Text(error!, style: TextStyle(color: p.danger)),
              ),
            for (final e in errors.entries)
              Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 20,
                  vertical: 2,
                ),
                child: Text(
                  '${providerFallbackLabel('${e.key}')}: ${e.value}',
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: p.warning),
                ),
              ),
            Expanded(
              child: all == null
                  ? (error == null
                        ? const Center(
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const SizedBox())
                  : shown.isEmpty
                  ? Center(
                      child: Text(
                        'No saved sessions',
                        style: TextStyle(color: p.muted),
                      ),
                    )
                  : ListView.builder(
                      itemCount: shown.length,
                      itemBuilder: (context, i) {
                        final e = shown[i];
                        final updated = (e['updated'] as num?)?.toInt() ?? 0;
                        return ListTile(
                          leading: ProviderMark(
                            providerId: '${e['provider']}',
                            size: 22,
                          ),
                          title: Text(
                            '${e['title'] ?? ''}'.isEmpty
                                ? 'Untitled session'
                                : '${e['title']}',
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          subtitle: Text(
                            [
                              if ('${e['cwd'] ?? ''}'.isNotEmpty) '${e['cwd']}',
                              if (updated > 0)
                                agentsRelativeTime(
                                  DateTime.fromMillisecondsSinceEpoch(updated),
                                  now,
                                ),
                            ].join(' · '),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          trailing: opening == '${e['native_id']}'
                              ? const SizedBox.square(
                                  dimension: 18,
                                  child: CircularProgressIndicator(
                                    strokeWidth: 2,
                                  ),
                                )
                              : '${e['chat'] ?? ''}'.isNotEmpty
                              ? AgentsPill(label: 'open', color: p.primary)
                              : null,
                          onTap: opening != null
                              ? null
                              : () => unawaited(_resume(e)),
                        );
                      },
                    ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Every sign-in a chat can run on, from a device's chat overview: each installed agent's
/// accounts, or its default sign-in (provider, account, name maps).
List<Map<String, dynamic>> signinTargets(Map? overview) {
  List<Map> providers() => [
    for (final p in (overview?['providers'] as List?) ?? const [])
      if (p is Map) p,
  ];
  final out = <Map<String, dynamic>>[];
  final installed = {
    for (final pr in providers())
      if (pr['available'] == true) '${pr['id']}',
  };
  for (final pr in providers()) {
    if (pr['available'] != true) continue;
    // The Claude ACP adapter runs Claude Code's own sign-ins; with Claude Code installed it
    // would only repeat them.
    if (pr['id'] == 'claude-acp' && installed.contains('claude')) continue;
    final accts = [
      for (final a in (overview?['accounts'] as List?) ?? const [])
        if (a is Map && a['provider'] == pr['id']) a,
    ];
    if (accts.isEmpty) {
      out.add({
        'provider': '${pr['id']}',
        'account': '',
        'name': '${pr['name']}',
      });
    }
    for (final a in accts) {
      out.add({
        'provider': '${pr['id']}',
        'account': '${a['account']}',
        'name': '${a['name'] ?? pr['name']}',
        if (a['active'] == true) 'active': true,
        if ('${a['group'] ?? ''}'.isNotEmpty) 'group': '${a['group']}',
        if ('${a['borrowed_from'] ?? ''}'.isNotEmpty)
          'borrowed_from': '${a['borrowed_from']}',
        if ('${a['hold_state'] ?? ''}'.isNotEmpty)
          'hold_state': '${a['hold_state']}',
      });
    }
  }
  return out;
}
