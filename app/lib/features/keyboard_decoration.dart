// Light effects for Covey's keyboards (static color, RGB borders, breathing, shine), the terminal window border, the agent chat composer, and text boxes across every screen on one shared clock.
import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;
import 'dart:ui' show ClipOp, lerpDouble;

import 'package:flutter/scheduler.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'appearance.dart';
import 'covey_keyboard.dart' show CoveyKeyboardService;
import 'local_terminal.dart'
    show
        TerminalKeyboardConfig,
        coveyKeyBorderColor,
        UnexpectedKeyboardLayer,
        UnexpectedTextKeyboard;

enum KeyboardLightDirection {
  keyOrder('By key order', Alignment.topLeft),
  leftToRight('Left center → right center', Alignment.centerLeft),
  rightToLeft('Right center → left center', Alignment.centerRight),
  topToBottom('Top center → bottom center', Alignment.topCenter),
  bottomToTop('Bottom center → top center', Alignment.bottomCenter),
  topLeftToBottomRight('Top left → bottom right', Alignment.topLeft),
  bottomRightToTopLeft('Bottom right → top left', Alignment.bottomRight),
  topRightToBottomLeft('Top right → bottom left', Alignment.topRight),
  bottomLeftToTopRight('Bottom left → top right', Alignment.bottomLeft);

  const KeyboardLightDirection(this.label, this.begin);

  final String label;
  final Alignment begin;

  Alignment get end => -begin;

  double position(Offset center) {
    final x = (begin.x < 0 ? center.dx : 1 - center.dx) * begin.x.abs();
    final y = (begin.y < 0 ? center.dy : 1 - center.dy) * begin.y.abs();
    return (x + y) / (begin.x.abs() + begin.y.abs());
  }
}

/// Light effects for Covey's keyboards (Termux & Keyboard Settings → Keyboard decoration).
///
/// Everything here is paint only: the effects never change key sizes, touch targets or what a
/// key types. They animate only while a keyboard is on screen and Covey is in front, and stand
/// still when the system asks for reduced motion.
class KeyboardDecor {
  const KeyboardDecor({
    this.enabled = false,
    this.staticBorder = false,
    this.staticColor = 0xff00e5ff,
    this.rgbBorders = true,
    this.rgbDirection = KeyboardLightDirection.keyOrder,
    this.breathing = false,
    this.breathingColor = 0,
    this.shine = true,
    this.shineDirection = KeyboardLightDirection.keyOrder,
    this.speed = 1.0,
    this.brightness = 0.7,
    this.glowWidth = 2.5,
    this.covey = true,
    this.terminal = true,
    this.window = true,
    this.chat = true,
  });

  /// Master decorations switch. Off by default.
  final bool enabled;

  /// Lights key, terminal and text-box borders steadily with [staticColor] (no animation).
  final bool staticBorder;

  /// An opaque ARGB color for [staticBorder], or zero to use the theme accent.
  final int staticColor;

  /// A rainbow wave across the key borders.
  final bool rgbBorders;
  final KeyboardLightDirection rgbDirection;

  /// The key borders slowly brighten and dim while staying visible.
  final bool breathing;

  /// An opaque ARGB preset, or zero to use the theme colors.
  final int breathingColor;

  /// A tinted highlight that sweeps across the key borders.
  final bool shine;
  final KeyboardLightDirection shineDirection;

  /// 0.25–3×.
  final double speed;

  /// 0.1–1.
  final double brightness;

  /// Key border thickness, 1–6 px.
  final double glowWidth;

  /// Apply to the keyboard in text boxes.
  final bool covey;

  /// Apply to the terminal's keyboard.
  final bool terminal;

  /// Also light the terminal window's border, in step with the keys.
  final bool window;

  /// Also light the agent chat's composer, Send button and text boxes on every screen.
  final bool chat;

  static const minSpeed = 0.25, maxSpeed = 3.0;
  static const minBrightness = 0.1, maxBrightness = 1.0;
  static const minGlow = 1.0, maxGlow = 6.0;

  bool get anyEffect => staticBorder || rgbBorders || breathing || shine;
  bool get needsAnimation => rgbBorders || breathing || shine;
  bool get active => enabled && anyEffect;

  /// Whether the effects show on one keyboard.
  bool on({required bool terminalKeyboard}) =>
      active && (terminalKeyboard ? terminal : covey);

  KeyboardDecor copyWith({
    bool? enabled,
    bool? staticBorder,
    int? staticColor,
    bool? rgbBorders,
    KeyboardLightDirection? rgbDirection,
    bool? breathing,
    int? breathingColor,
    bool? shine,
    KeyboardLightDirection? shineDirection,
    double? speed,
    double? brightness,
    double? glowWidth,
    bool? covey,
    bool? terminal,
    bool? window,
    bool? chat,
  }) => KeyboardDecor(
    enabled: enabled ?? this.enabled,
    staticBorder: staticBorder ?? this.staticBorder,
    staticColor: staticColor ?? this.staticColor,
    rgbBorders: rgbBorders ?? this.rgbBorders,
    rgbDirection: rgbDirection ?? this.rgbDirection,
    breathing: breathing ?? this.breathing,
    breathingColor: breathingColor ?? this.breathingColor,
    shine: shine ?? this.shine,
    shineDirection: shineDirection ?? this.shineDirection,
    speed: speed ?? this.speed,
    brightness: brightness ?? this.brightness,
    glowWidth: glowWidth ?? this.glowWidth,
    covey: covey ?? this.covey,
    terminal: terminal ?? this.terminal,
    window: window ?? this.window,
    chat: chat ?? this.chat,
  );

  Map<String, dynamic> toJson() => {
    'enabled': enabled,
    'static_border': staticBorder,
    'static_color': staticColor,
    'rgb_borders': rgbBorders,
    'rgb_direction': rgbDirection.name,
    'breathing': breathing,
    if (breathingColor != 0) 'breathing_color': breathingColor,
    'shine': shine,
    'shine_direction': shineDirection.name,
    'speed': speed,
    'brightness': brightness,
    'glow_width': glowWidth,
    'covey': covey,
    'terminal': terminal,
    'window': window,
    'chat': chat,
  };

