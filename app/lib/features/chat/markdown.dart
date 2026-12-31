// A small Markdown renderer for agent messages (no package dependency).
//
// Supports headings, paragraphs, bold, italic, strikethrough, inline code, fenced code blocks
// (monospace, horizontally scrollable, with a copy button), bullet and numbered lists with
// nesting and task boxes, links, block quotes, horizontal rules, simple pipe tables and a
// leading front-matter block (shown as a small key/value card). It is written for
// streaming input: an unterminated code fence renders as an open code block and unmatched inline
// markers render as plain text, so every partial message still draws.

import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';

// ---------------------------------------------------------------------------------------------
// Block model and parser

sealed class MdBlock {
  const MdBlock();
}

class MdHeading extends MdBlock {
  const MdHeading(this.level, this.text);
  final int level;
  final String text;
}

class MdParagraph extends MdBlock {
  const MdParagraph(this.text);
  final String text;
}

class MdCodeBlock extends MdBlock {
  const MdCodeBlock(this.language, this.code, {required this.closed});
  final String language;
  final String code;

  /// False while the closing fence has not arrived yet (streaming).
  final bool closed;
}

class MdListItem {
  const MdListItem({
    required this.depth,
    required this.ordered,
    required this.number,
    required this.text,
    this.checked,
  });
  final int depth;
  final bool ordered;
  final int number;
  final String text;

  /// A task item's box (`- [ ]` / `- [x]`), or null for a plain item.
  final bool? checked;
}

class MdList extends MdBlock {
  const MdList(this.items);
  final List<MdListItem> items;
}

class MdQuote extends MdBlock {
  const MdQuote(this.children);
  final List<MdBlock> children;
}

class MdRule extends MdBlock {
  const MdRule();
}

class MdTable extends MdBlock {
  const MdTable(this.rows);
  final List<List<String>> rows;
}

/// A file's leading `---` block (YAML front matter), as its lines.
class MdFrontMatter extends MdBlock {
  const MdFrontMatter(this.lines);
  final List<String> lines;
}

/// The document's headings as (block index, level, text), for an outline.
List<(int, int, String)> markdownOutline(List<MdBlock> blocks) => [
  for (final (i, b) in blocks.indexed)
    if (b is MdHeading) (i, b.level, b.text),
];

/// Whether [text] reads as the path of a Markdown file (inline code an agent wrote).
bool isMarkdownPath(String text) => RegExp(
  r'^[^\s`]+\.(md|markdown)$',
  caseSensitive: false,
).hasMatch(text.trim());

/// Inline code that reads as a file or folder path: `/etc/hosts`, `~/notes`, `./run.sh`,
/// `lib/main.dart:42`. URLs, commands with spaces and bare words are not paths.
bool looksLikePath(String text) {
  final t = text.trim();
  if (t.length < 2 ||
      t.contains('://') ||
      RegExp(r'''[\s`'"<>|;*?$(){}]''').hasMatch(t)) {
    return false;
  }
  if (t == '~' || t == '/') return false;
  return RegExp(
    r'^(?:~|\.{1,2})?/[\w.@+\-~/]*$|^[\w.@+\-]+(?:/[\w.@+\-]+)+/?(?::\d+(?::\d+)?)?$',
  ).hasMatch(t.replaceFirst(RegExp(r':\d+(?::\d+)?$'), ''));
}

final _fenceRe = RegExp(r'^ {0,3}(`{3,}|~{3,})\s*([^\s`]*)');
final _headingRe = RegExp(r'^ {0,3}(#{1,6})(?:\s+(.*?))?\s*#*\s*$');
final _ruleRe = RegExp(r'^ {0,3}([-*_])(?:\s*\1){2,}\s*$');
final _listRe = RegExp(r'^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$');
final _quoteRe = RegExp(r'^ {0,3}>\s?(.*)$');

bool _isTableLine(String l) {
  final t = l.trim();
  return t.startsWith('|') && t.indexOf('|', 1) > 0;
}

bool _startsBlock(String line) =>
    _fenceRe.hasMatch(line) ||
    _headingRe.hasMatch(line) ||
    _ruleRe.hasMatch(line) ||
    _listRe.hasMatch(line) ||
    _quoteRe.hasMatch(line) ||
    _isTableLine(line);

