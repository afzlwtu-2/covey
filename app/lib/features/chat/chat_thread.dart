/// One agent chat: its timeline (messages, thoughts, tool steps with diffs, plans), a dock for the agent's permissions and questions, and the composer with model, mode and effort pills.
library;

import 'dart:async';

import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_controls.dart';
import 'diff_view.dart';
import 'markdown.dart';
import 'provider_mark.dart';
import 'working_line.dart';

/// Display name of a Covey host (null is this device).
typedef HostName = String Function(String? host);

/// Shows a chat. [onClose] is set when it fills a route; a split view leaves it null.
class ChatThreadView extends StatefulWidget {
  const ChatThreadView({
    super.key,
    required this.thread,
    required this.hostName,
    this.onClose,
    this.onDeleted,
    this.deviceMode,
  });

  final ChatThread thread;
  final HostName hostName;

  /// The answer mode a device's chats follow by default (attended or unattended), when known.
  final String? Function(String? host)? deviceMode;
  final VoidCallback? onClose;
  final VoidCallback? onDeleted;

  @override
  State<ChatThreadView> createState() => _ChatThreadViewState();
}

class _ChatThreadViewState extends State<ChatThreadView> {
  final _input = TextEditingController();
  final _focus = FocusNode();
  final _scroll = ScrollController();
  final _expanded = <String>{};
  final _selected = <String, Set<String>>{};
  final _other = <String, TextEditingController>{};
  Timer? _tick;
  bool _sending = false;
  String? _notice;

  ChatThread get t => widget.thread;
  ChatClient get client => t.client;

  /// The sign-in's limits from its device's shared readout, for agents whose chats do not
  /// report them as they go.
  List<Map> _signinLimits = const [];

  Future<void> _loadSigninLimits() async {
    try {
      final quotas = await client.quota(t.host);
      final provider = '${t.info['provider'] ?? ''}';
      final account = '${t.info['account'] ?? ''}';
      for (final q in quotas) {
        if ('${q['provider']}' == provider &&
            '${q['account'] ?? ''}' == account) {
          final limits = [
            for (final l in (q['limits'] as List?) ?? const [])
              if (l is Map) l,
          ];
          if (mounted) setState(() => _signinLimits = limits);
          return;
        }
      }
    } catch (_) {}
  }

  @override
  void initState() {
    super.initState();
    t.addListener(_changed);
    t.start();
    unawaited(_loadSigninLimits());
    _tick = Timer.periodic(const Duration(seconds: 1), (_) {
      if (mounted && t.working) setState(() {});
    });
    unawaited(client.action(t.host, t.id, 'read').catchError((_) {}));
  }

  @override
  void didUpdateWidget(ChatThreadView old) {
    super.didUpdateWidget(old);
    if (old.thread != widget.thread) {
      old.thread.removeListener(_changed);
      widget.thread.addListener(_changed);
      widget.thread.start();
    }
  }

  @override
  void dispose() {
    t.removeListener(_changed);
    _tick?.cancel();
    _input.dispose();
    _focus.dispose();
    _scroll.dispose();
    for (final c in _other.values) {
      c.dispose();
    }
    super.dispose();
  }

  String _lastStatus = '';

  void _changed() {
    if (!mounted) return;
    // A turn that ends while the chat is open has been seen.
    final status = t.status;
    if (status != _lastStatus) {
      if (_lastStatus.isNotEmpty && (status == 'idle' || status == 'waiting')) {
        unawaited(client.action(t.host, t.id, 'read').catchError((_) {}));
      }
      _lastStatus = status;
    }
    setState(() {});
  }

  Future<void> _run(Future<void> Function() fn) async {
    try {
      await fn();
      if (mounted && _notice != null) setState(() => _notice = null);
    } catch (e) {
      if (mounted) setState(() => _notice = agentsErrorText(e));
    }
  }

