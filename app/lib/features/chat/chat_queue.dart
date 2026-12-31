/// Panels above a chat's composer: messages sent while the agent works that it has not read yet (edit, send now, delete), and the commands, shells and helpers still running.
library;

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'markdown.dart' show looksLikeMarkdown, markdownPreviewSpan;
import 'provider_mark.dart' show AlignedTimer;
import 'working_line.dart';

/// The chat's messages the agent has not read yet, oldest first.
List<Map<String, dynamic>> queuedItems(List<Map<String, dynamic>> items) => [
  for (final it in items)
    if (it['kind'] == 'user' && it['queued'] == true) it,
];

/// Tool calls and helpers still running, oldest first (background shells included).
List<Map<String, dynamic>> runningItems(List<Map<String, dynamic>> items) => [
  for (final it in items)
    if (it['kind'] == 'tool' &&
        ((it['tool'] as Map?)?['status'] == 'running' ||
            (it['agent'] as Map?)?['status'] == 'running'))
      it,
];

/// What a running item shows: a command's first line, else its title.
String runningLabel(Map<String, dynamic> it) {
  final tool = (it['tool'] as Map?) ?? const {};
  final input = '${tool['input'] ?? ''}'.trim();
  if (tool['kind'] == 'exec' && input.isNotEmpty) {
    return bareCommand(input).split('\n').first;
  }
  final title = '${tool['title'] ?? tool['name'] ?? 'Step'}';
  return input.isEmpty ? title : '$title · ${input.split('\n').first}';
}

String _elapsed(int since) {
  if (since <= 0) return '';
  final s = (DateTime.now().millisecondsSinceEpoch - since) ~/ 1000;
  if (s < 60) return '${s < 0 ? 0 : s}s';
  if (s < 3600) return '${s ~/ 60}m ${s % 60}s';
  return '${s ~/ 3600}h ${(s % 3600) ~/ 60}m';
}

/// Queued messages, like the CLIs show them under the transcript.
class QueuedMessages extends StatelessWidget {
  const QueuedMessages({
    super.key,
    required this.items,
    required this.onEdit,
    required this.onSendNow,
    required this.onRemove,
    this.nextStep = false,
  });

  final List<Map<String, dynamic>> items;

  /// The agent reads plain messages at its next tool result (Claude Code); others read them
  /// when the turn ends.
  final bool nextStep;
  final void Function(Map<String, dynamic> item) onEdit;
  final void Function(Map<String, dynamic> item) onSendNow;
  final void Function(Map<String, dynamic> item) onRemove;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Container(
      key: const ValueKey('chat-queued'),
      width: double.infinity,
      padding: const EdgeInsets.fromLTRB(16, 6, 6, 4),
      decoration: BoxDecoration(
        border: Border(top: BorderSide(color: p.border)),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(
            'Queued · the agent reads ${items.length == 1 ? 'it' : 'them'} '
            '${nextStep ? 'at its next step' : 'when this turn ends'}',
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(fontSize: 12, color: p.muted),
          ),
          for (final it in items) _row(p, it),
        ],
      ),
    );
  }

  Widget _row(AgentsPalette p, Map<String, dynamic> it) {
    final id = '${it['id']}';
    final files = (it['files'] as List?)?.length ?? 0;
    var text = '${it['text'] ?? ''}'.trim();
    if (text.isEmpty) text = '$files file${files == 1 ? '' : 's'}';
    return Row(
      key: ValueKey('queued-$id'),
      children: [
        Icon(Icons.schedule, size: 15, color: p.working),
        const SizedBox(width: 8),
        Expanded(
          child: looksLikeMarkdown(text)
              ? Text.rich(
                  markdownPreviewSpan(
                    text,
                    TextStyle(fontSize: 13, color: p.foreground),
                    p,
                  ),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                )
              : Text(
                  text,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 13, color: p.foreground),
                ),
        ),
        IconButton(
          key: ValueKey('queued-edit-$id'),
          tooltip: 'Edit (back to the text box)',
          visualDensity: VisualDensity.compact,
          iconSize: 18,
          onPressed: () => onEdit(it),
          icon: const Icon(Icons.edit_outlined),
        ),
        IconButton(
          key: ValueKey('queued-now-$id'),
          tooltip: 'Send now (stops the current step)',
          visualDensity: VisualDensity.compact,
          iconSize: 18,
          onPressed: () => onSendNow(it),
          icon: const Icon(Icons.keyboard_double_arrow_up),
        ),
        IconButton(
          key: ValueKey('queued-remove-$id'),
          tooltip: 'Delete',
          visualDensity: VisualDensity.compact,
          iconSize: 18,
          onPressed: () => onRemove(it),
          icon: const Icon(Icons.close),
        ),
      ],
    );
  }
}

