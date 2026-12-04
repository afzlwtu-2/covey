import 'dart:async';
import 'dart:convert';
import 'dart:math' as math;
import 'dart:ui' as ui;

import 'package:flutter/scheduler.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';

/// Light effects for Covey's keyboards (Settings → Keyboard → Keyboard decoration).
///
/// Everything here is paint only: the effects never change key sizes, touch targets or what a
/// key types. They animate only while a keyboard is on screen and Covey is in front, and stand
/// still when the system asks for reduced motion.
class KeyboardDecor {
  const KeyboardDecor({
    this.enabled = false,
    this.rgbEdge = true,
    this.keyBacklight = false,
    this.breathing = false,
    this.shine = true,
    this.color = 'theme',
    this.speed = 1.0,
    this.brightness = 0.7,
    this.glowWidth = 2.5,
    this.covey = true,
    this.terminal = true,
  });

  /// Master switch. Off by default; the effect switches keep their choices while it is off.
  final bool enabled;

  /// A rainbow light that runs around the keyboard's edge.
  final bool rgbEdge;

  /// A rainbow wave across the key outlines (Covey keyboard only).
  final bool keyBacklight;

  /// The keyboard slowly brightens and dims in [color].
  final bool breathing;

  /// A sheen that sweeps from the top left to the bottom right.
  final bool shine;

  /// Colour of breathing and shine: 'theme' (the theme's accent), 'rgb' (cycles through the
  /// rainbow) or 'white'.
  final String color;

  /// 0.25–3×.
  final double speed;

  /// 0.1–1.
  final double brightness;

  /// Edge glow and key outline thickness, 1–6 px.
  final double glowWidth;

  /// Apply to the keyboard in text boxes.
  final bool covey;

  /// Apply to the terminal's keyboard.
  final bool terminal;

  static const colors = ['theme', 'rgb', 'white'];
  static const minSpeed = 0.25, maxSpeed = 3.0;
  static const minBrightness = 0.1, maxBrightness = 1.0;
  static const minGlow = 1.0, maxGlow = 6.0;

  bool get anyEffect => rgbEdge || keyBacklight || breathing || shine;
  bool get active => enabled && anyEffect;

  /// Whether the effects show on one keyboard.
  bool on({required bool terminalKeyboard}) =>
      active && (terminalKeyboard ? terminal : covey);

  KeyboardDecor copyWith({
    bool? enabled,
    bool? rgbEdge,
    bool? keyBacklight,
    bool? breathing,
    bool? shine,
    String? color,
    double? speed,
    double? brightness,
    double? glowWidth,
    bool? covey,
    bool? terminal,
  }) => KeyboardDecor(
    enabled: enabled ?? this.enabled,
    rgbEdge: rgbEdge ?? this.rgbEdge,
    keyBacklight: keyBacklight ?? this.keyBacklight,
    breathing: breathing ?? this.breathing,
    shine: shine ?? this.shine,
    color: color ?? this.color,
    speed: speed ?? this.speed,
    brightness: brightness ?? this.brightness,
    glowWidth: glowWidth ?? this.glowWidth,
    covey: covey ?? this.covey,
    terminal: terminal ?? this.terminal,
  );

  Map<String, dynamic> toJson() => {
    'enabled': enabled,
    'rgb_edge': rgbEdge,
    'key_backlight': keyBacklight,
    'breathing': breathing,
    'shine': shine,
    'color': color,
    'speed': speed,
    'brightness': brightness,
    'glow_width': glowWidth,
    'covey': covey,
    'terminal': terminal,
  };

