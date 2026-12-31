/// The owner's requests in a chat's project: what they asked for and how far each is, kept current by the agents, and below them the answers to their plain questions. The right panel of wide screens, the sheet of phones, and the chip that opens either.
library;

import 'dart:async';
import 'dart:math' as math;

import 'package:material_ui/material_ui.dart';

import '../../core/ui_helpers.dart' show EnterSubmitField;
import 'agents_style.dart';
import 'chat_client.dart';
import 'markdown.dart';

/// The counts in a chat's description (`requests`), null when nothing was asked yet.
({int rev, int open, int active, int blocked, int total, int answers})?
chatRequestCounts(Map info) {
  final c = info['requests'];
  if (c is! Map) return null;
  int n(String k) => (c[k] as num?)?.toInt() ?? 0;
  if (n('total') + n('answers') == 0) return null;
  return (
    rev: n('rev'),
    open: n('open'),
    active: n('in_progress'),
    blocked: n('blocked'),
    total: n('total'),
    answers: n('answers'),
  );
}

/// What a mention puts into a message; the agent gets the request's details with it.
String requestMention(Map r) => _mention('request', r['id'], r['title']);

/// The same for a saved answer: the agent gets its question and text with the message.
String answerMention(Map a) => _mention('answer', a['id'], a['question']);

String _mention(String what, Object? id, Object? name) {
  final title = '${name ?? ''}'.trim();
  final short = title.length > 60
      ? '${title.substring(0, 59).trimRight()}…'
      : title;
  return '$what #$id ($short) ';
}

/// An answer's Markdown as plain words, for its two lines in the closed row.
String plainAnswer(String markdown) => markdown
    .replaceAllMapped(RegExp(r'\[([^\]]*)\]\([^)]*\)'), (m) => m[1]!)
    .replaceAll(RegExp(r'^\s*(#{1,6}|[-*+]|\d+\.|>)\s+', multiLine: true), '')
    .replaceAll(RegExp(r'\*\*|__|`+'), '')
    .replaceAll(RegExp(r'\s+'), ' ')
    .trim();

/// Opens the requests; the number says how many are not finished, or how many answers are kept
/// when none is open.
class RequestsChip extends StatelessWidget {
  const RequestsChip({
    super.key,
    required this.open,
    required this.blocked,
    required this.onTap,
    this.answers = 0,
    this.selected = false,
  });

  final int answers;
  final int open;
  final int blocked;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final kept = answers == 1 ? '1 answer' : '$answers answers';
    final onlyAnswers = open == 0 && answers > 0;
    final color = blocked > 0 && !onlyAnswers ? p.warning : p.primary;
    final label = onlyAnswers
        ? kept
        : open == 1
        ? '1 request'
        : '$open requests';
    return Tooltip(
      message: onlyAnswers
          ? '$kept to your questions'
          : blocked > 0
          ? '$label open, $blocked waiting for you'
          : '$label open',
      child: InkWell(
        borderRadius: BorderRadius.circular(999),
        onTap: onTap,
        child: SizedBox(
          height: 32,
          child: Center(
            widthFactor: 1,
            child: AgentsPill(
              icon: onlyAnswers
                  ? Icons.question_answer_outlined
                  : Icons.checklist,
              label: label,
              color: color,
              background: selected ? color.withValues(alpha: 0.24) : null,
            ),
          ),
        ),
      ),
    );
  }
}

class RequestsPanel extends StatefulWidget {
  const RequestsPanel({
    super.key,
    required this.client,
    required this.host,
    required this.id,
    required this.rev,
    required this.onMention,
    this.onClose,
    this.onLink,
    this.onPath,
  });

  /// What a tapped link or file name in an answer opens.
  final ValueChanged<String>? onLink;
  final ValueChanged<String>? onPath;

  final ChatClient client;
  final String? host;
  final String id;

  /// The list's revision in the chat's description: a new one reads the list again.
  final int rev;

