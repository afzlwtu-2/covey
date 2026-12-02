import 'dart:io';
import 'dart:math' as math;

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';

/// Colours of the Covey mark for one icon variant. The launcher icons in
/// res/drawable/covey_*.xml use the same values.
class CoveyPalette {
  const CoveyPalette({
    required this.sun,
    required this.ink,
    required this.lead,
    required this.middle,
    required this.small,
  });
  final Color sun, ink, lead, middle, small;

  static const matte = CoveyPalette(
    sun: Color(0xFFF2C14E),
    ink: Color(0xFF10140A),
    lead: Color(0xFF26331B),
    middle: Color(0xFFF7F3DD),
    small: Color(0xFFA9C95B),
  );
  static const light = CoveyPalette(
    sun: Color(0xFFF2C14E),
    ink: Color(0xFF1B1E14),
    lead: Color(0xFF26331B),
    middle: Color(0xFF5E6E25),
    small: Color(0xFFA9C95B),
  );
  static const dark = CoveyPalette(
    sun: Color(0xFFF2C14E),
    ink: Color(0xFF000000),
    lead: Color(0xFF101410),
    middle: Color(0xFFF7F3DD),
    small: Color(0xFFA9C95B),
  );
  static const green = CoveyPalette(
    sun: Color(0xFF39D98A),
    ink: Color(0xFF000000),
    lead: Color(0xFF06140D),
    middle: Color(0xFFE8FFF1),
    small: Color(0xFF39D98A),
  );
  static const red = CoveyPalette(
    sun: Color(0xFFFF5A5F),
    ink: Color(0xFF000000),
    lead: Color(0xFF1A0707),
    middle: Color(0xFFFFECEC),
    small: Color(0xFFFF8A8A),
  );

  /// The icon variant for an app theme.
  static String variantFor(String appearance) => switch (appearance) {
    'light' => 'light',
    'dark' || 'amoled' || 'circuit' => 'dark',
    'amoled-green' => 'green',
    'amoled-red' => 'red',
    _ => 'matte',
  };

  static CoveyPalette of(String appearance) => switch (variantFor(appearance)) {
    'light' => light,
    'dark' => dark,
    'green' => green,
    'red' => red,
    _ => matte,
  };
}

/// The Covey mark (a small flock rising across a sun), drawn natively so it
/// is sharp at any size and follows the theme.
class CoveyMark extends StatelessWidget {
  const CoveyMark({super.key, required this.appearance, this.size = 28});
  final String appearance;
  final double size;

  @override
  Widget build(BuildContext context) => Semantics(
    label: 'Covey',
    image: true,
    child: SizedBox.square(
      dimension: size,
      child: CustomPaint(
        painter: _CoveyPainter(
          // Matte at night uses the dark mark.
          CoveyPalette.of(
            appearance == 'matte' &&
                    Theme.of(context).brightness == Brightness.dark
                ? 'dark'
                : appearance,
          ),
        ),
      ),
    ),
  );
}

class _CoveyPainter extends CustomPainter {
  _CoveyPainter(this.palette);
  final CoveyPalette palette;

  // Bird in unit coordinates, wingspan 2, body point at the origin.
  static final Path _bird = Path()
    ..moveTo(-1, -0.22)
    ..cubicTo(-0.66, -0.80, -0.24, -0.78, 0, -0.18)
    ..cubicTo(0.24, -0.78, 0.66, -0.80, 1, -0.22)
    ..cubicTo(0.58, -0.40, 0.24, -0.20, 0, 0.42)
    ..cubicTo(-0.24, -0.20, -0.58, -0.40, -1, -0.22)
    ..close();

  @override
  void paint(Canvas canvas, Size size) {
    // The mark occupies x 20..87 and y 20..83 of the 108-unit icon grid.
    const left = 20.0, top = 18.0, span = 68.0;
    canvas.scale(size.width / span, size.height / span);
    canvas.translate(-left, -top);
    final ink = Paint()
      ..color = palette.ink
      ..style = PaintingStyle.stroke
      ..strokeWidth = 2.4;
    canvas.drawCircle(const Offset(60, 48), 24, Paint()..color = palette.sun);
    canvas.drawCircle(const Offset(60, 48), 24, ink);
    final birds = [
      (63.0, 45.0, 17.0, palette.lead),
      (45.0, 62.0, 12.0, palette.middle),
      (32.0, 74.0, 8.5, palette.small),
    ];
    for (final (x, y, s, _) in birds) {
      _drawBird(canvas, x + 2.2, y + 2.2, s, Paint()..color = palette.ink);
    }
    for (final (x, y, s, color) in birds) {
      _drawBird(canvas, x, y, s, Paint()..color = color);
      _drawBird(
        canvas,
        x,
        y,
        s,
        Paint()
          ..color = palette.ink
          ..style = PaintingStyle.stroke
          ..strokeJoin = StrokeJoin.round
          ..strokeWidth = 0.13,
      );
    }
  }

  void _drawBird(Canvas canvas, double x, double y, double s, Paint paint) {
    canvas.save();
    canvas.translate(x, y);
    canvas.rotate(-12 * math.pi / 180);
    canvas.scale(s);
    canvas.drawPath(_bird, paint);
    canvas.restore();
  }

  @override
  bool shouldRepaint(_CoveyPainter old) => old.palette != palette;
}

/// Switches the Android launcher icon to the theme's variant when the owner
/// turned on "App icon follows the theme".
class LauncherIcon {
  static Future<void> apply(String appearance) async {
    if (!Platform.isAndroid) return;
    try {
      await LocalCore.channel.invokeMethod('applyLauncherIcon', {
        'variant': CoveyPalette.variantFor(appearance),
      });
    } on PlatformException {
      // The icon is cosmetic; a launcher that refuses keeps the default.
    } on MissingPluginException {
      // Tests and desktop have no launcher icons.
    }
  }
}
