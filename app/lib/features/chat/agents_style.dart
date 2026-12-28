// Visual tokens for the Agents tab.
//
// Layout, spacing, radii and the semantic status colours follow the T3 Code mobile app
// (github.com/pingdotgg/t3code, MIT: apps/mobile/generated-uniwind-default-theme-variables.json,
// src/lib/designTokens.ts, src/features/usage/providerColors.ts). Neutral surfaces come from the
// Covey theme so every Covey appearance (light, dark, AMOLED, matte) keeps working.

import 'dart:math' as math;

import 'package:material_ui/material_ui.dart';

import '../../core/ui_helpers.dart';

/// Radius of cards in the thread feed (T3: `rounded-[20px]`).
const double kAgentsCardRadius = 20;

/// Horizontal page padding (T3: `px-5`).
const double kAgentsPagePadding = 20;

/// Monospace family bundled with Covey.
const String kAgentsMono = 'JetBrainsMono Nerd Font';

/// Draws a persistent outline and briefly pulses it when a tile needs the owner.
class ChatAttentionOutline extends StatelessWidget {
  const ChatAttentionOutline({
    super.key,
    required this.active,
    required this.color,
    this.radius = BorderRadius.zero,
    required this.child,
  });

  final bool active;
  final Color color;
  final BorderRadius radius;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    if (!active) return child;
    final reduceMotion = MediaQuery.disableAnimationsOf(context);
    return TweenAnimationBuilder<double>(
      tween: Tween(begin: reduceMotion ? 3 : 0, end: 3),
      duration: reduceMotion ? Duration.zero : const Duration(seconds: 5),
      child: Semantics(label: 'Needs you', child: child),
      builder: (context, phase, child) => DecoratedBox(
        position: DecorationPosition.foreground,
        decoration: BoxDecoration(
          borderRadius: radius,
          border: Border.all(
            color: color.withValues(
              alpha: reduceMotion
                  ? 0.55
                  : 0.55 + 0.4 * math.pow(math.sin(math.pi * phase), 2),
            ),
            width: 2,
          ),
        ),
        child: child,
      ),
    );
  }
}

class AgentsPalette {
  const AgentsPalette._({
    required this.dark,
    required this.screen,
    required this.card,
    required this.groupedCard,
    required this.border,
    required this.foreground,
    required this.muted,
    required this.tertiary,
    required this.primary,
    required this.onPrimary,
    required this.userBubble,
    required this.onUserBubble,
    required this.userBorder,
    required this.backdrop,
    required this.codeBg,
    required this.subtle,
    required this.warning,
    required this.warningBg,
    required this.danger,
    required this.dangerBg,
    required this.success,
    required this.working,
    required this.diffAddBg,
    required this.diffAddFg,
    required this.diffDelBg,
    required this.diffDelFg,
  });

  final bool dark;
  final Color screen;
  final Color card;
  final Color groupedCard;
  final Color border;
  final Color foreground;
  final Color muted;
  final Color tertiary;
  final Color primary;
  final Color onPrimary;
  final Color userBubble;
  final Color onUserBubble;

  /// Outline of your own messages, so they stand apart from the agent's on any theme.
  final Color userBorder;

  /// The theme draws its own backdrop (Circuit): replies sit on a card to stay readable.
  final bool backdrop;
  final Color codeBg;
  final Color subtle;
  final Color warning;
  final Color warningBg;
  final Color danger;
  final Color dangerBg;
  final Color success;
  final Color working;
  final Color diffAddBg;
  final Color diffAddFg;
  final Color diffDelBg;
  final Color diffDelFg;

