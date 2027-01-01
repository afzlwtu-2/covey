/// Starting a chat: the new-chat sheet (device, agent, folder, permissions, first message), the folder picker and the history of each agent's saved sessions to resume.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart' show CoreBridge;
import '../../core/formatters.dart' show pathLeaf;
import '../../core/ui_helpers.dart' show EnterSubmitField;
import '../addons.dart' show ChooseAgentsButton;
import 'agent_tiles.dart';
import 'agents_style.dart';
import 'chat_attachments.dart' show tailPath;
import 'chat_client.dart';
import 'hub_card.dart' show SeatHub;
import 'hub_seats.dart';
import 'chat_limits_panel.dart'
    show
        ChatProfileActions,
        HostChipStrip,
        findProfileQuota,
        normalizeProfileGroups;
import 'chat_pair_editing.dart';
import 'chat_thread.dart' show ModeSheet, isYoloMode;
import 'folder_chat_tile.dart'
    show
        isHomeDirectory,
        isQuickChatPath,
        kQuickChatFolderKey,
        normalizeFolderPath;
import 'hub_secrets.dart' show showHubPinSheet;
import 'new_project_sheet.dart' show showNewProjectSheet;
import 'provider_mark.dart';

/// What a sheet asks the chats pane to open: a chat on [host].
class OpenChat {
  const OpenChat(this.host, this.info);
  final String? host;
  final Map<String, dynamic> info;
}

class ChatDeviceField extends StatelessWidget {
  const ChatDeviceField({
    super.key,
    required this.devices,
    required this.selected,
    required this.onChanged,
  });

  final List<ChatHost> devices;
  final String? selected;
  final ValueChanged<ChatHost?>? onChanged;

  @override
  Widget build(BuildContext context) => DropdownButtonFormField<ChatHost>(
    initialValue: devices.where((host) => host.id == selected).firstOrNull,
    isExpanded: true,
    decoration: const InputDecoration(labelText: 'Device'),
    items: [
      for (final host in devices)
        DropdownMenuItem(
          value: host,
          child: Text(host.name, maxLines: 1, overflow: TextOverflow.ellipsis),
        ),
    ],
    onChanged: onChanged,
  );
}

/// New chat on this device: pick the agent (a sign-in here or a seat of the Hub, borrowed when the chat starts), the folder and the permissions, then write the first message.
class NewChatSheet extends StatefulWidget {
  const NewChatSheet({
    super.key,
    required this.client,
    required this.host,
    this.core,
    this.hosts = const [],
    this.cwd,
    this.quick = false,
    this.provider,
    this.quotas = const [],
    this.profileGroups = const [],
    this.fallbackKnownModels = const {},
    this.onProfileGroupsChanged,
    this.onOpen,
    this.onClose,
  });

  final ChatClient client;

  /// Lets a device with no agent turned on open its choices.
  final CoreBridge? core;

  /// The device the chat runs on: the one in hand, or the one whose project folder it opens.
  final ChatHost host;
  final List<ChatHost> hosts;
  final String? cwd;
  final bool quick;
  final String? provider;

  /// Set when the sheet sits in a pane instead of a modal: called with the new chat.
  final void Function(OpenChat open)? onOpen;

  /// Set with [onOpen]: closes the pane.
  final VoidCallback? onClose;

  /// Usage limits per sign-in on [host] (from the Agents tab), shown on the agent chips.
  final List<Map<String, dynamic>> quotas;

  /// Profile workspaces on [host] (Paid Profiles, Free Profiles, Borrowed Profiles…).
  final List<String> profileGroups;

  /// Fallback `known_models` merged from paired devices' overviews when [host] has not
  /// yet observed models for a sign-in (such as a newly borrowed sign-in).
  final Map<String, dynamic> fallbackKnownModels;

  /// Notifies the host tab when a profile group is added or an account is moved.
  final VoidCallback? onProfileGroupsChanged;

  @override
  State<NewChatSheet> createState() => _NewChatSheetState();
}

class _NewChatSheetState extends State<NewChatSheet> {
  late ChatHost host = widget.host;
  int _hostLoad = 0;
  Map<String, dynamic>? overview;
  String? provider;
  String? cwd;
  bool isQuick = false;

  /// The owner reopened the project choice with Change.
  bool _choosing = false;
  String account = '';
  // The picked sign-ins in order (the first is first in line) and an optional fallback; more
  // than one, or a fallback, makes a work plan (Target maps).
  final plan = <Map<String, dynamic>>[];
  Map<String, dynamic>? fallback;
  bool get planOn => plan.length > 1 || fallback != null;

