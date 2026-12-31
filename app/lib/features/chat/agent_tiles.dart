/// New chat's agent picker: reuses the shared ProfileLimitTile and ProfileGroupStrip widgets to show every sign-in grouped by profile workspace with all its limit windows and reset times; tap picks agents in order (the first is first in line), long press, right click or ⋮ makes one first, fallback, or moves its group.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_limits_panel.dart';
import 'chat_thread.dart' show ModelSheet;
import 'provider_mark.dart';

/// One sign-in a chat can run on: {provider, account, name, group?, borrowed_from?, lent_to?, hold_state?}.
typedef AgentTarget = Map<String, dynamic>;

bool sameTarget(Map a, Map b) =>
    a['provider'] == b['provider'] &&
    '${a['account'] ?? ''}' == '${b['account'] ?? ''}';

/// Whether a sign-in on this device is currently lent out to another device (and therefore
/// must not be selected for chats, switches, failover or terminals here).
bool isTargetLentOut(Map t, [Map? quota]) =>
    '${t['hold_state'] ?? quota?['hold_state'] ?? ''}' == 'lent' ||
    targetLentTo(t, quota).isNotEmpty;

/// Name of the device holding this lent-out sign-in (empty when not lent out).
String targetLentTo(Map t, [Map? quota]) =>
    '${t['lent_to'] ?? quota?['lent_to'] ?? ''}'.trim();

/// Canonical key for per-sign-in model/effort overrides (`provider` or `provider/account`).
String targetChoiceKey(Map t) =>
    '${t['provider']}'
    '${'${t['account'] ?? ''}'.isEmpty ? '' : '/${t['account']}'}';

String _providerFamily(String provider) =>
    provider == 'claude-acp' ? 'claude' : provider;

bool _hasKnownModels(Object? entry) =>
    entry is Map && (entry['models'] as List?)?.isNotEmpty == true;

/// Merges [primary] `known_models` with [fallback] (for example, from paired devices'
/// overviews). Entries already present with models in [primary] win; fallback entries clear
/// their last chosen `model` and `effort` so another device's preference is never shown as
/// this device's default.
Map<String, dynamic> mergeKnownModels(Map primary, Map fallback) {
  final out = <String, dynamic>{};
  for (final e in primary.entries) {
    if (e.value is Map) {
      out['${e.key}'] = Map<String, dynamic>.from(e.value as Map);
    }
  }
  for (final e in fallback.entries) {
    final k = '${e.key}';
    if (_hasKnownModels(out[k]) || !_hasKnownModels(e.value)) continue;
    final m = Map<String, dynamic>.from(e.value as Map)
      ..['model'] = ''
      ..['effort'] = '';
    out[k] = m;
  }
  return out;
}

/// Whether [knownModels] has the list of [t]'s own sign-in. Another profile of the same agent may
/// offer other models (a free and a paid plan), so its list is only a stand-in.
bool ownsKnownModels(Map knownModels, Map t) =>
    _hasKnownModels(knownModels[targetChoiceKey(t)]);

/// The model lists of the profiles a sheet offers, with the choices made from them. The profile
/// that is picked is asked for its own list at once; until it answers it shows no other's.
class ModelLists {
  ModelLists({
    required this.known,
    required this.lastChoices,
    required this.choices,
    required this.onChanged,
    this.read,
  });

  Map known;
  Map lastChoices;

  /// The model and effort of each sign-in, by [targetChoiceKey].
  final Map<String, Map<String, String>> choices;
  final VoidCallback onChanged;

  /// Asks a sign-in's agent (`GET /models`); null where nothing can be asked.
  final Future<Map<String, dynamic>> Function(String provider, String account)?
  read;

  final _asked = <String, Future<void>>{};
  final _loading = <String>{};
  final _answers = <String, Map<String, dynamic>>{};

  /// Choices this class made itself; a better list may change them. The owner's own stay.
  final _seeded = <String>{};

  bool loading(Map t) => _loading.contains(targetChoiceKey(t));

