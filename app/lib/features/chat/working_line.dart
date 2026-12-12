/// The live line under a working chat, like Claude Code's status: the agent's own animated glyph, a spinner verb, the turn's elapsed time and the output tokens so far, with the command an agent runs on a second line.
library;

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';

/// Each agent's spinner frames, after its terminal UI.
const Map<String, List<String>> workingFrames = {
  'claude': ['·', '✢', '✳', '✶', '✻', '✽', '✻', '✶', '✳', '✢'],
  'codex': ['◐', '◓', '◑', '◒'],
  'gemini': ['⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'],
  'agy': ['◇', '◈', '◆', '◈'],
  'qwen': ['⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'],
};

const _defaultFrames = ['⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'];

/// Claude Code's own spinner verbs (from its 2.1.345 build), one per turn as its terminal picks
/// one. Every agent's line uses them, so Codex and Antigravity read like Claude.
const claudeVerbs = [
  'Actioning',
  'Architecting',
  'Baking',
  'Beaming',
  'Befuddling',
  'Billowing',
  'Blanching',
  'Bloviating',
  'Bootstrapping',
  'Bunning',
  'Cascading',
  'Catapulting',
  'Channeling',
  'Churning',
  'Cogitating',
  'Combobulating',
  'Composing',
  'Concocting',
  'Cooking',
  'Crafting',
  'Crystallizing',
  'Cultivating',
  'Deciphering',
  'Deliberating',
  'Dilly-dallying',
  'Discombobulating',
  'Doodling',
  'Drizzling',
  'Ebbing',
  'Effecting',
  'Elucidating',
  'Embellishing',
  'Fermenting',
  'Fiddle-faddling',
  'Finagling',
  'Flibbertigibbeting',
  'Flummoxing',
  'Fluttering',
  'Forging',
  'Forming',
  'Frolicking',
  'Frosting',
  'Galloping',
  'Garnishing',
  'Germinating',
  'Gitifying',
  'Grooving',
  'Gusting',
  'Harmonizing',
  'Honking',
  'Hullaballooing',
  'Ideating',
  'Imagining',
  'Improvising',
  'Incubating',
  'Inferring',
  'Infusing',
  'Ionizing',
  'Jitterbugging',
  'Julienning',
  'Kneading',
  'Leavening',
  'Levitating',
  'Manifesting',
  'Meandering',
  'Misting',
  'Moonwalking',
  'Moseying',
  'Mustering',
  'Nebulizing',
  'Noodling',
  'Orbiting',
  'Orchestrating',
  'Perambulating',
  'Percolating',
  'Perusing',
  'Philosophizing',
  'Pollinating',
  'Pontificating',
  'Pouncing',
  'Proofing',
  'Puttering',
  'Puzzling',
  'Quantumizing',
  'Razzle-dazzling',
  'Razzmatazzing',
  'Recombobulating',
  'Reticulating',
  'Ruminating',
  'Schlepping',
  'Scurrying',
  'Seasoning',
  'Shenaniganing',
  'Shimmying',
  'Simmering',
  'Skedaddling',
  'Sketching',
  'Slithering',
  'Smooshing',
  'Sock-hopping',
  'Spinning',
  'Sprouting',
  'Stewing',
  'Sublimating',
  'Swirling',
  'Swooping',
  'Symbioting',
  'Synthesizing',
  'Tempering',
  'Thundering',
  'Tomfoolering',
  'Topsy-turvying',
  'Transmuting',
  'Twisting',
  'Unfurling',
  'Unraveling',
  'Waddling',
  'Warping',
  'Whirlpooling',
  'Whirring',
  'Wibbling',
  'Wrangling',
  'Zesting',
  'Zigzagging',
];

List<String> framesFor(String provider) =>
    workingFrames[provider == 'claude-acp' ? 'claude' : provider] ??
    _defaultFrames;

/// "84.3k", "1.2M".
String tokenCount(int n) {
  if (n >= 1000000) return '${(n / 1000000).toStringAsFixed(1)}M';
  if (n >= 1000) return '${(n / 1000).toStringAsFixed(1)}k';
  return '$n';
}

final _shellWrapper = RegExp(
  r'''^(?:/usr)?(?:/bin/)?(?:ba|z)?sh -l?c (["'])(.*)$''',
  dotAll: true,
);

