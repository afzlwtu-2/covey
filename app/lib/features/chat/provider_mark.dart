// Provider marks for the Agents tab.
//
// Original Covey artwork: simple geometric glyphs, one family per provider, never a third-party
// logo. Accent colours follow T3 Code's `providerColors` (apps/mobile/src/features/usage/
// providerColors.ts). While a provider is working its mark runs its own animation, so a glance
// at a list tells which agent is busy: claude orbits, codex bounces bars, antigravity lifts
// chevrons and every other agent pulses.

import 'dart:async';
import 'dart:math' as math;

import 'package:material_ui/material_ui.dart';

enum ProviderFamily { claude, codex, antigravity, qwen, other }

ProviderFamily providerFamily(String id) {
  final s = id.toLowerCase();
  if (s.contains('claude')) return ProviderFamily.claude;
  if (s.contains('codex')) return ProviderFamily.codex;
  if (s.contains('antigravity') || s == 'agy') {
    return ProviderFamily.antigravity;
  }
  if (s.contains('qwen')) return ProviderFamily.qwen;
  return ProviderFamily.other;
}

/// Accent colour for a provider ID.
Color providerColor(String id, {required bool dark}) {
  final s = id.toLowerCase();
  switch (providerFamily(id)) {
    case ProviderFamily.claude:
      return const Color(0xFFD97757);
    case ProviderFamily.codex:
      return dark ? const Color(0xFFE6E6E6) : const Color(0xFF3C3C43);
    case ProviderFamily.antigravity:
      return const Color(0xFF8C7BD1);
    case ProviderFamily.qwen:
      return const Color(0xFF615CED);
    case ProviderFamily.other:
      if (s.contains('opencode')) return const Color(0xFF5B9BBD);
      if (s.contains('cursor')) return const Color(0xFF8B8B8B);
      if (s.contains('grok')) {
        return dark ? const Color(0xFFA1A1AA) : const Color(0xFF52525B);
      }
      if (s == 'pi' || s.startsWith('pi')) return const Color(0xFF4D9F8A);
      const fallback = [
        Color(0xFF4D9F8A),
        Color(0xFF5B9BBD),
        Color(0xFFC2789C),
        Color(0xFFB59A3C),
      ];
      return fallback[s.codeUnits.fold<int>(0, (a, b) => a + b) %
          fallback.length];
  }
}

/// Display label for a provider ID when no provider list is at hand (short name).
String providerFallbackLabel(String id) => switch (providerFamily(id)) {
  ProviderFamily.claude => 'Claude',
  ProviderFamily.codex => 'Codex',
  ProviderFamily.antigravity => 'Antigravity',
  ProviderFamily.qwen => 'Qwen',
  ProviderFamily.other =>
    id.isEmpty ? 'Agent' : '${id[0].toUpperCase()}${id.substring(1)}',
};

/// Full agent display name (e.g. "Claude Code", "Codex", "Antigravity", "Qwen Code"),
/// shared across Accounts, sign-in dialogs, and chat pickers.
String agentDisplayName(String id) => switch (providerFamily(id)) {
  ProviderFamily.claude => 'Claude Code',
  ProviderFamily.codex => 'Codex',
  ProviderFamily.antigravity => 'Antigravity',
  ProviderFamily.qwen => 'Qwen Code',
  ProviderFamily.other => providerFallbackLabel(id),
};

/// Agents that support Covey's guided sign-in dialog.
const kSigninAgentIds = ['claude', 'codex', 'agy', 'qwen'];

class ProviderMark extends StatelessWidget {
  const ProviderMark({
    super.key,
    required this.providerId,
    this.size = 16,
    this.running = false,
  });

  final String providerId;
  final double size;
  final bool running;

  @override
  Widget build(BuildContext context) {
    final dark = Theme.of(context).brightness == Brightness.dark;
    final color = providerColor(providerId, dark: dark);
    final family = providerFamily(providerId);
    final period = switch (family) {
      ProviderFamily.claude => const Duration(milliseconds: 1400),
      ProviderFamily.codex => const Duration(milliseconds: 900),
      ProviderFamily.antigravity => const Duration(milliseconds: 1200),
      _ => const Duration(milliseconds: 1100),
    };
    Widget paint(double? phase) => CustomPaint(
      size: Size.square(size),
      painter: _MarkPainter(family, color, phase),
    );
    return Semantics(
      label:
          '${providerFallbackLabel(providerId)}${running ? ', working' : ''}',
      child: SizedBox.square(
        dimension: size,
        child: running
            ? ChatGlyphAnimation(
                period: period,
                builder: (phase) => paint(phase),
              )
            : paint(null),
      ),
    );
  }
}

/// A periodic timer aligned to the wall clock: it fires on whole multiples of [every]
/// (whole seconds for a one-second timer), so the periodic UI updates of several widgets land
/// in the same frame instead of each forcing its own repaint of the window.
class AlignedTimer {
  AlignedTimer(this.every, this.onTick) {
    _arm();
  }

  final Duration every;
  final void Function() onTick;
  Timer? _timer;
  bool _cancelled = false;

  void _arm() {
    if (_cancelled) return;
    final ms = every.inMilliseconds;
    final wait = ms - DateTime.now().millisecondsSinceEpoch % ms;
    _timer = Timer(Duration(milliseconds: wait), () {
      _arm();
      onTick();
    });
  }

  void cancel() {
    _cancelled = true;
    _timer?.cancel();
  }
}

/// The one clock every animated chat glyph follows: one timer for all of them, so several
/// working chats on screen advance together (one frame per tick, not one per glyph).
class _GlyphClock {
  static const interval = Duration(milliseconds: 125);
  static final _listeners = <VoidCallback>{};
  static AlignedTimer? _timer;