  /// [known] with what was heard since. A profile that is still being asked has no models.
  Map get lists => {
    ...known,
    for (final k in _loading)
      if (!_hasKnownModels(known[k])) k: const {'loading': true},
    ..._answers,
  };

  /// The owner chose [choice] for [t].
  void pick(Map t, Map<String, String> choice) {
    final k = targetChoiceKey(t);
    choices[k] = choice;
    _seeded.remove(k);
  }

  /// Chooses the last used or first offered model for each of [targets] without a choice, and asks
  /// those profiles for their lists.
  void want(Iterable<Map> targets) {
    for (final t in targets) {
      _ask(t);
      seed(t);
    }
  }

  void seed(Map t) {
    final k = targetChoiceKey(t);
    final model = choices[k]?['model'] ?? '';
    if (model.isNotEmpty && model.toLowerCase() != 'default') return;
    if (loading(t) && !ownsKnownModels(known, t)) return;
    final resolved = resolveExplicitModelAndEffort(
      t,
      knownModels: lists,
      lastChoices: lastChoices,
      choices: choices,
    );
    if (resolved.model.isEmpty) return;
    choices[k] = {
      'model': resolved.model,
      if (resolved.effort.isNotEmpty) 'effort': resolved.effort,
    };
    _seeded.add(k);
  }

  /// Completes once [t]'s own list is there, or cannot be had.
  Future<void> ready(Map t) => _ask(t);

  Future<void> _ask(Map t) {
    final read = this.read;
    final k = targetChoiceKey(t);
    if (read == null || t['hub_seat'] == true) return Future.value();
    return _asked[k] ??= () async {
      _loading.add(k);
      try {
        final got = await read('${t['provider']}', '${t['account'] ?? ''}');
        if (_hasKnownModels(got)) _answers[k] = got;
      } catch (_) {
        // An older Covey, or the agent did not answer: the known lists have to do.
      }
      _loading.remove(k);
      if (_seeded.remove(k) || !choices.containsKey(k)) {
        choices.remove(k);
        seed(t);
      }
      onChanged();
    }();
  }
}

/// Resolves a sign-in's known models from `/v1/chat`'s `known_models` map, falling back
/// to the provider default, another sign-in of the same agent, or another provider in
/// the same login family (e.g. `claude` ↔ `claude-acp`).
Map<String, dynamic> knownModelsForTarget(Map knownModels, Map t) {
  final exact = knownModels[targetChoiceKey(t)];
  if (_hasKnownModels(exact) || exact is Map && exact['loading'] == true) {
    return Map<String, dynamic>.from(exact as Map);
  }
  final provider = '${t['provider'] ?? ''}';
  final account = '${t['account'] ?? ''}';
  final base = knownModels[provider];
  if (_hasKnownModels(base)) {
    final m = Map<String, dynamic>.from(base as Map);
    if (account.isNotEmpty) m['model'] = '';
    return m;
  }
  for (final e in knownModels.entries) {
    if ('${e.key}'.split('/').first == provider && _hasKnownModels(e.value)) {
      return {...Map<String, dynamic>.from(e.value as Map), 'model': ''};
    }
  }
  final fam = _providerFamily(provider);
  for (final e in knownModels.entries) {
    if (_providerFamily('${e.key}'.split('/').first) == fam &&
        _hasKnownModels(e.value)) {
      return {...Map<String, dynamic>.from(e.value as Map), 'model': ''};
    }
  }
  return const {};
}

bool _isDefaultWord(String raw) {
  final t = raw.trim().toLowerCase();
  return t.isEmpty || t == 'default' || t == 'default permissions';
}

