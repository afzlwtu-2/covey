// Circuit: a dark, precise console look for Covey (docs/THEME_CIRCUIT.md).
//
// - [CircuitPalette] holds the design tokens and is attached to the theme as an extension; the
//   Material [ColorScheme] is derived from it so every existing screen follows without edits.
// - [circuitTheme] sets every component theme (cards, buttons, inputs, navigation, sheets...).
// - [CircuitBackdrop] paints the void gradient, a fine dot grid and two slow aurora orbs. It
//   animates on a 20 fps timer only while the app is resumed, motion is on and Android's
//   "remove animations" is off; otherwise it is a still picture.
// - [CoveyHaptics] is the haptic vocabulary; [CircuitTapHaptics] gives every interactive control
//   a tick without per-screen wiring.

import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;

import 'package:flutter/gestures.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

const circuitAppearance = 'circuit';

bool isCircuitTheme(String appearance) => appearance == circuitAppearance;

/// Design tokens of the Circuit theme.
@immutable
class CircuitPalette extends ThemeExtension<CircuitPalette> {
  const CircuitPalette({
    required this.void0,
    required this.void1,
    required this.surface,
    required this.surfaceHi,
    required this.border,
    required this.text,
    required this.muted,
    required this.faint,
    required this.accent,
    required this.accent2,
    required this.signal,
    required this.warn,
    required this.danger,
    required this.info,
    required this.onAccent,
    required this.grid,
  });

  final Color void0, void1, surface, surfaceHi, border, text, muted, faint;
  final Color accent, accent2, signal, warn, danger, info, onAccent, grid;

  /// Cyan → violet, for hero actions and selection glows.
  LinearGradient get charge => LinearGradient(
    colors: [accent, accent2],
    begin: Alignment.topLeft,
    end: Alignment.bottomRight,
  );

  static const night = CircuitPalette(
    void0: Color(0xFF070A12),
    void1: Color(0xFF0C1220),
    surface: Color(0x0DFFFFFF),
    surfaceHi: Color(0x17FFFFFF),
    border: Color(0x247DF9FF),
    text: Color(0xFFE8F1FF),
    muted: Color(0xFF93A4C3),
    faint: Color(0xFF5B6B88),
    accent: Color(0xFF3DF5D8),
    accent2: Color(0xFF8B7CFF),
    signal: Color(0xFFB8FF5C),
    warn: Color(0xFFFFC046),
    danger: Color(0xFFFF5C7A),
    info: Color(0xFF4CC3FF),
    onAccent: Color(0xFF04141A),
    grid: Color(0x147DF9FF),
  );

  static CircuitPalette of(BuildContext context) =>
      Theme.of(context).extension<CircuitPalette>() ?? night;

  @override
  CircuitPalette copyWith() => this;

  @override
  CircuitPalette lerp(ThemeExtension<CircuitPalette>? other, double t) {
    if (other is! CircuitPalette) return this;
    Color l(Color a, Color b) => Color.lerp(a, b, t)!;
    return CircuitPalette(
      void0: l(void0, other.void0),
      void1: l(void1, other.void1),
      surface: l(surface, other.surface),
      surfaceHi: l(surfaceHi, other.surfaceHi),
      border: l(border, other.border),
      text: l(text, other.text),
      muted: l(muted, other.muted),
      faint: l(faint, other.faint),
      accent: l(accent, other.accent),
      accent2: l(accent2, other.accent2),
      signal: l(signal, other.signal),
      warn: l(warn, other.warn),
      danger: l(danger, other.danger),
      info: l(info, other.info),
      onAccent: l(onAccent, other.onAccent),
      grid: l(grid, other.grid),
    );
  }
}

/// Circuit options the user can change (stored as `circuit_config`).
@immutable
class CircuitConfig {
  const CircuitConfig({this.motion = false, this.haptics = true});

  /// Animate the backdrop (still paused in the background and with "remove animations").
  final bool motion;

  /// A tick on every tap of an interactive control.
  final bool haptics;

