/// Agent chat attachments in the app: files waiting in the message box (thumbnails, upload progress, remove), the files a sent message carried (image previews fetched from the chat's device), and the @ file suggestions.
library;

import 'dart:io';
import 'dart:typed_data';

import 'package:material_ui/material_ui.dart';

import '../../core/formatters.dart' show formatBytesHuman, tailPath;
import 'agents_style.dart';
import 'chat_files.dart';

export '../../core/formatters.dart' show tailPath;

/// A file in the message box: uploading, sent to the chat's device ([sent]) or failed.
class PendingFile {
  PendingFile(this.local);

  /// A file already stored with the chat (a queued message taken back for editing).
  PendingFile.sent(Map<String, dynamic> stored)
    : local = LocalFile(
        '${stored['path']}',
        name: '${stored['name'] ?? ''}'.isEmpty ? null : '${stored['name']}',
        mime: stored['mime'] as String?,
      ),
      sent = stored,
      progress = 1;

  final LocalFile local;

  /// The agent's record of the stored copy (`{path, name, size, mime, image}`).
  Map<String, dynamic>? sent;
  double progress = 0;
  String? error;

  bool get ready => sent != null;
}

/// "12 KB", "3.4 MB".
String fileSize(num bytes) =>
    formatBytesHuman(bytes, binary: false, kbDecimals: 0);

IconData fileIcon(String name, {bool dir = false}) {
  if (dir) return Icons.folder_outlined;
  if (isImageName(name)) return Icons.image_outlined;
  final ext = name.contains('.') ? name.split('.').last.toLowerCase() : '';
  return switch (ext) {
    'pdf' => Icons.picture_as_pdf_outlined,
    'zip' ||
    'gz' ||
    'tgz' ||
    'xz' ||
    'tar' ||
    '7z' => Icons.folder_zip_outlined,
    'md' || 'txt' || 'log' => Icons.description_outlined,
    _ => Icons.insert_drive_file_outlined,
  };
}

/// The files waiting to go with the next message.
class AttachmentStrip extends StatelessWidget {
  const AttachmentStrip({
    super.key,
    required this.files,
    required this.onRemove,
    this.note,
  });

  final List<PendingFile> files;
  final void Function(PendingFile) onRemove;

