// Tests for keyboard skins: the expression compiler, the SVG path parser, skin validation and the texture painter.
import 'dart:io';
import 'dart:math' as math;
import 'dart:ui' as ui;

import 'package:covey/features/keyboard_skin.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

double ev(String src, [void Function(SkinKeyContext c)? setup]) {
  final c = SkinKeyContext();
  setup?.call(c);
  return compileSkinExpression(src)(c);
}

String compileError(String src, {String where = 'light.level'}) {
  try {
    compileSkinExpression(src, where: where);
  } on FormatException catch (e) {
    return e.message;
  }
  fail('expected an error for $src');
}

String pathError(String d) {
  try {
    parseSkinPath(d, where: 'p');
  } on FormatException catch (e) {
    return e.message;
  }
  fail('expected an error for $d');
}

String skinError(String text) {
  try {
    KeyboardSkin.parse(text);
  } on FormatException catch (e) {
    return e.message;
  }
  fail('expected an error');
}

String guideExample() {
  final guide = File('assets/keyboard_skins/GUIDE.md').readAsStringSync();
  final m = RegExp(r'```json\n([\s\S]*?)```').firstMatch(guide)!;
  return m.group(1)!;
}

String skinWith(String extra) =>
    '{"covey_keyboard_skin": 1, "id": "t", "name": "T"$extra}';

/// The path's real extent, from points sampled along it (getBounds includes control points).
Rect tight(ui.Path p) {
  var l = double.infinity, t = double.infinity;
  var r = -double.infinity, b = -double.infinity;
  for (final m in p.computeMetrics()) {
    for (var k = 0; k <= 400; k++) {
      final o = m.getTangentForOffset(m.length * k / 400)!.position;
      l = math.min(l, o.dx);
      t = math.min(t, o.dy);
      r = math.max(r, o.dx);
      b = math.max(b, o.dy);
    }
  }
  return Rect.fromLTRB(l, t, r, b);
}

double pathLength(ui.Path p) =>
    p.computeMetrics().fold(0.0, (sum, m) => sum + m.length);

