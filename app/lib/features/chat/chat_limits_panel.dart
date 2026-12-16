/// Shared profile-limits and profile-workspace widgets used across the laptop sidebar, phone Agents tab, New chat, Switch/manage sign-ins, and Accounts: every profile's limit windows (5-hour, weekly, monthly, per model) with remaining % and reset countdown, grouped into profile workspaces (Paid Profiles, Free Profiles, Borrowed Profiles, and custom groups).
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart' show CoreBridge;
import '../../core/ui_helpers.dart' show showCoveyPrompt;
import '../device_kind.dart' show serverAgentIcon, serverAgentLabel;
import 'accounts_screen.dart' show SigninNeeded, showSigninDialog;
import 'agents_style.dart';
import 'chat_client.dart' show ChatClient, ChatHost;
import 'chat_controls.dart' show chatLeftColor;
import 'provider_mark.dart';

/// Default profile workspaces mirroring the Go backend's DefaultProfileGroups.
const kDefaultProfileGroups = [
  'Paid Profiles',
  'Free Profiles',
  'Borrowed Profiles',
];

/// Canonical key for a profile/sign-in map (`provider/account`).
String profileTargetKey(Map p) =>
    '${p['provider'] ?? ''}/${p['account'] ?? ''}';

/// A short window name for a compact cell: 5h, Week, Month, 5h Gemini, Week other.
String limitShortName(String window) {
  final parts = window.split('·');
  final base = parts.first.trim().toLowerCase();
  final name = base.startsWith('5h') || base.startsWith('5-hour')
      ? '5h'
      : base.startsWith('week') || base == '7d'
      ? 'Week'
      : base.startsWith('month')
      ? 'Month'
      : base.startsWith('day')
      ? 'Day'
      : parts.first.trim();
  if (parts.length < 2) return name;
  final model = parts.last.trim().split(' ').first;
  return '$name $model';
}

/// Whether limit windows that count only for Antigravity's "other models" (Claude, GPT…
/// through Antigravity) show in limits lists. Off by default; the eye button on any limits
/// view (Agents, Limits, New chat) turns them on everywhere, and this device remembers it.
final otherModelLimitsShown = ValueNotifier<bool>(false);
CoreBridge? _otherModelLimitsStore;

/// Reads the saved choice once at start and keeps [core] to save the next one.
Future<void> bindOtherModelLimits(CoreBridge core) async {
  _otherModelLimitsStore = core;
  try {
    final v = (await core.appSettings())['show_other_model_limits'];
    if (v is bool) otherModelLimitsShown.value = v;
  } catch (_) {}
}

void toggleOtherModelLimits() {
  final next = !otherModelLimitsShown.value;
  otherModelLimitsShown.value = next;
  final core = _otherModelLimitsStore;
  if (core != null) {
    unawaited(
      core
          .appSettings(update: {'show_other_model_limits': next})
          .then((_) {}, onError: (_) {}),
    );
  }
}

/// A window that counts only for Antigravity's other models ("5h · other models").
bool isOtherModelsWindow(Object? window) =>
    '$window'.toLowerCase().contains('other models');

/// Whether any readout has an "other models" window (the eye button shows only then).
bool hasOtherModelLimits(Iterable<Map?> quotas) => quotas.any(
  (q) => ((q?['limits'] as List?) ?? const []).any(
    (l) => l is Map && isOtherModelsWindow(l['window']),
  ),
);

/// Whether an account has no quota left right now: one of its own windows (5h, week, month;
/// not Antigravity's other-model windows) is used up and has not reset yet. Such accounts
/// sort last and show dimmed, and Covey does not warm them up.
bool quotaUsedUp(Map? quota, {DateTime? now}) {
  final at = (now ?? DateTime.now()).millisecondsSinceEpoch ~/ 1000;
  for (final l in (quota?['limits'] as List?) ?? const []) {
    if (l is! Map || isOtherModelsWindow(l['window'])) continue;
    if (((l['used_percent'] as num?)?.toDouble() ?? 0) < 99.5) continue;
    final reset = (l['resets_at'] as num?)?.toInt() ?? 0;
    if (reset <= 0 || reset > at) return true;
  }
  return false;
}

/// [items] with the accounts that have no quota left ([quotaUsedUp]) moved last, the rest
/// in their order.
List<T> usableFirst<T>(Iterable<T> items, Map? Function(T) quotaOf) {
  final now = DateTime.now();
  final out = <T>[], spent = <T>[];
  for (final t in items) {
    (quotaUsedUp(quotaOf(t), now: now) ? spent : out).add(t);
  }
  return out..addAll(spent);
}

/// The eye button that shows or hides "other models" windows in every limits list.
class OtherModelLimitsToggle extends StatelessWidget {
  const OtherModelLimitsToggle({super.key, this.size = 18});

  final double size;

  @override
  Widget build(BuildContext context) => ValueListenableBuilder<bool>(
    valueListenable: otherModelLimitsShown,
    builder: (context, shown, _) => IconButton(
      key: const ValueKey('other-model-limits'),
      visualDensity: VisualDensity.compact,
      iconSize: size,
      tooltip: shown
          ? 'Hide limits of other models'
          : 'Show limits of other models (Claude, GPT… in Antigravity)',
      icon: Icon(
        shown ? Icons.visibility_outlined : Icons.visibility_off_outlined,
      ),
      onPressed: toggleOtherModelLimits,
    ),
  );
}

/// Sort order: the 5-hour window first, then daily, weekly and monthly, each by model.
int _windowRank(String window) {
  final base = window.split('·').first.trim().toLowerCase();
  if (base.startsWith('5h') || base.startsWith('5-hour')) return 0;
  if (base.startsWith('day')) return 1;
  if (base.startsWith('week') || base == '7d') return 2;
  if (base.startsWith('month')) return 3;
  return 4;
}

/// "↻ 2h 05m", "↻ 3d 4h" or empty when the window has not started.
String limitResetShort(Map l, DateTime now) {
  final at = (l['resets_at'] as num?)?.toInt() ?? 0;
  if (at <= 0) return '';
  return agentsResetLabel(
    DateTime.fromMillisecondsSinceEpoch(at * 1000),
    now,
  ).replaceFirst('resets in ', '↻ ').replaceFirst('resets now', '↻ now');
}

/// Extracts and sorts a quota readout's limit windows in 5h → Day → Week → Month order,
/// leaving out "other models" windows unless the owner shows them.
List<Map> sortedProfileLimits(Map? quota, {bool? showOther}) {
  final other = showOther ?? otherModelLimitsShown.value;
  final limits = [
    for (final l in (quota?['limits'] as List?) ?? const [])
      if (l is Map && (other || !isOtherModelsWindow(l['window']))) l,
  ];
  limits.sort((a, b) {
    final r = _windowRank('${a['window']}')
        .compareTo(_windowRank('${b['window']}'));
    return r != 0 ? r : '${a['window']}'.compareTo('${b['window']}');
  });
  return limits;
}