  /// Explicit model and optional effort per sign-in (key provider/account).
  final choices = <String, Map<String, String>>{};
  bool get _canStart =>
      provider != null &&
      (plan.isNotEmpty || fallback != null) &&
      (isQuick || (cwd ?? '').isNotEmpty) &&
      !busy &&
      [
        ...plan,
        ?fallback,
      ].every((t) => (choices[targetChoiceKey(t)]?['model'] ?? '').isNotEmpty);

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

  /// The seat Hub this device borrows from, its accounts as last read, and why they could
  /// not be read (null when they could, or there is no Hub).
  HubRef? _hub;
  List<Map> _hubRaw = const [];
  String? _hubError;

  @override
  void initState() {
    super.initState();
    provider = widget.provider;
    isQuick = widget.quick || widget.cwd == kQuickChatFolderKey;
    cwd = isQuick ? null : widget.cwd;
    unawaited(_load());
    unawaited(_loadHub());
  }

  @override
  void didUpdateWidget(covariant NewChatSheet oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (widget.cwd != oldWidget.cwd ||
        widget.quick != oldWidget.quick ||
        widget.host != oldWidget.host) {
      // Another project was opened beside this pane: it is the one meant now, and what was
      // typed so far stays.
      _changeHost(widget.host);
      _useFolder(widget.cwd);
      isQuick = widget.quick || widget.cwd == kQuickChatFolderKey;
      if (isQuick) cwd = null;
      return;
    }
    if (host != widget.host) return;
    if (widget.quotas.isNotEmpty && widget.quotas != oldWidget.quotas) {
      quotas = widget.quotas;
      quotasLoading = false;
    }
    if (widget.profileGroups.isNotEmpty &&
        widget.profileGroups != oldWidget.profileGroups) {
      profileGroups = widget.profileGroups;
    }
  }

