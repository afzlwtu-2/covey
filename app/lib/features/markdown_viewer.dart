// A full-screen Markdown viewer shared by agent chats, the file manager and the Agent Hub: rendered by default, Source on a tap, an outline that jumps to headings, copy and reload.
import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'chat/agents_style.dart';
import 'chat/markdown.dart';

/// What a viewer loads: the file's text and whether it was cut short.
typedef MarkdownText = ({String text, bool truncated});

/// Opens [load]'s Markdown in a full-screen viewer.
Future<void> openMarkdownViewer(
  BuildContext context, {
  required String title,
  String subtitle = '',
  required Future<MarkdownText> Function() load,
  ValueChanged<String>? onOpenPath,
}) => Navigator.of(context).push(
  MaterialPageRoute<void>(
    builder: (_) => MarkdownViewerScreen(
      title: title,
      subtitle: subtitle,
      load: load,
      onOpenPath: onOpenPath,
    ),
  ),
);

/// A folder for a subtitle that keeps its last two folders visible: `…/mine/covey`.
String markdownFolderLabel(String folder) {
  final parts = folder.split('/').where((s) => s.isNotEmpty).toList();
  if (parts.length <= 2) return folder;
  return '…/${parts.sublist(parts.length - 2).join('/')}';
}

/// Whether a file name is a Markdown file the viewer renders.
bool isMarkdownName(String name) =>
    RegExp(r'\.(md|markdown)$', caseSensitive: false).hasMatch(name);

class MarkdownViewerScreen extends StatefulWidget {
  const MarkdownViewerScreen({
    super.key,
    required this.title,
    this.subtitle = '',
    required this.load,
    this.onOpenPath,
    this.embedded = false,
  });

  /// Shown inside another screen's pane: no back button.
  final bool embedded;

  /// Usually the file's name.
  final String title;

  /// Where it lives (folder, device), shown under the title.
  final String subtitle;
  final Future<MarkdownText> Function() load;

  /// Opens another Markdown file named in this one (inline code such as `guides/x.md`).
  final ValueChanged<String>? onOpenPath;

  @override
  State<MarkdownViewerScreen> createState() => _MarkdownViewerScreenState();
}

class _MarkdownViewerScreenState extends State<MarkdownViewerScreen> {
  MarkdownText? _doc;
  Object? _error;
  bool _source = false;
  final _keys = <int, GlobalKey>{};

  @override
  void initState() {
    super.initState();
    unawaited(_reload());
  }