/// Finds the quota entry matching [target] (`provider` + `account`).
Map<String, dynamic>? findProfileQuota(
  List<Map<String, dynamic>> quotas,
  Map target,
) {
  final provider = '${target['provider'] ?? ''}';
  final account = '${target['account'] ?? ''}';
  for (final q in quotas) {
    if ('${q['provider'] ?? ''}' == provider &&
        '${q['account'] ?? ''}' == account) {
      return q;
    }
  }
  return null;
}

/// Merges configured profile workspaces with defaults and any custom groups found on profiles.
List<String> normalizeProfileGroups(
  List<String> configured, [
  Iterable<Map> profiles = const [],
]) {
  final seen = <String>{};
  final out = <String>[];
  void add(String raw) {
    final g = raw.trim();
    if (g.isEmpty) return;
    if (seen.add(g.toLowerCase())) out.add(g);
  }

  final base = configured.isNotEmpty ? configured : kDefaultProfileGroups;
  for (final g in base) {
    add(g);
  }
  for (final p in profiles) {
    add('${p['group'] ?? ''}');
  }
  return out;
}

/// Resolves which profile workspace a profile belongs to: explicit group first, else inferred
/// from borrowed status, subscription plan, or provider.
String resolveProfileGroup(
  Map profile, {
  Map? quota,
  List<String> groups = kDefaultProfileGroups,
}) {
  final list = groups.isEmpty ? kDefaultProfileGroups : groups;
  String canonical(String want) {
    for (final g in list) {
      if (g.toLowerCase() == want.toLowerCase()) return g;
    }
    return want;
  }

  final explicit = '${profile['group'] ?? ''}'.trim();
  if (explicit.isNotEmpty) return canonical(explicit);
  final quotaGroup = '${quota?['group'] ?? ''}'.trim();
  if (quotaGroup.isNotEmpty) return canonical(quotaGroup);

  final borrowedFrom =
      '${profile['borrowed_from'] ?? quota?['borrowed_from'] ?? ''}'.trim();
  final holdState = '${profile['hold_state'] ?? quota?['hold_state'] ?? ''}'
      .trim();
  if (borrowedFrom.isNotEmpty ||
      const {'borrowed', 'pending', 'returning'}.contains(holdState)) {
    return canonical('Borrowed Profiles');
  }

  final plan = '${profile['plan'] ?? quota?['plan'] ?? ''}'
      .trim()
      .toLowerCase();
  if (plan == 'free') return canonical('Free Profiles');
  if (plan.isNotEmpty) return canonical('Paid Profiles');

  final provider = '${profile['provider'] ?? quota?['provider'] ?? ''}'
      .trim()
      .toLowerCase();
  if (provider == 'claude' || provider == 'claude-acp') {
    return canonical('Paid Profiles');
  }
  return canonical('Free Profiles');
}

/// Groups items by their resolved profile workspace, optionally filtered to [selectedGroup].
List<({String group, List<T> items})> groupProfiles<T>({
  required List<T> items,
  required String Function(T) groupOf,
  required List<String> groups,
  String? selectedGroup,
}) {
  final order = normalizeProfileGroups(groups);
  final buckets = <String, List<T>>{};
  final names = <String, String>{};
  for (final g in order) {
    names[g.toLowerCase()] = g;
  }
  for (final item in items) {
    final g = groupOf(item).trim();
    final key = (g.isEmpty ? 'Free Profiles' : g).toLowerCase();
    final label = names.putIfAbsent(key, () => g.isEmpty ? 'Free Profiles' : g);
    buckets.putIfAbsent(label, () => []).add(item);
  }
  if (selectedGroup != null && selectedGroup.trim().isNotEmpty) {
    final want = selectedGroup.trim().toLowerCase();
    for (final e in buckets.entries) {
      if (e.key.toLowerCase() == want) {
        return [(group: e.key, items: e.value)];
      }
    }
    return const [];
  }
  final out = <({String group, List<T> items})>[];
  for (final g in order) {
    final list = buckets.remove(g);
    if (list != null && list.isNotEmpty) {
      out.add((group: g, items: list));
    }
  }
  for (final e in buckets.entries) {
    if (e.value.isNotEmpty) {
      out.add((group: e.key, items: e.value));
    }
  }
  return out;
}

/// Human-readable multi-line tooltip summarizing a profile's limits, reset times and status.
String profileQuotaTooltip(Map profile, Map? quota, DateTime now) {
  final limits = sortedProfileLimits(quota);
  final plan = '${quota?['plan'] ?? profile['plan'] ?? ''}'.trim();
  final name =
      '${profile['name'] ?? quota?['name'] ?? profile['provider'] ?? ''}';
  final text = '${quota?['text'] ?? ''}'.trim();
  final error = '${quota?['error'] ?? ''}'.trim();
  final active = profile['active'] == true || quota?['active'] == true;
  final borrowed =
      '${profile['borrowed_from'] ?? quota?['borrowed_from'] ?? ''}'.trim();
  return [
    '$name${plan.isEmpty ? '' : ' ($plan)'}',
    if (borrowed.isNotEmpty) 'Borrowed from $borrowed',
    for (final l in limits) _limitTooltipLine(l, now),
    if (limits.isEmpty && text.isNotEmpty) text,
    if (error.isNotEmpty) error,
    if (active) '● the active sign-in: the one terminal agents use now',
    if (limits.isNotEmpty)
      'Bars show what is left: green, yellow under 30%, red under 10%',
  ].join('\n');
}

String _limitTooltipLine(Map l, DateTime now) {
  final used = ((l['used_percent'] as num?)?.toDouble() ?? 0).clamp(0, 100);
  final resets = (l['resets_at'] as num?)?.toInt() ?? 0;
  return '${l['window']}: ${(100 - used).round()}% left'
      '${resets > 0 ? ', ${agentsResetLabel(DateTime.fromMillisecondsSinceEpoch(resets * 1000), now)}' : ''}';
}

/// Shared horizontal or wrapped workspace/group filter chip bar used for both chat
/// workspaces (`Personal`, `Teresol`, …) and profile workspaces (`Paid Profiles`, …).
class WorkspaceChipStrip extends StatelessWidget {
  const WorkspaceChipStrip({
    super.key,
    required this.items,
    required this.selected,
    required this.onSelect,
    this.onAdd,
    this.horizontalPadding = 12,
    this.stripKey,
    this.allKey,
    this.addKey,
    this.itemKeyPrefix = 'group-',
    this.height = 36,
    this.wrap = false,
    this.labelOf,
  });

  final List<String> items;
  final String? selected;
  final ValueChanged<String?> onSelect;
  final VoidCallback? onAdd;
  final double horizontalPadding;
  final Key? stripKey;
  final Key? allKey;
  final Key? addKey;
  final String itemKeyPrefix;
  final double height;