  factory KeyboardDecor.fromJson(Map<String, dynamic> map) {
    const base = KeyboardDecor();
    double num_(String key, double fallback, double lo, double hi) {
      final v = (map[key] as num?)?.toDouble() ?? fallback;
      return v.isFinite ? v.clamp(lo, hi) : fallback;
    }

    bool flag(String key, bool fallback) =>
        map[key] is bool ? map[key] as bool : fallback;
    final color = map['color'];
    return KeyboardDecor(
      enabled: flag('enabled', base.enabled),
      rgbEdge: flag('rgb_edge', base.rgbEdge),
      keyBacklight: flag('key_backlight', base.keyBacklight),
      breathing: flag('breathing', base.breathing),
      shine: flag('shine', base.shine),
      color: colors.contains(color) ? color as String : base.color,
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

class _DecorData extends InheritedWidget {
  const _DecorData({
    required this.decor,
    required this.clock,
    required super.child,
  });
  final KeyboardDecor? decor;
  final _DecorClock clock;

  @override
  bool updateShouldNotify(_DecorData old) =>
      old.decor != decor || old.clock != clock;
}

/// Wraps a keyboard and paints the edge glow, breathing and shine over it. With [decor] null it
/// follows [KeyboardDecorService]; pass one for a preview.
class KeyboardDecorFrame extends StatefulWidget {
  const KeyboardDecorFrame({
    super.key,
    required this.child,
    this.terminalKeyboard = false,
    this.decor,
    this.radius = 0,
  });
  final Widget child;
  final bool terminalKeyboard;
  final KeyboardDecor? decor;
  final double radius;

  @override
  State<KeyboardDecorFrame> createState() => _KeyboardDecorFrameState();
}

class _KeyboardDecorFrameState extends State<KeyboardDecorFrame>
    with SingleTickerProviderStateMixin {
  final _clock = _DecorClock();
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
    _clock.dispose();
    super.dispose();
  }

  KeyboardDecor get _decor => widget.decor ?? _service.decor.value;

  bool get _on => _decor.on(terminalKeyboard: widget.terminalKeyboard);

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
    final decor = _decor;
    if (!_on) {
      return _DecorData(decor: null, clock: _clock, child: widget.child);
    }
    final accent = Theme.of(context).colorScheme.primary;
    return _DecorData(
      decor: decor,
      clock: _clock,
      child: RepaintBoundary(
        child: CustomPaint(
          key: ValueKey(
            widget.terminalKeyboard
                ? 'terminal-keyboard-decoration'
                : 'covey-keyboard-decoration',
          ),
          foregroundPainter: _FramePainter(
            clock: _clock,
            decor: decor,
            accent: accent,
            radius: widget.radius,
          ),
          child: widget.child,
        ),
      ),
    );
  }
}

class _FramePainter extends CustomPainter {
  _FramePainter({
    required this.clock,
    required this.decor,
    required this.accent,
    required this.radius,
  }) : super(repaint: clock);

  final _DecorClock clock;
  final KeyboardDecor decor;
  final Color accent;
  final double radius;

  static const _breathePeriod = 4.0;
  static const _shinePeriod = 3.6;
  static const _edgePeriod = 6.0;

  Color _tint(double t) => switch (decor.color) {
    'rgb' => _rainbow(t / 8),
    'white' => Colors.white,
    _ => accent,
  };

  @override
  void paint(Canvas canvas, Size size) {
    if (size.isEmpty) return;
    final t = clock.seconds;
    final rect = Offset.zero & size;
    final b = decor.brightness;

    if (decor.breathing) {
      // 0 → 1 → 0 every period, eased.
      final level = 0.5 - 0.5 * math.cos(2 * math.pi * t / _breathePeriod);
      final c = _tint(t);
      final shader = RadialGradient(
        center: const Alignment(0, 1.1),
        radius: 1.35,
        colors: [
          c.withValues(alpha: (0.10 + 0.40 * level) * b),
          c.withValues(alpha: (0.03 + 0.16 * level) * b),
          Colors.transparent,
        ],
        stops: const [0, 0.55, 1],
      ).createShader(rect);
      canvas.drawRect(rect, Paint()..shader = shader);
    }

    if (decor.shine) {
      // The sweep takes the first 45% of each period, then rests.
      final phase = (t / _shinePeriod) % 1.0;
      if (phase < 0.45) {
        final p = -0.25 + (phase / 0.45) * 1.5;
        final c = Color.lerp(Colors.white, _tint(t), 0.35)!;
        final shader = LinearGradient(
          begin: Alignment.topLeft,
          end: Alignment.bottomRight,
          colors: [
            Colors.transparent,
            c.withValues(alpha: 0.5 * b),
            Colors.transparent,
          ],
          stops: [
            (p - 0.16).clamp(0.0, 1.0),
            p.clamp(0.0, 1.0),
            (p + 0.16).clamp(0.0, 1.0),
          ],
        ).createShader(rect);
        canvas.drawRect(
          rect,
          Paint()
            ..shader = shader
            ..blendMode = BlendMode.plus,
        );
      }
    }

    if (decor.rgbEdge) {
      final w = decor.glowWidth;
      final edge = RRect.fromRectAndRadius(
        rect.deflate(w / 2),
        Radius.circular(radius),
      );
      final turn = (t / _edgePeriod) % 1.0;
      final sweep = SweepGradient(
        colors: [for (var i = 0; i <= 6; i++) _rainbow(i / 6)],
        transform: GradientRotation(2 * math.pi * turn),
      ).createShader(rect);
      canvas.drawRRect(
        edge,
        Paint()
          ..style = PaintingStyle.stroke
          ..strokeWidth = w * 2.6
          ..shader = sweep
          ..color = Colors.white.withValues(alpha: 0.55 * b)
          ..maskFilter = ui.MaskFilter.blur(ui.BlurStyle.normal, w * 1.6),
      );
      canvas.drawRRect(
        edge,
        Paint()
          ..style = PaintingStyle.stroke
          ..strokeWidth = w
          ..shader = sweep
          ..color = Colors.white.withValues(alpha: 0.4 + 0.6 * b),
      );
    }
  }

