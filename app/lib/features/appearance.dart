import 'dart:convert';
import 'dart:math' as math;
import 'dart:ui' as ui;

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'circuit_theme.dart';

bool isAmoledTheme(String appearance) =>
    appearance == 'amoled' ||
    appearance == 'amoled-green' ||
    appearance == 'amoled-red';

class AmoledStyleConfig {
  const AmoledStyleConfig({
    required this.edgeColor,
    required this.peakColor,
    required this.lineWidth,
    required this.centerGlow,
    this.lineHeight = defaultLineHeight,
    required this.selectedTabColor,
    required this.buttonColor,
    required this.popupBorderColor,
    this.selectedTextColor = 0xff000000,
  });

  final int edgeColor;
  final int peakColor;
  final double lineWidth;
  final double centerGlow;

  /// How much of the screen height the side lines cover, centred (0.1–1.0).
  final double lineHeight;
  final int selectedTabColor;

  static const defaultLineHeight = 0.8;
  static const minLineHeight = 0.1;
  static const maxLineHeight = 1.0;
  final int buttonColor;
  final int popupBorderColor;
  final int selectedTextColor;

  factory AmoledStyleConfig.defaults({bool red = false}) {
    return const AmoledStyleConfig(
      edgeColor: 0xffcc0022,
      peakColor: 0xffff1738,
      lineWidth: 3.0,
      centerGlow: 0.7,
      selectedTabColor: 0xffffffff,
      buttonColor: 0xffffffff,
      popupBorderColor: 0xffffffff,
      selectedTextColor: 0xff000000,
    );
  }

  AmoledStyleConfig copyWith({
    int? edgeColor,
    int? peakColor,
    double? lineWidth,
    double? centerGlow,
    double? lineHeight,
    int? selectedTabColor,
    int? buttonColor,
    int? popupBorderColor,
    int? selectedTextColor,
  }) => AmoledStyleConfig(
    edgeColor: edgeColor ?? this.edgeColor,
    peakColor: peakColor ?? this.peakColor,
    lineWidth: lineWidth ?? this.lineWidth,
    centerGlow: centerGlow ?? this.centerGlow,
    lineHeight: lineHeight ?? this.lineHeight,
    selectedTabColor: selectedTabColor ?? this.selectedTabColor,
    buttonColor: buttonColor ?? this.buttonColor,
    popupBorderColor: popupBorderColor ?? this.popupBorderColor,
    selectedTextColor: selectedTextColor ?? this.selectedTextColor,
  );

  Map<String, dynamic> toJson() => {
    'edge_color': edgeColor,
    'peak_color': peakColor,
    'line_width': lineWidth,
    'center_glow': centerGlow,
    'line_height': lineHeight,
    'selected_tab_color': selectedTabColor,
    'button_color': buttonColor,
    'popup_border_color': popupBorderColor,
    'selected_text_color': selectedTextColor,
  };

  factory AmoledStyleConfig.fromJson(Map<String, dynamic> map) {
    final base = AmoledStyleConfig.defaults();
    return AmoledStyleConfig(
      edgeColor: (map['edge_color'] as num?)?.toInt() ?? base.edgeColor,
      peakColor: (map['peak_color'] as num?)?.toInt() ?? base.peakColor,
      lineWidth: ((map['line_width'] as num?)?.toDouble() ?? base.lineWidth)
          .clamp(1.0, 6.0),
      centerGlow: ((map['center_glow'] as num?)?.toDouble() ?? base.centerGlow)
          .clamp(0.0, 1.0),
      lineHeight: ((map['line_height'] as num?)?.toDouble() ?? base.lineHeight)
          .clamp(minLineHeight, maxLineHeight),
      selectedTabColor:
          (map['selected_tab_color'] as num?)?.toInt() ?? base.selectedTabColor,
      buttonColor: (map['button_color'] as num?)?.toInt() ?? base.buttonColor,
      popupBorderColor:
          (map['popup_border_color'] as num?)?.toInt() ?? base.popupBorderColor,
      selectedTextColor:
          (map['selected_text_color'] as num?)?.toInt() ??
          base.selectedTextColor,
    );
  }
}

AmoledStyleConfig decodeAmoledConfig(
  String? raw, {
  String appearance = 'amoled',
}) {
  if (raw != null && raw.isNotEmpty) {
    try {
      final map = Map<String, dynamic>.from(jsonDecode(raw) as Map);
      return AmoledStyleConfig.fromJson(map);
    } catch (_) {}
  }
  return AmoledStyleConfig.defaults(red: appearance == 'amoled-red');
}

String encodeAmoledConfig(AmoledStyleConfig config) =>
    jsonEncode(config.toJson());

class MatteArtItem {
  const MatteArtItem({
    required this.kind,
    required this.x,
    required this.y,
    required this.scale,
    required this.tilt,
    required this.color,
    required this.foreground,
  });

  final String kind; // 'bird' or 'flower'
  final double x; // normalized 0..1
  final double y; // normalized 0..1
  final double scale;
  final double tilt; // radians
  final int color; // ARGB
  final bool foreground;

  MatteArtItem copyWith({
    String? kind,
    double? x,
    double? y,
    double? scale,
    double? tilt,
    int? color,
    bool? foreground,
  }) => MatteArtItem(
    kind: kind ?? this.kind,
    x: x ?? this.x,
    y: y ?? this.y,
    scale: scale ?? this.scale,
    tilt: tilt ?? this.tilt,
    color: color ?? this.color,
    foreground: foreground ?? this.foreground,
  );

  Map<String, dynamic> toJson() => {
    'kind': kind,
    'x': x,
    'y': y,
    'scale': scale,
    'tilt': tilt,
    'color': color,
    'foreground': foreground,
  };

  factory MatteArtItem.fromJson(Map<String, dynamic> map) => MatteArtItem(
    kind: map['kind'] == 'bird' ? 'bird' : 'flower',
    x: ((map['x'] as num?)?.toDouble() ?? 0.5).clamp(0.0, 1.0),
    y: ((map['y'] as num?)?.toDouble() ?? 0.5).clamp(0.0, 1.0),
    scale: ((map['scale'] as num?)?.toDouble() ?? 0.9).clamp(0.35, 2.2),
    tilt: ((map['tilt'] as num?)?.toDouble() ?? 0.0).clamp(-math.pi, math.pi),
    color: (map['color'] as num?)?.toInt() ?? 0xfff7f3dd,
    foreground: map['foreground'] == true,
  );
}