  /// Wraps chips onto multiple lines instead of using a horizontal scrollable strip.
  final bool wrap;

  /// The chip text for an item (the item itself when null).
  final String Function(String item)? labelOf;

  @override
  Widget build(BuildContext context) {
    final chips = <Widget>[
      ChoiceChip(
        key: allKey,
        label: const Text('All'),
        selected: selected == null,
        visualDensity: const VisualDensity(horizontal: -3, vertical: -4),
        materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
        showCheckmark: false,
        onSelected: (_) => onSelect(null),
      ),
      for (final g in items)
        ChoiceChip(
          key: ValueKey('$itemKeyPrefix$g'),
          label: Text(labelOf?.call(g) ?? g),
          selected: selected?.toLowerCase() == g.toLowerCase(),
          visualDensity: const VisualDensity(horizontal: -3, vertical: -4),
          materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
          showCheckmark: false,
          onSelected: (_) =>
              onSelect(selected?.toLowerCase() == g.toLowerCase() ? null : g),
        ),
      if (onAdd != null)
        ActionChip(
          key: addKey,
          avatar: const Icon(Icons.add, size: 14),
          label: const Text('Add'),
          visualDensity: const VisualDensity(horizontal: -3, vertical: -4),
          materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
          onPressed: onAdd,
        ),
    ];
    if (wrap) {
      return Padding(
        key: stripKey,
        padding: EdgeInsets.symmetric(
          horizontal: horizontalPadding,
          vertical: 4,
        ),
        child: Wrap(spacing: 6, runSpacing: 6, children: chips),
      );
    }
    return SizedBox(
      height: height,
      child: SingleChildScrollView(
        key: stripKey,
        scrollDirection: Axis.horizontal,
        padding: EdgeInsets.symmetric(
          horizontal: horizontalPadding,
          vertical: 2,
        ),
        child: Row(
          children: [
            for (final (i, c) in chips.indexed)
              Padding(
                padding: EdgeInsets.only(right: i == chips.length - 1 ? 0 : 6),
                child: c,
              ),
          ],
        ),
      ),
    );
  }
}

/// Horizontal workspace filter chips for profiles (All, Paid Profiles, Free Profiles,
/// Borrowed Profiles, custom groups, and optional + Add), backed by [WorkspaceChipStrip].
class ProfileGroupStrip extends StatelessWidget {
  const ProfileGroupStrip({
    super.key,
    required this.groups,
    required this.selected,
    required this.onSelect,
    this.onAddGroup,
    this.horizontalPadding = 12,
    this.keyPrefix = 'profile',
    this.wrap = false,
  });

  final List<String> groups;
  final String? selected;
  final ValueChanged<String?> onSelect;
  final VoidCallback? onAddGroup;
  final double horizontalPadding;
  final String keyPrefix;

  /// Wraps chips onto multiple lines instead of using a horizontal scrollable strip.
  final bool wrap;

  @override
  Widget build(BuildContext context) => WorkspaceChipStrip(
    items: normalizeProfileGroups(groups),
    selected: selected,
    onSelect: onSelect,
    onAdd: onAddGroup,
    horizontalPadding: horizontalPadding,
    stripKey: ValueKey('$keyPrefix-groups'),
    allKey: ValueKey('$keyPrefix-group-all'),
    addKey: ValueKey('$keyPrefix-group-add'),
    itemKeyPrefix: '$keyPrefix-group-',
    wrap: wrap,
  );
}

/// Shared device/host selector chip bar used across the Agents tab, New chat, History,
/// and Agent Hub.
class HostChipStrip extends StatelessWidget {
  const HostChipStrip({
    super.key,
    required this.hosts,
    required this.selectedHostId,
    required this.onSelect,
    this.errors = const {},
    this.tooltipFor,
    this.keyPrefix,
    this.wrap = false,
    this.horizontalPadding = 12,
    this.height = 44,
  });

  final List<ChatHost> hosts;
  final String? selectedHostId;
  final ValueChanged<ChatHost> onSelect;
  final Map<String?, String> errors;
  final String? Function(ChatHost host, String? error)? tooltipFor;
  final String? keyPrefix;
  final bool wrap;
  final double horizontalPadding;
  final double height;

  @override
  Widget build(BuildContext context) {
    if (hosts.length <= 1) return const SizedBox.shrink();
    final p = AgentsPalette.of(context);
    final chips = [
      for (final h in hosts)
        ChoiceChip(
          key: keyPrefix == null
              ? null
              : ValueKey('$keyPrefix-${h.id ?? 'local'}'),
          tooltip:
              tooltipFor?.call(h, errors[h.id]) ??
              (h.serverAgent ? serverAgentLabel : null),
          label: Text(h.name),
          avatar: errors.containsKey(h.id)
              ? Icon(Icons.cloud_off, size: 14, color: p.warning)
              : h.serverAgent
              ? Icon(serverAgentIcon, size: 14, semanticLabel: serverAgentLabel)
              : null,
          selected: h.id == selectedHostId,
          onSelected: (_) => onSelect(h),
        ),
    ];
    if (wrap) {
      return Wrap(spacing: 6, runSpacing: 6, children: chips);
    }
    return SizedBox(
      height: height,
      child: ListView(
        scrollDirection: Axis.horizontal,
        padding: EdgeInsets.symmetric(
          horizontal: horizontalPadding,
          vertical: 4,
        ),
        children: [
          for (final (i, c) in chips.indexed)
            Padding(
              padding: EdgeInsets.only(right: i == chips.length - 1 ? 0 : 6),
              child: c,
            ),
        ],
      ),
    );
  }
}

/// Shared full-width progress bar for limit windows and context usage, used in
/// `AccountsScreen` and `UsageSheet`.
class LimitDetailBar extends StatelessWidget {
  const LimitDetailBar({
    super.key,
    required this.title,
    required this.usedPercent,
    this.detail = '',
    this.trailingDetail = '',
    this.showUsed = false,
    this.padding = const EdgeInsets.fromLTRB(20, 8, 20, 8),
    this.titleStyle,
  });

  final String title;
  final double usedPercent;

  /// Optional secondary line below the bar (used by UsageSheet).
  final String detail;

