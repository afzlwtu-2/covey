// Light effects for Covey's keyboards (static color, RGB borders, breathing, shine, lighting patterns, spider-web, broken-glass and spill key textures), the terminal window border, the agent chat composer, and text boxes across every screen on one shared clock.
import 'dart:async';
import 'dart:convert';
import 'dart:io' show FileSystemException;
import 'dart:math' as math;
import 'dart:ui' show ClipOp, lerpDouble;

import 'package:flutter/scheduler.dart';
import 'package:flutter/services.dart'
    show Clipboard, ClipboardData, PlatformException;
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart'
    show EnterSubmitField, plainError, showCoveyNotice;
import 'appearance.dart';
import 'covey_keyboard.dart' show CoveyKeyboardService;
import 'keyboard_skin.dart';
import 'keyboard_skin_store.dart';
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

/// A lighting pattern painted over the key borders on the shared clock. The owner picks one
/// [KeyboardLightEffect]; the patterns among them are saved here by [name], so add new values
/// at the end and never rename.
///
/// TODO(audio-visualizer): an Audio Visualizer pattern needs a continuous microphone level. The
/// only level Covey has today is Android's speech recognizer RMS during voice typing
/// (`SpeechTyping.kt`, `dev.covey/speech`), so it is left out until a scoped mic level helper
/// exists; it must not add a dependency or hold the microphone while the keyboard is idle.
enum KeyboardLightPattern {
  none('None', 'No pattern'),
  rainbowWave('Rainbow wave', 'Narrow bands of color scroll across the keys'),
  colorWave(
    'Color wave',
    'A brightness wave in one color drifts across the keys',
  ),
  spread('Spread', 'Light swells from the middle keys outward'),
  ambientRipple(
    'Ambient ripple',
    'Rings pulse out from the center on their own',
  ),
  reactive('Reactive', 'Pressed keys light up and fade'),
  ripple('Ripple', 'Each key press sends a ring across nearby keys'),
  waterfall('Waterfall', 'Streaks fall down the key columns'),
  spectrum('Spectrum cycle', 'Every key shifts through the colors together'),
  spiral('Spiral', 'Colors turn around the keyboard center'),
  radar('Radar', 'A beam sweeps back and forth'),
  starlight('Starlight', 'Random keys twinkle and fade'),
  marquee('Marquee', 'A short glowing segment runs along the key rows'),
  wingFlap(
    'Wing flap',
    'Wings of light sweep up and out from Space, lighting keys from below',
  );

  const KeyboardLightPattern(this.label, this.description);

  final String label;
  final String description;

  /// Lights every border, so it replaces the keys' own border as RGB and breathing do.
  bool get fills => switch (this) {
    rainbowWave || colorWave || spread || spectrum || spiral => true,
    _ => false,
  };

  /// Painted in the one chosen light color (rainbow patterns choose their own).
  bool get usesColor =>
      this != none && this != rainbowWave && this != spectrum && this != spiral;

  /// Follows the pattern direction.
  bool get usesDirection =>
      this == rainbowWave || this == colorWave || this == radar;

  /// Lights up from key presses.
  bool get reactsToKeys => this == reactive || this == ripple;
}

/// The one light effect the keys show, picked in one list (owner, 2026-12-17: no effect shown
/// twice, no toggles beside a pattern list). Steady, rainbow, breathing and shine are the
/// original effects; the rest are [KeyboardLightPattern]s of the same name. Rainbow wave is the
/// original RGB key borders (the pattern of that name duplicated it and loads as this one).
enum KeyboardLightEffect {
  none('None', 'Keys keep their own borders'),
  steady('Steady glow', 'Borders glow steadily in the light color'),
  rainbow('Rainbow wave', 'A rainbow flows across the key borders'),
  spectrum('Spectrum cycle', 'Every key shifts through the colors together'),
  spiral('Spiral', 'Colors turn around the keyboard center'),
  breathing('Breathing', 'Borders slowly brighten and dim'),
  colorWave('Color wave', 'A brightness wave drifts across the keys'),
  shine('Shine', 'A highlight sweeps across the borders now and then'),
  radar('Radar', 'A beam sweeps back and forth'),
  marquee('Marquee', 'A short glowing segment runs along the key rows'),
  spread('Spread', 'Light swells from the middle keys outward'),
  ambientRipple(
    'Ambient ripple',
    'Rings pulse out from the center on their own',
  ),
  wingFlap(
    'Wing flap',
    'Wings of light sweep up and out from Space, lighting keys from below',
  ),
  waterfall('Waterfall', 'Streaks fall down the key columns'),
  starlight('Starlight', 'Random keys twinkle and fade'),
  reactive('Reactive', 'Pressed keys light up and fade'),
  ripple('Ripple', 'Each key press sends a ring across nearby keys');

  const KeyboardLightEffect(this.label, this.description);

  final String label;
  final String description;

  /// The pattern that paints it, or null for the original four and none.
  KeyboardLightPattern? get pattern => switch (this) {
    none || steady || rainbow || breathing || shine => null,
    _ => KeyboardLightPattern.values.byName(name),
  };

  /// Painted in the one light color (the rainbow effects choose their own).
  bool get usesColor =>
      this != none && this != rainbow && this != spectrum && this != spiral;

  /// Follows the direction setting.
  bool get usesDirection =>
      this == rainbow || this == shine || this == colorWave || this == radar;

  /// Moves on the clock (all but none and steady).
  bool get animated => this != none && this != steady;

  /// Lights up from key presses.
  bool get reactsToKeys => this == reactive || this == ripple;
}

/// A pattern drawn on the keycaps. Spider web and broken glass are one piece across the keys
/// (like the spider-web keycaps of a GravaStar board): each key paints its own slice, so the
/// lines run on from key to key, and they do not move. Spill gives each key its own drips, lit
/// by the key's light. Any light effect still plays on the key borders around it.
enum KeyboardKeyTexture {
  none('None', 'Plain keycaps'),
  spiderWeb('Spider web', 'One web spun across the keys from the middle'),
  brokenGlass('Broken glass', 'Cracks spread across the keys from one impact'),
  spill(
    'Spill',
    'Clear keycaps with liquid dripping down their fronts, lit by the keys',
  );

  const KeyboardKeyTexture(this.label, this.description);

  final String label;
  final String description;
}

/// Light effects for Covey's keyboards (Covey keyboard settings → Keyboard decoration).
///
/// Everything here is paint only: the effects never change key sizes, touch targets or what a
/// key types. They animate only while a keyboard is on screen and Covey is in front, and stand
/// still when the system asks for reduced motion.
class KeyboardDecor {
  const KeyboardDecor({
    this.enabled = false,
    this.staticBorder = false,
    this.staticColor = 0,
    this.rgbBorders = true,
    this.rgbDirection = KeyboardLightDirection.keyOrder,
    this.breathing = false,
    this.breathingColor = 0,
    this.shine = false,
    this.shineDirection = KeyboardLightDirection.keyOrder,
    this.pattern = KeyboardLightPattern.none,
    this.patternDirection = KeyboardLightDirection.leftToRight,
    this.texture = KeyboardKeyTexture.none,
    this.speed = 1.0,
    this.brightness = 0.7,
    this.glowWidth = 2.5,
    this.covey = true,
    this.terminal = true,
    this.window = true,
    this.chat = true,
    this.skin = '',
  });

  /// Master decorations switch. Off by default.
  final bool enabled;

  /// Lights key, terminal and text-box borders steadily with [staticColor] (no animation).
  final bool staticBorder;

  /// The one light color (opaque ARGB), or zero (the default) for the theme's accent.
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

  /// One lighting pattern on top of the effects above; [KeyboardLightPattern.none] by default.
  final KeyboardLightPattern pattern;
  final KeyboardLightDirection patternDirection;

  /// Lines drawn across the keycaps; [KeyboardKeyTexture.none] by default.
  final KeyboardKeyTexture texture;

  /// Animation speed, 0.25–3×.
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

  /// The id of the keyboard skin in use (Keyboard decoration → Skin), or empty for none.
  final String skin;

  bool get hasSkin => skin.isNotEmpty;

  static const minSpeed = 0.25, maxSpeed = 3.0;
  static const minBrightness = 0.1, maxBrightness = 1.0;
  static const minGlow = 1.0, maxGlow = 6.0;

  bool get anyEffect =>
      staticBorder ||
      rgbBorders ||
      breathing ||
      shine ||
      pattern != KeyboardLightPattern.none ||
      texture != KeyboardKeyTexture.none ||
      hasSkin;
  bool get needsAnimation =>
      rgbBorders ||
      breathing ||
      shine ||
      pattern != KeyboardLightPattern.none ||
      skinLight != null;