List<MatteArtItem> defaultMatteItems() => const [
  MatteArtItem(
    kind: 'flower',
    x: 0.54,
    y: 0.06,
    scale: 0.66,
    tilt: 0.0,
    color: 0xfff7f3dd,
    foreground: false,
  ),
  MatteArtItem(
    kind: 'flower',
    x: 0.62,
    y: 0.073,
    scale: 0.5,
    tilt: 0.0,
    color: 0xffe5b93c,
    foreground: false,
  ),
  MatteArtItem(
    kind: 'flower',
    x: 0.95,
    y: 0.36,
    scale: 0.9,
    tilt: 0.0,
    color: 0xfff7f3dd,
    foreground: false,
  ),
  MatteArtItem(
    kind: 'flower',
    x: 0.14307681224385246,
    y: 0.4393474146262887,
    scale: 1.3821195913461535,
    tilt: -0.6678527555774365,
    color: 0xffe5b93c,
    foreground: false,
  ),
  MatteArtItem(
    kind: 'flower',
    x: 0.4108910732581967,
    y: 0.276371662013173,
    scale: 0.96,
    tilt: 0.0,
    color: 0xfff7f3dd,
    foreground: false,
  ),
  MatteArtItem(
    kind: 'flower',
    x: 0.22770315701844263,
    y: 0.8566131067439863,
    scale: 0.74,
    tilt: 0.0,
    color: 0xffe5b93c,
    foreground: false,
  ),
  MatteArtItem(
    kind: 'bird',
    x: 0.8029817174692623,
    y: 0.6783882132373998,
    scale: 1.0,
    tilt: 0.0,
    color: 0xff20231c,
    foreground: false,
  ),
  MatteArtItem(
    kind: 'flower',
    x: 0.8140464907786885,
    y: 0.7160809528923254,
    scale: 0.78,
    tilt: 0.0,
    color: 0xfff7f3dd,
    foreground: false,
  ),
  MatteArtItem(
    kind: 'flower',
    x: 0.6890528944672131,
    y: 0.6667908344072165,
    scale: 0.94,
    tilt: 0.0,
    color: 0xffe5b93c,
    foreground: false,
  ),
  MatteArtItem(
    kind: 'flower',
    x: 0.7372574602971311,
    y: 0.9576274788802979,
    scale: 1.18,
    tilt: 0.7853981633974483,
    color: 0xfff7f3dd,
    foreground: false,
  ),
];

List<MatteArtItem> decodeMatteItems(String? raw) {
  if (raw == null || raw.isEmpty) return defaultMatteItems();
  try {
    final list = jsonDecode(raw) as List;
    if (list.isEmpty) return const [];
    return list
        .take(40)
        .map((e) => MatteArtItem.fromJson(Map<String, dynamic>.from(e as Map)))
        .toList();
  } catch (_) {
    return defaultMatteItems();
  }
}

String encodeMatteItems(List<MatteArtItem> items) =>
    jsonEncode(items.map((e) => e.toJson()).toList());

/// Static decoration: no animation controller, timer, image asset or wake lock.
class AppearanceSurface extends StatelessWidget {
  const AppearanceSurface({
    super.key,
    required this.appearance,
    required this.child,
    this.matteItems,
    this.amoledConfig,
    this.matteNight = false,
    this.circuitConfig = const CircuitConfig(),
  });
  final String appearance;
  final Widget child;
  final List<MatteArtItem>? matteItems;
  final AmoledStyleConfig? amoledConfig;
  final CircuitConfig circuitConfig;

  /// Matte at night: a dark jungle where the birds and flowers glow.
  final bool matteNight;
  @override
  Widget build(BuildContext context) {
    final items = matteItems ?? defaultMatteItems();
    final effectiveAmoled =
        amoledConfig ??
        AmoledStyleConfig.defaults(red: appearance == 'amoled-red');
    final isDarkUi =
        isAmoledTheme(appearance) ||
        isCircuitTheme(appearance) ||
        appearance == 'dark' ||
        Theme.of(context).brightness == Brightness.dark;
    final overlayStyle = SystemUiOverlayStyle(
      statusBarColor: Colors.transparent,
      systemNavigationBarColor: Colors.transparent,
      systemNavigationBarDividerColor: Colors.transparent,
      systemNavigationBarContrastEnforced: false,
      systemStatusBarContrastEnforced: false,
      statusBarIconBrightness: isDarkUi ? Brightness.light : Brightness.dark,
      systemNavigationBarIconBrightness: isDarkUi
          ? Brightness.light
          : Brightness.dark,
    );
    return AnnotatedRegion<SystemUiOverlayStyle>(
      value: overlayStyle,
      child: Stack(
        fit: StackFit.expand,
        children: [
          if (appearance == 'matte')
            ColoredBox(
              color: matteNight
                  ? matteNightBackground
                  : const Color(0xffa3ad4c),
              child: CustomPaint(
                painter: _MattePaperArt(items: items, night: matteNight),
              ),
            ),
          if (isCircuitTheme(appearance))
            CircuitBackdrop(motion: circuitConfig.motion),
          if (isCircuitTheme(appearance))
            CircuitTapHaptics(enabled: circuitConfig.haptics, child: child)
          else
            child,
          if (appearance == 'matte' && items.any((e) => e.foreground))
            Positioned.fill(
              child: IgnorePointer(
                child: CustomPaint(
                  painter: _MatteForegroundArt(items: items, night: matteNight),
                ),
              ),
            ),
          if (isAmoledTheme(appearance))
            Positioned.fill(
              child: IgnorePointer(
                child: CustomPaint(painter: _EdgeGlow(config: effectiveAmoled)),
              ),
            ),
        ],
      ),
    );
  }
}

class _EdgeGlow extends CustomPainter {
  const _EdgeGlow({required this.config});
  final AmoledStyleConfig config;