  /// Optional inline detail appended to the right-side percentage (used by AccountsScreen).
  final String trailingDetail;
  final bool showUsed;
  final EdgeInsetsGeometry padding;
  final TextStyle? titleStyle;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final clamped = usedPercent.clamp(0.0, 100.0).toDouble();
    final left = (100 - clamped).clamp(0.0, 100.0).toDouble();
    final color = chatLeftColor(p, left);
    final pctLabel = showUsed
        ? '${clamped.round()}% used'
        : '${left.round()}% left';
    final rightText = trailingDetail.isEmpty
        ? pctLabel
        : '$pctLabel · $trailingDetail';
    return Padding(
      padding: padding,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          // The window name stays whole; a long "left · resets" detail wraps on narrow
          // screens instead of running past the edge.
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                title,
                style:
                    titleStyle ?? const TextStyle(fontWeight: FontWeight.w600),
              ),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  rightText,
                  textAlign: TextAlign.end,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: trailingDetail.isEmpty
                      ? TextStyle(color: color, fontWeight: FontWeight.w600)
                      : TextStyle(fontSize: 11, color: p.muted),
                ),
              ),
            ],
          ),
          const SizedBox(height: 5),
          ClipRRect(
            borderRadius: BorderRadius.circular(4),
            child: LinearProgressIndicator(
              value: ((showUsed ? clamped : left) / 100).clamp(0.0, 1.0),
              minHeight: 6,
              color: color,
              backgroundColor: p.subtle,
            ),
          ),
          if (detail.isNotEmpty) ...[
            const SizedBox(height: 4),
            Text(detail, style: TextStyle(fontSize: 12, color: p.muted)),
          ],
        ],
      ),
    );
  }
}

/// Shared business-logic helpers for profile group creation, account reassignment, and
/// expired sign-in re-authentication across Agents tab, New chat, Sign-ins, and Accounts.
class ChatProfileActions {
  const ChatProfileActions._();

  static Future<({String name, List<String> groups})?> addGroup(
    BuildContext context, {
    required ChatClient client,
    required String? host,
    required List<String> currentGroups,
  }) async {
    final name = await showAddProfileGroupDialog(context);
    if (name == null || name.isEmpty) return null;
    final next = normalizeProfileGroups(currentGroups);
    if (!next.any((g) => g.toLowerCase() == name.toLowerCase())) {
      next.add(name);
      try {
        final saved = await client.saveProfileGroups(host, next);
        return (name: name, groups: saved);
      } catch (_) {
        return (name: name, groups: next);
      }
    }
    return (name: name, groups: next);
  }

  static Future<({String group, List<String> profileGroups})> moveGroup({
    required ChatClient client,
    required String? host,
    required Map target,
    required String group,
  }) => client.setAccountGroup(
    host,
    '${target['provider'] ?? ''}',
    '${target['account'] ?? ''}',
    group,
  );

  /// Updates the `group` field on matching entries in a quota or account list copy.
  static List<Map<String, dynamic>> withUpdatedGroup(
    List<Map<String, dynamic>> items,
    Map target,
    String group,
  ) {
    final providerId = '${target['provider'] ?? ''}';
    final acct = '${target['account'] ?? ''}';
    return [
      for (final x in items)
        if ('${x['provider'] ?? ''}' == providerId &&
            '${x['account'] ?? ''}' == acct)
          {...x, 'group': group}
        else
          x,
    ];
  }

  static Future<String?> reSignIn(
    BuildContext context, {
    required ChatClient client,
    required String? host,
    required Map quota,
  }) => showSigninDialog(
    context,
    client: client,
    host: host,
    provider: '${quota['provider']}',
    again: '${quota['account'] ?? ''}',
  );
}

/// Compact section header for one profile workspace bucket (e.g. "Paid Profiles · 3").
class ProfileGroupSectionHeader extends StatelessWidget {
  const ProfileGroupSectionHeader({
    super.key,
    required this.group,
    required this.count,
    this.padding = const EdgeInsets.fromLTRB(14, 8, 12, 2),
  });