  factory KeyboardDecor.fromJson(Map<String, dynamic> map) {
    const base = KeyboardDecor();
    double num_(String key, double fallback, double lo, double hi) {
      final v = (map[key] as num?)?.toDouble() ?? fallback;
      return v.isFinite ? v.clamp(lo, hi) : fallback;
    }

    bool flag(String key, bool fallback) =>
        map[key] is bool ? map[key] as bool : fallback;
    KeyboardLightDirection direction(String key) =>
        KeyboardLightDirection.values
            .where((direction) => direction.name == map[key])
            .firstOrNull ??
        KeyboardLightDirection.keyOrder;
    final color = map['breathing_color'];
    final rawStatic = map['static_color'];
    final parsedStaticColor = rawStatic is int &&
            (rawStatic == 0 ||
                (rawStatic >= 0xff000000 && rawStatic <= 0xffffffff))
        ? rawStatic
        : base.staticColor;
    return KeyboardDecor(
      enabled: flag('enabled', base.enabled),
      staticBorder: flag('static_border', base.staticBorder),
      staticColor: parsedStaticColor,
      rgbBorders: flag(
        'rgb_borders',
        flag('rgb_edge', base.rgbBorders) || flag('key_backlight', false),
      ),
      rgbDirection: direction('rgb_direction'),
      breathing: flag('breathing', base.breathing),
      breathingColor: color is int && color >= 0xff000000 && color <= 0xffffffff
          ? color
          : 0,
      shine: flag('shine', base.shine),
      shineDirection: direction('shine_direction'),
      speed: num_('speed', base.speed, minSpeed, maxSpeed),
      brightness: num_(
        'brightness',
        base.brightness,
        minBrightness,
        maxBrightness,
      ),
      glowWidth: num_('glow_width', base.glowWidth, minGlow, maxGlow),
      covey: flag('covey', base.covey),
      terminal: flag('terminal', base.terminal),
      window: flag('window', base.window),
      chat: flag('chat', base.chat),
    );
  }

  static KeyboardDecor decode(String? raw) {
    if (raw == null || raw.isEmpty) return const KeyboardDecor();
    try {
      return KeyboardDecor.fromJson(
        Map<String, dynamic>.from(jsonDecode(raw) as Map),
      );
    } catch (_) {
      return const KeyboardDecor();
    }
  }

  String encode() => jsonEncode(toJson());

  @override
  bool operator ==(Object other) {
    if (other is! KeyboardDecor) return false;
    final a = toJson(), b = other.toJson();
    return a.keys.every((k) => a[k] == b[k]);
  }

  @override
  int get hashCode => Object.hashAll(toJson().values);
}

/// The saved decoration, shared by every keyboard.
class KeyboardDecorService {
  KeyboardDecorService._();
  static final instance = KeyboardDecorService._();

  final decor = ValueNotifier<KeyboardDecor>(const KeyboardDecor());

  Future<void> load(CoreBridge core) async {
    try {
      final settings = await core.appSettings();
      decor.value = KeyboardDecor.decode(
        settings['keyboard_decoration'] as String?,
      );
    } catch (_) {}
  }

  Future<void> save(CoreBridge core, KeyboardDecor value) async {
    decor.value = value;
    await core.appSettings(update: {'keyboard_decoration': value.encode()});
  }
}

Color _rainbow(double turn, {double saturation = 0.9}) =>
    HSVColor.fromAHSV(1, (turn % 1.0) * 360, saturation, 1).toColor();

/// Effect clock shared by a keyboard's painters: seconds × speed, advanced by a ticker so it
/// pauses with the keyboard (TickerMode, app in background) and keeps its phase on speed changes.
class _DecorClock extends ChangeNotifier {
  double seconds = 0;
  void advance(double by) {
    seconds += by;
    notifyListeners();
  }
}

/// The clock shared by the Covey text-box keyboard, agent composer, and text boxes across
/// every screen so their light runs in step with the keys. Never disposed.
final _textClock = _DecorClock();

/// Number of mounted [KeyboardDecorHost] widgets currently owning [_textClock].
int _decorHostCount = 0;

/// What the text-box keyboard on screen lights outside itself; null while none is shown.
class _TextLight {
  const _TextLight(this.decor, this.accent);
  final KeyboardDecor decor;
  final Color accent;

  @override
  bool operator ==(Object other) =>
      other is _TextLight && other.decor == decor && other.accent == accent;

  @override
  int get hashCode => Object.hash(decor, accent);
}

final _textLight = ValueNotifier<_TextLight?>(null);

Color _decorAccent(ThemeData theme, String? appearance) {
  final scheme = theme.colorScheme;
  return appearance != null && isAmoledTheme(appearance)
      ? scheme.tertiary
      : scheme.primary;
}

class _DecorData extends InheritedWidget {
  const _DecorData({
    required this.decor,
    required this.windowDecor,
    required this.clock,
    required this.accent,
    this.restingBorder,
    required super.child,
  });
  final KeyboardDecor? decor;
  final KeyboardDecor? windowDecor;
  final _DecorClock clock;
  final Color accent;
  final Color? restingBorder;

  @override
  bool updateShouldNotify(_DecorData old) =>
      old.decor != decor ||
      old.windowDecor != windowDecor ||
      old.clock != clock ||
      old.accent != accent ||
      old.restingBorder != restingBorder;
}

/// Supplies a shared animation clock to a keyboard’s key borders (and optional terminal window).
/// With [decor] null it follows [KeyboardDecorService].
class KeyboardDecorFrame extends StatefulWidget {
  const KeyboardDecorFrame({
    super.key,
    required this.child,
    this.terminalKeyboard = false,
    this.appearance = 'system',
    this.decor,
    this.enabled = true,
    this.windowEnabled = false,
  });
  final Widget child;
  final bool terminalKeyboard;

  /// False while the keyboard under this frame is hidden: keys are not lit and the clock stops
  /// unless [windowEnabled] keeps the terminal window lit.
  final bool enabled;

  /// True for the terminal screen so [TerminalWindowDecoration] stays lit when decoration is on
  /// even while the on-screen terminal keyboard is hidden (e.g. hardware keyboard or desktop).
  final bool windowEnabled;
  final String appearance;
  final KeyboardDecor? decor;

  static bool isBreathing(BuildContext context) {
    final data = context.dependOnInheritedWidgetOfExactType<_DecorData>();
    return data?.decor?.breathing == true;
  }

  static bool suppressesBaseBorder(BuildContext context) {
    final decor = context
        .dependOnInheritedWidgetOfExactType<_DecorData>()
        ?.decor;
    return decor != null &&
        (decor.staticBorder || decor.breathing || decor.rgbBorders);
  }

  static Color keyBorderColor(BuildContext context, Color fallback) =>
      context.dependOnInheritedWidgetOfExactType<_DecorData>()?.restingBorder ??
      fallback;

  @override
  State<KeyboardDecorFrame> createState() => _KeyboardDecorFrameState();
}

