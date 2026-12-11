/// The live line under a working chat, like a terminal agent's status: the agent's own animated glyph, what it is doing (Claude: its terminal's verbs), the turn's elapsed time and the output tokens so far.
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
/// one; Claude's activity ("Thinking", "Run a command") is too generic to show instead.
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

const _verbs = {
  'claude': claudeVerbs,
  'codex': ['Working'],
};

List<String> framesFor(String provider) =>
    workingFrames[provider == 'claude-acp' ? 'claude' : provider] ??
    _defaultFrames;

/// "84.3k", "1.2M".
String tokenCount(int n) {
  if (n >= 1000000) return '${(n / 1000000).toStringAsFixed(1)}M';
  if (n >= 1000) return '${(n / 1000).toStringAsFixed(1)}k';
  return '$n';
}

/// The text after the glyph: "Noodling… (16m 19s · ↓ 84.3k tokens)".
String workingText(Map info, DateTime now) {
  final provider = '${info['provider'] ?? ''}';
  final activity = '${info['activity'] ?? ''}'.trim();
  final started = (info['turn_started'] as num?)?.toInt() ?? 0;
  final tokens = (info['turn_tokens'] as num?)?.toInt() ?? 0;
  final verbs =
      _verbs[provider == 'claude-acp' ? 'claude' : provider] ??
      const ['Working'];
  final claude = provider == 'claude' || provider == 'claude-acp';
  final verb = activity.isNotEmpty && !claude
      ? activity
      : verbs[(started ~/ 1000) % verbs.length];
  final parts = [
    if (started > 0)
      agentsElapsed(
        now.difference(DateTime.fromMillisecondsSinceEpoch(started)),
      ),
    if (tokens > 0) '↓ ${tokenCount(tokens)} tokens',
  ];
  final head = verb.endsWith('…') ? verb : '$verb…';
  return parts.isEmpty ? head : '$head (${parts.join(' · ')})';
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
          return Row(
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
              Expanded(
                child: Text(
                  workingText(widget.info, DateTime.now()),
                  key: const ValueKey('chat-working-text'),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 13, color: p.working),
                ),
              ),
            ],
          );
        },
      ),
    );
  }
}
