// Light effects for Covey's keyboards (RGB borders, breathing, shine), the terminal window border above the terminal keyboard and the agent chat box above the text-box keyboard, on one shared clock.
import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;

import 'package:flutter/scheduler.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'appearance.dart';
import 'local_terminal.dart'
    show
        TerminalKeyboardConfig,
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

  /// Animated effects switch. Off by default; the selected plain border color stays visible.
  final bool enabled;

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

  /// Also light the terminal window's border above a decorated keyboard, in step with the keys.
  final bool window;

  /// Also light the agent chat's text box and Send button above a decorated text-box keyboard.
  final bool chat;

  static const minSpeed = 0.25, maxSpeed = 3.0;
  static const minBrightness = 0.1, maxBrightness = 1.0;
  static const minGlow = 1.0, maxGlow = 6.0;

  bool get anyEffect => rgbBorders || breathing || shine;
  bool get active => enabled && anyEffect;

  /// Whether the effects show on one keyboard.
  bool on({required bool terminalKeyboard}) =>
      active && (terminalKeyboard ? terminal : covey);

  KeyboardDecor copyWith({
    bool? enabled,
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
    return KeyboardDecor(
      enabled: flag('enabled', base.enabled),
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

/// The clock of the Covey text-box keyboard on screen, shared with borders outside it (the
/// agent chat box) so their light runs in step with the keys. Never disposed.
final _textClock = _DecorClock();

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

class _DecorData extends InheritedWidget {
  const _DecorData({
    required this.decor,
    required this.clock,
    required this.accent,
    this.restingBorder,
    required super.child,
  });
  final KeyboardDecor? decor;
  final _DecorClock clock;
  final Color accent;
  final Color? restingBorder;

  @override
  bool updateShouldNotify(_DecorData old) =>
      old.decor != decor ||
      old.clock != clock ||
      old.accent != accent ||
      old.restingBorder != restingBorder;
}

/// Supplies a shared animation clock to a keyboard’s key borders. With [decor]
/// null it follows [KeyboardDecorService].
class KeyboardDecorFrame extends StatefulWidget {
  const KeyboardDecorFrame({
    super.key,
    required this.child,
    this.terminalKeyboard = false,
    this.appearance = 'system',
    this.decor,
    this.enabled = true,
  });
  final Widget child;
  final bool terminalKeyboard;

  /// False while the keyboard under this frame is hidden: nothing is lit and the clock stops.
  final bool enabled;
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
    return decor != null && (decor.breathing || decor.rgbBorders);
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

  void _changed() {
    if (!mounted) return;
    setState(_sync);
  }

  void _sync() {
    _speed = _decor.speed;
    final still = MediaQuery.maybeDisableAnimationsOf(context) ?? false;
    final run = _on && !still;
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
    final scheme = Theme.of(context).colorScheme;
    // AMOLED uses the glow accent even when its buttons are white.
    final accent = isAmoledTheme(widget.appearance)
        ? scheme.tertiary
        : scheme.primary;
    if (_shares) {
      final light = _on && _decor.chat ? _TextLight(_decor, accent) : null;
      if (light != _textLight.value) _share(light);
    }
    return _DecorData(
      decor: _on ? _decor : null,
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
    final decor = data?.decor;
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
          !(lit && (decor.breathing || decor.rgbBorders)),
        ),
      ),
    );
  }
}

/// Lights a border outside the keyboard (the agent chat's text box and Send button) with the
/// Covey text-box keyboard's effects while that keyboard is on screen, on the keys' clock.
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
  });

  final double radius;
  final Widget Function(BuildContext context, bool plainBorder) builder;

  /// False keeps the border plain (for example while another text box has the keyboard).
  final bool active;
  final Color? borderColor;
  final double borderWidth;

  /// Where the border sits in the keyboard's 0–1 coordinates (above it: y < 0), so a wave or
  /// shine runs on from it into the keys.
  final Offset center;

  @override
  Widget build(BuildContext context) => ValueListenableBuilder<_TextLight?>(
    valueListenable: _textLight,
    builder: (context, light, _) {
      final decor = active ? light?.decor : null;
      return CustomPaint(
        foregroundPainter: decor == null
            ? null
            : _KeyBorderPainter(
                clock: _textClock,
                decor: decor,
                accent: light!.accent,
                borderColor: borderColor,
                borderWidth: borderWidth,
                index: 0,
                center: center,
                radius: radius,
              ),
        child: RepaintBoundary(
          child: builder(
            context,
            !(decor != null && (decor.breathing || decor.rgbBorders)),
          ),
        ),
      );
    },
  );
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
    if (size.isEmpty) return;
    final t = clock.seconds;
    final rect = Offset.zero & size;
    final width = math.min(borderWidth, size.shortestSide / 2);
    final border = RRect.fromRectAndRadius(
      rect.deflate(width / 2),
      Radius.circular(math.max(0.0, radius - width / 2)),
    );
    final paint = Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = width;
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
      final base = decor.breathingColor == 0
          ? borderColor ?? accent
          : Color(decor.breathingColor);
      final peak = decor.breathingColor == 0
          ? Color.lerp(base.withValues(alpha: 1), accent, 0.65)!
          : base;
      paint.color = Color.lerp(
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
        final center = -0.2 + phase / 0.45 * 1.4;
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
              (center - 0.2).clamp(0.0, 1.0),
              center.clamp(0.0, 1.0),
              (center + 0.2).clamp(0.0, 1.0),
            ],
          ).createShader(rect);
        canvas.drawRRect(border, paint);
      }
    }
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
    return Scaffold(
      appBar: AppBar(title: const Text('Keyboard decoration')),
      body: ListView(
        padding: const EdgeInsets.only(bottom: 24),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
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
                  previewDecor: d.copyWith(covey: true),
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
                ? 'Light effects on the keyboard. They run only while a keyboard is open'
                : 'Steady key borders use the breathing color',
            on,
            (v) => _set(d.copyWith(enabled: v)),
          ),
          _header('Effects'),
          _switch(
            'rgb-borders',
            Icons.keyboard_outlined,
            'RGB key borders',
            'A rainbow wave across the key borders',
            d.rgbBorders,
            (v) => _set(d.copyWith(rgbBorders: v)),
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
            (v) => _set(d.copyWith(breathing: v)),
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
            'RGB wave, breathing and shine on the terminal\'s keyboard',
            d.terminal,
            (v) => _set(d.copyWith(terminal: v)),
            enabled: on,
          ),
          _switch(
            'window',
            Icons.crop_square,
            'Terminal window',
            'The same light around the terminal above its keyboard, in step with the keys',
            d.window,
            (v) => _set(d.copyWith(window: v)),
            enabled: on && d.terminal,
          ),
          _switch(
            'chat',
            Icons.chat_bubble_outline,
            'Agent chat box',
            'The same light around an agent chat\'s text box and Send button above the keyboard',
            d.chat,
            (v) => _set(d.copyWith(chat: v)),
            enabled: on && d.covey,
          ),
          const Padding(
            padding: EdgeInsets.fromLTRB(16, 16, 16, 0),
            child: Text(
              'The effects only paint light over the keyboard, the terminal window\'s border and '
              'the agent chat box: '
              'keys, typing, terminal text and haptics are '
              'unchanged. They stop when the keyboard closes or Covey is in the background, '
              'and stand still when Android\'s Remove animations is on. Same in Root, Shizuku '
              'and Standard.',
            ),
          ),
        ],
      ),
    );
  }
}
