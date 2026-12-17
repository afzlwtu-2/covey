// Tests the keyboard skin store: atomic import, problems for unusable files, delete, read-only bundled examples and picking up dropped files.
import 'dart:convert';
import 'dart:io';

import 'package:covey/features/keyboard_skin.dart';
import 'package:covey/features/keyboard_skin_store.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

/// Serves bundled examples from memory.
class _Bundle extends AssetBundle {
  _Bundle(this.files);
  final Map<String, String> files;

  @override
  Future<ByteData> load(String key) async {
    final text = files[key];
    if (text == null) throw StateError('Unable to load asset: $key');
    return ByteData.sublistView(Uint8List.fromList(utf8.encode(text)));
  }

  @override
  Future<T> loadStructuredData<T>(
    String key,
    Future<T> Function(String value) parser,
  ) async => parser(await loadString(key));
}

/// The example skin from the format guide.
String guideExample() {
  final guide = File('assets/keyboard_skins/GUIDE.md').readAsStringSync();
  final start = guide.indexOf('```json\n') + '```json\n'.length;
  return guide.substring(start, guide.indexOf('```', start));
}

String skinJson(String id, {String name = 'Test skin'}) =>
    jsonEncode({'covey_keyboard_skin': 1, 'id': id, 'name': name});

void main() {
  final store = KeyboardSkinStore.instance;
  late Directory dir;

  setUp(() {
    dir = Directory.systemTemp.createTempSync('covey-skins-');
    store.bundleOverride = _Bundle({});
    store.folderOverride = Directory('${dir.path}/keyboard-skins');
  });
  tearDown(() {
    store.folderOverride = null;
    store.bundleOverride = null;
    dir.deleteSync(recursive: true);
  });

  test('import checks the skin and writes <id>.json atomically', () async {
    final text = guideExample();
    final skin = await store.import(text);
    expect(skin.id, 'spill-wings');
    final folder = store.folder!;
    final names = folder.listSync().map((e) => e.uri.pathSegments.last);
    // Only the skin file: no temporary file is left behind.
    expect(names, ['spill-wings.json']);
    expect(File('${folder.path}/spill-wings.json').readAsStringSync(), text);
    expect(store.skins.value['spill-wings']?.name, 'Spill wings');
    expect(store.isBundled('spill-wings'), isFalse);
    expect(store.fileOf('spill-wings'), '${folder.path}/spill-wings.json');

    // Importing the same id replaces it.
    await store.import(skinJson('spill-wings', name: 'Renamed'));
    expect(store.skins.value['spill-wings']?.name, 'Renamed');
    expect(folder.listSync(), hasLength(1));

    // An invalid skin is refused with a plain message and writes nothing.
    await expectLater(
      store.import('{"covey_keyboard_skin": 1, "id": "Bad Id"}'),
      throwsA(isA<FormatException>()),
    );
    expect(folder.listSync(), hasLength(1));
  });

  test('unusable files are listed as problems, not skins', () async {
    final folder = store.folder!..createSync(recursive: true);
    File('${folder.path}/broken.json').writeAsStringSync('{ not json');
    File('${folder.path}/huge.json')
        .writeAsStringSync(' ' * (KeyboardSkin.maxBytes + 1));
    File('${folder.path}/notes.txt').writeAsStringSync('ignored');
    File('${folder.path}/ok.json').writeAsStringSync(skinJson('ok'));
    await store.refresh();
    expect(store.skins.value.keys, ['ok']);
    expect(store.problems.keys, unorderedEquals(['broken.json', 'huge.json']));
    expect(store.problems['broken.json'], contains('not valid JSON'));
    expect(store.problems['huge.json'], contains('256 KB'));

    // Fixing a file clears its problem.
    File('${folder.path}/broken.json').writeAsStringSync(skinJson('fixed'));
    await store.refresh();
    expect(store.skins.value.keys, unorderedEquals(['ok', 'fixed']));
    expect(store.problems.keys, ['huge.json']);
  });

  test('delete removes the user file', () async {
    await store.import(skinJson('gone'));
    expect(store.skins.value, contains('gone'));
    await store.delete('gone');
    expect(store.skins.value, isNot(contains('gone')));
    expect(File('${store.folder!.path}/gone.json').existsSync(), isFalse);
  });

  test(
    'bundled examples are read-only and a user file overrides one',
    () async {
      store.bundleOverride = _Bundle({
        'assets/keyboard_skins/examples.json': '["one.json", "bad.json"]',
        'assets/keyboard_skins/one.json': skinJson('one', name: 'Bundled one'),
        'assets/keyboard_skins/bad.json': '{}',
      });
      store.folderOverride = Directory('${dir.path}/keyboard-skins');
      await store.refresh();
      expect(store.skins.value.keys, ['one']);
      expect(store.isBundled('one'), isTrue);
      expect(store.fileOf('one'), isNull);
      // A broken bundled example is a bug of the build, not a file the user can fix.
      expect(store.problems, isEmpty);
      await expectLater(store.delete('one'), throwsStateError);

      await store.import(skinJson('one', name: 'Mine'));
      expect(store.skins.value['one']?.name, 'Mine');
      expect(store.isBundled('one'), isFalse);
      expect(store.hasBundled('one'), isTrue);
      await store.delete('one');
      expect(store.skins.value['one']?.name, 'Bundled one');
      expect(store.isBundled('one'), isTrue);
    },
  );

  test('refresh picks up a file dropped into the folder', () async {
    await store.refresh();
    expect(store.skins.value, isEmpty);
    final folder = store.folder!..createSync(recursive: true);
    final file = File('${folder.path}/dropped.json')
      ..writeAsStringSync(skinJson('dropped', name: 'Dropped'));
    await store.refresh();
    expect(store.skins.value['dropped']?.name, 'Dropped');

    // Nothing changed: the same skin object stays and listeners hear nothing.
    final before = store.skins.value['dropped'];
    var notified = 0;
    void listener() => notified++;
    store.skins.addListener(listener);
    addTearDown(() => store.skins.removeListener(listener));
    await store.refresh();
    expect(identical(store.skins.value['dropped'], before), isTrue);
    expect(notified, 0);

    // A file removed outside the app disappears.
    file.deleteSync();
    await store.refresh();
    expect(store.skins.value, isEmpty);
    expect(notified, 1);
  });

  test('a picked file is read from its path and limited to 256 KB', () async {
    final picked = File('${dir.path}/picked.json')
      ..writeAsStringSync(skinJson('picked'));
    expect(
      await store.readPicked({'path': picked.path, 'size': 10}),
      skinJson('picked'),
    );
    await expectLater(
      store.readPicked({
        'path': picked.path,
        'size': KeyboardSkin.maxBytes + 1,
      }),
      throwsA(isA<FormatException>()),
    );
  });
}