  @override
  void paint(Canvas canvas, Size size) {
    final inset = (config.lineWidth * 0.5).clamp(0.8, 3.5);
    // Centred; the round caps stay on screen at full height.
    final h = config.lineHeight.clamp(
      AmoledStyleConfig.minLineHeight,
      AmoledStyleConfig.maxLineHeight,
    );
    final top = math.max(size.height * (1 - h) / 2, config.lineWidth / 2);
    final bottom = math.max(
      top,
      math.min(size.height * (1 + h) / 2, size.height - config.lineWidth / 2),
    );
    final left = Offset(inset, top);
    final leftEnd = Offset(inset, bottom);
    final right = Offset(size.width - inset, top);
    final rightEnd = Offset(size.width - inset, bottom);
    final lineRect = Rect.fromLTRB(0, top, size.width, bottom);

    final edgeColor = Color(config.edgeColor);
    final peakColor = Color(config.peakColor);
    const stops = [0.0, 0.20, 0.50, 0.80, 1.0];
    final glowStrength = config.centerGlow;

    if (glowStrength > 0.02) {
      final centerRect = Offset.zero & size;
      final radial = RadialGradient(
        center: Alignment.center,
        radius: 0.72,
        colors: [
          peakColor.withValues(alpha: 0.16 * glowStrength),
          edgeColor.withValues(alpha: 0.07 * glowStrength),
          Colors.transparent,
        ],
        stops: const [0.0, 0.45, 1.0],
      ).createShader(centerRect);
      canvas.drawRect(centerRect, Paint()..shader = radial);
    }

    final haloShader = LinearGradient(
      begin: Alignment.topCenter,
      end: Alignment.bottomCenter,
      stops: stops,
      colors: [
        Colors.transparent,
        edgeColor.withValues(alpha: 0.30 + 0.30 * glowStrength),
        peakColor.withValues(alpha: 0.55 + 0.40 * glowStrength),
        edgeColor.withValues(alpha: 0.30 + 0.30 * glowStrength),
        Colors.transparent,
      ],
    ).createShader(lineRect);

    final coreShader = LinearGradient(
      begin: Alignment.topCenter,
      end: Alignment.bottomCenter,
      stops: stops,
      colors: [
        Colors.transparent,
        edgeColor,
        peakColor,
        edgeColor,
        Colors.transparent,
      ],
    ).createShader(lineRect);

    final haloPaint = Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = config.lineWidth * (2.2 + 1.4 * glowStrength)
      ..strokeCap = StrokeCap.round
      ..shader = haloShader
      ..maskFilter = ui.MaskFilter.blur(
        ui.BlurStyle.normal,
        2.5 + 4.5 * glowStrength,
      );

    final corePaint = Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = config.lineWidth
      ..strokeCap = StrokeCap.round
      ..shader = coreShader;

    canvas.drawLine(left, leftEnd, haloPaint);
    canvas.drawLine(right, rightEnd, haloPaint);
    canvas.drawLine(left, leftEnd, corePaint);
    canvas.drawLine(right, rightEnd, corePaint);
  }

  @override
  bool shouldRepaint(covariant _EdgeGlow oldDelegate) =>
      oldDelegate.config.edgeColor != config.edgeColor ||
      oldDelegate.config.peakColor != config.peakColor ||
      oldDelegate.config.lineWidth != config.lineWidth ||
      oldDelegate.config.centerGlow != config.centerGlow ||
      oldDelegate.config.lineHeight != config.lineHeight;
}

Widget amoledNavIcon(
  BuildContext context,
  IconData icon,
  String appearance, {
  AmoledStyleConfig? config,
}) {
  if (!isAmoledTheme(appearance)) {
    return Icon(icon);
  }
  final cfg =
      config ?? AmoledStyleConfig.defaults(red: appearance == 'amoled-red');
  final tabColor = Color(cfg.selectedTabColor);
  final darkText =
      ThemeData.estimateBrightnessForColor(tabColor) == Brightness.light;
  final selCandidate = Color(cfg.selectedTextColor);
  final darkIcon =
      ThemeData.estimateBrightnessForColor(selCandidate) == Brightness.dark
      ? selCandidate
      : Colors.black;
  final isPureWhite = tabColor.toARGB32() == 0xffffffff;
  final tabEdge = isPureWhite
      ? Colors.white
      : Color.lerp(tabColor, Colors.black, 0.22)!;
  return Container(
    width: 64,
    height: 32,
    decoration: BoxDecoration(
      borderRadius: BorderRadius.circular(16),
      color: isPureWhite ? Colors.white : null,
      gradient: isPureWhite
          ? null
          : LinearGradient(
              begin: Alignment.topCenter,
              end: Alignment.bottomCenter,
              colors: [tabEdge, tabColor, tabEdge],
            ),
      boxShadow: [
        BoxShadow(
          color: tabColor.withValues(alpha: 0.45 + 0.3 * cfg.centerGlow),
          blurRadius: 8 + 6 * cfg.centerGlow,
          spreadRadius: 0.5,
        ),
      ],
    ),
    child: Center(child: Icon(icon, color: darkText ? darkIcon : Colors.white)),
  );
}

