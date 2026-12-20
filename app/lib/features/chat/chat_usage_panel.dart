/// A chat's usage at a glance: context used up to the agent's auto-compact point, each limit window with its reset, tokens and cost (the wide sidebar's panel), and the small numbered rings of the chat header.
library;

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_controls.dart' show chatLeftColor, chatWindowTitle;
import 'provider_mark.dart';

/// Token counts the way the agents' CLIs print them: 980, 9.6k, 94.2k, 367k, 1.2M.
String chatTokens(num n) {
  String one(double v) {
    final s = v.toStringAsFixed(1);
    return s.endsWith('.0') ? s.substring(0, s.length - 2) : s;
  }

  if (n >= 1e6) return '${one(n / 1e6)}M';
  if (n >= 1e5) return '${(n / 1e3).round()}k';
  if (n >= 1e3) return '${one(n / 1e3)}k';
  return '${n.round()}';
}

/// A chat's tokens in one line, in its agent's own terms: Claude Code's `/cost` (input,
/// output, cache read, cache write), Codex's "Token usage" (total, input + cached, output and
/// reasoning) and the input, cached and output of Gemini-style ACP agents.
String chatTokenLine(Map info) {
  final usage = info['usage'] is Map ? info['usage'] as Map : const {};
  double n(String k) => (usage[k] as num?)?.toDouble() ?? 0;
  final input = n('input_tokens');
  final read = n('cache_read_tokens');
  final write = n('cache_write_tokens');
  final output = n('output_tokens');
  final reasoning = n('reasoning_tokens');
  final cost = n('cost_usd');
  final fresh = (input - read - write).clamp(0, double.infinity).toDouble();
  final provider = '${info['provider'] ?? ''}';
  final dollars = cost <= 0
      ? null
      : '\$${cost < 1 ? cost.toStringAsFixed(3) : cost.toStringAsFixed(2)}';
  if (input <= 0 && output <= 0) return dollars ?? '';
  if (provider == 'claude' || provider == 'claude-acp') {
    return [
      '${chatTokens(fresh)} in',
      '${chatTokens(output)} out',
      if (read > 0) '${chatTokens(read)} cache read',
      if (write > 0) '${chatTokens(write)} cache write',
      ?dollars,
    ].join(' · ');
  }
  if (provider == 'codex') {
    // Codex's total leaves out cached input (its blended total).
    return [
      'total ${chatTokens(input - read + output)}',
      'in ${chatTokens(input - read)}${read > 0 ? ' (+${chatTokens(read)} cached)' : ''}',
      'out ${chatTokens(output)}${reasoning > 0 ? ' (reasoning ${chatTokens(reasoning)})' : ''}',
      ?dollars,
    ].join(' · ');
  }
  return [
    'in ${chatTokens(input)}',
    if (read > 0)
      'cached ${chatTokens(read)} (${(read * 100 / input).round()}%)',
    'out ${chatTokens(output)}',
    ?dollars,
  ].join(' · ');
}

/// How long the chat's agent has worked: its ended turns and the running one.
Duration chatWorked(Map info, [DateTime? now]) {
  final done = (info['worked_ms'] as num?)?.toInt() ?? 0;
  final started = (info['turn_started'] as num?)?.toInt() ?? 0;
  final running = started > 0
      ? (now ?? DateTime.now()).millisecondsSinceEpoch - started
      : 0;
  return Duration(milliseconds: done + (running > 0 ? running : 0));
}

/// A duration as the CLIs print it: 45s, 4m 20s, 1h 12m.
String chatDuration(Duration d) {
  if (d.inHours > 0) return '${d.inHours}h ${d.inMinutes % 60}m';
  if (d.inMinutes > 0) return '${d.inMinutes}m ${d.inSeconds % 60}s';
  return '${d.inSeconds}s';
}

/// A chat's limit windows, the same figures as the Usage screen and the Limits list: its
/// sign-in's readout ([fallback], the device's `/quota`), and the readout the agent keeps
/// sending with the chat (`account_limits`, newer), with what the chat itself reported only
/// for windows the readout lacks.
List<Map> chatLimitsOf(Map info, [List<Map> fallback = const []]) {
  final byWindow = <String, Map>{};
  void add(Object? list) {
    for (final l in list is List ? list : const []) {
      if (l is Map) byWindow['${l['window'] ?? ''}'] = l;
    }
  }

  add(info['limits']);
  add(fallback);
  add(info['account_limits']);
  return byWindow.values.toList();
}

/// Limits for the model shown in the composer. Account details show every bucket.
/// Keep the model groups in sync with agentchat.LimitAppliesToModel for terminal chats.
List<Map> chatModelLimits(Map info, List<Map> limits) {
  final resolved = '${info['resolved_model'] ?? ''}'.trim();
  final model = (resolved.isEmpty ? '${info['model'] ?? ''}' : resolved)
      .trim()
      .toLowerCase();
  return limits.where((limit) {
    final window = '${limit['window'] ?? ''}';
    final separator = window.indexOf('·');
    if (separator < 0) return true;
    final group = window.substring(separator + 1).trim().toLowerCase();
    if (model.isEmpty || model == 'default') return group.isEmpty;
    if (group == 'other models') {
      return !model.contains('gemini') && !model.contains('argon');
    }
    return model.contains(group);
  }).toList();
}