/// Parses Markdown into blocks. Never throws; partial input is allowed.
List<MdBlock> parseMarkdown(String source) {
  final lines = source.replaceAll('\r\n', '\n').split('\n');
  final blocks = <MdBlock>[];
  var i = 0;
  // Front matter: a first line of exactly --- closed by another within 60 lines.
  if (lines.isNotEmpty && lines.first.trim() == '---') {
    final end = lines.indexWhere((l) => l.trim() == '---', 1);
    if (end > 0 && end <= 60) {
      blocks.add(MdFrontMatter(lines.sublist(1, end)));
      i = end + 1;
    }
  }
  while (i < lines.length) {
    final line = lines[i];
    if (line.trim().isEmpty) {
      i++;
      continue;
    }
    final fence = _fenceRe.firstMatch(line);
    if (fence != null) {
      final marker = fence.group(1)!;
      final lang = fence.group(2) ?? '';
      final body = <String>[];
      var closed = false;
      i++;
      while (i < lines.length) {
        final t = lines[i].trim();
        if (t.length >= marker.length &&
            t.startsWith(marker) &&
            t.replaceAll(marker[0], '').isEmpty) {
          closed = true;
          i++;
          break;
        }
        body.add(lines[i]);
        i++;
      }
      blocks.add(MdCodeBlock(lang, body.join('\n'), closed: closed));
      continue;
    }
    final heading = _headingRe.firstMatch(line);
    if (heading != null) {
      blocks.add(MdHeading(heading.group(1)!.length, heading.group(2) ?? ''));
      i++;
      continue;
    }
    if (_ruleRe.hasMatch(line)) {
      blocks.add(const MdRule());
      i++;
      continue;
    }
    if (_quoteRe.hasMatch(line)) {
      final inner = <String>[];
      while (i < lines.length && lines[i].trim().isNotEmpty) {
        final q = _quoteRe.firstMatch(lines[i]);
        // Lazy continuation: a plain line continues the quote's paragraph.
        if (q == null && _startsBlock(lines[i])) break;
        inner.add(q?.group(1) ?? lines[i]);
        i++;
      }
      blocks.add(MdQuote(parseMarkdown(inner.join('\n'))));
      continue;
    }
    if (_isTableLine(line)) {
      final rows = <List<String>>[];
      while (i < lines.length && _isTableLine(lines[i])) {
        var t = lines[i].trim();
        t = t.substring(1);
        if (t.endsWith('|')) t = t.substring(0, t.length - 1);
        final cells = t.split('|').map((c) => c.trim()).toList();
        final separator = cells.every(
          (c) => RegExp(r'^:?-{1,}:?$').hasMatch(c),
        );
        if (!separator) rows.add(cells);
        i++;
      }
      blocks.add(MdTable(rows));
      continue;
    }
    if (_listRe.hasMatch(line)) {
      final items = <MdListItem>[];
      final indents = <int>[];
      while (i < lines.length) {
        final l = lines[i];
        final m = _listRe.firstMatch(l);
        if (m != null) {
          final indent = m.group(1)!.replaceAll('\t', '    ').length;
          while (indents.isNotEmpty && indents.last > indent) {
            indents.removeLast();
          }
          if (indents.isEmpty || indents.last < indent) indents.add(indent);
          final marker = m.group(2)!;
          final ordered = !'-*+'.contains(marker);
          var text = m.group(3)!;
          final task = RegExp(r'^\[([ xX])\]\s+').firstMatch(text);
          if (task != null) text = text.substring(task.end);
          items.add(
            MdListItem(
              depth: (indents.length - 1).clamp(0, 6),
              ordered: ordered,
              number: ordered
                  ? int.tryParse(marker.substring(0, marker.length - 1)) ?? 1
                  : 0,
              text: text,
              checked: task == null ? null : task.group(1) != ' ',
            ),
          );
          i++;
          continue;
        }
        if (l.trim().isEmpty) {
          // A blank line keeps the list open only if another item follows.
          var j = i + 1;
          while (j < lines.length && lines[j].trim().isEmpty) {
            j++;
          }
          if (j < lines.length && _listRe.hasMatch(lines[j])) {
            i = j;
            continue;
          }
          break;
        }
        if (_startsBlock(l)) break;
        // Continuation line of the previous item.
        final last = items.removeLast();
        items.add(
          MdListItem(
            depth: last.depth,
            ordered: last.ordered,
            number: last.number,
            text: '${last.text} ${l.trim()}',
            checked: last.checked,
          ),
        );
        i++;
      }
      blocks.add(MdList(items));
      continue;
    }
    // Paragraph.
    final buf = StringBuffer();
    while (i < lines.length &&
        lines[i].trim().isNotEmpty &&
        (buf.isEmpty || !_startsBlock(lines[i]))) {
      final l = lines[i];
      if (buf.isNotEmpty) buf.write(' ');
      if (l.endsWith('  ') || l.endsWith('\\')) {
        buf.write(l.trimLeft().replaceFirst(RegExp(r'(\s{2,}|\\)$'), ''));
        buf.write('\n');
      } else {
        buf.write(l.trim());
      }
      i++;
    }
    blocks.add(MdParagraph(buf.toString().replaceAll('\n ', '\n')));
  }
  return blocks;
}