  static AgentsPalette of(BuildContext context) {
    final theme = Theme.of(context);
    final cs = theme.colorScheme;
    final dark = theme.brightness == Brightness.dark;
    return AgentsPalette._(
      dark: dark,
      // Themes with their own backdrop (Circuit) show it through the tab.
      screen: theme.scaffoldBackgroundColor.a == 0
          ? Colors.transparent
          : cs.surface,
      card: cs.surfaceContainerLow,
      groupedCard: cs.surfaceContainer,
      border: cs.outlineVariant.withValues(alpha: dark ? 0.55 : 0.8),
      foreground: cs.onSurface,
      muted: cs.onSurfaceVariant,
      tertiary: cs.onSurfaceVariant.withValues(alpha: 0.85),
      primary: cs.primary,
      onPrimary: cs.onPrimary,
      // Your messages carry the accent: tinted, outlined and opaque, never the backdrop's grey.
      userBubble: Color.alphaBlend(
        cs.primary.withValues(alpha: dark ? 0.20 : 0.11),
        cs.surfaceContainerHigh,
      ),
      onUserBubble: cs.onSurface,
      userBorder: cs.primary.withValues(alpha: dark ? 0.55 : 0.40),
      backdrop: theme.scaffoldBackgroundColor.a == 0,
      codeBg: dark ? cs.surfaceContainerLowest : cs.surfaceContainerLow,
      subtle: cs.surfaceContainerHigh,
      // T3 default palette, semantic roles.
      warning: dark ? const Color(0xFFFFB900) : const Color(0xFFBB4D00),
      warningBg: dark ? const Color(0xFF312108) : const Color(0xFFFCF4E8),
      danger: dark ? const Color(0xFFFF6467) : const Color(0xFFC10007),
      dangerBg: dark ? const Color(0xFF301214) : const Color(0xFFFCEBEC),
      success: dark ? const Color(0xFF6EE7B7) : const Color(0xFF047857),
      working: dark ? const Color(0xFF38BDF8) : const Color(0xFF0284C7),
      diffAddBg: dark ? const Color(0x2610B981) : const Color(0x1F10B981),
      diffAddFg: dark ? const Color(0xFF6EE7B7) : const Color(0xFF047857),
      diffDelBg: dark ? const Color(0x26F43F5E) : const Color(0x1FF43F5E),
      diffDelFg: dark ? const Color(0xFFFDA4AF) : const Color(0xFFBE123C),
    );
  }
}

/// Small rounded status label (T3 `StatusPill`).
class AgentsPill extends StatelessWidget {
  const AgentsPill({
    super.key,
    required this.label,
    required this.color,
    this.background,
    this.icon,
    this.padding = const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
  });

  final String label;
  final Color color;
  final Color? background;
  final IconData? icon;
  final EdgeInsets padding;

  @override
  Widget build(BuildContext context) => Container(
    padding: padding,
    decoration: BoxDecoration(
      color: background ?? color.withValues(alpha: 0.12),
      borderRadius: BorderRadius.circular(999),
    ),
    child: Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        if (icon != null) ...[
          Icon(icon, size: 12, color: color),
          const SizedBox(width: 4),
        ],
        Flexible(
          child: Text(
            label,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(
              fontSize: 11,
              fontWeight: FontWeight.w700,
              color: color,
              height: 1.2,
            ),
          ),
        ),
      ],
    ),
  );
}

/// Section divider with a label and a hairline (T3 `ThreadListV2Section`).
class AgentsSectionHeader extends StatelessWidget {
  const AgentsSectionHeader({
    super.key,
    required this.label,
    this.expanded,
    this.onToggle,
    this.trailing,
  });

  final String label;
  final bool? expanded;
  final VoidCallback? onToggle;
  final Widget? trailing;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final row = Padding(
      padding: const EdgeInsets.fromLTRB(
        kAgentsPagePadding,
        16,
        kAgentsPagePadding,
        6,
      ),
      child: LayoutBuilder(
        builder: (context, constraints) {
          return Row(
            children: [
              // The label shares what the trailing buttons leave (never pushing them off the
              // row at 360 dp) and keeps most of it before the rule line.
              Flexible(
                flex: 4,
                child: ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 480),
                  child: Text(
                    label,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 12,
                      fontWeight: FontWeight.w500,
                      color: p.tertiary,
                    ),
                  ),
                ),
              ),
              const SizedBox(width: 10),
              Expanded(child: Container(height: 1, color: p.border)),
              if (trailing != null) ...[const SizedBox(width: 8), trailing!],
              if (expanded != null) ...[
                const SizedBox(width: 8),
                AnimatedRotation(
                  turns: expanded! ? 0.5 : 0,
                  duration: const Duration(milliseconds: 150),
                  child: Icon(Icons.expand_more, size: 16, color: p.muted),
                ),
              ],
            ],
          );
        },
      ),
    );
    if (onToggle == null) return row;
    return InkWell(onTap: onToggle, child: row);
  }
}