void main() {
  group('expressions', () {
    test('arithmetic and precedence', () {
      expect(ev('1 + 2 * 3'), 7);
      expect(ev('(1 + 2) * 3'), 9);
      expect(ev('10 - 4 - 3'), 3);
      expect(ev('8 / 4 / 2'), 1);
      expect(ev('2 ^ 3 ^ 2'), 512);
      expect(ev('-2 ^ 2'), -4);
      expect(ev('2 ^ -1'), 0.5);
      expect(ev('-7 % 3'), 2);
      expect(ev('mod(-0.25, 1)'), 0.75);
      expect(ev('1e-3 * 1000'), 1);
      expect(ev('.5 + 1.'), 1.5);
      expect(ev('!0 + !3'), 1);
      expect(ev('--1'), 1);
    });

    test('comparisons, logic and ternary', () {
      expect(ev('1 < 2'), 1);
      expect(ev('2 <= 1'), 0);
      expect(ev('3 == 3 && 2 != 2'), 0);
      expect(ev('0 || 5'), 1);
      expect(ev('1 + 1 == 2'), 1);
      expect(ev('x > 0.5 ? 10 : 20', (c) => c.x = 0.7), 10);
      expect(ev('x > 0.5 ? 10 : 20', (c) => c.x = 0.2), 20);
      expect(ev('0 ? 1 : 0 ? 2 : 3'), 3);
      expect(ev('1 ? 0 ? 5 : 6 : 7'), 6);
    });

    test('short-circuit skips the other side', () {
      // ripple with no presses is 0; a division by zero would give NaN → 0 at the end anyway,
      // so use a ternary on the left to check the right side is not needed.
      expect(ev('0 && (1/0)'), 0);
      expect(ev('1 || (0/0)'), 1);
    });

    test('variables', () {
      final c = SkinKeyContext()
        ..t = 2
        ..x = 0.25
        ..y = 0.75
        ..w = 0.1
        ..h = 0.2
        ..i = 3
        ..n = 40
        ..r = 0.6
        ..key = 1
        ..press = 0.5;
      double v(String s) => compileSkinExpression(s)(c);
      expect(v('t + x + y'), 3);
      expect(v('w + h'), closeTo(0.3, 1e-12));
      expect(v('out'), 0.5);
      expect(v('i * n'), 120);
      expect(v('r'), 0.6);
      expect(v('key'), 1);
      expect(v('press'), 0.5);
      expect(v('pi'), math.pi);
      expect(v('tau'), 2 * math.pi);
      expect(v('e'), math.e);
    });

    test('periodic helpers', () {
      expect(ev('wave(0)'), 1);
      expect(ev('wave(0.5)'), closeTo(0, 1e-12));
      expect(ev('wave(0.25)'), closeTo(0.5, 1e-12));
      expect(ev('wave(3)'), closeTo(1, 1e-12));
      expect(ev('tri(0)'), 0);
      expect(ev('tri(0.5)'), 1);
      expect(ev('tri(0.25)'), 0.5);
      expect(ev('tri(-0.75)'), 0.5);
      expect(ev('saw(2.25)'), 0.25);
      expect(ev('saw(-0.25)'), 0.75);
      expect(ev('pulse(0.05, 0.1)'), 1);
      expect(ev('pulse(0.15, 0.1)'), 0);
      expect(ev('pulse(3.05, 0.1)'), 1);
    });

    test('math functions', () {
      expect(ev('abs(-2) + sign(-3) + floor(1.7) + ceil(1.2) + round(2.5)'), 7);
      expect(ev('fract(-1.25)'), 0.75);
      expect(ev('sqrt(16) + exp(0) + log(1)'), 5);
      expect(ev('pow(2, 10)'), 1024);
      expect(ev('atan2(1, 1)'), closeTo(math.pi / 4, 1e-12));
      expect(ev('min(3, 1, 2)'), 1);
      expect(ev('max(3, 1, 2, 7)'), 7);
      expect(ev('min(4, 5)'), 4);
      expect(ev('clamp(5, 0, 1)'), 1);
      expect(ev('clamp(-5, 0, 1)'), 0);
      expect(ev('mix(2, 4, 0.25)'), 2.5);
      expect(ev('step(0.5, 0.4)'), 0);
      expect(ev('step(0.5, 0.5)'), 1);
      expect(ev('smoothstep(0, 1, 0.5)'), 0.5);
      expect(ev('smoothstep(0, 1, 2)'), 1);
      expect(ev('sin(pi/2) + cos(0) + tan(0)'), closeTo(2, 1e-12));
      expect(ev('asin(1) + acos(1) + atan(0)'), closeTo(math.pi / 2, 1e-12));
    });

    test('hash and noise are repeatable and 0–1', () {
      for (var k = -20; k < 20; k++) {
        final v = k * 0.37;
        final h = ev('hash($v)');
        expect(h, inInclusiveRange(0, 1));
        expect(ev('hash($v)'), h);
        final n = ev('noise($v)');
        expect(n, inInclusiveRange(0, 1));
      }
      expect(ev('noise(3)'), closeTo(ev('hash(3)'), 1e-12));
      expect(ev('noise(3.999999)'), closeTo(ev('hash(4)'), 1e-4));
    });

    test('dist uses the keyboard proportions', () {
      expect(ev('dist(0, 0, 1, 0)'), 1);
      expect(ev('dist(0, 0, 0, 1)'), 0.5);
      expect(ev('dist(0.5, 0.5, 0.5, 0.5)'), 0);
    });

    test('ripple spreads from presses and fades', () {
      final c = SkinKeyContext()
        ..t = 0.5
        ..x = 0.9
        ..y = 0.5
        ..presses = [(center: const Offset(0.5, 0.5), at: 0.0)];
      final f = compileSkinExpression('ripple(0.8, 0.1, 1.5)');
      // Ring radius 0.4 reaches the key; fade 1 - 0.5/1.5.
      expect(f(c), closeTo(2 / 3, 1e-9));
      c.x = 0.85; // half a width inside the ring
      expect(f(c), closeTo(0.5 * 2 / 3, 1e-9));
      c.x = 0.5; // far inside the ring
      expect(f(c), 0);
      c
        ..x = 0.9
        ..t = 2; // older than life
      expect(f(c), 0);
      c.t = -1; // press in the future
      expect(f(c), 0);
      c
        ..t = 0.5
        ..presses = [
          (center: const Offset(0.5, 0.5), at: 0.0),
          (center: const Offset(0.9, 0.5), at: 0.5),
        ];
      expect(f(c), 1); // the fresh press under the key wins
      c.presses = const [];
      expect(f(c), 0);
    });

    test('non-finite results become 0', () {
      expect(ev('1/0'), 0);
      expect(ev('0/0'), 0);
      expect(ev('log(0)'), 0);
      expect(ev('sqrt(-1)'), 0);
      expect(ev('x/0', (c) => c.x = 1), 0);
    });

    test('errors name the problem and position', () {
      expect(
        compileError('0.2 + spead * x'),
        'light.level: unknown name "spead" at 7',
      );
      expect(
        compileError('1 +'),
        'light.level: the formula ends too early at 4',
      );
      expect(compileError('(1 + 2'), 'light.level: missing ")" at 7');
      expect(compileError('1 + # 2'), 'light.level: unexpected "#" at 5');
      expect(compileError('1 2'), 'light.level: unexpected "2" at 3');
      expect(
        compileError('foo(1)'),
        'light.level: unknown function "foo" at 1',
      );
      expect(
        compileError('1 + wave(1, 2)'),
        'light.level: wave takes 1 value, not 2 at 5',
      );
      expect(
        compileError('clamp(x, 0)'),
        'light.level: clamp takes 3 values, not 2 at 1',
      );
      expect(
        compileError('min(x)'),
        'light.level: min takes at least 2 values, not 1 at 1',
      );
      expect(
        compileError('sin + 1'),
        'light.level: sin needs "(" after it at 1',
      );
      expect(compileError('t(1)'), 'light.level: "t" is not a function at 1');
      expect(compileError('x ? 1'), 'light.level: missing ":" at 6');
      expect(compileError('a + 1'), 'light.level: unknown name "a" at 1');
      expect(compileError('x = 1'), 'light.level: unexpected "=" at 3');
      expect(compileError('  '), 'light.level: the formula is empty');
    });

    test('limits', () {
      expect(
        compileError('x${' ' * 2000}'),
        'light.level: the formula is longer than 2000 characters',
      );
      // 201 x's and 200 pluses: 401 operations.
      final big = List.filled(201, 'x').join('+');
      expect(big.length, lessThan(2000));
      expect(
        compileError(big),
        startsWith('light.level: the formula has more than 400 operations at '),
      );
      final ok = List.filled(200, 'x').join('+'); // 399 operations
      expect(ev(ok, (c) => c.x = 1), 200);
    });

    test('constant parts fold to one value', () {
      expect(ev('2 * pi * 0.5'), math.pi);
      expect(ev('wave(0) + max(1, 2)'), 3);
    });
  });

  group('paths', () {
    test('absolute lines and implicit lineto after M', () {
      final p = parseSkinPath('M0 0 L10 0 L10 10');
      expect(pathLength(p), closeTo(20, 1e-6));
      final q = parseSkinPath('M0,0 10,0 10,10');
      expect(pathLength(q), closeTo(20, 1e-6));
      expect(q.getBounds(), const Rect.fromLTRB(0, 0, 10, 10));
    });

    test('relative commands, H, V and Z', () {
      final p = parseSkinPath('m1 1 l2 0 v3 h-2 z');
      expect(p.getBounds(), const Rect.fromLTRB(1, 1, 3, 4));
      expect(pathLength(p), closeTo(10, 1e-6));
      // Implicit repeats after m are relative lines.
      final q = parseSkinPath('m1 1 2 0 0 3');
      expect(q.getBounds(), const Rect.fromLTRB(1, 1, 3, 4));
      // After z the current point is the subpath start.
      final r = parseSkinPath('M5 5 L6 5 Z l1 0');
      expect(r.getBounds(), const Rect.fromLTRB(5, 5, 6, 5));
    });

    test('compact numbers', () {
      final p = parseSkinPath('M.5.5L1-.5l1e-1-1E1');
      final b = p.getBounds();
      expect(b.left, 0.5);
      expect(b.top, closeTo(-10.5, 1e-6));
      expect(b.right, closeTo(1.1, 1e-6));
      expect(b.bottom, 0.5);
    });

    test('curves', () {
      final c = tight(parseSkinPath('M0 0 C0 10 10 10 10 0 S20 -10 20 0'));
      expect(c.right, closeTo(20, 1e-3));
      expect(c.bottom, closeTo(7.5, 0.01));
      expect(c.top, closeTo(-7.5, 0.01)); // S mirrors the last control point
      final q = tight(parseSkinPath('M0 0 q5 10 10 0 t10 0'));
      expect(q.right, closeTo(20, 1e-3));
      expect(q.bottom, closeTo(5, 0.01));
      expect(q.top, closeTo(-5, 0.01)); // T mirrors the last control point
    });

    test('arcs', () {
      // Sweep 1 runs clockwise on screen: from left to right over the top.
      final a = parseSkinPath('M0 0 A500 500 0 0 1 1000 0');
      expect(pathLength(a), closeTo(500 * math.pi, 5));
      expect(tight(a).top, closeTo(-500, 1));
      expect(tight(a).bottom, closeTo(0, 1));
      final b = tight(parseSkinPath('m0 0 a500 500 0 0 0 1000 0'));
      expect(b.bottom, closeTo(500, 1));
      expect(b.top, closeTo(0, 1));
      // Large arc with compact flags: most of a circle of radius 1000 through both points.
      final c = tight(parseSkinPath('M0 0a1000 1000 0 1110 0'));
      expect(c.height, greaterThan(1500));
      // A zero radius draws a line.
      final d = parseSkinPath('M0 0 A0 5 0 0 1 10 0');
      expect(pathLength(d), closeTo(10, 1e-6));
      // Ellipse rotated 90°: rx along y.
      final e = tight(parseSkinPath('M0 0 A200 100 90 0 1 0 400'));
      expect(e.right, closeTo(100, 1));
      // The guide example's arc dips below its ends.
      final g = tight(parseSkinPath('M 38 78 A 6 6 0 0 0 50 78'));
      expect(g.bottom, closeTo(84, 0.1));
    });

    test('malformed input', () {
      expect(pathError(''), 'p: the path is empty');
      expect(pathError('L 1 1'), 'p: a path must start with M at 1');
      expect(pathError('M 1'), 'p: missing a number at 4');
      expect(pathError('M 1 1 X 2'), 'p: unexpected "X" at 7');
      expect(pathError('M 1 1 L a'), 'p: expected a number but found "a" at 9');
      expect(
        pathError('M0 0 A 1 1 0 2 1 3 3'),
        'p: expected an arc flag (0 or 1) but found "2" at 14',
      );
      expect(pathError('M0 0 Z 1 1'), 'p: unexpected "1" at 8');
      expect(pathError('M 1 1 L .'), 'p: expected a number but found "." at 9');
    });
  });

  group('colors', () {
    test('parse and resolve', () {
      const accent = Color(0xFF112233), user = Color(0xFF445566);
      Color r(Object v, {bool allowLight = false}) => SkinColor.parse(
        v,
        where: 'c',
        allowLight: allowLight,
      ).resolve(accent: accent, user: user, light: const Color(0xFF00FF00));
      expect(r('#0b0f14'), const Color(0xFF0B0F14));
      expect(r('#800b0f14'), const Color(0x800B0F14));
      expect(r('theme'), accent);
      expect(r('user'), user);
      expect(r('white'), const Color(0xFFFFFFFF));
      expect(r('light', allowLight: true), const Color(0xFF00FF00));
      expect(
        () => SkinColor.parse('light', where: 'colors.key'),
        throwsA(
          isA<FormatException>().having(
            (e) => e.message,
            'message',
            'colors.key: "light" is not a color (use "#RRGGBB", "#AARRGGBB", "theme" or "user")',
          ),
        ),
      );
      expect(
        () => SkinColor.parse(12, where: 'x'),
        throwsA(isA<FormatException>()),
      );
    });
  });

  group('skin files', () {
    test('the guide example parses', () {
      final text = guideExample();
      final skin = KeyboardSkin.parse(text);
      expect(skin.id, 'spill-wings');
      expect(skin.name, 'Spill wings');
      expect(skin.description, startsWith('Clear dripping keycaps'));
      expect(skin.source, text);
      expect(skin.colors.keys, ['key', 'border', 'label']);
      expect(skin.colors['key']!.value, const Color(0xFF0B0F14));
      expect(skin.borderWidth, 1.2);
      expect(skin.keyRadius, 6);
      expect(skin.speed, isNull);
      expect(skin.brightness, isNull);
      final light = skin.light!;
      expect(light.color, SkinColor.user);
      expect(light.border, isTrue);
      expect(light.gradient, 'bottom');
      expect(light.fill!.strength, 0.3);
      expect(light.fill!.from, 'bottom');
      expect(light.fill!.reach, 0.65);
      final texture = skin.texture!;
      expect(texture.scope, 'key');
      expect(texture.layers, hasLength(1));
      final layer = texture.layers.single;
      expect(layer.paths, hasLength(1));
      expect(layer.vary, isTrue);
      expect(layer.stroke, SkinColor.white);
      expect(layer.width, 1.0);
      expect(layer.alpha, 0.35);
      expect(layer.lit, 0.65);
      expect(layer.fade, 'down');
      expect(layer.glow, 3);
      expect(layer.fill, isNull);

      final c = SkinKeyContext()
        ..x = 0.5
        ..y = 0.2;
      final l = light.evaluate(
        c,
        accent: const Color(0xFF0000FF),
        user: const Color(0xFFFF0000),
      );
      expect(l.color, const Color(0xFFFF0000));
      expect(l.level, inInclusiveRange(0.2, 1));
    });

    test('light colors, mix and hue', () {
      final skin = KeyboardSkin.parse(
        skinWith(
          ', "light": {"level": 1, "colors": ["#ff0000", "#0000ff"], "mix": "x", "border": false}',
        ),
      );
      final light = skin.light!;
      expect(light.border, isFalse);
      final c = SkinKeyContext()..x = 0;
      const a = Color(0xFF000000);
      expect(
        light.evaluate(c, accent: a, user: a).color,
        const Color(0xFFFF0000),
      );
      c.x = 1;
      expect(
        light.evaluate(c, accent: a, user: a).color,
        const Color(0xFF0000FF),
      );
      expect(light.evaluate(c, accent: a, user: a).level, 1);

      final hue = KeyboardSkin.parse(
        skinWith(', "light": {"level": "2", "hue": "0", "saturation": 1}'),
      ).light!;
      final h = hue.evaluate(c, accent: a, user: a);
      expect(h.color, const Color(0xFFFF0000));
      expect(h.level, 1); // clamped
    });

    test('invalid skins give one plain message', () {
      expect(skinError('{'), startsWith('This is not valid JSON: '));
      expect(
        skinError('[]'),
        'This is not a keyboard skin: the file must be a JSON object { … }',
      );
      expect(
        skinError('{"covey_keyboard_skin": 2, "id": "a", "name": "A"}'),
        'covey_keyboard_skin must be 1',
      );
      expect(
        skinError('{"id": "a", "name": "A"}'),
        'covey_keyboard_skin must be 1',
      );
      expect(
        skinError('{"covey_keyboard_skin": 1, "id": "Bad Id", "name": "A"}'),
        'id must be 1 to 40 lowercase letters, digits or "-"',
      );
      expect(
        skinError('{"covey_keyboard_skin": 1, "id": "a"}'),
        'name is required',
      );
      expect(
        skinError(
          '{"covey_keyboard_skin": 1, "id": "a", "name": "${'n' * 41}"}',
        ),
        'name must be at most 40 characters',
      );
      expect(
        skinError(skinWith(', "border_width": 5')),
        'border_width must be a number from 0 to 4',
      );
      expect(
        skinError(skinWith(', "speed": 0.1')),
        'speed must be a number from 0.25 to 3',
      );
      expect(
        skinError(skinWith(', "colors": {"key": "red"}')),
        'colors.key: "red" is not a color (use "#RRGGBB", "#AARRGGBB", "theme" or "user")',
      );
      expect(
        skinError(skinWith(', "light": {"color": "user"}')),
        'light.level is required',
      );
      expect(
        skinError(skinWith(', "light": {"level": "0.2 + spead"}')),
        'light.level: unknown name "spead" at 7',
      );
      expect(
        skinError(skinWith(', "light": {"level": 1, "mix": "x"}')),
        'light.mix needs light.colors',
      );
      expect(
        skinError(skinWith(', "light": {"level": 1, "colors": ["#000000"]}')),
        'light.colors must list 2 to 8 colors',
      );
      expect(
        skinError(
          skinWith(', "light": {"level": 1, "border": {"gradient": "left"}}'),
        ),
        'light.border.gradient must be "none", "bottom" or "top"',
      );
      expect(
        skinError(skinWith(', "light": {"level": 1, "fill": {"reach": 0}}')),
        'light.fill.reach must be a number from 0.1 to 1',
      );
      expect(
        skinError(skinWith(', "texture": {"layers": []}')),
        'texture.layers must list 1 to 8 layers',
      );
      expect(
        skinError(
          skinWith(
            ', "texture": {"layers": [{"paths": ["M0 0 L1 1", "L 1 1"]}]}',
          ),
        ),
        'texture.layers[0].paths[1]: a path must start with M at 1',
      );
      expect(
        skinError(
          skinWith(
            ', "texture": {"layers": [{"paths": ["M0 0"], "width": 9}]}',
          ),
        ),
        'texture.layers[0].width must be a number from 0.3 to 4',
      );
      expect(
        skinError(
          skinWith(
            ', "texture": {"scope": "screen", "layers": [{"paths": ["M0 0"]}]}',
          ),
        ),
        'texture.scope must be "key" or "board"',
      );
    });

    test('path command limit across the skin', () {
      final path = 'M0 0${' L1 1' * 999}'; // 1000 commands
      String layer(int k) => '{"paths": ["$path", "$path"]}';
      final ok = skinWith(
        ', "texture": {"layers": [${layer(0)}, ${layer(1)}]}',
      );
      expect(KeyboardSkin.parse(ok).texture!.layers, hasLength(2));
      final over = skinWith(
        ', "texture": {"layers": [${layer(0)}, ${layer(1)}, {"paths": ["M0 0"]}]}',
      );
      expect(skinError(over), 'texture has more than 4000 path commands');
    });

    test('files over 256 KB are refused', () {
      final text = skinWith(', "pad": "${'x' * KeyboardSkin.maxBytes}"');
      expect(
        skinError(text),
        'This file is larger than 256 KB, the limit for a skin',
      );
    });

    test('unknown keys are ignored', () {
      final skin = KeyboardSkin.parse(
        skinWith(', "future": {"a": 1}, "colors": {"glitter": "#fff"}'),
      );
      expect(skin.colors, isEmpty);
    });
  });

  group('texture paint', () {
    for (final scope in ['key', 'board']) {
      test('$scope scope paints without errors', () {
        final skin = KeyboardSkin.parse(
          skinWith('''
, "texture": {"scope": "$scope", "layers": [
  {"paths": ["M0 0.3 L1 0.3", "M0.2 0 Q0.5 0.5 0.8 1", "M0.1 0.1 h0.2 v0.2 h-0.2 z"],
   "vary": true, "stroke": "light", "lit": 0.6, "fade": "down", "glow": 2,
   "fill": "#40ffffff"},
  {"paths": ["M0 0 L1 1"], "fade": "up"},
  {"paths": ["M0 1 L1 0"], "stroke": "#ff00ff", "alpha": 1}
]}'''),
        );
        final texture = skin.texture!;
        for (var frame = 0; frame < 3; frame++) {
          final recorder = ui.PictureRecorder();
          final canvas = Canvas(recorder);
          for (var k = 0; k < 10; k++) {
            texture.paint(
              canvas,
              const Size(36, 48),
              center: Offset(0.05 + k * 0.1, 0.5),
              span: const Size(0.1, 0.25),
              radius: 6,
              random: k / 10,
              light: (color: const Color(0xFF00FFAA), level: frame / 2),
              brightness: 0.8,
              accent: const Color(0xFF2196F3),
              user: const Color(0xFFFF5722),
            );
          }
          recorder.endRecording().dispose();
        }
      });
    }
  });

  test('evaluating the guide light for 50 keys × 600 frames is fast', () {
    final light = KeyboardSkin.parse(guideExample()).light!;
    final c = SkinKeyContext()..n = 50;
    const accent = Color(0xFF2196F3), user = Color(0xFFFF5722);
    final sw = Stopwatch()..start();
    var sum = 0.0;
    for (var frame = 0; frame < 600; frame++) {
      c.t = frame / 60;
      for (var k = 0; k < 50; k++) {
        c
          ..i = k.toDouble()
          ..x = (k % 10 + 0.5) / 10
          ..y = (k ~/ 10 + 0.5) / 5;
        sum += light.evaluate(c, accent: accent, user: user).level;
      }
    }
    sw.stop();
    expect(sum, greaterThan(0));
    expect(sw.elapsedMilliseconds, lessThan(1000));
  });
}
