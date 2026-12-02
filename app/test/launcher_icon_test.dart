import 'dart:io';

import 'package:devicebridge/features/covey_mark.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  test('every theme has its own launcher icon', () {
    expect(LauncherIcon.variantFor('matte'), 'matte');
    expect(LauncherIcon.variantFor('matte', matteNight: true), 'night');
    expect(LauncherIcon.variantFor('light'), 'light');
    expect(LauncherIcon.variantFor('dark'), 'dark');
    expect(LauncherIcon.variantFor('amoled'), 'amoled');
    expect(LauncherIcon.variantFor('amoled-green'), 'green');
    expect(LauncherIcon.variantFor('amoled-red'), 'red');
    expect(LauncherIcon.variantFor('circuit'), 'circuit');
    expect(
      LauncherIcon.variantFor('system', platform: Brightness.dark),
      'dark',
    );
    expect(
      LauncherIcon.variantFor('system', platform: Brightness.light),
      'light',
    );
    expect(LauncherIcon.variantFor('unknown'), 'matte');
  });

  test('each variant has an icon, a launcher entry and a Kotlin variant', () {
    const variants = [
      'matte',
      'night',
      'light',
      'dark',
      'amoled',
      'green',
      'red',
      'circuit',
    ];
    const res = 'android/app/src/main/res';
    final manifest = File('android/app/src/main/AndroidManifest.xml')
        .readAsStringSync();
    final kotlin = File(
      'android/app/src/main/kotlin/com/afzaltahir/covey/LauncherIcon.kt',
    ).readAsStringSync();
    for (final v in variants) {
      final mipmap = v == 'matte' ? 'ic_launcher' : 'ic_launcher_$v';
      final icon = File('$res/mipmap-anydpi-v26/$mipmap.xml')
          .readAsStringSync();
      expect(icon, contains('@drawable/covey_icon_bg_$v'), reason: v);
      expect(icon, contains('@drawable/covey_icon_fg_$v'), reason: v);
      expect(
        File('$res/drawable/covey_icon_bg_$v.xml').existsSync(),
        isTrue,
        reason: v,
      );
      expect(
        File('$res/drawable/covey_icon_fg_$v.xml').existsSync(),
        isTrue,
        reason: v,
      );
      final alias = '.Launcher${v[0].toUpperCase()}${v.substring(1)}"';
      expect(manifest, contains(alias), reason: v);
      expect(manifest, contains('@mipmap/$mipmap"'), reason: v);
      expect(kotlin, contains('"$v"'), reason: v);
    }
  });
}
