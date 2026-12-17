// Covey keyboard skins (format 1, assets/keyboard_skins/GUIDE.md): JSON parsing and validation, the per-key expression compiler, the SVG path parser and the keycap texture painter.
import 'dart:convert';
import 'dart:math' as math;
import 'dart:typed_data';

import 'package:material_ui/material_ui.dart';

/// Per-key inputs for skin expressions; one instance is reused for every key and frame.
class SkinKeyContext {
  double t = 0, x = 0, y = 0, w = 0, h = 0, i = 0, n = 0, r = 0, key = 1;
  double press = 1000;

  /// Recent key presses: center in keyboard 0–1 coordinates, `at` in clock seconds (same clock as t).
  List<({Offset center, double at})> presses = const [];
}

/// A compiled skin expression: the value for one key now (always finite).
typedef SkinExpr = double Function(SkinKeyContext c);

// ---------------------------------------------------------------------------
// Expressions
// ---------------------------------------------------------------------------

/// Longest expression source, in characters.
const int skinExpressionMaxChars = 2000;

/// Most operations (numbers, names, operators and calls) in one expression.
const int skinExpressionMaxNodes = 400;

/// Compiles once; throws FormatException('`<where>: <problem> at <pos>`') on errors.
///
/// Positions count characters from 1. The result is a tree of closures; a
/// non-finite result evaluates to 0.
SkinExpr compileSkinExpression(String source, {String where = 'expression'}) {
  if (source.length > skinExpressionMaxChars) {
    throw FormatException(
      '$where: the formula is longer than $skinExpressionMaxChars characters',
    );
  }
  if (source.trim().isEmpty) {
    throw FormatException('$where: the formula is empty');
  }
  final root = _ExprParser(source, where).parse();
  final k = root.k;
  if (k != null) {
    final v = k.isFinite ? k : 0.0;
    return (_) => v;
  }
  final f = root.f;
  return (c) {
    final v = f(c);
    return v.isFinite ? v : 0.0;
  };
}

enum _T { number, name, op, end }

class _Token {
  const _Token(this.type, this.text, this.pos, [this.value = 0]);
  final _T type;
  final String text;
  final int pos; // 0-based
  final double value;
}

/// A compiled node: its closure and, when it does not depend on the key, its value.
class _Node {
  const _Node(this.f, [this.k]);
  final SkinExpr f;
  final double? k;
}

final SkinKeyContext _foldContext = SkinKeyContext();

const _twoCharOps = {'<=', '>=', '==', '!=', '&&', '||'};
const _oneCharOps = '+-*/%^(),?:<>!';

bool _isDigit(int c) => c >= 0x30 && c <= 0x39;
bool _isNameStart(int c) =>
    (c >= 0x61 && c <= 0x7a) || (c >= 0x41 && c <= 0x5a) || c == 0x5f;
bool _isNamePart(int c) => _isNameStart(c) || _isDigit(c);

List<_Token> _tokenize(String s, String where) {
  final out = <_Token>[];
  var i = 0;
  while (i < s.length) {
    final c = s.codeUnitAt(i);
    if (c == 0x20 || c == 0x09 || c == 0x0a || c == 0x0d) {
      i++;
      continue;
    }
    if (_isDigit(c) || c == 0x2e) {
      final start = i;
      var digits = 0;
      while (i < s.length && _isDigit(s.codeUnitAt(i))) {
        i++;
        digits++;
      }
      if (i < s.length && s.codeUnitAt(i) == 0x2e) {
        i++;
        while (i < s.length && _isDigit(s.codeUnitAt(i))) {
          i++;
          digits++;
        }
      }
      if (digits == 0) {
        throw FormatException('$where: unexpected "." at ${start + 1}');
      }
      if (i < s.length && (s[i] == 'e' || s[i] == 'E')) {
        var j = i + 1;
        if (j < s.length && (s[j] == '+' || s[j] == '-')) j++;
        if (j < s.length && _isDigit(s.codeUnitAt(j))) {
          i = j;
          while (i < s.length && _isDigit(s.codeUnitAt(i))) {
            i++;
          }
        }
      }
      final text = s.substring(start, i);
      out.add(_Token(_T.number, text, start, double.parse(text)));
      continue;
    }
    if (_isNameStart(c)) {
      final start = i;
      while (i < s.length && _isNamePart(s.codeUnitAt(i))) {
        i++;
      }
      out.add(_Token(_T.name, s.substring(start, i), start));
      continue;
    }
    if (i + 1 < s.length && _twoCharOps.contains(s.substring(i, i + 2))) {
      out.add(_Token(_T.op, s.substring(i, i + 2), i));
      i += 2;
      continue;
    }
    if (_oneCharOps.contains(s[i])) {
      out.add(_Token(_T.op, s[i], i));
      i++;
      continue;
    }
    final wide = c >= 0xD800 && c <= 0xDBFF && i + 1 < s.length;
    final ch = s.substring(i, wide ? i + 2 : i + 1);
    throw FormatException('$where: unexpected "$ch" at ${i + 1}');
  }
  out.add(_Token(_T.end, '', s.length));
  return out;
}

typedef _Fn1 = double Function(double);
typedef _Fn2 = double Function(double, double);
typedef _Fn3 = double Function(double, double, double);
typedef _Fn4 = double Function(double, double, double, double);

double _fract(double v) => v - v.floorToDouble();
double _clamp(double v, double lo, double hi) =>
    v < lo ? lo : (v > hi ? hi : v);
double _hash(double v) => _fract(math.sin(v * 12.9898 + 78.233) * 43758.5453);
double _noise(double v) {
  final i = v.floorToDouble();
  final f = v - i;
  final a = _hash(i), b = _hash(i + 1);
  final u = f * f * (3 - 2 * f);
  return a + (b - a) * u;
}

double _smoothstep(double e0, double e1, double v) {
  if (e0 == e1) return v < e0 ? 0 : 1;
  final t = _clamp((v - e0) / (e1 - e0), 0, 1);
  return t * t * (3 - 2 * t);
}