  @override
  bool shouldRepaint(_FramePainter old) =>
      old.decor != decor ||
      old.accent != accent ||
      old.radius != radius ||
      old.clock != clock;
}

/// One key's RGB outline when "RGB key backlight" is on; otherwise just [child].
class KeyBacklight extends StatelessWidget {
  const KeyBacklight({
    super.key,
    required this.index,
    required this.radius,
    required this.child,
  });

  /// The key's position in reading order; neighbours get neighbouring hues.
  final int index;
  final double radius;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    final data = context.dependOnInheritedWidgetOfExactType<_DecorData>();
    final decor = data?.decor;
    if (data == null || decor == null || !decor.keyBacklight) return child;
    return CustomPaint(
      foregroundPainter: _KeyPainter(
        clock: data.clock,
        decor: decor,
        index: index,
        radius: radius,
      ),
      child: child,
    );
  }
}

class _KeyPainter extends CustomPainter {
  _KeyPainter({
    required this.clock,
    required this.decor,
    required this.index,
    required this.radius,
  }) : super(repaint: clock);
  final _DecorClock clock;
  final KeyboardDecor decor;
  final int index;
  final double radius;

  static const _period = 5.0;

  @override
  void paint(Canvas canvas, Size size) {
    if (size.isEmpty) return;
    final c = _rainbow(clock.seconds / _period - index / 14);
    final w = (decor.glowWidth * 0.5).clamp(0.8, 3.0);
    final r = RRect.fromRectAndRadius(
      (Offset.zero & size).deflate(w / 2),
      Radius.circular(radius),
    );
    canvas.drawRRect(
      r,
      Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = w * 2.2
        ..color = c.withValues(alpha: 0.35 * decor.brightness)
        ..maskFilter = ui.MaskFilter.blur(ui.BlurStyle.normal, w * 1.4),
    );
    canvas.drawRRect(
      r,
      Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = w
        ..color = c.withValues(alpha: 0.35 + 0.65 * decor.brightness),
    );
  }

  @override
  bool shouldRepaint(_KeyPainter old) =>
      old.decor != decor ||
      old.index != index ||
      old.radius != radius ||
      old.clock != clock;
}

/// Short summary for the Settings row.
String keyboardDecorSummary(KeyboardDecor d) {
  if (!d.enabled) return 'Off';
  final parts = [
    if (d.rgbEdge) 'RGB edge',
    if (d.keyBacklight) 'key backlight',
    if (d.breathing) 'breathing',
    if (d.shine) 'shine',
  ];
  if (parts.isEmpty) return 'On, no effect chosen';
  final s = parts.join(', ');
  return s[0].toUpperCase() + s.substring(1);
}

/// Settings → Keyboard → Keyboard decoration row.
class KeyboardDecorationTile extends StatelessWidget {
  const KeyboardDecorationTile({super.key, required this.core});
  final CoreBridge core;

  @override
  Widget build(BuildContext context) => ValueListenableBuilder<KeyboardDecor>(
    valueListenable: KeyboardDecorService.instance.decor,
    builder: (context, d, _) => ListTile(
      key: const ValueKey('settings-keyboard-decoration'),
      leading: const Icon(Icons.auto_awesome_outlined),
      title: const Text('Keyboard decoration'),
      subtitle: Text(keyboardDecorSummary(d)),
      trailing: const Icon(Icons.chevron_right),
      onTap: () => Navigator.of(context).push(
        MaterialPageRoute<void>(
          builder: (_) => KeyboardDecorationScreen(core: core),
        ),
      ),
    ),
  );
}

class KeyboardDecorationScreen extends StatefulWidget {
  const KeyboardDecorationScreen({super.key, required this.core});
  final CoreBridge core;

  @override
  State<KeyboardDecorationScreen> createState() =>
      _KeyboardDecorationScreenState();
}

