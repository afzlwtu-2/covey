/// Files for agent chats: picking one (Android's document picker or the desktop's), reading files and images copied to the clipboard (Android's clipboard, Wayland's wl-paste or X11's xclip), and naming pasted images.
library;

import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart' show visibleForTesting;
import 'package:flutter/services.dart';

/// A file on this device waiting to go to a chat. [temporary] copies (Android's staged
/// documents, pasted images) are deleted with their folder once sent or dropped.
class LocalFile {
  LocalFile(this.path, {String? name, this.mime, this.temporary = false})
    : name = name ?? path.split(Platform.pathSeparator).last;

  final String path;
  final String name;
  final String? mime;
  final bool temporary;

  bool get image => isImageName(name) || (mime?.startsWith('image/') ?? false);

  /// Deletes a temporary copy.
  Future<void> discard() async {
    if (!temporary) return;
    try {
      await File(path).parent.delete(recursive: true);
    } on FileSystemException {
      // Android may already have reclaimed its cache.
    }
  }
}

bool isImageName(String name) =>
    RegExp(r'\.(png|jpe?g|gif|webp)$', caseSensitive: false).hasMatch(name);

/// The extension for an image type the agents take.
String? imageExtension(String? mime) => switch (mime?.split(';').first) {
  'image/png' => 'png',
  'image/jpeg' => 'jpg',
  'image/gif' => 'gif',
  'image/webp' => 'webp',
  _ => null,
};

/// Picks files and reads the clipboard for a chat.
class ChatFiles {
  ChatFiles._();

  static const _core = MethodChannel('dev.covey/core');

  /// Tests: replace the clipboard and picker.
  @visibleForTesting
  static Future<List<LocalFile>> Function()? debugClipboard;
  @visibleForTesting
  static Future<List<LocalFile>> Function()? debugPick;

  /// Files the owner picked (none when cancelled).
  static Future<List<LocalFile>> pick() async {
    if (debugPick != null) return debugPick!();
    if (Platform.isAndroid) {
      final picked = await _core.invokeMethod<Map>('pickShareFile', {
        'directory': false,
      });
      if (picked == null) return const [];
      final path = await _core.invokeMethod<String>('stageShareFile', {
        'uri': picked['uri'],
        'directory': false,
      });
      if (path == null) return const [];
      return [LocalFile(path, temporary: true)];
    }
    final selected = await Process.run('zenity', [
      '--file-selection',
      '--multiple',
      '--separator=\n',
      '--title=Attach files to the chat',
    ]);
    if (selected.exitCode == 1) return const [];
    if (selected.exitCode != 0) {
      throw StateError('Could not open the system file picker.');
    }
    return [
      for (final line in (selected.stdout as String).split('\n'))
        if (line.isNotEmpty && File(line).existsSync()) LocalFile(line),
    ];
  }

  /// Files and images on the clipboard; empty when it holds only text (or nothing). Throws
  /// when the clipboard cannot be read (the caller decides whether to say so).
  static Future<List<LocalFile>> clipboard() async {
    if (debugClipboard != null) return debugClipboard!();
    if (Platform.isAndroid) {
      final list = await _core.invokeMethod<List>('clipboardFiles');
      return [
        for (final f in list ?? const [])
          if (f is Map && f['path'] is String)
            _named(f['path'] as String, f['mime'] as String?),
      ];
    }
    if (Platform.isLinux) return _linuxClipboard();
    return const [];
  }

  /// A staged clipboard item; one without an extension gets its image type's.
  static LocalFile _named(String path, String? mime) {
    final name = path.split('/').last;
    final ext = imageExtension(mime);
    if (ext == null || name.contains('.')) {
      return LocalFile(path, mime: mime, temporary: true);
    }
    final renamed = '$path.$ext';
    try {
      File(path).renameSync(renamed);
      return LocalFile(renamed, mime: mime, temporary: true);
    } on FileSystemException {
      return LocalFile(path, mime: mime, temporary: true);
    }
  }

  static Future<List<LocalFile>> _linuxClipboard() async {
    final wayland = (Platform.environment['WAYLAND_DISPLAY'] ?? '').isNotEmpty;
    final tool = wayland ? 'wl-paste' : 'xclip';
    List<String> types;
    try {
      final r = await Process.run(
        tool,
        wayland
            ? ['--list-types']
            : ['-selection', 'clipboard', '-t', 'TARGETS', '-o'],
      );
      if (r.exitCode != 0) return const [];
      types = (r.stdout as String).split('\n').map((t) => t.trim()).toList();
    } on ProcessException {
      throw StateError(
        wayland
            ? 'Install wl-clipboard to paste files and images.'
            : 'Install xclip to paste files and images.',
      );
    }
    Future<Uint8List?> read(String type) async {
      final r = await Process.run(
        tool,
        wayland
            ? ['--no-newline', '--type', type]
            : ['-selection', 'clipboard', '-t', type, '-o'],
        stdoutEncoding: null,
      );
      return r.exitCode == 0 ? Uint8List.fromList(r.stdout as List<int>) : null;
    }

    // Files copied in a file manager.
    if (types.contains('text/uri-list')) {
      final raw = await read('text/uri-list');
      final files = <LocalFile>[];
      for (final line in String.fromCharCodes(raw ?? const []).split('\n')) {
        final uri = Uri.tryParse(line.trim());
        if (uri == null || uri.scheme != 'file') continue;
        final path = uri.toFilePath();
        if (FileSystemEntity.isFileSync(path)) files.add(LocalFile(path));
      }
      if (files.isNotEmpty) return files;
    }
    // An image (a screenshot, or Copy Image in a browser).
    for (final type in const [
      'image/png',
      'image/jpeg',
      'image/webp',
      'image/gif',
    ]) {
      if (!types.contains(type)) continue;
      final bytes = await read(type);
      if (bytes == null || bytes.isEmpty) continue;
      return [await saveBytes(bytes, mime: type)];
    }
    return const [];
  }

  /// Writes pasted bytes (an image from the clipboard or an input method) to a temporary file.
  static Future<LocalFile> saveBytes(
    Uint8List bytes, {
    required String mime,
    String? name,
  }) async {
    final dir = await Directory.systemTemp.createTemp('covey-paste-');
    final now = DateTime.now();
    String two(int n) => n.toString().padLeft(2, '0');
    final stamp =
        '${now.year}-${two(now.month)}-${two(now.day)}-${two(now.hour)}${two(now.minute)}${two(now.second)}';
    final file = File(
      '${dir.path}/${name ?? 'pasted-$stamp.${imageExtension(mime) ?? 'bin'}'}',
    );
    await file.writeAsBytes(bytes, flush: true);
    return LocalFile(file.path, mime: mime, temporary: true);
  }
}