/// Explicit title and provider subtitle for a profile target without ever using "Default".
({String title, String providerLabel}) explicitProfileParts(Map t) {
  final id = '${t['provider'] ?? ''}';
  final providerName = agentDisplayName(id);
  final rawName = '${t['name'] ?? providerName}'.trim();
  final seatAcct = '${t['seat_account'] ?? ''}'.trim();
  final acct = '${t['account'] ?? ''}'.trim();
  final dot = rawName.indexOf(' · ');
  var title = dot < 0 ? rawName : rawName.substring(dot + 3).trim();
  var providerLabel = dot < 0 ? '' : rawName.substring(0, dot).trim();
  final defaultMatch = RegExp(
    r'^default(?:\s+(.*))?$',
    caseSensitive: false,
  ).firstMatch(title);
  if (_isDefaultWord(title) || defaultMatch != null) {
    final suffix = (defaultMatch?.group(1) ?? '').trim();
    String withSuffix(String base) => suffix.isEmpty ? base : '$base $suffix';
    if (!_isDefaultWord(seatAcct)) {
      title = withSuffix(seatAcct);
      if (providerLabel.isEmpty) providerLabel = providerName;
    } else if (!_isDefaultWord(acct) && !acct.startsWith('borrower-')) {
      title = withSuffix(acct);
      if (providerLabel.isEmpty) providerLabel = providerName;
    } else {
      title = withSuffix(providerName);
      providerLabel = '';
    }
  }
  return (title: title, providerLabel: providerLabel);
}

/// Explicit display label for a permission mode (never shows "Default" / "Default permissions").
String explicitModeLabel(Map m, {String fallback = 'Ask'}) {
  final name = '${m['name'] ?? ''}'.trim();
  if (!_isDefaultWord(name)) return name;
  final id = '${m['id'] ?? ''}'.trim();
  if (!_isDefaultWord(id)) return id;
  return fallback;
}

/// Resolves an explicit (non-default) model and effort for [t], preferring [choices],
/// then the sign-in's own [lastChoices], its own default in [knownModels], and what another
/// sign-in of the agent used last.
({String model, String effort}) resolveExplicitModelAndEffort(
  Map t, {
  required Map knownModels,
  Map lastChoices = const {},
  Map<String, Map<String, String>> choices = const {},
  bool defaultHigh = true,
}) {
  final key = targetChoiceKey(t);
  final provider = '${t['provider'] ?? ''}';
  final k = knownModelsForTarget(knownModels, t);
  final models = [
    for (final m in (k['models'] as List?) ?? const [])
      if (m is Map) m,
  ];
  final explicitModels = [
    for (final m in models)
      if (!_isDefaultWord('${m['id'] ?? ''}')) m,
  ];
  final cur = choices[key] ?? const {};
  final lastExact = lastChoices[key] is Map
      ? lastChoices[key] as Map
      : const {};
  final lastProv = lastChoices[provider] is Map
      ? lastChoices[provider] as Map
      : const {};

  // A model last used with another profile, or one this profile no longer offers, would fail
  // every turn. Claude Code also takes full model names that its list leaves out.
  final own = ownsKnownModels(knownModels, t);
  bool offered(String id, {bool typed = false}) =>
      !own ||
      typed && _providerFamily(provider) == 'claude' ||
      models.any((m) => '${m['id'] ?? ''}' == id);

  String pickModel() {
    final chosen = (cur['model'] ?? '').trim();
    if (!_isDefaultWord(chosen)) return chosen;
    final lastHere = '${lastExact['model'] ?? ''}'.trim();
    if (!_isDefaultWord(lastHere) && offered(lastHere, typed: true)) {
      return lastHere;
    }
    if (k['loading'] == true) return '';
    // The profile's own default comes before what another profile used last.
    for (final cand in [if (own) k['model'], lastProv['model'], k['model']]) {
      final v = '${cand ?? ''}'.trim();
      if (!_isDefaultWord(v) && offered(v)) return v;
    }
    if (explicitModels.isNotEmpty) {
      return '${explicitModels.first['id'] ?? ''}'.trim();
    }
    return '';
  }

  final model = pickModel();
  final meta = models.firstWhere(
    (m) => '${m['id'] ?? ''}' == model,
    orElse: () => const {},
  );
  final efforts = [
    for (final e in (meta['efforts'] as List?) ?? const [])
      if (!_isDefaultWord('$e')) '$e',
  ];

  String pickEffort() {
    for (final cand in [
      cur['effort'] ?? '',
      '${lastExact['effort'] ?? ''}',
      if (own) '${k['effort'] ?? ''}',
      '${lastProv['effort'] ?? ''}',
      '${k['effort'] ?? ''}',
    ]) {
      final v = cand.trim();
      if (!_isDefaultWord(v) && (efforts.isEmpty || efforts.contains(v))) {
        return v;
      }
    }
    if (defaultHigh && efforts.contains('high')) return 'high';
    if (efforts.isNotEmpty) return efforts.first;
    return '';
  }

  return (model: model, effort: pickEffort());
}