  Future<void> _send() async {
    final text = _input.text.trim();
    if (text.isEmpty || _sending) return;
    if (t.working && mounted) {
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
        const SnackBar(
          content: Text('Sent to the running turn (or queued for its end).'),
          duration: Duration(seconds: 2),
        ),
      );
    }
    setState(() => _sending = true);
    await _run(() async {
      await client.prompt(t.host, t.id, text);
      _input.clear();
    });
    if (mounted) setState(() => _sending = false);
  }

  Future<void> _answer(Map<String, dynamic> answer) =>
      _run(() => client.answer(t.host, t.id, answer));

  Future<void> _configure(Map<String, dynamic> change) =>
      _run(() async => client.configure(t.host, t.id, change));

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final req = t.openRequest;
    return Material(
      color: p.screen,
      child: SafeArea(
        top: widget.onClose != null,
        // Wide desktop windows keep lines readable.
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 980),
            child: Column(
              children: [
                _header(p),
                if (t.working)
                  LinearProgressIndicator(
                    minHeight: 2,
                    color: p.working,
                    backgroundColor: Colors.transparent,
                  )
                else
                  Container(height: 1, color: p.border),
                if (t.error != null)
                  _banner(p, t.error!, p.warning, p.warningBg, Icons.cloud_off),
                ..._stateBanners(p),
                Expanded(child: _timeline(p)),
                if (_notice != null)
                  _banner(
                    p,
                    _notice!,
                    p.danger,
                    p.dangerBg,
                    Icons.error_outline,
                  ),
                if (t.working && req == null) WorkingLine(info: t.info),
                if (req != null) _dock(p, req),
                _composer(p, blocked: req != null),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _banner(
    AgentsPalette p,
    String text,
    Color fg,
    Color bg,
    IconData icon,
  ) => Container(
    width: double.infinity,
    color: bg,
    padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
    child: Row(
      children: [
        Icon(icon, size: 16, color: fg),
        const SizedBox(width: 8),
        Expanded(
          child: Text(text, style: TextStyle(color: fg, fontSize: 13)),
        ),
      ],
    ),
  );

  /// Loop, failover and background-work state.
  List<Widget> _stateBanners(AgentsPalette p) {
    final info = t.info;
    final out = <Widget>[];
    final next = '${info['next'] ?? ''}';
    final from = '${info['from'] ?? ''}';
    final note = '${info['loop_note'] ?? ''}';
    final background = (info['background'] as num?)?.toInt() ?? 0;
    final queued = (info['queued'] as num?)?.toInt() ?? 0;
    if (next.isNotEmpty) {
      out.add(
        _banner(
          p,
          'The usage limit was reached; the work continues in a new chat (see Working).',
          p.primary,
          p.primary.withValues(alpha: 0.10),
          Icons.swap_horiz,
        ),
      );
    } else if (from.isNotEmpty) {
      out.add(
        _banner(
          p,
          'Took over from a chat that reached its usage limit.',
          p.muted,
          p.subtle,
          Icons.swap_horiz,
        ),
      );
    }
    if (info['loop'] != true && note.isNotEmpty) {
      out.add(_banner(p, note, p.muted, p.subtle, Icons.all_inclusive));
    }
    final retrying = (info['retrying'] as num?)?.toInt() ?? 0;
    if (retrying > 0) {
      final at = (info['retry_at'] as num?)?.toInt() ?? 0;
      final left = at > 0
          ? DateTime.fromMillisecondsSinceEpoch(at).difference(DateTime.now())
          : Duration.zero;
      final limit = (info['retry_limit'] as num?)?.toInt() ?? kDefaultRetries;
      out.add(
        Container(
          key: const ValueKey('chat-retrying'),
          margin: const EdgeInsets.fromLTRB(12, 6, 12, 0),
          padding: const EdgeInsets.fromLTRB(12, 4, 4, 4),
          decoration: BoxDecoration(
            color: p.warningBg,
            borderRadius: BorderRadius.circular(12),
          ),
          child: Row(
            children: [
              Icon(Icons.autorenew, size: 16, color: p.warning),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  'Service error: retry $retrying of $limit'
                  '${left.inSeconds > 0 ? ' in ${agentsElapsed(left)}' : ''}',
                  style: TextStyle(fontSize: 13, color: p.warning),
                ),
              ),
              TextButton(
                key: const ValueKey('chat-stop-retry'),
                onPressed: () => unawaited(
                  _run(() => client.action(t.host, t.id, 'stop-retry')),
                ),
                child: const Text('Stop retrying'),
              ),
            ],
          ),
        ),
      );
    }
    if (background > 0 || queued > 0) {
      out.add(
        _banner(
          p,
          [
            if (background > 0)
              '$background background task${background == 1 ? '' : 's'} running',
            if (queued > 0)
              '$queued message${queued == 1 ? '' : 's'} queued for the end of this turn',
          ].join(' · '),
          p.working,
          p.working.withValues(alpha: 0.08),
          Icons.hourglass_top,
        ),
      );
    }
    return out;
  }

  // --- header ---

  Widget _header(AgentsPalette p) {
    final info = t.info;
    final provider = '${info['provider'] ?? ''}';
    final cwd = '${info['cwd'] ?? ''}';
    final status = t.status;
    final started = (info['turn_started'] as num?)?.toInt() ?? 0;
    final elapsed = started > 0
        ? agentsElapsed(
            DateTime.now().difference(
              DateTime.fromMillisecondsSinceEpoch(started),
            ),
          )
        : '';
    final activity = '${info['activity'] ?? ''}';
    final statusLabel = switch (status) {
      'working' => [
        if (activity.isNotEmpty) activity else 'Working',
        if (elapsed.isNotEmpty) elapsed,
      ].join(' · '),
      'waiting' => 'Needs you',
      'starting' => 'Starting',
      'sleeping' => 'Asleep',
      'error' => 'Error',
      'idle' => 'Ready',
      _ => status,
    };
    final statusColor = switch (status) {
      'working' || 'starting' => p.working,
      'waiting' => p.warning,
      'error' => p.danger,
      _ => p.muted,
    };
    return Padding(
      padding: const EdgeInsets.fromLTRB(4, 6, 4, 6),
      child: Row(
        children: [
          if (widget.onClose != null)
            IconButton(
              tooltip: 'Back',
              icon: const Icon(Icons.arrow_back),
              onPressed: widget.onClose,
            )
          else
            const SizedBox(width: 12),
          ProviderMark(providerId: provider, size: 22, running: t.working),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  '${info['title'] ?? 'Chat'}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 16,
                    fontWeight: FontWeight.w600,
                    color: p.foreground,
                  ),
                ),
                Text(
                  [
                    '${info['provider_name'] ?? provider}',
                    widget.hostName(t.host),
                    _shortPath(cwd),
                  ].where((s) => s.isNotEmpty).join(' · '),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
              ],
            ),
          ),
          if (status.isNotEmpty)
            AgentsPill(label: statusLabel, color: statusColor),
          IconButton(
            key: const ValueKey('chat-context'),
            tooltip: 'Instructions, MCP servers and tools',
            icon: const Icon(Icons.menu_book_outlined, size: 20),
            onPressed: () => unawaited(_openContext(0)),
          ),
          PopupMenuButton<String>(
            tooltip: 'More',
            onSelected: (v) => unawaited(_menu(v)),
            itemBuilder: (_) => [
              if (info['live'] == true)
                const PopupMenuItem(
                  value: 'stop',
                  child: Text('Stop the agent (resume later)'),
                ),
              if ((info['terminal'] as List?)?.isNotEmpty == true)
                const PopupMenuItem(
                  value: 'terminal',
                  child: Text('Copy command to continue in a terminal'),
                ),
              const PopupMenuItem(
                value: 'copy',
                child: Text('Copy conversation'),
              ),
              const PopupMenuItem(
                value: 'instructions',
                child: Text('Instruction files'),
              ),
              const PopupMenuItem(
                value: 'mcp',
                child: Text('MCP servers and tools'),
              ),
              CheckedPopupMenuItem(
                value: 'failover',
                checked: info['failover'] == true,
                child: const Text('Fail over at usage limits'),
              ),
              const PopupMenuItem(value: 'refresh', child: Text('Reload')),
              const PopupMenuItem(
                value: 'delete',
                child: Text('Remove from Covey'),
              ),
            ],
          ),
        ],
      ),
    );
  }

  Future<void> _openContext(int tab) => showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (_) => ChatContextSheet(
      client: client,
      host: t.host,
      id: t.id,
      initialTab: tab,
    ),
  );

  Future<void> _menu(String v) async {
    switch (v) {
      case 'copy':
        final name = '${t.info['provider_name'] ?? 'Agent'}';
        final parts = <String>[];
        for (final it in t.items) {
          final text = '${it['text'] ?? ''}'.trim();
          if (text.isEmpty) continue;
          if (it['kind'] == 'user') parts.add('**You:** $text');
          if (it['kind'] == 'text') parts.add('**$name:** $text');
        }
        await Clipboard.setData(ClipboardData(text: parts.join('\n\n')));
        if (mounted) {
          ScaffoldMessenger.maybeOf(
            context,
          )?.showSnackBar(const SnackBar(content: Text('Conversation copied')));
        }
      case 'instructions':
        await _openContext(0);
      case 'mcp':
        await _openContext(1);
      case 'failover':
        await _configure({'failover': t.info['failover'] != true});
      case 'stop':
        await _run(() => client.action(t.host, t.id, 'stop'));
      case 'refresh':
        t.resync();
      case 'terminal':
        final cmd = [
          for (final a in (t.info['terminal'] as List?) ?? const [])
            _shellQuote('$a'),
        ].join(' ');
        final cwd = '${t.info['cwd'] ?? ''}';
        await Clipboard.setData(
          ClipboardData(
            text: cwd.isEmpty ? cmd : 'cd ${_shellQuote(cwd)} && $cmd',
          ),
        );
        if (mounted) {
          ScaffoldMessenger.maybeOf(context)?.showSnackBar(
            const SnackBar(
              content: Text(
                'Copied. Stop the agent here before continuing it in a terminal.',
              ),
            ),
          );
        }
      case 'delete':
        final ok = await showDialog<bool>(
          context: context,
          builder: (c) => AlertDialog(
            title: const Text('Remove this chat from Covey?'),
            content: const Text(
              'The agent stops. Its own saved session stays, so you can resume it again from History.',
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
        if (ok == true) {
          await _run(() => client.delete(t.host, t.id));
          widget.onDeleted?.call();
        }
    }
  }

  // --- timeline ---

  Widget _timeline(AgentsPalette p) {
    if (!t.loaded) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2));
    }
    final blocks = _blocks();
    final extra = t.more ? 1 : 0;
    if (blocks.isEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(32),
          child: Text(
            t.status == 'starting'
                ? 'Starting the agent…'
                : 'Send a message to start.',
            style: TextStyle(color: p.muted),
          ),
        ),
      );
    }
    return SelectionArea(
      child: ListView.builder(
        controller: _scroll,
        reverse: true,
        padding: const EdgeInsets.fromLTRB(0, 12, 0, 12),
        itemCount: blocks.length + extra,
        itemBuilder: (context, i) {
          if (i == blocks.length) {
            return Center(
              child: TextButton(
                onPressed: () => unawaited(_run(t.loadOlder)),
                child: const Text('Show earlier messages'),
              ),
            );
          }
          final b = blocks[blocks.length - 1 - i];
          return Padding(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 5),
            child: b.length > 1 || b.first['kind'] == 'tool'
                ? _toolGroup(p, b)
                : _item(p, b.first),
          );
        },
      ),
    );
  }

  /// Groups consecutive tool steps into one card.
  List<List<Map<String, dynamic>>> _blocks() {
    final out = <List<Map<String, dynamic>>>[];
    for (final it in t.items) {
      final kind = it['kind'];
      if (kind == 'request' && (it['request'] as Map?)?['state'] == 'open') {
        continue; // shown in the dock
      }
      if ('${it['parent'] ?? ''}'.isNotEmpty &&
          t.byId('${it['parent']}') != null) {
        continue; // shown inside its subagent's card
      }
      if (kind == 'tool' &&
          out.isNotEmpty &&
          out.last.first['kind'] == 'tool') {
        out.last.add(it);
      } else {
        out.add([it]);
      }
    }
    return out;
  }

  Widget _item(AgentsPalette p, Map<String, dynamic> it) {
    final text = '${it['text'] ?? ''}';
    switch (it['kind']) {
      case 'user':
        return Align(
          alignment: Alignment.centerRight,
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 560),
            child: Container(
              key: ValueKey('user-${it['id']}'),
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
              decoration: BoxDecoration(
                color: p.userBubble,
                border: Border.all(color: p.userBorder),
                borderRadius: const BorderRadius.only(
                  topLeft: Radius.circular(18),
                  topRight: Radius.circular(18),
                  bottomLeft: Radius.circular(18),
                  bottomRight: Radius.circular(6),
                ),
              ),
              child: Text(
                text,
                style: TextStyle(
                  color: p.onUserBubble,
                  fontSize: 15,
                  height: 1.4,
                ),
              ),
            ),
          ).copyable(text, end: true, key: ValueKey('copy-${it['id']}')),
        );
      case 'text':
        final reply = MarkdownView(data: text, selectable: false);
        // On a theme with its own backdrop (Circuit) the reply sits on a card, so it never
        // runs into the backdrop's lines or your messages.
        return (p.backdrop
                ? Container(
                    key: ValueKey('reply-card-${it['id']}'),
                    padding: const EdgeInsets.fromLTRB(14, 10, 14, 10),
                    decoration: BoxDecoration(
                      color: p.card.withValues(alpha: 0.94),
                      borderRadius: BorderRadius.circular(14),
                      border: Border.all(color: p.border),
                    ),
                    child: reply,
                  )
                : reply)
            .copyable(text, key: ValueKey('copy-${it['id']}'));
      case 'thought':
        return _thought(p, it);
      case 'plan':
        return _plan(p, it);
      case 'request':
        return _answeredRequest(p, it);
      case 'error':
        return AgentsCard(
          color: p.dangerBg,
          borderColor: p.danger.withValues(alpha: 0.3),
          padding: const EdgeInsets.all(12),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Icon(Icons.error_outline, size: 18, color: p.danger),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  text,
                  style: TextStyle(color: p.danger, fontSize: 13),
                ),
              ),
            ],
          ),
        );
      default:
        return Center(
          child: Text(text, style: TextStyle(color: p.tertiary, fontSize: 12)),
        );
    }
  }

  Widget _thought(AgentsPalette p, Map<String, dynamic> it) {
    final id = '${it['id']}';
    final text = '${it['text'] ?? ''}'.trim();
    final streaming = it['streaming'] == true;
    final open = _expanded.contains(id);
    final last = text
        .split('\n')
        .lastWhere((l) => l.trim().isNotEmpty, orElse: () => '');
    return InkWell(
      borderRadius: BorderRadius.circular(10),
      onTap: () =>
          setState(() => open ? _expanded.remove(id) : _expanded.add(id)),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 4),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Icon(Icons.psychology_outlined, size: 16, color: p.tertiary),
                const SizedBox(width: 6),
                Text(
                  streaming ? 'Thinking…' : 'Thought',
                  style: TextStyle(
                    fontSize: 13,
                    color: p.tertiary,
                    fontWeight: FontWeight.w500,
                  ),
                ),
                Icon(
                  open ? Icons.expand_less : Icons.expand_more,
                  size: 16,
                  color: p.tertiary,
                ),
              ],
            ),
            if (open)
              Padding(
                padding: const EdgeInsets.only(left: 22, top: 4),
                child: Text(
                  text,
                  style: TextStyle(fontSize: 13, color: p.muted, height: 1.4),
                ),
              )
            else if (streaming && last.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(left: 22, top: 2),
                child: Text(
                  last,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: p.tertiary),
                ),
              ),
          ],
        ),
      ),
    );
  }

  Widget _plan(AgentsPalette p, Map<String, dynamic> it) {
    final steps = [
      for (final s in (it['plan'] as List?) ?? const [])
        if (s is Map) s,
    ];
    final done = steps.where((s) => s['status'] == 'completed').length;
    return AgentsCard(
      padding: const EdgeInsets.fromLTRB(14, 12, 14, 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            'Plan · $done of ${steps.length} done',
            style: TextStyle(
              fontSize: 13,
              fontWeight: FontWeight.w600,
              color: p.foreground,
            ),
          ),
          const SizedBox(height: 6),
          for (final s in steps)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 2),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Icon(
                    switch (s['status']) {
                      'completed' => Icons.check_circle,
                      'in_progress' => Icons.radio_button_checked,
                      _ => Icons.radio_button_unchecked,
                    },
                    size: 16,
                    color: switch (s['status']) {
                      'completed' => p.success,
                      'in_progress' => p.working,
                      _ => p.tertiary,
                    },
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      '${s['text']}',
                      style: TextStyle(
                        fontSize: 13,
                        color: s['status'] == 'completed'
                            ? p.muted
                            : p.foreground,
                        decoration: s['status'] == 'completed'
                            ? TextDecoration.lineThrough
                            : null,
                      ),
                    ),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }

  Widget _answeredRequest(AgentsPalette p, Map<String, dynamic> it) {
    final r = Map<String, dynamic>.from(it['request'] as Map? ?? const {});
    final answered = r['state'] == 'answered';
    return Row(
      children: [
        Icon(
          answered ? Icons.check : Icons.block,
          size: 15,
          color: answered ? p.success : p.tertiary,
        ),
        const SizedBox(width: 6),
        Expanded(
          child: Text(
            answered
                ? '${r['title']} → ${r['answer'] ?? 'answered'}'
                : '${r['title']} (no longer needed)',
            maxLines: 2,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(fontSize: 12, color: p.muted),
          ),
        ),
      ],
    );
  }

  Widget _toolGroup(AgentsPalette p, List<Map<String, dynamic>> tools) {
    final running = tools
        .where((t) => (t['tool'] as Map?)?['status'] == 'running')
        .length;
    final edits = <String>{};
    var added = 0, removed = 0;
    for (final it in tools) {
      for (final d in ((it['tool'] as Map?)?['diffs'] as List?) ?? const []) {
        if (d is Map) {
          edits.add(_base('${d['path']}'));
          added += (d['added'] as num?)?.toInt() ?? 0;
          removed += (d['removed'] as num?)?.toInt() ?? 0;
        }
      }
    }
    return AgentsCard(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (tools.length > 2 || edits.isNotEmpty)
            Padding(
              padding: const EdgeInsets.fromLTRB(14, 6, 14, 2),
              child: Text(
                [
                  '${tools.length} step${tools.length == 1 ? '' : 's'}',
                  if (running > 0) '$running running',
                  if (edits.isNotEmpty)
                    'edited ${edits.length} file${edits.length == 1 ? '' : 's'} (+$added −$removed)',
                ].join(' · '),
                style: TextStyle(
                  fontSize: 11,
                  color: p.tertiary,
                  fontWeight: FontWeight.w600,
                ),
              ),
            ),
          for (final it in tools) _tool(p, it),
        ],
      ),
    );
  }

  Widget _tool(AgentsPalette p, Map<String, dynamic> it) {
    final id = '${it['id']}';
    final tool = Map<String, dynamic>.from(it['tool'] as Map? ?? const {});
    final status = '${tool['status'] ?? ''}';
    final open = _expanded.contains(id);
    final input = '${tool['input'] ?? ''}';
    final output = '${tool['output'] ?? ''}';
    final diffs = [
      for (final d in (tool['diffs'] as List?) ?? const [])
        if (d is Map) d,
    ];
    final icon = switch (tool['kind']) {
      'exec' => Icons.terminal,
      'edit' => Icons.edit_outlined,
      'read' => Icons.description_outlined,
      'search' => Icons.search,
      'fetch' => Icons.public,
      'agent' => Icons.account_tree_outlined,
      _ => Icons.build_outlined,
    };
    final mono = TextStyle(
      fontFamily: kAgentsMono,
      fontSize: 12,
      color: p.muted,
      height: 1.35,
    );
    final agent = it['agent'] is Map ? it['agent'] as Map : null;
    final children = agent == null
        ? const <Map<String, dynamic>>[]
        : [
            for (final c in t.items)
              if (c['parent'] == id) c,
          ];
    final agentStatus = '${agent?['status'] ?? ''}';
    final shownStatus = agentStatus.isNotEmpty ? agentStatus : status;
    return InkWell(
      onTap: () =>
          setState(() => open ? _expanded.remove(id) : _expanded.add(id)),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 7),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Icon(icon, size: 16, color: p.muted),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    '${tool['title'] ?? tool['name'] ?? 'Tool'}',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 13, color: p.foreground),
                  ),
                ),
                if (diffs.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(right: 6),
                    child: Text.rich(
                      TextSpan(
                        children: [
                          TextSpan(
                            text:
                                '+${diffs.fold<int>(0, (a, d) => a + ((d['added'] as num?)?.toInt() ?? 0))} ',
                            style: TextStyle(color: p.diffAddFg),
                          ),
                          TextSpan(
                            text:
                                '−${diffs.fold<int>(0, (a, d) => a + ((d['removed'] as num?)?.toInt() ?? 0))}',
                            style: TextStyle(color: p.diffDelFg),
                          ),
                        ],
                      ),
                      style: const TextStyle(
                        fontSize: 12,
                        fontFamily: kAgentsMono,
                      ),
                    ),
                  ),
                if (agent != null)
                  Padding(
                    padding: const EdgeInsets.only(right: 6),
                    child: Text(
                      [
                        if ('${agent['type'] ?? ''}'.isNotEmpty)
                          '${agent['type']}',
                        if (agent['background'] == true) 'background',
                        if (children.isNotEmpty) '${children.length} steps',
                      ].join(' · '),
                      style: TextStyle(fontSize: 11, color: p.tertiary),
                    ),
                  ),
                switch (shownStatus) {
                  'running' => SizedBox.square(
                    dimension: 14,
                    child: CircularProgressIndicator(
                      strokeWidth: 1.6,
                      color: p.working,
                    ),
                  ),
                  'failed' => Icon(Icons.close, size: 16, color: p.danger),
                  'declined' => Icon(Icons.block, size: 16, color: p.warning),
                  _ => Icon(Icons.check, size: 16, color: p.success),
                },
              ],
            ),
            if (!open && input.isNotEmpty && tool['kind'] == 'exec')
              Padding(
                padding: const EdgeInsets.only(left: 24, top: 2),
                child: Text(
                  input,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: mono,
                ),
              ),
            if (agent != null &&
                '${agent['summary'] ?? ''}'.isNotEmpty &&
                !open)
              Padding(
                padding: const EdgeInsets.only(left: 24, top: 2),
                child: Text(
                  '${agent['summary']}',
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
              ),
            if (open) ...[
              if (input.isNotEmpty)
                _codeBox(p, input, mono.copyWith(color: p.foreground)),
              if (agent != null && '${agent['summary'] ?? ''}'.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: MarkdownView(
                    data: '${agent['summary']}',
                    selectable: false,
                  ),
                ),
              if (children.isNotEmpty)
                Container(
                  margin: const EdgeInsets.only(top: 6, left: 8),
                  padding: const EdgeInsets.only(left: 8),
                  decoration: BoxDecoration(
                    border: Border(left: BorderSide(color: p.border, width: 2)),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      for (final c
                          in children.length > 40
                              ? children.sublist(children.length - 40)
                              : children)
                        c['kind'] == 'tool'
                            ? _tool(p, c)
                            : Padding(
                                padding: const EdgeInsets.symmetric(
                                  vertical: 4,
                                ),
                                child: Text(
                                  '${c['text'] ?? ''}',
                                  maxLines: 6,
                                  overflow: TextOverflow.ellipsis,
                                  style: TextStyle(
                                    fontSize: 12,
                                    color: p.muted,
                                  ),
                                ),
                              ),
                    ],
                  ),
                ),
              for (final d in diffs)
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: DiffView(diff: '${d['patch'] ?? ''}', maxLines: 300),
                ),
              if (output.trim().isNotEmpty)
                _codeBox(p, output.trimRight(), mono),
            ],
          ],
        ),
      ),
    );
  }

  Widget _codeBox(AgentsPalette p, String text, TextStyle style) => Container(
    margin: const EdgeInsets.only(top: 6),
    padding: const EdgeInsets.all(10),
    constraints: const BoxConstraints(maxHeight: 280),
    decoration: BoxDecoration(
      color: p.codeBg,
      borderRadius: BorderRadius.circular(10),
      border: Border.all(color: p.border),
    ),
    child: SingleChildScrollView(child: Text(text, style: style)),
  );

  // --- dock: the agent waits for an answer ---

  Widget _dock(AgentsPalette p, Map<String, dynamic> item) {
    final id = '${item['id']}';
    final r = Map<String, dynamic>.from(item['request'] as Map);
    final questions = [
      for (final q in (r['questions'] as List?) ?? const [])
        if (q is Map) Map<String, dynamic>.from(q),
    ];
    final choices = [
      for (final c in (r['choices'] as List?) ?? const [])
        if (c is Map) c,
    ];
    final diffs = [
      for (final d in (r['diffs'] as List?) ?? const [])
        if (d is Map) d,
    ];
    final detail = '${r['detail'] ?? ''}'.trim();
    return Container(
      constraints: BoxConstraints(
        maxHeight: MediaQuery.sizeOf(context).height * 0.55,
      ),
      margin: const EdgeInsets.fromLTRB(10, 6, 10, 4),
      decoration: BoxDecoration(
        color: p.card,
        borderRadius: BorderRadius.circular(kAgentsCardRadius),
        border: Border.all(color: p.warning.withValues(alpha: 0.6), width: 1.4),
      ),
      child: SingleChildScrollView(
        padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Icon(
                  questions.isNotEmpty
                      ? Icons.help_outline
                      : Icons.shield_outlined,
                  size: 18,
                  color: p.warning,
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    '${r['title'] ?? 'The agent needs you'}',
                    style: TextStyle(
                      fontSize: 15,
                      fontWeight: FontWeight.w600,
                      color: p.foreground,
                    ),
                  ),
                ),
              ],
            ),
            if (detail.isNotEmpty && questions.isEmpty)
              _codeBox(
                p,
                detail,
                TextStyle(
                  fontFamily: kAgentsMono,
                  fontSize: 12,
                  color: p.foreground,
                ),
              ),
            for (final d in diffs)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: DiffView(diff: '${d['patch'] ?? ''}', maxLines: 80),
              ),
            if (questions.isNotEmpty)
              ..._questions(p, id, questions)
            else ...[
              const SizedBox(height: 10),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                alignment: WrapAlignment.end,
                children: [
                  for (final c in choices)
                    switch (c['kind']) {
                      'allow' => FilledButton(
                        onPressed: () => unawaited(
                          _answer({'request': id, 'choice': c['id']}),
                        ),
                        child: Text('${c['label']}'),
                      ),
                      'allow_always' => FilledButton.tonal(
                        onPressed: () => unawaited(
                          _answer({'request': id, 'choice': c['id']}),
                        ),
                        child: Text('${c['label']}'),
                      ),
                      _ => OutlinedButton(
                        onPressed: () => unawaited(
                          _answer({'request': id, 'choice': c['id']}),
                        ),
                        child: Text('${c['label']}'),
                      ),
                    },
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }

  List<Widget> _questions(
    AgentsPalette p,
    String id,
    List<Map<String, dynamic>> qs,
  ) {
    // One single-choice question answers on the first tap.
    final quick = qs.length == 1 && qs.first['multi'] != true;
    final out = <Widget>[];
    for (final q in qs) {
      final qid = '${q['id']}';
      final key = '$id|$qid';
      final sel = _selected.putIfAbsent(key, () => <String>{});
      final other = _other.putIfAbsent(key, TextEditingController.new);
      final multi = q['multi'] == true;
      if (qs.length > 1 ||
          '${q['question']}' != '${qs.first['question']}' ||
          qs.length == 1 && q['header'] != null) {
        out.add(
          Padding(
            padding: const EdgeInsets.only(top: 10, bottom: 4),
            child: Text(
              [
                if ('${q['header'] ?? ''}'.isNotEmpty) '${q['header']}',
                if (qs.length > 1) '${q['question']}',
              ].join(' · '),
              style: TextStyle(
                fontSize: 12,
                color: p.muted,
                fontWeight: FontWeight.w600,
              ),
            ),
          ),
        );
      }
      for (final o in (q['options'] as List?) ?? const []) {
        if (o is! Map) continue;
        final label = '${o['label']}';
        final on = sel.contains(label);
        out.add(
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: OutlinedButton(
              style: OutlinedButton.styleFrom(
                alignment: Alignment.centerLeft,
                minimumSize: const Size.fromHeight(48),
                padding: const EdgeInsets.symmetric(
                  horizontal: 14,
                  vertical: 10,
                ),
                backgroundColor: on ? p.primary.withValues(alpha: 0.12) : null,
                side: BorderSide(color: on ? p.primary : p.border),
                shape: RoundedRectangleBorder(
                  borderRadius: BorderRadius.circular(14),
                ),
              ),
              onPressed: () {
                if (quick) {
                  unawaited(
                    _answer({
                      'request': id,
                      'answers': {
                        qid: [label],
                      },
                    }),
                  );
                  return;
                }
                setState(() {
                  if (multi) {
                    on ? sel.remove(label) : sel.add(label);
                  } else {
                    sel
                      ..clear()
                      ..add(label);
                  }
                });
              },
              child: Row(
                children: [
                  if (multi) ...[
                    Icon(
                      on ? Icons.check_box : Icons.check_box_outline_blank,
                      size: 18,
                      color: p.primary,
                    ),
                    const SizedBox(width: 10),
                  ],
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          label,
                          style: TextStyle(
                            fontSize: 14,
                            color: p.foreground,
                            fontWeight: FontWeight.w500,
                          ),
                        ),
                        if ('${o['description'] ?? ''}'.isNotEmpty)
                          Text(
                            '${o['description']}',
                            style: TextStyle(fontSize: 12, color: p.muted),
                          ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
        );
      }
      if (q['other'] == true || ((q['options'] as List?)?.isEmpty ?? true)) {
        out.add(
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: TextField(
              controller: other,
              minLines: 1,
              maxLines: 4,
              decoration: InputDecoration(
                isDense: true,
                hintText: 'Or type your own answer',
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(14),
                ),
                suffixIcon: quick
                    ? IconButton(
                        icon: const Icon(Icons.send),
                        onPressed: () {
                          final text = other.text.trim();
                          if (text.isEmpty) return;
                          unawaited(
                            _answer({
                              'request': id,
                              'answers': {
                                qid: [text],
                              },
                            }),
                          );
                        },
                      )
                    : null,
              ),
            ),
          ),
        );
      }
    }
    out.add(
      Padding(
        padding: const EdgeInsets.only(top: 10),
        child: Row(
          mainAxisAlignment: MainAxisAlignment.end,
          children: [
            TextButton(
              onPressed: () => unawaited(_answer({'request': id})),
              child: const Text('Dismiss'),
            ),
            if (!quick) ...[
              const SizedBox(width: 8),
              FilledButton(
                onPressed: () {
                  final answers = <String, List<String>>{};
                  for (final q in qs) {
                    final key = '$id|${q['id']}';
                    final v = [...?_selected[key]];
                    final typed = _other[key]?.text.trim() ?? '';
                    if (typed.isNotEmpty) v.add(typed);
                    if (v.isNotEmpty) answers['${q['id']}'] = v;
                  }
                  unawaited(_answer({'request': id, 'answers': answers}));
                },
                child: const Text('Answer'),
              ),
            ],
          ],
        ),
      ),
    );
    return out;
  }

  // --- composer ---

  Widget _composer(AgentsPalette p, {required bool blocked}) {
    final info = t.info;
    final models = [
      for (final m in (info['models'] as List?) ?? const [])
        if (m is Map) m,
    ];
    final modes = [
      for (final m in (info['modes'] as List?) ?? const [])
        if (m is Map) m,
    ];
    final model = '${info['model'] ?? ''}';
    final mode = '${info['mode'] ?? ''}';
    final effort = '${info['effort'] ?? ''}';
    final modelName = models.firstWhere(
      (m) => m['id'] == model,
      orElse: () => {'name': model},
    )['name'];
    final modeName = modes.firstWhere(
      (m) => m['id'] == mode,
      orElse: () => {'name': mode},
    )['name'];
    final yolo = _isYolo(mode, '$modeName');
    final working = t.working;
    return Container(
      decoration: BoxDecoration(
        color: p.card,
        border: Border(top: BorderSide(color: p.border)),
      ),
      padding: const EdgeInsets.fromLTRB(10, 6, 10, 8),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Align(
            alignment: Alignment.centerLeft,
            child: Wrap(
              runSpacing: 6,
              children: [
                _pill(
                  p,
                  icon: Icons.auto_awesome,
                  label: [
                    '$modelName'.isEmpty ? 'Model' : '$modelName',
                    if (effort.isNotEmpty) effort,
                  ].join(' · '),
                  onTap: models.isEmpty
                      ? null
                      : () => unawaited(_pickModel(models, model, effort)),
                ),
                _pill(
                  p,
                  icon: yolo ? Icons.bolt : Icons.shield_outlined,
                  label: '$modeName'.isEmpty ? 'Mode' : '$modeName',
                  color: yolo ? p.danger : null,
                  onTap: modes.isEmpty
                      ? null
                      : () => unawaited(_pickMode(modes, mode)),
                ),
                _pill(
                  p,
                  key: const ValueKey('pill-answers'),
                  icon: _answerMode() == 'unattended'
                      ? Icons.smart_toy_outlined
                      : Icons.person_outline,
                  label: _answerLabel(),
                  onTap: () => unawaited(_pickInteraction()),
                ),
                _pill(
                  p,
                  key: const ValueKey('pill-loop'),
                  icon: Icons.all_inclusive,
                  label: info['loop'] == true ? 'Loop on' : 'Loop off',
                  color: info['loop'] == true ? p.primary : null,
                  onTap: () => unawaited(_pickLoop()),
                ),
                for (final l in _limits(info)) _limitPill(p, l),
                if (info['usage'] is Map &&
                    ((info['usage'] as Map)['context_size'] as num? ?? 0) > 0)
                  _pill(
                    p,
                    icon: Icons.data_usage,
                    label: _contextLabel(info['usage'] as Map),
                  ),
              ],
            ),
          ),
          ValueListenableBuilder<TextEditingValue>(
            valueListenable: _input,
            builder: (context, v, _) => _slashSuggestions(p, v.text),
          ),
          const SizedBox(height: 6),
          Row(
            crossAxisAlignment: CrossAxisAlignment.end,
            children: [
              Expanded(
                child: TextField(
                  key: const ValueKey('chat-input'),
                  controller: _input,
                  focusNode: _focus,
                  minLines: 1,
                  maxLines: 6,
                  textInputAction: TextInputAction.newline,
                  enabled: !blocked,
                  decoration: InputDecoration(
                    isDense: true,
                    hintText: blocked
                        ? 'Answer the agent above first'
                        : working
                        ? 'Add to the running turn…'
                        : 'Message ${info['provider_name'] ?? 'the agent'}… (/ for commands)',
                    filled: true,
                    fillColor: p.subtle.withValues(alpha: 0.6),
                    border: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(20),
                      borderSide: BorderSide.none,
                    ),
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 14,
                      vertical: 11,
                    ),
                  ),
                  onSubmitted: (_) => unawaited(_send()),
                ),
              ),
              const SizedBox(width: 8),
              if (working)
                IconButton.filled(
                  key: const ValueKey('chat-stop'),
                  tooltip: 'Stop',
                  style: IconButton.styleFrom(backgroundColor: p.danger),
                  icon: const Icon(Icons.stop),
                  onPressed: () => unawaited(
                    _run(() => client.action(t.host, t.id, 'cancel')),
                  ),
                ),
              if (working) const SizedBox(width: 6),
              ValueListenableBuilder<TextEditingValue>(
                valueListenable: _input,
                builder: (context, v, _) => working && v.text.trim().isEmpty
                    ? const SizedBox.shrink()
                    : IconButton.filled(
                        key: const ValueKey('chat-send'),
                        tooltip: 'Send',
                        icon: _sending
                            ? const SizedBox.square(
                                dimension: 18,
                                child: CircularProgressIndicator(
                                  strokeWidth: 2,
                                ),
                              )
                            : const Icon(Icons.arrow_upward),
                        onPressed: blocked ? null : () => unawaited(_send()),
                      ),
              ),
            ],
          ),
        ],
      ),
    );
  }

  /// Slash commands matching what is typed ("/co" → /compact).
  Widget _slashSuggestions(AgentsPalette p, String text) {
    if (!text.startsWith('/') || text.contains(' ') || text.contains('\n')) {
      return const SizedBox.shrink();
    }
    final q = text.substring(1).toLowerCase();
    final cmds = [
      for (final c in (t.info['commands'] as List?) ?? const [])
        if (c is Map && '${c['name']}'.toLowerCase().startsWith(q)) c,
    ];
    if (cmds.isEmpty) return const SizedBox.shrink();
    return ConstrainedBox(
      constraints: const BoxConstraints(maxHeight: 220),
      child: Material(
        type: MaterialType.transparency,
        child: ListView(
          shrinkWrap: true,
          padding: const EdgeInsets.only(top: 4),
          children: [
            for (final c in cmds.take(30))
              ListTile(
                key: ValueKey('slash-${c['name']}'),
                dense: true,
                visualDensity: VisualDensity.compact,
                title: Text(
                  '/${c['name']}${'${c['hint'] ?? ''}'.isEmpty ? '' : ' ${c['hint']}'}',
                  style: const TextStyle(fontFamily: kAgentsMono, fontSize: 13),
                ),
                subtitle: '${c['description'] ?? ''}'.isEmpty
                    ? null
                    : Text(
                        '${c['description']}',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                onTap: () {
                  _input.text = '/${c['name']} ';
                  _input.selection = TextSelection.collapsed(
                    offset: _input.text.length,
                  );
                  _focus.requestFocus();
                },
              ),
          ],
        ),
      ),
    );
  }

  /// The mode questions follow now: the chat's own, or its device's.
  String _answerMode() {
    final own = '${t.info['interaction'] ?? ''}';
    if (own == 'attended' || own == 'unattended') return own;
    return widget.deviceMode?.call(t.host) ?? '';
  }

  String _answerLabel() {
    final own = '${t.info['interaction'] ?? ''}';
    final mode = _answerMode();
    final name = switch (mode) {
      'attended' => 'Attended',
      'unattended' => 'Unattended',
      _ => 'Answers',
    };
    return own.isEmpty ? '$name · device' : name;
  }

  Future<void> _pickLoop() async {
    final change = await showModalBottomSheet<Map<String, dynamic>>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (_) => LoopSheet(info: t.info),
    );
    if (change != null) await _configure(change);
  }

  /// The sign-in's limit windows: what the chat reported, else its device's readout.
  List<Map> _limits(Map info) {
    final own = [
      for (final l in (info['limits'] as List?) ?? const [])
        if (l is Map) l,
    ];
    return own.isNotEmpty ? own : _signinLimits;
  }

  Widget _limitPill(AgentsPalette p, Map l) {
    final used = ((l['used_percent'] as num?)?.toDouble() ?? 0).clamp(0, 100);
    final left = (100 - used).round();
    final color = left <= 10
        ? p.danger
        : left <= 30
        ? p.warning
        : p.success;
    final resets = (l['resets_at'] as num?)?.toInt() ?? 0;
    final window = _windowName('${l['window'] ?? ''}');
    return Tooltip(
      message: [
        '$window: $left% left',
        if (resets > 0)
          agentsResetLabel(
            DateTime.fromMillisecondsSinceEpoch(resets * 1000),
            DateTime.now(),
          ),
      ].join(', '),
      triggerMode: TooltipTriggerMode.tap,
      child: _pill(
        p,
        key: ValueKey('pill-limit-${l['window']}'),
        icon: Icons.speed,
        label: '$window $left%',
        color: color,
      ),
    );
  }

  Future<void> _pickInteraction() async {
    final cur = '${t.info['interaction'] ?? ''}';
    final device = widget.deviceMode?.call(t.host) ?? '';
    final picked = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (c) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            for (final (v, title, sub) in const [
              (
                '',
                'Follow the device',
                'Use the device\'s mode (~/.agent-mode), like terminal agents.',
              ),
              (
                'attended',
                'Attended',
                'Wait two minutes for your answer, then pick the recommended option.',
              ),
              (
                'unattended',
                'Unattended',
                'Answer questions at once with the recommended option.',
              ),
            ])
              ListTile(
                leading: Icon(
                  v == cur
                      ? Icons.radio_button_checked
                      : Icons.radio_button_off,
                ),
                title: Text(
                  v.isEmpty && device.isNotEmpty
                      ? '$title (now ${device == 'unattended' ? 'unattended' : 'attended'})'
                      : title,
                ),
                subtitle: Text(sub),
                onTap: () => Navigator.pop(c, v),
              ),
            const Padding(
              padding: EdgeInsets.fromLTRB(16, 4, 16, 12),
              child: Text('Permissions always wait for you unless YOLO is on.'),
            ),
          ],
        ),
      ),
    );
    if (picked != null && picked != cur) {
      await _configure({'interaction': picked});
    }
  }

  Widget _pill(
    AgentsPalette p, {
    Key? key,
    required IconData icon,
    required String label,
    Color? color,
    VoidCallback? onTap,
    bool menu = true,
  }) {
    final c = color ?? p.muted;
    return Padding(
      key: key,
      padding: const EdgeInsets.only(right: 6),
      child: Material(
        color: color == null
            ? p.subtle.withValues(alpha: 0.6)
            : c.withValues(alpha: 0.14),
        borderRadius: BorderRadius.circular(999),
        child: InkWell(
          borderRadius: BorderRadius.circular(999),
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 11),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                const SizedBox(height: 30),
                Icon(icon, size: 14, color: c),
                const SizedBox(width: 5),
                ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 200),
                  child: Text(
                    label,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 12,
                      color: color ?? p.foreground,
                      fontWeight: FontWeight.w500,
                    ),
                  ),
                ),
                if (onTap != null && menu)
                  Icon(Icons.arrow_drop_down, size: 16, color: c),
              ],
            ),
          ),
        ),
      ),
    );
  }

  Future<void> _pickModel(List<Map> models, String model, String effort) async {
    final r = await showModalBottomSheet<Map<String, String>>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (c) => ModelSheet(models: models, model: model, effort: effort),
    );
    if (r == null) return;
    await _configure({
      if (r['model'] != model) 'model': r['model'],
      if ((r['effort'] ?? '') != effort && (r['effort'] ?? '').isNotEmpty)
        'effort': r['effort'],
    });
  }

  Future<void> _pickMode(List<Map> modes, String mode) async {
    final picked = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (c) => ModeSheet(modes: modes, mode: mode),
    );
    if (picked != null && picked != mode) await _configure({'mode': picked});
  }
}

