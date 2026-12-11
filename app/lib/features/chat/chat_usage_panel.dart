/// A chat's usage at a glance: context used of the model's window, each limit window with its reset, tokens and cost (the wide sidebar's panel), and the compaction settings (before the next message, or automatically when the context fills).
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

/// Whether the chat's agent compacts its context on /compact.
bool chatCanCompact(Map info) {
  final provider = '${info['provider'] ?? ''}';
  if (provider == 'claude' || provider == 'codex') return true;
  return ((info['commands'] as List?) ?? const []).any(
    (c) => c is Map && c['name'] == 'compact',
  );
}

/// The automatic compaction choices: percentage of the context used (0: the agent's own rule).
const chatCompactChoices = [
  (0, 'Agent default'),
  (97, '3% left'),
  (90, '10% left'),
  (80, '20% left'),
];

/// The open chat's usage, compact, for the bottom of the wide sidebar.
class ChatUsagePanel extends StatelessWidget {
  const ChatUsagePanel({
    super.key,
    required this.info,
    this.limits = const [],
    this.onOpen,
    this.onCompactNext,
  });

  final Map info;

  /// The sign-in's limit windows (the chat's own, else its device's readout).
  final List<Map> limits;

  /// Opens the full Usage sheet.
  final VoidCallback? onOpen;

  /// Turns "compact before the next message" on or off.
  final void Function(bool on)? onCompactNext;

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
    final compactAt = (info['compact_at'] as num?)?.toInt() ?? 0;
    final compactNext = info['compact_next'] == true;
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
                      'Usage',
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
                if (onCompactNext != null && chatCanCompact(info))
                  IconButton(
                    key: const ValueKey('chat-usage-compact-next'),
                    visualDensity: VisualDensity.compact,
                    iconSize: 16,
                    isSelected: compactNext,
                    color: compactNext ? p.primary : p.muted,
                    tooltip: compactNext
                        ? 'Compacts before your next message (tap to cancel)'
                        : 'Compact the context before your next message',
                    onPressed: () => onCompactNext!(!compactNext),
                    icon: const Icon(Icons.compress),
                  ),
              ],
            ),
            if (size > 0)
              meter(
                'Context',
                100 - used * 100 / size,
                '${chatTokens(used)} / ${chatTokens(size)}'
                    '${compactAt > 0 ? ' · compacts at $compactAt%' : ''}',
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

/// Compaction settings in the Usage sheet: once before the next message, or automatically.
class CompactControls extends StatefulWidget {
  const CompactControls({
    super.key,
    required this.info,
    required this.onConfigure,
  });

  final Map info;
  final Future<void> Function(Map<String, dynamic> change) onConfigure;

  @override
  State<CompactControls> createState() => _CompactControlsState();
}

class _CompactControlsState extends State<CompactControls> {
  late bool next = widget.info['compact_next'] == true;
  late int at = (widget.info['compact_at'] as num?)?.toInt() ?? 0;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    if (!chatCanCompact(widget.info)) return const SizedBox.shrink();
    final usage = widget.info['usage'] is Map
        ? widget.info['usage'] as Map
        : const {};
    final size = (usage['context_size'] as num?)?.toDouble() ?? 0;
    final used = (usage['context_used'] as num?)?.toDouble() ?? 0;
    final pct = size > 0 ? used * 100 / size : null;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 14, 20, 2),
          child: Text(
            'Compaction',
            style: TextStyle(
              fontSize: 12,
              fontWeight: FontWeight.w600,
              color: p.muted,
            ),
          ),
        ),
        SwitchListTile(
          key: const ValueKey('compact-next'),
          dense: true,
          contentPadding: const EdgeInsets.symmetric(horizontal: 20),
          title: const Text('Compact before my next message'),
          subtitle: const Text(
            'The agent summarizes the conversation first, then reads your message.',
          ),
          value: next,
          onChanged: (v) async {
            setState(() => next = v);
            await widget.onConfigure({'compact_next': v});
          },
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 6, 20, 4),
          child: Text(
            at > 0 && pct != null
                ? 'Compact automatically · ${(at - pct).clamp(0, 100).round()}% of the context left until it compacts'
                : 'Compact automatically when the context is nearly full',
            style: const TextStyle(fontSize: 13),
          ),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
          child: Wrap(
            spacing: 6,
            runSpacing: 4,
            children: [
              for (final (v, label) in chatCompactChoices)
                ChoiceChip(
                  key: ValueKey('compact-at-$v'),
                  label: Text(label),
                  selected: at == v,
                  onSelected: (_) async {
                    setState(() => at = v);
                    await widget.onConfigure({'compact_at': v});
                  },
                ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
          child: Text(
            at == 0
                ? switch (widget.info['provider']) {
                    'claude' =>
                      'Claude Code compacts by itself near a full context.',
                    'codex' => 'Codex compacts by itself near its limit.',
                    _ => 'The agent compacts by its own rule, if it has one.',
                  }
                : 'Covey sends /compact when a turn ends with $at% of the context used.',
            style: TextStyle(fontSize: 12, color: p.muted),
          ),
        ),
      ],
    );
  }
}