/// The commands, shells and helpers still running, with how long each has run.
class RunningWork extends StatefulWidget {
  const RunningWork({
    super.key,
    required this.items,
    required this.icon,
    required this.onOpen,
    this.onStop,
  });

  final List<Map<String, dynamic>> items;
  final IconData Function(Map tool) icon;
  final void Function(String id) onOpen;

  /// Stops one background helper or shell; the turn and the others go on.
  final void Function(String task)? onStop;

  @override
  State<RunningWork> createState() => _RunningWorkState();
}

class _RunningWorkState extends State<RunningWork> {
  AlignedTimer? _clock;
  bool _open = false;

  @override
  void initState() {
    super.initState();
    _clock = AlignedTimer(const Duration(seconds: 1), () {
      if (mounted) setState(() {});
    });
  }

  @override
  void dispose() {
    _clock?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final items = widget.items;
    const shown = 3;
    final rows = _open ? items : items.take(shown).toList();
    final shells = items
        .where((it) => (it['tool'] as Map?)?['kind'] == 'exec')
        .length;
    final rest = items.length - shells;
    return Container(
      key: const ValueKey('chat-running'),
      width: double.infinity,
      padding: const EdgeInsets.fromLTRB(16, 6, 8, 4),
      decoration: BoxDecoration(
        border: Border(top: BorderSide(color: p.border)),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(
            [
              'Running',
              if (shells > 0) '$shells shell${shells == 1 ? '' : 's'}',
              if (rest > 0) '$rest other step${rest == 1 ? '' : 's'}',
            ].join(' · '),
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(fontSize: 12, color: p.muted),
          ),
          for (final it in rows) _row(p, it),
          if (items.length > shown)
            InkWell(
              key: const ValueKey('chat-running-more'),
              onTap: () => setState(() => _open = !_open),
              child: Padding(
                padding: const EdgeInsets.symmetric(vertical: 4),
                child: Text(
                  _open ? 'Show fewer' : 'Show all ${items.length}',
                  style: TextStyle(fontSize: 12, color: p.primary),
                ),
              ),
            ),
        ],
      ),
    );
  }

  Widget _row(AgentsPalette p, Map<String, dynamic> it) {
    final id = '${it['id']}';
    final tool = (it['tool'] as Map?) ?? const {};
    final agent = it['agent'] as Map?;
    final background = agent?['background'] == true;
    final task = '${agent?['task'] ?? ''}';
    final since = (it['time'] as num?)?.toInt() ?? 0;
    return InkWell(
      key: ValueKey('running-$id'),
      onTap: () => widget.onOpen(id),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 3),
        child: Row(
          children: [
            Icon(widget.icon(tool), size: 15, color: p.working),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                runningLabel(it),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 13,
                  color: p.foreground,
                  fontFamily: tool['kind'] == 'exec' ? 'monospace' : null,
                ),
              ),
            ),
            if (background) ...[
              const SizedBox(width: 6),
              Container(
                padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
                decoration: BoxDecoration(
                  color: p.subtle,
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Text(
                  'background',
                  style: TextStyle(fontSize: 11, color: p.muted),
                ),
              ),
            ],
            const SizedBox(width: 8),
            Text(
              _elapsed(since),
              style: TextStyle(
                fontSize: 12,
                color: p.muted,
                fontFeatures: const [FontFeature.tabularFigures()],
              ),
            ),
            if (background && task.isNotEmpty && widget.onStop != null)
              IconButton(
                key: ValueKey('running-stop-$task'),
                tooltip: 'Stop only this',
                constraints: const BoxConstraints.tightFor(
                  width: 40,
                  height: 32,
                ),
                padding: EdgeInsets.zero,
                iconSize: 18,
                style: const ButtonStyle(
                  tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                ),
                onPressed: () => widget.onStop!(task),
                icon: Icon(Icons.stop_circle_outlined, color: p.muted),
              ),
          ],
        ),
      ),
    );
  }
}