/// Distance in the keyboard with its real proportions (aspect 2:1).
double _dist(double x1, double y1, double x2, double y2) {
  final dx = (x1 - x2) * 2, dy = y1 - y2;
  return math.sqrt(dx * dx + dy * dy) / 2;
}

double _ripple(SkinKeyContext c, double speed, double width, double life) {
  if (!(life > 0) || !(width > 0)) return 0;
  var best = 0.0;
  for (final p in c.presses) {
    final age = c.t - p.at;
    if (age < 0 || age > life) continue;
    final d = _dist(c.x, c.y, p.center.dx, p.center.dy);
    final v = (1 - (d - age * speed).abs() / width) * (1 - age / life);
    if (v > best) best = v;
  }
  return best;
}

final Map<String, _Fn1> _fn1 = {
  'sin': math.sin,
  'cos': math.cos,
  'tan': math.tan,
  'asin': math.asin,
  'acos': math.acos,
  'atan': math.atan,
  'abs': (v) => v.abs(),
  'sign': (v) => v.sign,
  'floor': (v) => v.floorToDouble(),
  'ceil': (v) => v.ceilToDouble(),
  'round': (v) => v.roundToDouble(),
  'fract': _fract,
  'sqrt': math.sqrt,
  'exp': math.exp,
  'log': math.log,
  'wave': (v) => 0.5 + 0.5 * math.cos(2 * math.pi * v),
  'tri': (v) => 1 - (2 * _fract(v) - 1).abs(),
  'saw': _fract,
  'hash': _hash,
  'noise': _noise,
};

final Map<String, _Fn2> _fn2 = {
  'atan2': math.atan2,
  'pow': (a, b) => math.pow(a, b).toDouble(),
  'step': (edge, v) => v < edge ? 0 : 1,
  'mod': (a, b) => a % b,
  'pulse': (v, duty) => _fract(v) < duty ? 1 : 0,
};

final Map<String, _Fn3> _fn3 = {
  'clamp': _clamp,
  'mix': (a, b, f) => a + (b - a) * f,
  'smoothstep': _smoothstep,
};

final Map<String, _Fn4> _fn4 = {'dist': _dist};

const _variables = {
  't',
  'x',
  'y',
  'w',
  'h',
  'out',
  'i',
  'n',
  'r',
  'key',
  'press',
  'pi',
  'tau',
  'e',
};

class _ExprParser {
  _ExprParser(this.source, this.where) : tokens = _tokenize(source, where);
  final String source;
  final String where;
  final List<_Token> tokens;
  int p = 0;
  int nodes = 0;

  _Token get tok => tokens[p];

  Never fail(String problem, [int? pos]) =>
      throw FormatException('$where: $problem at ${(pos ?? tok.pos) + 1}');

  _Node parse() {
    final n = ternary();
    if (tok.type != _T.end) unexpected();
    return n;
  }

  Never unexpected() {
    if (tok.type == _T.end) fail('the formula ends too early');
    fail('unexpected "${tok.text}"');
  }

  bool isOp(String op) => tok.type == _T.op && tok.text == op;

  void expect(String op) {
    if (!isOp(op)) {
      if (tok.type == _T.end) fail('missing "$op"');
      fail('expected "$op" but found "${tok.text}"');
    }
    p++;
  }

  /// Counts a node and folds it to a constant when every input is constant.
  _Node make(SkinExpr f, List<_Node> inputs, int pos, {bool pure = true}) {
    if (++nodes > skinExpressionMaxNodes) {
      fail('the formula has more than $skinExpressionMaxNodes operations', pos);
    }
    if (pure && inputs.every((n) => n.k != null)) {
      return _Node(f, f(_foldContext));
    }
    return _Node(f);
  }

  _Node constant(double v, int pos) {
    if (++nodes > skinExpressionMaxNodes) {
      fail('the formula has more than $skinExpressionMaxNodes operations', pos);
    }
    return _Node((_) => v, v);
  }

  _Node ternary() {
    final cond = or();
    if (!isOp('?')) return cond;
    final pos = tok.pos;
    p++;
    final a = ternary();
    expect(':');
    final b = ternary();
    final cf = cond.f, af = a.f, bf = b.f;
    return make((c) => cf(c) != 0 ? af(c) : bf(c), [cond, a, b], pos);
  }

  _Node or() {
    var left = and();
    while (isOp('||')) {
      final pos = tok.pos;
      p++;
      final right = and();
      final lf = left.f, rf = right.f;
      left = make((c) => lf(c) != 0 || rf(c) != 0 ? 1 : 0, [left, right], pos);
    }
    return left;
  }

  _Node and() {
    var left = equality();
    while (isOp('&&')) {
      final pos = tok.pos;
      p++;
      final right = equality();
      final lf = left.f, rf = right.f;
      left = make((c) => lf(c) != 0 && rf(c) != 0 ? 1 : 0, [left, right], pos);
    }
    return left;
  }

  _Node equality() {
    var left = comparison();
    while (isOp('==') || isOp('!=')) {
      final op = tok.text, pos = tok.pos;
      p++;
      final right = comparison();
      final lf = left.f, rf = right.f;
      final SkinExpr f = op == '=='
          ? (c) => lf(c) == rf(c) ? 1 : 0
          : (c) => lf(c) != rf(c) ? 1 : 0;
      left = make(f, [left, right], pos);
    }
    return left;
  }

  _Node comparison() {
    var left = additive();
    while (isOp('<') || isOp('<=') || isOp('>') || isOp('>=')) {
      final op = tok.text, pos = tok.pos;
      p++;
      final right = additive();
      final lf = left.f, rf = right.f;
      final SkinExpr f = switch (op) {
        '<' => (c) => lf(c) < rf(c) ? 1 : 0,
        '<=' => (c) => lf(c) <= rf(c) ? 1 : 0,
        '>' => (c) => lf(c) > rf(c) ? 1 : 0,
        _ => (c) => lf(c) >= rf(c) ? 1 : 0,
      };
      left = make(f, [left, right], pos);
    }
    return left;
  }

