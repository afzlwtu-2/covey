// Unified diff rendering for edit tool calls: a file header per file with added/removed counts,
// hunk headers, and +/- lines tinted green and red, in monospace with horizontal scrolling.
// Modelled on the T3 Code review diff (apps/mobile/src/features/diffs) without its highlighter.

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';

enum DiffLineKind { add, remove, context, hunk, meta }

class DiffLine {
  const DiffLine(this.kind, this.text, {this.oldNo, this.newNo});
  final DiffLineKind kind;
  final String text;
  final int? oldNo;
  final int? newNo;
}

class DiffFile {
  DiffFile(this.path);
  String path;
  final lines = <DiffLine>[];
  int added = 0;
  int removed = 0;
}

final _hunkRe = RegExp(r'^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@');

String _stripPrefix(String p) {
  final t = p.split('\t').first.trim();
  if (t.startsWith('a/') || t.startsWith('b/')) return t.substring(2);
  return t;
}

/// Parses a unified diff (one or more files). Lines before any header form one unnamed file.
List<DiffFile> parseUnifiedDiff(String diff) {
  final files = <DiffFile>[];
  DiffFile? cur;
  var oldNo = 0;
  var newNo = 0;
  DiffFile ensure() => cur ??= (files..add(DiffFile(''))).last;
  for (final line in diff.replaceAll('\r\n', '\n').split('\n')) {
    if (line.startsWith('diff --git ')) {
      final parts = line.substring(11).split(' ');
      final next = DiffFile(parts.length > 1 ? _stripPrefix(parts.last) : '');
      files.add(next);
      cur = next;
      continue;
    }
    if (line.startsWith('--- ')) {
      final path = _stripPrefix(line.substring(4));
      final f = ensure();
      if (f.lines.isNotEmpty) {
        // A new file without a `diff --git` header.
        final next = DiffFile(path == '/dev/null' ? '' : path);
        files.add(next);
        cur = next;
      } else if (f.path.isEmpty && path != '/dev/null') {
        f.path = path;
      }
      continue;
    }
    if (line.startsWith('+++ ')) {
      final f = ensure();
      final path = _stripPrefix(line.substring(4));
      if (path != '/dev/null') f.path = path;
      continue;
    }
    if (line.startsWith('index ') ||
        line.startsWith('new file mode') ||
        line.startsWith('deleted file mode') ||
        line.startsWith('similarity index') ||
        line.startsWith('rename ')) {
      continue;
    }
    final f = ensure();
    final hunk = _hunkRe.firstMatch(line);
    if (hunk != null) {
      oldNo = int.parse(hunk.group(1)!);
      newNo = int.parse(hunk.group(2)!);
      f.lines.add(DiffLine(DiffLineKind.hunk, line));
      continue;
    }
    if (line.startsWith('+')) {
      f.lines.add(
        DiffLine(DiffLineKind.add, line.substring(1), newNo: newNo++),
      );
      f.added++;
    } else if (line.startsWith('-')) {
      f.lines.add(
        DiffLine(DiffLineKind.remove, line.substring(1), oldNo: oldNo++),
      );
      f.removed++;
    } else if (line.startsWith('\\')) {
      f.lines.add(DiffLine(DiffLineKind.meta, line));
    } else {
      if (line.isEmpty && f.lines.isEmpty) continue;
      f.lines.add(
        DiffLine(
          DiffLineKind.context,
          line.startsWith(' ') ? line.substring(1) : line,
          oldNo: oldNo++,
          newNo: newNo++,
        ),
      );
    }
  }
  for (final f in files) {
    while (f.lines.isNotEmpty &&
        f.lines.last.kind == DiffLineKind.context &&
        f.lines.last.text.isEmpty) {
      f.lines.removeLast();
    }
  }
  return files.where((f) => f.lines.isNotEmpty || f.path.isNotEmpty).toList();
}

class DiffView extends StatelessWidget {
  const DiffView({super.key, required this.diff, this.maxLines = 400});

  final String diff;
  final int maxLines;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final files = parseUnifiedDiff(diff);
    if (files.isEmpty) {
      return Text('No changes', style: TextStyle(color: p.muted));
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        for (var i = 0; i < files.length; i++) ...[
          if (i > 0) const SizedBox(height: 8),
          _DiffFileView(file: files[i], maxLines: maxLines),
        ],
      ],
    );
  }
}