  CircuitConfig copyWith({bool? motion, bool? haptics}) => CircuitConfig(
    motion: motion ?? this.motion,
    haptics: haptics ?? this.haptics,
  );

  String encode() => jsonEncode({'v': 1, 'motion': motion, 'haptics': haptics});

  static CircuitConfig decode(String? raw) {
    if (raw == null || raw.isEmpty) return const CircuitConfig();
    try {
      final m = jsonDecode(raw);
      if (m is! Map) return const CircuitConfig();
      return CircuitConfig(
        motion: m['motion'] == true,
        haptics: m['haptics'] != false,
      );
    } catch (_) {
      return const CircuitConfig();
    }
  }
}

const _display = 'SpaceGrotesk';
const _body = 'Inter';

/// Relative luminance contrast ratio (WCAG 2.x), for tests and tuning.
double contrastRatio(Color a, Color b) {
  final la = a.computeLuminance(), lb = b.computeLuminance();
  final hi = math.max(la, lb), lo = math.min(la, lb);
  return (hi + 0.05) / (lo + 0.05);
}

ThemeData circuitTheme({CircuitPalette p = CircuitPalette.night}) {
  final scheme = ColorScheme(
    brightness: Brightness.dark,
    primary: p.accent,
    onPrimary: p.onAccent,
    primaryContainer: Color.alphaBlend(
      p.accent.withValues(alpha: 0.18),
      p.void1,
    ),
    onPrimaryContainer: p.accent,
    secondary: p.accent2,
    onSecondary: const Color(0xFF0B0820),
    secondaryContainer: Color.alphaBlend(
      p.accent2.withValues(alpha: 0.22),
      p.void1,
    ),
    onSecondaryContainer: const Color(0xFFD9D3FF),
    tertiary: p.signal,
    onTertiary: const Color(0xFF0D1A00),
    tertiaryContainer: Color.alphaBlend(
      p.signal.withValues(alpha: 0.18),
      p.void1,
    ),
    onTertiaryContainer: p.signal,
    error: p.danger,
    onError: const Color(0xFF1F0008),
    errorContainer: Color.alphaBlend(p.danger.withValues(alpha: 0.2), p.void1),
    onErrorContainer: const Color(0xFFFFD9DF),
    surface: p.void0,
    onSurface: p.text,
    onSurfaceVariant: p.muted,
    surfaceDim: p.void0,
    surfaceBright: const Color(0xFF1A2236),
    surfaceContainerLowest: const Color(0xFF05070D),
    surfaceContainerLow: const Color(0xFF0E1424),
    surfaceContainer: const Color(0xFF111829),
    surfaceContainerHigh: const Color(0xFF151D30),
    surfaceContainerHighest: const Color(0xFF1B2439),
    outline: const Color(0xFF3B4A66),
    outlineVariant: const Color(0xFF243049),
    shadow: Colors.black,
    scrim: Colors.black,
    inverseSurface: p.text,
    onInverseSurface: p.void0,
    inversePrimary: const Color(0xFF00796B),
    surfaceTint: Colors.transparent,
  );
  final base = ThemeData(
    useMaterial3: true,
    brightness: Brightness.dark,
    colorScheme: scheme,
    fontFamily: _body,
  );
  final t = base.textTheme.apply(bodyColor: p.text, displayColor: p.text);
  TextStyle? display(TextStyle? s, FontWeight w, [double ls = -0.3]) =>
      s?.copyWith(fontFamily: _display, fontWeight: w, letterSpacing: ls);
  final text = t.copyWith(
    displayLarge: display(t.displayLarge, FontWeight.w600, -1.2),
    displayMedium: display(t.displayMedium, FontWeight.w600, -1),
    displaySmall: display(t.displaySmall, FontWeight.w600, -0.6),
    headlineLarge: display(t.headlineLarge, FontWeight.w600, -0.6),
    headlineMedium: display(t.headlineMedium, FontWeight.w600, -0.4),
    headlineSmall: display(t.headlineSmall, FontWeight.w600),
    titleLarge: display(t.titleLarge, FontWeight.w600),
    titleMedium: t.titleMedium?.copyWith(
      fontWeight: FontWeight.w600,
      letterSpacing: 0,
    ),
    titleSmall: t.titleSmall?.copyWith(fontWeight: FontWeight.w600),
    bodyLarge: t.bodyLarge?.copyWith(height: 1.45),
    bodyMedium: t.bodyMedium?.copyWith(height: 1.45),
    bodySmall: t.bodySmall?.copyWith(color: p.muted, height: 1.4),
    labelLarge: display(t.labelLarge, FontWeight.w600, 0.2),
    labelMedium: t.labelMedium?.copyWith(
      fontWeight: FontWeight.w600,
      letterSpacing: 0.3,
    ),
    labelSmall: t.labelSmall?.copyWith(
      fontWeight: FontWeight.w600,
      letterSpacing: 0.8,
      color: p.muted,
    ),
  );
  final hairline = BorderSide(color: p.border);
  RoundedRectangleBorder rounded(
    double r, [
    BorderSide side = BorderSide.none,
  ]) => RoundedRectangleBorder(
    borderRadius: BorderRadius.circular(r),
    side: side,
  );
  final pill = WidgetStatePropertyAll<OutlinedBorder>(rounded(14));
  const tapPadding = WidgetStatePropertyAll(
    EdgeInsets.symmetric(horizontal: 20, vertical: 14),
  );
  Color? overlay(Set<WidgetState> s, Color c) {
    if (s.contains(WidgetState.pressed)) return c.withValues(alpha: 0.16);
    if (s.contains(WidgetState.hovered) || s.contains(WidgetState.focused)) {
      return c.withValues(alpha: 0.08);
    }
    return null;
  }

  // Components' default styles do not inherit; matching them lets a theme change animate.
  TextStyle? own(TextStyle? style) => style?.copyWith(inherit: false);

  return base.copyWith(
    textTheme: text,
    primaryTextTheme: text,
    scaffoldBackgroundColor: Colors.transparent,
    canvasColor: p.void1,
    extensions: [p],
    splashFactory: InkSparkle.splashFactory,
    visualDensity: VisualDensity.standard,
    iconTheme: IconThemeData(color: p.text, size: 22),
    appBarTheme: AppBarTheme(
      backgroundColor: Colors.transparent,
      surfaceTintColor: Colors.transparent,
      elevation: 0,
      scrolledUnderElevation: 0,
      foregroundColor: p.text,
      titleTextStyle: text.titleLarge?.copyWith(fontSize: 21),
      systemOverlayStyle: SystemUiOverlayStyle.light.copyWith(
        statusBarColor: Colors.transparent,
      ),
    ),
    cardTheme: CardThemeData(
      color: p.surface,
      surfaceTintColor: Colors.transparent,
      elevation: 0,
      margin: const EdgeInsets.symmetric(vertical: 6),
      shape: rounded(20, hairline),
      clipBehavior: Clip.antiAlias,
    ),
    listTileTheme: ListTileThemeData(
      iconColor: p.accent,
      textColor: p.text,
      subtitleTextStyle: own(text.bodySmall),
      shape: rounded(16),
      contentPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 2),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: ButtonStyle(
        backgroundColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.disabled) ? p.surfaceHi : p.accent,
        ),
        foregroundColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.disabled) ? p.faint : p.onAccent,
        ),
        overlayColor: WidgetStateProperty.resolveWith(
          (s) => overlay(s, p.onAccent),
        ),
        shadowColor: WidgetStatePropertyAll(p.accent.withValues(alpha: 0.55)),
        elevation: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.disabled)
              ? 0
              : s.contains(WidgetState.pressed)
              ? 2
              : 8,
        ),
        shape: pill,
        padding: tapPadding,
        textStyle: WidgetStatePropertyAll(own(text.labelLarge)),
      ),
    ),
    elevatedButtonTheme: ElevatedButtonThemeData(
      style: ButtonStyle(
        backgroundColor: WidgetStatePropertyAll(p.surfaceHi),
        foregroundColor: WidgetStatePropertyAll(p.accent),
        overlayColor: WidgetStateProperty.resolveWith(
          (s) => overlay(s, p.accent),
        ),
        elevation: const WidgetStatePropertyAll(0),
        side: WidgetStatePropertyAll(hairline),
        shape: pill,
        padding: tapPadding,
        textStyle: WidgetStatePropertyAll(own(text.labelLarge)),
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: ButtonStyle(
        foregroundColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.disabled) ? p.faint : p.text,
        ),
        overlayColor: WidgetStateProperty.resolveWith(
          (s) => overlay(s, p.accent),
        ),
        side: WidgetStateProperty.resolveWith(
          (s) => BorderSide(
            color:
                s.contains(WidgetState.focused) ||
                    s.contains(WidgetState.pressed)
                ? p.accent
                : p.border.withValues(alpha: 0.5),
          ),
        ),
        shape: pill,
        padding: tapPadding,
        textStyle: WidgetStatePropertyAll(own(text.labelLarge)),
      ),
    ),
    textButtonTheme: TextButtonThemeData(
      style: ButtonStyle(
        foregroundColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.disabled) ? p.faint : p.accent,
        ),
        overlayColor: WidgetStateProperty.resolveWith(
          (s) => overlay(s, p.accent),
        ),
        shape: pill,
        textStyle: WidgetStatePropertyAll(own(text.labelLarge)),
      ),
    ),
    iconButtonTheme: IconButtonThemeData(
      style: ButtonStyle(
        overlayColor: WidgetStateProperty.resolveWith(
          (s) => overlay(s, p.accent),
        ),
      ),
    ),
    floatingActionButtonTheme: FloatingActionButtonThemeData(
      backgroundColor: p.accent,
      foregroundColor: p.onAccent,
      elevation: 8,
      focusElevation: 8,
      hoverElevation: 10,
      highlightElevation: 3,
      shape: rounded(18),
      extendedTextStyle: text.labelLarge,
    ),
    inputDecorationTheme: InputDecorationTheme(
      filled: true,
      fillColor: p.surface,
      hintStyle: TextStyle(color: p.faint),
      labelStyle: TextStyle(color: p.muted),
      floatingLabelStyle: TextStyle(color: p.accent),
      prefixIconColor: p.muted,
      suffixIconColor: p.muted,
      contentPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
      border: OutlineInputBorder(
        borderRadius: BorderRadius.circular(14),
        borderSide: BorderSide(color: p.border.withValues(alpha: 0.6)),
      ),
      enabledBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(14),
        borderSide: BorderSide(color: p.border.withValues(alpha: 0.6)),
      ),
      focusedBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(14),
        borderSide: BorderSide(color: p.accent, width: 1.5),
      ),
      errorBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(14),
        borderSide: BorderSide(color: p.danger),
      ),
    ),
    switchTheme: SwitchThemeData(
      thumbColor: WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.selected) ? p.onAccent : p.muted,
      ),
      trackColor: WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.disabled)
            ? p.surface
            : s.contains(WidgetState.selected)
            ? p.accent
            : p.surfaceHi,
      ),
      trackOutlineColor: WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.selected) ? Colors.transparent : p.border,
      ),
    ),
    checkboxTheme: CheckboxThemeData(
      fillColor: WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.selected) ? p.accent : Colors.transparent,
      ),
      checkColor: WidgetStatePropertyAll(p.onAccent),
      side: BorderSide(color: p.muted, width: 1.5),
      shape: rounded(5),
    ),
    radioTheme: RadioThemeData(
      fillColor: WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.selected) ? p.accent : p.muted,
      ),
    ),
    chipTheme: ChipThemeData(
      backgroundColor: p.surface,
      selectedColor: Color.alphaBlend(
        p.accent.withValues(alpha: 0.22),
        p.void1,
      ),
      disabledColor: p.surface,
      side: BorderSide(color: p.border.withValues(alpha: 0.7)),
      shape: rounded(12),
      labelStyle: text.labelMedium?.copyWith(color: p.text),
      secondaryLabelStyle: text.labelMedium?.copyWith(color: p.accent),
      checkmarkColor: p.accent,
      iconTheme: IconThemeData(color: p.accent, size: 18),
    ),
    segmentedButtonTheme: SegmentedButtonThemeData(
      style: ButtonStyle(
        backgroundColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.selected)
              ? Color.alphaBlend(p.accent.withValues(alpha: 0.2), p.void1)
              : Colors.transparent,
        ),
        foregroundColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.selected) ? p.accent : p.muted,
        ),
        side: WidgetStatePropertyAll(BorderSide(color: p.border)),
      ),
    ),
    navigationBarTheme: NavigationBarThemeData(
      backgroundColor: p.void1.withValues(alpha: 0.86),
      surfaceTintColor: Colors.transparent,
      elevation: 0,
      height: 68,
      indicatorColor: Color.alphaBlend(
        p.accent.withValues(alpha: 0.2),
        p.void1,
      ),
      indicatorShape: rounded(14),
      labelTextStyle: WidgetStateProperty.resolveWith(
        (s) => text.labelMedium?.copyWith(
          color: s.contains(WidgetState.selected) ? p.accent : p.muted,
        ),
      ),
      iconTheme: WidgetStateProperty.resolveWith(
        (s) => IconThemeData(
          color: s.contains(WidgetState.selected) ? p.accent : p.muted,
        ),
      ),
    ),
    navigationRailTheme: NavigationRailThemeData(
      backgroundColor: Colors.transparent,
      indicatorColor: Color.alphaBlend(
        p.accent.withValues(alpha: 0.2),
        p.void1,
      ),
      indicatorShape: rounded(14),
      selectedIconTheme: IconThemeData(color: p.accent),
      unselectedIconTheme: IconThemeData(color: p.muted),
      selectedLabelTextStyle: text.labelMedium?.copyWith(color: p.accent),
      unselectedLabelTextStyle: text.labelMedium?.copyWith(color: p.muted),
    ),
    tabBarTheme: TabBarThemeData(
      labelColor: p.accent,
      unselectedLabelColor: p.muted,
      indicatorColor: p.accent,
      dividerColor: p.border.withValues(alpha: 0.4),
      labelStyle: text.labelLarge,
      unselectedLabelStyle: text.labelLarge,
    ),
    bottomSheetTheme: BottomSheetThemeData(
      backgroundColor: p.void1,
      modalBackgroundColor: p.void1,
      surfaceTintColor: Colors.transparent,
      showDragHandle: true,
      dragHandleColor: p.faint,
      shape: RoundedRectangleBorder(
        borderRadius: const BorderRadius.vertical(top: Radius.circular(28)),
        side: hairline,
      ),
    ),
    dialogTheme: DialogThemeData(
      backgroundColor: p.void1,
      surfaceTintColor: Colors.transparent,
      shape: rounded(24, hairline),
      titleTextStyle: text.titleLarge,
    ),
    popupMenuTheme: PopupMenuThemeData(
      color: const Color(0xFF111829),
      surfaceTintColor: Colors.transparent,
      shape: rounded(14, hairline),
      textStyle: text.bodyMedium,
    ),
    menuTheme: MenuThemeData(
      style: MenuStyle(
        backgroundColor: const WidgetStatePropertyAll(Color(0xFF111829)),
        surfaceTintColor: const WidgetStatePropertyAll(Colors.transparent),
        shape: WidgetStatePropertyAll(rounded(14, hairline)),
      ),
    ),
    snackBarTheme: SnackBarThemeData(
      behavior: SnackBarBehavior.floating,
      backgroundColor: const Color(0xFF151D30),
      contentTextStyle: text.bodyMedium?.copyWith(color: p.text),
      actionTextColor: p.accent,
      shape: rounded(14, hairline),
    ),
    tooltipTheme: TooltipThemeData(
      decoration: BoxDecoration(
        color: const Color(0xFF151D30),
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: p.border),
      ),
      textStyle: text.bodySmall?.copyWith(color: p.text),
    ),
    progressIndicatorTheme: ProgressIndicatorThemeData(
      color: p.accent,
      linearTrackColor: p.surfaceHi,
      circularTrackColor: Colors.transparent,
    ),
    sliderTheme: SliderThemeData(
      activeTrackColor: p.accent,
      inactiveTrackColor: p.surfaceHi,
      thumbColor: p.accent,
      overlayColor: p.accent.withValues(alpha: 0.14),
    ),
    dividerTheme: DividerThemeData(
      color: p.border.withValues(alpha: 0.5),
      thickness: 1,
      space: 1,
    ),
    badgeTheme: BadgeThemeData(
      backgroundColor: p.danger,
      textColor: Colors.white,
    ),
    // The transition normally fills screens with ColorScheme.surface (near-black here) while they
    // fade, which hides the backdrop behind the navigator and flashes black before each screen
    // appears. Transparent keeps the backdrop visible throughout.
    pageTransitionsTheme: const PageTransitionsTheme(
      builders: {
        TargetPlatform.android: FadeForwardsPageTransitionsBuilder(
          backgroundColor: Colors.transparent,
        ),
        TargetPlatform.linux: FadeForwardsPageTransitionsBuilder(
          backgroundColor: Colors.transparent,
        ),
        TargetPlatform.windows: FadeForwardsPageTransitionsBuilder(
          backgroundColor: Colors.transparent,
        ),
        TargetPlatform.macOS: FadeForwardsPageTransitionsBuilder(
          backgroundColor: Colors.transparent,
        ),
      },
    ),
  );
}