bool _isYolo(String id, String name) =>
    id == 'covey-yolo' ||
    id == 'yolo' ||
    id == 'bypassPermissions' ||
    name.toLowerCase().contains('yolo');

/// Short names for limit windows: 5h, wk, mo, and the model group when there is one.
String _windowName(String w) {
  final lower = w.toLowerCase();
  final group = w.contains('·') ? ' ${w.split('·').last.trim()}' : '';
  if (lower.startsWith('5h') || lower.startsWith('5-hour')) return '5h$group';
  if (lower.startsWith('week')) return 'wk$group';
  if (lower.startsWith('month')) return 'mo$group';
  if (lower.startsWith('day')) return 'day$group';
  return w;
}

String _contextLabel(Map usage) {
  final used = (usage['context_used'] as num?)?.toDouble() ?? 0;
  final size = (usage['context_size'] as num?)?.toDouble() ?? 1;
  return 'context ${(used * 100 / size).clamp(0, 100).round()}%';
}

String _base(String path) {
  final i = path.lastIndexOf('/');
  return i >= 0 ? path.substring(i + 1) : path;
}

String _shortPath(String path) {
  final parts = path.split('/').where((s) => s.isNotEmpty).toList();
  if (parts.length <= 2) return path;
  return '…/${parts.sublist(parts.length - 2).join('/')}';
}