  @override
  void dispose() {
    prompt.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    final forHost = host;
    final load = ++_hostLoad;
    bool current() => mounted && load == _hostLoad;
    final fetchQuotasUpfront = host != widget.host || quotas.isEmpty;
    setState(() {
      overview = null;
      _listsOf = null;
      error = null;
      hubStore = null;
      hubTicket = null;
      if (fetchQuotasUpfront) quotasLoading = true;
    });
    unawaited(
      widget.client
          .newChatCredentialStatus(forHost.id)
          .then((r) {
            final st = r['status'];
            if (current() && st is Map && st['exists'] == true) {
              setState(() => hubStore = st);
            }
          })
          .catchError((Object _) {}),
    );

    var quotaStarted = false;
    void fetchQuotas() {
      if (quotaStarted) return;
      quotaStarted = true;
      if (current() && !quotasLoading) {
        setState(() => quotasLoading = true);
      }
      unawaited(
        widget.client
            .quotaRead(forHost.id)
            .then((q) {
              if (!current()) return;
              setState(() {
                if (q.quotas.isNotEmpty || quotas.isEmpty) quotas = q.quotas;
                if (q.profileGroups.isNotEmpty) profileGroups = q.profileGroups;
                quotasLoading = false;
              });
            })
            .catchError((_) {
              if (current()) {
                setState(() => quotasLoading = false);
              }
            }),
      );
    }

    if (fetchQuotasUpfront) fetchQuotas();

    try {
      final o = await widget.client.overview(forHost.id);
      if (!current()) return;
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
        _listsOf = null;
        if (quotas.isEmpty && cachedQuotas.isNotEmpty) {
          quotas = cachedQuotas;
        }
        if (rawGroups.isNotEmpty) profileGroups = rawGroups;
        // Pre-select the requested provider (if any), else the last used profile (or active/first
        // usable profile), along with its last used model, effort and permission level.
        _selectInitialTarget(available);
        _seedChoices();
        _seedMode();
        final home = '${o['home'] ?? ''}';
        if (cwd != null && isHomeDirectory(cwd!, home)) {
          cwd = null;
          isQuick = true;
        }
        // A chat opened without a project never guesses one: an agent at work in the wrong
        // folder is worse than one more tap.
        if (!isQuick && (cwd ?? '').isEmpty && _recent.isEmpty) isQuick = true;
      });
      // If any installed profile on this host still lacks a quota readout (e.g. initial
      // prop quotas were stale or partial), fetch fresh quotas for this host.
      final missingQuota = _ownTargets.any(
        (t) => findProfileQuota(quotas, t) == null,
      );
      if (missingQuota) fetchQuotas();
    } catch (e) {
      if (current()) {
        setState(() {
          error = agentsErrorText(e);
          quotasLoading = false;
        });
      }
    }
  }

  void _changeHost(ChatHost? selected) {
    if (selected == null || selected == host) return;
    setState(() {
      host = selected;
      cwd = null;
      isQuick = widget.quick;
      _choosing = false;
      provider = widget.provider;
      account = '';
      mode = '';
      plan.clear();
      fallback = null;
      choices.clear();
      quotas = selected == widget.host ? widget.quotas : const [];
      profileGroups = selected == widget.host ? widget.profileGroups : const [];
      quotasLoading = false;
      _hub = null;
      _hubRaw = const [];
      _hubError = null;
    });
    unawaited(_load());
    unawaited(_loadHub());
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
    final prevProvider = provider;
    provider = first == null ? null : '${first['provider']}';
    account = first == null ? '' : '${first['account']}';
    _seedChoices();
    if (provider != prevProvider || mode.isEmpty) {
      _seedMode();
    }
  }

  /// Auto-selects the caller's requested provider or the last used profile (with its last used
  /// account/seat), falling back to the first usable non-lent-out profile so New Chat / New
  /// Project always opens ready to go with explicit choices.
  void _selectInitialTarget(Iterable<Map> available) {
    final targets = _targets;
    if (targets.isEmpty) {
      provider = null;
      account = '';
      return;
    }
    bool usable(Map t) =>
        !isTargetLentOut(t, findProfileQuota(_allQuotas, t)) &&
        available.any((p) => p['id'] == t['provider']);
    final usableTargets = [
      for (final t in targets)
        if (usable(t)) t,
    ];
    if (usableTargets.isEmpty) {
      if (provider != null && !available.any((p) => p['id'] == provider)) {
        provider = null;
        account = '';
      }
      return;
    }
    if (plan.isNotEmpty || fallback != null) return;

    Map<String, dynamic>? picked;
    final lastProfile = overview?['last_profile'];
    final lastProv = lastProfile is Map
        ? '${lastProfile['provider'] ?? ''}'
        : '';
    final lastAcct = lastProfile is Map
        ? '${lastProfile['account'] ?? ''}'
        : '';

    if (widget.provider != null &&
        available.any((p) => p['id'] == widget.provider)) {
      final forProv = [
        for (final t in usableTargets)
          if (t['provider'] == widget.provider) t,
      ];
      if (forProv.isNotEmpty) {
        if (lastProv == widget.provider) {
          picked = forProv
              .where((t) => '${t['account'] ?? ''}' == lastAcct)
              .firstOrNull;
        }
        picked ??= forProv.where((t) => t['active'] == true).firstOrNull;
        picked ??= forProv.first;
      }
    }

    if (picked == null && lastProv.isNotEmpty) {
      picked = usableTargets
          .where(
            (t) =>
                t['provider'] == lastProv &&
                '${t['account'] ?? ''}' == lastAcct,
          )
          .firstOrNull;
      picked ??= usableTargets
          .where((t) => t['provider'] == lastProv)
          .firstOrNull;
    }

    if (picked == null) {
      final lastChoices = overview?['last_choices'];
      if (lastChoices is Map) {
        for (final k in lastChoices.keys) {
          picked = usableTargets
              .where((t) => targetChoiceKey(t) == '$k')
              .firstOrNull;
          if (picked != null) break;
        }
      }
    }

    picked ??= usableTargets.where((t) => t['active'] == true).firstOrNull;
    picked ??= usableTargets.first;

    plan.add(picked);
    provider = '${picked['provider']}';
    account = '${picked['account'] ?? ''}';
  }

  /// Starts each picked agent on the explicit model and effort last used with that sign-in, of
  /// those the sign-in itself offers, never "default".
  void _seedChoices() => _lists.want([...plan, ?fallback]);

  /// Selects the last used permission level for the active profile/provider, else YOLO, else
  /// the provider's first explicit permission mode.
  void _seedMode() {
    final modes = _modes(provider);
    if (modes.isEmpty) return;
    bool hasMode(String id) =>
        id.isNotEmpty && modes.any((m) => '${m['id'] ?? ''}' == id);
    final first = plan.isNotEmpty ? plan.first : fallback;
    final last = (overview?['last_choices'] as Map?) ?? const {};
    final lastProfile = overview?['last_profile'] is Map
        ? overview!['last_profile'] as Map
        : const {};
    final candidates = <String>[
      if (first != null && last[targetChoiceKey(first)] is Map)
        '${(last[targetChoiceKey(first)] as Map)['mode'] ?? ''}',
      if (provider != null && '${lastProfile['provider'] ?? ''}' == provider)
        '${lastProfile['mode'] ?? ''}',
      if (provider != null && last[provider] is Map)
        '${(last[provider] as Map)['mode'] ?? ''}',
      '${modes.firstWhere(isYoloMode, orElse: () => const {})['id'] ?? ''}',
      '${modes.first['id'] ?? ''}',
    ];
    for (final c in candidates) {
      if (hasMode(c)) {
        mode = c;
        return;
      }
    }
    mode = '${modes.first['id'] ?? ''}';
  }

  static List<Map> _providers(Map o) => [
    for (final p in (o['providers'] as List?) ?? const [])
      if (p is Map) p,
  ];

  /// Every sign-in a plan can use (see [signinTargets]).
  List<Map<String, dynamic>> get _targets => [
    ...signinTargets(overview),
    for (final h in _hubSeats) h.target,
  ];

  /// This device's sign-ins alone (what its own limits readout covers).
  List<Map<String, dynamic>> get _ownTargets => signinTargets(overview);

  /// The Hub's seats this device does not hold, for the agents installed here, each with the
  /// target it is picked as and its limits as the Hub last had them.
  List<({Map<String, dynamic> seat, AgentTarget target})> get _hubSeats {
    final hub = _hub;
    final o = overview;
    if (hub == null || o == null) return const [];
    final installed = {
      for (final pr in _providers(o))
        if (pr['available'] == true) '${pr['id']}',
    };
    return [
      for (final s in hubOnlySeats(
        hubAccounts: _hubRaw,
        local: [
          for (final a in (o['accounts'] as List?) ?? const [])
            if (a is Map) a,
        ],
        hub: hub,
      ))
        // A seat an open chat on its owner uses stays there: it is no New chat target.
        if (installed.contains('${s['provider']}') && s['in_chat'] != true)
          (
            seat: s,
            target: hubSeatTarget(s, name: '${s['name'] ?? s['provider']}'),
          ),
    ];
  }

  /// This device's limits and the Hub seats' last readings.
  List<Map<String, dynamic>> get _allQuotas {
    final result = [
      ...quotas,
      for (final h in _hubSeats) ?hubSeatQuota(h.seat, h.target),
    ];
    for (final a in (overview?['accounts'] as List?) ?? const []) {
      if (a is! Map || a['assigned'] != true) continue;
      final local = result.indexWhere((q) => sameTarget(q, a));
      Map? best = local < 0 ? null : result[local];
      for (final seat in _hubRaw) {
        final sameSeat =
            '${a['seat_id'] ?? ''}'.isNotEmpty &&
            a['seat_id'] == seat['seat_id'];
        if (seat['provider'] != a['provider'] ||
            (!sameSeat &&
                (a['peer'] != _hub?.id ||
                    a['source_account'] != hubSeatName(seat)))) {
          continue;
        }
        final q = seat['quota'];
        if (q is Map &&
            (best == null ||
                ((q['updated'] as num?) ?? 0) >
                    ((best['updated'] as num?) ?? 0))) {
          best = q;
        }
      }
      if (best == null) continue;
      final visible = {
        ...Map<String, dynamic>.from(best),
        'provider': a['provider'],
        'account': a['account'],
        'borrowed_from': '',
        'lent_to': '',
        'hold_state': '',
        if ('${a['group'] ?? ''}'.isNotEmpty) 'group': a['group'],
      };
      if (local < 0) {
        result.add(visible);
      } else {
        result[local] = visible;
      }
    }
    return result;
  }

  /// Reads the Hub's seats; a Hub that does not answer only leaves its seats out. A first
  /// failure (the link may still be coming up) is retried once before it is mentioned.
  Future<void> _loadHub({bool retried = false}) async {
    if (host.id != null) return;
    final load = _hostLoad;
    bool current() => mounted && load == _hostLoad;
    try {
      final ref = hubRefOf(SeatHub(await widget.client.seatHub()));
      if (ref == null || !current()) return;
      setState(() {
        _hub = ref;
        _hubRaw = HubSeatsCache.of(ref);
      });
      final d = await widget.client.accounts(
        ref.id,
        timeout: const Duration(seconds: 20),
      );
      final list = [
        for (final a in (d['accounts'] as List?) ?? const [])
          if (a is Map) a,
      ];
      HubSeatsCache.put(ref, list);
      if (current()) {
        setState(() {
          _hubRaw = list;
          _hubError = null;
          if (overview != null && plan.isEmpty && fallback == null) {
            final available = _providers(overview!)
                .where((p) => p['available'] == true);
            _selectInitialTarget(available);
            _seedChoices();
            _seedMode();
          }
        });
      }
    } catch (e) {
      final hub = _hub;
      if (!retried && !isLastingChatError(e) && current()) {
        await Future<void>.delayed(const Duration(seconds: 3));
        if (current()) return _loadHub(retried: true);
        return;
      }
      if (current() && hub != null) {
        setState(() => _hubError = hubReadErrorText(hub.name, e));
      }
    }
  }

  /// Borrows each Hub seat the chat's line uses and puts the borrowed copy in its place, so
  /// the chat starts on a sign-in this device holds.
  Future<void> _borrowHubSeats() async {
    final borrowed = <String, String>{};
    Future<Map<String, dynamic>> held(Map<String, dynamic> t) async {
      if (t['hub_seat'] != true) return t;
      final key = '${t['provider']}/${t['hub_id']}/${t['hub_account']}';
      final String local;
      final known = borrowed[key];
      if (known != null) {
        local = known;
      } else {
        var name = await widget.client.borrowSignin(
          '${t['provider']}',
          '${t['hub_account']}',
          '${t['hub_id']}',
          assign: t['assignable'] == true,
        );
        if (name.isEmpty) {
          // An older agent answers nothing: find the copy it made.
          final o = await widget.client.overview(host.id);
          for (final a in (o['accounts'] as List?) ?? const []) {
            if (a is Map &&
                '${a['provider']}' == '${t['provider']}' &&
                '${a['peer']}' == '${t['hub_id']}' &&
                '${a['source_account']}' == '${t['hub_account']}') {
              name = '${a['account']}';
            }
          }
        }
        if (name.isEmpty) throw StateError('That seat could not be borrowed.');
        borrowed[key] = name;
        local = name;
      }
      final next = {
        for (final e in t.entries)
          if (!const {
            'hub_seat',
            'hub_id',
            'hub_name',
            'hub_account',
            'borrowed_from',
            'lent_to',
            'assignable',
          }.contains(e.key))
            e.key: e.value,
        'account': local,
      };
      final from = targetChoiceKey(t);
      final to = targetChoiceKey(next);
      final c = choices.remove(from);
      if (c != null) choices[to] = c;
      return next;
    }

    final order = [for (final t in plan) await held(t)];
    final fb = fallback == null ? null : await held(fallback!);
    if (!mounted) return;
    setState(() {
      plan
        ..clear()
        ..addAll(order);
      fallback = fb;
      _sync();
    });
  }

  Map get _knownModels => _lists.lists;

  ModelLists? _listsOf;

  /// The model lists on the chosen device, new for each overview.
  ModelLists get _lists => _listsOf ??= () {
    final id = host.id;
    late final ModelLists lists;
    lists = ModelLists(
      known: mergeKnownModels(
        (overview?['known_models'] as Map?) ?? const {},
        widget.fallbackKnownModels,
      ),
      lastChoices: _lastChoices,
      choices: choices,
      read: (provider, account) =>
          widget.client.profileModels(id, provider, account),
      onChanged: () {
        if (mounted && identical(_listsOf, lists)) setState(() {});
      },
    );
    return lists;
  }();

  Map get _lastChoices => (overview?['last_choices'] as Map?) ?? const {};

  Map<String, dynamic> _target(Map t) => targetWithModelPayload(
    t,
    knownModels: _knownModels,
    lastChoices: _lastChoices,
    choices: choices,
  );

  Future<void> _pickModel(Map t) async {
    await _lists.ready(t);
    if (!mounted) return;
    final r = await showTargetModelPicker(
      context,
      t: t,
      knownModels: _knownModels,
      lastChoices: _lastChoices,
      choices: choices,
      requireModel: true,
    );
    if (r == null || !mounted) return;
    setState(() => _lists.pick(t, r));
  }

  /// The permission modes [id] offers (Claude Code's and Codex's always; an ACP agent's
  /// from its last chat on that device).
  List<Map> _modes(String? id) => [
    for (final m in ((overview?['modes'] as Map?)?[id] as List?) ?? const [])
      if (m is Map) m,
  ];

  String? get _projectMode {
    if (isQuick || cwd == null) return null;
    final dir = normalizeFolderPath(cwd!).replaceFirst(
      RegExp(r'^/data/user/0/com\.termux(?=/|$)'),
      '/data/data/com.termux',
    );
    final projects = overview?['project_permission_modes'];
    final modes = projects is Map ? projects[dir] : null;
    return modes is Map ? modes[provider] as String? : null;
  }

  /// The chosen mode if the picked agent offers it, else its YOLO mode, else its first mode.
  String get _mode {
    final shared = _projectMode;
    if (shared != null) return shared;
    final modes = _modes(provider);
    if (modes.isEmpty) return '';
    if (modes.any((m) => '${m['id'] ?? ''}' == mode)) return mode;
    final yolo = modes.firstWhere(isYoloMode, orElse: () => const {});
    if (yolo.isNotEmpty) return '${yolo['id'] ?? ''}';
    return '${modes.first['id'] ?? ''}';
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
      (m) => '${m['id'] ?? ''}' == current,
      orElse: () => {'id': current},
    );
    final label = explicitModeLabel(m);
    final yolo = isYoloMode(m.isEmpty ? {'id': current} : m);
    if (_projectMode != null) {
      return Chip(
        key: const ValueKey('new-chat-mode'),
        visualDensity: VisualDensity.compact,
        label: Text('Project · $label'),
      );
    }
    return ActionChip(
      key: const ValueKey('new-chat-mode'),
      visualDensity: VisualDensity.compact,
      avatar: Icon(
        yolo ? Icons.bolt : Icons.shield_outlined,
        size: 16,
        color: yolo ? p.danger : null,
      ),
      tooltip: 'What the agent may do without asking',
      label: Text(label, style: yolo ? TextStyle(color: p.danger) : null),
      onPressed: () => unawaited(_pickMode()),
    );
  }

  /// One chip per agent in the line: its model and effort, tap to change.
  Widget _modelRow(AgentsPalette p) {
    final modeChip = _modeChip(p);
    return TargetModelChips(
      order: plan,
      fallback: fallback,
      knownModels: _knownModels,
      choices: choices,
      onPick: (t) => unawaited(_pickModel(t)),
      requireModel: true,
      extraChips: [?modeChip],
    );
  }

  Future<void> _start() async {
    if (!_canStart) return;
    setState(() {
      busy = true;
      error = null;
    });
    try {
      await _borrowHubSeats();
      final text = prompt.text.trim();
      final first = await widget.client.create(host.id, {
        if (!planOn) 'provider': provider,
        if (planOn)
          'plan': {
            'targets': [for (final t in plan) _target(t)],
            'fallback': ?(fallback == null ? null : _target(fallback!)),
          },
        if (isQuick) 'quick': true else 'cwd': cwd,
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
    final device = host.id == null ? 'this device' : host.name;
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
              ? 'Credentials open on $device'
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
            final forLoad = _hostLoad;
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
                final ticket = r['ticket'];
                if (ticket is! String || ticket.isEmpty) {
                  throw ChatError(
                    'hub_ticket',
                    'Could not unlock credentials for this chat.',
                  );
                }
                if (mounted && _hostLoad == forLoad) {
                  setState(() => hubTicket = ticket);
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

  /// Project folders with chats on this device, latest first.
  List<String> get _recent {
    final home = '${overview?['home'] ?? ''}';
    return [
      for (final r in (overview?['recent'] as List?) ?? const [])
        if (!isHomeDirectory('$r', home) && !isQuickChatPath('$r')) '$r',
    ];
  }

  void _useFolder(String? path) => setState(() {
    isQuick = path == null;
    cwd = path;
    _choosing = false;
  });

  Future<void> _browse() async {
    final home = '${overview?['home'] ?? ''}';
    final picked = await showModalBottomSheet<String>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => FolderPicker(
        client: widget.client,
        host: host.id,
        homeDir: home.isEmpty ? null : home,
        recent: _recent,
      ),
    );
    if (!mounted || picked == null || isHomeDirectory(picked, home)) return;
    _useFolder(picked == kQuickChatFolderKey ? null : picked);
  }

  Future<void> _newProject() async {
    final made = await showNewProjectSheet(
      context,
      client: widget.client,
      host: host.id,
    );
    if (made != null && mounted) _useFolder(made.path);
  }

  /// The project this chat works in, or the choice of one: which folder an agent works in
  /// matters most, so it comes first and names the folder, not its long path.
  Widget _project(AgentsPalette p) {
    final path = cwd ?? '';
    final chosen = isQuick || path.isNotEmpty;
    final home = '${overview?['home'] ?? ''}';
    Widget row({
      required String id,
      required IconData icon,
      required String title,
      String? detail,
      Widget? trailing,
      bool accent = false,
      required VoidCallback? onTap,
    }) => ListTile(
      key: ValueKey(id),
      dense: true,
      leading: Icon(icon, color: accent ? p.primary : null),
      title: Text(title, maxLines: 1, overflow: TextOverflow.ellipsis),
      subtitle: detail == null
          ? null
          : Text(detail, maxLines: 2, overflow: TextOverflow.ellipsis),
      trailing: trailing,
      onTap: onTap,
    );
    if (chosen && !_choosing) {
      final change = overview == null || busy
          ? null
          : () => setState(() => _choosing = true);
      return row(
        id: 'new-chat-folder',
        icon: isQuick ? Icons.bolt_rounded : Icons.folder,
        accent: true,
        title: isQuick ? 'Quick Chat' : pathLeaf(path),
        detail: isQuick ? 'Without a project' : _where(path, home),
        trailing: TextButton(
          key: const ValueKey('new-chat-change'),
          onPressed: change,
          child: const Text('Change'),
        ),
        onTap: change,
      );
    }
    return Column(
      key: const ValueKey('new-chat-choose'),
      children: [
        for (final r in _recent.take(5))
          row(
            id: 'new-chat-recent-$r',
            icon: Icons.folder_outlined,
            title: pathLeaf(r),
            detail: _where(r, home),
            trailing: !isQuick && r == path ? const Icon(Icons.check) : null,
            onTap: () => _useFolder(r),
          ),
        row(
          id: 'new-chat-browse',
          icon: Icons.search,
          title: 'Find another folder',
          onTap: overview == null ? null : () => unawaited(_browse()),
        ),
        row(
          id: 'new-chat-new-project',
          icon: Icons.create_new_folder_outlined,
          title: 'New project',
          onTap: overview == null ? null : () => unawaited(_newProject()),
        ),
        row(
          id: 'new-chat-quick',
          icon: Icons.bolt_rounded,
          title: 'Quick Chat',
          detail: 'Without a project',
          trailing: isQuick ? const Icon(Icons.check) : null,
          onTap: () => _useFolder(null),
        ),
      ],
    );
  }

  String get _startLabel {
    if (isQuick) return 'Start Quick Chat';
    final path = cwd ?? '';
    return path.isEmpty
        ? 'Choose a project first'
        : 'Start in ${pathLeaf(path)}';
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
              const SizedBox(height: 14),
              if (widget.cwd == null && widget.hosts.length > 1) ...[
                ChatDeviceField(
                  key: const ValueKey('new-chat-device'),
                  devices: widget.hosts,
                  selected: host.id,
                  onChanged: busy ? null : _changeHost,
                ),
                const SizedBox(height: 12),
              ],
              _label(p, 'Project'),
              Material(
                color: p.subtle.withValues(alpha: 0.6),
                borderRadius: BorderRadius.circular(14),
                clipBehavior: Clip.antiAlias,
                child: _project(p),
              ),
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
              else if (o != null && providers.isEmpty && _targets.isEmpty)
                Align(
                  key: const ValueKey('new-chat-no-agents'),
                  alignment: Alignment.centerLeft,
                  child: switch (widget.core) {
                    final core? when host.id == null => ChooseAgentsButton(
                      core: core,
                      onReturn: _load,
                    ),
                    _ => Text(
                      '${host.name} runs no agents. Turn them on there in Settings → Add-ons.',
                      style: TextStyle(color: p.muted),
                    ),
                  },
                )
              else
                AgentTiles(
                  targets: _targets,
                  order: [for (final t in plan) t],
                  fallback: fallback,
                  quotas: _allQuotas,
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
              if (_hubError != null && _hubSeats.isEmpty)
                Padding(
                  key: const ValueKey('new-chat-hub-note'),
                  padding: const EdgeInsets.only(top: 6),
                  child: Text(
                    _hubError!,
                    style: TextStyle(fontSize: 12, color: p.muted),
                  ),
                ),
              if (o != null && _targets.isNotEmpty) _modelRow(p),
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
                onPressed: _canStart ? _start : null,
                icon: busy
                    ? const SizedBox.square(
                        dimension: 16,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.arrow_upward),
                label: Text(
                  _startLabel,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// Where a project is, to tell two of the same name apart: its path from [home]; a
/// very long one starts at a folder further down.
String _where(String path, String home) {
  final at = home.isNotEmpty && path.startsWith('$home/')
      ? '~${path.substring(home.length)}'
      : path;
  if (at.length <= 64) return at;
  final cut = at.indexOf('/', at.length - 62);
  return cut < 0 ? tailPath(at, 64) : '…${at.substring(cut)}';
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
    this.homeDir,
    this.recent = const [],
    this.quick = true,
    this.title,
  });

  final ChatClient client;
  final String? host;

  /// Whether Quick Chat (no project) can be picked too.
  final bool quick;

  /// Heads the sheet when what the folder is for needs saying.
  final String? title;
  final String? start;
  final String? homeDir;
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

  /// The words [hits] answer. Until they are the typed ones, nothing can be picked: it would be
  /// the folder of an earlier search, or the one browsed before.
  String _hitsFor = '';
  bool _useFirst = false; // Enter came before the results
  int _opens = 0;
  bool _opening = false;

  bool get _settled => !_opening && _find.text.trim() == _hitsFor;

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

  /// Finds folders as the owner types, like zoxide's `z words`; [now] skips the typing pause.
  void _search(String q, {bool now = false}) {
    _wait?.cancel();
    final gen = ++_gen;
    final words = q.trim();
    _useFirst = now;
    if (words.isEmpty) {
      setState(() {
        hits = null;
        _hitsFor = '';
      });
      return;
    }
    setState(() {}); // the button waits for these results
    _wait = Timer(Duration(milliseconds: now ? 0 : 200), () async {
      try {
        final found = await widget.client.findDirs(widget.host, words);
        if (!mounted || gen != _gen) return;
        if (_useFirst && found.isNotEmpty) {
          Navigator.pop(context, '${found.first['path']}');
          return;
        }
        setState(() {
          hits = found;
          _hitsFor = words;
          error = null;
        });
      } catch (e) {
        if (!mounted || gen != _gen) return;
        setState(() => error = agentsErrorText(e));
      }
    });
  }

  /// Enter picks the best match of what is typed now, also when it is still being looked up.
  void _submit(String q) {
    if (q.trim().isEmpty) return;
    if (!_settled) {
      _search(q, now: true);
      return;
    }
    final first = hits?.firstOrNull;
    if (first != null) Navigator.pop(context, '${first['path']}');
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
      _opens++;
      setState(() {
        dir = d;
        hits = null;
        _hitsFor = '';
        _opening = false;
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

  /// Browses [path]; only the last folder tapped counts, and "Use" waits for it.
  Future<void> _open(String? path) async {
    final open = ++_opens;
    setState(() => _opening = true);
    try {
      final d = await widget.client.dirs(widget.host, path);
      if (!mounted || open != _opens) return;
      setState(() {
        dir = d;
        _opening = false;
        error = null;
      });
    } catch (e) {
      if (!mounted || open != _opens) return;
      if (path != null && dir == null) return _open(null);
      setState(() {
        _opening = false;
        error = agentsErrorText(e);
      });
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
            if (widget.title case final title?)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
                child: Text(
                  title,
                  style: Theme.of(context).textTheme.titleMedium,
                ),
              ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
              child: TextField(
                key: const ValueKey('folder-find'),
                controller: _find,
                onChanged: _search,
                onSubmitted: _submit,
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
                        if (!moved && widget.quick) ...[
                          ListTile(
                            key: const ValueKey('folder-pick-quick'),
                            dense: true,
                            leading: Icon(Icons.bolt_rounded, color: p.primary),
                            title: const Text('Quick Chat'),
                            subtitle: const Text(
                              'Without a project',
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                            onTap: () =>
                                Navigator.pop(context, kQuickChatFolderKey),
                          ),
                        ],
                        if (!moved && widget.recent.isNotEmpty) ...[
                          const AgentsSectionHeader(label: 'Recent'),
                          for (final r in widget.recent)
                            ListTile(
                              dense: true,
                              leading: const Icon(Icons.history),
                              title: Text(
                                pathLeaf(r),
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                              ),
                              subtitle: Text(
                                _where(r, widget.homeDir ?? ''),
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
                onPressed: !_settled
                    ? null
                    : hits != null
                    ? (hits!.isEmpty
                          ? null
                          : () => Navigator.pop(
                              context,
                              '${hits!.first['path']}',
                            ))
                    : (d == null || isHomeDirectory(path, widget.homeDir))
                    ? null
                    : () => Navigator.pop(context, path),
                child: Text(
                  hits == null && isHomeDirectory(path, widget.homeDir)
                      ? (widget.quick
                            ? 'Choose a subfolder or Quick Chat'
                            : 'Choose a project folder')
                      : 'Use ${(hits != null ? '${hits!.firstOrNull?['path'] ?? ''}' : path).split('/').where((s) => s.isNotEmpty).lastOrNull ?? path}',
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
    final all = [
      for (final a in (overview?['accounts'] as List?) ?? const [])
        if (a is Map && a['provider'] == pr['id']) a,
    ];
    // A default slot with no sign-in is no profile to chat on (Add profile signs one in).
    final accts = [
      for (final a in all)
        if (a['empty'] != true) a,
    ];
    if (all.isEmpty) {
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
        if (a['assigned'] == true)
          'borrowed_from': ''
        else if ('${a['borrowed_from'] ?? ''}'.isNotEmpty)
          'borrowed_from': '${a['borrowed_from']}',
        if ('${a['lent_to'] ?? ''}'.isNotEmpty) 'lent_to': '${a['lent_to']}',
        if (a['assigned'] != true && '${a['hold_state'] ?? ''}'.isNotEmpty)
          'hold_state': '${a['hold_state']}',
      });
    }
  }
  return out;
}