ThemeData amoledTheme(String appearance, {AmoledStyleConfig? config}) {
  final cfg =
      config ?? AmoledStyleConfig.defaults(red: appearance == 'amoled-red');
  final btn = Color(cfg.buttonColor);
  final tab = Color(cfg.selectedTabColor);
  final popupBorder = Color(cfg.popupBorderColor);
  final btnDarkFg =
      ThemeData.estimateBrightnessForColor(btn) == Brightness.light;
  final tabDarkFg =
      ThemeData.estimateBrightnessForColor(tab) == Brightness.light;
  final selCandidate = Color(cfg.selectedTextColor);
  final selDark =
      ThemeData.estimateBrightnessForColor(selCandidate) == Brightness.dark
      ? selCandidate
      : Colors.black;
  final neon = btn;
  final scheme =
      ColorScheme.fromSeed(
        seedColor: neon,
        brightness: Brightness.dark,
      ).copyWith(
        primary: btn,
        onPrimary: btnDarkFg ? selDark : Colors.white,
        primaryContainer: btn.withValues(alpha: 0.22),
        onPrimaryContainer: btn,
        secondary: tab,
        onSecondary: tabDarkFg ? selDark : Colors.white,
        secondaryContainer: tab,
        onSecondaryContainer: tabDarkFg ? selDark : Colors.white,
        tertiary: Color(cfg.peakColor),
        onTertiary: Colors.black,
        surface: Colors.black,
        surfaceContainer: Colors.black,
        surfaceContainerLow: Colors.black,
        surfaceContainerHigh: const Color(0xff080808),
        surfaceContainerHighest: const Color(0xff111111),
      );
  final isPureWhiteBtn = btn.toARGB32() == 0xffffffff;
  final btnEdge = isPureWhiteBtn
      ? Colors.white
      : Color.lerp(btn, Colors.black, 0.20)!;
  return ThemeData(
    colorScheme: scheme,
    scaffoldBackgroundColor: Colors.black,
    useMaterial3: true,
    pageTransitionsTheme: PageTransitionsTheme(
      builders: {
        ...const PageTransitionsTheme().builders,
        TargetPlatform.android: const FadeForwardsPageTransitionsBuilder(
          backgroundColor: Colors.transparent,
        ),
        TargetPlatform.linux: const FadeForwardsPageTransitionsBuilder(
          backgroundColor: Colors.transparent,
        ),
        TargetPlatform.windows: const FadeForwardsPageTransitionsBuilder(
          backgroundColor: Colors.transparent,
        ),
      },
    ),
    appBarTheme: const AppBarTheme(
      backgroundColor: Colors.black,
      surfaceTintColor: Colors.transparent,
    ),
    navigationBarTheme: NavigationBarThemeData(
      backgroundColor: Colors.black,
      indicatorColor: tab,
      iconTheme: WidgetStateProperty.resolveWith(
        (states) => IconThemeData(
          color: states.contains(WidgetState.selected)
              ? (tabDarkFg ? selDark : Colors.white)
              : Colors.white70,
        ),
      ),
      surfaceTintColor: Colors.transparent,
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: ButtonStyle(
        foregroundColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.disabled)
              ? Colors.white38
              : (btnDarkFg ? selDark : Colors.white),
        ),
        iconColor: WidgetStateProperty.resolveWith(
          (s) => s.contains(WidgetState.disabled)
              ? Colors.white38
              : (btnDarkFg ? selDark : Colors.white),
        ),
        backgroundColor: WidgetStateProperty.all(Colors.transparent),
        elevation: WidgetStateProperty.all(0),
        shape: WidgetStateProperty.all(const StadiumBorder()),
        backgroundBuilder: (context, states, child) {
          if (states.contains(WidgetState.disabled)) {
            return DecoratedBox(
              decoration: BoxDecoration(
                color: const Color(0xff181818),
                borderRadius: BorderRadius.circular(24),
              ),
              child: child,
            );
          }
          return DecoratedBox(
            decoration: BoxDecoration(
              borderRadius: BorderRadius.circular(24),
              color: isPureWhiteBtn ? Colors.white : null,
              gradient: isPureWhiteBtn
                  ? null
                  : LinearGradient(
                      begin: Alignment.topCenter,
                      end: Alignment.bottomCenter,
                      colors: [btnEdge, neon, btnEdge],
                    ),
              boxShadow: [
                BoxShadow(
                  color: neon.withValues(alpha: 0.45),
                  blurRadius: 10,
                  spreadRadius: 0.5,
                ),
              ],
            ),
            child: child,
          );
        },
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: ButtonStyle(
        foregroundColor: WidgetStateProperty.all(neon),
        side: WidgetStateProperty.all(
          BorderSide(color: neon.withValues(alpha: 0.72), width: 1.2),
        ),
        shape: WidgetStateProperty.all(const StadiumBorder()),
        backgroundBuilder: (context, states, child) => DecoratedBox(
          decoration: BoxDecoration(
            color: Colors.black,
            borderRadius: BorderRadius.circular(24),
            boxShadow: [
              BoxShadow(color: neon.withValues(alpha: 0.18), blurRadius: 8),
            ],
          ),
          child: child,
        ),
      ),
    ),
    textButtonTheme: TextButtonThemeData(
      style: TextButton.styleFrom(foregroundColor: neon),
    ),
    checkboxTheme: CheckboxThemeData(
      fillColor: WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.selected) ? neon : Colors.transparent,
      ),
      checkColor: WidgetStateProperty.all(Colors.black),
      side: BorderSide(color: neon, width: 1.8),
    ),
    switchTheme: SwitchThemeData(
      thumbColor: WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.selected) ? Colors.black : Colors.white70,
      ),
      trackColor: WidgetStateProperty.resolveWith(
        (s) =>
            s.contains(WidgetState.selected) ? neon : const Color(0xff1a1a1a),
      ),
    ),
    radioTheme: RadioThemeData(
      fillColor: WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.selected) ? neon : Colors.white70,
      ),
    ),
    listTileTheme: ListTileThemeData(
      selectedColor: selDark,
      selectedTileColor: Colors.white,
    ),
    chipTheme: ChipThemeData(
      backgroundColor: const Color(0xff101010),
      selectedColor: Colors.white,
      secondarySelectedColor: Colors.white,
      checkmarkColor: selDark,
      color: WidgetStateProperty.resolveWith(
        (s) => s.contains(WidgetState.selected)
            ? Colors.white
            : const Color(0xff101010),
      ),
      labelStyle: TextStyle(
        color: WidgetStateColor.resolveWith(
          (s) => s.contains(WidgetState.selected) ? selDark : Colors.white,
        ),
        fontWeight: FontWeight.w600,
      ),
      secondaryLabelStyle: TextStyle(
        color: selDark,
        fontWeight: FontWeight.w700,
      ),
      side: WidgetStateBorderSide.resolveWith(
        (s) => BorderSide(
          color: s.contains(WidgetState.selected)
              ? btn
              : btn.withValues(alpha: 0.65),
          width: 1.2,
        ),
      ),
    ),
    textSelectionTheme: TextSelectionThemeData(
      selectionColor: Colors.white.withValues(alpha: 0.36),
      cursorColor: Colors.white,
      selectionHandleColor: btn,
    ),
    progressIndicatorTheme: ProgressIndicatorThemeData(
      color: neon,
      linearTrackColor: const Color(0xff141414),
    ),
    canvasColor: const Color(0xff0a0a0a),
    inputDecorationTheme: InputDecorationTheme(
      filled: true,
      fillColor: const Color(0xff060606),
      border: OutlineInputBorder(
        borderRadius: BorderRadius.circular(16),
        borderSide: BorderSide(color: neon.withValues(alpha: 0.45), width: 1.0),
      ),
      enabledBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(16),
        borderSide: BorderSide(color: neon.withValues(alpha: 0.45), width: 1.0),
      ),
      focusedBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(16),
        borderSide: BorderSide(color: neon, width: 2.0),
      ),
    ),
    popupMenuTheme: PopupMenuThemeData(
      color: const Color(0xff0a0a0a),
      surfaceTintColor: Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(16),
        side: BorderSide(color: popupBorder.withValues(alpha: 0.8), width: 1.3),
      ),
    ),
    menuTheme: MenuThemeData(
      style: MenuStyle(
        backgroundColor: const WidgetStatePropertyAll(Color(0xff0a0a0a)),
        surfaceTintColor: const WidgetStatePropertyAll(Colors.transparent),
        shape: WidgetStatePropertyAll(
          RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(16),
            side: BorderSide(
              color: popupBorder.withValues(alpha: 0.8),
              width: 1.3,
            ),
          ),
        ),
      ),
    ),
    dropdownMenuTheme: DropdownMenuThemeData(
      menuStyle: MenuStyle(
        backgroundColor: const WidgetStatePropertyAll(Color(0xff0a0a0a)),
        surfaceTintColor: const WidgetStatePropertyAll(Colors.transparent),
        shape: WidgetStatePropertyAll(
          RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(16),
            side: BorderSide(
              color: popupBorder.withValues(alpha: 0.8),
              width: 1.3,
            ),
          ),
        ),
      ),
    ),
    cardTheme: const CardThemeData(
      color: Color(0xff060606),
      surfaceTintColor: Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.all(Radius.circular(16)),
        side: BorderSide(color: Color(0xff1b1b1b), width: 0.8),
      ),
    ),
    dialogTheme: DialogThemeData(
      backgroundColor: const Color(0xff0a0a0a),
      surfaceTintColor: Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(20),
        side: BorderSide(color: popupBorder.withValues(alpha: 0.8), width: 1.4),
      ),
    ),
  );
}