String _shellQuote(String s) => RegExp(r'^[A-Za-z0-9_./=:@%+-]+$').hasMatch(s)
    ? s
    : "'${s.replaceAll("'", "'\\''")}'";

/// Picks a model and, when the model offers them, an effort.
class ModelSheet extends StatefulWidget {
  const ModelSheet({
    super.key,
    required this.models,
    required this.model,
    required this.effort,
    this.title = 'Model',
    this.offerDefault = false,
    this.defaultModel = '',
    this.offerCustom = false,
  });

  final List<Map> models;
  final String model;
  final String effort;
  final String title;

  /// New chat: "Agent's default" (an empty model) leads the list; [defaultModel] is the model
  /// it would be (from the sign-in's last chat), whose efforts are offered.
  final bool offerDefault;
  final String defaultModel;

  /// New chat: any model ID the agent accepts, for an agent that has not listed its models yet.
  final bool offerCustom;

  @override
  State<ModelSheet> createState() => _ModelSheetState();
}

class _ModelSheetState extends State<ModelSheet> {
  late String model = widget.model;
  late String effort = widget.effort;
  late final custom = TextEditingController(
    text: widget.models.any((m) => m['id'] == widget.model) ? '' : widget.model,
  );

  @override
  void dispose() {
    custom.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final shown = model.isEmpty ? widget.defaultModel : model;
    final current = widget.models.firstWhere(
      (m) => m['id'] == shown,
      orElse: () => const {},
    );
    final efforts = [
      for (final e in (current['efforts'] as List?) ?? const []) '$e',
    ];
    final defaultName = widget.models.firstWhere(
      (m) => m['id'] == widget.defaultModel,
      orElse: () => const {},
    )['name'];
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.8,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
              child: Text(
                widget.title,
                style: Theme.of(context).textTheme.titleMedium,
              ),
            ),
            Flexible(
              child: ListView(
                shrinkWrap: true,
                children: [
                  if (widget.offerDefault)
                    ListTile(
                      key: const ValueKey('model-default'),
                      dense: true,
                      selected: model.isEmpty,
                      leading: Icon(
                        model.isEmpty
                            ? Icons.radio_button_checked
                            : Icons.radio_button_unchecked,
                      ),
                      title: const Text("Agent's default"),
                      subtitle: Text(
                        defaultName != null
                            ? 'Last time: $defaultName'
                            : widget.models.isEmpty
                            ? 'Its models show here after its first chat on this device'
                            : 'What the agent is set to use',
                      ),
                      onTap: () => setState(() {
                        model = '';
                        custom.clear();
                      }),
                    ),
                  for (final m in widget.models)
                    ListTile(
                      dense: true,
                      selected: m['id'] == model,
                      leading: Icon(
                        m['id'] == model
                            ? Icons.radio_button_checked
                            : Icons.radio_button_unchecked,
                      ),
                      title: Text('${m['name'] ?? m['id']}'),
                      subtitle: '${m['description'] ?? ''}'.isEmpty
                          ? null
                          : Text(
                              '${m['description']}',
                              maxLines: 2,
                              overflow: TextOverflow.ellipsis,
                            ),
                      onTap: () => setState(() {
                        model = '${m['id']}';
                        custom.clear();
                      }),
                    ),
                  if (widget.offerCustom)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
                      child: TextField(
                        key: const ValueKey('model-custom'),
                        controller: custom,
                        decoration: const InputDecoration(
                          isDense: true,
                          labelText: 'Other model ID',
                          prefixIcon: Icon(Icons.edit_outlined, size: 18),
                        ),
                        onChanged: (v) => setState(() {
                          final t = v.trim();
                          model = t;
                          if (t.isNotEmpty) effort = '';
                        }),
                      ),
                    ),
                ],
              ),
            ),
            if (efforts.isNotEmpty) ...[
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 8, 20, 6),
                child: Text(
                  'Effort',
                  style: TextStyle(color: p.muted, fontSize: 12),
                ),
              ),
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 16),
                child: Wrap(
                  spacing: 6,
                  children: [
                    if (widget.offerDefault)
                      ChoiceChip(
                        key: const ValueKey('effort-default'),
                        label: const Text('default'),
                        selected: effort.isEmpty,
                        onSelected: (_) => setState(() => effort = ''),
                      ),
                    for (final e in efforts)
                      ChoiceChip(
                        key: ValueKey('effort-$e'),
                        label: Text(e),
                        selected: e == effort,
                        onSelected: (_) => setState(() => effort = e),
                      ),
                  ],
                ),
              ),
            ],
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
              child: FilledButton(
                key: const ValueKey('model-use'),
                onPressed: () => Navigator.pop(context, {
                  'model': model,
                  // An effort the chosen model does not offer is dropped.
                  'effort': efforts.contains(effort) ? effort : '',
                }),
                child: const Text('Use'),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Picks a permission mode; YOLO is marked in the danger colour.
class ModeSheet extends StatelessWidget {
  const ModeSheet({super.key, required this.modes, required this.mode});

  final List<Map> modes;
  final String mode;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return SafeArea(
      child: ListView(
        shrinkWrap: true,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
            child: Text(
              'Permissions',
              style: Theme.of(context).textTheme.titleMedium,
            ),
          ),
          for (final m in modes)
            ListTile(
              selected: m['id'] == mode,
              leading: Icon(
                _isYolo('${m['id']}', '${m['name']}')
                    ? Icons.bolt
                    : Icons.shield_outlined,
                color: _isYolo('${m['id']}', '${m['name']}') ? p.danger : null,
              ),
              title: Text('${m['name'] ?? m['id']}'),
              subtitle: '${m['description'] ?? ''}'.isEmpty
                  ? null
                  : Text('${m['description']}'),
              trailing: m['id'] == mode ? const Icon(Icons.check) : null,
              onTap: () => Navigator.pop(context, '${m['id']}'),
            ),
        ],
      ),
    );
  }
}