// ---------------------------------------------------------------------------------------------
// Inline parser

/// One inline run with its formatting.
class MdInline {
  const MdInline(
    this.text, {
    this.bold = false,
    this.italic = false,
    this.strike = false,
    this.code = false,
    this.link,
  });
  final String text;
  final bool bold;
  final bool italic;
  final bool strike;
  final bool code;
  final String? link;
}

bool _isWordChar(String c) => RegExp(r'[A-Za-z0-9]').hasMatch(c);

/// Splits [text] into formatted runs. Unmatched markers stay literal.
List<MdInline> parseInline(
  String text, {
  bool bold = false,
  bool italic = false,
  bool strike = false,
  String? link,
}) {
  final out = <MdInline>[];
  final buf = StringBuffer();
  void flush() {
    if (buf.isEmpty) return;
    out.add(
      MdInline(
        buf.toString(),
        bold: bold,
        italic: italic,
        strike: strike,
        link: link,
      ),
    );
    buf.clear();
  }

  var i = 0;
  while (i < text.length) {
    final c = text[i];
    final prev = i > 0 ? text[i - 1] : ' ';
    // Escapes.
    if (c == '\\' && i + 1 < text.length) {
      final n = text[i + 1];
      if (r'\`*_{}[]()#+-.!|~<>'.contains(n)) {
        buf.write(n);
        i += 2;
        continue;
      }
    }
    // Code spans.
    if (c == '`') {
      var n = 0;
      while (i + n < text.length && text[i + n] == '`') {
        n++;
      }
      final fence = '`' * n;
      var j = text.indexOf(fence, i + n);
      while (j >= 0 && j + n < text.length && text[j + n] == '`') {
        j = text.indexOf(fence, j + n + 1);
      }
      if (j >= i + n) {
        flush();
        var code = text.substring(i + n, j);
        if (code.length > 2 && code.startsWith(' ') && code.endsWith(' ')) {
          code = code.substring(1, code.length - 1);
        }
        out.add(MdInline(code, code: true, link: link));
        i = j + n;
        continue;
      }
      buf.write(fence);
      i += n;
      continue;
    }
    // Bold / strikethrough (double markers).
    if (i + 1 < text.length &&
        (c == '*' || c == '_' || c == '~') &&
        text[i + 1] == c) {
      final marker = '$c$c';
      final canOpen =
          i + 2 < text.length &&
          text[i + 2] != ' ' &&
          (c != '_' || !_isWordChar(prev));
      if (canOpen) {
        final j = text.indexOf(marker, i + 2);
        if (j > i + 2 && text[j - 1] != ' ') {
          flush();
          out.addAll(
            parseInline(
              text.substring(i + 2, j),
              bold: bold || c != '~',
              italic: italic,
              strike: strike || c == '~',
              link: link,
            ),
          );
          i = j + 2;
          continue;
        }
      }
      buf.write(marker);
      i += 2;
      continue;
    }
    // Italic (single markers).
    if (c == '*' || c == '_') {
      final canOpen =
          i + 1 < text.length &&
          text[i + 1] != ' ' &&
          (c != '_' || !_isWordChar(prev));
      if (canOpen) {
        var j = i + 1;
        while (true) {
          j = text.indexOf(c, j);
          if (j < 0) break;
          final doubled = j + 1 < text.length && text[j + 1] == c;
          final after = j + 1 < text.length ? text[j + 1] : ' ';
          if (!doubled &&
              text[j - 1] != ' ' &&
              (c != '_' || !_isWordChar(after))) {
            break;
          }
          j += doubled ? 2 : 1;
        }
        if (j > i + 1) {
          flush();
          out.addAll(
            parseInline(
              text.substring(i + 1, j),
              bold: bold,
              italic: true,
              strike: strike,
              link: link,
            ),
          );
          i = j + 1;
          continue;
        }
      }
      buf.write(c);
      i++;
      continue;
    }
    // Links: [label](url).
    if (c == '[' && link == null) {
      final close = _matchBracket(text, i);
      if (close > 0 && close + 1 < text.length && text[close + 1] == '(') {
        final end = text.indexOf(')', close + 2);
        if (end > 0) {
          final url = text.substring(close + 2, end).trim().split(' ').first;
          flush();
          out.addAll(
            parseInline(
              text.substring(i + 1, close),
              bold: bold,
              italic: italic,
              strike: strike,
              link: url,
            ),
          );
          i = end + 1;
          continue;
        }
      }
    }
    // Autolinks: <https://...>.
    if (c == '<' && link == null) {
      final end = text.indexOf('>', i + 1);
      if (end > 0) {
        final inner = text.substring(i + 1, end);
        if (RegExp(r'^https?://\S+$').hasMatch(inner)) {
          flush();
          out.add(MdInline(inner, bold: bold, italic: italic, link: inner));
          i = end + 1;
          continue;
        }
      }
    }
    // Bare URLs.
    if (c == 'h' &&
        link == null &&
        (i == 0 || ' \n(\t'.contains(prev)) &&
        (text.startsWith('http://', i) || text.startsWith('https://', i))) {
      var end = i;
      while (end < text.length && !' \n\t<>'.contains(text[end])) {
        end++;
      }
      while (end > i && '.,;:!?)\'"'.contains(text[end - 1])) {
        end--;
      }
      final url = text.substring(i, end);
      if (url.length > 8) {
        flush();
        out.add(MdInline(url, bold: bold, italic: italic, link: url));
        i = end;
        continue;
      }
    }
    buf.write(c);
    i++;
  }
  flush();
  return out;
}