  _Node additive() {
    var left = multiplicative();
    while (isOp('+') || isOp('-')) {
      final op = tok.text, pos = tok.pos;
      p++;
      final right = multiplicative();
      final lf = left.f, rf = right.f;
      final SkinExpr f = op == '+'
          ? (c) => lf(c) + rf(c)
          : (c) => lf(c) - rf(c);
      left = make(f, [left, right], pos);
    }
    return left;
  }

  _Node multiplicative() {
    var left = unary();
    while (isOp('*') || isOp('/') || isOp('%')) {
      final op = tok.text, pos = tok.pos;
      p++;
      final right = unary();
      final lf = left.f, rf = right.f;
      final SkinExpr f = switch (op) {
        '*' => (c) => lf(c) * rf(c),
        '/' => (c) => lf(c) / rf(c),
        _ => (c) => lf(c) % rf(c),
      };
      left = make(f, [left, right], pos);
    }
    return left;
  }

  /// Unary minus, plus and not bind looser than `^`: `-2^2` is -4.
  _Node unary() {
    if (isOp('-') || isOp('!') || isOp('+')) {
      final op = tok.text, pos = tok.pos;
      p++;
      final a = unary();
      if (op == '+') return a;
      final af = a.f;
      final SkinExpr f = op == '-' ? (c) => -af(c) : (c) => af(c) == 0 ? 1 : 0;
      return make(f, [a], pos);
    }
    return power();
  }

  /// `a ^ b`, right-associative; the exponent may carry its own sign.
  _Node power() {
    final base = primary();
    if (!isOp('^')) return base;
    final pos = tok.pos;
    p++;
    final exp = unary();
    final bf = base.f, ef = exp.f;
    return make((c) => math.pow(bf(c), ef(c)).toDouble(), [base, exp], pos);
  }

  _Node primary() {
    final t = tok;
    switch (t.type) {
      case _T.number:
        p++;
        return constant(t.value, t.pos);
      case _T.name:
        p++;
        if (isOp('(')) return call(t);
        return variable(t);
      case _T.op:
        if (t.text == '(') {
          p++;
          final n = ternary();
          expect(')');
          return n;
        }
        unexpected();
      case _T.end:
        unexpected();
    }
  }

  _Node variable(_Token t) {
    switch (t.text) {
      case 'pi':
        return constant(math.pi, t.pos);
      case 'tau':
        return constant(2 * math.pi, t.pos);
      case 'e':
        return constant(math.e, t.pos);
    }
    final SkinExpr? f = switch (t.text) {
      't' => (c) => c.t,
      'x' => (c) => c.x,
      'y' => (c) => c.y,
      'w' => (c) => c.w,
      'h' => (c) => c.h,
      'out' => (c) => (c.x - 0.5).abs() * 2,
      'i' => (c) => c.i,
      'n' => (c) => c.n,
      'r' => (c) => c.r,
      'key' => (c) => c.key,
      'press' => (c) => c.press,
      _ => null,
    };
    if (f == null) {
      if (_isFunction(t.text)) fail('${t.text} needs "(" after it', t.pos);
      fail('unknown name "${t.text}"', t.pos);
    }
    return make(f, const [], t.pos, pure: false);
  }

  static bool _isFunction(String name) =>
      _fn1.containsKey(name) ||
      _fn2.containsKey(name) ||
      _fn3.containsKey(name) ||
      _fn4.containsKey(name) ||
      name == 'min' ||
      name == 'max' ||
      name == 'ripple';

  _Node call(_Token name) {
    final fname = name.text;
    if (!_isFunction(fname)) {
      if (_variables.contains(fname)) {
        fail('"$fname" is not a function', name.pos);
      }
      fail('unknown function "$fname"', name.pos);
    }
    expect('(');
    final args = <_Node>[];
    if (!isOp(')')) {
      args.add(ternary());
      while (isOp(',')) {
        p++;
        args.add(ternary());
      }
    }
    expect(')');
    final n = args.length;
    void arity(int want) {
      if (n != want) {
        fail(
          '$fname takes $want ${want == 1 ? 'value' : 'values'}, not $n',
          name.pos,
        );
      }
    }

    final f1 = _fn1[fname];
    if (f1 != null) {
      arity(1);
      final a = args[0].f;
      return make((c) => f1(a(c)), args, name.pos);
    }
    final f2 = _fn2[fname];
    if (f2 != null) {
      arity(2);
      final a = args[0].f, b = args[1].f;
      return make((c) => f2(a(c), b(c)), args, name.pos);
    }
    final f3 = _fn3[fname];
    if (f3 != null) {
      arity(3);
      final a = args[0].f, b = args[1].f, d = args[2].f;
      return make((c) => f3(a(c), b(c), d(c)), args, name.pos);
    }
    final f4 = _fn4[fname];
    if (f4 != null) {
      arity(4);
      final a = args[0].f, b = args[1].f, d = args[2].f, e = args[3].f;
      return make((c) => f4(a(c), b(c), d(c), e(c)), args, name.pos);
    }
    if (fname == 'ripple') {
      arity(3);
      final a = args[0].f, b = args[1].f, d = args[2].f;
      return make(
        (c) => _ripple(c, a(c), b(c), d(c)),
        args,
        name.pos,
        pure: false,
      );
    }
    // min / max
    if (n < 2) fail('$fname takes at least 2 values, not $n', name.pos);
    final isMin = fname == 'min';
    final fs = [for (final a in args) a.f];
    SkinExpr f;
    if (n == 2) {
      final a = fs[0], b = fs[1];
      f = isMin ? (c) => math.min(a(c), b(c)) : (c) => math.max(a(c), b(c));
    } else {
      f = (c) {
        var v = fs[0](c);
        for (var k = 1; k < fs.length; k++) {
          final o = fs[k](c);
          v = isMin ? math.min(v, o) : math.max(v, o);
        }
        return v;
      };
    }
    return make(f, args, name.pos);
  }
}