  final String group;
  final int count;
  final EdgeInsetsGeometry padding;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Padding(
      padding: padding,
      child: Row(
        children: [
          Icon(Icons.workspaces_outlined, size: 12, color: p.tertiary),
          const SizedBox(width: 5),
          Expanded(
            child: Text(
              '$group · $count',
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontSize: 11,
                fontWeight: FontWeight.w700,
                letterSpacing: 0.2,
                color: p.muted,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// Asks for a new workspace or group name (shared by chat workspaces and profile groups).
Future<String?> showAddNamedGroupDialog(
  BuildContext context, {
  required String title,
  required String hintText,
  required Key inputKey,
  required Key saveKey,
}) => showCoveyPrompt(
  context,
  title: title,
  hintText: hintText,
  inputKey: inputKey,
  confirmKey: saveKey,
);

/// Bottom sheet to move an item (chat or profile) into another workspace/group, with optional
/// creation of a new one.
Future<String?> showMoveToNamedGroupSheet(
  BuildContext context, {
  required String title,
  required String current,
  required List<String> groups,
  required String pickKeyPrefix,
  Key? newKey,
  String? newLabel,
  Future<String?> Function()? onAdd,
}) async {
  final chosen = await showModalBottomSheet<String>(
    context: context,
    showDragHandle: true,
    builder: (s) => SafeArea(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          ListTile(
            title: Text(
              title,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(fontWeight: FontWeight.w600),
            ),
          ),
          for (final g in groups)
            ListTile(
              key: ValueKey('$pickKeyPrefix$g'),
              leading: Icon(
                g.toLowerCase() == current.toLowerCase()
                    ? Icons.check
                    : Icons.workspaces_outlined,
              ),
              title: Text(g),
              onTap: () => Navigator.pop(s, g),
            ),
          if (newLabel != null)
            ListTile(
              key: newKey,
              leading: const Icon(Icons.add),
              title: Text(newLabel),
              onTap: () => Navigator.pop(s, '__new__'),
            ),
        ],
      ),
    ),
  );
  if (chosen == null || !context.mounted) return null;
  if (chosen == '__new__') {
    final created = onAdd != null ? await onAdd() : null;
    if (created == null || created.trim().isEmpty) return null;
    return created.trim();
  }
  return chosen;
}

/// Asks for a new profile workspace name (e.g. "Work Profiles", "Backup").
Future<String?> showAddProfileGroupDialog(BuildContext context) =>
    showAddNamedGroupDialog(
      context,
      title: 'New profile group',
      hintText: 'e.g. Paid Profiles, Backup',
      inputKey: const ValueKey('profile-group-new-input'),
      saveKey: const ValueKey('profile-group-new-save'),
    );

/// Bottom sheet to move a profile into another profile workspace (or create a new one).
Future<String?> showMoveProfileGroupSheet(
  BuildContext context, {
  required String profileName,
  required String currentGroup,
  required List<String> groups,
  Future<String?> Function()? onAddGroup,
}) => showMoveToNamedGroupSheet(
  context,
  title: 'Move $profileName to group',
  current: currentGroup,
  groups: normalizeProfileGroups(groups),
  pickKeyPrefix: 'profile-group-pick-',
  newKey: const ValueKey('profile-group-pick-new'),
  newLabel: 'New profile group…',
  onAdd: onAddGroup ?? () => showAddProfileGroupDialog(context),
);

/// One limit window cell: short label, color bar, remaining %, and reset countdown.
class ProfileLimitWindow extends StatelessWidget {
  const ProfileLimitWindow({
    super.key,
    required this.limit,
    required this.now,
    this.width = 178,
    this.labelWidth = 66,
  });

  final Map limit;
  final DateTime now;
  final double width;

  /// The label column; a list passes its longest label's width so long model names
  /// ("Week Gemini") stay whole and the bars still line up.
  final double labelWidth;

  static const labelStyle = TextStyle(fontSize: 10.5);

  /// The label column that fits every window of [limits] without clipping.
  static double labelWidthFor(BuildContext context, Iterable<Map> limits) {
    final scaler = MediaQuery.textScalerOf(context);
    var widest = 0.0;
    for (final l in limits) {
      final tp = TextPainter(
        text: TextSpan(
          text: limitShortName('${l['window'] ?? ''}'),
          style: DefaultTextStyle.of(context).style.merge(labelStyle),
        ),
        textDirection: TextDirection.ltr,
        textScaler: scaler,
        maxLines: 1,
      )..layout();
      if (tp.width > widest) widest = tp.width;
      tp.dispose();
    }
    return (widest + 6).clamp(40.0, 110.0).ceilToDouble();
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final left = (100 - ((limit['used_percent'] as num?)?.toDouble() ?? 0))
        .clamp(0.0, 100.0)
        .toDouble();
    final reset = limitResetShort(limit, now);
    final small = TextStyle(
      fontSize: 10.5,
      color: p.muted,
      fontFeatures: const [FontFeature.tabularFigures()],
    );
    return SizedBox(
      width: width,
      height: 16,
      child: Row(
        children: [
          SizedBox(
            width: labelWidth,
            child: Text(
              limitShortName('${limit['window'] ?? ''}'),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: labelStyle.copyWith(color: p.foreground),
            ),
          ),
          SizedBox(
            width: 24,
            child: ClipRRect(
              borderRadius: BorderRadius.circular(99),
              child: LinearProgressIndicator(
                value: left / 100,
                minHeight: 4,
                color: chatLeftColor(p, left),
                backgroundColor: p.subtle,
              ),
            ),
          ),
          SizedBox(
            width: 34,
            child: Text(
              '${left.round()}%',
              textAlign: TextAlign.end,
              maxLines: 1,
              softWrap: false,
              style: small,
            ),
          ),
          Expanded(
            child: Text(
              reset,
              textAlign: TextAlign.end,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: small.copyWith(fontSize: 10, color: p.tertiary),
            ),
          ),
        ],
      ),
    );
  }
}

/// Reusable limits wrap for a single profile: all limit windows sorted in 5h → Day → Week → Month
/// order, or a Sign in button when signed out, or a concise status note when no windows exist.
class ProfileLimitsWrap extends StatelessWidget {
  const ProfileLimitsWrap({
    super.key,
    required this.quota,
    required this.now,
    this.onSignIn,
    this.signinButtonKey,
    this.emptyText = 'No usage limits reported',
    this.windowWidth = 178,
  });

  final Map<String, dynamic>? quota;
  final DateTime now;
  final void Function(Map<String, dynamic> quota)? onSignIn;
  final Key? signinButtonKey;
  final String emptyText;
  final double windowWidth;

  @override
  Widget build(BuildContext context) => ValueListenableBuilder<bool>(
    valueListenable: otherModelLimitsShown,
    builder: (context, _, _) => _build(context),
  );

  Widget _build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final q = quota;
    if (q != null && q['signin'] == true && onSignIn != null) {
      return Align(
        alignment: Alignment.centerLeft,
        child: SigninNeeded(
          key: signinButtonKey,
          dense: true,
          detail: '${q['error'] ?? ''}',
          onSignIn: () => onSignIn!(q),
        ),
      );
    }
    final limits = sortedProfileLimits(q);
    if (limits.isNotEmpty) {
      // A long label widens every window of the list by the same amount, so bars align.
      final label = ProfileLimitWindow.labelWidthFor(context, limits);
      final width = windowWidth + (label > 66 ? label - 66 : 0);
      return Wrap(
        spacing: 8,
        runSpacing: 3,
        children: [
          for (final l in limits)
            ProfileLimitWindow(
              limit: l,
              now: now,
              width: width,
              labelWidth: label < 66 ? 66 : label,
            ),
        ],
      );
    }
    final text = '${q?['text'] ?? ''}'.trim();
    final err = '${q?['error'] ?? ''}'.trim();
    final note = text.isNotEmpty ? text : err;
    if (note.isNotEmpty) {
      return Tooltip(
        message: note,
        triggerMode: TooltipTriggerMode.tap,
        child: Text(
          err.isNotEmpty ? 'no readout' : note.split('\n').first,
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(fontSize: 11, color: p.tertiary),
        ),
      );
    }
    return Text(
      emptyText,
      maxLines: 1,
      overflow: TextOverflow.ellipsis,
      style: TextStyle(fontSize: 11, color: p.tertiary),
    );
  }
}

/// Reusable profile + limits widget shared across the laptop sidebar, phone Agents tab,
/// New chat agent picker, and chat screen's "Switch or manage sign-ins" sheet.
class ProfileLimitTile extends StatelessWidget {
  const ProfileLimitTile({
    super.key,
    required this.provider,
    required this.account,
    required this.title,
    this.subtitle = '',
    this.subtitleColor,
    this.plan = '',
    this.active = false,
    this.borrowedFrom = '',
    this.lentTo = '',
    this.holdState = '',
    this.quota,
    this.now,
    this.card = false,
    this.selected = false,
    this.highlighted = false,
    this.disabled = false,
    this.wideInline = false,
    this.leading,
    this.trailing,
    this.onTap,
    this.onLongPress,
    this.onSecondaryTapUp,
    this.onSignIn,
    this.signinButtonKey,
    this.inkWellKey,
    this.containerKey,
    this.tooltipMessage,
    this.emptyText = 'No usage limits reported',
  });

  final String provider;
  final String account;
  final String title;
  final String subtitle;
  final Color? subtitleColor;
  final String plan;
  final bool active;
  final String borrowedFrom;
  final String lentTo;
  final String holdState;
  final Map<String, dynamic>? quota;
  final DateTime? now;

  /// Renders as a bordered selectable card (New chat, Switch/manage sign-ins);
  /// false renders as a compact list row (sidebar, phone limits card, usage sheet).
  final bool card;
  final bool selected;
  final bool highlighted;
  final bool disabled;

  /// When true and width >= 360, places the profile title on the left and its limit windows
  /// on the same horizontal row.
  final bool wideInline;
  final Widget? leading;
  final Widget? trailing;
  final VoidCallback? onTap;
  final VoidCallback? onLongPress;
  final GestureTapUpCallback? onSecondaryTapUp;
  final void Function(Map<String, dynamic> quota)? onSignIn;
  final Key? signinButtonKey;
  final Key? inkWellKey;
  final Key? containerKey;
  final String? tooltipMessage;
  final String emptyText;

  static const double _wideAccount = 360;
  static const double _nameWidth = 110;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final clock = now ?? DateTime.now();
    final dark = Theme.of(context).brightness == Brightness.dark;
    final accent = providerColor(provider, dark: dark);
    final effectivePlan = plan.isNotEmpty
        ? plan
        : '${quota?['plan'] ?? ''}'.trim();
    final effectiveBorrowed = borrowedFrom.isNotEmpty
        ? borrowedFrom
        : '${quota?['borrowed_from'] ?? ''}'.trim();
    final effectiveLentTo = lentTo.isNotEmpty
        ? lentTo
        : '${quota?['lent_to'] ?? ''}'.trim();
    final effectiveHold = holdState.isNotEmpty
        ? holdState
        : '${quota?['hold_state'] ?? ''}'.trim();
    final isLentOut = effectiveHold == 'lent' || effectiveLentTo.isNotEmpty;
    final limits = sortedProfileLimits(quota);
    final signedOut = quota?['signin'] == true && onSignIn != null;
    final textNote = '${quota?['text'] ?? ''}'.trim();
    final errNote = '${quota?['error'] ?? ''}'.trim();
    final hasInlineStatus =
        !card &&
        limits.isEmpty &&
        (signedOut || textNote.isNotEmpty || errNote.isNotEmpty);

    final titleWidget = Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        if (leading != null) ...[leading!, const SizedBox(width: 4)],
        ProviderMark(providerId: provider, size: card ? 16 : 13),
        const SizedBox(width: 6),
        Flexible(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text.rich(
                TextSpan(
                  text: title,
                  children: [
                    if (active)
                      TextSpan(
                        text: ' ●',
                        style: TextStyle(
                          color: p.success,
                          fontSize: card ? 9 : 8,
                        ),
                      ),
                    if (effectivePlan.isNotEmpty)
                      TextSpan(
                        text: ' $effectivePlan',
                        style: TextStyle(
                          fontWeight: FontWeight.w400,
                          color: p.tertiary,
                          fontSize: 10,
                        ),
                      ),
                    if ((effectiveBorrowed.isNotEmpty ||
                            effectiveHold == 'borrowed') &&
                        !title.toLowerCase().contains('borrow') &&
                        !title.toLowerCase().contains('(from '))
                      TextSpan(
                        text: ' borrowed',
                        style: TextStyle(
                          fontWeight: FontWeight.w500,
                          color: p.primary,
                          fontSize: 10,
                        ),
                      ),
                    if (isLentOut && !subtitle.toLowerCase().contains('lent'))
                      TextSpan(
                        text: effectiveLentTo.isNotEmpty
                            ? ' lent to $effectiveLentTo'
                            : ' lent',
                        style: TextStyle(
                          fontWeight: FontWeight.w500,
                          color: p.warning,
                          fontSize: 10,
                        ),
                      ),
                  ],
                ),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: card ? 13 : 12,
                  fontWeight: FontWeight.w600,
                  color: p.foreground,
                ),
              ),
              if (subtitle.isNotEmpty)
                Text(
                  subtitle,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 10.5,
                    color: subtitleColor ?? p.muted,
                  ),
                ),
            ],
          ),
        ),
      ],
    );

    final limitsWidget = ProfileLimitsWrap(
      quota: quota,
      now: clock,
      onSignIn: onSignIn,
      signinButtonKey: signinButtonKey,
      emptyText: emptyText,
    );

    Widget body = LayoutBuilder(
      builder: (context, box) {
        if (wideInline && !card && box.maxWidth >= _wideAccount) {
          return Row(
            crossAxisAlignment: CrossAxisAlignment.center,
            children: [
              SizedBox(width: _nameWidth, child: titleWidget),
              const SizedBox(width: 8),
              Expanded(child: limitsWidget),
              if (trailing != null) ...[const SizedBox(width: 4), trailing!],
            ],
          );
        }
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: [
            Row(
              children: [
                Expanded(child: titleWidget),
                if (hasInlineStatus && trailing == null) ...[
                  const SizedBox(width: 6),
                  signedOut ? limitsWidget : Flexible(child: limitsWidget),
                ],
                if (trailing != null) ...[const SizedBox(width: 4), trailing!],
              ],
            ),
            if (!hasInlineStatus || trailing != null)
              Padding(
                padding: EdgeInsets.only(
                  top: card ? 6 : 3,
                  left: card ? 0 : 19,
                ),
                child: limitsWidget,
              ),
          ],
        );
      },
    );

    if (card) {
      body = Padding(
        padding: const EdgeInsets.fromLTRB(10, 8, 8, 8),
        child: body,
      );
      if (onTap != null || onLongPress != null || onSecondaryTapUp != null) {
        body = GestureDetector(
          onSecondaryTapUp: onSecondaryTapUp,
          child: InkWell(
            key: inkWellKey,
            mouseCursor: onTap != null
                ? SystemMouseCursors.click
                : SystemMouseCursors.basic,
            onTap: onTap,
            onLongPress: onLongPress,
            child: body,
          ),
        );
      } else if (inkWellKey != null) {
        body = KeyedSubtree(key: inkWellKey, child: body);
      }
      Widget cardWidget = Material(
        key: containerKey,
        color: selected
            ? accent.withValues(alpha: 0.14)
            : p.subtle.withValues(alpha: 0.45),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
          side: BorderSide(
            color: selected ? accent.withValues(alpha: 0.8) : p.border,
            width: selected ? 1.4 : 1,
          ),
        ),
        clipBehavior: Clip.antiAlias,
        child: body,
      );
      if (disabled) {
        cardWidget = Opacity(opacity: 0.58, child: cardWidget);
      }
      if (tooltipMessage != null && tooltipMessage!.isNotEmpty) {
        cardWidget = Tooltip(
          message: tooltipMessage!,
          waitDuration: const Duration(milliseconds: 500),
          child: cardWidget,
        );
      }
      return cardWidget;
    }

    body = Container(
      key: containerKey,
      color: highlighted ? p.subtle.withValues(alpha: 0.5) : null,
      padding: const EdgeInsets.fromLTRB(14, 4, 8, 4),
      child: body,
    );
    if (disabled) body = Opacity(opacity: 0.58, child: body);
    if (onTap != null || onLongPress != null || onSecondaryTapUp != null) {
      body = GestureDetector(
        onSecondaryTapUp: onSecondaryTapUp,
        child: InkWell(
          key: inkWellKey,
          onTap: onTap,
          onLongPress: onLongPress,
          child: body,
        ),
      );
    }
    if (tooltipMessage != null && tooltipMessage!.isNotEmpty) {
      body = Tooltip(
        message: tooltipMessage!,
        triggerMode: onTap == null && onLongPress == null
            ? TooltipTriggerMode.tap
            : TooltipTriggerMode.longPress,
        showDuration: const Duration(seconds: 6),
        waitDuration: const Duration(milliseconds: 400),
        child: body,
      );
    }
    return body;
  }
}