  /// A line under the files (for example that the model does not see images).
  final String? note;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Container(
      alignment: Alignment.centerLeft,
      padding: const EdgeInsets.fromLTRB(8, 8, 8, 0),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [
          SingleChildScrollView(
            key: const ValueKey('chat-attachments'),
            scrollDirection: Axis.horizontal,
            child: Row(
              children: [for (final (i, f) in files.indexed) _tile(p, i, f)],
            ),
          ),
          if (note != null)
            Padding(
              padding: const EdgeInsets.only(top: 4, left: 2),
              child: Text(
                note!,
                style: TextStyle(fontSize: 11.5, color: p.muted),
              ),
            ),
        ],
      ),
    );
  }

  Widget _tile(AgentsPalette p, int i, PendingFile f) {
    final failed = f.error != null;
    final busy = !f.ready && !failed;
    final thumb = f.local.image
        ? ClipRRect(
            borderRadius: BorderRadius.circular(6),
            child: Image.file(
              File(f.local.path),
              width: 36,
              height: 36,
              fit: BoxFit.cover,
              cacheWidth: 96,
              errorBuilder: (_, _, _) =>
                  Icon(Icons.image_outlined, size: 22, color: p.muted),
            ),
          )
        : Icon(fileIcon(f.local.name), size: 22, color: p.muted);
    final sub = failed
        ? f.error!
        : busy
        ? 'Uploading ${(f.progress * 100).round()}%'
        : fileSize((f.sent?['size'] as num?) ?? 0);
    return Padding(
      padding: const EdgeInsets.only(right: 6),
      child: Tooltip(
        message: failed ? f.error! : f.local.name,
        child: Container(
          key: ValueKey('chat-attachment-$i'),
          padding: const EdgeInsets.fromLTRB(6, 5, 2, 5),
          decoration: BoxDecoration(
            color: failed ? p.dangerBg : p.screen,
            borderRadius: BorderRadius.circular(10),
            border: Border.all(
              color: failed ? p.danger.withValues(alpha: 0.5) : p.border,
            ),
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              SizedBox.square(
                dimension: 36,
                child: Stack(
                  alignment: Alignment.center,
                  children: [
                    thumb,
                    if (busy)
                      SizedBox.square(
                        dimension: 28,
                        child: CircularProgressIndicator(
                          strokeWidth: 2.5,
                          value: f.progress > 0 ? f.progress : null,
                          color: p.primary,
                        ),
                      ),
                  ],
                ),
              ),
              const SizedBox(width: 8),
              ConstrainedBox(
                constraints: const BoxConstraints(maxWidth: 150),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Text(
                      f.local.name,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w500,
                        color: p.foreground,
                      ),
                    ),
                    Text(
                      sub,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 11,
                        color: failed ? p.danger : p.muted,
                      ),
                    ),
                  ],
                ),
              ),
              IconButton(
                key: ValueKey('chat-attachment-remove-$i'),
                tooltip: 'Remove',
                visualDensity: VisualDensity.compact,
                iconSize: 16,
                padding: EdgeInsets.zero,
                constraints: const BoxConstraints.tightFor(
                  width: 28,
                  height: 28,
                ),
                icon: Icon(Icons.close, color: p.muted),
                onPressed: () => onRemove(f),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// Fetched previews of sent images, by host|chat|path.
final _previews = <String, Future<Uint8List>>{};

/// The files a sent message carried: image previews and file chips.
class SentFiles extends StatelessWidget {
  const SentFiles({
    super.key,
    required this.files,
    required this.cacheKey,
    required this.load,
  });

  final List<Map> files;

  /// Host and chat, so previews are fetched once.
  final String cacheKey;
  final Future<Uint8List> Function(String path) load;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Wrap(
      alignment: WrapAlignment.end,
      spacing: 6,
      runSpacing: 6,
      children: [
        for (final f in files)
          f['image'] == true ? _image(context, p, f) : _file(p, f),
      ],
    );
  }

  Future<Uint8List> _bytes(String path) =>
      _previews.putIfAbsent('$cacheKey|$path', () => load(path))
        ..catchError((Object _) {
          _previews.remove('$cacheKey|$path');
          return Uint8List(0);
        });

  Widget _image(BuildContext context, AgentsPalette p, Map f) {
    final path = '${f['path']}';
    return FutureBuilder<Uint8List>(
      future: _bytes(path),
      builder: (context, snap) {
        final bytes = snap.data;
        if (bytes == null || bytes.isEmpty) {
          return snap.connectionState == ConnectionState.done
              ? _file(p, f)
              : Container(
                  width: 120,
                  height: 90,
                  decoration: BoxDecoration(
                    color: p.subtle,
                    borderRadius: BorderRadius.circular(10),
                  ),
                );
        }
        return Tooltip(
          message: '${f['name']}',
          child: GestureDetector(
            onTap: () => showDialog<void>(
              context: context,
              builder: (_) => Dialog(
                clipBehavior: Clip.antiAlias,
                child: InteractiveViewer(
                  maxScale: 6,
                  child: Image.memory(bytes, fit: BoxFit.contain),
                ),
              ),
            ),
            child: ClipRRect(
              borderRadius: BorderRadius.circular(10),
              child: ConstrainedBox(
                constraints: const BoxConstraints(
                  maxWidth: 220,
                  maxHeight: 160,
                ),
                child: Image.memory(
                  bytes,
                  fit: BoxFit.cover,
                  cacheWidth: 440,
                  errorBuilder: (_, _, _) => _file(p, f),
                ),
              ),
            ),
          ),
        );
      },
    );
  }

  Widget _file(AgentsPalette p, Map f) {
    final name = '${f['name'] ?? ''}';
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 7),
      decoration: BoxDecoration(
        color: p.userBubble,
        border: Border.all(color: p.userBorder),
        borderRadius: BorderRadius.circular(10),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(fileIcon(name), size: 18, color: p.onUserBubble),
          const SizedBox(width: 6),
          ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 200),
            child: Text(
              name,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 13, color: p.onUserBubble),
            ),
          ),
          const SizedBox(width: 6),
          Text(
            fileSize((f['size'] as num?) ?? 0),
            style: TextStyle(
              fontSize: 11.5,
              color: p.onUserBubble.withValues(alpha: 0.7),
            ),
          ),
        ],
      ),
    );
  }
}