// ---------------------------------------------------------------------------
// SVG paths
// ---------------------------------------------------------------------------

/// SVG path data (M L H V C S Q T A Z, absolute and relative, implicit repeats, numbers like "1e-3", "-.5", ".5.5") → Path in the same units. Throws FormatException.
Path parseSkinPath(String d, {String where = 'path'}) =>
    _parseSkinPath(d, where).path;

/// Parses [d] and counts its drawing commands (implicit repeats included).
({Path path, int commands}) _parseSkinPath(String d, String where) {
  final r = _PathReader(d, where);
  final path = Path();
  var commands = 0;
  var cx = 0.0, cy = 0.0; // current point
  var sx = 0.0, sy = 0.0; // subpath start
  var lcx = 0.0, lcy = 0.0; // last cubic control point
  var lqx = 0.0, lqy = 0.0; // last quadratic control point
  String? prev; // previous command, upper case
  String? cmd; // command for implicit repeats
  var started = false;
  while (true) {
    r.skipSeparators();
    if (r.atEnd) break;
    final ch = d[r.i];
    final pos = r.i;
    if ('MmLlHhVvCcSsQqTtAaZz'.contains(ch)) {
      r.i++;
      cmd = ch;
    } else if (cmd != null && cmd != 'Z' && cmd != 'z' && r.atNumber) {
      // Implicit repeat; extra pairs after a move are lines.
      if (cmd == 'M') cmd = 'L';
      if (cmd == 'm') cmd = 'l';
    } else {
      r.fail('unexpected "$ch"', pos);
    }
    final c = cmd;
    final upper = c.toUpperCase();
    final rel = c != upper;
    if (!started && upper != 'M') r.fail('a path must start with M', pos);
    started = true;
    commands++;
    switch (upper) {
      case 'M':
        var x = r.number(), y = r.number();
        if (rel) {
          x += cx;
          y += cy;
        }
        path.moveTo(x, y);
        cx = sx = x;
        cy = sy = y;
      case 'L':
        var x = r.number(), y = r.number();
        if (rel) {
          x += cx;
          y += cy;
        }
        path.lineTo(x, y);
        cx = x;
        cy = y;
      case 'H':
        var x = r.number();
        if (rel) x += cx;
        path.lineTo(x, cy);
        cx = x;
      case 'V':
        var y = r.number();
        if (rel) y += cy;
        path.lineTo(cx, y);
        cy = y;
      case 'C':
        final ox = rel ? cx : 0.0, oy = rel ? cy : 0.0;
        final x1 = r.number() + ox, y1 = r.number() + oy;
        final x2 = r.number() + ox, y2 = r.number() + oy;
        final x = r.number() + ox, y = r.number() + oy;
        path.cubicTo(x1, y1, x2, y2, x, y);
        lcx = x2;
        lcy = y2;
        cx = x;
        cy = y;
      case 'S':
        final ox = rel ? cx : 0.0, oy = rel ? cy : 0.0;
        final x2 = r.number() + ox, y2 = r.number() + oy;
        final x = r.number() + ox, y = r.number() + oy;
        final smooth = prev == 'C' || prev == 'S';
        final x1 = smooth ? 2 * cx - lcx : cx;
        final y1 = smooth ? 2 * cy - lcy : cy;
        path.cubicTo(x1, y1, x2, y2, x, y);
        lcx = x2;
        lcy = y2;
        cx = x;
        cy = y;
      case 'Q':
        final ox = rel ? cx : 0.0, oy = rel ? cy : 0.0;
        final x1 = r.number() + ox, y1 = r.number() + oy;
        final x = r.number() + ox, y = r.number() + oy;
        path.quadraticBezierTo(x1, y1, x, y);
        lqx = x1;
        lqy = y1;
        cx = x;
        cy = y;
      case 'T':
        final ox = rel ? cx : 0.0, oy = rel ? cy : 0.0;
        final x = r.number() + ox, y = r.number() + oy;
        final smooth = prev == 'Q' || prev == 'T';
        final x1 = smooth ? 2 * cx - lqx : cx;
        final y1 = smooth ? 2 * cy - lqy : cy;
        path.quadraticBezierTo(x1, y1, x, y);
        lqx = x1;
        lqy = y1;
        cx = x;
        cy = y;
      case 'A':
        final rx = r.number().abs(), ry = r.number().abs();
        final rotation = r.number();
        final largeArc = r.flag(), sweep = r.flag();
        var x = r.number(), y = r.number();
        if (rel) {
          x += cx;
          y += cy;
        }
        if (x == cx && y == cy) {
          // An arc to the current point draws nothing.
        } else if (rx == 0 || ry == 0) {
          path.lineTo(x, y);
        } else {
          path.arcToPoint(
            Offset(x, y),
            radius: Radius.elliptical(rx, ry),
            rotation: rotation,
            largeArc: largeArc,
            clockwise: sweep,
          );
        }
        cx = x;
        cy = y;
      case 'Z':
        path.close();
        cx = sx;
        cy = sy;
    }
    prev = upper;
  }
  if (!started) throw FormatException('$where: the path is empty');
  return (path: path, commands: commands);
}

class _PathReader {
  _PathReader(this.s, this.where);
  final String s;
  final String where;
  int i = 0;

  bool get atEnd => i >= s.length;

  Never fail(String problem, int pos) =>
      throw FormatException('$where: $problem at ${pos + 1}');

  void skipSeparators() {
    while (i < s.length) {
      final c = s.codeUnitAt(i);
      if (c == 0x20 || c == 0x09 || c == 0x0a || c == 0x0d || c == 0x2c) {
        i++;
      } else {
        break;
      }
    }
  }