/// The Matte night sky behind the art.
const matteNightBackground = Color(0xff0c1710);

class _MattePaperArt extends CustomPainter {
  const _MattePaperArt({required this.items, this.night = false});
  final List<MatteArtItem> items;
  final bool night;

  @override
  void paint(Canvas canvas, Size size) {
    if (night) {
      paintMatteNight(canvas, size);
      final lit = matteLitFlowers(items);
      for (final item in items) {
        if (!item.foreground) {
          drawMatteItem(
            canvas,
            size,
            item,
            night: true,
            lit: lit.contains(item),
          );
        }
      }
      return;
    }
    // Soft olive-moss watercolor washes so the edges evoke the reference meadow
    // while keeping center text high-contrast against the matte sage paper.
    final wash = Paint()
      ..color = const Color(0x5584902c)
      ..maskFilter = const ui.MaskFilter.blur(ui.BlurStyle.normal, 48);
    canvas.drawCircle(Offset(size.width * 0.12, size.height * 0.14), 140, wash);
    canvas.drawCircle(Offset(size.width * 0.88, size.height * 0.22), 160, wash);
    canvas.drawOval(
      Rect.fromLTWH(
        -40,
        size.height * 0.72,
        size.width + 80,
        size.height * 0.35,
      ),
      Paint()
        ..color = const Color(0x6684902c)
        ..maskFilter = const ui.MaskFilter.blur(ui.BlurStyle.normal, 36),
    );

    // Paper grain speckle.
    final grain = Paint()
      ..color = const Color(0x1438421d)
      ..strokeWidth = 0.75;
    var value = 739391;
    for (var i = 0; i < 1600; i++) {
      value = (value * 48271) % 2147483647;
      final x = value / 2147483647 * size.width;
      value = (value * 48271) % 2147483647;
      final y = value / 2147483647 * size.height;
      canvas.drawLine(Offset(x, y), Offset(x + 0.9, y + 0.15), grain);
    }

    for (final item in items) {
      if (!item.foreground) {
        drawMatteItem(canvas, size, item);
      }
    }
  }

  @override
  bool shouldRepaint(covariant _MattePaperArt oldDelegate) =>
      oldDelegate.items != items || oldDelegate.night != night;
}

class _MatteForegroundArt extends CustomPainter {
  const _MatteForegroundArt({required this.items, this.night = false});
  final List<MatteArtItem> items;
  final bool night;

  @override
  void paint(Canvas canvas, Size size) {
    final lit = night ? matteLitFlowers(items) : const <MatteArtItem>{};
    for (final item in items) {
      if (item.foreground) {
        drawMatteItem(
          canvas,
          size,
          item,
          night: night,
          lit: lit.contains(item),
        );
      }
    }
  }

  @override
  bool shouldRepaint(covariant _MatteForegroundArt oldDelegate) =>
      oldDelegate.items != items || oldDelegate.night != night;
}

/// A jungle at night: deep leaf-dark sky, moonlight from the upper right,
/// canopy shadows along the edges and still fireflies. Static, like the day
/// paper: no animation or timer.
void paintMatteNight(Canvas canvas, Size size) {
  final rect = Offset.zero & size;
  canvas.drawRect(
    rect,
    Paint()
      ..shader = const LinearGradient(
        begin: Alignment.topCenter,
        end: Alignment.bottomCenter,
        colors: [Color(0xff08110c), Color(0xff0c1a12), Color(0xff112619)],
        stops: [0.0, 0.55, 1.0],
      ).createShader(rect),
  );
  // Moonlight.
  // In the open middle of the top bar, clear of the title and the actions.
  final moon = Offset(size.width * 0.40, size.height * 0.04);
  canvas.drawCircle(
    moon,
    math.max(size.width, size.height) * 0.42,
    Paint()
      ..shader =
          RadialGradient(
            colors: [
              const Color(0xffcfe8d2).withValues(alpha: 0.16),
              const Color(0xff9fd4b0).withValues(alpha: 0.05),
              Colors.transparent,
            ],
            stops: const [0.0, 0.35, 1.0],
          ).createShader(
            Rect.fromCircle(
              center: moon,
              radius: math.max(size.width, size.height) * 0.42,
            ),
          ),
  );
  canvas.drawCircle(
    moon,
    12,
    Paint()
      ..color = const Color(0xffeef6e4).withValues(alpha: 0.6)
      ..maskFilter = const ui.MaskFilter.blur(ui.BlurStyle.normal, 5),
  );
  // Canopy shadows.
  final canopy = Paint()
    ..color = const Color(0xcc040905)
    ..maskFilter = const ui.MaskFilter.blur(ui.BlurStyle.normal, 42);
  canvas.drawCircle(Offset(size.width * 0.04, size.height * 0.10), 170, canopy);
  canvas.drawCircle(Offset(size.width * 0.30, -40), 150, canopy);
  canvas.drawOval(
    Rect.fromLTWH(-60, size.height * 0.78, size.width + 120, size.height * 0.4),
    canopy,
  );
  // Fireflies.
  var value = 913337;
  double next() {
    value = (value * 48271) % 2147483647;
    return value / 2147483647;
  }

  final glow = Paint()
    ..maskFilter = const ui.MaskFilter.blur(ui.BlurStyle.normal, 7);
  final core = Paint();
  // A few drifting through the dark; most gather around the flowers that
  // carry their own light (drawn with those flowers).
  final count = (size.width * size.height / 90000).clamp(5, 18).round();
  for (var i = 0; i < count; i++) {
    final p = Offset(next() * size.width, next() * size.height);
    final bright = 0.45 + 0.55 * next();
    final r = 1.2 + 1.6 * next();
    glow.color = const Color(0xffdff77a).withValues(alpha: 0.42 * bright);
    core.color = const Color(0xfff6ffc8).withValues(alpha: 0.9 * bright);
    canvas.drawCircle(p, r * 4.2, glow);
    canvas.drawCircle(p, r, core);
  }
}