// ---------------------------------------------------------------------------------------------
// Backdrop
// ---------------------------------------------------------------------------------------------

/// The Circuit background: void gradient, dot grid and two slow aurora orbs.
class CircuitBackdrop extends StatefulWidget {
  const CircuitBackdrop({
    super.key,
    this.motion = false,
    this.palette = CircuitPalette.night,
    this.frameInterval = const Duration(milliseconds: 250),
  });

  final bool motion;
  final CircuitPalette palette;

  /// Repaint interval while animating the slow backdrop drift.
  final Duration frameInterval;

  @override
  State<CircuitBackdrop> createState() => CircuitBackdropState();
}

class CircuitBackdropState extends State<CircuitBackdrop>
    with WidgetsBindingObserver {
  /// Seconds of drift so far; one full orbit takes 40 s.
  final ValueNotifier<double> phase = ValueNotifier(0);
  Timer? _timer;
  bool _resumed = true;
  Stopwatch? _clock;
  double _base = 0;

  /// Whether the backdrop is currently animating (tests).
  bool get animating => _timer != null;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    final state = WidgetsBinding.instance.lifecycleState;
    _resumed = state == null || state == AppLifecycleState.resumed;
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _sync();
  }

  @override
  void didUpdateWidget(CircuitBackdrop oldWidget) {
    super.didUpdateWidget(oldWidget);
    _sync();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    _resumed = state == AppLifecycleState.resumed;
    _sync();
  }

  void _sync() {
    final reduce = MediaQuery.maybeDisableAnimationsOf(context) ?? false;
    final run =
        widget.motion &&
        _resumed &&
        !reduce &&
        TickerMode.valuesOf(context).enabled;
    if (run && _timer == null) {
      _clock = Stopwatch()..start();
      _timer = Timer.periodic(widget.frameInterval, (_) {
        phase.value = _base + _clock!.elapsedMilliseconds / 1000;
      });
    } else if (!run && _timer != null) {
      _timer!.cancel();
      _timer = null;
      _base = phase.value;
      _clock = null;
    }
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _timer?.cancel();
    phase.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => RepaintBoundary(
    child: CustomPaint(
      painter: _CircuitPainter(widget.palette, phase),
      isComplex: true,
      willChange: animating,
      child: const SizedBox.expand(),
    ),
  );
}