  bool get atNumber {
    if (atEnd) return false;
    final c = s.codeUnitAt(i);
    return _isDigit(c) || c == 0x2e || c == 0x2d || c == 0x2b;
  }

  double number() {
    skipSeparators();
    final start = i;
    if (i < s.length && (s[i] == '-' || s[i] == '+')) i++;
    var digits = 0;
    while (i < s.length && _isDigit(s.codeUnitAt(i))) {
      i++;
      digits++;
    }
    if (i < s.length && s[i] == '.') {
      i++;
      while (i < s.length && _isDigit(s.codeUnitAt(i))) {
        i++;
        digits++;
      }
    }
    if (digits == 0) {
      i = start;
      if (atEnd) fail('missing a number', start);
      fail('expected a number but found "${s[start]}"', start);
    }
    if (i < s.length && (s[i] == 'e' || s[i] == 'E')) {
      var j = i + 1;
      if (j < s.length && (s[j] == '+' || s[j] == '-')) j++;
      if (j < s.length && _isDigit(s.codeUnitAt(j))) {
        i = j;
        while (i < s.length && _isDigit(s.codeUnitAt(i))) {
          i++;
        }
      }
    }
    final v = double.parse(s.substring(start, i));
    if (!v.isFinite) fail('the number is too large', start);
    return v;
  }

  /// An arc flag: a single 0 or 1, which may touch the next number.
  bool flag() {
    skipSeparators();
    if (atEnd) fail('missing an arc flag (0 or 1)', i);
    final c = s[i];
    if (c != '0' && c != '1') {
      fail('expected an arc flag (0 or 1) but found "$c"', i);
    }
    i++;
    return c == '1';
  }
}

// ---------------------------------------------------------------------------
// Colors
// ---------------------------------------------------------------------------

/// A skin color: a fixed color, or one of `theme`, `user`, `white` and (in textures) `light`.
class SkinColor {
  const SkinColor._(this.kind, [this.value]);

  /// A fixed color.
  const SkinColor.fixed(Color color) : this._('hex', color);

  static const theme = SkinColor._('theme');
  static const user = SkinColor._('user');
  static const white = SkinColor._('white');
  static const light = SkinColor._('light');

  /// `hex`, `theme`, `user`, `white` or `light`.
  final String kind;

  /// The color for `hex`.
  final Color? value;

  static final _hex = RegExp(r'^#([0-9a-fA-F]{6}|[0-9a-fA-F]{8})$');

  /// Parses `"#RRGGBB"`, `"#AARRGGBB"`, `"theme"`, `"user"`, `"white"` and, with
  /// [allowLight], `"light"`. Throws FormatException naming [where].
  static SkinColor parse(
    Object? value, {
    required String where,
    bool allowLight = false,
  }) {
    if (value is String) {
      final v = value.trim();
      switch (v.toLowerCase()) {
        case 'theme':
          return theme;
        case 'user':
          return user;
        case 'white':
          return white;
        case 'light':
          if (allowLight) return light;
      }
      if (_hex.hasMatch(v)) {
        final hex = v.substring(1);
        final argb = int.parse(hex.length == 6 ? 'ff$hex' : hex, radix: 16);
        return SkinColor.fixed(Color(argb));
      }
    }
    final shown = value is String ? '"$value"' : jsonEncode(value);
    final allowed = allowLight
        ? '"#RRGGBB", "#AARRGGBB", "theme", "user", "white" or "light"'
        : '"#RRGGBB", "#AARRGGBB", "theme" or "user"';
    throw FormatException('$where: $shown is not a color (use $allowed)');
  }

  /// The color now. `light` without a [light] falls back to [user].
  Color resolve({required Color accent, required Color user, Color? light}) =>
      switch (kind) {
        'hex' => value!,
        'theme' => accent,
        'user' => user,
        'white' => const Color(0xFFFFFFFF),
        _ => light ?? user,
      };

  @override
  bool operator ==(Object other) =>
      other is SkinColor && other.kind == kind && other.value == value;

  @override
  int get hashCode => Object.hash(kind, value);

  @override
  String toString() => kind == 'hex'
      ? 'SkinColor(${value!.toARGB32().toRadixString(16)})'
      : 'SkinColor.$kind';
}

// ---------------------------------------------------------------------------
// Light
// ---------------------------------------------------------------------------

/// The glow inside a key (`light.fill`).
class SkinFill {
  const SkinFill({this.strength = 0.3, this.from = 'bottom', this.reach = 0.6});

  /// Alpha at full light, 0–1.
  final double strength;

  /// `bottom`, `top` or `center`.
  final String from;

  /// How far into the key the glow fades out, 0.1–1.
  final double reach;
}

/// The animated light (`light`).
class SkinLight {
  const SkinLight({
    required this.level,
    this.color = SkinColor.user,
    this.colors,
    this.mix,
    this.hue,
    this.saturation = 0.9,
    this.border = true,
    this.gradient = 'none',
    this.fill,
  });

  final SkinExpr level;
  final SkinColor color;
  final List<SkinColor>? colors;
  final SkinExpr? mix;
  final SkinExpr? hue;
  final double saturation;

  /// Whether the key borders carry the light (`"border": false` turns it off).
  final bool border;

  /// Border gradient: `none`, `bottom` or `top`.
  final String gradient;
  final SkinFill? fill;

  /// The key's light now: color and level 0–1 (clamped, NaN → 0).
  ///
  /// `hue` wins over `colors`/`mix`, which win over `color`. `colors` without
  /// `mix` uses the first color.
  ({Color color, double level}) evaluate(
    SkinKeyContext c, {
    required Color accent,
    required Color user,
  }) {
    final l = level(c);
    final lv = l.isNaN ? 0.0 : _clamp(l, 0, 1);
    return (color: colorAt(c, accent: accent, user: user), level: lv);
  }

