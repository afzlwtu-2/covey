// A full-screen Markdown viewer shared by agent chats, the file manager and the Agent Hub: rendered by default, Source on a tap, an outline that jumps to headings, copy and reload, and an editor where the caller can save (the Agent Hub's rules, memories and guides).
import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'chat/agents_style.dart';
import 'chat/chat_pair_editing.dart';
import 'chat/markdown.dart';
import '../core/ui_helpers.dart';

/// What a viewer loads: the file's text and whether it was cut short.
typedef MarkdownText = ({String text, bool truncated});

/// Opens [load]'s Markdown in a full-screen viewer.
Future<void> openMarkdownViewer(
  BuildContext context, {
  required String title,
  String subtitle = '',
  required Future<MarkdownText> Function() load,
  ValueChanged<String>? onOpenPath,
  Future<void> Function(String text)? onSave,
}) => Navigator.of(context).push(
  MaterialPageRoute<void>(
    builder: (_) => MarkdownViewerScreen(
      title: title,
      subtitle: subtitle,
      load: load,
      onOpenPath: onOpenPath,
      onSave: onSave,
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
    this.onSave,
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

  /// Saves edited text; when set (and the whole file loaded) the viewer offers Edit.
  final Future<void> Function(String text)? onSave;

  @override
  State<MarkdownViewerScreen> createState() => _MarkdownViewerScreenState();
}

class _MarkdownViewerScreenState extends State<MarkdownViewerScreen> {
  MarkdownText? _doc;
  Object? _error;
  bool _source = false;
  final _keys = <int, GlobalKey>{};

  /// The editor's text while editing; null when viewing.
  TextEditingController? _edit;
  bool _saving = false;

  @override
  void dispose() {
    _edit?.dispose();
    super.dispose();
  }

  bool get _dirty => _edit != null && _edit!.text != (_doc?.text ?? '');

  void _startEdit() {
    final doc = _doc;
    if (doc == null) return;
    setState(() => _edit = TextEditingController(text: doc.text));
  }

  Future<void> _stopEdit({bool ask = true}) async {
    if (ask && _dirty) {
      final drop = await showDialog<bool>(
        context: context,
        builder: (d) => AlertDialog(
          title: const Text('Discard your changes?'),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(d, false),
              child: const Text('Keep editing'),
            ),
            TextButton(
              key: const ValueKey('md-discard'),
              onPressed: () => Navigator.pop(d, true),
              child: const Text('Discard'),
            ),
          ],
        ),
      );
      if (drop != true || !mounted) return;
    }
    final c = _edit;
    setState(() => _edit = null);
    WidgetsBinding.instance.addPostFrameCallback((_) => c?.dispose());
  }

  Future<void> _save() async {
    final c = _edit;
    final save = widget.onSave;
    if (c == null || save == null || _saving) return;
    setState(() => _saving = true);
    try {
      await save(c.text);
      if (!mounted) return;
      setState(() => _saving = false);
      await _stopEdit(ask: false);
      await _reload();
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          const SnackBar(
            content: Text('Saved; the old text is kept in .rollback'),
          ),
        );
      }
    } catch (e) {
      if (!mounted) return;
      setState(() => _saving = false);
      ScaffoldMessenger.maybeOf(context)
          ?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
    }
  }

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
      body = const Center(child: LateProgress());
    } else if (_edit != null) {
      // SafeArea keeps the editor's border above the navigation bar.
      body = SafeArea(
        top: false,
        child: Padding(
          padding: const EdgeInsets.fromLTRB(12, 4, 12, 8),
          child: TextField(
            key: const ValueKey('md-editor'),
            controller: _edit,
            expands: true,
            maxLines: null,
            minLines: null,
            inputFormatters: const [ChatPairEditing()],
            autofocus: true,
            textAlignVertical: TextAlignVertical.top,
            keyboardType: TextInputType.multiline,
            style: TextStyle(
              fontFamily: kAgentsMono,
              fontSize: 13,
              height: 1.45,
              color: p.foreground,
            ),
            decoration: const InputDecoration(
              border: InputBorder.none,
              enabledBorder: InputBorder.none,
              focusedBorder: InputBorder.none,
              isCollapsed: true,
            ),
          ),
        ),
      );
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
    final scaffold = Scaffold(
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
        actions: _edit != null
            ? [
                TextButton(
                  key: const ValueKey('md-cancel'),
                  onPressed: _saving ? null : () => unawaited(_stopEdit()),
                  child: const Text('Cancel'),
                ),
                Padding(
                  padding: const EdgeInsets.only(right: 8),
                  child: FilledButton(
                    key: const ValueKey('md-save'),
                    onPressed: _saving ? null : () => unawaited(_save()),
                    child: Text(_saving ? 'Saving…' : 'Save'),
                  ),
                ),
              ]
            : [
                if (widget.onSave != null && doc != null && !doc.truncated)
                  IconButton(
                    key: const ValueKey('md-edit'),
                    tooltip: 'Edit',
                    icon: const Icon(Icons.edit_outlined),
                    onPressed: _startEdit,
                  ),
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
                        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
                          const SnackBar(content: Text('Copied')),
                        );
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
    if (_edit == null) return scaffold;
    return PopScope(
      canPop: !_dirty,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop) unawaited(_stopEdit());
      },
      child: scaffold,
    );
  }
}