  /// The chosen imported skin, once the skin folder has been read; null when none or missing.
  KeyboardSkin? get skinData =>
      hasSkin ? KeyboardSkinStore.instance.skins.value[skin] : null;

  /// The chosen skin's light, which replaces the effect.
  SkinLight? get skinLight => skinData?.light;
  bool get active => enabled && anyEffect;

  /// The effect shown: a pattern first, then breathing, rainbow, shine and steady, as the
  /// painter layers them (settings from before the single list can hold more than one).
  KeyboardLightEffect get effect {
    if (pattern == KeyboardLightPattern.rainbowWave) {
      return KeyboardLightEffect.rainbow;
    }
    if (pattern != KeyboardLightPattern.none) {
      return KeyboardLightEffect.values.byName(pattern.name);
    }
    if (breathing) return KeyboardLightEffect.breathing;
    if (rgbBorders) return KeyboardLightEffect.rainbow;
    if (shine) return KeyboardLightEffect.shine;
    if (staticBorder) return KeyboardLightEffect.steady;
    return KeyboardLightEffect.none;
  }

  /// The direction the shown effect moves in.
  KeyboardLightDirection get direction => switch (effect) {
    KeyboardLightEffect.rainbow => rgbDirection,
    KeyboardLightEffect.shine => shineDirection,
    _ => patternDirection,
  };

  /// Shows [e] alone, keeping the direction and painting breathing in the light color.
  KeyboardDecor withEffect(KeyboardLightEffect e) {
    final dir = direction;
    return copyWith(
      staticBorder: e == KeyboardLightEffect.steady,
      rgbBorders: e == KeyboardLightEffect.rainbow,
      breathing: e == KeyboardLightEffect.breathing,
      shine: e == KeyboardLightEffect.shine,
      pattern: e.pattern ?? KeyboardLightPattern.none,
      breathingColor: staticColor,
      rgbDirection: dir,
      shineDirection: dir,
      patternDirection: dir,
    );
  }

  /// The one light color, for every effect that uses one.
  KeyboardDecor withColor(int argb) =>
      copyWith(staticColor: argb, breathingColor: argb);

  /// Moves the shown effect (and any picked later) in [d].
  KeyboardDecor withDirection(KeyboardLightDirection d) =>
      copyWith(rgbDirection: d, shineDirection: d, patternDirection: d);

  /// The light replaces the plain border (static color, RGB, breathing or a filling pattern).
  bool get replacesBase => skinLight != null
      ? skinLight!.border
      : staticBorder || breathing || rgbBorders || pattern.fills;

  /// What text boxes and the composer keep while Covey's keyboard is not on screen: only the
  /// steady static color, never an animation.
  KeyboardDecor get resting => copyWith(
    rgbBorders: false,
    breathing: false,
    shine: false,
    pattern: KeyboardLightPattern.none,
    skin: '',
  );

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
    KeyboardLightPattern? pattern,
    KeyboardLightDirection? patternDirection,
    KeyboardKeyTexture? texture,
    double? speed,
    double? brightness,
    double? glowWidth,
    bool? covey,
    bool? terminal,
    bool? window,
    bool? chat,
    String? skin,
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
    pattern: pattern ?? this.pattern,
    patternDirection: patternDirection ?? this.patternDirection,
    texture: texture ?? this.texture,
    speed: speed ?? this.speed,
    brightness: brightness ?? this.brightness,
    glowWidth: glowWidth ?? this.glowWidth,
    covey: covey ?? this.covey,
    terminal: terminal ?? this.terminal,
    window: window ?? this.window,
    chat: chat ?? this.chat,
    skin: skin ?? this.skin,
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
    'effect': effect.name,
    'pattern': pattern.name,
    'pattern_direction': patternDirection.name,
    if (texture != KeyboardKeyTexture.none) 'texture': texture.name,
    'speed': speed,
    'brightness': brightness,
    'glow_width': glowWidth,
    'covey': covey,
    'terminal': terminal,
    'window': window,
    'chat': chat,
    if (skin.isNotEmpty) 'skin': skin,
  };

  factory KeyboardDecor.fromJson(Map<String, dynamic> map) {
    const base = KeyboardDecor();
    double num_(String key, double fallback, double lo, double hi) {
      final v = (map[key] as num?)?.toDouble() ?? fallback;
      return v.isFinite ? v.clamp(lo, hi) : fallback;
    }

    bool flag(String key, bool fallback) =>
        map[key] is bool ? map[key] as bool : fallback;
    KeyboardLightDirection direction(
      String key, [
      KeyboardLightDirection fallback = KeyboardLightDirection.keyOrder,
    ]) =>
        KeyboardLightDirection.values
            .where((direction) => direction.name == map[key])
            .firstOrNull ??
        fallback;
    final color = map['breathing_color'];
    final rawStatic = map['static_color'];
    final parsedStaticColor =
        rawStatic is int &&
            (rawStatic == 0 ||
                (rawStatic >= 0xff000000 && rawStatic <= 0xffffffff))
        ? rawStatic
        : base.staticColor;
    final loaded = KeyboardDecor(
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
      pattern:
          KeyboardLightPattern.values
              .where((pattern) => pattern.name == map['pattern'])
              .firstOrNull ??
          KeyboardLightPattern.none,
      patternDirection: direction('pattern_direction', base.patternDirection),
      texture:
          KeyboardKeyTexture.values
              .where((texture) => texture.name == map['texture'])
              .firstOrNull ??
          KeyboardKeyTexture.none,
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
      skin:
          map['skin'] is String &&
              KeyboardSkin.idPattern.hasMatch(map['skin'] as String)
          ? map['skin'] as String
          : base.skin,
    );
    // One effect at a time: saved settings name it; older ones keep the effect that showed
    // most, and a breathing color of their own becomes the light color.
    final saved = KeyboardLightEffect.values
        .where((e) => e.name == map['effect'])
        .firstOrNull;
    if (saved != null) return loaded.withEffect(saved);
    final effect = loaded.effect;
    // Builds before the single list saved cyan as the default static color, not a choice the
    // owner made: those settings take the theme's color (owner, 2026-12-17).
    final themed = loaded.staticColor == 0xff00e5ff
        ? loaded.copyWith(staticColor: 0)
        : loaded;
    final colored =
        effect == KeyboardLightEffect.breathing && loaded.breathingColor != 0
        ? themed.copyWith(staticColor: loaded.breathingColor)
        : themed;
    return colored.withEffect(effect);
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
    // Skins first, so a keyboard that follows the saved decoration finds its skin.
    try {
      await KeyboardSkinStore.instance.refresh();
    } catch (_) {}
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

  /// Recent key presses for the Reactive and Ripple patterns, in clock time.
  final presses = <({Offset center, double at})>[];

  void advance(double by) {
    seconds += by;
    notifyListeners();
  }

  void press(Offset center) {
    presses.removeWhere((p) => seconds - p.at > _pressLife);
    if (presses.length >= 12) presses.removeAt(0);
    presses.add((center: center, at: seconds));
  }
}

/// How long, in clock seconds, a press lights the Reactive and Ripple patterns.
const _pressLife = 1.6;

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

/// The light color the owner picked, or the theme accent.
Color _userColor(KeyboardDecor decor, Color accent) =>
    decor.staticColor == 0 ? accent : Color(decor.staticColor);

/// A keyboard skin's palette changes, resolved to colors.
class KeyboardSkinStyle {
  const KeyboardSkinStyle({
    required this.colors,
    this.borderWidth,
    this.keyRadius,
  });

  /// Palette key (`key`, `border`, `label`, … as in the skin format) → color.
  final Map<String, Color> colors;
  final double? borderWidth;
  final double? keyRadius;
}

/// Changes when the decoration or the skins change, so keyboards restyle.
final Listenable keyboardSkinChanges = Listenable.merge([
  KeyboardDecorService.instance.decor,
  KeyboardSkinStore.instance.skins,
]);