  /// The light's color for this key now.
  Color colorAt(
    SkinKeyContext c, {
    required Color accent,
    required Color user,
  }) {
    final hue = this.hue;
    if (hue != null) {
      final hv = _fract(hue(c));
      return HSVColor.fromAHSV(1, hv * 360 % 360, saturation, 1).toColor();
    }
    final colors = this.colors;
    if (colors != null && colors.isNotEmpty) {
      final mix = this.mix;
      if (mix == null || colors.length == 1) {
        return colors.first.resolve(accent: accent, user: user);
      }
      final m = mix(c);
      final pos = (m.isNaN ? 0.0 : _clamp(m, 0, 1)) * (colors.length - 1);
      final k = math.min(pos.floor(), colors.length - 2);
      final a = colors[k].resolve(accent: accent, user: user);
      final b = colors[k + 1].resolve(accent: accent, user: user);
      return Color.lerp(a, b, pos - k)!;
    }
    return color.resolve(accent: accent, user: user);
  }
}

// ---------------------------------------------------------------------------
// Texture
// ---------------------------------------------------------------------------

/// One texture layer: paths and how they are stroked or filled.
class SkinTextureLayer {
  const SkinTextureLayer({
    required this.paths,
    required this.sources,
    this.vary = false,
    this.stroke = SkinColor.white,
    this.width = 1,
    this.alpha = 0.35,
    this.lit = 0,
    this.fade = 'none',
    this.glow = 0,
    this.fill,
  });

  /// The parsed paths, in 0–1 units (of the key or of the board).
  final List<Path> paths;

  /// The path strings as written.
  final List<String> sources;

  /// Key scope: one path per key, picked by its random number, mirrored on half the keys.
  final bool vary;
  final SkinColor stroke;
  final double width;
  final double alpha;
  final double lit;

  /// `none`, `down` or `up`.
  final String fade;
  final double glow;
  final SkinColor? fill;
}

/// A keycap texture (`texture`).
class SkinTexture {
  SkinTexture({required this.scope, required this.layers});

  /// `key` or `board`.
  final String scope;
  final List<SkinTextureLayer> layers;

  static const _cacheSize = 256;
  final _cache = <(int, int, int, int, bool), Path>{};
  final Paint _paint = Paint()
    ..isAntiAlias = true
    ..strokeCap = StrokeCap.round
    ..strokeJoin = StrokeJoin.round;

  /// [path] scaled to [w]×[h] pixels (mirrored left-right when asked), cached.
  Path _scaled(
    int layer,
    int index,
    Path path,
    double w,
    double h,
    bool mirror,
  ) {
    final key = (layer, index, (w * 4).round(), (h * 4).round(), mirror);
    final hit = _cache.remove(key);
    if (hit != null) {
      _cache[key] = hit;
      return hit;
    }
    final m = Float64List(16);
    m[0] = mirror ? -w : w;
    m[5] = h;
    m[10] = 1;
    m[12] = mirror ? w : 0;
    m[15] = 1;
    final scaled = path.transform(m);
    if (_cache.length >= _cacheSize) _cache.remove(_cache.keys.first);
    _cache[key] = scaled;
    return scaled;
  }

  /// Paints inside one key of [size] px (clip to RRect with [radius]). [center] and [span] are the key's center
  /// and size in keyboard 0–1 units (span = key width/height as a share of the keyboard), used for 'board'
  /// scope (scale the 0–1 board path to board pixels = size / span, translate so this key's slice shows,
  /// exactly like `_paintKeyTexture` in keyboard_decoration.dart does) and [random] (0–1 per key) picks the
  /// variant and mirroring for `vary`. [light] is the key's light (level 0 when the skin/effect has none).
  ///
  /// Line opacity is `clamp(alpha + lit·level, 0, 1) · (0.4 + 0.6·brightness)` times
  /// the stroke color's own alpha; the line color moves toward the light's by `lit·level`.
  void paint(
    Canvas canvas,
    Size size, {
    required Offset center,
    required Size span,
    required double radius,
    required double random,
    required ({Color color, double level}) light,
    required double brightness,
    required Color accent,
    required Color user,
  }) {
    if (size.isEmpty || layers.isEmpty) return;
    final board = scope == 'board';
    if (board && (span.width <= 0 || span.height <= 0)) return;
    final level = light.level.isNaN ? 0.0 : _clamp(light.level, 0, 1);
    final bright = 0.4 + 0.6 * _clamp(brightness.isNaN ? 1 : brightness, 0, 1);
    final w = board ? size.width / span.width : size.width;
    final h = board ? size.height / span.height : size.height;
    final origin = board
        ? Offset(
            center.dx * w - size.width / 2,
            center.dy * h - size.height / 2,
          )
        : Offset.zero;
    final keyRect = origin & size;
    final rnd = random.isNaN ? 0.0 : _clamp(random, 0, 0.999999);

    canvas.save();
    canvas.clipRRect(
      RRect.fromRectAndRadius(Offset.zero & size, Radius.circular(radius)),
    );
    if (board) canvas.translate(-origin.dx, -origin.dy);
    final paint = _paint;
    for (var li = 0; li < layers.length; li++) {
      final layer = layers[li];
      final lit = layer.lit * level;
      final base = layer.stroke.resolve(
        accent: accent,
        user: user,
        light: light.color,
      );
      final strokeColor = lit > 0 ? Color.lerp(base, light.color, lit)! : base;
      final strokeAlpha = _clamp(layer.alpha + lit, 0, 1) * bright * base.a;
      final glowAlpha = layer.glow > 0
          ? 0.25 * _clamp(layer.alpha + lit, 0, 1) * bright
          : 0.0;
      final fillColor = layer.fill?.resolve(
        accent: accent,
        user: user,
        light: light.color,
      );

      void draw(Path p) {
        if (fillColor != null && fillColor.a > 0.004) {
          _setColor(
            paint,
            fillColor,
            fillColor.a * bright,
            layer.fade,
            keyRect,
          );
          paint.style = PaintingStyle.fill;
          canvas.drawPath(p, paint);
        }
        paint.style = PaintingStyle.stroke;
        if (glowAlpha > 0.004) {
          _setColor(paint, light.color, glowAlpha, layer.fade, keyRect);
          paint.strokeWidth = layer.glow;
          canvas.drawPath(p, paint);
        }
        if (strokeAlpha > 0.004) {
          _setColor(paint, strokeColor, strokeAlpha, layer.fade, keyRect);
          paint.strokeWidth = layer.width;
          canvas.drawPath(p, paint);
        }
      }

      final paths = layer.paths;
      if (!board && layer.vary && paths.isNotEmpty) {
        final pick = rnd * paths.length;
        final k = pick.floor();
        final mirror = pick - k >= 0.5;
        draw(_scaled(li, k, paths[k], w, h, mirror));
      } else {
        for (var k = 0; k < paths.length; k++) {
          draw(_scaled(li, k, paths[k], w, h, false));
        }
      }
    }
    paint.shader = null;
    canvas.restore();
  }