/// The picked effort for [t], else `'high'` when the model offers it (if [defaultHigh]),
/// else the model's first explicit effort.
String effectiveEffortForTarget(
  Map t, {
  required Map knownModels,
  required Map<String, Map<String, String>> choices,
  Map lastChoices = const {},
  bool defaultHigh = true,
}) => resolveExplicitModelAndEffort(
  t,
  knownModels: knownModels,
  lastChoices: lastChoices,
  choices: choices,
  defaultHigh: defaultHigh,
).effort;

/// Short human label for a target's chosen model & effort (e.g. `Sonnet · high`).
String targetModelChoiceLabel(
  Map t, {
  required Map knownModels,
  required Map<String, Map<String, String>> choices,
  Map lastChoices = const {},
  bool defaultHigh = true,
}) {
  final resolved = resolveExplicitModelAndEffort(
    t,
    knownModels: knownModels,
    lastChoices: lastChoices,
    choices: choices,
    defaultHigh: defaultHigh,
  );
  final model = resolved.model;
  final k = knownModelsForTarget(knownModels, t);
  final models = (k['models'] as List?) ?? const [];
  if (model.isEmpty && k['loading'] == true) return 'Loading models…';
  var name = model.isEmpty ? 'Choose model' : model;
  for (final m in models) {
    if (m is Map && m['id'] == model && !_isDefaultWord('${m['name'] ?? ''}')) {
      name = '${m['name']}';
    }
  }
  final effort = resolved.effort;
  return (model.isEmpty || effort.isEmpty) ? name : '$name · $effort';
}

/// Builds the API `Target` payload for [t], carrying its chosen `model` and `effort`.
Map<String, dynamic> targetWithModelPayload(
  Map t, {
  required Map knownModels,
  required Map<String, Map<String, String>> choices,
  Map lastChoices = const {},
  bool defaultHigh = true,
  bool includeContinue = false,
}) {
  final resolved = resolveExplicitModelAndEffort(
    t,
    knownModels: knownModels,
    lastChoices: lastChoices,
    choices: choices,
    defaultHigh: defaultHigh,
  );
  return {
    'provider': t['provider'],
    if ('${t['account'] ?? ''}'.isNotEmpty) 'account': t['account'],
    if (resolved.model.isNotEmpty) 'model': resolved.model,
    if (resolved.effort.isNotEmpty) 'effort': resolved.effort,
    if (includeContinue) 'continue': true,
  };
}

/// Opens the shared [ModelSheet] to pick a model and effort for [t].
Future<Map<String, String>?> showTargetModelPicker(
  BuildContext context, {
  required Map t,
  required Map knownModels,
  required Map<String, Map<String, String>> choices,
  Map lastChoices = const {},
  bool defaultHigh = true,
  bool requireModel = true,
}) {
  final k = knownModelsForTarget(knownModels, t);
  final resolved = resolveExplicitModelAndEffort(
    t,
    knownModels: knownModels,
    lastChoices: lastChoices,
    choices: choices,
    defaultHigh: defaultHigh,
  );
  final parts = explicitProfileParts(t);
  final titleLabel = parts.providerLabel.isEmpty
      ? parts.title
      : '${parts.providerLabel} · ${parts.title}';
  return showModalBottomSheet<Map<String, String>>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (_) => ModelSheet(
      title: 'Model · $titleLabel',
      models: [
        for (final m in (k['models'] as List?) ?? const [])
          if (m is Map) m,
      ],
      model: resolved.model,
      effort: resolved.effort,
      offerDefault: !requireModel,
      defaultModel: requireModel ? '' : '${k['model'] ?? ''}',
      requireModel: requireModel,
      offerCustom: true,
    ),
  );
}