  /// Puts the mention of a request or an answer into the message box.
  final void Function(String mention) onMention;

  /// Closes the side panel; null in a sheet, which has its own ways.
  final VoidCallback? onClose;

  /// Last lists by chat, so opening shows them at once and mentions can offer them.
  static final _cache = <String, RequestLists>{};

  /// Tests start without the lists of the one before.
  @visibleForTesting
  static void forget() => _cache.clear();

  static RequestLists? cached(String? host, String id) => _cache['$host|$id'];

  static Future<RequestLists> load(
    ChatClient client,
    String? host,
    String id,
  ) async => _cache['$host|$id'] = await client.requests(host, id);

  @override
  State<RequestsPanel> createState() => _RequestsPanelState();
}

class _RequestsPanelState extends State<RequestsPanel> {
  RequestLists? _lists;
  List<Map<String, dynamic>>? get _items => _lists?.items;
  String? _error;
  bool _slow = false;
  bool _finished = false;
  int? _open;

  /// The opened answer, the full texts read so far (by number and time), and whether older
  /// answers show too.
  int? _openAnswer;
  final _full = <String, String>{};
  bool _allAnswers = false;
  final _answerKey = GlobalKey();

  /// What the owner types to answer a blocked request, and the one being sent.
  final _answers = <int, TextEditingController>{};
  int? _sending;
  int _asked = 0;

  /// Reads the list again after a failed read, so a change made meanwhile still shows.
  Timer? _retry;
  int _failures = 0;

  String get _key => '${widget.host}|${widget.id}';

  @override
  void initState() {
    super.initState();
    _lists = RequestsPanel._cache[_key];
    Timer(const Duration(milliseconds: 300), () {
      if (mounted && _items == null) setState(() => _slow = true);
    });
    unawaited(_load());
  }

  @override
  void didUpdateWidget(RequestsPanel old) {
    super.didUpdateWidget(old);
    if (old.id != widget.id || old.host != widget.host) {
      _lists = RequestsPanel._cache[_key];
      _open = _openAnswer = null;
      _full.clear();
      unawaited(_load());
    } else if (old.rev != widget.rev) {
      unawaited(_load());
    }
  }

  @override
  void dispose() {
    _retry?.cancel();
    for (final c in _answers.values) {
      c.dispose();
    }
    super.dispose();
  }

  /// Sends the owner's answer to this chat's agent as a message about the request, which then
  /// waits for the agent instead of the owner.
  Future<void> _answer(Map<String, dynamic> r, String text) async {
    final id = (r['id'] as num).toInt();
    final said = text.trim();
    if (said.isEmpty || _sending != null) return;
    setState(() {
      _sending = id;
      _error = null;
    });
    final note = '${r['note'] ?? ''}'.trim();
    try {
      // The list first: the agent may already change it when the message arrives.
      await widget.client.changeRequest(widget.host, widget.id, {
        'id': id,
        'status': 'pending',
        'note': ['Answer: $said', if (note.isNotEmpty) note].join('\n'),
      });
      try {
        await widget.client.prompt(
          widget.host,
          widget.id,
          'About ${requestMention(r).trim()}: $said',
        );
      } catch (_) {
        await widget.client.changeRequest(widget.host, widget.id, {
          'id': id,
          'status': 'blocked',
          'note': note,
          'options': r['options'] ?? const [],
        });
        rethrow;
      }
      _answers[id]?.clear();
      await _load();
    } catch (_) {
      if (mounted) {
        setState(
          () => _error = 'Could not send your answer. Check the connection.',
        );
      }
    } finally {
      if (mounted) setState(() => _sending = null);
    }
  }

  Future<void> _load() async {
    _retry?.cancel();
    await _run(
      () => widget.client.requests(widget.host, widget.id),
      'Could not read the requests. Check the connection.',
      onFailed: () => _retry = Timer(
        Duration(seconds: math.min(30, 2 << math.min(_failures++, 4))),
        () => unawaited(_load()),
      ),
    );
  }