class _CircuitPainter extends CustomPainter {
  _CircuitPainter(this.p, this.phase) : super(repaint: phase);
  final CircuitPalette p;
  final ValueNotifier<double> phase;

  @override
  void paint(Canvas canvas, Size size) {
    final rect = Offset.zero & size;
    canvas.drawRect(
      rect,
      Paint()
        ..shader = LinearGradient(
          colors: [p.void1, p.void0],
          begin: Alignment.topCenter,
          end: Alignment.bottomCenter,
        ).createShader(rect),
    );
    final a = phase.value / 40 * 2 * math.pi;
    final w = size.width, h = size.height;
    final r = math.max(w, h);
    void orb(Offset c, double radius, Color color, double alpha) {
      canvas.drawCircle(
        c,
        radius,
        Paint()
          ..shader = RadialGradient(
            colors: [
              color.withValues(alpha: alpha),
              color.withValues(alpha: 0),
            ],
          ).createShader(Rect.fromCircle(center: c, radius: radius)),
      );
    }

    orb(
      Offset(w * (0.12 + 0.07 * math.sin(a)), h * (0.08 + 0.05 * math.cos(a))),
      r * 0.62,
      p.accent,
      0.16,
    );
    orb(
      Offset(
        w * (0.92 + 0.06 * math.cos(a * 0.8)),
        h * (0.78 + 0.06 * math.sin(a)),
      ),
      r * 0.7,
      p.accent2,
      0.2,
    );
    // Dot grid: fixed, subtle, fades out towards the bottom.
    const step = 26.0;
    final dot = Paint()..color = p.grid;
    for (var y = step / 2; y < h; y += step) {
      final fade = 1 - (y / h) * 0.7;
      dot.color = p.grid.withValues(alpha: p.grid.a * fade);
      for (var x = step / 2; x < w; x += step) {
        canvas.drawCircle(Offset(x, y), 0.9, dot);
      }
    }
  }