/// Shared model & effort chip strip used across New chat and "Switch or manage sign-ins":
/// one [ActionChip] per sign-in in the line (plus optional fallback and trailing chips),
/// tapping a chip opens the shared [ModelSheet] for that sign-in.
class TargetModelChips extends StatelessWidget {
  const TargetModelChips({
    super.key,
    required this.order,
    this.fallback,
    required this.knownModels,
    required this.choices,
    required this.onPick,
    this.extraChips = const [],
    this.keyPrefix = 'new-chat-model-',
    this.defaultHigh = true,
    this.requireModel = false,
    this.padding = const EdgeInsets.only(top: 8),
  });

  final List<Map<String, dynamic>> order;
  final Map<String, dynamic>? fallback;
  final Map knownModels;
  final Map<String, Map<String, String>> choices;
  final ValueChanged<Map<String, dynamic>> onPick;
  final List<Widget> extraChips;
  final String keyPrefix;
  final bool defaultHigh;
  final bool requireModel;
  final EdgeInsetsGeometry padding;

  @override
  Widget build(BuildContext context) {
    final line = [...order, ?fallback];
    if (line.isEmpty && extraChips.isEmpty) return const SizedBox.shrink();
    return Padding(
      padding: padding,
      child: Wrap(
        spacing: 6,
        runSpacing: 6,
        children: [
          for (final (i, t) in line.indexed)
            ActionChip(
              key: ValueKey(
                '$keyPrefix${targetChoiceKey(t).replaceAll('/', '-')}',
              ),
              visualDensity: VisualDensity.compact,
              avatar: ProviderMark(providerId: '${t['provider']}', size: 16),
              tooltip: 'Model and effort for ${t['name'] ?? t['provider']}',
              label: Text(
                [
                  if (line.length > 1)
                    fallback != null && sameTarget(t, fallback!)
                        ? 'fallback'
                        : '${i + 1}',
                  if (requireModel &&
                      knownModelsForTarget(knownModels, t)['loading'] != true &&
                      (choices[targetChoiceKey(t)]?['model'] ?? '').isEmpty)
                    'Choose model'
                  else
                    targetModelChoiceLabel(
                      t,
                      knownModels: knownModels,
                      choices: choices,
                      defaultHigh: defaultHigh,
                    ),
                ].join(' · '),
              ),
              onPressed: () => onPick(t),
            ),
          ...extraChips,
        ],
      ),
    );
  }
}

class AgentTiles extends StatefulWidget {
  const AgentTiles({
    super.key,
    required this.targets,
    required this.order,
    required this.fallback,
    required this.onChanged,
    this.quotas = const [],
    this.quotasLoading = false,
    this.active = const [],
    this.unavailable = const [],
    this.onSignIn,
    this.profileGroups = kDefaultProfileGroups,
    this.onAddGroup,
    this.onMoveGroup,
  });

  /// Signs a signed-out sign-in in again (its readout failed with an expired sign-in).
  final void Function(Map<String, dynamic> quota)? onSignIn;

  /// Every sign-in on the device.
  final List<AgentTarget> targets;

  /// The picked sign-ins, first in line first.
  final List<AgentTarget> order;
  final AgentTarget? fallback;
  final void Function(List<AgentTarget> order, AgentTarget? fallback) onChanged;

  /// Usage limits per sign-in ({provider, account, limits}).
  final List<Map<String, dynamic>> quotas;

  /// True while the host's usage limits are still loading (avoids showing "No usage limits reported").
  final bool quotasLoading;

  /// Sign-ins active in terminals.
  final List<AgentTarget> active;

  /// Names of agents that are not installed.
  final List<String> unavailable;

  /// Named profile workspaces (Paid Profiles, Free Profiles, Borrowed Profiles, custom).
  final List<String> profileGroups;