/// The chat agent's MCP servers, with switches where the agent lets Covey change them.
class McpSheet extends StatefulWidget {
  const McpSheet({
    super.key,
    required this.client,
    required this.host,
    required this.id,
    this.embedded = false,
  });

  final ChatClient client;
  final String? host;
  final String id;

  /// Shown inside the Context sheet's tab: no title, the tab's height.
  final bool embedded;

  @override
  State<McpSheet> createState() => _McpSheetState();
}

class _McpSheetState extends State<McpSheet> {
  Map<String, dynamic>? list;
  String? error;
  final busy = <String>{};

  /// Servers whose tool list is open.
  final open = <String>{};

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final l = await widget.client.mcp(widget.host, widget.id);
      if (mounted) setState(() => list = l);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _set(String name, bool on) async {
    setState(() => busy.add(name));
    try {
      final l = await widget.client.setMcp(widget.host, widget.id, name, on);
      if (mounted) setState(() => list = l);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => busy.remove(name));
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final l = list;
    final servers = [
      for (final s in (l?['servers'] as List?) ?? const [])
        if (s is Map) s,
    ];
    final canToggle = l?['can_toggle'] == true;
    final active = servers.where((s) => s['enabled'] == true).toList();
    final toolCount = active.fold<int>(
      0,
      (n, s) => n + ((s['tools'] as List?)?.length ?? 0),
    );
    final body = Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (!widget.embedded)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
            child: Text(
              'MCP servers',
              style: Theme.of(context).textTheme.titleLarge,
            ),
          ),
        if (servers.isNotEmpty)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 12, 20, 4),
            child: Text(
              '${active.length} of ${servers.length} servers on'
              '${toolCount > 0 ? ' · $toolCount tools' : ''}. Tap a server\'s tool count to list them.',
              key: const ValueKey('mcp-summary'),
              style: TextStyle(fontSize: 12, color: p.muted),
            ),
          ),
        if (error != null)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 20),
            child: Text(error!, style: TextStyle(color: p.danger)),
          ),
        if (l == null && error == null)
          const Padding(
            padding: EdgeInsets.all(24),
            child: Center(child: CircularProgressIndicator(strokeWidth: 2)),
          ),
        if (l != null && servers.isEmpty)
          Padding(
            padding: const EdgeInsets.all(20),
            child: Text(
              'No MCP servers configured.',
              style: TextStyle(color: p.muted),
            ),
          ),
        Flexible(
          child: ListView(
            shrinkWrap: true,
            children: [
              for (final s in servers) ...[
                SwitchListTile(
                  key: ValueKey('mcp-${s['name']}'),
                  value: s['enabled'] == true,
                  onChanged: !canToggle || busy.contains('${s['name']}')
                      ? null
                      : (v) => unawaited(_set('${s['name']}', v)),
                  secondary: Icon(
                    switch ('${s['status']}') {
                      'connected' => Icons.check_circle,
                      'failed' => Icons.error_outline,
                      'needs-auth' => Icons.key,
                      'disabled' => Icons.pause_circle_outline,
                      _ => Icons.circle_outlined,
                    },
                    color: switch ('${s['status']}') {
                      'connected' => p.success,
                      'failed' => p.danger,
                      'needs-auth' => p.warning,
                      _ => p.muted,
                    },
                  ),
                  title: Text('${s['name']}'),
                  subtitle: Text(
                    [
                      '${s['status']}',
                      if ('${s['transport'] ?? ''}'.isNotEmpty)
                        '${s['transport']}',
                      if ('${s['scope'] ?? ''}'.isNotEmpty) '${s['scope']}',
                      if ((s['tools'] as List?)?.isNotEmpty == true)
                        '${(s['tools'] as List).length} tools',
                      if ('${s['error'] ?? ''}'.isNotEmpty) '${s['error']}',
                    ].join(' · '),
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                  ),
                ),
                if ((s['tools'] as List?)?.isNotEmpty == true)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(64, 0, 16, 6),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        InkWell(
                          key: ValueKey('mcp-tools-${s['name']}'),
                          borderRadius: BorderRadius.circular(8),
                          onTap: () => setState(() {
                            final n = '${s['name']}';
                            if (!open.remove(n)) open.add(n);
                          }),
                          child: Padding(
                            padding: const EdgeInsets.symmetric(vertical: 4),
                            child: Row(
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                Icon(
                                  open.contains('${s['name']}')
                                      ? Icons.expand_less
                                      : Icons.expand_more,
                                  size: 16,
                                  color: p.primary,
                                ),
                                const SizedBox(width: 4),
                                Text(
                                  '${(s['tools'] as List).length} tools',
                                  style: TextStyle(
                                    fontSize: 12,
                                    color: p.primary,
                                    fontWeight: FontWeight.w600,
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ),
                        if (open.contains('${s['name']}'))
                          Wrap(
                            spacing: 6,
                            runSpacing: 6,
                            children: [
                              for (final tool in s['tools'] as List)
                                Container(
                                  padding: const EdgeInsets.symmetric(
                                    horizontal: 8,
                                    vertical: 3,
                                  ),
                                  decoration: BoxDecoration(
                                    color: p.subtle,
                                    borderRadius: BorderRadius.circular(6),
                                  ),
                                  child: Text(
                                    '$tool',
                                    style: TextStyle(
                                      fontFamily: kAgentsMono,
                                      fontSize: 11,
                                      color: p.foreground,
                                    ),
                                  ),
                                ),
                            ],
                          ),
                      ],
                    ),
                  ),
              ],
            ],
          ),
        ),
        if ('${l?['note'] ?? ''}'.isNotEmpty)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 8, 20, 12),
            child: Text(
              '${l!['note']}',
              style: TextStyle(fontSize: 12, color: p.muted),
            ),
          ),
      ],
    );
    if (widget.embedded) return body;
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.8,
        ),
        child: body,
      ),
    );
  }
}