  static void _setColor(
    Paint paint,
    Color color,
    double alpha,
    String fade,
    Rect rect,
  ) {
    final a = _clamp(alpha, 0, 1);
    if (fade == 'none') {
      paint
        ..shader = null
        ..color = color.withValues(alpha: a);
      return;
    }
    final dim = color.withValues(alpha: a * 0.25);
    final full = color.withValues(alpha: a);
    paint
      ..color = const Color(0xFFFFFFFF)
      ..shader = LinearGradient(
        begin: Alignment.topCenter,
        end: Alignment.bottomCenter,
        colors: fade == 'down' ? [dim, full] : [full, dim],
      ).createShader(rect);
  }
}

// ---------------------------------------------------------------------------
// The skin file
// ---------------------------------------------------------------------------

/// The keys of a skin's `colors` object, in the guide's order.
const skinColorKeys = [
  'deck',
  'key',
  'action_key',
  'space_key',
  'active_key',
  'pressed_key',
  'border',
  'active_border',
  'label',
  'active_label',
  'locked_label',
  'sub_label',
  'space_label',
];

/// Most path commands in one skin.
const int skinMaxPathCommands = 4000;

/// A parsed, validated keyboard skin.
class KeyboardSkin {
  const KeyboardSkin({
    required this.id,
    required this.name,
    this.description = '',
    required this.source,
    this.colors = const {},
    this.borderWidth,
    this.keyRadius,
    this.speed,
    this.brightness,
    this.light,
    this.texture,
  });

  final String id, name, description, source;

  /// Palette overrides, keyed as in the guide (`deck`, `key`, `action_key`, …).
  final Map<String, SkinColor> colors;
  final double? borderWidth, keyRadius, speed, brightness;
  final SkinLight? light;
  final SkinTexture? texture;

  static const maxBytes = 256 * 1024;
  static final idPattern = RegExp(r'^[a-z0-9-]{1,40}$');

  /// Parses and validates; throws FormatException with ONE plain-language message for the first problem.
  static KeyboardSkin parse(String text) {
    if (text.length > maxBytes || utf8.encode(text).length > maxBytes) {
      throw const FormatException(
        'This file is larger than 256 KB, the limit for a skin',
      );
    }
    Object? json;
    try {
      json = jsonDecode(text);
    } on FormatException catch (e) {
      final at = e.offset != null ? ' at ${e.offset! + 1}' : '';
      throw FormatException('This is not valid JSON: ${e.message}$at');
    }
    if (json is! Map<String, Object?>) {
      throw const FormatException(
        'This is not a keyboard skin: the file must be a JSON object { … }',
      );
    }
    final version = json['covey_keyboard_skin'];
    if (version is! num || version != 1) {
      throw const FormatException('covey_keyboard_skin must be 1');
    }
    final id = json['id'];
    if (id is! String || !idPattern.hasMatch(id)) {
      throw const FormatException(
        'id must be 1 to 40 lowercase letters, digits or "-"',
      );
    }
    final name = json['name'];
    if (name is! String || name.trim().isEmpty) {
      throw const FormatException('name is required');
    }
    if (name.trim().length > 40) {
      throw const FormatException('name must be at most 40 characters');
    }
    final description = json['description'];
    if (description != null && description is! String) {
      throw const FormatException('description must be text');
    }
    if (description is String && description.trim().length > 120) {
      throw const FormatException('description must be at most 120 characters');
    }

    final colors = <String, SkinColor>{};
    final rawColors = json['colors'];
    if (rawColors != null) {
      final m = _object(rawColors, 'colors');
      for (final key in skinColorKeys) {
        if (m.containsKey(key)) {
          colors[key] = SkinColor.parse(m[key], where: 'colors.$key');
        }
      }
    }

    final budget = _PathBudget();
    return KeyboardSkin(
      id: id,
      name: name.trim(),
      description: (description as String?)?.trim() ?? '',
      source: text,
      colors: Map.unmodifiable(colors),
      borderWidth: _optNumber(json, 'border_width', 0, 4),
      keyRadius: _optNumber(json, 'key_radius', 0, 16),
      speed: _optNumber(json, 'speed', 0.25, 3),
      brightness: _optNumber(json, 'brightness', 0.1, 1),
      light: json['light'] == null ? null : _parseLight(json['light']),
      texture: json['texture'] == null
          ? null
          : _parseTexture(json['texture'], budget),
    );
  }

  @override
  String toString() => 'KeyboardSkin($id)';
}

class _PathBudget {
  int used = 0;
}

Map<String, Object?> _object(Object? v, String where) {
  if (v is Map<String, Object?>) return v;
  throw FormatException('$where must be an object { … }');
}

String _range(double lo, double hi) => '${_num(lo)} to ${_num(hi)}';
String _num(double v) =>
    v == v.roundToDouble() ? v.toInt().toString() : v.toString();