/// The flowers that carry their own light at night; the rest stay dark
/// silhouettes. About a third, chosen from each flower's position and color so
/// the choice is stable between frames and restarts, and at least one when
/// there are flowers.
Set<MatteArtItem> matteLitFlowers(List<MatteArtItem> items) {
  final flowers = [
    for (final item in items)
      if (item.kind != 'bird') item,
  ];
  final lit = <MatteArtItem>{
    for (final f in flowers)
      if (_matteSeed(f) % 100 < 34) f,
  };
  if (lit.isEmpty && flowers.isNotEmpty) {
    lit.add(flowers.reduce((a, b) => _matteSeed(a) <= _matteSeed(b) ? a : b));
  }
  return lit;
}

int _matteSeed(MatteArtItem item) =>
    (((item.x * 10000).round() * 73856093) ^
        ((item.y * 10000).round() * 19349663) ^
        (item.color * 83492791)) &
    0x7fffffff;

/// Glow color for a matte item at night: flowers glow in their petal color,
/// birds in pale moonlight.
Color _matteGlow(MatteArtItem item) {
  if (item.kind == 'bird') return const Color(0xff9fe8d0);
  final petal = Color(item.color);
  return petal.computeLuminance() < 0.08 ? const Color(0xffe9f7a0) : petal;
}

void drawMatteItem(
  Canvas canvas,
  Size size,
  MatteArtItem item, {
  bool night = false,
  bool lit = false,
}) {
  final center = Offset(size.width * item.x, size.height * item.y);
  final bird = item.kind == 'bird';
  // At night only lit flowers (and birds, in moonlight) glow.
  if (night && (bird || lit)) {
    final glow = _matteGlow(item);
    final radius = (bird ? 46.0 : 26.0) * item.scale;
    final focus = bird ? center : center + Offset(0, -6 * item.scale);
    canvas.drawCircle(
      focus,
      radius * 1.9,
      Paint()
        ..color = glow.withValues(alpha: bird ? 0.16 : 0.22)
        ..maskFilter = ui.MaskFilter.blur(ui.BlurStyle.normal, radius),
    );
    canvas.drawCircle(
      focus,
      radius,
      Paint()
        ..color = glow.withValues(alpha: bird ? 0.30 : 0.45)
        ..maskFilter = ui.MaskFilter.blur(ui.BlurStyle.normal, radius * 0.45),
    );
  }
  if (bird) {
    _drawCoolCrow(
      canvas,
      center,
      item.scale,
      bodyColor: Color(item.color),
      tilt: item.tilt,
    );
  } else {
    _drawFlower(
      canvas,
      center,
      Color(item.color),
      item.scale,
      tilt: item.tilt,
      silhouette: night && !lit,
    );
    if (night && lit) _drawFlowerFireflies(canvas, center, item);
  }
}

/// Two or three fireflies hovering around a lit flower.
void _drawFlowerFireflies(Canvas canvas, Offset center, MatteArtItem item) {
  var value = _matteSeed(item) | 1;
  double next() {
    value = (value * 48271) % 2147483647;
    return value / 2147483647;
  }

  final glow = Paint()
    ..maskFilter = const ui.MaskFilter.blur(ui.BlurStyle.normal, 6);
  final core = Paint();
  final count = 2 + (next() * 2).floor();
  for (var i = 0; i < count; i++) {
    final angle = next() * 2 * math.pi;
    final distance = (24 + 30 * next()) * item.scale;
    final p =
        center + Offset(math.cos(angle), math.sin(angle) - 0.4) * distance;
    final bright = 0.55 + 0.45 * next();
    final r = (1.1 + 1.2 * next()) * item.scale.clamp(0.7, 1.4);
    glow.color = const Color(0xffdff77a).withValues(alpha: 0.45 * bright);
    core.color = const Color(0xfff6ffc8).withValues(alpha: 0.92 * bright);
    canvas.drawCircle(p, r * 4, glow);
    canvas.drawCircle(p, r, core);
  }
}

abstract final class _MatteMeadowArt {
  static const ink = Color(0xff1b1e14);
  static const cream = Color(0xfff7f3dd);
  static const gold = Color(0xffe5b93c);
  static const leaf = Color(0xff5c7e22);
}