  @override
  bool shouldRepaint(_CircuitPainter old) => old.p != p;
}

// ---------------------------------------------------------------------------------------------
// Haptics
// ---------------------------------------------------------------------------------------------

/// Covey's haptic vocabulary (docs/THEME_CIRCUIT.md). Calls are no-ops while [enabled] is false.
class CoveyHaptics {
  CoveyHaptics._();

  static bool enabled = false;

  /// Tap on any interactive control.
  static void tick() {
    if (enabled) HapticFeedback.selectionClick();
  }

  /// A primary action was committed (send, start, approve).
  static void commit() {
    if (enabled) HapticFeedback.lightImpact();
  }

  /// Something finished well (paired, verified, installed).
  static void success() {
    if (enabled) HapticFeedback.mediumImpact();
  }

  /// An error, or confirming something destructive.
  static void error() {
    if (enabled) HapticFeedback.heavyImpact();
  }
}

/// Ticks on a short touch tap whose target is an enabled interactive control, found from the
/// hit-test path without wiring every screen. Drags, scrolls, long presses, disabled controls and
/// anything under [CircuitHapticsOptOut] stay silent.
/// Screens with their own touch feedback (terminal keys, remote desktop) opt out of the global tick.
class CircuitHapticsOptOut extends SingleChildRenderObjectWidget {
  const CircuitHapticsOptOut({super.key, super.child});

