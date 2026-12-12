/// A chat's usage at a glance: context used up to the agent's auto-compact point, each limit window with its reset, tokens and cost (the wide sidebar's panel), and the small numbered rings of the chat header.
library;

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_controls.dart' show chatLeftColor, chatWindowTitle;
import 'provider_mark.dart';

/// Token counts as 980, 34k, 1.2M.
String chatTokens(num n) => n >= 1e6
    ? '${(n / 1e6).toStringAsFixed(1)}M'
    : n >= 1e3
    ? '${(n / 1e3).round()}k'
    : '${n.round()}';

/// A chat's limit windows: its sign-in's last readout ([fallback], then the one the agent
/// sends with the chat) with what the chat itself reported on top, one per window.
List<Map> chatLimitsOf(Map info, [List<Map> fallback = const []]) {
  final byWindow = <String, Map>{};
  void add(Object? list) {
    for (final l in list is List ? list : const []) {
      if (l is Map) byWindow['${l['window'] ?? ''}'] = l;
    }
  }

  add(fallback);
  add(info['account_limits']);
  add(info['limits']);
  return byWindow.values.toList();
}

/// Where the chat's context counts as full: the agent's own auto-compact point (Claude Code
/// compacts 1M-token models at 400k), else the model's window.
double chatContextLimit(Map? usage) {
  final at = (usage?['context_compact_at'] as num?)?.toDouble() ?? 0;
  return at > 0 ? at : (usage?['context_size'] as num?)?.toDouble() ?? 0;
}

/// What a limit window has left, 0–100.
double chatLimitLeft(Map l) =>
    (100 - ((l['used_percent'] as num?)?.toDouble() ?? 0))
        .clamp(0.0, 100.0)
        .toDouble();

/// A small ring with a number inside and a word under it: the arc is what is left.
class UsageRing extends StatelessWidget {
  const UsageRing({
    super.key,
    required this.left,
    required this.label,
    required this.caption,
    required this.color,
    this.size = 24,
  });

  /// What is left, 0–100: the arc's length.
  final double left;

  /// The number inside.
  final String label;

  /// The word under the ring (5h, wk, ctx).
  final String caption;
  final Color color;
  final double size;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        SizedBox.square(
          dimension: size,
          child: CustomPaint(
            painter: _RingPainter(
              fraction: (left / 100).clamp(0.0, 1.0),
              color: color,
              track: p.subtle,
              stroke: size / 9,
            ),
            child: Center(
              child: Text(
                label,
                maxLines: 1,
                style: TextStyle(
                  fontSize: label.length > 2 ? size * 0.34 : size * 0.4,
                  height: 1,
                  fontWeight: FontWeight.w700,
                  color: p.foreground,
                  fontFeatures: const [FontFeature.tabularFigures()],
                ),
              ),
            ),
          ),
        ),
        const SizedBox(height: 2),
        Text(
          caption,
          maxLines: 1,
          style: TextStyle(
            fontSize: 9,
            height: 1,
            fontWeight: FontWeight.w600,
            color: p.muted,
          ),
        ),
      ],
    );
  }
}

class _RingPainter extends CustomPainter {
  _RingPainter({
    required this.fraction,
    required this.color,
    required this.track,
    required this.stroke,
  });

  final double fraction;
  final Color color;
  final Color track;
  final double stroke;

  @override
  void paint(Canvas canvas, Size size) {
    final rect = (Offset.zero & size).deflate(stroke / 2);
    final pen = Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = stroke
      ..strokeCap = StrokeCap.round;
    canvas.drawArc(rect, 0, 6.283185307, false, pen..color = track);
    if (fraction > 0) {
      canvas.drawArc(
        rect,
        -1.5707963,
        6.283185307 * fraction,
        false,
        pen..color = color,
      );
    }
  }

  @override
  bool shouldRepaint(_RingPainter old) =>
      old.fraction != fraction ||
      old.color != color ||
      old.track != track ||
      old.stroke != stroke;
}

/// The open chat's usage, compact, for the bottom of the wide sidebar.
class ChatUsagePanel extends StatelessWidget {
  const ChatUsagePanel({
    super.key,
    required this.info,
    this.limits = const [],
    this.onOpen,
    this.title = 'Usage',
  });

