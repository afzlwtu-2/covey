import 'dart:io';

import 'package:covey/features/changelog.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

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
    expect(releases.first.items, ['New `vaults`', 'Long item continued here']);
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

  testWidgets(
    'what is new lists every release since the owner last read them',
    (tester) async {
      final dir = Directory.systemTemp.createTempSync('whats-new');
      addTearDown(() => dir.deleteSync(recursive: true));
      final marker = File('${dir.path}/whats-new-seen')
        ..writeAsStringSync('0.1.28');
      final releases = Changelog.parse('''
## 0.1.31

- **Third** uses `a_b`.

## 0.1.30

- Second.

## 0.1.29

- First.

## 0.1.28

- Old.
''');
      late BuildContext ctx;
      await tester.pumpWidget(
        MaterialApp(
          home: Builder(
            builder: (c) {
              ctx = c;
              return const SizedBox();
            },
          ),
        ),
      );
      late Future<void> shown;
      await tester.runAsync(() async {
        shown = WhatsNew.showFor(ctx, marker, releases);
        // Reading the marker takes longer on a busy computer.
        final title = find.text('What’s new in Covey 0.1.29–0.1.31');
        for (var i = 0; i < 100 && title.evaluate().isEmpty; i++) {
          await Future<void>.delayed(const Duration(milliseconds: 50));
          await tester.pump();
        }
      });
      await tester.pumpAndSettle();
      expect(find.text('What’s new in Covey 0.1.29–0.1.31'), findsOneWidget);
      for (final v in ['0.1.31', '0.1.30', '0.1.29']) {
        expect(find.text('Version $v'), findsOneWidget);
      }
      expect(find.text('Version 0.1.28'), findsNothing);
      // Markdown shows as bold text, not as its marks.
      final third = tester.widget<Text>(find.text('Third uses a_b.')).textSpan!;
      FontWeight? weight;
      third.visitChildren((s) {
        if (s is TextSpan && s.text == 'Third') weight = s.style?.fontWeight;
        return true;
      });
      expect(weight, FontWeight.w700);
      // Not read yet: an app closed now shows all three again.
      expect(marker.readAsStringSync(), '0.1.28');
      await tester.tap(find.text('Got it'));
      await tester.pumpAndSettle();
      await tester.runAsync(() => shown);
      expect(marker.readAsStringSync(), '0.1.31');
    },
  );
}