class _DiffFileView extends StatelessWidget {
  const _DiffFileView({required this.file, required this.maxLines});

  final DiffFile file;
  final int maxLines;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final mono = TextStyle(
      fontFamily: kAgentsMono,
      fontSize: 12,
      height: 1.5,
      color: p.foreground,
    );
    final shown = file.lines.length > maxLines
        ? file.lines.sublist(0, maxLines)
        : file.lines;
    final gutter = TextStyle(
      fontFamily: kAgentsMono,
      fontSize: 11,
      height: 1.6,
      color: p.muted.withValues(alpha: 0.7),
    );
    return Container(
      clipBehavior: Clip.antiAlias,
      decoration: BoxDecoration(
        color: p.codeBg,
        borderRadius: BorderRadius.circular(12),
        border: Border.all(color: p.border),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Container(
            key: const ValueKey('agents-diff-file-header'),
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
            decoration: BoxDecoration(
              color: p.subtle.withValues(alpha: 0.6),
              border: Border(bottom: BorderSide(color: p.border)),
            ),
            child: Row(
              children: [
                Icon(Icons.description_outlined, size: 14, color: p.muted),
                const SizedBox(width: 6),
                Expanded(
                  child: Text(
                    file.path.isEmpty ? 'Changes' : file.path,
                    overflow: TextOverflow.ellipsis,
                    style: mono.copyWith(fontWeight: FontWeight.w600),
                  ),
                ),
                Text(
                  '+${file.added}',
                  style: mono.copyWith(color: p.diffAddFg, fontSize: 11),
                ),
                const SizedBox(width: 6),
                Text(
                  '−${file.removed}',
                  style: mono.copyWith(color: p.diffDelFg, fontSize: 11),
                ),
              ],
            ),
          ),
          SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: ConstrainedBox(
              constraints: BoxConstraints(
                minWidth: (MediaQuery.sizeOf(context).width - 64).clamp(
                  0,
                  double.infinity,
                ),
              ),
              child: IntrinsicWidth(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    for (final l in shown)
                      Container(
                        color: switch (l.kind) {
                          DiffLineKind.add => p.diffAddBg,
                          DiffLineKind.remove => p.diffDelBg,
                          DiffLineKind.hunk => p.subtle.withValues(alpha: 0.4),
                          _ => null,
                        },
                        padding: const EdgeInsets.only(right: 12),
                        child: Row(
                          children: [
                            SizedBox(
                              width: 36,
                              child: Text(
                                '${l.kind == DiffLineKind.add ? l.newNo ?? '' : l.oldNo ?? ''}',
                                textAlign: TextAlign.right,
                                style: gutter,
                              ),
                            ),
                            SizedBox(
                              width: 18,
                              child: Text(
                                switch (l.kind) {
                                  DiffLineKind.add => '+',
                                  DiffLineKind.remove => '-',
                                  _ => '',
                                },
                                textAlign: TextAlign.center,
                                style: mono.copyWith(
                                  color: l.kind == DiffLineKind.add
                                      ? p.diffAddFg
                                      : p.diffDelFg,
                                ),
                              ),
                            ),
                            Text(
                              l.text,
                              softWrap: false,
                              style: switch (l.kind) {
                                DiffLineKind.add => mono.copyWith(
                                  color: p.diffAddFg,
                                ),
                                DiffLineKind.remove => mono.copyWith(
                                  color: p.diffDelFg,
                                ),
                                DiffLineKind.hunk || DiffLineKind.meta =>
                                  mono.copyWith(color: p.muted),
                                DiffLineKind.context => mono,
                              },
                            ),
                          ],
                        ),
                      ),
                  ],
                ),
              ),
            ),
          ),
          if (file.lines.length > maxLines)
            Padding(
              padding: const EdgeInsets.all(8),
              child: Text(
                '${file.lines.length - maxLines} more lines not shown',
                style: TextStyle(fontSize: 11, color: p.muted),
              ),
            ),
        ],
      ),
    );
  }
}