  Future<void> _change(Map<String, dynamic> change) => _run(
    () => widget.client.changeRequest(widget.host, widget.id, change),
    'Could not change the request. Check the connection.',
  );

  /// Only the newest answer counts: a slow older one would bring back an old list.
  Future<void> _run(
    Future<RequestLists> Function() call,
    String failed, {
    VoidCallback? onFailed,
  }) async {
    final n = ++_asked;
    final key = _key;
    try {
      final lists = await call();
      if (n != _asked || key != _key) return;
      RequestsPanel._cache[key] = lists;
      _failures = 0;
      if (mounted) {
        final fresh = _newAnswer(_lists, lists);
        setState(() {
          _lists = lists;
          _error = null;
        });
        if (fresh != null) _showAnswer(fresh, scroll: true);
      }
    } catch (_) {
      if (mounted && n == _asked) {
        setState(() => _error = failed);
        onFailed?.call();
      }
    }
  }

  /// The answer that came in while the panel was showing: the owner waits for it.
  static Map<String, dynamic>? _newAnswer(RequestLists? old, RequestLists now) {
    if (old == null || now.answers.isEmpty) return null;
    int at(Map a) => (a['updated'] as num?)?.toInt() ?? 0;
    final last = now.answers.reduce((a, b) => at(b) >= at(a) ? b : a);
    final known = old.answers.any(
      (a) => a['id'] == last['id'] && at(a) == at(last),
    );
    final newer = old.answers.every((a) => at(a) < at(last));
    return !known && newer ? last : null;
  }

  static String _version(Map a) => '${a['id']}|${a['updated']}';