double? _optNumber(
  Map<String, Object?> m,
  String key,
  double lo,
  double hi, {
  String? where,
}) {
  if (!m.containsKey(key) || m[key] == null) return null;
  final v = m[key];
  final w = where ?? key;
  if (v is! num || !v.isFinite || v < lo || v > hi) {
    throw FormatException('$w must be a number from ${_range(lo, hi)}');
  }
  return v.toDouble();
}

String _optChoice(
  Map<String, Object?> m,
  String key,
  List<String> choices,
  String where,
) {
  final v = m[key];
  if (v == null) return choices.first;
  if (v is String && choices.contains(v)) return v;
  final list = choices.map((c) => '"$c"').toList();
  final last = list.removeLast();
  throw FormatException('$where must be ${list.join(', ')} or $last');
}

SkinExpr? _optExpr(Map<String, Object?> m, String key, String where) {
  final v = m[key];
  if (v == null) return null;
  if (v is num) return compileSkinExpression(v.toString(), where: where);
  if (v is! String) {
    throw FormatException('$where must be a formula in quotes');
  }
  return compileSkinExpression(v, where: where);
}

SkinLight _parseLight(Object? raw) {
  final m = _object(raw, 'light');
  if (m['level'] == null) {
    throw const FormatException('light.level is required');
  }
  final level = _optExpr(m, 'level', 'light.level')!;
  final color = m['color'] == null
      ? SkinColor.user
      : SkinColor.parse(m['color'], where: 'light.color');
  List<SkinColor>? colors;
  final rawColors = m['colors'];
  if (rawColors != null) {
    if (rawColors is! List || rawColors.length < 2 || rawColors.length > 8) {
      throw const FormatException('light.colors must list 2 to 8 colors');
    }
    colors = [
      for (var k = 0; k < rawColors.length; k++)
        SkinColor.parse(rawColors[k], where: 'light.colors[$k]'),
    ];
  }
  final mix = _optExpr(m, 'mix', 'light.mix');
  if (mix != null && colors == null) {
    throw const FormatException('light.mix needs light.colors');
  }
  final hue = _optExpr(m, 'hue', 'light.hue');
  final saturation =
      _optNumber(m, 'saturation', 0, 1, where: 'light.saturation') ?? 0.9;

  var border = true;
  var gradient = 'none';
  final rawBorder = m['border'];
  if (rawBorder == false) {
    border = false;
  } else if (rawBorder != null && rawBorder != true) {
    if (rawBorder is! Map<String, Object?>) {
      throw const FormatException('light.border must be an object or false');
    }
    gradient = _optChoice(rawBorder, 'gradient', const [
      'none',
      'bottom',
      'top',
    ], 'light.border.gradient');
  }

  SkinFill? fill;
  final rawFill = m['fill'];
  if (rawFill != null) {
    final f = _object(rawFill, 'light.fill');
    fill = SkinFill(
      strength:
          _optNumber(f, 'strength', 0, 1, where: 'light.fill.strength') ?? 0.3,
      from: _optChoice(f, 'from', const [
        'bottom',
        'top',
        'center',
      ], 'light.fill.from'),
      reach: _optNumber(f, 'reach', 0.1, 1, where: 'light.fill.reach') ?? 0.6,
    );
  }
  return SkinLight(
    level: level,
    color: color,
    colors: colors == null ? null : List.unmodifiable(colors),
    mix: mix,
    hue: hue,
    saturation: saturation,
    border: border,
    gradient: gradient,
    fill: fill,
  );
}

SkinTexture _parseTexture(Object? raw, _PathBudget budget) {
  final m = _object(raw, 'texture');
  final scope = _optChoice(m, 'scope', const ['key', 'board'], 'texture.scope');
  final rawLayers = m['layers'];
  if (rawLayers is! List || rawLayers.isEmpty || rawLayers.length > 8) {
    throw const FormatException('texture.layers must list 1 to 8 layers');
  }
  final layers = <SkinTextureLayer>[];
  for (var li = 0; li < rawLayers.length; li++) {
    final w = 'texture.layers[$li]';
    final l = _object(rawLayers[li], w);
    final rawPaths = l['paths'];
    if (rawPaths is! List || rawPaths.isEmpty || rawPaths.length > 64) {
      throw FormatException('$w.paths must list 1 to 64 path strings');
    }
    final paths = <Path>[];
    final sources = <String>[];
    for (var k = 0; k < rawPaths.length; k++) {
      final s = rawPaths[k];
      if (s is! String) {
        throw FormatException('$w.paths[$k] must be a path string');
      }
      final parsed = _parseSkinPath(s, '$w.paths[$k]');
      budget.used += parsed.commands;
      if (budget.used > skinMaxPathCommands) {
        throw const FormatException(
          'texture has more than $skinMaxPathCommands path commands',
        );
      }
      paths.add(parsed.path);
      sources.add(s);
    }
    final vary = l['vary'];
    if (vary != null && vary is! bool) {
      throw FormatException('$w.vary must be true or false');
    }
    layers.add(
      SkinTextureLayer(
        paths: List.unmodifiable(paths),
        sources: List.unmodifiable(sources),
        vary: vary == true,
        stroke: l['stroke'] == null
            ? SkinColor.white
            : SkinColor.parse(
                l['stroke'],
                where: '$w.stroke',
                allowLight: true,
              ),
        width: _optNumber(l, 'width', 0.3, 4, where: '$w.width') ?? 1,
        alpha: _optNumber(l, 'alpha', 0, 1, where: '$w.alpha') ?? 0.35,
        lit: _optNumber(l, 'lit', 0, 1, where: '$w.lit') ?? 0,
        fade: _optChoice(l, 'fade', const ['none', 'down', 'up'], '$w.fade'),
        glow: _optNumber(l, 'glow', 0, 8, where: '$w.glow') ?? 0,
        fill: l['fill'] == null
            ? null
            : SkinColor.parse(l['fill'], where: '$w.fill', allowLight: true),
      ),
    );
  }
  return SkinTexture(scope: scope, layers: List.unmodifiable(layers));
}