  final Map info;

  /// The first word of the panel's heading.
  final String title;

  /// The sign-in's limit windows (the chat's own, else its device's readout).
  final List<Map> limits;

  /// Opens the full Usage sheet.
  final VoidCallback? onOpen;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final usage = info['usage'] is Map ? info['usage'] as Map : const {};
    double n(String k) => (usage[k] as num?)?.toDouble() ?? 0;
    final size = n('context_size');
    final used = n('context_used');
    final input = n('input_tokens');
    final read = n('cache_read_tokens');
    final output = n('output_tokens');
    final cost = n('cost_usd');
    final limit = chatContextLimit(usage);
    final now = DateTime.now();
    if (size <= 0 && limits.isEmpty && input <= 0 && cost <= 0) {
      return const SizedBox.shrink();
    }
    final small = TextStyle(fontSize: 11, color: p.muted);
    Widget meter(String label, double left, String trailing, {Key? key}) {
      final color = chatLeftColor(p, left);
      return Padding(
        key: key,
        padding: const EdgeInsets.only(top: 5),
        child: Row(
          children: [
            SizedBox(
              width: 58,
              child: Text(
                label,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11, color: p.foreground),
              ),
            ),
            Expanded(
              flex: 2,
              child: ClipRRect(
                borderRadius: BorderRadius.circular(99),
                child: LinearProgressIndicator(
                  value: (left / 100).clamp(0.0, 1.0),
                  minHeight: 4,
                  color: color,
                  backgroundColor: p.subtle,
                ),
              ),
            ),
            const SizedBox(width: 8),
            Expanded(
              flex: 3,
              child: Text(
                trailing,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: small.copyWith(
                  fontFeatures: const [FontFeature.tabularFigures()],
                ),
              ),
            ),
          ],
        ),
      );
    }

    final tokens = [
      if (input > 0)
        'in ${chatTokens(input)}${read > 0 ? ' (${(read * 100 / input).round()}% cached)' : ''}',
      if (output > 0) 'out ${chatTokens(output)}',
      if (cost > 0)
        'US\$${cost < 1 ? cost.toStringAsFixed(3) : cost.toStringAsFixed(2)}',
    ];
    return InkWell(
      key: const ValueKey('chat-usage-panel'),
      onTap: onOpen,
      child: Container(
        width: double.infinity,
        padding: const EdgeInsets.fromLTRB(14, 8, 8, 8),
        decoration: BoxDecoration(
          border: Border(top: BorderSide(color: p.border)),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            Row(
              children: [
                ProviderMark(providerId: '${info['provider'] ?? ''}', size: 13),
                const SizedBox(width: 6),
                Expanded(
                  child: Text(
                    [
                      title,
                      if ('${info['account'] ?? ''}'.isNotEmpty)
                        '${info['account']}',
                    ].join(' · '),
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
            ),
            if (size > 0)
              meter(
                'Context',
                100 - used * 100 / limit,
                // Up to the auto-compact point when the agent has one (the Usage sheet
                // says so in words).
                '${chatTokens(used)} / ${chatTokens(limit)}',
                key: const ValueKey('chat-usage-panel-context'),
              ),
            for (final l in limits)
              meter(
                chatWindowTitle('${l['window'] ?? ''}'),
                (100 - ((l['used_percent'] as num?)?.toDouble() ?? 0))
                    .clamp(0.0, 100.0)
                    .toDouble(),
                [
                  '${(100 - ((l['used_percent'] as num?)?.toDouble() ?? 0)).clamp(0, 100).round()}% left',
                  if (((l['resets_at'] as num?) ?? 0) > 0)
                    agentsResetLabel(
                      DateTime.fromMillisecondsSinceEpoch(
                        (l['resets_at'] as num).toInt() * 1000,
                      ),
                      now,
                    ).replaceFirst('resets in ', '↻ '),
                ].join(' · '),
                key: ValueKey('chat-usage-panel-${l['window']}'),
              ),
            if (tokens.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 5),
                child: Text(
                  tokens.join(' · '),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: small,
                ),
              ),
          ],
        ),
      ),
    );
  }
}