  /// Opens an answer and reads the rest of it when the list has only its beginning.
  void _showAnswer(Map<String, dynamic> a, {bool scroll = false}) {
    final id = (a['id'] as num).toInt();
    setState(() => _openAnswer = id);
    // Never move the list away from an answer the owner is writing.
    if (scroll && _answers.values.every((c) => c.text.isEmpty)) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        final row = _answerKey.currentContext;
        if (row != null && row.mounted) {
          unawaited(
            Scrollable.ensureVisible(
              row,
              duration: const Duration(milliseconds: 200),
            ),
          );
        }
      });
    }
    if (a['more'] == true && !_full.containsKey(_version(a))) {
      unawaited(_readAnswer(a, id));
    }
  }

  Future<void> _readAnswer(Map<String, dynamic> a, int id) async {
    final key = _key;
    try {
      final full = await widget.client.savedAnswer(widget.host, widget.id, id);
      if (!mounted || key != _key) return;
      setState(() {
        _full[_version(a)] = '${full['answer'] ?? ''}';
        _error = null;
      });
    } catch (_) {
      if (mounted && key == _key) {
        setState(() {
          _openAnswer = null; // tapping it tries again
          _error = 'Could not read the answer. Check the connection.';
        });
      }
    }
  }

  Future<void> _removeAnswer(Map a) async {
    if (!await _confirmRemove('answer', '${a['question']}')) return;
    await _run(
      () => widget.client.removeAnswer(
        widget.host,
        widget.id,
        (a['id'] as num).toInt(),
      ),
      'Could not remove the answer. Check the connection.',
    );
  }

  Future<void> _remove(Map r) async {
    if (await _confirmRemove('request', '${r['title']}')) {
      await _change({'id': r['id'], 'remove': true});
    }
  }

  Future<bool> _confirmRemove(String what, String name) async {
    final yes = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('Remove this $what?'),
        content: Text(
          '"$name" leaves the list for every chat of this project.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Remove'),
          ),
        ],
      ),
    );
    return yes == true;
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final items = _items ?? const <Map<String, dynamic>>[];
    int reopened(Map r) => (r['reopened'] as num?)?.toInt() ?? 0;
    // One that was finished and is open again comes first: the owner looks for it.
    List<Map<String, dynamic>> of(Set<String> s) {
      final rows = [
        for (final r in items)
          if (s.contains(r['status'])) r,
      ];
      return [
        ...rows.where((r) => reopened(r) > 0).toList()
          ..sort((a, b) => reopened(b).compareTo(reopened(a))),
        ...rows.where((r) => reopened(r) == 0),
      ];
    }

    final active = of(const {'in_progress'});
    final blocked = of(const {'blocked'});
    final pending = of(const {'pending'});
    // The newest result first: that is what the owner checks.
    final finished = of(const {'done', 'dropped'})
      ..sort(
        (a, b) => ((b['updated'] as num?) ?? 0).compareTo(
          (a['updated'] as num?) ?? 0,
        ),
      );
    final open = active.length + blocked.length + pending.length;
    final done = finished.where((r) => r['status'] == 'done').length;
    return Material(
      key: const ValueKey('requests-panel'),
      color: widget.onClose == null ? Colors.transparent : p.card,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: widget.onClose == null
            ? MainAxisSize.min
            : MainAxisSize.max,
        children: [
          Padding(
            padding: EdgeInsets.fromLTRB(
              16,
              widget.onClose == null ? 0 : 6,
              4,
              6,
            ),
            child: Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        'Requests',
                        style: TextStyle(
                          fontSize: 16,
                          fontWeight: FontWeight.w700,
                          color: p.foreground,
                        ),
                      ),
                      if (_items != null)
                        Text(
                          [
                            if (open > 0) '$open open' else 'Nothing open',
                            if (done > 0) '$done done',
                          ].join(' · '),
                          style: TextStyle(fontSize: 12, color: p.muted),
                        ),
                    ],
                  ),
                ),
                if (widget.onClose != null)
                  IconButton(
                    key: const ValueKey('requests-close'),
                    tooltip: 'Close',
                    icon: const Icon(Icons.close, size: 20),
                    onPressed: widget.onClose,
                  )
                else
                  const SizedBox(height: 44),
              ],
            ),
          ),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
              child: Text(
                _error!,
                style: TextStyle(fontSize: 13, color: p.danger),
              ),
            ),
          if (_items == null && _error == null && _slow)
            const Padding(
              padding: EdgeInsets.all(16),
              child: Center(
                child: SizedBox.square(
                  dimension: 22,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
              ),
            ),
          if (_items != null && items.isEmpty && _lists!.answers.isEmpty)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 20),
              child: Text(
                'What you ask for appears here, with its progress. The agent '
                'adds each request and updates it as it works. Answers to your '
                'questions are kept here too.',
                style: TextStyle(fontSize: 13, height: 1.4, color: p.muted),
              ),
            ),
          Flexible(
            fit: widget.onClose == null ? FlexFit.loose : FlexFit.tight,
            child: ListView(
              shrinkWrap: widget.onClose == null,
              padding: const EdgeInsets.fromLTRB(8, 0, 8, 16),
              children: [
                ..._section(p, 'Needs you', blocked),
                ..._section(p, 'In progress', active),
                ..._section(p, 'Pending', pending),
                if (finished.isNotEmpty) ...[
                  InkWell(
                    key: const ValueKey('requests-finished'),
                    borderRadius: BorderRadius.circular(10),
                    onTap: () => setState(() => _finished = !_finished),
                    child: SizedBox(
                      height: 40,
                      child: Row(
                        children: [
                          const SizedBox(width: 8),
                          Text(
                            'Finished · ${finished.length}',
                            style: _heading(p),
                          ),
                          const Spacer(),
                          Icon(
                            _finished ? Icons.expand_less : Icons.expand_more,
                            size: 18,
                            color: p.muted,
                          ),
                          const SizedBox(width: 8),
                        ],
                      ),
                    ),
                  ),
                  if (_finished)
                    for (final r in finished) _row(p, r),
                ],
                ..._answerSection(p),
              ],
            ),
          ),
        ],
      ),
    );
  }

  static TextStyle _heading(AgentsPalette p) =>
      TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: p.tertiary);

  List<Widget> _section(
    AgentsPalette p,
    String title,
    List<Map<String, dynamic>> rows,
  ) => rows.isEmpty
      ? const []
      : [
          Padding(
            padding: const EdgeInsets.fromLTRB(8, 10, 8, 4),
            child: Text(title, style: _heading(p)),
          ),
          for (final r in rows) _row(p, r),
        ];

  Widget _row(AgentsPalette p, Map<String, dynamic> r) {
    final id = (r['id'] as num).toInt();
    final status = '${r['status']}';
    final closed = status == 'done' || status == 'dropped';
    final expanded = _open == id;
    final note = '${r['note'] ?? ''}'.trim();
    final detail = '${r['detail'] ?? ''}'.trim();
    final from = '${r['chat_title'] ?? ''}'.trim();
    final (icon, color, said) = switch (status) {
      'in_progress' => (
        Icons.indeterminate_check_box_outlined,
        p.working,
        'In progress',
      ),
      'blocked' => (Icons.error_outline, p.warning, 'Needs you'),
      'done' => (Icons.check_box, p.success, 'Done'),
      'dropped' => (Icons.disabled_by_default_outlined, p.tertiary, 'Dropped'),
      _ => (Icons.check_box_outline_blank, p.muted, 'Pending'),
    };
    final small = TextStyle(fontSize: 12, height: 1.35, color: p.muted);
    return Padding(
      key: ValueKey('request-$id'),
      padding: const EdgeInsets.only(bottom: 4),
      child: Material(
        color: expanded || status == 'in_progress' || status == 'blocked'
            ? color.withValues(alpha: 0.07)
            : Colors.transparent,
        borderRadius: BorderRadius.circular(12),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: () => setState(() => _open = expanded ? null : id),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              IconButton(
                key: ValueKey('request-check-$id'),
                tooltip: closed
                    ? '$said. Tap to reopen'
                    : '$said. Tap when done',
                constraints: const BoxConstraints.tightFor(
                  width: 40,
                  height: 40,
                ),
                padding: EdgeInsets.zero,
                // Level with the title's first line.
                style: IconButton.styleFrom(
                  tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                ),
                icon: Icon(icon, size: 20, color: color),
                onPressed: () => unawaited(
                  _change({'id': id, 'status': closed ? 'pending' : 'done'}),
                ),
              ),
              Expanded(
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(2, 10, 10, 8),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(
                        crossAxisAlignment: CrossAxisAlignment.baseline,
                        textBaseline: TextBaseline.alphabetic,
                        children: [
                          Expanded(
                            child: Text(
                              '${r['title']}',
                              maxLines: expanded ? null : 2,
                              overflow: expanded ? null : TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 14,
                                height: 1.3,
                                color: closed ? p.muted : p.foreground,
                                decoration: status == 'dropped'
                                    ? TextDecoration.lineThrough
                                    : null,
                              ),
                            ),
                          ),
                          const SizedBox(width: 8),
                          // Agents name a request by its number.
                          Text(
                            '#$id',
                            style: TextStyle(fontSize: 12, color: p.tertiary),
                          ),
                        ],
                      ),
                      if (((r['reopened'] as num?) ?? 0) > 0)
                        Padding(
                          padding: const EdgeInsets.only(top: 2),
                          child: Text(
                            'Reopened',
                            style: small.copyWith(
                              color: p.primary,
                              fontWeight: FontWeight.w600,
                            ),
                          ),
                        ),
                      if (note.isNotEmpty)
                        Padding(
                          padding: const EdgeInsets.only(top: 3),
                          child: Text(
                            note,
                            // A question to the owner always shows in full.
                            maxLines: expanded || status == 'blocked'
                                ? null
                                : 2,
                            overflow: expanded || status == 'blocked'
                                ? null
                                : TextOverflow.ellipsis,
                            style: small.copyWith(
                              color: status == 'blocked' ? p.warning : null,
                            ),
                          ),
                        ),
                      if (status == 'blocked') ..._reply(p, r, id),
                      if (expanded) ...[
                        if (detail.isNotEmpty)
                          Padding(
                            padding: const EdgeInsets.only(top: 6),
                            child: Text(detail, style: small),
                          ),
                        if (from.isNotEmpty)
                          Padding(
                            padding: const EdgeInsets.only(top: 6),
                            child: Text(
                              'From "$from"',
                              style: small.copyWith(color: p.tertiary),
                            ),
                          ),
                        Row(
                          children: [
                            Flexible(
                              child: TextButton.icon(
                                key: ValueKey('request-mention-$id'),
                                style: TextButton.styleFrom(
                                  padding: const EdgeInsets.symmetric(
                                    horizontal: 8,
                                  ),
                                ),
                                icon: const Icon(
                                  Icons.alternate_email,
                                  size: 16,
                                ),
                                label: const Text(
                                  'Mention in chat',
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                ),
                                onPressed: () =>
                                    widget.onMention(requestMention(r)),
                              ),
                            ),
                            TextButton(
                              key: ValueKey('request-drop-$id'),
                              onPressed: () => unawaited(
                                closed
                                    ? _remove(r)
                                    : _change({'id': id, 'status': 'dropped'}),
                              ),
                              child: Text(closed ? 'Remove' : 'Drop'),
                            ),
                          ],
                        ),
                      ],
                    ],
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// How many answers show before "Show older".
  static const _recentAnswers = 5;

  /// The answers to the owner's plain questions, the newest first.
  List<Widget> _answerSection(AgentsPalette p) {
    final all = [...?_lists?.answers]
      ..sort(
        (a, b) => ((b['updated'] as num?) ?? 0).compareTo(
          (a['updated'] as num?) ?? 0,
        ),
      );
    if (all.isEmpty) return const [];
    final older = all.length - _recentAnswers;
    return [
      if (_lists!.items.isNotEmpty)
        Divider(height: 24, indent: 8, endIndent: 8, color: p.border),
      Padding(
        key: const ValueKey('answers-heading'),
        padding: const EdgeInsets.fromLTRB(8, 0, 8, 6),
        child: Text(
          'Answers',
          style: TextStyle(
            fontSize: 16,
            fontWeight: FontWeight.w700,
            color: p.foreground,
          ),
        ),
      ),
      for (final a in _allAnswers ? all : all.take(_recentAnswers))
        _answerRow(p, a),
      if (older > 0)
        Align(
          alignment: Alignment.centerLeft,
          child: TextButton(
            key: const ValueKey('answers-older'),
            onPressed: () => setState(() => _allAnswers = !_allAnswers),
            child: Text(_allAnswers ? 'Show fewer' : 'Show $older older'),
          ),
        ),
    ];
  }

  Widget _answerRow(AgentsPalette p, Map<String, dynamic> a) {
    final id = (a['id'] as num).toInt();
    final expanded = _openAnswer == id;
    final text = _full[_version(a)] ?? '${a['answer'] ?? ''}';
    final from = '${a['chat_title'] ?? ''}'.trim();
    final small = TextStyle(fontSize: 12, height: 1.35, color: p.muted);
    return Padding(
      key: ValueKey('answer-$id'),
      padding: const EdgeInsets.only(bottom: 4),
      child: Material(
        key: expanded ? _answerKey : null,
        color: expanded
            ? p.primary.withValues(alpha: 0.07)
            : Colors.transparent,
        borderRadius: BorderRadius.circular(12),
        clipBehavior: Clip.antiAlias,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            InkWell(
              onTap: () => expanded
                  ? setState(() => _openAnswer = null)
                  : _showAnswer(a),
              child: Padding(
                padding: const EdgeInsets.fromLTRB(10, 10, 10, 8),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Row(
                      crossAxisAlignment: CrossAxisAlignment.baseline,
                      textBaseline: TextBaseline.alphabetic,
                      children: [
                        Expanded(
                          child: Text(
                            '${a['question']}',
                            maxLines: expanded ? null : 2,
                            overflow: expanded ? null : TextOverflow.ellipsis,
                            style: TextStyle(
                              fontSize: 14,
                              height: 1.3,
                              fontWeight: expanded ? FontWeight.w600 : null,
                              color: p.foreground,
                            ),
                          ),
                        ),
                        const SizedBox(width: 8),
                        Text(
                          '#$id',
                          style: TextStyle(fontSize: 12, color: p.tertiary),
                        ),
                      ],
                    ),
                    if (!expanded)
                      Padding(
                        padding: const EdgeInsets.only(top: 3),
                        child: Text(
                          plainAnswer(text),
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: small,
                        ),
                      ),
                  ],
                ),
              ),
            ),
            if (expanded) ...[
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 10),
                child: MarkdownView(
                  data: text,
                  baseStyle: TextStyle(
                    fontSize: 13,
                    height: 1.4,
                    color: p.foreground,
                  ),
                  onLinkTap: widget.onLink,
                  onPathTap: widget.onPath,
                  anyPath: widget.onPath != null,
                ),
              ),
              if (from.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.fromLTRB(10, 6, 10, 0),
                  child: Text(
                    'From "$from"',
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: small.copyWith(color: p.tertiary),
                  ),
                ),
              Row(
                children: [
                  const SizedBox(width: 2),
                  Flexible(
                    child: TextButton.icon(
                      key: ValueKey('answer-mention-$id'),
                      style: TextButton.styleFrom(
                        padding: const EdgeInsets.symmetric(horizontal: 8),
                      ),
                      icon: const Icon(Icons.alternate_email, size: 16),
                      label: const Text(
                        'Mention in chat',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                      onPressed: () => widget.onMention(answerMention(a)),
                    ),
                  ),
                  TextButton(
                    key: ValueKey('answer-remove-$id'),
                    onPressed: () => unawaited(_removeAnswer(a)),
                    child: const Text('Remove'),
                  ),
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }

  /// The answers a request that needs the owner offers, and a box for their own.
  List<Widget> _reply(AgentsPalette p, Map<String, dynamic> r, int id) {
    final box = _answers.putIfAbsent(id, TextEditingController.new);
    final busy = _sending != null;
    void send() => unawaited(_answer(r, box.text));
    return [
      const SizedBox(height: 8),
      for (final (i, o) in ((r['options'] as List?) ?? const []).indexed)
        Padding(
          padding: const EdgeInsets.only(bottom: 6),
          child: OutlinedButton(
            key: ValueKey('request-option-$id-$i'),
            style: OutlinedButton.styleFrom(
              alignment: Alignment.centerLeft,
              minimumSize: const Size.fromHeight(40),
              tapTargetSize: MaterialTapTargetSize.shrinkWrap,
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
              side: BorderSide(color: p.warning.withValues(alpha: 0.5)),
              shape: RoundedRectangleBorder(
                borderRadius: BorderRadius.circular(12),
              ),
            ),
            onPressed: busy ? null : () => unawaited(_answer(r, '$o')),
            child: Text(
              '$o',
              style: TextStyle(fontSize: 13, color: p.foreground),
            ),
          ),
        ),
      EnterSubmitField(
        controller: box,
        onSubmit: send,
        builder: (context, focusNode) => TextField(
          key: ValueKey('request-answer-$id'),
          controller: box,
          focusNode: focusNode,
          enabled: !busy,
          minLines: 1,
          maxLines: 4,
          style: const TextStyle(fontSize: 13),
          textInputAction: TextInputAction.newline,
          decoration: InputDecoration(
            isDense: true,
            hintText: 'Type your answer',
            border: OutlineInputBorder(borderRadius: BorderRadius.circular(12)),
            suffixIcon: IconButton(
              tooltip: 'Send your answer to the agent',
              icon: const Icon(Icons.send, size: 18),
              onPressed: busy ? null : send,
            ),
          ),
        ),
      ),
    ];
  }
}