/// Bordered card used in the feed and on the home screen (T3 `rounded-[20px] border bg-card-alt`).
class AgentsCard extends StatelessWidget {
  const AgentsCard({
    super.key,
    required this.child,
    this.padding = const EdgeInsets.all(16),
    this.color,
    this.borderColor,
  });

  final Widget child;
  final EdgeInsetsGeometry padding;
  final Color? color;
  final Color? borderColor;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Container(
      padding: padding,
      decoration: BoxDecoration(
        color: color ?? p.card,
        borderRadius: BorderRadius.circular(kAgentsCardRadius),
        border: Border.all(color: borderColor ?? p.border),
      ),
      child: child,
    );
  }
}

/// Short relative time, as in T3's thread rows: `now`, `5m`, `3h`, `2d`, `4w`.
String agentsRelativeTime(DateTime? at, DateTime now) {
  if (at == null) return '';
  final d = now.difference(at);
  if (d.inSeconds < 45) return 'now';
  if (d.inMinutes < 60) return '${d.inMinutes.clamp(1, 59)}m';
  if (d.inHours < 24) return '${d.inHours}h';
  if (d.inDays < 7) return '${d.inDays}d';
  if (d.inDays < 60) return '${d.inDays ~/ 7}w';
  return '${at.year}-${at.month.toString().padLeft(2, '0')}-${at.day.toString().padLeft(2, '0')}';
}

/// Countdown until [at], for usage resets: `resets in 2h 05m`, `resets in 3d 4h`.
String agentsResetLabel(DateTime? at, DateTime now) {
  if (at == null) return 'reset time unknown';
  final d = at.difference(now);
  if (d.inSeconds <= 0) return 'resets now';
  if (d.inDays >= 1) return 'resets in ${d.inDays}d ${d.inHours % 24}h';
  if (d.inHours >= 1) {
    return 'resets in ${d.inHours}h ${(d.inMinutes % 60).toString().padLeft(2, '0')}m';
  }
  return 'resets in ${d.inMinutes.clamp(1, 59)}m';
}

/// Elapsed time for running work: `12s`, `3m 04s`, `1h 02m`.
String agentsElapsed(Duration d) {
  if (d.isNegative) return '0s';
  if (d.inHours >= 1) {
    return '${d.inHours}h ${(d.inMinutes % 60).toString().padLeft(2, '0')}m';
  }
  if (d.inMinutes >= 1) {
    return '${d.inMinutes}m ${(d.inSeconds % 60).toString().padLeft(2, '0')}s';
  }
  return '${d.inSeconds}s';
}

/// Message for an error thrown by a backend or directory.
String agentsErrorText(Object error) => plainError(error);

/// A limit window's short label for the small bars: "5h", "wk", "mo", and for agents with
/// several model groups (Antigravity) the group as well: "wk Gem", "5h other".
String agentsWindowLabel(String w) {
  final parts = w.split('·');
  final base = switch (parts.first.trim()) {
    'week' || 'weekly' || '7d' => 'wk',
    'month' || 'monthly' => 'mo',
    'day' || 'daily' => 'day',
    final b => b.length > 4 ? b.substring(0, 4) : b,
  };
  if (parts.length < 2) return base;
  final group = parts.last.trim().split(' ').first;
  final short = group == 'Gemini'
      ? 'Gem'
      : (group.length > 5 ? group.substring(0, 5) : group);
  return '$base $short';
}