void _drawFlower(
  Canvas canvas,
  Offset center,
  Color petalColor,
  double s, {
  double tilt = 0,
  bool silhouette = false,
}) {
  // A flower in the dark: the shape is there, the color is not.
  const night = Color(0xff09130c);
  Color dim(Color c, double t) => silhouette ? Color.lerp(c, night, t)! : c;
  final dayPetal = petalColor;
  petalColor = dim(petalColor, 0.86);
  final leafColor = dim(_MatteMeadowArt.leaf, 0.72);
  final outline = Paint()
    ..color = silhouette ? const Color(0xff1f3527) : _MatteMeadowArt.ink
    ..style = PaintingStyle.stroke
    ..strokeWidth = 1.9 * s
    ..strokeJoin = StrokeJoin.round;
  final stemBottom = center + Offset(0, 34 * s);

  if (tilt != 0) {
    canvas.save();
    canvas.translate(stemBottom.dx, stemBottom.dy);
    canvas.rotate(tilt);
    canvas.translate(-stemBottom.dx, -stemBottom.dy);
  }

  canvas.drawOval(
    Rect.fromCenter(
      center: stemBottom + Offset(0, 2 * s),
      width: 22 * s,
      height: 6 * s,
    ),
    Paint()..color = const Color(0x381b1e14),
  );
  canvas.drawLine(
    center + Offset(0, 6 * s),
    stemBottom,
    Paint()
      ..color = _MatteMeadowArt.ink
      ..strokeWidth = 2.2 * s
      ..strokeCap = StrokeCap.round,
  );

  for (final dir in [-1.0, 1.0]) {
    final leaf = Path()
      ..moveTo(stemBottom.dx, stemBottom.dy - 4 * s)
      ..quadraticBezierTo(
        stemBottom.dx + dir * 12 * s,
        stemBottom.dy - 14 * s,
        stemBottom.dx + dir * 14 * s,
        stemBottom.dy - 6 * s,
      )
      ..quadraticBezierTo(
        stemBottom.dx + dir * 8 * s,
        stemBottom.dy + 1 * s,
        stemBottom.dx,
        stemBottom.dy - 4 * s,
      );
    canvas.drawPath(leaf, Paint()..color = leafColor);
    canvas.drawPath(leaf, outline);
  }

  final petalFill = Paint()..color = petalColor;
  for (var i = 0; i < 5; i++) {
    final angle = i * (2 * 3.14159265 / 5) - 3.14159265 / 2;
    canvas.save();
    canvas.translate(center.dx, center.dy);
    canvas.rotate(angle);
    final rect = Rect.fromCenter(
      center: Offset(0, -8.5 * s),
      width: 8.5 * s,
      height: 11 * s,
    );
    canvas.drawOval(rect, petalFill);
    canvas.drawOval(rect, outline);
    canvas.restore();
  }

  final centerColor = dim(
    dayPetal == _MatteMeadowArt.gold
        ? const Color(0xffd47922)
        : _MatteMeadowArt.gold,
    0.78,
  );
  canvas.drawCircle(center, 4.6 * s, Paint()..color = centerColor);
  canvas.drawCircle(center, 4.6 * s, outline);

  if (tilt != 0) {
    canvas.restore();
  }
}

void _drawCoolCrow(
  Canvas canvas,
  Offset center,
  double s, {
  Color bodyColor = const Color(0xff20231c),
  double tilt = 0,
}) {
  canvas.save();
  canvas.translate(center.dx, center.dy);
  if (tilt != 0) {
    canvas.rotate(tilt);
  }
  canvas.scale(s, s);

  final bodyFill = Paint()..color = bodyColor;
  final outline = Paint()
    ..color = _MatteMeadowArt.ink
    ..style = PaintingStyle.stroke
    ..strokeWidth = 2.4
    ..strokeJoin = StrokeJoin.round;

  canvas.drawOval(
    Rect.fromCenter(center: const Offset(-4, 24), width: 108, height: 14),
    Paint()..color = const Color(0x3a1b1e14),
  );

  final leg = Paint()
    ..color = const Color(0xff6b7068)
    ..strokeWidth = 4.2
    ..strokeCap = StrokeCap.round;
  canvas.drawLine(const Offset(-28, 10), const Offset(-54, 18), leg);
  canvas.drawLine(const Offset(-20, 14), const Offset(-46, 23), leg);
  canvas.drawLine(const Offset(-54, 18), const Offset(-62, 14), leg);
  canvas.drawLine(const Offset(-54, 18), const Offset(-63, 21), leg);

  final body = Path()
    ..moveTo(-36, 10)
    ..quadraticBezierTo(-18, -14, 16, -16)
    ..quadraticBezierTo(44, -18, 48, 0)
    ..quadraticBezierTo(44, 18, 12, 21)
    ..quadraticBezierTo(-24, 24, -36, 10)
    ..close();
  canvas.drawPath(body, bodyFill);
  canvas.drawPath(body, outline);

  canvas.drawCircle(const Offset(26, -18), 16, bodyFill);
  canvas.drawCircle(const Offset(26, -18), 16, outline);
  final tuft = Path()
    ..moveTo(26, -33)
    ..lineTo(31, -41)
    ..lineTo(33, -32)
    ..lineTo(39, -38)
    ..lineTo(37, -28);
  canvas.drawPath(tuft, bodyFill);

  final beak = Path()
    ..moveTo(14, -20)
    ..lineTo(-2, -16)
    ..lineTo(14, -10)
    ..close();
  canvas.drawPath(beak, Paint()..color = const Color(0xff7f8580));
  canvas.drawPath(beak, outline);

  final glassPaint = Paint()..color = const Color(0xff11130e);
  final lens1 = RRect.fromRectAndRadius(
    const Rect.fromLTWH(10, -28, 12, 9),
    const Radius.circular(2.5),
  );
  final lens2 = RRect.fromRectAndRadius(
    const Rect.fromLTWH(23, -27, 13, 9),
    const Radius.circular(2.5),
  );
  canvas.drawRRect(lens1, glassPaint);
  canvas.drawRRect(lens2, glassPaint);
  canvas.drawLine(
    const Offset(36, -23),
    const Offset(42, -20),
    Paint()
      ..color = _MatteMeadowArt.ink
      ..strokeWidth = 2.0,
  );
  final shine = Paint()
    ..color = _MatteMeadowArt.cream
    ..strokeWidth = 1.6
    ..strokeCap = StrokeCap.round;
  canvas.drawLine(const Offset(13, -26), const Offset(16, -21), shine);
  canvas.drawLine(const Offset(27, -25), const Offset(30, -20), shine);

  canvas.restore();
}