  /// Creates a new profile workspace and returns its name.
  final Future<String?> Function()? onAddGroup;

  /// Moves a profile target into [group].
  final Future<void> Function(AgentTarget target, String group)? onMoveGroup;

  @override
  State<AgentTiles> createState() => _AgentTilesState();
}

class _AgentTilesState extends State<AgentTiles> {
  String? _selectedGroup;

  void _tap(AgentTarget t) {
    if (isTargetLentOut(t, findProfileQuota(widget.quotas, t))) return;
    final o = [...widget.order];
    var f = widget.fallback;
    if (f != null && sameTarget(f, t)) {
      f = null;
    } else if (o.any((x) => sameTarget(x, t))) {
      o.removeWhere((x) => sameTarget(x, t));
    } else {
      o.add(t);
    }
    widget.onChanged(o, f);
  }

  void _apply(AgentTarget t, String action) {
    if (action != 'remove' &&
        isTargetLentOut(t, findProfileQuota(widget.quotas, t))) {
      return;
    }
    final o = [...widget.order]..removeWhere((x) => sameTarget(x, t));
    var f = widget.fallback;
    if (f != null && sameTarget(f, t)) f = null;
    switch (action) {
      case 'first':
        o.insert(0, t);
      case 'fallback':
        f = t;
      case 'remove':
        break;
    }
    widget.onChanged(o, f);
  }

  Future<void> _moveGroup(
    BuildContext context,
    AgentTarget t,
    List<String> groups,
  ) async {
    final onMove = widget.onMoveGroup;
    if (onMove == null) return;
    final q = findProfileQuota(widget.quotas, t);
    final current = resolveProfileGroup(t, quota: q, groups: groups);
    final chosen = await showMoveProfileGroupSheet(
      context,
      profileName: '${t['name'] ?? t['provider']}',
      currentGroup: current,
      groups: groups,
      onAddGroup: widget.onAddGroup,
    );
    if (chosen == null) return;
    await onMove(t, chosen);
  }