/// One readout per account: seats of an account (same agent family and `seat_account`) share
/// its limits, so they show once, read from the seat that is here and has limits, with
/// `seat_count` set. Readouts without a seat account stay as they are.
List<Map<String, dynamic>> mergeSeatQuotas(List<Map<String, dynamic>> quotas) {
  String family(String p) => p == 'claude-acp' ? 'claude' : p;
  final groups = <String, List<Map<String, dynamic>>>{};
  final order = <String>[];
  for (final (i, q) in quotas.indexed) {
    final label = '${q['seat_account'] ?? ''}'.trim().toLowerCase();
    final key = label.isEmpty
        ? '#$i'
        : '${family('${q['provider'] ?? ''}')}/$label';
    if (!groups.containsKey(key)) order.add(key);
    (groups[key] ??= []).add(q);
  }
  int score(Map q) {
    final hold = '${q['hold_state'] ?? ''}';
    final here = hold.isEmpty || hold == 'borrowed';
    final limits = ((q['limits'] as List?) ?? const []).isNotEmpty;
    return (here ? 4 : 0) + (limits ? 2 : 0) + (q['signin'] == true ? 0 : 1);
  }

  return [
    for (final k in order)
      if (groups[k]!.length == 1)
        groups[k]!.first
      else
        {
          ...(groups[k]!.toList()..sort((a, b) => score(b).compareTo(score(a))))
              .first,
          'seat_count': groups[k]!
              .where((q) => q['signin'] != true && q['seat'] != 0)
              .length,
          if (groups[k]!.any((q) => q['active'] == true)) 'active': true,
        },
  ];
}