/// The palette changes of the skin that applies to the terminal keyboard ([terminal]) or the
/// text-box keyboard, from [preview] (the settings preview) or the saved decoration; null
/// when decorations are off there or no skin is chosen.
KeyboardSkinStyle? keyboardSkinStyle(
  BuildContext context, {
  required String appearance,
  KeyboardDecor? preview,
  required bool terminal,
}) {
  final decor = preview ?? KeyboardDecorService.instance.decor.value;
  if (!decor.enabled ||
      (preview == null && !decor.on(terminalKeyboard: terminal))) {
    return null;
  }
  final skin = decor.skinData;
  if (skin == null) return null;
  if (skin.colors.isEmpty &&
      skin.borderWidth == null &&
      skin.keyRadius == null) {
    return null;
  }
  final accent = _decorAccent(Theme.of(context), appearance);
  final user = _userColor(decor, accent);
  return KeyboardSkinStyle(
    colors: {
      for (final e in skin.colors.entries)
        e.key: e.value.resolve(accent: accent, user: user),
    },
    borderWidth: skin.borderWidth,
    keyRadius: skin.keyRadius,
  );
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
    return decor != null && decor.replacesBase;
  }

  /// Tells a key-reactive pattern (Reactive, Ripple) that the key at [center] was pressed.
  /// Nothing happens while no such pattern is on or animations are removed.
  static void press(BuildContext context, Offset center) {
    final data = context.getInheritedWidgetOfExactType<_DecorData>();
    if (data == null || !(data.decor?.pattern.reactsToKeys ?? false)) return;
    if (MediaQuery.maybeDisableAnimationsOf(context) ?? false) return;
    data.clock.press(center);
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
    final run =
        (_on || _windowOn) && _decor.needsAnimation && !still && !hosted;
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
      // Published whenever the Covey text keyboard is on screen and lit, so text boxes and the
      // composer follow it only then (and keep their resting border otherwise).
      final light = _on ? _TextLight(_decor, accent) : null;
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
    this.path,
    this.span,
    this.count = 0,
  });

  final int index;

  /// How many keys the keyboard has.
  final int count;
  final Offset center;
  final double radius;
  final Widget child;
  final Color? borderColor;
  final double borderWidth;

  /// Where the key sits, 0–1, on a path that snakes along the rows (the Marquee pattern).
  final double? path;

  /// The key's width and height in the keyboard's 0–1 coordinates, so a key texture can be
  /// drawn as one piece across all keys (null: no texture on this border).
  final Size? span;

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
              path: path,
              span: span,
              count: count,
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
        child: builder(context, !(lit && decor.replacesBase)),
      ),
    );
  }
}