class _KeyboardDecorFrameState extends State<KeyboardDecorFrame>
    with SingleTickerProviderStateMixin {
  /// The live text-box keyboard (not the terminal's, not a settings preview) shares its light.
  late final bool _shares = !widget.terminalKeyboard && widget.decor == null;
  late final _DecorClock _clock = _shares ? _textClock : _DecorClock();
  late final Ticker _ticker = createTicker(_tick);
  Duration _last = Duration.zero;
  double _speed = 1;

  final _service = KeyboardDecorService.instance;

  @override
  void initState() {
    super.initState();
    _service.decor.addListener(_changed);
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _sync();
  }

  @override
  void didUpdateWidget(KeyboardDecorFrame old) {
    super.didUpdateWidget(old);
    _sync();
  }

  @override
  void dispose() {
    _service.decor.removeListener(_changed);
    _ticker.dispose();
    if (_shares) {
      _share(null);
    } else {
      _clock.dispose();
    }
    super.dispose();
  }

  /// Publishes the light for borders outside the keyboard after the frame, so they never
  /// rebuild while this tree builds or unmounts.
  void _share(_TextLight? light) {
    SchedulerBinding.instance.addPostFrameCallback((_) {
      if (light != null && !mounted) return;
      _textLight.value = light;
    });
  }

  KeyboardDecor get _decor => widget.decor ?? _service.decor.value;

  bool get _on =>
      widget.enabled && _decor.on(terminalKeyboard: widget.terminalKeyboard);

  bool get _windowOn =>
      (_on && _decor.window) ||
      (widget.windowEnabled && _decor.active && _decor.window);

  void _changed() {
    if (!mounted) return;
    setState(_sync);
  }

  void _sync() {
    _speed = _decor.speed;
    final still = MediaQuery.maybeDisableAnimationsOf(context) ?? false;
    final hosted = _shares && _decorHostCount > 0;
    final run = (_on || _windowOn) && _decor.needsAnimation && !still && !hosted;
    if (run && !_ticker.isActive) {
      _last = Duration.zero;
      _ticker.start();
    } else if (!run && _ticker.isActive) {
      _ticker.stop();
    }
  }

  void _tick(Duration elapsed) {
    final dt = (elapsed - _last).inMicroseconds / 1e6;
    _last = elapsed;
    // A long pause (a dropped frame burst) must not make the light jump.
    _clock.advance(dt.clamp(0, 0.1) * _speed);
  }

  @override
  Widget build(BuildContext context) {
    final accent = _decorAccent(Theme.of(context), widget.appearance);
    if (_shares) {
      final light = _on && _decor.chat ? _TextLight(_decor, accent) : null;
      if (light != _textLight.value) _share(light);
    }
    return _DecorData(
      decor: _on ? _decor : null,
      windowDecor: _windowOn ? _decor : null,
      clock: _clock,
      accent: accent,
      restingBorder:
          widget.enabled && !_decor.enabled && _decor.breathingColor != 0
          ? Color(_decor.breathingColor)
          : null,
      child: RepaintBoundary(child: widget.child),
    );
  }
}

/// Paints a key’s lighting inside its border. The render tree stays the same
/// when the effect switches change, including during an in-progress flick.
class KeyBorderDecoration extends StatelessWidget {
  const KeyBorderDecoration({
    super.key,
    required this.index,
    this.center = const Offset(0.5, 0.5),
    required this.radius,
    required this.child,
    this.borderColor,
    this.borderWidth = 1.0,
  });

  final int index;
  final Offset center;
  final double radius;
  final Widget child;
  final Color? borderColor;
  final double borderWidth;

  @override
  Widget build(BuildContext context) {
    final data = context.dependOnInheritedWidgetOfExactType<_DecorData>();
    final decor = data?.decor;
    return CustomPaint(
      foregroundPainter: decor == null
          ? null
          : _KeyBorderPainter(
              clock: data!.clock,
              decor: decor,
              accent: data.accent,
              borderColor: borderColor,
              borderWidth: borderWidth,
              index: index,
              center: center,
              radius: radius,
            ),
      child: child,
    );
  }
}

/// Lights the terminal window's border with the keyboard's effects, on the same clock as the
/// keys below it, so a wave or shine runs on from the window into the keyboard. The render
/// tree stays the same when the effects switch, so the terminal keeps its state.
class TerminalWindowDecoration extends StatelessWidget {
  const TerminalWindowDecoration({
    super.key,
    required this.radius,
    required this.builder,
    this.borderColor,
    this.borderWidth = 1.0,
  });

  final double radius;

  /// Builds the window. `plainBorder` is false while the light replaces the window's own
  /// border, as it does for the keys, so the lit edge is exactly as thick as a key's.
  final Widget Function(BuildContext context, bool plainBorder) builder;
  final Color? borderColor;

  /// The keys' border width.
  final double borderWidth;

  /// Where the window sits in the keyboard's 0–1 coordinates: centred, about one keyboard
  /// height above it.
  static const center = Offset(0.5, -1.0);

  @override
  Widget build(BuildContext context) {
    final data = context.dependOnInheritedWidgetOfExactType<_DecorData>();
    final decor = data?.windowDecor;
    final lit = decor != null && decor.window;
    return CustomPaint(
      foregroundPainter: !lit
          ? null
          : _KeyBorderPainter(
              clock: data!.clock,
              decor: decor,
              accent: data.accent,
              borderColor: borderColor,
              borderWidth: borderWidth,
              index: 0,
              center: center,
              radius: radius,
            ),
      // The terminal repaints on its own; the light repaints only this layer.
      child: RepaintBoundary(
        child: builder(
          context,
          !(lit &&
              (decor.staticBorder || decor.breathing || decor.rgbBorders)),
        ),
      ),
    );
  }
}

/// Lights a border outside the keyboard (the agent chat's text box, Send button, or any custom
/// input container) with the active keyboard decoration on the shared clock.
/// [builder] gets `plainBorder` false while the light replaces the border, as for the keys.
class KeyboardLitBorder extends StatelessWidget {
  const KeyboardLitBorder({
    super.key,
    required this.radius,
    required this.builder,
    this.active = true,
    this.borderColor,
    this.borderWidth = 1.5,
    this.center = const Offset(0.5, -0.4),
    this.decor,
    this.appearance,
  });

  final double radius;
  final Widget Function(BuildContext context, bool plainBorder) builder;

  /// False keeps the border plain.
  final bool active;

  /// The border's resting color, used where no [KeyboardDecorHost] gives the keys' own
  /// (tests, previews outside the app). Breathing fades to a faint outline of it and brightens
  /// toward the accent; the accent itself would keep the border lit between breaths.
  final Color? borderColor;
  final double borderWidth;

  /// Where the border sits in the keyboard's 0–1 coordinates (above it: y < 0), so a wave or
  /// shine runs on from it into the keys.
  final Offset center;

  /// Optional decoration override (used by the settings preview).
  final KeyboardDecor? decor;
  final String? appearance;

  @override
  Widget build(BuildContext context) {
    // Breathe from the keys' resting border, so the box fades and brightens as the keys do.
    final resting = _KeyBorderData.of(context) ?? borderColor;
    return ValueListenableBuilder<KeyboardDecor>(
      valueListenable: KeyboardDecorService.instance.decor,
      builder: (context, saved, _) => ValueListenableBuilder<_TextLight?>(
        valueListenable: _textLight,
        builder: (context, light, _) {
          final effective = decor ?? light?.decor ?? saved;
          final lit = active && effective.active && effective.chat;
          final accent =
              light?.accent ?? _decorAccent(Theme.of(context), appearance);
          return CustomPaint(
            foregroundPainter: !lit
                ? null
                : _KeyBorderPainter(
                    clock: _textClock,
                    decor: effective,
                    accent: accent,
                    borderColor: resting,
                    borderWidth: borderWidth,
                    index: 0,
                    center: center,
                    radius: radius,
                  ),
            child: RepaintBoundary(
              child: builder(
                context,
                !(lit &&
                    (effective.staticBorder ||
                        effective.breathing ||
                        effective.rgbBorders)),
              ),
            ),
          );
        },
      ),
    );
  }
}

