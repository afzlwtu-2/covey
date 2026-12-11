/// New chat's agent picker: a compact tile per sign-in with its 5-hour and weekly limits; tap picks agents in order (the first is first in line), long press, right click or the menu makes one first or the fallback.
library;

import 'package:material_ui/material_ui.dart';

import 'accounts_screen.dart' show SigninNeeded;
import 'agents_style.dart';
import 'provider_mark.dart';

/// One sign-in a chat can run on: {provider, account, name}.
typedef AgentTarget = Map<String, dynamic>;

bool sameTarget(Map a, Map b) =>
    a['provider'] == b['provider'] && '${a['account']}' == '${b['account']}';

class AgentTiles extends StatelessWidget {
  const AgentTiles({
    super.key,
    required this.targets,
    required this.order,
    required this.fallback,
    required this.onChanged,
    this.quotas = const [],
    this.active = const [],
    this.unavailable = const [],
    this.onSignIn,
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

  /// Sign-ins aisw has active.
  final List<AgentTarget> active;

  /// Names of agents that are not installed.
  final List<String> unavailable;

  List<Map> _limits(AgentTarget t) {
    for (final q in quotas) {
      if (q['provider'] == t['provider'] &&
          '${q['account'] ?? ''}' == '${t['account']}') {
        return [
          for (final l in (q['limits'] as List?) ?? const [])
            if (l is Map) l,
        ];
      }
    }
    return const [];
  }

  Map<String, dynamic>? _signedOut(AgentTarget t) {
    for (final q in quotas) {
      if (q['provider'] == t['provider'] &&
          '${q['account'] ?? ''}' == '${t['account']}' &&
          q['signin'] == true) {
        return q;
      }
    }
    return null;
  }

  String? _quotaNote(AgentTarget t) {
    for (final q in quotas) {
      if (q['provider'] == t['provider'] &&
          '${q['account'] ?? ''}' == '${t['account']}') {
        final e = '${q['error'] ?? q['text'] ?? ''}'.trim();
        return e.isEmpty ? null : e.split('\n').first;
      }
    }
    return null;
  }

  void _tap(AgentTarget t) {
    final o = [...order];
    var f = fallback;
    if (f != null && sameTarget(f, t)) {
      f = null;
    } else if (o.any((x) => sameTarget(x, t))) {
      o.removeWhere((x) => sameTarget(x, t));
    } else {
      o.add(t);
    }
    onChanged(o, f);
  }

  void _apply(AgentTarget t, String action) {
    final o = [...order]..removeWhere((x) => sameTarget(x, t));
    var f = fallback;
    if (f != null && sameTarget(f, t)) f = null;
    switch (action) {
      case 'first':
        o.insert(0, t);
      case 'fallback':
        f = t;
      case 'remove':
        break;
    }
    onChanged(o, f);
  }

  Future<void> _menu(BuildContext context, AgentTarget t, Offset at) async {
    final picked = order.any((x) => sameTarget(x, t));
    final isFallback = fallback != null && sameTarget(fallback!, t);
    final overlay = Overlay.of(context).context.findRenderObject() as RenderBox;
    final v = await showMenu<String>(
      context: context,
      position: RelativeRect.fromRect(
        at & const Size(1, 1),
        Offset.zero & overlay.size,
      ),
      items: [
        if (order.isEmpty || !sameTarget(order.first, t))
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
      ],
    );
    if (v != null) _apply(t, v);
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return LayoutBuilder(
      builder: (context, c) {
        final columns = c.maxWidth >= 620 ? 3 : 2;
        const gap = 6.0;
        final width = (c.maxWidth - gap * (columns - 1)) / columns;
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Wrap(
              spacing: gap,
              runSpacing: gap,
              children: [
                for (final t in targets)
                  SizedBox(
                    width: width,
                    // The tile's own context places its menu next to it.
                    child: Builder(builder: (tc) => _tile(tc, p, t)),
                  ),
              ],
            ),
            if (unavailable.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Text(
                  'Not installed: ${unavailable.join(', ')}',
                  style: TextStyle(fontSize: 11, color: p.tertiary),
                ),
              ),
            // With nothing installed there is nothing to tap yet.
            if (targets.isNotEmpty)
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
    String name(AgentTarget t) => '${t['name']}';
    if (order.isEmpty && fallback == null) {
      return 'Tap the agents to use, in order. Long press, right click or ⋮ for first in line or fallback.';
    }
    if (order.length == 1 && fallback == null) {
      return '${name(order.first)}. Tap more agents to take over at its limits.';
    }
    return [
      if (order.isNotEmpty)
        'In line: ${[for (final (i, t) in order.indexed) '${i + 1}. ${name(t)}'].join(' → ')}',
      if (fallback != null) 'fallback: ${name(fallback!)}',
    ].join(' · ');
  }

  Widget _tile(BuildContext context, AgentsPalette p, AgentTarget t) {
    final id = '${t['provider']}';
    final acct = '${t['account']}';
    final position = order.indexWhere((x) => sameTarget(x, t));
    final isFallback = fallback != null && sameTarget(fallback!, t);
    final selected = position >= 0 || isFallback;
    final isActive = active.any((a) => sameTarget(a, t));
    final limits = _limits(t);
    final dark = Theme.of(context).brightness == Brightness.dark;
    final accent = providerColor(id, dark: dark);
    final key = acct.isEmpty
        ? 'new-chat-agent-$id'
        : 'new-chat-agent-$id-$acct';
    final name = '${t['name']}';
    final dot = name.indexOf(' · ');
    final title = dot < 0 ? name : name.substring(dot + 3);
    final subtitle = dot < 0 ? '' : name.substring(0, dot);
    final note = limits.isEmpty ? _quotaNote(t) : null;
    return Material(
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
      child: GestureDetector(
        // Right click (mouse) opens the same menu as a long press (touch).
        onSecondaryTapUp: (d) => _menu(context, t, d.globalPosition),
        child: InkWell(
          key: ValueKey(key),
          mouseCursor: SystemMouseCursors.click,
          onTap: () => _tap(t),
          onLongPress: () {
            final box = context.findRenderObject() as RenderBox?;
            final at = box == null
                ? Offset.zero
                : box.localToGlobal(box.size.center(Offset.zero));
            _menu(context, t, at);
          },
          child: Padding(
            padding: const EdgeInsets.fromLTRB(10, 7, 2, 8),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              mainAxisSize: MainAxisSize.min,
              children: [
                Row(
                  children: [
                    ProviderMark(providerId: id, size: 16),
                    const SizedBox(width: 6),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text.rich(
                            TextSpan(
                              text: title,
                              children: [
                                if (isActive)
                                  TextSpan(
                                    text: ' ●',
                                    style: TextStyle(
                                      color: p.success,
                                      fontSize: 9,
                                    ),
                                  ),
                              ],
                            ),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              fontSize: 13,
                              fontWeight: FontWeight.w600,
                              color: p.foreground,
                            ),
                          ),
                          if (subtitle.isNotEmpty)
                            Text(
                              subtitle,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(fontSize: 10, color: p.muted),
                            ),
                        ],
                      ),
                    ),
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
                              : box.localToGlobal(
                                  box.size.topRight(Offset.zero),
                                );
                          _menu(context, t, at);
                        },
                      ),
                    ),
                  ],
                ),
                const SizedBox(height: 5),
                Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: _signedOut(t) != null && onSignIn != null
                      ? Align(
                          alignment: Alignment.centerLeft,
                          child: SigninNeeded(
                            key: ValueKey(
                              'tile-signin-${t['provider']}-${t['account']}',
                            ),
                            dense: true,
                            detail: '${_signedOut(t)!['error'] ?? ''}',
                            onSignIn: () => onSignIn!(_signedOut(t)!),
                          ),
                        )
                      : limits.isEmpty
                      ? Text(
                          note ?? 'No usage limits reported',
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 10, color: p.tertiary),
                        )
                      : Row(
                          children: [
                            for (final (i, l) in _two(limits).indexed) ...[
                              if (i > 0) const SizedBox(width: 8),
                              Expanded(child: _bar(p, l)),
                            ],
                          ],
                        ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  /// The 5-hour and weekly windows, else the two tightest.
  static List<Map> _two(List<Map> limits) {
    final five = limits.where((l) => '${l['window']}'.startsWith('5h'));
    final week = limits.where((l) => '${l['window']}'.startsWith('week'));
    Map? tightest(Iterable<Map> ls) => ls.isEmpty
        ? null
        : ls.reduce(
            (a, b) =>
                ((a['used_percent'] as num?) ?? 0) >=
                    ((b['used_percent'] as num?) ?? 0)
                ? a
                : b,
          );
    final out = [?tightest(five), ?tightest(week)];
    if (out.length < 2) {
      for (final l
          in [...limits]..sort(
            (a, b) => ((b['used_percent'] as num?) ?? 0).compareTo(
              (a['used_percent'] as num?) ?? 0,
            ),
          )) {
        if (out.length >= 2) break;
        if (!out.contains(l)) out.add(l);
      }
    }
    return out;
  }

  Widget _bar(AgentsPalette p, Map l) {
    final used = ((l['used_percent'] as num?)?.toDouble() ?? 0)
        .clamp(0, 100)
        .toDouble();
    final color = used >= 90 ? p.danger : (used >= 70 ? p.warning : p.success);
    return Row(
      children: [
        Text(
          agentsWindowLabel('${l['window']}'),
          style: TextStyle(fontSize: 10, color: p.muted),
        ),
        const SizedBox(width: 3),
        Expanded(
          child: ClipRRect(
            borderRadius: BorderRadius.circular(99),
            child: LinearProgressIndicator(
              value: ((100 - used) / 100).clamp(0.0, 1.0),
              minHeight: 4,
              color: color,
              backgroundColor: p.subtle,
            ),
          ),
        ),
        const SizedBox(width: 3),
        Text(
          '${(100 - used).round()}%',
          style: TextStyle(fontSize: 10, color: p.muted),
        ),
      ],
    );
  }
}