  Future<void> _menu(
    BuildContext context,
    AgentTarget t,
    Offset at,
    List<String> groups,
  ) async {
    final picked = widget.order.any((x) => sameTarget(x, t));
    final isFallback =
        widget.fallback != null && sameTarget(widget.fallback!, t);
    final overlay = Overlay.of(context).context.findRenderObject() as RenderBox;
    final v = await showMenu<String>(
      context: context,
      position: RelativeRect.fromRect(
        at & const Size(1, 1),
        Offset.zero & overlay.size,
      ),
      items: [
        if (widget.order.isEmpty || !sameTarget(widget.order.first, t))
          const PopupMenuItem(
            key: ValueKey('agent-menu-first'),
            value: 'first',
            child: ListTile(
              dense: true,
              leading: Icon(Icons.vertical_align_top),
              title: Text('First in line'),
            ),
          ),
        if (!isFallback)
          const PopupMenuItem(
            key: ValueKey('agent-menu-fallback'),
            value: 'fallback',
            child: ListTile(
              dense: true,
              leading: Icon(Icons.all_inclusive),
              title: Text('Fallback (when all limits are out)'),
            ),
          ),
        if (picked || isFallback)
          const PopupMenuItem(
            key: ValueKey('agent-menu-remove'),
            value: 'remove',
            child: ListTile(
              dense: true,
              leading: Icon(Icons.close),
              title: Text('Remove'),
            ),
          ),
        if (widget.onMoveGroup != null)
          const PopupMenuItem(
            key: ValueKey('agent-menu-group'),
            value: 'group',
            child: ListTile(
              dense: true,
              leading: Icon(Icons.workspaces_outlined),
              title: Text('Move to group…'),
            ),
          ),
      ],
    );
    if (v == null || !context.mounted) return;
    if (v == 'group') {
      await _moveGroup(context, t, groups);
      return;
    }
    _apply(t, v);
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final now = DateTime.now();
    final groups = normalizeProfileGroups(widget.profileGroups, [
      ...widget.targets,
      ...widget.quotas,
    ]);
    final grouped = groupProfiles<AgentTarget>(
      items: usableFirst(
        widget.targets,
        (t) => findProfileQuota(widget.quotas, t),
      ),
      groupOf: (t) => resolveProfileGroup(
        t,
        quota: findProfileQuota(widget.quotas, t),
        groups: groups,
      ),
      groups: groups,
      selectedGroup: _selectedGroup,
    );
    final showHeaders =
        _selectedGroup == null &&
        (grouped.length > 1 ||
            (grouped.length == 1 && widget.onMoveGroup != null));
    return LayoutBuilder(
      builder: (context, c) {
        final columns = c.maxWidth >= 620 ? 2 : 1;
        const gap = 8.0;
        final width = (c.maxWidth - gap * (columns - 1)) / columns;
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (widget.targets.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(bottom: 6),
                child: Row(
                  children: [
                    Expanded(
                      child: ProfileGroupStrip(
                        groups: groups,
                        selected: _selectedGroup,
                        onSelect: (g) => setState(() => _selectedGroup = g),
                        onAddGroup: widget.onAddGroup == null
                            ? null
                            : () async {
                                final added = await widget.onAddGroup!();
                                if (added != null && mounted) {
                                  setState(() => _selectedGroup = added);
                                }
                              },
                        horizontalPadding: 0,
                        keyPrefix: 'new-chat-profile',
                      ),
                    ),
                    if (hasOtherModelLimits(widget.quotas))
                      const OtherModelLimitsToggle(),
                  ],
                ),
              ),
            if (grouped.isEmpty && _selectedGroup != null)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 10),
                child: Text(
                  'No profiles in $_selectedGroup.',
                  style: TextStyle(fontSize: 12, color: p.tertiary),
                ),
              ),
            for (final bucket in grouped) ...[
              if (showHeaders)
                ProfileGroupSectionHeader(
                  group: bucket.group,
                  count: bucket.items.length,
                  padding: const EdgeInsets.fromLTRB(2, 6, 2, 4),
                ),
              Wrap(
                spacing: gap,
                runSpacing: gap,
                children: [
                  for (final t in bucket.items)
                    SizedBox(
                      width: width,
                      // The tile's own context places its menu next to it.
                      child: Builder(
                        builder: (tc) => _tile(tc, p, t, groups, now),
                      ),
                    ),
                ],
              ),
            ],
            if (widget.unavailable.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Text(
                  'Not installed: ${widget.unavailable.join(', ')}',
                  style: TextStyle(fontSize: 11, color: p.tertiary),
                ),
              ),
            // With nothing installed there is nothing to tap yet.
            if (widget.targets.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Text(
                  _summary(),
                  key: const ValueKey('agent-order'),
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
              ),
          ],
        );
      },
    );
  }

  String _summary() {
    String name(AgentTarget t) {
      final parts = explicitProfileParts(t);
      return parts.providerLabel.isEmpty
          ? parts.title
          : '${parts.providerLabel} · ${parts.title}';
    }

    if (widget.order.isEmpty && widget.fallback == null) {
      return 'Tap the agents to use, in order. Long press, right click or ⋮ for first in line or fallback.';
    }
    if (widget.order.length == 1 && widget.fallback == null) {
      return '${name(widget.order.first)}. Tap more agents to take over at its limits.';
    }
    return [
      if (widget.order.isNotEmpty)
        'In line: ${[for (final (i, t) in widget.order.indexed) '${i + 1}. ${name(t)}'].join(' → ')}',
      if (widget.fallback != null) 'fallback: ${name(widget.fallback!)}',
    ].join(' · ');
  }

  Widget _tile(
    BuildContext context,
    AgentsPalette p,
    AgentTarget t,
    List<String> groups,
    DateTime now,
  ) {
    final id = '${t['provider']}';
    final acct = '${t['account']}';
    final position = widget.order.indexWhere((x) => sameTarget(x, t));
    final isFallback =
        widget.fallback != null && sameTarget(widget.fallback!, t);
    final selected = position >= 0 || isFallback;
    final isActive =
        t['active'] == true || widget.active.any((a) => sameTarget(a, t));
    final quota = findProfileQuota(widget.quotas, t);
    final dark = Theme.of(context).brightness == Brightness.dark;
    final accent = providerColor(id, dark: dark);
    final key = acct.isEmpty
        ? 'new-chat-agent-$id'
        : 'new-chat-agent-$id-$acct';
    final parts = explicitProfileParts(t);
    final title = parts.title;
    final baseSubtitle = parts.providerLabel;
    final lentOut = isTargetLentOut(t, quota);
    final lentTo = targetLentTo(t, quota);
    final ownerName = '${t['owner_name'] ?? ''}'.trim();
    final subtitle = lentOut
        ? [
            if (baseSubtitle.isNotEmpty) baseSubtitle,
            lentTo.isNotEmpty ? 'On $lentTo' : 'On another device',
          ].join(' · ')
        : ownerName.isNotEmpty
        ? [
            if (baseSubtitle.isNotEmpty) baseSubtitle,
            'On $ownerName',
          ].join(' · ')
        : baseSubtitle;
    return ProfileLimitTile(
      card: true,
      selected: !lentOut && selected,
      disabled: lentOut || quotaUsedUp(quota, now: now),
      inkWellKey: ValueKey(key),
      provider: id,
      account: acct,
      title: title,
      subtitle: subtitle,
      subtitleColor: lentOut ? p.warning : null,
      plan: '${quota?['plan'] ?? t['plan'] ?? ''}',
      active: !lentOut && isActive,
      borrowedFrom: '${t['borrowed_from'] ?? quota?['borrowed_from'] ?? ''}',
      lentTo: lentTo,
      holdState: '${t['hold_state'] ?? quota?['hold_state'] ?? ''}',
      quota: quota,
      now: now,
      emptyText: quota == null && widget.quotasLoading
          ? 'Loading limits…'
          : 'No usage limits reported',
      onSignIn: lentOut ? null : widget.onSignIn,
      signinButtonKey: ValueKey('tile-signin-$id-$acct'),
      tooltipMessage: lentOut
          ? (lentTo.isNotEmpty
                ? 'Currently on $lentTo'
                : 'Currently on another device')
          : profileQuotaTooltip(t, quota, now),
      onTap: lentOut ? null : () => _tap(t),
      onLongPress: lentOut
          ? null
          : () {
              final box = context.findRenderObject() as RenderBox?;
              final at = box == null
                  ? Offset.zero
                  : box.localToGlobal(box.size.center(Offset.zero));
              unawaited(_menu(context, t, at, groups));
            },
      onSecondaryTapUp: lentOut
          ? null
          : (d) => unawaited(_menu(context, t, d.globalPosition, groups)),
      trailing: lentOut
          ? null
          : Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (selected)
                  Container(
                    key: ValueKey('$key-badge'),
                    padding: const EdgeInsets.symmetric(
                      horizontal: 6,
                      vertical: 1,
                    ),
                    decoration: BoxDecoration(
                      color: accent,
                      borderRadius: BorderRadius.circular(99),
                    ),
                    child: Text(
                      isFallback ? 'fallback' : '${position + 1}',
                      style: TextStyle(
                        fontSize: 10,
                        fontWeight: FontWeight.w700,
                        color: dark ? Colors.black : Colors.white,
                      ),
                    ),
                  ),
                SizedBox.square(
                  dimension: 28,
                  child: IconButton(
                    key: ValueKey('$key-menu'),
                    padding: EdgeInsets.zero,
                    iconSize: 16,
                    tooltip: 'First in line, fallback…',
                    icon: Icon(Icons.more_vert, color: p.muted),
                    onPressed: () {
                      final box = context.findRenderObject() as RenderBox?;
                      final at = box == null
                          ? Offset.zero
                          : box.localToGlobal(box.size.topRight(Offset.zero));
                      unawaited(_menu(context, t, at, groups));
                    },
                  ),
                ),
              ],
            ),
    );
  }
}