/// The resting border of Covey's keys, given by [KeyboardDecorHost] to the borders it lights.
class _KeyBorderData extends InheritedWidget {
  const _KeyBorderData({required this.color, required super.child});
  final Color color;

  static Color? of(BuildContext context) =>
      context.dependOnInheritedWidgetOfExactType<_KeyBorderData>()?.color;

  @override
  bool updateShouldNotify(_KeyBorderData old) => old.color != color;
}

/// [OutlineInputBorder] that paints Covey's active keyboard decoration (static color, RGB,
/// breathing, shine) around every standard [TextField], [TextFormField], and form field on
/// every screen while preserving rounded corners and floating-label gaps.
class KeyboardDecorInputBorder extends OutlineInputBorder {
  const KeyboardDecorInputBorder({
    required this.decor,
    required this.accent,
    required this.baseColor,
    super.borderSide = const BorderSide(width: 1.5),
    super.borderRadius = const BorderRadius.all(Radius.circular(14)),
    super.gapPadding = 4.0,
  });

  final KeyboardDecor decor;
  final Color accent;
  final Color baseColor;

  @override
  KeyboardDecorInputBorder copyWith({
    BorderSide? borderSide,
    BorderRadius? borderRadius,
    double? gapPadding,
  }) => KeyboardDecorInputBorder(
    decor: decor,
    accent: accent,
    baseColor: baseColor,
    borderSide: borderSide ?? this.borderSide,
    borderRadius: borderRadius ?? this.borderRadius,
    gapPadding: gapPadding ?? this.gapPadding,
  );

  @override
  ShapeBorder? lerpFrom(ShapeBorder? a, double t) {
    if (a is KeyboardDecorInputBorder) {
      return KeyboardDecorInputBorder(
        decor: t < 0.5 ? a.decor : decor,
        accent: Color.lerp(a.accent, accent, t) ?? accent,
        baseColor: Color.lerp(a.baseColor, baseColor, t) ?? baseColor,
        borderSide: BorderSide.lerp(a.borderSide, borderSide, t),
        borderRadius: BorderRadius.lerp(a.borderRadius, borderRadius, t)!,
        gapPadding: lerpDouble(a.gapPadding, gapPadding, t)!,
      );
    }
    return super.lerpFrom(a, t);
  }

  @override
  ShapeBorder? lerpTo(ShapeBorder? b, double t) {
    if (b is KeyboardDecorInputBorder) {
      return KeyboardDecorInputBorder(
        decor: t < 0.5 ? decor : b.decor,
        accent: Color.lerp(accent, b.accent, t) ?? b.accent,
        baseColor: Color.lerp(baseColor, b.baseColor, t) ?? b.baseColor,
        borderSide: BorderSide.lerp(borderSide, b.borderSide, t),
        borderRadius: BorderRadius.lerp(borderRadius, b.borderRadius, t)!,
        gapPadding: lerpDouble(gapPadding, b.gapPadding, t)!,
      );
    }
    return super.lerpTo(b, t);
  }

  @override
  void paint(
    Canvas canvas,
    Rect rect, {
    double? gapStart,
    double gapExtent = 0.0,
    double gapPercentage = 0.0,
    TextDirection? textDirection,
  }) {
    final replacesBase =
        decor.staticBorder || decor.breathing || decor.rgbBorders;
    if (!replacesBase) {
      super.paint(
        canvas,
        rect,
        gapStart: gapStart,
        gapExtent: gapExtent,
        gapPercentage: gapPercentage,
        textDirection: textDirection,
      );
    }
    Rect? gapClipRect;
    if (gapStart != null && gapExtent > 0.0 && gapPercentage > 0.0) {
      final extent = lerpDouble(0.0, gapExtent + gapPadding * 2.0, gapPercentage)!;
      final start = switch (textDirection) {
        TextDirection.rtl => math.max(
          0.0,
          rect.width - gapStart - gapPadding - extent,
        ),
        _ => math.max(0.0, gapStart - gapPadding),
      };
      gapClipRect = Rect.fromLTWH(
        rect.left + start,
        rect.top - borderSide.width,
        extent,
        borderSide.width * 3.0 + 4.0,
      );
    }
    _paintDecorBorder(
      canvas: canvas,
      rect: rect,
      t: _textClock.seconds,
      decor: decor,
      accent: accent,
      borderColor: baseColor,
      borderWidth: borderSide.width > 0 ? borderSide.width : 1.5,
      index: 0,
      center: const Offset(0.5, -0.4),
      borderRadius: borderRadius,
      gapClipRect: gapClipRect,
    );
  }

  @override
  bool operator ==(Object other) =>
      identical(this, other) ||
      other is KeyboardDecorInputBorder &&
          other.decor == decor &&
          other.accent == accent &&
          other.baseColor == baseColor &&
          other.borderSide == borderSide &&
          other.borderRadius == borderRadius &&
          other.gapPadding == gapPadding;

  @override
  int get hashCode => Object.hash(
    decor,
    accent,
    baseColor,
    borderSide,
    borderRadius,
    gapPadding,
  );
}

/// App-wide host that applies [KeyboardDecorInputBorder] to every screen's text boxes via
/// [Theme] and drives the shared [_textClock] ticker only when an animated effect is on and
/// the app is in the foreground. Static-color-only decorations run zero tickers.
class KeyboardDecorHost extends StatefulWidget {
  const KeyboardDecorHost({
    super.key,
    required this.child,
    this.appearance = 'system',
    this.amoled,
  });

  final Widget child;
  final String appearance;

  /// The AMOLED style the keys use (defaults as in [CoveyKeyboard]).
  final AmoledStyleConfig? amoled;

  @override
  State<KeyboardDecorHost> createState() => _KeyboardDecorHostState();
}