  @override
  RenderObject createRenderObject(BuildContext context) =>
      _RenderHapticsOptOut();
}

class _RenderHapticsOptOut extends RenderProxyBox {}

class CircuitTapHaptics extends StatefulWidget {
  const CircuitTapHaptics({
    super.key,
    required this.enabled,
    required this.child,
  });

  final bool enabled;
  final Widget child;

  /// Whether the hit-test path at [position] holds an enabled interactive control.
  static bool interactiveAt(Offset position, {int? viewId}) {
    final binding = WidgetsBinding.instance;
    final result = HitTestResult();
    binding.hitTestInView(
      result,
      position,
      viewId ?? binding.platformDispatcher.implicitView!.viewId,
    );
    var interactive = false;
    for (final entry in result.path) {
      final target = entry.target;
      if (target is _RenderHapticsOptOut) return false;
      // Enabled Material controls announce a tap action for accessibility (ink widgets on
      // their Semantics node, toggles and plain GestureDetectors on the gesture handler);
      // disabled ones do not.
      if ((target is RenderSemanticsAnnotations &&
              target.properties.onTap != null) ||
          (target is RenderSemanticsGestureHandler && target.onTap != null)) {
        interactive = true;
      }
    }
    return interactive;
  }

  @override
  State<CircuitTapHaptics> createState() => _CircuitTapHapticsState();
}

