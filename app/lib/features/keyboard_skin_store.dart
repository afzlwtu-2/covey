// Keyboard skins on this device: the bundled examples plus the JSON files in the skin folder, read once, cached by size and time, and written atomically.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import '../core/bridge.dart' show CoreBridge, LocalCore;
import 'keyboard_skin.dart';

/// One file in the skin folder as last read: its size and time decide whether to read again.
class _CachedFile {
  const _CachedFile(this.size, this.modified, {this.skin, this.problem});
  final int size;
  final DateTime modified;
  final KeyboardSkin? skin;
  final String? problem;
}

/// The keyboard skins Keyboard decoration → Skin offers, shared by every keyboard.
class KeyboardSkinStore {
  KeyboardSkinStore._();
  static final instance = KeyboardSkinStore._();

  static const _assetDir = 'assets/keyboard_skins';
  static const guideAsset = '$_assetDir/GUIDE.md';

  /// Every skin by id: the bundled examples, replaced by a user file with the same id.
  final skins = ValueNotifier<Map<String, KeyboardSkin>>(const {});

  /// Files in the skin folder that could not be used, by file name, with the reason in plain
  /// words. [skins] notifies when this changes too.
  Map<String, String> get problems => _problems;
  Map<String, String> _problems = const {};

  final _bundled = <String, KeyboardSkin>{};
  bool _bundledLoaded = false;
  final _cache = <String, _CachedFile>{};

  /// Id → path of the user file that supplies it.
  final _userPaths = <String, String>{};

  /// Bumped by every import and delete, so a refresh that read the folder before one does not
  /// undo it.
  int _generation = 0;

  Directory? _folderOverride;
  AssetBundle? _bundleOverride;

  @visibleForTesting
  set folderOverride(Directory? folder) {
    _folderOverride = folder;
    _resetForTest();
  }

  @visibleForTesting
  set bundleOverride(AssetBundle? bundle) {
    _bundleOverride = bundle;
    _resetForTest();
  }

  void _resetForTest() {
    _bundled.clear();
    _bundledLoaded = false;
    _cache.clear();
    _userPaths.clear();
    _problems = const {};
    _generation++;
    skins.value = const {};
  }

  AssetBundle get _bundle => _bundleOverride ?? rootBundle;

  /// Where the user's skins live: Covey's Termux home on Android, Covey's data folder elsewhere.
  Directory? get folder {
    if (_folderOverride != null) return _folderOverride;
    if (Platform.isAndroid) {
      return Directory(
        '/data/data/com.termux/files/home/.covey/keyboard-skins',
      );
    }
    final home = Platform.environment['HOME'];
    if (home == null || home.isEmpty) return null;
    return Directory('$home/.local/share/covey/keyboard-skins');
  }

  /// True for a bundled example that no user file replaces; it cannot be deleted.
  bool isBundled(String id) =>
      _bundled.containsKey(id) && !_userPaths.containsKey(id);

  /// Whether a bundled example has [id] (a user file may replace it).
  bool hasBundled(String id) => _bundled.containsKey(id);

  /// The user file that supplies [id], or null for a bundled or unknown skin.
  String? fileOf(String id) => _userPaths[id];

  /// The format guide, for an AI agent writing a skin.
  Future<String> guide() => _bundle.loadString(guideAsset, cache: false);

  /// Exports the resolved skin, including a user's replacement of a bundled one.
  Future<String?> export(KeyboardSkin skin, CoreBridge core) async {
    final downloads = Directory(core.downloads);
    await downloads.create(recursive: true);
    final folder = await downloads.createTemp('${skin.id}-');
    final file = File('${folder.path}/${skin.id}.json');
    var keepLocalFile = false;
    try {
      await file.writeAsString(skin.source);
      final saved = await core.saveDownload(file.path);
      keepLocalFile = saved == file.path;
      return saved;
    } finally {
      if (!keepLocalFile) await folder.delete(recursive: true);
    }
  }

  /// Reads the bundled examples once and the skin folder again where files changed. Never
  /// throws; unusable files are listed in [problems].
  Future<void> refresh() async {
    try {
      await _loadBundled();
      final generation = _generation;
      final files = await _scan();
      if (generation != _generation) return;
      _apply(files);
    } catch (e) {
      debugPrint('keyboard skins: refresh failed: $e');
    }
  }

  /// Checks [text] and saves it as `<id>.json` in the skin folder, replacing a skin with the
  /// same id. Throws [FormatException] with a plain message when the skin is not valid.
  Future<KeyboardSkin> import(String text) async {
    if (utf8.encode(text).length > KeyboardSkin.maxBytes) {
      throw const FormatException('The skin is larger than 256 KB.');
    }
    final skin = KeyboardSkin.parse(text);
    final dir = folder;
    if (dir == null) {
      throw const FileSystemException('This device has no skin folder.');
    }
    await _loadBundled();
    _generation++;
    await dir.create(recursive: true);
    final target = File('${dir.path}/${skin.id}.json');
    final temp = File(
      '${dir.path}/.${skin.id}.json.${pid}_${DateTime.now().microsecondsSinceEpoch}.tmp',
    );
    try {
      await temp.writeAsString(text, flush: true);
      await temp.rename(target.path);
    } catch (_) {
      try {
        await temp.delete();
      } on FileSystemException {
        // Never written.
      }
      rethrow;
    }
    final stat = await target.stat();
    _cache[target.path] = _CachedFile(stat.size, stat.modified, skin: skin);
    final files = await _scan();
    // The id now lives in <id>.json; another file that held it is replaced.
    for (final entry in files.entries.toList()) {
      if (entry.key != target.path && entry.value.skin?.id == skin.id) {
        try {
          await File(entry.key).delete();
        } on FileSystemException {
          // Already gone.
        }
        files.remove(entry.key);
      }
    }
    _apply(files);
    return skin;
  }

