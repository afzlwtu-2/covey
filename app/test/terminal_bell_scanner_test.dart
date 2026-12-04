import 'dart:convert';

import 'package:covey/features/terminal_bell_scanner.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('standalone bells ring and are taken out; OSC terminators stay', () {
    final s = TerminalBellScanner();
    final (out, rang) = s.take(utf8.encode('a\x07b\x1b]0;title\x07c'));
    expect(rang, isTrue);
    expect(utf8.decode(out), 'ab\x1b]0;title\x07c');

    final (quiet, none) = s.take(utf8.encode('\x1b]2;x\x1b\\plain'));
    expect(none, isFalse);
    expect(utf8.decode(quiet), '\x1b]2;x\x1b\\plain');
  });

  test('an OSC split across chunks is followed', () {
    final s = TerminalBellScanner();
    expect(s.take(utf8.encode('\x1b]0;ti')).$2, isFalse);
    final (out, rang) = s.take(utf8.encode('tle\x07\x07'));
    expect(rang, isTrue);
    expect(utf8.decode(out), 'tle\x07');
  });
}