/// A copy button for a prompt or an agent's reply: shown on hover with a mouse (over the
/// message, so nothing moves), and as a small button under it on touch screens.
extension CopyableMessage on Widget {
  Widget copyable(String text, {bool end = false, Key? key}) =>
      _Copyable(key: key, text: text, end: end, child: this);
}

class _Copyable extends StatefulWidget {
  const _Copyable({
    super.key,
    required this.text,
    required this.end,
    required this.child,
  });

  final String text;
  final bool end;
  final Widget child;

  @override
  State<_Copyable> createState() => _CopyableState();
}

class _CopyableState extends State<_Copyable> {
  bool hover = false;
  bool copied = false;

  Future<void> _copy() async {
    await Clipboard.setData(ClipboardData(text: widget.text));
    if (!mounted) return;
    setState(() => copied = true);
    await Future<void>.delayed(const Duration(milliseconds: 1400));
    if (mounted) setState(() => copied = false);
  }

  Widget _button(AgentsPalette p) => SizedBox(
    height: 26,
    width: 30,
    child: IconButton(
      key: const ValueKey('copy-button'),
      padding: EdgeInsets.zero,
      iconSize: 15,
      tooltip: copied ? 'Copied' : 'Copy',
      icon: Icon(
        copied ? Icons.check : Icons.copy_rounded,
        color: copied ? p.success : p.muted,
      ),
      onPressed: () => unawaited(_copy()),
    ),
  );

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    if (widget.text.trim().isEmpty) return widget.child;
    final mouse = RendererBinding.instance.mouseTracker.mouseIsConnected;
    if (!mouse) {
      return Column(
        crossAxisAlignment: widget.end
            ? CrossAxisAlignment.end
            : CrossAxisAlignment.start,
        children: [widget.child, _button(p)],
      );
    }
    if (widget.end) {
      // A prompt: the button sits left of the bubble while the pointer is over it.
      return MouseRegion(
        onEnter: (_) => setState(() => hover = true),
        onExit: (_) => setState(() => hover = false),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Visibility.maintain(visible: hover || copied, child: _button(p)),
            Flexible(child: widget.child),
          ],
        ),
      );
    }
    return MouseRegion(
      onEnter: (_) => setState(() => hover = true),
      onExit: (_) => setState(() => hover = false),
      child: Stack(
        clipBehavior: Clip.none,
        children: [
          widget.child,
          if (hover || copied)
            Positioned(
              top: 0,
              right: 0,
              child: Material(
                color: p.screen.withValues(alpha: 0.9),
                shape: const CircleBorder(),
                child: _button(p),
              ),
            ),
        ],
      ),
    );
  }
}
