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

/// Display label for a provider ID when no provider list is at hand.
String providerFallbackLabel(String id) => switch (providerFamily(id)) {
  ProviderFamily.claude => 'Claude',
  ProviderFamily.codex => 'Codex',
  ProviderFamily.antigravity => 'Antigravity',
  ProviderFamily.qwen => 'Qwen',
  ProviderFamily.other =>
    id.isEmpty ? 'Agent' : '${id[0].toUpperCase()}${id.substring(1)}',
};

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
  static const _interval = Duration(milliseconds: 125);
  Timer? _timer;
  double _phase = 0;
  bool _foreground = true;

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

  void _sync() {
    if (!_foreground ||
        !TickerMode.valuesOf(context).enabled ||
        (MediaQuery.maybeDisableAnimationsOf(context) ?? false)) {
      _timer?.cancel();
      _timer = null;
      return;
    }
    _timer ??= Timer.periodic(_interval, (_) {
      setState(
        () => _phase =
            (_phase + _interval.inMilliseconds / widget.period.inMilliseconds) %
            1,
      );
    });
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _timer?.cancel();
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