  /// Ticks so far: every glyph derives its phase from it, so they move in step.
  static int ticks = 0;

  static void add(VoidCallback f) {
    _listeners.add(f);
    _timer ??= AlignedTimer(interval, () {
      ticks++;
      for (final l in _listeners.toList()) {
        l();
      }
    });
  }

  static void remove(VoidCallback f) {
    _listeners.remove(f);
    if (_listeners.isEmpty) {
      _timer?.cancel();
      _timer = null;
    }
  }
}

/// Advances a small chat glyph at a bounded rate while it is visible.
class ChatGlyphAnimation extends StatefulWidget {
  const ChatGlyphAnimation({
    super.key,
    required this.period,
    required this.builder,
  });

  final Duration period;
  final Widget Function(double phase) builder;

  @override
  State<ChatGlyphAnimation> createState() => _ChatGlyphAnimationState();
}

class _ChatGlyphAnimationState extends State<ChatGlyphAnimation>
    with WidgetsBindingObserver {
  bool _ticking = false;
  bool _foreground = true;

  /// The phase follows the shared clock, so every glyph with the same period moves in step.
  double get _phase =>
      (_GlyphClock.ticks *
          _GlyphClock.interval.inMilliseconds %
          widget.period.inMilliseconds) /
      widget.period.inMilliseconds;

  @override
  void initState() {
    super.initState();
    final binding = WidgetsBinding.instance;
    binding.addObserver(this);
    _foreground =
        (binding.lifecycleState ?? AppLifecycleState.resumed) ==
        AppLifecycleState.resumed;
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _sync();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    _foreground = state == AppLifecycleState.resumed;
    _sync();
  }

  void _tick() {
    if (mounted) setState(() {});
  }

  void _sync() {
    final run =
        _foreground &&
        TickerMode.valuesOf(context).enabled &&
        !(MediaQuery.maybeDisableAnimationsOf(context) ?? false);
    if (run == _ticking) return;
    _ticking = run;
    run ? _GlyphClock.add(_tick) : _GlyphClock.remove(_tick);
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _GlyphClock.remove(_tick);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) =>
      RepaintBoundary(child: widget.builder(_phase));
}

class _MarkPainter extends CustomPainter {
  _MarkPainter(this.family, this.color, this.t);

  final ProviderFamily family;
  final Color color;

  /// Animation phase 0..1, or null when idle.
  final double? t;

  @override
  void paint(Canvas canvas, Size size) {
    final s = size.width;
    final fill = Paint()..color = color;
    final stroke = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeCap = StrokeCap.round
      ..strokeWidth = math.max(1.2, s * 0.11);
    final center = Offset(s / 2, s / 2);
    switch (family) {
      case ProviderFamily.claude:
        // A ring with a satellite; the satellite orbits while working.
        canvas.drawCircle(center, s * 0.3, stroke);
        final a = (t ?? 0.125) * 2 * math.pi - math.pi / 2;
        canvas.drawCircle(
          center + Offset(math.cos(a), math.sin(a)) * (s * 0.3),
          s * 0.14,
          fill,
        );
        canvas.drawCircle(center, s * 0.09, fill);
      case ProviderFamily.codex:
        // Three bars; they bounce like a level meter while working.
        final w = s * 0.18;
        for (var i = 0; i < 3; i++) {
          final base = [0.55, 0.85, 0.4][i];
          final h = t == null
              ? base
              : 0.3 + 0.6 * (0.5 + 0.5 * math.sin((t! + i / 3) * 2 * math.pi));
          final x = s * (0.16 + i * 0.27);
          final height = s * 0.8 * h;
          canvas.drawRRect(
            RRect.fromRectAndRadius(
              Rect.fromLTWH(x, s * 0.9 - height, w, height),
              Radius.circular(w / 2),
            ),
            fill,
          );
        }
      case ProviderFamily.antigravity:
        // Two stacked chevrons; they lift and fade while working.
        for (var i = 0; i < 2; i++) {
          final phase = t == null ? 0.0 : ((t! + i * 0.5) % 1.0);
          final lift = t == null ? 0.0 : phase * s * 0.2;
          final y = s * (0.45 + i * 0.3) - lift;
          final alpha = t == null ? (i == 0 ? 1.0 : 0.55) : (1 - phase * 0.7);
          final p = Path()
            ..moveTo(s * 0.18, y + s * 0.16)
            ..lineTo(s * 0.5, y - s * 0.14)
            ..lineTo(s * 0.82, y + s * 0.16);
          canvas.drawPath(
            p,
            stroke..color = color.withValues(alpha: alpha.clamp(0.0, 1.0)),
          );
        }
      case ProviderFamily.qwen:
      case ProviderFamily.other:
        // A rounded diamond; a ring pulses out of it while working.
        final r = s * 0.26;
        final diamond = Path()
          ..moveTo(center.dx, center.dy - r)
          ..lineTo(center.dx + r, center.dy)
          ..lineTo(center.dx, center.dy + r)
          ..lineTo(center.dx - r, center.dy)
          ..close();
        if (family == ProviderFamily.qwen) {
          canvas.drawPath(diamond, stroke);
          canvas.drawCircle(center, s * 0.08, fill);
        } else {
          canvas.drawPath(diamond, fill);
        }
        if (t != null) {
          canvas.drawCircle(
            center,
            r + s * 0.22 * t!,
            Paint()
              ..color = color.withValues(alpha: (1 - t!) * 0.8)
              ..style = PaintingStyle.stroke
              ..strokeWidth = math.max(1.0, s * 0.07),
          );
        }
    }
  }

  @override
  bool shouldRepaint(_MarkPainter old) =>
      old.t != t || old.color != color || old.family != family;
}