/// Every sign-in's limits on one device, grouped into profile workspaces, used in the wide
/// sidebar, phone Agents tab, and chat usage sheet.
class AccountLimitsPanel extends StatefulWidget {
  const AccountLimitsPanel({
    super.key,
    required this.quotas,
    required this.open,
    required this.onToggle,
    this.title = 'Limits',
    this.checkedAt,
    this.loading = false,
    this.onRefresh,
    this.onSignIn,
    this.highlight,
    this.inUse = const {},
    this.hideHighlightedLimits = false,
    this.maxHeight = 320,
    this.fill = false,
    this.foldable = true,
    this.topBorder = true,
    this.itemKeyPrefix = 'sidebar-limit',
    this.profileGroups = kDefaultProfileGroups,
    this.selectedGroup,
    this.onSelectGroup,
    this.onAddGroup,
    this.onMoveGroup,
    this.showGroupStrip = true,
  });

  /// The list takes [maxHeight] even when its rows need less (a height the owner dragged).
  final bool fill;

  /// Whether the header folds the list (off in the usage card, which is the list).
  final bool foldable;

  /// Whether to draw the divider above the panel (true in the sidebar, false inside a card).
  final bool topBorder;

  /// Prefix for each profile row's ValueKey (`sidebar-limit` or `quota`).
  final String itemKeyPrefix;

  /// The device's readouts (`GET /quota?accounts=1`).
  final List<Map<String, dynamic>> quotas;
  final bool open;
  final VoidCallback onToggle;
  final String title;
  final DateTime? checkedAt;
  final bool loading;
  final VoidCallback? onRefresh;

  /// Signs a signed-out account in again.
  final void Function(Map<String, dynamic> quota)? onSignIn;

  /// The open chat's sign-in (`provider/account`), marked in the list.
  final String? highlight;

  /// Sign-ins (`provider/account`) currently used by running chats on this device.
  final Set<String> inUse;

  /// Optional override to hide the highlighted account (false everywhere so limits always show).
  final bool hideHighlightedLimits;

  /// The list scrolls inside this height, so the chats keep their room.
  final double maxHeight;

  /// Named profile workspaces (Paid Profiles, Free Profiles, Borrowed Profiles, custom).
  final List<String> profileGroups;

  /// Controlled selected group filter (`null` = all groups); when [onSelectGroup] is null,
  /// the panel manages its own selected group state locally.
  final String? selectedGroup;
  final ValueChanged<String?>? onSelectGroup;

  /// Adds a new profile workspace; returns the created name (or null if cancelled).
  final Future<String?> Function()? onAddGroup;

  /// Moves a profile into [group].
  final Future<void> Function(Map<String, dynamic> quota, String group)?
  onMoveGroup;

  /// Shows the profile workspace filter chips when open.
  final bool showGroupStrip;

  @override
  State<AccountLimitsPanel> createState() => _AccountLimitsPanelState();
}

class _AccountLimitsPanelState extends State<AccountLimitsPanel> {
  String? _localGroup;

  String? get _selectedGroup =>
      widget.onSelectGroup != null ? widget.selectedGroup : _localGroup;

  void _selectGroup(String? group) {
    if (widget.onSelectGroup != null) {
      widget.onSelectGroup!(group);
    } else {
      setState(() => _localGroup = group);
    }
  }