/// Lights a border outside the keyboard (the agent chat's text box, Send button, or any custom
/// input container) with the keyboard's decoration on the shared clock, but only while Covey's
/// keyboard is on screen and lit. Otherwise (hidden, a hardware keyboard or the system keyboard)
/// the border keeps its resting look: the steady static color when that is on, else plain.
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

  /// Optional decoration override (used by the settings preview, inside a
  /// [KeyboardDecorFrame] with the same override, whose clock it then follows).
  final KeyboardDecor? decor;
  final String? appearance;

  @override
  Widget build(BuildContext context) {
    // Breathe from the keys' resting border, so the box fades and brightens as the keys do.
    final resting = _KeyBorderData.of(context) ?? borderColor;
    // A preview runs on the clock of the preview frame around it, in step with its keys.
    final clock = decor == null
        ? _textClock
        : context.dependOnInheritedWidgetOfExactType<_DecorData>()?.clock ??
              _textClock;
    return ValueListenableBuilder<KeyboardDecor>(
      valueListenable: KeyboardDecorService.instance.decor,
      builder: (context, saved, _) => ValueListenableBuilder<_TextLight?>(
        valueListenable: _textLight,
        builder: (context, light, _) {
          final effective = decor ?? light?.decor ?? saved.resting;
          final lit = active && effective.active && effective.chat;
          final accent =
              light?.accent ?? _decorAccent(Theme.of(context), appearance);
          return CustomPaint(
            foregroundPainter: !lit
                ? null
                : _KeyBorderPainter(
                    clock: clock,
                    decor: effective,
                    accent: accent,
                    borderColor: resting,
                    borderWidth: borderWidth,
                    index: 0,
                    center: center,
                    radius: radius,
                  ),
            child: RepaintBoundary(
              child: builder(context, !(lit && effective.replacesBase)),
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
    if (!decor.replacesBase) {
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
      final extent = lerpDouble(
        0.0,
        gapExtent + gapPadding * 2.0,
        gapPercentage,
      )!;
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
      presses: _textClock.presses,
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
/// [Theme] and drives the shared [_textClock] ticker only when an animated effect is on, Covey's
/// text keyboard is on screen and the app is in the foreground. Text boxes follow the keyboard's
/// decoration only while it is on screen and keep the steady static color (or their plain
/// border) otherwise. Static-color-only decorations run zero tickers.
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
    _textLight.addListener(_changed);
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _sync();
  }

  /// Covey's text keyboard is on screen and lit.
  bool get _keyboardLit => _textLight.value != null;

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
    _textLight.removeListener(_changed);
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
        d.covey &&
        (_keyboardLit || _kb.visible.value);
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
    if (d.active && d.chat && d.needsAnimation && _keyboardLit) {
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
    for (final candidate in [
      base.enabledBorder,
      base.focusedBorder,
      base.border,
    ]) {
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
    final decorated = _decorateTheme(
      baseTheme,
      _keyboardLit ? d : d.resting,
      keyBorder,
    );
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
  List<({Offset center, double at})> presses = const [],
  double? path,
  required KeyboardDecor decor,
  required Color accent,
  required Color? borderColor,
  required double borderWidth,
  required int index,
  required Offset center,
  required BorderRadius borderRadius,
  Rect? gapClipRect,
  ({Color color, double level})? skinLit,
}) {
  if (rect.isEmpty) return;
  final skinLight = decor.skinLight;
  if (skinLight != null && !skinLight.border) return;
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
  if (skinLight != null) {
    final lit =
        skinLit ??
        _evaluateSkinLight(
          skinLight,
          decor: decor,
          accent: accent,
          t: t,
          center: center,
          index: index,
          presses: presses,
        );
    final alpha = (lit.level * decor.brightness).clamp(0.0, 1.0);
    if (alpha > 0.004) {
      paint.color = lit.color.withValues(alpha: alpha);
      if (skinLight.gradient != 'none') {
        final bottom = skinLight.gradient == 'bottom';
        paint.shader = LinearGradient(
          begin: bottom ? Alignment.topCenter : Alignment.bottomCenter,
          end: bottom ? Alignment.bottomCenter : Alignment.topCenter,
          colors: [
            lit.color.withValues(alpha: alpha * 0.45),
            lit.color.withValues(alpha: alpha),
          ],
        ).createShader(rect);
      }
      canvas.drawRRect(border, paint);
    }
    if (gapClipRect != null) canvas.restore();
    return;
  }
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
  if (decor.pattern != KeyboardLightPattern.none) {
    final light = _patternLight(
      decor: decor,
      accent: accent,
      t: t,
      center: center,
      index: index,
      path: path,
      presses: presses,
    );
    if (light != null && light.level > 0.004) {
      final alpha = (light.level * decor.brightness).clamp(0.0, 1.0);
      paint
        ..shader = null
        ..color = light.color.withValues(alpha: alpha);
      if (decor.pattern == KeyboardLightPattern.wingFlap) {
        // Lit from below like a clear keycap: the front edge glows, the back edge less.
        paint.shader = LinearGradient(
          begin: Alignment.topCenter,
          end: Alignment.bottomCenter,
          colors: [
            light.color.withValues(alpha: alpha * 0.45),
            light.color.withValues(alpha: alpha),
          ],
        ).createShader(rect);
      }
      canvas.drawRRect(border, paint);
    }
  }
  if (decor.shine) {
    final direction = decor.shineDirection;
    final delay = direction == KeyboardLightDirection.keyOrder
        ? (index % 48) * 0.022
        : direction.position(center) * 1.35;
    final phase = ((t - delay) / 3.6) % 1.0;
    if (phase < 0.45) {
      final pos = -0.2 + phase / 0.45 * 1.4;
      final tint = decor.staticColor == 0 ? accent : Color(decor.staticColor);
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

/// Width to height of a typical keyboard, so distances in its 0–1 coordinates are round.
const _keyboardAspect = 2.0;

/// The keyboard's middle (around the middle keys, above Space), in 0–1 coordinates.
const _keyboardMiddle = Offset(0.5, 0.55);

/// Distance from [a] to [b] in keyboard coordinates, about 0–1 across the keyboard.
double _keyboardDistance(Offset a, Offset b) {
  final dx = (a.dx - b.dx) * _keyboardAspect;
  final dy = a.dy - b.dy;
  return math.sqrt(dx * dx + dy * dy) / _keyboardAspect;
}

/// A repeatable 0–1 value for [x] (which key twinkles, how fast a column falls).
double _hash(double x) {
  final v = math.sin(x * 12.9898 + 78.233) * 43758.5453;
  return v - v.floorToDouble();
}

/// How strongly [decor]'s pattern lights the border at [center] at clock time [t] (0: dark).
@visibleForTesting
double keyboardPatternLevel(KeyboardDecor decor, Offset center, double t) =>
    _patternLight(
      decor: decor,
      accent: const Color(0xff808080),
      t: t,
      center: center,
      index: 0,
      path: null,
      presses: const [],
    )?.level ??
    0;

/// The color and strength (0–1, before brightness) of [KeyboardDecor.pattern] for the border at
/// [center] (keyboard 0–1 coordinates; borders above the keyboard have y < 0) at clock time [t].
/// Everything derives from the live layout's key centers, so every layout works.
({Color color, double level})? _patternLight({
  required KeyboardDecor decor,
  required Color accent,
  required double t,
  required Offset center,
  required int index,
  required double? path,
  required List<({Offset center, double at})> presses,
}) {
  final one = decor.staticColor == 0 ? accent : Color(decor.staticColor);
  final direction = decor.patternDirection;
  double along() => direction == KeyboardLightDirection.keyOrder
      ? (index % 48) / 48
      : direction.position(center);
  double wave(double x) => 0.5 + 0.5 * math.cos(2 * math.pi * x);
  switch (decor.pattern) {
    case KeyboardLightPattern.none:
      return null;
    case KeyboardLightPattern.rainbowWave:
      return (color: _rainbow(t / 3 - along() * 1.5, saturation: 1), level: 1);
    case KeyboardLightPattern.colorWave:
      return (color: one, level: 0.22 + 0.78 * wave(along() * 1.2 - t / 2.5));
    case KeyboardLightPattern.spread:
      final d = _keyboardDistance(center, _keyboardMiddle);
      final swell = wave(d * 1.6 - t / 2.4);
      return (
        color: one,
        level: (0.2 + 0.8 * swell * (1 - 0.55 * d.clamp(0.0, 1.0))),
      );
    case KeyboardLightPattern.ambientRipple:
      final d = _keyboardDistance(center, _keyboardMiddle);
      var level = 0.0;
      for (final offset in const [0.0, 0.5]) {
        final r = ((t / 2.6 + offset) % 1.0) * 1.2;
        final ring = 1 - (d - r).abs() / 0.12;
        if (ring > 0) level = math.max(level, ring * (1 - r / 1.2));
      }
      return (color: one, level: level);
    case KeyboardLightPattern.reactive:
      var level = 0.0;
      for (final p in presses) {
        if ((p.center - center).distanceSquared > 1e-6) continue;
        final age = t - p.at;
        if (age < 0 || age > 0.9) continue;
        final fade = 1 - age / 0.9;
        level = math.max(level, fade * fade);
      }
      return (color: one, level: level);
    case KeyboardLightPattern.ripple:
      var level = 0.0;
      for (final p in presses) {
        final age = t - p.at;
        if (age < 0 || age > _pressLife) continue;
        final r = age * 0.75;
        final ring = 1 - (_keyboardDistance(center, p.center) - r).abs() / 0.1;
        if (ring > 0) level = math.max(level, ring * (1 - age / _pressLife));
      }
      return (color: one, level: level);
    case KeyboardLightPattern.waterfall:
      final column = (center.dx * 11).floorToDouble();
      final seed = _hash(column + 1);
      final head =
          ((t * (0.3 + 0.35 * _hash(column + 7)) + seed * 1.7) % 1.7) - 0.35;
      final behind = head - center.dy;
      if (behind < 0 || behind > 0.5) return null;
      final level = math.pow(1 - behind / 0.5, 1.5).toDouble();
      return (
        color: Color.lerp(one, Colors.white, behind < 0.08 ? 0.45 : 0)!,
        level: level,
      );
    case KeyboardLightPattern.spectrum:
      return (color: _rainbow(t / 6, saturation: 1), level: 1);
    case KeyboardLightPattern.spiral:
      final dx = (center.dx - _keyboardMiddle.dx) * _keyboardAspect;
      final dy = center.dy - _keyboardMiddle.dy;
      final turn = math.atan2(dy, dx) / (2 * math.pi);
      final d = _keyboardDistance(center, _keyboardMiddle);
      return (color: _rainbow(turn + d * 0.6 - t / 4, saturation: 1), level: 1);
    case KeyboardLightPattern.radar:
      final position = direction == KeyboardLightDirection.keyOrder
          ? KeyboardLightDirection.leftToRight.position(center)
          : direction.position(center);
      final phase = (t / 3.2) % 1.0;
      final sweep = phase < 0.5 ? phase * 2 : 2 - phase * 2;
      final beam = -0.1 + 1.2 * sweep;
      final level = 1 - (position - beam).abs() / 0.14;
      return level > 0 ? (color: one, level: level) : null;
    case KeyboardLightPattern.starlight:
      final seed = _hash(center.dx * 97.1 + center.dy * 13.7 + index * 0.31);
      final period = 2.2 + 1.8 * seed;
      final cycle = ((t + seed * period) / period).floorToDouble();
      if (_hash(seed * 31 + cycle) > 0.3) return null;
      final phase = ((t + seed * period) / period) % 1.0;
      if (phase > 0.35) return null;
      return (
        color: Color.lerp(one, Colors.white, 0.3)!,
        level: math.sin(math.pi * phase / 0.35),
      );
    case KeyboardLightPattern.marquee:
      // Borders outside the keyboard sit just before its first key.
      final at = path ?? -0.06;
      final head = ((t / 5) % 1.0) * 1.25 - 0.12;
      final behind = head - at;
      if (behind < 0 || behind > 0.09) return null;
      return (color: one, level: 1 - behind / 0.09);
    case KeyboardLightPattern.wingFlap:
      return (color: one, level: _wingFlapLevel(center, t));
  }
}

/// Wing flap, measured from the owner's reference keyboard video (2026-12-17): the wings go
/// up, lighting the upper rows together, then come down, lighting the lower rows together,
/// once every 0.92 s at normal speed. Each flap starts at the middle columns and reaches the
/// wing tips (the side keys) about half a beat later. Keys never go fully dark.
double _wingFlapLevel(Offset center, double t) {
  final out = ((center.dx - 0.5).abs() * 2).clamp(0.0, 1.0);
  // 1 while the wing over this column is up, 0 while it is down.
  final up = 0.5 + 0.5 * math.cos(2 * math.pi * (t / 0.92 - 0.48 * out));
  // 1 for the upper rows (and borders above the keyboard), 0 for the lower rows, blended
  // across the middle so the light passes through it on the way up and down.
  final upper = ((0.5 - center.dy) / 0.35 * 0.5 + 0.5).clamp(0.0, 1.0);
  final lit = upper * up + (1 - upper) * (1 - up);
  return 0.2 + 0.8 * lit * lit * (3 - 2 * lit);
}

/// The color and strength (0–1) the keys' light has on the key at [center] now, for the
/// light that falls through a key texture (the Spill drips). Effects without a pattern give
/// their steady color.
({Color color, double level}) _keyLight({
  required KeyboardDecor decor,
  required Color accent,
  required double t,
  required Offset center,
  required int index,
  required double? path,
  required List<({Offset center, double at})> presses,
}) {
  final one = decor.staticColor == 0 ? accent : Color(decor.staticColor);
  if (decor.pattern != KeyboardLightPattern.none) {
    final light = _patternLight(
      decor: decor,
      accent: accent,
      t: t,
      center: center,
      index: index,
      path: path,
      presses: presses,
    );
    return light ?? (color: one, level: 0.0);
  }
  if (decor.rgbBorders) {
    final direction = decor.rgbDirection;
    final delay = direction == KeyboardLightDirection.keyOrder
        ? index / 24
        : direction.position(center);
    return (color: _rainbow(t / 5 - delay), level: 0.8);
  }
  if (decor.breathing) {
    final base = decor.breathingColor == 0
        ? accent
        : Color(decor.breathingColor);
    return (color: base, level: 0.5 - 0.5 * math.cos(2 * math.pi * t / 4));
  }
  return (color: one, level: 0.7);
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
    this.path,
    this.span,
    this.count = 0,
  }) : super(repaint: clock);

  final _DecorClock clock;
  final KeyboardDecor decor;
  final Color accent;
  final Color? borderColor;
  final double borderWidth;
  final int index;
  final Offset center;
  final double radius;
  final double? path;
  final Size? span;

  /// How many keys the keyboard has (skin expressions' `n`).
  final int count;

  @override
  void paint(Canvas canvas, Size size) {
    final span = this.span;
    final isKey = span != null;
    final skin = decor.skinData;
    final skinLight = skin?.light;
    final skinTexture = isKey ? skin?.texture : null;
    // A skin's light and texture replace the chosen effect and texture; what it leaves out
    // keeps the owner's own.
    final backlit =
        isKey &&
        (skinLight != null
            ? skinLight.fill != null
            : decor.pattern == KeyboardLightPattern.wingFlap);
    final textured =
        isKey &&
        skinTexture == null &&
        decor.texture != KeyboardKeyTexture.none;
    final spill = textured && decor.texture == KeyboardKeyTexture.spill;
    ({Color color, double level})? lit;
    if (skinLight != null) {
      lit = _evaluateSkinLight(
        skinLight,
        decor: decor,
        accent: accent,
        t: clock.seconds,
        center: center,
        index: index,
        count: count,
        span: span,
        presses: clock.presses,
      );
    }
    if (backlit || spill || skinTexture != null) {
      final light =
          lit ??
          (skinTexture != null &&
                  decor.pattern == KeyboardLightPattern.none &&
                  !decor.rgbBorders &&
                  !decor.breathing &&
                  !decor.staticBorder &&
                  !decor.shine
              ? (color: _userColor(decor, accent), level: 0.0)
              : _keyLight(
                  decor: decor,
                  accent: accent,
                  t: clock.seconds,
                  center: center,
                  index: index,
                  path: path,
                  presses: clock.presses,
                ));
      if (backlit) {
        final fill = skinLight?.fill;
        _paintBacklight(
          canvas,
          size,
          light,
          decor.brightness,
          radius,
          strength: fill?.strength ?? 0.3,
          from: fill?.from ?? 'bottom',
          reach: fill?.reach ?? 0.65,
        );
      }
      if (spill) {
        _paintSpill(canvas, size, light, decor.brightness, center, radius);
      }
      if (skinTexture != null) {
        skinTexture.paint(
          canvas,
          size,
          center: center,
          span: span!,
          radius: radius,
          random: _keyRandom(center),
          light: light,
          brightness: decor.brightness,
          accent: accent,
          user: _userColor(decor, accent),
        );
      }
    }
    if (textured && !spill) {
      _paintKeyTexture(
        canvas,
        size,
        texture: decor.texture,
        center: center,
        span: span,
        radius: radius,
        brightness: decor.brightness,
      );
    }
    _paintDecorBorder(
      canvas: canvas,
      rect: Offset.zero & size,
      t: clock.seconds,
      presses: clock.presses,
      path: path,
      decor: decor,
      accent: accent,
      borderColor: borderColor,
      borderWidth: borderWidth,
      index: index,
      center: center,
      borderRadius: BorderRadius.circular(radius),
      skinLit: lit,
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
      old.path != path ||
      old.span != span ||
      old.count != count ||
      !identical(old.decor.skinData, decor.skinData) ||
      old.clock != clock;
}

/// Paints [texture] inside one key: the slice of a keyboard-wide web or crack pattern that
/// falls on this key, so the lines continue from key to key.
void _paintKeyTexture(
  Canvas canvas,
  Size size, {
  required KeyboardKeyTexture texture,
  required Offset center,
  required Size span,
  required double radius,
  required double brightness,
}) {
  if (size.isEmpty || span.width <= 0 || span.height <= 0) return;
  // The whole keyboard in this key's pixels, and where this key sits in it.
  final board = Size(size.width / span.width, size.height / span.height);
  final origin = Offset(
    center.dx * board.width - size.width / 2,
    center.dy * board.height - size.height / 2,
  );
  final lines = _textureLines(texture, board);
  final paint = Paint()
    ..style = PaintingStyle.stroke
    ..strokeCap = StrokeCap.round
    ..strokeJoin = StrokeJoin.round
    ..isAntiAlias = true
    ..strokeWidth = texture == KeyboardKeyTexture.spiderWeb ? 0.9 : 0.8
    ..color = Colors.white.withValues(
      alpha: (0.22 + 0.3 * brightness).clamp(0.0, 1.0),
    );
  canvas.save();
  canvas.clipRRect(
    RRect.fromRectAndRadius(Offset.zero & size, Radius.circular(radius)),
  );
  canvas.translate(-origin.dx, -origin.dy);
  canvas.drawPath(lines, paint);
  canvas.restore();
}

/// A backlit clear keycap (Wing flap): the light enters at the key's front (bottom) edge and
/// glows softly up through the cap.
void _paintBacklight(
  Canvas canvas,
  Size size,
  ({Color color, double level}) light,
  double brightness,
  double radius, {
  double strength = 0.3,
  String from = 'bottom',
  double reach = 0.65,
}) {
  if (size.isEmpty || light.level <= 0.004) return;
  final a = (light.level * brightness).clamp(0.0, 1.0) * strength;
  final c = light.color;
  final rect = Offset.zero & size;
  final colors = [
    c.withValues(alpha: a),
    c.withValues(alpha: a * 0.27),
    c.withValues(alpha: 0),
  ];
  final stops = [0.0, reach * 0.46, reach];
  canvas.save();
  canvas.clipRRect(RRect.fromRectAndRadius(rect, Radius.circular(radius)));
  canvas.drawRect(
    rect,
    Paint()
      ..shader = from == 'center'
          ? RadialGradient(
              radius: 0.75,
              colors: colors,
              stops: stops,
            ).createShader(rect)
          : LinearGradient(
              begin: from == 'top'
                  ? Alignment.topCenter
                  : Alignment.bottomCenter,
              end: from == 'top' ? Alignment.bottomCenter : Alignment.topCenter,
              colors: colors,
              stops: stops,
            ).createShader(rect),
  );
  canvas.restore();
}

/// Inputs reused for every skin expression evaluation (painting is single-threaded).
final _skinContext = SkinKeyContext();

/// A repeatable 0–1 number for the key at [center].
double _keyRandom(Offset center) =>
    _hash(center.dx * 97.1 + center.dy * 13.7 + 0.5);

/// The light of a skin on the key or border at [center] now.
({Color color, double level}) _evaluateSkinLight(
  SkinLight light, {
  required KeyboardDecor decor,
  required Color accent,
  required double t,
  required Offset center,
  required int index,
  int count = 0,
  Size? span,
  required List<({Offset center, double at})> presses,
}) {
  var press = 1000.0;
  for (final p in presses) {
    if ((p.center - center).distanceSquared > 1e-6) continue;
    final age = t - p.at;
    if (age >= 0 && age < press) press = age;
  }
  final c = _skinContext
    ..t = t
    ..x = center.dx
    ..y = center.dy
    ..w = span?.width ?? 0
    ..h = span?.height ?? 0
    ..i = index.toDouble()
    ..n = count.toDouble()
    ..r = _keyRandom(center)
    ..key = span != null ? 1 : 0
    ..press = press
    ..presses = presses;
  return light.evaluate(c, accent: accent, user: _userColor(decor, accent));
}

/// The Spill texture on one key: the edge of a liquid layer waving across the cap, with drips
/// running down its front. The wave is faint white like the clear cap; the drips carry the
/// key's light, brightest at their rounded ends.
void _paintSpill(
  Canvas canvas,
  Size size,
  ({Color color, double level}) light,
  double brightness,
  Offset center,
  double radius,
) {
  if (size.isEmpty) return;
  final seed =
      (center.dx * 1000).round() * 7919 + (center.dy * 1000).round() * 131;
  final shape = _spillPath(size, seed);
  final a = (0.35 + 0.65 * light.level) * brightness;
  final rect = Offset.zero & size;
  final top = shape.top / size.height;
  final shader = LinearGradient(
    begin: Alignment.topCenter,
    end: Alignment.bottomCenter,
    colors: [
      Colors.white.withValues(alpha: (0.22 + 0.3 * brightness).clamp(0.0, 1.0)),
      Color.lerp(
        Colors.white,
        light.color,
        0.6,
      )!.withValues(alpha: (0.6 * a).clamp(0.0, 1.0)),
      light.color.withValues(alpha: a.clamp(0.0, 1.0)),
    ],
    stops: [top, (top + 0.2).clamp(top, 1.0), 1],
  ).createShader(rect);
  canvas.save();
  canvas.clipRRect(RRect.fromRectAndRadius(rect, Radius.circular(radius)));
  // A soft glow under the line, then the line itself.
  canvas.drawPath(
    shape.path,
    Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = 3
      ..strokeJoin = StrokeJoin.round
      ..color = light.color.withValues(alpha: (0.18 * a).clamp(0.0, 1.0)),
  );
  canvas.drawPath(
    shape.path,
    Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.0
      ..strokeCap = StrokeCap.round
      ..strokeJoin = StrokeJoin.round
      ..isAntiAlias = true
      ..shader = shader,
  );
  canvas.restore();
}

/// One key's spill outline in its own pixels (built once per key size and position): a wave
/// across the upper part of the cap that dips into one drip per 30 px of key width.
({Path path, double top}) _spillPath(Size size, int seed) {
  final key = '${size.width.round()}x${size.height.round()}:$seed';
  final cached = _spillCache[key];
  if (cached != null) return cached;
  final rnd = math.Random(seed);
  final w = size.width, h = size.height;
  final top = h * (0.26 + rnd.nextDouble() * 0.12);
  double level() => top + (rnd.nextDouble() - 0.5) * h * 0.1;
  final drips = math.max(1, (w / 30).round());
  final path = Path();
  var x = -2.0, y = level();
  path.moveTo(x, y);
  void waveTo(double nx, double ny) {
    final bulge = (rnd.nextDouble() - 0.5) * h * 0.22;
    path.cubicTo(
      x + (nx - x) / 3,
      y + bulge,
      x + (nx - x) * 2 / 3,
      ny - bulge,
      nx,
      ny,
    );
    x = nx;
    y = ny;
  }

  for (var i = 0; i < drips; i++) {
    final r = (w * 0.06).clamp(1.8, 3.4);
    final cx = w * (i + 0.3 + rnd.nextDouble() * 0.4) / drips;
    final bottom = y + (h - y) * (0.5 + rnd.nextDouble() * 0.6);
    waveTo(cx - r, level());
    path
      ..lineTo(cx - r, math.max(y, bottom - r))
      ..arcToPoint(
        Offset(cx + r, math.max(y, bottom - r)),
        radius: Radius.circular(r),
        clockwise: false,
      );
    x = cx + r;
    y = level();
    path.lineTo(x, y);
  }
  waveTo(w + 2, level());
  if (_spillCache.length >= 160) _spillCache.remove(_spillCache.keys.first);
  return _spillCache[key] = (path: path, top: top);
}

final _spillCache = <String, ({Path path, double top})>{};

/// The texture's lines over a whole keyboard of [board] pixels, built once per size.
Path _textureLines(KeyboardKeyTexture texture, Size board) {
  final key = '${texture.name}:${board.width.round()}x${board.height.round()}';
  final cached = _textureCache[key];
  if (cached != null) return cached;
  final path = texture == KeyboardKeyTexture.spiderWeb
      ? _spiderWeb(board)
      : _brokenGlass(board);
  if (_textureCache.length >= 8) _textureCache.remove(_textureCache.keys.first);
  return _textureCache[key] = path;
}

final _textureCache = <String, Path>{};

/// Spokes from a hub a little off the middle, and rings that sag between them.
Path _spiderWeb(Size board) {
  final rnd = math.Random(7);
  final hub = Offset(board.width * 0.47, board.height * 0.52);
  final reach = math.sqrt(
    board.width * board.width + board.height * board.height,
  );
  const spokes = 16;
  final angles = [
    for (var i = 0; i < spokes; i++)
      i * 2 * math.pi / spokes + (rnd.nextDouble() - 0.5) * 0.24,
  ];
  Offset at(double angle, double r) =>
      hub + Offset(math.cos(angle), math.sin(angle)) * r;
  final path = Path();
  for (final a in angles) {
    path
      ..moveTo(hub.dx, hub.dy)
      ..lineTo(at(a, reach).dx, at(a, reach).dy);
  }
  for (var r = 9.0; r < reach; r *= 1.42) {
    final ring = [
      for (final a in angles) at(a, r * (1 + (rnd.nextDouble() - 0.5) * 0.16)),
    ];
    path.moveTo(ring.first.dx, ring.first.dy);
    for (var i = 0; i < spokes; i++) {
      final from = ring[i], to = ring[(i + 1) % spokes];
      // Silk sags toward the hub between two spokes.
      final mid = Offset.lerp(from, to, 0.5)!;
      final sag = Offset.lerp(mid, hub, 0.14)!;
      path
        ..moveTo(from.dx, from.dy)
        ..quadraticBezierTo(sag.dx, sag.dy, to.dx, to.dy);
    }
  }
  return path;
}

/// Jagged cracks running out from one impact, a few branching, with broken rings near it.
Path _brokenGlass(Size board) {
  final rnd = math.Random(11);
  final impact = Offset(board.width * 0.42, board.height * 0.55);
  final reach = math.sqrt(
    board.width * board.width + board.height * board.height,
  );
  final path = Path();
  const cracks = 22;
  final points = <List<Offset>>[];
  void crack(Offset from, double angle, double limit, List<Offset>? keep) {
    var p = from;
    var a = angle;
    var gone = 0.0;
    path.moveTo(p.dx, p.dy);
    while (gone < limit) {
      final step = 7 + rnd.nextDouble() * 14;
      a += (rnd.nextDouble() - 0.5) * 0.5;
      p += Offset(math.cos(a), math.sin(a)) * step;
      gone += step;
      path.lineTo(p.dx, p.dy);
      keep?.add(p);
      if (keep != null && rnd.nextDouble() < 0.12) {
        final side = rnd.nextBool() ? 1 : -1;
        final back = p;
        crack(
          p,
          a + side * (0.4 + rnd.nextDouble() * 0.5),
          20 + rnd.nextDouble() * 50,
          null,
        );
        path.moveTo(back.dx, back.dy);
      }
    }
  }

  for (var i = 0; i < cracks; i++) {
    final along = <Offset>[impact];
    crack(
      impact,
      i * 2 * math.pi / cracks + (rnd.nextDouble() - 0.5) * 0.2,
      reach,
      along,
    );
    points.add(along);
  }
  // Rings of short cracks between neighbouring cracks, close to the impact; some are missing.
  for (final step in const [1, 2, 4, 7]) {
    for (var i = 0; i < cracks; i++) {
      final a = points[i], b = points[(i + 1) % cracks];
      if (step >= a.length || step >= b.length || rnd.nextDouble() < 0.35) {
        continue;
      }
      path
        ..moveTo(a[step].dx, a[step].dy)
        ..lineTo(b[step].dx, b[step].dy);
    }
  }
  return path;
}

/// Short summary for the Settings row.
String keyboardDecorSummary(KeyboardDecor d) {
  if (!d.enabled) return 'Off';
  final skin = d.hasSkin
      ? KeyboardSkinStore.instance.skins.value[d.skin]
      : null;
  // A skin's own light and texture replace the chosen ones, so those are not named.
  final parts = [
    if (d.hasSkin) '${skin?.name ?? d.skin} skin',
    if (skin?.light == null && d.effect != KeyboardLightEffect.none)
      d.effect.label.toLowerCase(),
    if (skin?.texture == null && d.texture != KeyboardKeyTexture.none)
      d.texture.label.toLowerCase(),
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
  final _skinStore = KeyboardSkinStore.instance;

  @override
  void initState() {
    super.initState();
    // Cached skins show at once; files added to the skin folder appear when the read ends.
    _skinStore.skins.addListener(_skinsChanged);
    unawaited(_skinStore.refresh());
  }

  void _skinsChanged() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    _skinStore.skins.removeListener(_skinsChanged);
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
            ScaffoldMessenger.maybeOf(context)?.showSnackBar(
              SnackBar(content: Text('Could not save: ${plainError(e)}')),
            );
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
      // The light color is shared by static color and one-color patterns.
      _set(d.withColor(picked));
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
                  onTap: enabled ? () => _set(d.withColor(swatch.argb)) : null,
                  radius: 22,
                  child: SizedBox(
                    width: 40,
                    height: 40,
                    child: Center(
                      child: Container(
                        width: 28,
                        height: 28,
                        decoration: BoxDecoration(
                          color: swatch.argb == 0 ? accent : Color(swatch.argb),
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
    required String value,
    required double current,
    required double min,
    required double max,
    required int divisions,
    required bool enabled,
    required ValueChanged<double> onChanged,
  }) => Padding(
    padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Expanded(
              child: Text(
                label,
                style: const TextStyle(fontWeight: FontWeight.w600),
              ),
            ),
            Text(value),
          ],
        ),
        Slider(
          key: ValueKey('decor-$key'),
          value: current,
          min: min,
          max: max,
          divisions: divisions,
          label: value,
          onChanged: enabled ? onChanged : null,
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
          DropdownMenuItem(
            value: direction,
            child: Text(
              direction.label,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
          ),
      ],
      onChanged: onChanged == null
          ? null
          : (value) {
              if (value != null) onChanged(value);
            },
    ),
  );

  /// Every light effect in one list; picking one replaces the last.
  Future<void> _pickEffect() async {
    final picked = await showModalBottomSheet<KeyboardLightEffect>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (ctx) => SafeArea(
        child: ConstrainedBox(
          constraints: BoxConstraints(
            maxHeight: MediaQuery.sizeOf(ctx).height * 0.75,
          ),
          child: RadioGroup<KeyboardLightEffect>(
            groupValue: d.effect,
            onChanged: (value) => Navigator.pop(ctx, value),
            child: ListView(
              key: const ValueKey('decor-effect-list'),
              shrinkWrap: true,
              children: [
                for (final effect in KeyboardLightEffect.values)
                  RadioListTile<KeyboardLightEffect>(
                    key: ValueKey('decor-effect-${effect.name}'),
                    value: effect,
                    title: Text(effect.label),
                    subtitle: Text(effect.description),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
    if (picked != null && mounted) _set(d.withEffect(picked));
  }

  Future<void> _pickTexture() async {
    final picked = await showModalBottomSheet<KeyboardKeyTexture>(
      context: context,
      showDragHandle: true,
      builder: (ctx) => SafeArea(
        child: RadioGroup<KeyboardKeyTexture>(
          groupValue: d.texture,
          onChanged: (value) => Navigator.pop(ctx, value),
          child: ListView(
            key: const ValueKey('decor-texture-list'),
            shrinkWrap: true,
            children: [
              for (final texture in KeyboardKeyTexture.values)
                RadioListTile<KeyboardKeyTexture>(
                  key: ValueKey('decor-texture-${texture.name}'),
                  value: texture,
                  title: Text(texture.label),
                  subtitle: Text(texture.description),
                ),
            ],
          ),
        ),
      ),
    );
    if (picked != null && mounted) _set(d.copyWith(texture: picked));
  }

  /// Uses [skin] (null: none) and turns decorations on; a newly chosen skin brings its own
  /// default speed and brightness.
  void _useSkin(KeyboardSkin? skin) {
    if (skin == null) {
      _set(d.copyWith(skin: ''));
      return;
    }
    final fresh = d.skin != skin.id;
    _set(
      d.copyWith(
        skin: skin.id,
        enabled: true,
        speed: fresh && skin.speed != null
            ? skin.speed!.clamp(KeyboardDecor.minSpeed, KeyboardDecor.maxSpeed)
            : null,
        brightness: fresh && skin.brightness != null
            ? skin.brightness!.clamp(
                KeyboardDecor.minBrightness,
                KeyboardDecor.maxBrightness,
              )
            : null,
      ),
    );
  }

  /// None, every skin, problems with files in the skin folder, Import and the agent guide.
  Future<void> _pickSkin() async {
    unawaited(_skinStore.refresh());
    final action = await showModalBottomSheet<String>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (ctx) => SafeArea(
        child: ConstrainedBox(
          constraints: BoxConstraints(
            maxHeight: MediaQuery.sizeOf(ctx).height * 0.75,
          ),
          child: ValueListenableBuilder<Map<String, KeyboardSkin>>(
            valueListenable: _skinStore.skins,
            builder: (ctx, skins, _) {
              final scheme = Theme.of(ctx).colorScheme;
              final sorted = skins.values.toList()
                ..sort(
                  (a, b) =>
                      a.name.toLowerCase().compareTo(b.name.toLowerCase()),
                );
              final problems = _skinStore.problems.entries.toList();
              return Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Flexible(
                    child: RadioGroup<String>(
                      groupValue: skins.containsKey(d.skin) ? d.skin : '',
                      onChanged: (value) => Navigator.pop(ctx, 'use:$value'),
                      child: ListView(
                        key: const ValueKey('decor-skin-list'),
                        shrinkWrap: true,
                        children: [
                          const RadioListTile<String>(
                            key: ValueKey('decor-skin-none'),
                            value: '',
                            title: Text('None'),
                            subtitle: Text(
                              'The effect and texture chosen below',
                            ),
                          ),
                          for (final skin in sorted)
                            RadioListTile<String>(
                              key: ValueKey('decor-skin-${skin.id}'),
                              value: skin.id,
                              title: Text(
                                skin.name,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                              ),
                              subtitle: skin.description.isEmpty
                                  ? null
                                  : Text(skin.description),
                              secondary: _skinStore.isBundled(skin.id)
                                  ? null
                                  : IconButton(
                                      key: ValueKey(
                                        'decor-skin-delete-${skin.id}',
                                      ),
                                      tooltip: 'Delete',
                                      icon: const Icon(Icons.delete_outline),
                                      onPressed: () => _deleteSkin(ctx, skin),
                                    ),
                            ),
                          for (final problem in problems)
                            Padding(
                              key: ValueKey(
                                'decor-skin-problem-${problem.key}',
                              ),
                              padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
                              child: Text(
                                '${problem.key}: ${problem.value}',
                                style: Theme.of(ctx).textTheme.bodySmall
                                    ?.copyWith(color: scheme.error),
                              ),
                            ),
                        ],
                      ),
                    ),
                  ),
                  const Divider(height: 1),
                  ListTile(
                    key: const ValueKey('decor-skin-import'),
                    leading: const Icon(Icons.file_open_outlined),
                    title: const Text('Import…'),
                    subtitle: const Text('Paste a skin or choose its file'),
                    onTap: () => Navigator.pop(ctx, 'import'),
                  ),
                  if (skins.containsKey(d.skin))
                    ListTile(
                      key: const ValueKey('decor-skin-export'),
                      leading: const Icon(Icons.file_download_outlined),
                      title: const Text('Export selected skin…'),
                      onTap: () => Navigator.pop(ctx, 'export'),
                    ),
                  ListTile(
                    key: const ValueKey('decor-skin-guide'),
                    leading: const Icon(Icons.copy_outlined),
                    title: const Text('Copy guide for an AI agent'),
                    subtitle: const Text(
                      'The skin format, to have one written',
                    ),
                    onTap: () => Navigator.pop(ctx, 'guide'),
                  ),
                ],
              );
            },
          ),
        ),
      ),
    );
    if (action == null || !mounted) return;
    if (action.startsWith('use:')) {
      final id = action.substring(4);
      _useSkin(id.isEmpty ? null : _skinStore.skins.value[id]);
    } else if (action == 'import') {
      await _importSkin();
    } else if (action == 'export') {
      if (_skinStore.skins.value[d.skin] case final skin?) {
        try {
          final saved = await _skinStore.export(skin, widget.core);
          if (saved != null && mounted) {
            final root = '${widget.core.downloads}/';
            showCoveyNotice(
              context,
              saved.startsWith(root)
                  ? 'Saved to Covey Downloads/${saved.substring(root.length)}'
                  : 'Exported ${skin.id}.json',
            );
          }
        } catch (e) {
          if (mounted) {
            showCoveyNotice(
              context,
              'Could not export the skin. ${plainError(e)}',
            );
          }
        }
      }
    } else if (action == 'guide') {
      await _copyGuide();
    }
  }

  /// Deletes a skin file from the folder after saying which file goes.
  Future<void> _deleteSkin(BuildContext sheet, KeyboardSkin skin) async {
    final path = _skinStore.fileOf(skin.id);
    if (path == null) return;
    final ok = await showDialog<bool>(
      context: sheet,
      builder: (ctx) => AlertDialog(
        title: Text('Delete ${skin.name}?'),
        content: Text(
          'This deletes the file $path. '
          '${_skinStore.hasBundled(skin.id) ? 'The bundled ${skin.name} comes back.' : 'Import it again to get it back.'}',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('decor-skin-delete-confirm'),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('Delete'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      await _skinStore.delete(skin.id);
      if (mounted &&
          d.skin == skin.id &&
          !_skinStore.skins.value.containsKey(skin.id)) {
        _useSkin(null);
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          SnackBar(
            duration: const Duration(seconds: 4),
            content: Text('Could not delete ${skin.name}: ${plainError(e)}'),
          ),
        );
      }
    }
  }

  Future<void> _copyGuide() async {
    final messenger = ScaffoldMessenger.maybeOf(context);
    String message;
    try {
      await Clipboard.setData(ClipboardData(text: await _skinStore.guide()));
      message = 'Guide copied';
    } catch (_) {
      message = 'Could not copy the guide';
    }
    messenger?.showSnackBar(
      SnackBar(duration: const Duration(seconds: 3), content: Text(message)),
    );
  }

  Future<void> _importSkin() async {
    final skin = await showDialog<KeyboardSkin>(
      context: context,
      builder: (ctx) => _SkinImportDialog(core: widget.core),
    );
    if (skin != null && mounted) _useSkin(skin);
  }

  @override
  Widget build(BuildContext context) {
    final on = d.enabled;
    final previewDecor = d.copyWith(covey: true);
    final skin = d.hasSkin ? _skinStore.skins.value[d.skin] : null;
    final skinLight = skin?.light != null;
    final skinTexture = skin?.texture != null;
    final scheme = Theme.of(context).colorScheme;
    final effect = d.effect;
    return Scaffold(
      appBar: AppBar(title: const Text('Keyboard decoration')),
      body: ListView(
        key: const ValueKey('decor-list'),
        padding: const EdgeInsets.only(bottom: 24),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 6),
            // Its own clock starts with the preview keys' clock, so both run in step while the
            // app's text-box clock rests with no keyboard on screen.
            child: KeyboardDecorFrame(
              appearance: widget.appearance,
              decor: previewDecor,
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
                    color: scheme.surfaceContainerHighest.withValues(
                      alpha: 0.45,
                    ),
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
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 2, 16, 8),
            child: ClipRRect(
              borderRadius: BorderRadius.circular(14),
              // Keys that react to presses can be tried here; they type nothing.
              child: IgnorePointer(
                ignoring: !(on && effect.reactsToKeys),
                child: UnexpectedTextKeyboard(
                  key: const ValueKey('decor-preview'),
                  config: const TerminalKeyboardConfig(
                    rowHeight: 40,
                    showKeyPopup: false,
                    hapticFeedback: false,
                    soundFeedback: false,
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
                : 'Off. Turn on for light effects and patterns',
            on,
            (v) => _set(d.copyWith(enabled: v)),
          ),
          _header('Effect'),
          ListTile(
            key: const ValueKey('decor-skin'),
            leading: const Icon(Icons.palette_outlined),
            title: Text(
              !d.hasSkin ? 'Skin: none' : 'Skin: ${skin?.name ?? d.skin}',
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
            subtitle: Text(
              !d.hasSkin
                  ? 'Import a keyboard look from a file or text'
                  : skin == null
                  ? 'Not found in the skin folder. Choose another or import it again'
                  : skin.description.isEmpty
                  ? 'Keyboard skin'
                  : skin.description,
            ),
            trailing: const Icon(Icons.chevron_right),
            onTap: _pickSkin,
          ),
          ListTile(
            key: const ValueKey('decor-effect'),
            leading: const Icon(Icons.blur_on),
            title: Text(effect.label),
            subtitle: Text(
              skinLight
                  ? 'Set by the skin'
                  : effect.reactsToKeys && on
                  ? '${effect.description}. Tap the preview to try it'
                  : effect.description,
            ),
            trailing: const Icon(Icons.chevron_right),
            enabled: on && !skinLight,
            onTap: _pickEffect,
          ),
          if (effect.usesDirection && !skinLight)
            _direction(
              'direction',
              'Direction',
              d.direction,
              on ? (v) => _set(d.withDirection(v)) : null,
            ),
          ListTile(
            key: const ValueKey('decor-texture'),
            leading: const Icon(Icons.grid_goldenratio),
            title: Text(
              d.texture == KeyboardKeyTexture.none
                  ? 'Key texture: none'
                  : 'Key texture: ${d.texture.label}',
            ),
            subtitle: Text(
              skinTexture
                  ? 'Set by the skin'
                  : d.texture == KeyboardKeyTexture.none
                  ? 'Spider web, broken glass or spill drips on the keycaps'
                  : d.texture.description,
            ),
            trailing: const Icon(Icons.chevron_right),
            enabled: on && !skinTexture,
            onTap: _pickTexture,
          ),
          if (skinLight ? _skinUsesUserColor(skin!) : effect.usesColor) ...[
            _header('Light color'),
            _staticColorPicker(context, on),
          ],
          _header('Motion'),
          _slider(
            key: 'speed',
            label: 'Animation speed',
            value: '${d.speed.toStringAsFixed(2)}×',
            current: d.speed,
            min: KeyboardDecor.minSpeed,
            max: KeyboardDecor.maxSpeed,
            divisions: 11,
            enabled: on && (effect.animated || skinLight),
            onChanged: (v) => _set(d.copyWith(speed: v)),
          ),
          _slider(
            key: 'brightness',
            label: 'Brightness',
            value: '${(d.brightness * 100).round()}%',
            current: d.brightness,
            min: KeyboardDecor.minBrightness,
            max: KeyboardDecor.maxBrightness,
            divisions: 18,
            enabled: on,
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
            'The terminal\'s own keyboard',
            d.terminal,
            (v) => _set(d.copyWith(terminal: v)),
            enabled: on,
          ),
          _switch(
            'window',
            Icons.crop_square,
            'Terminal window',
            'The terminal window\'s border, in step with the keys',
            d.window,
            (v) => _set(d.copyWith(window: v)),
            enabled: on,
          ),
          _switch(
            'chat',
            Icons.chat_bubble_outline,
            'Text boxes & composer',
            'Follow the keyboard while it is on screen; otherwise keep '
                'the steady glow or their own border',
            d.chat,
            (v) => _set(d.copyWith(chat: v)),
            enabled: on,
          ),
          const Padding(
            padding: EdgeInsets.fromLTRB(16, 16, 16, 0),
            child: Text(
              'The effects only paint light over the keyboard, the terminal window\'s border, '
              'the agent chat composer and text boxes across the app, plus a faint '
              'texture on the keycaps when one is picked: '
              'keys, typing, terminal text and haptics are '
              'unchanged. Animated effects pause when Covey is in the background '
              'or when Android\'s Remove animations is on; Steady glow uses no animation. '
              'Same in Root, Shizuku and Standard.',
            ),
          ),
        ],
      ),
    );
  }
}

/// Whether a skin's light takes the light color picked here, so the color row still applies.
bool _skinUsesUserColor(KeyboardSkin skin) {
  final light = skin.light;
  if (light == null || light.hue != null) return false;
  final colors = light.colors;
  if (colors != null && light.mix != null) {
    return colors.any((c) => c.kind == SkinColor.user.kind);
  }
  return light.color.kind == SkinColor.user.kind;
}

/// Keyboard decoration → Skin → Import: paste a skin or load its file; problems show inline.
class _SkinImportDialog extends StatefulWidget {
  const _SkinImportDialog({required this.core});
  final CoreBridge core;

  @override
  State<_SkinImportDialog> createState() => _SkinImportDialogState();
}

class _SkinImportDialogState extends State<_SkinImportDialog> {
  final _text = TextEditingController();
  String? _error;
  bool _busy = false;

  @override
  void dispose() {
    _text.dispose();
    super.dispose();
  }

  String _plain(Object e) => switch (e) {
    FormatException(:final message) => message,
    FileSystemException(:final message, :final osError) =>
      'Could not save the skin: ${osError?.message ?? message}.',
    PlatformException(:final message) =>
      message ?? 'Could not open the chosen file.',
    _ => '$e',
  };

  Future<void> _fromFile() async {
    setState(() => _busy = true);
    try {
      final file = await widget.core.pickShareFile();
      if (file == null || !mounted) return;
      final text = await KeyboardSkinStore.instance.readPicked(file);
      if (!mounted) return;
      setState(() {
        _text.text = text;
        _error = null;
      });
    } catch (e) {
      if (mounted) setState(() => _error = _plain(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _import() async {
    if (_busy) return;
    final raw = _text.text.trim();
    if (raw.isEmpty) {
      setState(() => _error = 'Paste a skin or choose its file.');
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final skin = await KeyboardSkinStore.instance.import(raw);
      if (mounted) Navigator.pop(context, skin);
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = _plain(e);
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('Import skin'),
    content: SizedBox(
      width: 460,
      child: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Align(
              alignment: Alignment.centerLeft,
              child: OutlinedButton.icon(
                key: const ValueKey('decor-skin-import-file'),
                onPressed: _busy ? null : _fromFile,
                icon: const Icon(Icons.file_open_outlined),
                label: const Text('From file'),
              ),
            ),
            const SizedBox(height: 10),
            EnterSubmitField(
              controller: _text,
              onSubmit: _import,
              builder: (context, focusNode) => TextField(
                key: const ValueKey('decor-skin-import-text'),
                controller: _text,
                focusNode: focusNode,
                readOnly: _busy,
                minLines: 6,
                maxLines: 10,
                textInputAction: TextInputAction.newline,
                decoration: const InputDecoration(
                  labelText: 'Skin JSON',
                  hintText:
                      '{ "covey_keyboard_skin": 1, "id": "…", "name": "…" }',
                  alignLabelWithHint: true,
                  border: OutlineInputBorder(),
                ),
                onChanged: (_) {
                  if (_error != null) setState(() => _error = null);
                },
              ),
            ),
            if (_error != null) ...[
              const SizedBox(height: 8),
              Text(
                _error!,
                key: const ValueKey('decor-skin-import-error'),
                style: TextStyle(
                  color: Theme.of(context).colorScheme.error,
                  fontSize: 12,
                ),
              ),
            ],
          ],
        ),
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        key: const ValueKey('decor-skin-import-apply'),
        onPressed: _busy ? null : _import,
        child: const Text('Import'),
      ),
    ],
  );
}