int _matchBracket(String text, int open) {
  var depth = 0;
  for (var i = open; i < text.length; i++) {
    final c = text[i];
    if (c == '\\') {
      i++;
      continue;
    }
    if (c == '[') depth++;
    if (c == ']') {
      depth--;
      if (depth == 0) return i;
    }
  }
  return -1;
}

/// Whether [source] contains Markdown formatting (blocks like headings, lists,
/// quotes, tables, rules or code fences, or inline markers like `**bold**`,
/// `*italic*`, `` `code` ``, `~~strike~~`, or `[label](url)`). Plain prose
/// (including multi-line text, `#24`, `foo_bar_baz`, or `2 * 3 * 4`) returns false.
bool looksLikeMarkdown(String source) {
  if (source.trim().isEmpty) return false;
  final blocks = parseMarkdown(source);
  for (final b in blocks) {
    if (b is! MdParagraph) return true;
    for (final run in parseInline(b.text)) {
      if (run.bold ||
          run.italic ||
          run.strike ||
          run.code ||
          (run.link != null && run.text != run.link)) {
        return true;
      }
    }
  }
  return false;
}

/// Compact inline-styled preview for short 1–2 line surfaces (queued prompts,
/// answered-question summaries) so Markdown prompts never show raw `**` or `#`.
InlineSpan markdownPreviewSpan(
  String source,
  TextStyle base,
  AgentsPalette p,
) {
  final lines = <String>[];
  for (final raw in source.replaceAll('\r\n', '\n').split('\n')) {
    final t = raw.trim();
    if (t.isEmpty || _fenceRe.hasMatch(t) || _ruleRe.hasMatch(t)) continue;
    var clean = t;
    final h = _headingRe.firstMatch(clean);
    if (h != null) {
      clean = (h.group(2) ?? '').trim();
    } else if (_quoteRe.hasMatch(clean)) {
      clean = (_quoteRe.firstMatch(clean)?.group(1) ?? '').trim();
    } else if (_listRe.hasMatch(clean)) {
      clean = (_listRe.firstMatch(clean)?.group(3) ?? '').trim();
      clean = clean.replaceFirst(RegExp(r'^\[([ xX])\]\s+'), '');
    }
    if (clean.isNotEmpty) lines.add(clean);
  }
  final flat = lines.join(' ');
  final spans = <InlineSpan>[];
  for (final run in parseInline(flat)) {
    var style = base;
    if (run.bold) style = style.copyWith(fontWeight: FontWeight.w700);
    if (run.italic) style = style.copyWith(fontStyle: FontStyle.italic);
    if (run.strike) {
      style = style.copyWith(decoration: TextDecoration.lineThrough);
    }
    if (run.code) {
      style = style.copyWith(
        fontFamily: kAgentsMono,
        fontSize: (base.fontSize ?? 13) * 0.9,
        backgroundColor: (base.color ?? p.foreground).withValues(
          alpha: p.dark ? 0.14 : 0.08,
        ),
      );
    }
    if (run.link != null) {
      style = style.copyWith(
        color: p.primary,
        decoration: TextDecoration.underline,
      );
    }
    spans.add(TextSpan(text: run.text, style: style));
  }
  return TextSpan(style: base, children: spans);
}