/// The @ suggestions: files and folders in the chat's folder.
class MentionList extends StatelessWidget {
  const MentionList({
    super.key,
    required this.hits,
    required this.selected,
    required this.onPick,
  });

  final List<Map<String, dynamic>> hits;
  final int selected;
  final void Function(Map<String, dynamic>) onPick;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return ConstrainedBox(
      constraints: const BoxConstraints(maxHeight: 240),
      child: Material(
        type: MaterialType.transparency,
        child: ListView(
          key: const ValueKey('chat-mentions'),
          shrinkWrap: true,
          padding: const EdgeInsets.only(top: 4),
          children: [for (final (i, h) in hits.indexed) _row(p, i, h)],
        ),
      ),
    );
  }

  Widget _row(AgentsPalette p, int i, Map<String, dynamic> h) {
    if (h['request'] case final Map r) {
      return ListTile(
        key: ValueKey('mention-request-${r['id']}'),
        dense: true,
        selected: i == selected,
        selectedTileColor: p.subtle,
        visualDensity: VisualDensity.compact,
        leading: Icon(Icons.checklist, size: 18, color: p.muted),
        minLeadingWidth: 20,
        title: Text(
          '${r['title']}',
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(fontSize: 13, color: p.foreground),
        ),
        subtitle: Text(
          'Request #${r['id']}',
          style: TextStyle(fontSize: 11.5, color: p.muted),
        ),
        onTap: () => onPick(h),
      );
    }
    if (h['answer'] case final Map a) {
      return ListTile(
        key: ValueKey('mention-answer-${a['id']}'),
        dense: true,
        selected: i == selected,
        selectedTileColor: p.subtle,
        visualDensity: VisualDensity.compact,
        leading: Icon(Icons.question_answer_outlined, size: 18, color: p.muted),
        minLeadingWidth: 20,
        title: Text(
          '${a['question']}',
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(fontSize: 13, color: p.foreground),
        ),
        subtitle: Text(
          'Answer #${a['id']}',
          style: TextStyle(fontSize: 11.5, color: p.muted),
        ),
        onTap: () => onPick(h),
      );
    }
    if (h['feedback'] case final Map f) {
      final done = f['done'] == true;
      final kind = switch (f['kind']) {
        'bug' => 'Bug',
        'workflow' => 'Workflow',
        _ => 'Improvement',
      };
      final project = '${f['project'] ?? ''}'.trim();
      return ListTile(
        key: ValueKey('mention-feedback-${f['id']}'),
        dense: true,
        selected: i == selected,
        selectedTileColor: p.subtle,
        visualDensity: VisualDensity.compact,
        leading: Icon(
          done ? Icons.check_circle_outline : Icons.feedback_outlined,
          size: 18,
          color: done ? p.success : p.muted,
        ),
        minLeadingWidth: 20,
        title: Text(
          '${f['title']}',
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(fontSize: 13, color: p.foreground),
        ),
        subtitle: Text(
          [
            'Feedback #${f['id']}',
            kind,
            if (project.isNotEmpty) project,
            if (done) 'Done',
          ].join(' · '),
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(fontSize: 11.5, color: p.muted),
        ),
        onTap: () => onPick(h),
      );
    }
    final dir = h['dir'] == true;
    final path = '${h['path']}';
    final trimmed = dir ? path.substring(0, path.length - 1) : path;
    final cut = trimmed.lastIndexOf('/');
    final name = cut < 0 ? trimmed : trimmed.substring(cut + 1);
    final parent = cut < 0 ? '' : trimmed.substring(0, cut);
    return ListTile(
      key: ValueKey('mention-$path'),
      dense: true,
      selected: i == selected,
      selectedTileColor: p.subtle,
      visualDensity: VisualDensity.compact,
      leading: Icon(fileIcon(name, dir: dir), size: 18, color: p.muted),
      minLeadingWidth: 20,
      title: Text(
        dir ? '$name/' : name,
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: TextStyle(
          fontFamily: kAgentsMono,
          fontSize: 13,
          color: p.foreground,
        ),
      ),
      subtitle: parent.isEmpty
          ? null
          : Text(
              tailPath(parent, 48),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 11.5, color: p.muted),
            ),
      onTap: () => onPick(h),
    );
  }
}
