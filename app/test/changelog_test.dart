import 'dart:io';

import 'package:devicebridge/features/changelog.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('parses sections and filters versions between installs', () {
    final releases = Changelog.parse('''
# Title

## 1.0.10

- New `vaults`
- Long item
  continued here

## Unreleased notes
- ignored

## v1.0.9
- Pairing
## 1.0.8
''');
    expect(releases.map((r) => r.version), ['1.0.10', '1.0.9']);
    expect(releases.first.items, ['New vaults', 'Long item continued here']);
    expect(Changelog.between(releases, after: '1.0.9').map((r) => r.version), [
      '1.0.10',
    ]);
    expect(Changelog.between(releases, upTo: '1.0.9').single.version, '1.0.9');
    expect(Changelog.compare('1.0.10', '1.0.9'), greaterThan(0));
  });

  test('bundled changelog is well formed and newest first', () {
    final releases = Changelog.parse(
      File('assets/CHANGELOG.md').readAsStringSync(),
    );
    expect(releases, isNotEmpty);
    // 1.0.x history stays in the file under 'Pre-beta' headings, unparsed.
    expect(releases.every((r) => !r.version.startsWith('1.0.')), isTrue);
    for (var i = 1; i < releases.length; i++) {
      expect(
        Changelog.compare(releases[i - 1].version, releases[i].version),
        greaterThan(0),
      );
    }
    final pubspec = File('pubspec.yaml').readAsStringSync();
    final version = RegExp(
      r'^version: (\d+\.\d+\.\d+)',
      multiLine: true,
    ).firstMatch(pubspec)!.group(1)!;
    expect(
      releases.any((r) => Changelog.compare(r.version, version) >= 0),
      isTrue,
      reason: 'CHANGELOG.md needs a section for the app version $version',
    );
  });
}