class _KeyboardDecorationScreenState extends State<KeyboardDecorationScreen> {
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
            child: _Preview(decor: d.copyWith(covey: true)),
          ),
          _switch(
            'enabled',
            Icons.auto_awesome,
            'Decorations',
            on
                ? 'Light effects on the keyboard. They run only while a keyboard is open'
                : 'Off: keyboards look plain',
            on,
            (v) => _set(d.copyWith(enabled: v)),
          ),
          _header('Effects'),
          _switch(
            'rgb-edge',
            Icons.blur_on,
            'RGB edge glow',
            'A rainbow light runs around the keyboard',
            d.rgbEdge,
            (v) => _set(d.copyWith(rgbEdge: v)),
            enabled: on,
          ),
          _switch(
            'key-backlight',
            Icons.keyboard_outlined,
            'RGB key backlight',
            'A rainbow wave across the key outlines (text-box keyboard)',
            d.keyBacklight,
            (v) => _set(d.copyWith(keyBacklight: v)),
            enabled: on,
          ),
          _switch(
            'breathing',
            Icons.air,
            'Breathing',
            'The keyboard slowly brightens and dims',
            d.breathing,
            (v) => _set(d.copyWith(breathing: v)),
            enabled: on,
          ),
          _switch(
            'shine',
            Icons.flare,
            'Shine',
            'A sheen sweeps from the top left to the bottom right',
            d.shine,
            (v) => _set(d.copyWith(shine: v)),
            enabled: on,
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                const Text(
                  'Breathing and shine colour',
                  style: TextStyle(fontWeight: FontWeight.w600),
                ),
                const SizedBox(height: 8),
                SegmentedButton<String>(
                  key: const ValueKey('decor-color'),
                  segments: const [
                    ButtonSegment(
                      value: 'theme',
                      label: Text('Theme'),
                      icon: Icon(Icons.palette_outlined),
                    ),
                    ButtonSegment(
                      value: 'rgb',
                      label: Text('Rainbow'),
                      icon: Icon(Icons.gradient),
                    ),
                    ButtonSegment(
                      value: 'white',
                      label: Text('White'),
                      icon: Icon(Icons.light_mode_outlined),
                    ),
                  ],
                  selected: {d.color},
                  onSelectionChanged: on
                      ? (s) => _set(d.copyWith(color: s.first))
                      : null,
                ),
              ],
            ),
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
          _slider(
            key: 'glow-width',
            label: 'Glow thickness: ${d.glowWidth.toStringAsFixed(1)} px',
            value: d.glowWidth,
            min: KeyboardDecor.minGlow,
            max: KeyboardDecor.maxGlow,
            divisions: 10,
            onChanged: (v) => _set(d.copyWith(glowWidth: v)),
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
            'Edge glow, breathing and shine on the terminal\'s keyboard',
            d.terminal,
            (v) => _set(d.copyWith(terminal: v)),
            enabled: on,
          ),
          const Padding(
            padding: EdgeInsets.fromLTRB(16, 16, 16, 0),
            child: Text(
              'The effects only paint light over the keyboard: keys, typing and haptics are '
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

/// A few rows of keys in the keyboard's own colours, decorated as configured.
class _Preview extends StatelessWidget {
  const _Preview({required this.decor});
  final KeyboardDecor decor;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    var index = 0;
    Widget key(String label, {int flex = 10, bool dim = false}) => Expanded(
      flex: flex,
      child: Padding(
        padding: const EdgeInsets.all(2.5),
        child: KeyBacklight(
          index: index++,
          radius: 10,
          child: Material(
            color: dim ? cs.surfaceContainerHighest : cs.surface,
            borderRadius: BorderRadius.circular(10),
            child: SizedBox(
              height: 38,
              child: Center(
                child: Text(label, style: TextStyle(color: cs.onSurface)),
              ),
            ),
          ),
        ),
      ),
    );
    return ClipRRect(
      borderRadius: BorderRadius.circular(14),
      child: KeyboardDecorFrame(
        key: const ValueKey('decor-preview'),
        decor: decor.copyWith(enabled: decor.enabled, covey: true),
        radius: 14,
        child: Material(
          color: cs.surfaceContainerHigh,
          child: Padding(
            padding: const EdgeInsets.all(6),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                Row(children: [for (final c in 'qwertyuiop'.split('')) key(c)]),
                Row(
                  children: [
                    const Spacer(flex: 5),
                    for (final c in 'asdfghjkl'.split('')) key(c),
                    const Spacer(flex: 5),
                  ],
                ),
                Row(
                  children: [
                    key('⇧', flex: 15, dim: true),
                    for (final c in 'zxcvbnm'.split('')) key(c),
                    key('⌫', flex: 15, dim: true),
                  ],
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