class _KeyboardDecorHostState extends State<KeyboardDecorHost>
    with SingleTickerProviderStateMixin, WidgetsBindingObserver {
  final _service = KeyboardDecorService.instance;
  final _kb = CoveyKeyboardService.instance;
  late final Ticker _ticker = createTicker(_tick);
  Duration _last = Duration.zero;
  double _speed = 1;
  AppLifecycleState _lifecycle = AppLifecycleState.resumed;

  @override
  void initState() {
    super.initState();
    _decorHostCount++;
    WidgetsBinding.instance.addObserver(this);
    _service.decor.addListener(_changed);
    _kb.visible.addListener(_changed);
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _sync();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    _lifecycle = state;
    _sync();
  }

  @override
  void dispose() {
    _decorHostCount = math.max(0, _decorHostCount - 1);
    WidgetsBinding.instance.removeObserver(this);
    _service.decor.removeListener(_changed);
    _kb.visible.removeListener(_changed);
    _ticker.dispose();
    super.dispose();
  }

  void _changed() {
    if (!mounted) return;
    setState(_sync);
  }

  void _sync() {
    final d = _service.decor.value;
    _speed = d.speed;
    final still = MediaQuery.maybeDisableAnimationsOf(context) ?? false;
    final resumed = _lifecycle == AppLifecycleState.resumed;
    final wantAnimate =
        d.active &&
        d.needsAnimation &&
        resumed &&
        !still &&
        (d.chat || (d.covey && _kb.visible.value));
    if (wantAnimate && !_ticker.isActive) {
      _last = Duration.zero;
      _ticker.start();
    } else if (!wantAnimate && _ticker.isActive) {
      _ticker.stop();
    }
  }

  void _tick(Duration elapsed) {
    final dt = (elapsed - _last).inMicroseconds / 1e6;
    _last = elapsed;
    _textClock.advance(dt.clamp(0, 0.1) * _speed);
    final d = _service.decor.value;
    if (d.active && d.chat && d.needsAnimation) {
      _repaintVisibleInputBorders();
    }
  }

  /// Marks visible [InputDecorator] border painters dirty so every mounted [TextField] and
  /// [TextFormField] animates on [_textClock] without rebuilding any widgets or themes.
  void _repaintVisibleInputBorders() {
    if (!mounted) return;
    void visit(Element el) {
      final w = el.widget;
      if (w is Offstage && w.offstage) return;
      if (w is InputDecorator) {
        void markCustomPaint(Element child) {
          if (child.widget is CustomPaint) {
            final ro = child.renderObject;
            if (ro != null && ro.attached) ro.markNeedsPaint();
            return;
          }
          child.visitChildren(markCustomPaint);
        }

        el.visitChildren(markCustomPaint);
        return;
      }
      el.visitChildren(visit);
    }

    context.visitChildElements(visit);
  }

  ThemeData _decorateTheme(
    ThemeData theme,
    KeyboardDecor decor,
    Color keyBorder,
  ) {
    if (!decor.active || !decor.chat) return theme;
    final accent = _decorAccent(theme, widget.appearance);
    final base = theme.inputDecorationTheme;
    BorderRadius radius = const BorderRadius.all(Radius.circular(14));
    for (final candidate in [base.enabledBorder, base.focusedBorder, base.border]) {
      if (candidate is OutlineInputBorder) {
        radius = candidate.borderRadius;
        break;
      }
    }
    final fallbackColor =
        base.enabledBorder?.borderSide.color ??
        base.border?.borderSide.color ??
        theme.colorScheme.outline;
    // Every box breathes from the keys' resting border, focused or not, so it fades between
    // breaths and brightens as deep as the keys (from the accent it would stay lit).
    final enabledBorder = KeyboardDecorInputBorder(
      decor: decor,
      accent: accent,
      baseColor: keyBorder,
      borderRadius: radius,
      borderSide: BorderSide(color: fallbackColor, width: 1.5),
    );
    final focusedBorder = KeyboardDecorInputBorder(
      decor: decor,
      accent: accent,
      baseColor: keyBorder,
      borderRadius: radius,
      borderSide: BorderSide(color: accent, width: 2.0),
    );
    return theme.copyWith(
      inputDecorationTheme: base.copyWith(
        border: enabledBorder,
        enabledBorder: enabledBorder,
        focusedBorder: focusedBorder,
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final d = _service.decor.value;
    final baseTheme = Theme.of(context);
    final keyBorder = coveyKeyBorderColor(
      context,
      widget.appearance,
      widget.amoled ??
          AmoledStyleConfig.defaults(red: widget.appearance == 'amoled-red'),
    );
    final decorated = _decorateTheme(baseTheme, d, keyBorder);
    // Always the same widgets, so turning the effects on or off keeps the app's state.
    return Theme(
      data: decorated,
      child: _KeyBorderData(color: keyBorder, child: widget.child),
    );
  }
}

void _paintDecorBorder({
  required Canvas canvas,
  required Rect rect,
  required double t,
  required KeyboardDecor decor,
  required Color accent,
  required Color? borderColor,
  required double borderWidth,
  required int index,
  required Offset center,
  required BorderRadius borderRadius,
  Rect? gapClipRect,
}) {
  if (rect.isEmpty) return;
  final width = math.min(borderWidth, rect.shortestSide / 2);
  final half = width / 2;
  final border = RRect.fromRectAndCorners(
    rect.deflate(half),
    topLeft: Radius.elliptical(
      math.max(0.0, borderRadius.topLeft.x - half),
      math.max(0.0, borderRadius.topLeft.y - half),
    ),
    topRight: Radius.elliptical(
      math.max(0.0, borderRadius.topRight.x - half),
      math.max(0.0, borderRadius.topRight.y - half),
    ),
    bottomLeft: Radius.elliptical(
      math.max(0.0, borderRadius.bottomLeft.x - half),
      math.max(0.0, borderRadius.bottomLeft.y - half),
    ),
    bottomRight: Radius.elliptical(
      math.max(0.0, borderRadius.bottomRight.x - half),
      math.max(0.0, borderRadius.bottomRight.y - half),
    ),
  );
  if (gapClipRect != null) {
    canvas.save();
    canvas.clipRect(gapClipRect, clipOp: ClipOp.difference);
  }
  final paint = Paint()
    ..style = PaintingStyle.stroke
    ..strokeWidth = width;
  if (decor.staticBorder) {
    final base = decor.staticColor == 0 ? accent : Color(decor.staticColor);
    paint
      ..shader = null
      ..color = base.withValues(alpha: decor.brightness);
    canvas.drawRRect(border, paint);
  }
  if (decor.rgbBorders) {
    final direction = decor.rgbDirection;
    final delay = direction == KeyboardLightDirection.keyOrder
        ? index / 24
        : direction.position(center);
    paint
      ..shader = null
      ..color = _rainbow(t / 5 - delay).withValues(alpha: decor.brightness);
    canvas.drawRRect(border, paint);
  }
  if (decor.breathing) {
    final level = 0.5 - 0.5 * math.cos(2 * math.pi * t / 4);
    // Theme colors breathe from the border's resting (plain, unlit) color, as the keys do. A
    // border without one starts from a faint accent: from the full accent it would stay lit.
    final base = decor.breathingColor == 0
        ? borderColor ?? accent.withValues(alpha: 0.25)
        : Color(decor.breathingColor);
    final peak = decor.breathingColor == 0
        ? Color.lerp(base.withValues(alpha: 1), accent, 0.65)!
        : base;
    paint
      ..shader = null
      ..color = Color.lerp(
        base.withValues(alpha: base.a * 0.45),
        peak.withValues(alpha: 1),
        level * decor.brightness,
      )!;
    canvas.drawRRect(border, paint);
  }
  if (decor.shine) {
    final direction = decor.shineDirection;
    final delay = direction == KeyboardLightDirection.keyOrder
        ? (index % 48) * 0.022
        : direction.position(center) * 1.35;
    final phase = ((t - delay) / 3.6) % 1.0;
    if (phase < 0.45) {
      final pos = -0.2 + phase / 0.45 * 1.4;
      final tint = accent;
      paint
        ..color = tint
        ..shader = LinearGradient(
          begin: direction.begin,
          end: direction.end,
          colors: [
            tint.withValues(alpha: 0),
            tint.withValues(alpha: 0.75 * decor.brightness),
            tint.withValues(alpha: 0),
          ],
          stops: [
            (pos - 0.2).clamp(0.0, 1.0),
            pos.clamp(0.0, 1.0),
            (pos + 0.2).clamp(0.0, 1.0),
          ],
        ).createShader(rect);
      canvas.drawRRect(border, paint);
    }
  }
  if (gapClipRect != null) {
    canvas.restore();
  }
}

class _KeyBorderPainter extends CustomPainter {
  _KeyBorderPainter({
    required this.clock,
    required this.decor,
    required this.accent,
    required this.borderColor,
    required this.borderWidth,
    required this.index,
    required this.center,
    required this.radius,
  }) : super(repaint: clock);

  final _DecorClock clock;
  final KeyboardDecor decor;
  final Color accent;
  final Color? borderColor;
  final double borderWidth;
  final int index;
  final Offset center;
  final double radius;

  @override
  void paint(Canvas canvas, Size size) {
    _paintDecorBorder(
      canvas: canvas,
      rect: Offset.zero & size,
      t: clock.seconds,
      decor: decor,
      accent: accent,
      borderColor: borderColor,
      borderWidth: borderWidth,
      index: index,
      center: center,
      borderRadius: BorderRadius.circular(radius),
    );
  }

  @override
  bool shouldRepaint(_KeyBorderPainter old) =>
      old.decor != decor ||
      old.accent != accent ||
      old.borderColor != borderColor ||
      old.borderWidth != borderWidth ||
      old.index != index ||
      old.center != center ||
      old.radius != radius ||
      old.clock != clock;
}

/// Short summary for the Settings row.
String keyboardDecorSummary(KeyboardDecor d) {
  if (!d.enabled) return 'Off';
  final parts = [
    if (d.staticBorder) 'static color',
    if (d.rgbBorders) 'RGB key borders',
    if (d.breathing) 'breathing',
    if (d.shine) 'shine',
  ];
  if (parts.isEmpty) return 'On, no effect chosen';
  final s = parts.join(', ');
  return s[0].toUpperCase() + s.substring(1);
}

/// Keyboard settings → Keyboard decoration row.
class KeyboardDecorationTile extends StatelessWidget {
  const KeyboardDecorationTile({
    super.key,
    required this.core,
    this.appearance = 'system',
    this.amoled,
    this.tileKey = const ValueKey('terminal-keyboard-decoration'),
    this.dense = false,
    this.contentPadding,
  });
  final CoreBridge core;
  final String appearance;
  final AmoledStyleConfig? amoled;
  final Key tileKey;
  final bool dense;
  final EdgeInsetsGeometry? contentPadding;

  @override
  Widget build(BuildContext context) => ValueListenableBuilder<KeyboardDecor>(
    valueListenable: KeyboardDecorService.instance.decor,
    builder: (context, d, _) => ListTile(
      key: tileKey,
      dense: dense,
      contentPadding: contentPadding,
      leading: const Icon(Icons.auto_awesome_outlined),
      title: const Text('Keyboard decoration'),
      subtitle: Text(keyboardDecorSummary(d)),
      trailing: const Icon(Icons.chevron_right),
      onTap: () => Navigator.of(context).push(
        MaterialPageRoute<void>(
          builder: (_) => KeyboardDecorationScreen(
            core: core,
            appearance: appearance,
            amoled: amoled,
          ),
        ),
      ),
    ),
  );
}

class KeyboardDecorationScreen extends StatefulWidget {
  const KeyboardDecorationScreen({
    super.key,
    required this.core,
    this.appearance = 'system',
    this.amoled,
  });
  final CoreBridge core;
  final String appearance;
  final AmoledStyleConfig? amoled;

  @override
  State<KeyboardDecorationScreen> createState() =>
      _KeyboardDecorationScreenState();
}

class _KeyboardDecorationScreenState extends State<KeyboardDecorationScreen> {
  static const _breathingColors = {
    0: 'Theme',
    0xff00e5ff: 'Cyan',
    0xffb49cff: 'Violet',
    0xffffd660: 'Amber',
    0xff64e895: 'Green',
    0xffffffff: 'White',
  };
  static const _staticSwatches = <({int argb, String label})>[
    (argb: 0, label: 'Theme'),
    (argb: 0xff00e5ff, label: 'Cyan'),
    (argb: 0xff2979ff, label: 'Blue'),
    (argb: 0xffb49cff, label: 'Violet'),
    (argb: 0xffff4081, label: 'Pink'),
    (argb: 0xffff1738, label: 'Red'),
    (argb: 0xffff6d00, label: 'Orange'),
    (argb: 0xffffd660, label: 'Amber'),
    (argb: 0xff64e895, label: 'Green'),
    (argb: 0xffffffff, label: 'White'),
  ];
  final _service = KeyboardDecorService.instance;
  late KeyboardDecor d = _service.decor.value;
  Timer? _saveTimer;

  @override
  void dispose() {
    // Leaving the screen saves a change that was still waiting for its slider to settle.
    if (_saveTimer?.isActive ?? false) {
      _saveTimer!.cancel();
      unawaited(_service.save(widget.core, d).catchError((_) {}));
    }
    super.dispose();
  }

  /// Applies at once; saving waits for the slider to settle.
  void _set(KeyboardDecor next) {
    setState(() => d = next);
    _service.decor.value = next;
    _saveTimer?.cancel();
    _saveTimer = Timer(const Duration(milliseconds: 400), () {
      unawaited(
        _service.save(widget.core, d).catchError((Object e) {
          if (mounted) {
            ScaffoldMessenger.maybeOf(context)
                ?.showSnackBar(SnackBar(content: Text('Could not save: $e')));
          }
        }),
      );
    });
  }

  Future<void> _pickCustomStaticColor() async {
    final initial = d.staticColor == 0
        ? _decorAccent(Theme.of(context), widget.appearance)
        : Color(d.staticColor);
    var r = (initial.r * 255).round().clamp(0, 255);
    var g = (initial.g * 255).round().clamp(0, 255);
    var b = (initial.b * 255).round().clamp(0, 255);
    String hexOf(int red, int green, int blue) =>
        '#${((red << 16) | (green << 8) | blue).toRadixString(16).padLeft(6, '0').toUpperCase()}';
    final hexController = TextEditingController(text: hexOf(r, g, b));
    final picked = await showDialog<int>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setDialog) {
          final argb = 0xff000000 | (r << 16) | (g << 8) | b;
          final color = Color(argb);
          void syncHex() {
            final next = hexOf(r, g, b);
            if (hexController.text != next) {
              hexController.text = next;
            }
          }

          return AlertDialog(
            title: const Text('Choose static border color'),
            content: SingleChildScrollView(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Container(
                    height: 44,
                    width: double.infinity,
                    decoration: BoxDecoration(
                      color: Theme.of(ctx).colorScheme.surfaceContainerHighest,
                      borderRadius: BorderRadius.circular(12),
                      border: Border.all(color: color, width: 2.5),
                    ),
                    alignment: Alignment.center,
                    child: Text(
                      hexOf(r, g, b),
                      style: TextStyle(
                        color: color,
                        fontWeight: FontWeight.w700,
                      ),
                    ),
                  ),
                  const SizedBox(height: 12),
                  TextField(
                    key: const ValueKey('decor-static-hex-input'),
                    controller: hexController,
                    decoration: const InputDecoration(
                      labelText: 'Hex color',
                      hintText: '#00E5FF',
                      isDense: true,
                    ),
                    onChanged: (raw) {
                      final clean = raw.trim().replaceFirst('#', '');
                      if (clean.length == 6) {
                        final parsed = int.tryParse(clean, radix: 16);
                        if (parsed != null) {
                          setDialog(() {
                            r = (parsed >> 16) & 0xff;
                            g = (parsed >> 8) & 0xff;
                            b = parsed & 0xff;
                          });
                        }
                      }
                    },
                  ),
                  const SizedBox(height: 8),
                  Row(
                    children: [
                      const SizedBox(width: 24, child: Text('R')),
                      Expanded(
                        child: Slider(
                          value: r.toDouble(),
                          min: 0,
                          max: 255,
                          activeColor: Colors.redAccent,
                          onChanged: (v) => setDialog(() {
                            r = v.round();
                            syncHex();
                          }),
                        ),
                      ),
                      SizedBox(width: 34, child: Text('$r')),
                    ],
                  ),
                  Row(
                    children: [
                      const SizedBox(width: 24, child: Text('G')),
                      Expanded(
                        child: Slider(
                          value: g.toDouble(),
                          min: 0,
                          max: 255,
                          activeColor: Colors.greenAccent,
                          onChanged: (v) => setDialog(() {
                            g = v.round();
                            syncHex();
                          }),
                        ),
                      ),
                      SizedBox(width: 34, child: Text('$g')),
                    ],
                  ),
                  Row(
                    children: [
                      const SizedBox(width: 24, child: Text('B')),
                      Expanded(
                        child: Slider(
                          value: b.toDouble(),
                          min: 0,
                          max: 255,
                          activeColor: Colors.lightBlueAccent,
                          onChanged: (v) => setDialog(() {
                            b = v.round();
                            syncHex();
                          }),
                        ),
                      ),
                      SizedBox(width: 34, child: Text('$b')),
                    ],
                  ),
                ],
              ),
            ),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(ctx),
                child: const Text('Cancel'),
              ),
              FilledButton(
                key: const ValueKey('decor-static-hex-apply'),
                onPressed: () => Navigator.pop(ctx, argb),
                child: const Text('Apply'),
              ),
            ],
          );
        },
      ),
    );
    hexController.dispose();
    if (picked != null && mounted) {
      _set(
        d.copyWith(
          staticBorder: true,
          staticColor: picked,
          rgbBorders: false,
          breathing: false,
        ),
      );
    }
  }

  Widget _staticColorPicker(BuildContext context, bool enabled) {
    final accent = _decorAccent(Theme.of(context), widget.appearance);
    final isPreset = _staticSwatches.any((s) => s.argb == d.staticColor);
    final customColor = isPreset
        ? null
        : (d.staticColor == 0 ? accent : Color(d.staticColor));
    return Padding(
      key: const ValueKey('decor-static-color'),
      padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
      child: Opacity(
        opacity: enabled ? 1.0 : 0.45,
        child: Wrap(
          spacing: 6,
          runSpacing: 6,
          crossAxisAlignment: WrapCrossAlignment.center,
          children: [
            for (final swatch in _staticSwatches)
              Tooltip(
                message: swatch.label,
                child: InkResponse(
                  key: ValueKey(
                    'decor-static-swatch-${swatch.label.toLowerCase()}',
                  ),
                  onTap: enabled
                      ? () => _set(d.copyWith(staticColor: swatch.argb))
                      : null,
                  radius: 22,
                  child: SizedBox(
                    width: 40,
                    height: 40,
                    child: Center(
                      child: Container(
                        width: 28,
                        height: 28,
                        decoration: BoxDecoration(
                          color: swatch.argb == 0
                              ? accent
                              : Color(swatch.argb),
                          shape: BoxShape.circle,
                          border: Border.all(
                            color: d.staticColor == swatch.argb
                                ? Theme.of(context).colorScheme.onSurface
                                : Colors.white24,
                            width: d.staticColor == swatch.argb ? 2.6 : 1.0,
                          ),
                        ),
                        child: swatch.argb == 0
                            ? Icon(
                                Icons.auto_awesome,
                                size: 14,
                                color:
                                    ThemeData.estimateBrightnessForColor(
                                          accent,
                                        ) ==
                                        Brightness.dark
                                    ? Colors.white
                                    : Colors.black,
                              )
                            : null,
                      ),
                    ),
                  ),
                ),
              ),
            ActionChip(
              key: const ValueKey('decor-static-color-custom'),
              avatar: customColor != null
                  ? Container(
                      width: 14,
                      height: 14,
                      decoration: BoxDecoration(
                        color: customColor,
                        shape: BoxShape.circle,
                        border: Border.all(color: Colors.white54),
                      ),
                    )
                  : const Icon(Icons.tune, size: 16),
              label: const Text('Custom'),
              onPressed: enabled ? _pickCustomStaticColor : null,
            ),
          ],
        ),
      ),
    );
  }

  Widget _switch(
    String key,
    IconData icon,
    String title,
    String subtitle,
    bool value,
    ValueChanged<bool> onChanged, {
    bool enabled = true,
  }) => SwitchListTile(
    key: ValueKey('decor-$key'),
    secondary: Icon(icon),
    title: Text(title),
    subtitle: Text(subtitle),
    value: value,
    onChanged: enabled ? onChanged : null,
  );

  Widget _slider({
    required String key,
    required String label,
    required double value,
    required double min,
    required double max,
    required int divisions,
    required ValueChanged<double> onChanged,
  }) => Padding(
    padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(label, style: const TextStyle(fontWeight: FontWeight.w600)),
        Slider(
          key: ValueKey('decor-$key'),
          value: value,
          min: min,
          max: max,
          divisions: divisions,
          onChanged: d.enabled ? onChanged : null,
        ),
      ],
    ),
  );

  Widget _header(String text) => Padding(
    padding: const EdgeInsets.fromLTRB(16, 20, 16, 4),
    child: Text(
      text,
      style: Theme.of(context).textTheme.titleSmall
          ?.copyWith(color: Theme.of(context).colorScheme.primary),
    ),
  );

  Widget _direction(
    String key,
    String label,
    KeyboardLightDirection value,
    ValueChanged<KeyboardLightDirection>? onChanged,
  ) => Padding(
    padding: const EdgeInsets.fromLTRB(16, 4, 16, 12),
    child: DropdownButtonFormField<KeyboardLightDirection>(
      key: ValueKey('decor-$key'),
      initialValue: value,
      decoration: InputDecoration(labelText: label),
      isExpanded: true,
      items: [
        for (final direction in KeyboardLightDirection.values)
          DropdownMenuItem(value: direction, child: Text(direction.label)),
      ],
      onChanged: onChanged == null
          ? null
          : (value) {
              if (value != null) onChanged(value);
            },
    ),
  );

  @override
  Widget build(BuildContext context) {
    final on = d.enabled;
    final previewDecor = d.copyWith(covey: true);
    final scheme = Theme.of(context).colorScheme;
    return Scaffold(
      appBar: AppBar(title: const Text('Keyboard decoration')),
      body: ListView(
        padding: const EdgeInsets.only(bottom: 24),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 6),
            child: KeyboardLitBorder(
              key: const ValueKey('decor-preview-box'),
              radius: 14,
              decor: previewDecor,
              appearance: widget.appearance,
              borderColor: scheme.outline,
              builder: (context, plain) => Container(
                padding: const EdgeInsets.symmetric(
                  horizontal: 14,
                  vertical: 11,
                ),
                decoration: BoxDecoration(
                  color: scheme.surfaceContainerHighest.withValues(alpha: 0.45),
                  borderRadius: BorderRadius.circular(14),
                  border: Border.all(
                    width: 1.5,
                    color: plain ? scheme.outline : Colors.transparent,
                  ),
                ),
                child: Row(
                  children: [
                    Icon(
                      Icons.chat_bubble_outline,
                      size: 16,
                      color: scheme.onSurfaceVariant,
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        'Text box & composer border preview',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: 13,
                          color: scheme.onSurfaceVariant,
                        ),
                      ),
                    ),
                  ],
                ),
              ),
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 2, 16, 8),
            child: ClipRRect(
              borderRadius: BorderRadius.circular(14),
              child: IgnorePointer(
                child: UnexpectedTextKeyboard(
                  key: const ValueKey('decor-preview'),
                  config: const TerminalKeyboardConfig(
                    rowHeight: 40,
                    showKeyPopup: false,
                  ),
                  appearance: widget.appearance,
                  amoled:
                      widget.amoled ??
                      AmoledStyleConfig.defaults(
                        red: widget.appearance == 'amoled-red',
                      ),
                  layer: UnexpectedKeyboardLayer.qwerty,
                  shift: false,
                  capsLock: false,
                  ctrl: false,
                  fn: false,
                  previewDecor: previewDecor,
                  onKey: (_, {isRepeat = false}) {},
                  onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
                ),
              ),
            ),
          ),
          _switch(
            'enabled',
            Icons.auto_awesome,
            'Decorations',
            on
                ? 'Light effects on keyboards, terminal and text boxes'
                : 'Off (turn on for static color, RGB, breathing or shine)',
            on,
            (v) => _set(d.copyWith(enabled: v)),
          ),
          _header('Effects'),
          _switch(
            'static-border',
            Icons.color_lens_outlined,
            'Static color',
            'Light key and text-box borders steadily with one chosen color',
            d.staticBorder,
            (v) => _set(
              v
                  ? d.copyWith(
                      staticBorder: true,
                      rgbBorders: false,
                      breathing: false,
                    )
                  : d.copyWith(staticBorder: false),
            ),
            enabled: on,
          ),
          _staticColorPicker(context, on && d.staticBorder),
          _switch(
            'rgb-borders',
            Icons.keyboard_outlined,
            'RGB key borders',
            'A rainbow wave across the key borders',
            d.rgbBorders,
            (v) => _set(
              v
                  ? d.copyWith(rgbBorders: true, staticBorder: false)
                  : d.copyWith(rgbBorders: false),
            ),
            enabled: on,
          ),
          _direction(
            'rgb-direction',
            'RGB direction',
            d.rgbDirection,
            on && d.rgbBorders
                ? (v) => _set(d.copyWith(rgbDirection: v))
                : null,
          ),
          _switch(
            'breathing',
            Icons.air,
            'Breathing',
            'Key borders pulse while keeping a visible outline',
            d.breathing,
            (v) => _set(
              v
                  ? d.copyWith(breathing: true, staticBorder: false)
                  : d.copyWith(breathing: false),
            ),
            enabled: on,
          ),
          ListTile(
            leading: const Icon(Icons.palette_outlined),
            title: const Text('Breathing color'),
            trailing: DropdownButton<int>(
              key: const ValueKey('decor-breathing-color'),
              value: _breathingColors.containsKey(d.breathingColor)
                  ? d.breathingColor
                  : null,
              hint: const Text('Custom'),
              items: [
                for (final preset in _breathingColors.entries)
                  DropdownMenuItem(
                    value: preset.key,
                    child: Text(preset.value),
                  ),
              ],
              onChanged: (value) => _set(d.copyWith(breathingColor: value)),
            ),
          ),
          _switch(
            'shine',
            Icons.flare,
            'Shine',
            'A theme-tinted highlight sweeps across key borders',
            d.shine,
            (v) => _set(d.copyWith(shine: v)),
            enabled: on,
          ),
          _direction(
            'shine-direction',
            'Shine direction',
            d.shineDirection,
            on && d.shine ? (v) => _set(d.copyWith(shineDirection: v)) : null,
          ),
          _header('Tuning'),
          _slider(
            key: 'speed',
            label: 'Speed: ${d.speed.toStringAsFixed(2)}×',
            value: d.speed,
            min: KeyboardDecor.minSpeed,
            max: KeyboardDecor.maxSpeed,
            divisions: 11,
            onChanged: (v) => _set(d.copyWith(speed: v)),
          ),
          _slider(
            key: 'brightness',
            label: 'Brightness: ${(d.brightness * 100).round()}%',
            value: d.brightness,
            min: KeyboardDecor.minBrightness,
            max: KeyboardDecor.maxBrightness,
            divisions: 18,
            onChanged: (v) => _set(d.copyWith(brightness: v)),
          ),
          _header('Where'),
          _switch(
            'covey',
            Icons.text_fields,
            'Text-box keyboard',
            'Covey\'s keyboard in every text box (Android)',
            d.covey,
            (v) => _set(d.copyWith(covey: v)),
            enabled: on,
          ),
          _switch(
            'terminal',
            Icons.terminal,
            'Terminal keyboard',
            'Static color, RGB wave, breathing and shine on the terminal\'s keyboard',
            d.terminal,
            (v) => _set(d.copyWith(terminal: v)),
            enabled: on,
          ),
          _switch(
            'window',
            Icons.crop_square,
            'Terminal window',
            'The same light around the terminal window, in step with the keys',
            d.window,
            (v) => _set(d.copyWith(window: v)),
            enabled: on,
          ),
          _switch(
            'chat',
            Icons.chat_bubble_outline,
            'Text boxes & composer',
            'The same light around the agent composer and text boxes on every screen',
            d.chat,
            (v) => _set(d.copyWith(chat: v)),
            enabled: on,
          ),
          const Padding(
            padding: EdgeInsets.fromLTRB(16, 16, 16, 0),
            child: Text(
              'The effects only paint light over the keyboard, the terminal window\'s border, '
              'the agent chat composer and text boxes across the app: '
              'keys, typing, terminal text and haptics are '
              'unchanged. Animated effects pause when Covey is in the background '
              'or when Android\'s Remove animations is on; static color uses zero animation. '
              'Same in Root, Shizuku and Standard.',
            ),
          ),
        ],
      ),
    );
  }
}