  Future<void> _moveProfile(
    BuildContext context,
    Map<String, dynamic> q,
    List<String> groups,
  ) async {
    final onMove = widget.onMoveGroup;
    if (onMove == null) return;
    final account = '${q['account'] ?? ''}';
    final name = account.isEmpty ? '${q['name'] ?? q['provider']}' : account;
    final current = resolveProfileGroup(q, quota: q, groups: groups);
    final chosen = await showMoveProfileGroupSheet(
      context,
      profileName: name,
      currentGroup: current,
      groups: groups,
      onAddGroup: widget.onAddGroup,
    );
    if (chosen == null) return;
    await onMove(q, chosen);
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final now = DateTime.now();
    final available = [
      for (final q in widget.quotas)
        if ('${q['provider'] ?? ''}'.isNotEmpty &&
            !(widget.hideHighlightedLimits &&
                widget.highlight == '${q['provider']}/${q['account'] ?? ''}' &&
                q['signin'] != true &&
                '${q['error'] ?? ''}'.trim().isEmpty))
          q,
    ];
    // Seats of one account share its limits: one row per account, read from a seat here.
    final merged = mergeSeatQuotas(available);
    available
      ..clear()
      ..addAll(merged);
    bool hasUsedQuota(Map q) {
      for (final l in (q['limits'] as List?) ?? const []) {
        if (l is Map && ((l['used_percent'] as num?)?.toDouble() ?? 0) > 0) {
          return true;
        }
      }
      return false;
    }

    int rank(Map q) {
      if (q['signin'] == true) return 4;
      final key = '${q['provider']}/${q['account'] ?? ''}';
      if (widget.highlight == key || widget.inUse.contains(key)) return 0;
      // No quota left: below every usable account, above the signed-out ones.
      if (quotaUsedUp(q)) return 3;
      if (q['active'] == true || hasUsedQuota(q)) return 1;
      return 2;
    }

    final shown = [
      for (final priority in [0, 1, 2, 3, 4])
        ...available.where((q) => rank(q) == priority),
    ];
    if (shown.isEmpty && !widget.loading) return const SizedBox.shrink();

    final groups = normalizeProfileGroups(widget.profileGroups, shown);
    final selected = _selectedGroup;
    final grouped = groupProfiles<Map<String, dynamic>>(
      items: shown,
      groupOf: (q) => resolveProfileGroup(q, quota: q, groups: groups),
      groups: groups,
      selectedGroup: selected,
    );

    final signedOut = shown.where((q) => q['signin'] == true).length;
    // Used-up accounts are counted on their own, so "lowest" speaks of the usable ones.
    final spent = shown.where((q) => quotaUsedUp(q)).length;
    int? least;
    for (final q in shown) {
      if (quotaUsedUp(q)) continue;
      for (final l in (q['limits'] as List?) ?? const []) {
        if (l is! Map) continue;
        final left = 100 - ((l['used_percent'] as num?)?.round() ?? 0);
        if (least == null || left < least) least = left;
      }
    }
    final summary = [
      // Used-up accounts first, then the lowest usable one, so a clipped line keeps the news.
      if (spent > 0) '$spent used up',
      if (least != null)
        spent > 0
            ? 'lowest ${least.clamp(0, 100)}%'
            : 'lowest ${least.clamp(0, 100)}% left',
      if (signedOut > 0) '$signedOut signed out',
    ].join(' · ');

    final showHeaders =
        selected == null &&
        (grouped.length > 1 ||
            (grouped.length == 1 && widget.onMoveGroup != null));

    return Container(
      key: const ValueKey('sidebar-limits'),
      decoration: widget.topBorder
          ? BoxDecoration(
              border: Border(top: BorderSide(color: p.border)),
            )
          : null,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          InkWell(
            key: const ValueKey('sidebar-limits-toggle'),
            onTap: widget.foldable ? widget.onToggle : null,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(14, 2, 2, 2),
              child: Row(
                children: [
                  Icon(Icons.speed, size: 15, color: p.muted),
                  const SizedBox(width: 6),
                  Expanded(
                    child: Text.rich(
                      TextSpan(
                        text: widget.title,
                        children: [
                          if (!widget.open && summary.isNotEmpty)
                            TextSpan(
                              text: ' · $summary',
                              style: TextStyle(
                                fontWeight: FontWeight.w400,
                                color: signedOut > 0 ? p.warning : p.muted,
                              ),
                            ),
                        ],
                      ),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 12,
                        fontWeight: FontWeight.w600,
                        color: p.foreground,
                      ),
                    ),
                  ),
                  if (widget.open && hasOtherModelLimits(shown))
                    const OtherModelLimitsToggle(size: 16),
                  if (widget.checkedAt != null)
                    Text(
                      agentsRelativeTime(widget.checkedAt, now),
                      style: TextStyle(fontSize: 10, color: p.tertiary),
                    ),
                  IconButton(
                    key: const ValueKey('sidebar-limits-refresh'),
                    visualDensity: VisualDensity.compact,
                    iconSize: 16,
                    tooltip: 'Check again',
                    onPressed: widget.loading ? null : widget.onRefresh,
                    icon: widget.loading
                        ? const SizedBox.square(
                            dimension: 12,
                            child: CircularProgressIndicator(strokeWidth: 1.5),
                          )
                        : const Icon(Icons.refresh),
                  ),
                  if (widget.foldable)
                    Icon(
                      widget.open ? Icons.expand_more : Icons.expand_less,
                      size: 16,
                      color: p.muted,
                    ),
                  const SizedBox(width: 6),
                ],
              ),
            ),
          ),
          if (widget.open && widget.showGroupStrip && shown.isNotEmpty)
            ProfileGroupStrip(
              groups: groups,
              selected: selected,
              onSelect: _selectGroup,
              onAddGroup: widget.onAddGroup == null
                  ? null
                  : () async {
                      final added = await widget.onAddGroup!();
                      if (added != null && mounted) _selectGroup(added);
                    },
              horizontalPadding: 12,
              keyPrefix: 'limits',
            ),
          if (widget.open)
            ConstrainedBox(
              constraints: BoxConstraints(
                maxHeight: widget.maxHeight,
                minHeight: widget.fill ? widget.maxHeight : 0,
              ),
              child: ListView(
                key: const ValueKey('sidebar-limits-list'),
                shrinkWrap: true,
                padding: const EdgeInsets.only(bottom: 6),
                children: [
                  if (grouped.isEmpty && selected != null)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(14, 10, 14, 10),
                      child: Text(
                        'No profiles in $selected.',
                        style: TextStyle(fontSize: 12, color: p.tertiary),
                      ),
                    ),
                  for (final bucket in grouped) ...[
                    if (showHeaders)
                      ProfileGroupSectionHeader(
                        group: bucket.group,
                        count: bucket.items.length,
                      ),
                    for (final q in bucket.items) _row(context, q, groups, now),
                  ],
                ],
              ),
            ),
        ],
      ),
    );
  }

  Widget _row(
    BuildContext context,
    Map<String, dynamic> q,
    List<String> groups,
    DateTime now,
  ) {
    final provider = '${q['provider']}';
    final account = '${q['account'] ?? ''}';
    final marked = widget.highlight == '$provider/$account';
    final seats = (q['seat_count'] as num?)?.toInt() ?? 1;
    final label = '${q['seat_account'] ?? ''}'.trim();
    final name =
        (label.isNotEmpty
            ? label
            : account.isEmpty
            ? '${q['name'] ?? provider}'
            : account) +
        (seats > 1 ? ' ×$seats' : '');
    return ProfileLimitTile(
      containerKey: ValueKey('${widget.itemKeyPrefix}-$provider-$account'),
      provider: provider,
      account: account,
      title: name,
      plan: '${q['plan'] ?? ''}',
      active: q['active'] == true,
      borrowedFrom: '${q['borrowed_from'] ?? ''}',
      lentTo: '${q['lent_to'] ?? ''}',
      holdState: '${q['hold_state'] ?? ''}',
      quota: q,
      now: now,
      highlighted: marked,
      disabled: quotaUsedUp(q, now: now),
      wideInline: true,
      onSignIn: widget.onSignIn,
      signinButtonKey: ValueKey('sidebar-signin-$provider-$account'),
      tooltipMessage: profileQuotaTooltip(q, q, now),
      emptyText: 'No usage limits',
      onLongPress: widget.onMoveGroup == null
          ? null
          : () => _moveProfile(context, q, groups),
      onSecondaryTapUp: widget.onMoveGroup == null
          ? null
          : (_) => _moveProfile(context, q, groups),
    );
  }
}