/// The Matte theme. [night] turns the meadow into a jungle at night: dark
/// leaf cards with moss-glow edges, pale moonlit text and firefly-gold
/// buttons.
ThemeData mattePaperTheme({bool night = false}) {
  // "ink" is text and outlines, "cream" the card surface, "olive" the
  // primary accent, "gold" the filled buttons and "onGold" their text.
  final ink = night ? const Color(0xffe4ecd2) : const Color(0xff1b1e14);
  final cream = night ? const Color(0xff142219) : const Color(0xfff7f3dd);
  final olive = night ? const Color(0xffa9d46a) : const Color(0xff4e5c1f);
  final gold = night ? const Color(0xfff0c94e) : const Color(0xffe5b93c);
  final onGold = night ? const Color(0xff10170f) : ink;
  final line = night ? const Color(0xff4f8457) : ink;
  final shadow = night ? const Color(0xff5fd08a) : ink;
  final scheme =
      ColorScheme.fromSeed(
        seedColor: olive,
        brightness: night ? Brightness.dark : Brightness.light,
      ).copyWith(
        primary: olive,
        onPrimary: night ? const Color(0xff0e160d) : cream,
        primaryContainer: night
            ? const Color(0xff27462b)
            : const Color(0xffdbe4a0),
        onPrimaryContainer: ink,
        secondary: gold,
        onSecondary: onGold,
        secondaryContainer: night
            ? const Color(0xff4a3e14)
            : const Color(0xfff0dda1),
        onSecondaryContainer: ink,
        tertiary: night ? const Color(0xff86c08a) : const Color(0xff69753b),
        onTertiary: night ? const Color(0xff0e160d) : cream,
        tertiaryContainer: night
            ? const Color(0xff213a27)
            : const Color(0xffd7dec1),
        onTertiaryContainer: ink,
        surface: cream,
        onSurface: ink,
        onSurfaceVariant: night
            ? const Color(0xffa7b898)
            : const Color(0xff4b503a),
        surfaceContainerLow: night
            ? const Color(0xff1a2b1f)
            : const Color(0xffede9c9),
        surfaceContainer: night
            ? const Color(0xff1a2b1f)
            : const Color(0xffede9c9),
        surfaceContainerHighest: night
            ? const Color(0xff233829)
            : const Color(0xffe6e6c7),
        inverseSurface: night ? ink : cream,
        onInverseSurface: night ? cream : ink,
        outline: line,
      );
  final border = BorderSide(color: line, width: 2.0);
  final pillShape = RoundedRectangleBorder(
    borderRadius: BorderRadius.circular(18),
    side: border,
  );
  return ThemeData(
    colorScheme: scheme,
    useMaterial3: true,
    canvasColor: cream,
    scaffoldBackgroundColor: Colors.transparent,
    // The paper art lives behind Navigator. Android's default route fade
    // otherwise paints ColorScheme.surface (cream) across it during a push/pop.
    pageTransitionsTheme: PageTransitionsTheme(
      builders: {
        ...const PageTransitionsTheme().builders,
        TargetPlatform.android: const PredictiveBackPageTransitionsBuilder(
          fallbackColor: Colors.transparent,
        ),
        TargetPlatform.linux: const FadeForwardsPageTransitionsBuilder(
          backgroundColor: Colors.transparent,
        ),
        TargetPlatform.windows: const FadeForwardsPageTransitionsBuilder(
          backgroundColor: Colors.transparent,
        ),
      },
    ),
    appBarTheme: AppBarTheme(
      backgroundColor: Colors.transparent,
      foregroundColor: ink,
      actionsIconTheme: IconThemeData(color: night ? ink : cream),
      surfaceTintColor: Colors.transparent,
      elevation: 0,
      scrolledUnderElevation: 0,
    ),
    navigationBarTheme: NavigationBarThemeData(
      backgroundColor: Colors.transparent,
      indicatorColor: cream,
      indicatorShape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(14),
        side: BorderSide(color: line, width: 1.8),
      ),
      surfaceTintColor: Colors.transparent,
      elevation: 0,
    ),
    cardTheme: CardThemeData(
      color: cream,
      elevation: 3,
      shadowColor: shadow,
      surfaceTintColor: Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(20),
        side: border,
      ),
    ),
    dialogTheme: DialogThemeData(
      backgroundColor: cream,
      surfaceTintColor: Colors.transparent,
      elevation: 4,
      shadowColor: shadow,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(22),
        side: BorderSide(color: line, width: 2.2),
      ),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        backgroundColor: gold,
        foregroundColor: onGold,
        disabledBackgroundColor: night
            ? const Color(0xff2b3a2c)
            : const Color(0xffd7cf9e),
        disabledForegroundColor: night
            ? const Color(0xff7d8a74)
            : const Color(0xff6b6e56),
        elevation: 2,
        shadowColor: shadow,
        padding: const EdgeInsets.symmetric(horizontal: 18, vertical: 12),
        shape: pillShape,
      ),
    ),
    outlinedButtonTheme: OutlinedButtonThemeData(
      style: OutlinedButton.styleFrom(
        backgroundColor: cream,
        foregroundColor: ink,
        side: border,
        elevation: 2,
        shadowColor: shadow,
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
        shape: pillShape,
      ),
    ),
    textButtonTheme: TextButtonThemeData(
      style: TextButton.styleFrom(
        foregroundColor: ink,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
      ),
    ),
    inputDecorationTheme: InputDecorationTheme(
      filled: true,
      fillColor: cream,
      border: OutlineInputBorder(
        borderRadius: BorderRadius.circular(16),
        borderSide: border,
      ),
      enabledBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(16),
        borderSide: border,
      ),
      focusedBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(16),
        borderSide: BorderSide(color: night ? olive : ink, width: 2.5),
      ),
    ),
    bannerTheme: MaterialBannerThemeData(
      backgroundColor: cream,
      surfaceTintColor: Colors.transparent,
    ),
    snackBarTheme: SnackBarThemeData(
      backgroundColor: cream,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(16),
        side: border,
      ),
      behavior: SnackBarBehavior.floating,
    ),
    popupMenuTheme: PopupMenuThemeData(
      color: cream,
      surfaceTintColor: Colors.transparent,
      elevation: 4,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(16),
        side: border,
      ),
    ),
    menuTheme: MenuThemeData(
      style: MenuStyle(
        backgroundColor: WidgetStatePropertyAll(cream),
        surfaceTintColor: const WidgetStatePropertyAll(Colors.transparent),
        shape: WidgetStatePropertyAll(
          RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(16),
            side: border,
          ),
        ),
      ),
    ),
    dropdownMenuTheme: DropdownMenuThemeData(
      menuStyle: MenuStyle(
        backgroundColor: WidgetStatePropertyAll(cream),
        surfaceTintColor: const WidgetStatePropertyAll(Colors.transparent),
        shape: WidgetStatePropertyAll(
          RoundedRectangleBorder(
            borderRadius: BorderRadius.circular(16),
            side: border,
          ),
        ),
      ),
    ),
    dividerColor: night ? const Color(0xff345339) : const Color(0xff7f8a36),
  );
}
