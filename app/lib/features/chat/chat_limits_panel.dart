/// Every sign-in's limit windows (5-hour, weekly, monthly, per model) with what is left and when each resets, compact for the bottom of the wide sidebar; a signed-out account shows a Sign in button.
library;

import 'package:material_ui/material_ui.dart';

import 'accounts_screen.dart' show SigninNeeded;
import 'agents_style.dart';
import 'chat_controls.dart' show chatLeftColor;
import 'provider_mark.dart';

/// A short window name for a narrow column: 5h, Week, Month, 5h Gemini, Week other.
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

/// Every sign-in's limits on one device, for the wide sidebar.
class AccountLimitsPanel extends StatelessWidget {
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
  });

  /// The list takes [maxHeight] even when its rows need less (a height the owner dragged).
  final bool fill;

  /// Whether the header folds the list (off in the usage card, which is the list).
  final bool foldable;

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

  /// Hides the open chat's redundant limit windows when they are already shown in the composer.
  final bool hideHighlightedLimits;

  /// The list scrolls inside this height, so the chats keep their room.
  final double maxHeight;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final now = DateTime.now();
    final available = [
      for (final q in quotas)
        if (((q['limits'] as List?)?.isNotEmpty == true ||
                q['signin'] == true ||
                '${q['text'] ?? ''}'.isNotEmpty ||
                '${q['error'] ?? ''}'.isNotEmpty) &&
            !(hideHighlightedLimits &&
                highlight == '${q['provider']}/${q['account'] ?? ''}' &&
                q['signin'] != true &&
                '${q['error'] ?? ''}'.trim().isEmpty))
          q,
    ];
    bool hasUsedQuota(Map q) {
      for (final l in (q['limits'] as List?) ?? const []) {
        if (l is Map && ((l['used_percent'] as num?)?.toDouble() ?? 0) > 0) {
          return true;
        }
      }
      return false;
    }

    int rank(Map q) {
      if (q['signin'] == true) return 3;
      final key = '${q['provider']}/${q['account'] ?? ''}';
      if (highlight == key || inUse.contains(key)) return 0;
      if (q['active'] == true || hasUsedQuota(q)) return 1;
      return 2;
    }

    final shown = [
      for (final priority in [0, 1, 2, 3])
        ...available.where((q) => rank(q) == priority),
    ];
    if (shown.isEmpty && !loading) return const SizedBox.shrink();
    final signedOut = shown.where((q) => q['signin'] == true).length;
    int? least;
    for (final q in shown) {
      for (final l in (q['limits'] as List?) ?? const []) {
        if (l is! Map) continue;
        final left = 100 - ((l['used_percent'] as num?)?.round() ?? 0);
        if (least == null || left < least) least = left;
      }
    }
    final summary = [
      if (least != null) 'lowest ${least.clamp(0, 100)}% left',
      if (signedOut > 0) '$signedOut signed out',
    ].join(' · ');
    return Container(
      key: const ValueKey('sidebar-limits'),
      decoration: BoxDecoration(
        border: Border(top: BorderSide(color: p.border)),
      ),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          InkWell(
            key: const ValueKey('sidebar-limits-toggle'),
            onTap: foldable ? onToggle : null,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(14, 2, 2, 2),
              child: Row(
                children: [
                  Icon(Icons.speed, size: 15, color: p.muted),
                  const SizedBox(width: 6),
                  Expanded(
                    child: Text.rich(
                      TextSpan(
                        text: title,
                        children: [
                          if (!open && summary.isNotEmpty)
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
                  if (checkedAt != null)
                    Text(
                      agentsRelativeTime(checkedAt, now),
                      style: TextStyle(fontSize: 10, color: p.tertiary),
                    ),
                  IconButton(
                    key: const ValueKey('sidebar-limits-refresh'),
                    visualDensity: VisualDensity.compact,
                    iconSize: 16,
                    tooltip: 'Check again',
                    onPressed: loading ? null : onRefresh,
                    icon: loading
                        ? const SizedBox.square(
                            dimension: 12,
                            child: CircularProgressIndicator(strokeWidth: 1.5),
                          )
                        : const Icon(Icons.refresh),
                  ),
                  if (foldable)
                    Icon(
                      open ? Icons.expand_more : Icons.expand_less,
                      size: 16,
                      color: p.muted,
                    ),
                  const SizedBox(width: 6),
                ],
              ),
            ),
          ),
          if (open)
            ConstrainedBox(
              constraints: BoxConstraints(
                maxHeight: maxHeight,
                minHeight: fill ? maxHeight : 0,
              ),
              child: ListView(
                key: const ValueKey('sidebar-limits-list'),
                shrinkWrap: true,
                padding: const EdgeInsets.only(bottom: 6),
                children: [for (final q in shown) _account(context, p, q, now)],
              ),
            ),
        ],
      ),
    );
  }

  Widget _account(
    BuildContext context,
    AgentsPalette p,
    Map<String, dynamic> q,
    DateTime now,
  ) {
    final provider = '${q['provider']}';
    final account = '${q['account'] ?? ''}';
    final marked = highlight == '$provider/$account';
    final limits =
        [
          for (final l in (q['limits'] as List?) ?? const [])
            if (l is Map && !(marked && hideHighlightedLimits)) l,
        ]..sort((a, b) {
          final r = _windowRank('${a['window']}')
              .compareTo(_windowRank('${b['window']}'));
          return r != 0 ? r : '${a['window']}'.compareTo('${b['window']}');
        });
    final name = account.isEmpty ? '${q['name'] ?? provider}' : account;
    final note = '${q['text'] ?? ''}'.trim().isNotEmpty
        ? '${q['text']}'.trim()
        : '${q['error'] ?? ''}'.trim();
    final title = Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        ProviderMark(providerId: provider, size: 13),
        const SizedBox(width: 6),
        Flexible(
          child: Text.rich(
            TextSpan(
              text: name,
              children: [
                if (q['active'] == true)
                  TextSpan(
                    text: ' ●',
                    style: TextStyle(color: p.success, fontSize: 8),
                  ),
                if ('${q['plan'] ?? ''}'.isNotEmpty)
                  TextSpan(
                    text: ' ${q['plan']}',
                    style: TextStyle(
                      fontWeight: FontWeight.w400,
                      color: p.tertiary,
                      fontSize: 10,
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
      ],
    );
    Widget? status;
    if (q['signin'] == true && onSignIn != null) {
      status = SigninNeeded(
        key: ValueKey('sidebar-signin-$provider-$account'),
        dense: true,
        detail: '${q['error'] ?? ''}',
        onSignIn: () => onSignIn!(q),
      );
    } else if (limits.isEmpty && note.isNotEmpty) {
      status = Tooltip(
        message: note,
        triggerMode: TooltipTriggerMode.tap,
        child: Text(
          '${q['error'] ?? ''}'.trim().isNotEmpty
              ? 'no readout'
              : note.split('\n').first,
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(fontSize: 11, color: p.tertiary),
        ),
      );
    }
    // The windows sit in short cells that wrap, so a sign-in takes one line where the
    // panel is wide enough instead of a full-width bar per window.
    final cells = Wrap(
      spacing: 10,
      runSpacing: 3,
      children: [for (final l in limits) _window(p, l, now)],
    );
    return Container(
      key: ValueKey('sidebar-limit-$provider-$account'),
      color: marked ? p.subtle.withValues(alpha: 0.5) : null,
      padding: const EdgeInsets.fromLTRB(14, 4, 8, 3),
      child: LayoutBuilder(
        builder: (context, box) {
          if (box.maxWidth >= _wideAccount) {
            return Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SizedBox(width: _nameWidth, child: title),
                const SizedBox(width: 8),
                Expanded(
                  child: status == null
                      ? cells
                      : Align(alignment: Alignment.centerLeft, child: status),
                ),
              ],
            );
          }
          return Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Expanded(child: title),
                  if (status != null)
                    q['signin'] == true ? status : Flexible(child: status),
                ],
              ),
              if (limits.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 3, left: 19),
                  child: cells,
                ),
            ],
          );
        },
      ),
    );
  }

  /// Width from which a sign-in's name and its windows share one row.
  static const double _wideAccount = 360;
  static const double _nameWidth = 110;

  /// One window as a short cell: name, a small bar, what is left and when it resets.
  Widget _window(AgentsPalette p, Map l, DateTime now) {
    final left = (100 - ((l['used_percent'] as num?)?.toDouble() ?? 0))
        .clamp(0.0, 100.0)
        .toDouble();
    final reset = limitResetShort(l, now);
    final small = TextStyle(
      fontSize: 11,
      color: p.muted,
      fontFeatures: const [FontFeature.tabularFigures()],
    );
    return SizedBox(
      width: 172,
      height: 16,
      child: Row(
        children: [
          SizedBox(
            width: 58,
            child: Text(
              limitShortName('${l['window'] ?? ''}'),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 11, color: p.foreground),
            ),
          ),
          SizedBox(
            width: 26,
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
            width: 36,
            child: Text(
              '${left.round()}%',
              textAlign: TextAlign.end,
              style: small,
            ),
          ),
          Expanded(
            child: Text(
              reset,
              textAlign: TextAlign.end,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: small.copyWith(color: p.tertiary),
            ),
          ),
        ],
      ),
    );
  }
}