// ---------------------------------------------------------------------------------------------
// Widget

/// Renders Markdown with T3-like typography.
class MarkdownView extends StatefulWidget {
  const MarkdownView({
    super.key,
    required this.data,
    this.onLinkTap,
    this.baseStyle,
    this.selectable = true,
    this.shrinkWrap = false,
    this.headingKey,
    this.onPathTap,
    this.anyPath = false,
  });

  final String data;

  /// Inline code naming any file or folder (not only Markdown) is tappable too.
  final bool anyPath;

  /// Keeps short content compact instead of stretching to the maximum width
  /// (for right-aligned user prompt bubbles).
  final bool shrinkWrap;

  /// A key for the heading at a block index, so an outline can scroll to it.
  final GlobalKey Function(int index)? headingKey;

  /// Called when inline code that names a Markdown file is tapped (opens it in the viewer).
  final ValueChanged<String>? onPathTap;

  /// Called with the URL of a tapped link; by default the URL is copied to the clipboard.
  final ValueChanged<String>? onLinkTap;
  final TextStyle? baseStyle;
  final bool selectable;

  @override
  State<MarkdownView> createState() => _MarkdownViewState();
}

class _MarkdownViewState extends State<MarkdownView> {
  /// One recognizer per link, reused in order across builds: a new one each build would drop
  /// a tap that is under way when the chat rebuilds (it does while a chat loads or streams).
  final _recognizers = <TapGestureRecognizer>[];
  int _usedRecognizers = 0;
  String? _parsedFor;
  List<MdBlock> _blocks = const [];

  @override
  void dispose() {
    _disposeRecognizers();
    super.dispose();
  }

  void _disposeRecognizers() {
    for (final r in _recognizers) {
      r.dispose();
    }
    _recognizers.clear();
  }

  void _openLink(String url) {
    if (widget.onLinkTap != null) {
      widget.onLinkTap!(url);
      return;
    }
    Clipboard.setData(ClipboardData(text: url));
    ScaffoldMessenger.maybeOf(context)
        ?.showSnackBar(SnackBar(content: Text('Link copied: $url')));
  }

  TextStyle _base(AgentsPalette p) =>
      widget.baseStyle ??
      TextStyle(fontSize: 15, height: 1.5, color: p.foreground);

  List<InlineSpan> _spans(String text, TextStyle base, AgentsPalette p) {
    return [for (final run in parseInline(text)) _span(run, base, p)];
  }