  Future<void> _reload() async {
    try {
      final doc = await widget.load();
      if (!mounted) return;
      setState(() {
        _doc = doc;
        _error = null;
        _keys.clear();
      });
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _outline() async {
    final doc = _doc;
    if (doc == null) return;
    final heads = markdownOutline(parseMarkdown(doc.text));
    if (heads.isEmpty) {
      ScaffoldMessenger.maybeOf(context)
          ?.showSnackBar(const SnackBar(content: Text('No headings')));
      return;
    }
    final picked = await showModalBottomSheet<int>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (sheet) {
        final p = AgentsPalette.of(sheet);
        return SafeArea(
          child: ConstrainedBox(
            constraints: BoxConstraints(
              maxHeight: MediaQuery.sizeOf(sheet).height * 0.7,
            ),
            child: ListView(
              key: const ValueKey('md-outline'),
              shrinkWrap: true,
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
                  child: Text(
                    'Outline',
                    style: TextStyle(
                      fontSize: 17,
                      fontWeight: FontWeight.w700,
                      color: p.foreground,
                    ),
                  ),
                ),
                for (final (index, level, text) in heads)
                  InkWell(
                    onTap: () => Navigator.pop(sheet, index),
                    child: Padding(
                      padding: EdgeInsets.fromLTRB(
                        20.0 + (level - 1).clamp(0, 4) * 16,
                        10,
                        20,
                        10,
                      ),
                      child: Text(
                        text.replaceAll(RegExp(r'[*_`]'), ''),
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          fontSize: level <= 2 ? 15 : 14,
                          fontWeight: level <= 2
                              ? FontWeight.w600
                              : FontWeight.w400,
                          color: level <= 2 ? p.foreground : p.muted,
                        ),
                      ),
                    ),
                  ),
              ],
            ),
          ),
        );
      },
    );
    if (picked == null || !mounted) return;
    if (_source) setState(() => _source = false);
    await WidgetsBinding.instance.endOfFrame;
    final target = _keys[picked]?.currentContext;
    if (target != null && target.mounted) {
      await Scrollable.ensureVisible(
        target,
        duration: const Duration(milliseconds: 250),
        alignment: 0.05,
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final doc = _doc;
    final Widget body;
    if (_error != null && doc == null) {
      body = Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                agentsErrorText(_error!),
                textAlign: TextAlign.center,
                style: TextStyle(color: p.muted),
              ),
              const SizedBox(height: 12),
              FilledButton.tonal(
                onPressed: () => unawaited(_reload()),
                child: const Text('Try again'),
              ),
            ],
          ),
        ),
      );
    } else if (doc == null) {
      body = const Center(child: CircularProgressIndicator());
    } else {
      final content = _source
          ? SelectableText(
              doc.text,
              key: const ValueKey('md-source'),
              style: TextStyle(
                fontFamily: kAgentsMono,
                fontSize: 13,
                height: 1.5,
                color: p.foreground,
              ),
            )
          : MarkdownView(
              key: const ValueKey('md-rendered'),
              data: doc.text,
              headingKey: (i) => _keys.putIfAbsent(i, GlobalKey.new),
              onPathTap: widget.onOpenPath,
            );
      body = RefreshIndicator(
        onRefresh: _reload,
        child: SingleChildScrollView(
          physics: const AlwaysScrollableScrollPhysics(),
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 32),
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 820),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  content,
                  if (doc.truncated)
                    Padding(
                      padding: const EdgeInsets.only(top: 16),
                      child: Text(
                        'Shown up to the preview limit; the file is longer.',
                        style: TextStyle(fontSize: 12, color: p.muted),
                      ),
                    ),
                ],
              ),
            ),
          ),
        ),
      );
    }
    return Scaffold(
      appBar: AppBar(
        automaticallyImplyLeading: !widget.embedded,
        titleSpacing: widget.embedded ? 16 : 0,
        title: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              widget.title,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(fontSize: 16, fontWeight: FontWeight.w600),
            ),
            if (widget.subtitle.isNotEmpty)
              Text(
                widget.subtitle,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
          ],
        ),
        actions: [
          IconButton(
            key: const ValueKey('md-outline-button'),
            tooltip: 'Outline',
            icon: const Icon(Icons.toc),
            onPressed: doc == null ? null : () => unawaited(_outline()),
          ),
          IconButton(
            key: const ValueKey('md-source-toggle'),
            tooltip: _source ? 'Rendered' : 'Source',
            icon: Icon(_source ? Icons.article_outlined : Icons.code),
            onPressed: doc == null
                ? null
                : () => setState(() => _source = !_source),
          ),
          PopupMenuButton<String>(
            tooltip: 'More',
            onSelected: (v) async {
              if (v == 'copy' && doc != null) {
                await Clipboard.setData(ClipboardData(text: doc.text));
                if (context.mounted) {
                  ScaffoldMessenger.maybeOf(context)
                      ?.showSnackBar(const SnackBar(content: Text('Copied')));
                }
              } else if (v == 'reload') {
                await _reload();
              }
            },
            itemBuilder: (_) => const [
              PopupMenuItem(value: 'copy', child: Text('Copy all')),
              PopupMenuItem(value: 'reload', child: Text('Reload')),
            ],
          ),
        ],
      ),
      body: body,
    );
  }
}
