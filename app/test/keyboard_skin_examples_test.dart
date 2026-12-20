// Checks that every bundled example keyboard skin parses and lights its keys.
import 'dart:convert';
import 'dart:io';

import 'package:covey/features/keyboard_skin.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  test('every bundled example skin parses, is listed and lights keys', () {
    final dir = Directory('assets/keyboard_skins');
    final listed = (jsonDecode(
      File('${dir.path}/examples.json').readAsStringSync(),
    ) as List).cast<String>();
    final files = dir
        .listSync()
        .whereType<File>()
        .map((f) => f.uri.pathSegments.last)
        .where((n) => n.endsWith('.json') && n != 'examples.json')
        .toSet();
    expect(listed.toSet(), files);
    for (final name in listed) {
      final skin = KeyboardSkin.parse(
        File('${dir.path}/$name').readAsStringSync(),
      );
      expect('${skin.id}.json', name);
      if (skin.id == 'spill-wings') {
        expect(skin.texture?.layers, isEmpty);
        expect(skin.light?.fill, isNotNull);
      }
      final light = skin.light!;
      final c = SkinKeyContext()
        ..x = 0.3
        ..y = 0.4;
      var lit = 0.0;
      for (var t = 0.0; t < 4; t += 0.1) {
        c.t = t;
        final l = light.evaluate(
          c,
          accent: const Color(0xff00e5ff),
          user: const Color(0xff00e5ff),
        );
        lit = lit > l.level ? lit : l.level;
      }
      expect(lit, greaterThan(0.5), reason: name);
    }
  });
}