  InlineSpan _span(MdInline run, TextStyle base, AgentsPalette p) {
    var style = base;
    if (run.bold) style = style.copyWith(fontWeight: FontWeight.w700);
    if (run.italic) style = style.copyWith(fontStyle: FontStyle.italic);
    if (run.strike) {
      style = style.copyWith(decoration: TextDecoration.lineThrough);
    }
    if (run.code) {
      style = style.copyWith(
        fontFamily: kAgentsMono,
        fontSize: (base.fontSize ?? 15) * 0.86,
        // Keep inline code background translucent so SelectionArea's selection
        // highlight (painted behind TextSpan backgrounds) remains visible.
        backgroundColor: (base.color ?? p.foreground).withValues(
          alpha: p.dark ? 0.12 : 0.08,
        ),
      );
    }
    TapGestureRecognizer? recognizer;
    if (run.link == null &&
        run.code &&
        widget.onPathTap != null &&
        (isMarkdownPath(run.text) ||
            (widget.anyPath && looksLikePath(run.text)))) {
      style = style.copyWith(
        color: p.primary,
        decoration: TextDecoration.underline,
        decorationColor: p.primary.withValues(alpha: 0.4),
      );
      final path = run.text.trim();
      if (_usedRecognizers == _recognizers.length) {
        _recognizers.add(TapGestureRecognizer());
      }
      recognizer = _recognizers[_usedRecognizers++]
        ..onTap = () => widget.onPathTap!(path);
    } else if (run.link != null) {
      style = style.copyWith(
        color: p.primary,
        decoration: TextDecoration.underline,
        decorationColor: p.primary.withValues(alpha: 0.4),
      );
      final url = run.link!;
      if (_usedRecognizers == _recognizers.length) {
        _recognizers.add(TapGestureRecognizer());
      }
      recognizer = _recognizers[_usedRecognizers++]
        ..onTap = () => _openLink(url);
    }
    return TextSpan(text: run.text, style: style, recognizer: recognizer);
  }

  Widget _rich(List<InlineSpan> spans) => Text.rich(TextSpan(children: spans));

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    if (_parsedFor != widget.data) {
      _blocks = parseMarkdown(widget.data);
      _parsedFor = widget.data;
    }
    _usedRecognizers = 0;
    final base = _base(p);
    final children = <Widget>[];
    for (var i = 0; i < _blocks.length; i++) {
      if (i > 0) children.add(const SizedBox(height: 10));
      children.add(_block(_blocks[i], i, base, p));
    }
    while (_recognizers.length > _usedRecognizers) {
      _recognizers.removeLast().dispose();
    }
    final column = Column(
      crossAxisAlignment: widget.shrinkWrap
          ? CrossAxisAlignment.start
          : CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: children,
    );
    return widget.selectable ? SelectionArea(child: column) : column;
  }

  Widget _block(MdBlock block, int index, TextStyle base, AgentsPalette p) {
    switch (block) {
      case MdHeading(:final level, :final text):
        final size = widget.shrinkWrap
            ? switch (level) {
                1 => 19.0,
                2 => 17.5,
                3 => 16.0,
                _ => 15.0,
              }
            : switch (level) {
                1 => 22.0,
                2 => 19.0,
                3 => 17.0,
                _ => 15.0,
              };
        return Padding(
          key: widget.headingKey?.call(index),
          padding: EdgeInsets.only(top: level <= 2 ? 6 : 2),
          child: _rich(
            _spans(
              text,
              base.copyWith(
                fontSize: size,
                fontWeight: FontWeight.w700,
                height: 1.3,
              ),
              p,
            ),
          ),
        );
      case MdParagraph(:final text):
        return _rich(_spans(text, base, p));
      case MdCodeBlock():
        return MarkdownCodeBlock(
          key: ValueKey('md-code-$index'),
          block: block,
          index: index,
        );
      case MdList(:final items):
        return Column(
          crossAxisAlignment: widget.shrinkWrap
              ? CrossAxisAlignment.start
              : CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: [
            for (final item in items)
              Padding(
                padding: EdgeInsets.only(left: item.depth * 18.0, bottom: 4),
                child: Row(
                  mainAxisSize: widget.shrinkWrap
                      ? MainAxisSize.min
                      : MainAxisSize.max,
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    if (item.checked != null)
                      Padding(
                        padding: const EdgeInsets.only(right: 6, top: 2),
                        child: Icon(
                          item.checked!
                              ? Icons.check_box
                              : Icons.check_box_outline_blank,
                          size: (base.fontSize ?? 15) + 2,
                          color: item.checked! ? p.primary : p.muted,
                        ),
                      )
                    else
                      SizedBox(
                        width: item.ordered ? 26 : 18,
                        child: Text(
                          item.ordered ? '${item.number}.' : '•',
                          style: base.copyWith(
                            color: p.muted,
                            fontFeatures: const [FontFeature.tabularFigures()],
                          ),
                        ),
                      ),
                    if (widget.shrinkWrap)
                      Flexible(
                        child: _rich(
                          _spans(
                            item.text,
                            item.checked == true
                                ? base.copyWith(color: p.muted)
                                : base,
                            p,
                          ),
                        ),
                      )
                    else
                      Expanded(
                        child: _rich(
                          _spans(
                            item.text,
                            item.checked == true
                                ? base.copyWith(color: p.muted)
                                : base,
                            p,
                          ),
                        ),
                      ),
                  ],
                ),
              ),
          ],
        );
      case MdQuote(:final children):
        return Container(
          padding: const EdgeInsets.fromLTRB(12, 6, 8, 6),
          decoration: BoxDecoration(
            color: p.subtle.withValues(alpha: 0.5),
            border: Border(left: BorderSide(color: p.border, width: 3)),
          ),
          child: Column(
            crossAxisAlignment: widget.shrinkWrap
                ? CrossAxisAlignment.start
                : CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              for (var j = 0; j < children.length; j++) ...[
                if (j > 0) const SizedBox(height: 8),
                _block(
                  children[j],
                  index * 100 + j,
                  base.copyWith(color: p.muted),
                  p,
                ),
              ],
            ],
          ),
        );
      case MdRule():
        return Container(height: 1, color: p.border);
      case MdFrontMatter(:final lines):
        return Container(
          key: const ValueKey('md-front-matter'),
          padding: const EdgeInsets.fromLTRB(12, 8, 12, 8),
          decoration: BoxDecoration(
            color: p.subtle.withValues(alpha: 0.5),
            borderRadius: BorderRadius.circular(8),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              for (final l in lines.where((l) => l.trim().isNotEmpty))
                Text.rich(
                  TextSpan(
                    children: [
                      if (l.contains(':')) ...[
                        TextSpan(
                          text: l.substring(0, l.indexOf(':') + 1),
                          style: TextStyle(color: p.muted),
                        ),
                        TextSpan(text: l.substring(l.indexOf(':') + 1)),
                      ] else
                        TextSpan(text: l),
                    ],
                  ),
                  style: base.copyWith(
                    fontFamily: kAgentsMono,
                    fontSize: (base.fontSize ?? 15) * 0.82,
                  ),
                ),
            ],
          ),
        );
      case MdTable(:final rows):
        if (rows.isEmpty) return const SizedBox.shrink();
        final cols = rows.map((r) => r.length).reduce((a, b) => a > b ? a : b);
        return SingleChildScrollView(
          scrollDirection: Axis.horizontal,
          child: Table(
            defaultColumnWidth: const IntrinsicColumnWidth(),
            border: TableBorder.all(color: p.border),
            children: [
              for (var r = 0; r < rows.length; r++)
                TableRow(
                  decoration: r == 0 ? BoxDecoration(color: p.subtle) : null,
                  children: [
                    for (var c = 0; c < cols; c++)
                      Padding(
                        padding: const EdgeInsets.symmetric(
                          horizontal: 10,
                          vertical: 6,
                        ),
                        child: _rich(
                          _spans(
                            c < rows[r].length ? rows[r][c] : '',
                            base.copyWith(
                              fontSize: 14,
                              fontWeight: r == 0 ? FontWeight.w700 : null,
                            ),
                            p,
                          ),
                        ),
                      ),
                  ],
                ),
            ],
          ),
        );
    }
  }
}