/// A draggable divider between two panes (mouse: the resize cursor). [onDrag] gets the
/// movement along [axis] (horizontal: between side-by-side panes; vertical: between stacked
/// ones); [onDragEnd] is the time to save the new size.
class PaneResizeHandle extends StatefulWidget {
  const PaneResizeHandle({
    super.key,
    required this.onDrag,
    this.onDragEnd,
    required this.color,
    this.axis = Axis.horizontal,
  });

  final Axis axis;
  final ValueChanged<double> onDrag;
  final VoidCallback? onDragEnd;
  final Color color;

  @override
  State<PaneResizeHandle> createState() => _PaneResizeHandleState();
}

class _PaneResizeHandleState extends State<PaneResizeHandle> {
  bool _hot = false;

  @override
  Widget build(BuildContext context) {
    final accent = Theme.of(context).colorScheme.primary;
    final across = widget.axis == Axis.horizontal;
    void start(DragStartDetails _) => setState(() => _hot = true);
    void end(DragEndDetails _) {
      setState(() => _hot = false);
      widget.onDragEnd?.call();
    }

    final line = AnimatedContainer(
      duration: const Duration(milliseconds: 120),
      width: across ? (_hot ? 3 : 1) : null,
      height: across ? null : (_hot ? 3 : 1),
      color: _hot ? accent : widget.color,
    );
    return MouseRegion(
      cursor: across
          ? SystemMouseCursors.resizeColumn
          : SystemMouseCursors.resizeRow,
      onEnter: (_) => setState(() => _hot = true),
      onExit: (_) => setState(() => _hot = false),
      child: GestureDetector(
        behavior: HitTestBehavior.translucent,
        onHorizontalDragStart: across ? start : null,
        onHorizontalDragUpdate: across
            ? (d) => widget.onDrag(d.delta.dx)
            : null,
        onHorizontalDragEnd: across ? end : null,
        onVerticalDragStart: across ? null : start,
        onVerticalDragUpdate: across ? null : (d) => widget.onDrag(d.delta.dy),
        onVerticalDragEnd: across ? null : end,
        child: SizedBox(
          width: across ? 9 : double.infinity,
          height: across ? null : 9,
          child: Center(child: line),
        ),
      ),
    );
  }
}

/// The search box of the Projects and Agents tabs: a dense field with a clear button. Typing
/// filters at once; the owner's keyboard choice (Covey's or the system's) applies as in every
/// text box.
class AgentsSearchField extends StatefulWidget {
  const AgentsSearchField({
    super.key,
    required this.onChanged,
    this.hint = 'Search',
  });

  final ValueChanged<String> onChanged;
  final String hint;

  @override
  State<AgentsSearchField> createState() => _AgentsSearchFieldState();
}

class _AgentsSearchFieldState extends State<AgentsSearchField> {
  final _text = TextEditingController();

  @override
  void dispose() {
    _text.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return SizedBox(
      height: 40,
      child: TextField(
        controller: _text,
        onChanged: (v) {
          setState(() {});
          widget.onChanged(v);
        },
        textInputAction: TextInputAction.search,
        style: const TextStyle(fontSize: 14),
        decoration: InputDecoration(
          isDense: true,
          hintText: widget.hint,
          prefixIcon: Icon(Icons.search, size: 18, color: p.muted),
          prefixIconConstraints: const BoxConstraints(minWidth: 36),
          suffixIcon: _text.text.isEmpty
              ? null
              : IconButton(
                  tooltip: 'Clear',
                  iconSize: 18,
                  icon: const Icon(Icons.close),
                  onPressed: () {
                    _text.clear();
                    setState(() {});
                    widget.onChanged('');
                  },
                ),
          contentPadding: const EdgeInsets.symmetric(vertical: 8),
          filled: true,
          fillColor: p.subtle.withValues(alpha: 0.5),
          border: OutlineInputBorder(
            borderRadius: BorderRadius.circular(20),
            borderSide: BorderSide.none,
          ),
        ),
      ),
    );
  }
}