/// A command without the shell that runs it: Codex reports `/usr/bin/bash -lc "sed -n …"`.
String bareCommand(String activity) {
  final m = _shellWrapper.firstMatch(activity);
  if (m == null) return activity;
  final quote = m.group(1)!;
  final body = m.group(2)!;
  return body.endsWith(quote) ? body.substring(0, body.length - 1) : body;
}

/// The spinner verb for this turn: "Noodling…".
String workingVerb(Map info) {
  final started = (info['turn_started'] as num?)?.toInt() ?? 0;
  return '${claudeVerbs[(started ~/ 1000) % claudeVerbs.length]}…';
}

/// What the agent runs right now (Codex's command, an ACP agent's tool), on its own line; ""
/// for Claude, whose activity ("Thinking", "Run a command") the verb already covers.
String workingActivity(Map info) {
  final provider = '${info['provider'] ?? ''}';
  if (provider == 'claude' || provider == 'claude-acp') return '';
  final activity = bareCommand('${info['activity'] ?? ''}'.trim());
  return activity.split('\n').first.trim();
}

/// The turn's time and tokens: "(16m 19s · ↓ 84.3k tokens)", or "".
String workingStats(Map info, DateTime now) {
  final started = (info['turn_started'] as num?)?.toInt() ?? 0;
  final tokens = (info['turn_tokens'] as num?)?.toInt() ?? 0;
  final parts = [
    if (started > 0)
      agentsElapsed(
        now.difference(DateTime.fromMillisecondsSinceEpoch(started)),
      ),
    if (tokens > 0) '↓ ${tokenCount(tokens)} tokens',
  ];
  return parts.isEmpty ? '' : '(${parts.join(' · ')})';
}

/// The first line after the glyph: "Noodling… (16m 19s · ↓ 84.3k tokens)".
String workingText(Map info, DateTime now) {
  final stats = workingStats(info, now);
  final head = workingVerb(info);
  return stats.isEmpty ? head : '$head $stats';
}

/// Shows [workingText] with the agent's glyph animating; the time ticks each second.
class WorkingLine extends StatefulWidget {
  const WorkingLine({super.key, required this.info});

  final Map info;

  @override
  State<WorkingLine> createState() => _WorkingLineState();
}

class _WorkingLineState extends State<WorkingLine>
    with SingleTickerProviderStateMixin {
  late final AnimationController _spin = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 1200),
  );

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (MediaQuery.maybeDisableAnimationsOf(context) ?? false) {
      _spin.stop();
    } else if (!_spin.isAnimating) {
      _spin.repeat();
    }
  }

  @override
  void dispose() {
    _spin.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final frames = framesFor('${widget.info['provider'] ?? ''}');
    return Padding(
      key: const ValueKey('chat-working-line'),
      padding: const EdgeInsets.fromLTRB(16, 4, 16, 2),
      child: AnimatedBuilder(
        animation: _spin,
        builder: (context, _) {
          final frame =
              frames[(_spin.value * frames.length).floor() % frames.length];
          // A soft pulse, like the terminal's shimmer.
          final glow = 0.55 + 0.45 * (1 - (2 * _spin.value - 1).abs());
          final activity = workingActivity(widget.info);
          final stats = workingStats(widget.info, DateTime.now());
          final style = TextStyle(fontSize: 13, color: p.working);
          return Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  SizedBox(
                    width: 18,
                    child: Text(
                      frame,
                      style: TextStyle(
                        fontSize: 15,
                        color: p.working.withValues(alpha: glow),
                      ),
                    ),
                  ),
                  const SizedBox(width: 6),
                  Text(
                    workingVerb(widget.info),
                    key: const ValueKey('chat-working-text'),
                    maxLines: 1,
                    style: style,
                  ),
                  if (stats.isNotEmpty) ...[
                    const SizedBox(width: 4),
                    Flexible(
                      child: Text(
                        stats,
                        key: const ValueKey('chat-working-stats'),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: style,
                      ),
                    ),
                  ],
                ],
              ),
              // A long command is cut short on its own line; the verb, time and tokens stay.
              if (activity.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(left: 24, top: 1),
                  child: Text(
                    activity,
                    key: const ValueKey('chat-working-activity'),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 12,
                      fontFamily: 'monospace',
                      color: p.muted,
                    ),
                  ),
                ),
            ],
          );
        },
      ),
    );
  }
}