/// A fenced code block: monospace, horizontally scrollable, with a copy button.
class MarkdownCodeBlock extends StatelessWidget {
  const MarkdownCodeBlock({super.key, required this.block, this.index = 0});

  final MdCodeBlock block;
  final int index;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Container(
      decoration: BoxDecoration(
        color: p.codeBg,
        borderRadius: BorderRadius.circular(12),
        border: Border.all(color: p.border),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(12, 2, 2, 0),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    block.language.isEmpty ? 'code' : block.language,
                    style: TextStyle(fontSize: 11, color: p.muted),
                  ),
                ),
                IconButton(
                  key: ValueKey('md-code-copy-$index'),
                  tooltip: 'Copy code',
                  visualDensity: VisualDensity.compact,
                  iconSize: 16,
                  icon: Icon(Icons.copy_outlined, color: p.muted),
                  onPressed: () {
                    Clipboard.setData(ClipboardData(text: block.code));
                    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
                      const SnackBar(content: Text('Code copied')),
                    );
                  },
                ),
              ],
            ),
          ),
          SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            padding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
            child: Text(
              block.code,
              softWrap: false,
              style: TextStyle(
                fontFamily: kAgentsMono,
                fontSize: 12.5,
                height: 1.45,
                color: p.foreground,
              ),
            ),
          ),
        ],
      ),
    );
  }
}