class _CircuitTapHapticsState extends State<CircuitTapHaptics> {
  static const _slop = kTouchSlop;
  static const _maxTap = Duration(milliseconds: 450);
  final _downs = <int, (Offset, Duration)>{};

  @override
  Widget build(BuildContext context) {
    CoveyHaptics.enabled = widget.enabled;
    if (!widget.enabled) return widget.child;
    return Listener(
      behavior: HitTestBehavior.translucent,
      onPointerDown: (e) {
        if (e.kind == PointerDeviceKind.touch) {
          _downs[e.pointer] = (e.position, e.timeStamp);
        }
      },
      onPointerMove: (e) {
        final d = _downs[e.pointer];
        if (d != null && (e.position - d.$1).distance > _slop) {
          _downs.remove(e.pointer);
        }
      },
      onPointerCancel: (e) => _downs.remove(e.pointer),
      onPointerUp: (e) {
        final d = _downs.remove(e.pointer);
        if (d == null || e.timeStamp - d.$2 > _maxTap) return;
        if (CircuitTapHaptics.interactiveAt(e.position, viewId: e.viewId)) {
          CoveyHaptics.tick();
        }
      },
      child: widget.child,
    );
  }
}

// ---------------------------------------------------------------------------------------------
// Options sheet
// ---------------------------------------------------------------------------------------------