  /// Deletes the user file that supplies [id]. A bundled example cannot be deleted.
  Future<void> delete(String id) async {
    await _loadBundled();
    var path = _userPaths[id];
    if (path == null) {
      _apply(await _scan());
      path = _userPaths[id];
    }
    if (path == null) {
      if (_bundled.containsKey(id)) {
        throw StateError('Bundled skins cannot be deleted.');
      }
      return;
    }
    _generation++;
    try {
      await File(path).delete();
    } on PathNotFoundException {
      // Already gone.
    }
    _cache.remove(path);
    _apply(await _scan());
  }

  /// Reads a file picked with [CoreBridge.pickShareFile]: a `path` on Linux, a content `uri`
  /// on Android (copied to app-private staging first, as sending a file does).
  Future<String> readPicked(Map<String, dynamic> file) async {
    const tooLarge = FormatException('Choose a skin file up to 256 KB.');
    if ((file['size'] as num? ?? 0) > KeyboardSkin.maxBytes) throw tooLarge;
    String? staged;
    try {
      var path = file['path'] as String?;
      if (path == null && Platform.isAndroid && file['uri'] is String) {
        staged = await LocalCore.channel.invokeMethod<String>(
          'stageShareFile',
          {'uri': file['uri'], 'directory': false},
        );
        path = staged;
      }
      if (path == null) {
        throw const FormatException('Could not open the chosen file.');
      }
      final source = File(path);
      if (await source.length() > KeyboardSkin.maxBytes) throw tooLarge;
      try {
        return utf8.decode(await source.readAsBytes());
      } on FormatException {
        throw const FormatException('The chosen file is not a text file.');
      }
    } finally {
      if (staged != null) {
        try {
          await File(staged).parent.delete(recursive: true);
        } on FileSystemException {
          // Android can reclaim the app-private cache.
        }
      }
    }
  }

  Future<void> _loadBundled() async {
    if (_bundledLoaded) return;
    _bundledLoaded = true;
    List<dynamic> names;
    try {
      names = jsonDecode(
        await _bundle.loadString('$_assetDir/examples.json', cache: false),
      ) as List<dynamic>;
    } catch (_) {
      return; // No bundled examples in this build.
    }
    for (final name in names.whereType<String>()) {
      try {
        final skin = KeyboardSkin.parse(
          await _bundle.loadString('$_assetDir/$name', cache: false),
        );
        _bundled[skin.id] = skin;
      } catch (e) {
        debugPrint('keyboard skins: bundled $name: $e');
      }
    }
  }

  /// The `*.json` files in the folder by path, reading only those whose size or time changed.
  Future<Map<String, _CachedFile>> _scan() async {
    final dir = folder;
    final found = <String, _CachedFile>{};
    if (dir == null || !await dir.exists()) return found;
    await for (final entity in dir.list(followLinks: false)) {
      final name = entity.uri.pathSegments.last;
      if (entity is! File || !name.endsWith('.json') || name.startsWith('.')) {
        continue;
      }
      try {
        final stat = await entity.stat();
        final cached = _cache[entity.path];
        if (cached != null &&
            cached.size == stat.size &&
            cached.modified == stat.modified) {
          found[entity.path] = cached;
          continue;
        }
        found[entity.path] = await _read(entity, stat);
      } on FileSystemException catch (e) {
        found[entity.path] = _CachedFile(
          0,
          DateTime.fromMillisecondsSinceEpoch(0),
          problem: 'Could not read it: ${e.osError?.message ?? e.message}.',
        );
      }
    }
    return found;
  }

  Future<_CachedFile> _read(File file, FileStat stat) async {
    _CachedFile problem(String why) =>
        _CachedFile(stat.size, stat.modified, problem: why);
    if (stat.size > KeyboardSkin.maxBytes) {
      return problem('Larger than 256 KB.');
    }
    final String text;
    try {
      text = utf8.decode(await file.readAsBytes());
    } on FormatException {
      return problem('Not a text file.');
    }
    try {
      return _CachedFile(
        stat.size,
        stat.modified,
        skin: KeyboardSkin.parse(text),
      );
    } on FormatException catch (e) {
      return problem(e.message);
    }
  }

  /// Publishes [files] (the folder's current contents) over the bundled examples.
  void _apply(Map<String, _CachedFile> files) {
    _cache
      ..clear()
      ..addAll(files);
    final paths = files.keys.toList()..sort();
    final user = <String, KeyboardSkin>{};
    final userPaths = <String, String>{};
    final problems = <String, String>{};
    String nameOf(String path) => path.substring(path.lastIndexOf('/') + 1);
    for (final path in paths) {
      final entry = files[path]!;
      final skin = entry.skin;
      if (skin == null) {
        problems[nameOf(path)] = entry.problem ?? 'Not a keyboard skin.';
        continue;
      }
      final other = userPaths[skin.id];
      // Two files with one id: <id>.json wins, as an import would write it.
      if (other != null && nameOf(other) == '${skin.id}.json') {
        problems[nameOf(path)] = 'Same id as ${nameOf(other)}.';
        continue;
      }
      if (other != null) {
        problems[nameOf(other)] = 'Same id as ${nameOf(path)}.';
      }
      user[skin.id] = skin;
      userPaths[skin.id] = path;
    }
    _userPaths
      ..clear()
      ..addAll(userPaths);
    final merged = {..._bundled, ...user};
    final current = skins.value;
    final same =
        current.length == merged.length &&
        merged.entries.every((e) => identical(current[e.key], e.value)) &&
        mapEquals(_problems, problems);
    if (same) return;
    _problems = Map.unmodifiable(problems);
    skins.value = Map.unmodifiable(merged);
  }
}