/// Where the chat's context counts as full: the agent's own auto-compact point (Claude Code
/// compacts 1M-token models at 400k), else the model's window.
double chatContextLimit(Map? usage) {
  final at = (usage?['context_compact_at'] as num?)?.toDouble() ?? 0;
  return at > 0 ? at : (usage?['context_size'] as num?)?.toDouble() ?? 0;
}

/// How much of the context is used up to [chatContextLimit], 0–100 (Claude Code and Codex
/// count it to their auto-compact point: 360k of 400k is 90%).
double chatContextUsed(Map? usage) {
  final limit = chatContextLimit(usage);
  if (limit <= 0) return 0;
  final used = (usage?['context_used'] as num?)?.toDouble() ?? 0;
  return (used * 100 / limit).clamp(0.0, 100.0).toDouble();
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

/// One part of [UsagePill]: a tiny ring and its words.
class UsagePillPart {
  const UsagePillPart({
    required this.fill,
    required this.text,
    required this.color,
    this.key,
  });

  /// How much of the ring is drawn, 0–100.
  final double fill;
  final String text;
  final Color color;
  final Key? key;
}

/// The chat header's usage as one small button: context used up to the auto-compact point,
/// then what each limit window has left, each with a tiny ring.
class UsagePill extends StatelessWidget {
  const UsagePill({super.key, required this.parts, this.trailing, this.onTap});

  final List<UsagePillPart> parts;

  /// Shown after the rings (a "Sign in" word when the sign-in is signed out).
  final Widget? trailing;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final style = TextStyle(
      fontSize: 11,
      height: 1,
      fontWeight: FontWeight.w600,
      color: p.foreground,
      fontFeatures: const [FontFeature.tabularFigures()],
    );
    final children = <Widget>[
      for (final part in parts)
        Row(
          key: part.key,
          mainAxisSize: MainAxisSize.min,
          children: [
            SizedBox.square(
              dimension: 12,
              child: CustomPaint(
                painter: _RingPainter(
                  fraction: (part.fill / 100).clamp(0.0, 1.0),
                  color: part.color,
                  track: p.subtle,
                  stroke: 2.2,
                ),
              ),
            ),
            const SizedBox(width: 3),
            Text(part.text, maxLines: 1, style: style),
          ],
        ),
      ?trailing,
    ];
    return Material(
      color: Colors.transparent,
      shape: StadiumBorder(side: BorderSide(color: p.border)),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 5),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              for (final (i, c) in children.indexed) ...[
                if (i > 0) const SizedBox(width: 6),
                c,
              ],
            ],
          ),
        ),
      ),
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
    final cost = n('cost_usd');
    final limit = chatContextLimit(usage);
    final now = DateTime.now();
    final worked = chatWorked(info, now);
    if (size <= 0 &&
        limits.isEmpty &&
        input <= 0 &&
        cost <= 0 &&
        worked.inSeconds < 1) {
      return const SizedBox.shrink();
    }
    final small = TextStyle(fontSize: 11, color: p.muted);
    Widget meter(
      String label,
      double left,
      String trailing, {
      Key? key,
      bool fillUsed = false,
    }) {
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
                  value: ((fillUsed ? 100 - left : left) / 100).clamp(0.0, 1.0),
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

    final tokens = chatTokenLine(info);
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
                if (worked.inSeconds >= 1)
                  Tooltip(
                    message: 'How long the agent has worked in this chat',
                    child: Text(
                      key: const ValueKey('chat-usage-panel-worked'),
                      '⏱ ${chatDuration(worked)}',
                      style: small.copyWith(
                        fontFeatures: const [FontFeature.tabularFigures()],
                      ),
                    ),
                  ),
              ],
            ),
            if (size > 0)
              meter(
                'Context',
                100 - chatContextUsed(usage),
                // Up to the auto-compact point when the agent has one (the Usage sheet
                // says so in words).
                '${chatContextUsed(usage).round()}% used · ${chatTokens(used)} / ${chatTokens(limit)}',
                key: const ValueKey('chat-usage-panel-context'),
                fillUsed: true,
              ),
            for (final l in limits)
              meter(
                chatWindowTitle('${l['window'] ?? ''}'),
                (100 - ((l['used_percent'] as num?)?.toDouble() ?? 0))
                    .clamp(0.0, 100.0)
                    .toDouble(),
                [
                  '${((l['used_percent'] as num?)?.toDouble() ?? 0).clamp(0, 100).round()}% used',
                  if (((l['resets_at'] as num?) ?? 0) > 0)
                    agentsResetLabel(
                      DateTime.fromMillisecondsSinceEpoch(
                        (l['resets_at'] as num).toInt() * 1000,
                      ),
                      now,
                    ).replaceFirst('resets in ', '↻ '),
                ].join(' · '),
                key: ValueKey('chat-usage-panel-${l['window']}'),
                fillUsed: true,
              ),
            if (tokens.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 5),
                child: Text(
                  tokens,
                  key: const ValueKey('chat-usage-panel-tokens'),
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