/// Motion and haptics for Circuit; [onChanged] runs on every switch.
Future<void> showCircuitOptions(
  BuildContext context, {
  required CircuitConfig config,
  required ValueChanged<CircuitConfig> onChanged,
}) => showModalBottomSheet<void>(
  context: context,
  showDragHandle: true,
  useSafeArea: true,
  builder: (_) => _CircuitOptions(initial: config, onChanged: onChanged),
);

class _CircuitOptions extends StatefulWidget {
  const _CircuitOptions({required this.initial, required this.onChanged});
  final CircuitConfig initial;
  final ValueChanged<CircuitConfig> onChanged;

  @override
  State<_CircuitOptions> createState() => _CircuitOptionsState();
}

class _CircuitOptionsState extends State<_CircuitOptions> {
  late CircuitConfig _c = widget.initial;

  void _set(CircuitConfig c) {
    setState(() => _c = c);
    widget.onChanged(c);
  }

  @override
  Widget build(BuildContext context) {
    final text = Theme.of(context).textTheme;
    return Padding(
      padding: const EdgeInsets.fromLTRB(8, 0, 8, 16),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
            child: Text('Circuit', style: text.titleLarge),
          ),
          SwitchListTile(
            key: const ValueKey('circuit-motion'),
            title: const Text('Motion'),
            subtitle: const Text(
              'Slow drifting light. Pauses in the background.',
            ),
            value: _c.motion,
            onChanged: (v) => _set(_c.copyWith(motion: v)),
          ),
          SwitchListTile(
            key: const ValueKey('circuit-haptics'),
            title: const Text('Haptics'),
            subtitle: const Text('A light tick on every tap.'),
            value: _c.haptics,
            onChanged: (v) => _set(_c.copyWith(haptics: v)),
          ),
        ],
      ),
    );
  }
}
