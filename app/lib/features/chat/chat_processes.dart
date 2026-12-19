/// What a chat started that still runs (shells, browsers, servers, zombies): the count badge on chat rows, project tiles and Quick chats, and the sheet that shows each one's CPU and memory use and stops it.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/formatters.dart';
import 'agents_style.dart';
import 'chat_client.dart';

/// Processes a chat started that still run or wait to be collected (the agent's MCP servers
/// are part of the agent and not counted).
int chatProcessCount(Map info) => (info['processes'] as num?)?.toInt() ?? 0;

/// "3 processes".
String processCountLabel(int n) => n == 1 ? '1 process' : '$n processes';

/// A compact count of what chats started, for rows and tiles: an icon and the number.
class ChatProcessBadge extends StatelessWidget {
  const ChatProcessBadge({super.key, required this.count, this.where});

  final int count;

  /// Says whose processes they are in the tooltip ("this chat", "chats in rok").
  final String? where;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Tooltip(
      message:
          '${processCountLabel(count)} started by ${where ?? 'this chat'} '
          '(shells, browsers, servers)',
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 4),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(Icons.memory, size: 13, color: p.muted),
            const SizedBox(width: 2),
            Text(
              '$count',
              style: TextStyle(
                fontSize: 11,
                color: p.muted,
                fontFeatures: const [FontFeature.tabularFigures()],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Opens the processes of chat [id] on [host] (null: this device).
Future<void> showChatProcesses(
  BuildContext context,
  ChatClient client,
  String? host,
  String id,
) => showModalBottomSheet<void>(
  context: context,
  showDragHandle: true,
  isScrollControlled: true,
  builder: (_) => ChatProcessesSheet(client: client, host: host, id: id),
);

/// Each process the chat started, with its CPU and memory use (refreshed every few seconds
/// while open) and Stop.
class ChatProcessesSheet extends StatefulWidget {
  const ChatProcessesSheet({
    super.key,
    required this.client,
    required this.host,
    required this.id,
  });

  final ChatClient client;
  final String? host;
  final String id;

  @override
  State<ChatProcessesSheet> createState() => _ChatProcessesSheetState();
}

class _ChatProcessesSheetState extends State<ChatProcessesSheet> {
  /// Last readings by chat, so reopening shows them at once.
  static final _cache = <String, Map<String, dynamic>>{};

  Map<String, dynamic>? _usage;
  String? _error;
  bool _slow = false;
  bool _reading = false;
  final _stopping = <int>{};
  Timer? _timer;

  String get _key => '${widget.host}|${widget.id}';

  @override
  void initState() {
    super.initState();
    _usage = _cache[_key];
    // A loading line only when the first reading takes a while.
    Timer(const Duration(milliseconds: 300), () {
      if (mounted && _usage == null) setState(() => _slow = true);
    });
    unawaited(_load());
    _timer = Timer.periodic(const Duration(seconds: 3), (_) => _load());
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  Future<void> _load() async {
    if (_reading || _stopping.isNotEmpty) return;
    _reading = true;
    try {
      final u = await widget.client.processes(widget.host, widget.id);
      if (!mounted || _stopping.isNotEmpty) return;
      _cache[_key] = u;
      if (mounted) {
        setState(() {
          _usage = u;
          _error = null;
        });
      }
    } catch (_) {
      if (mounted && _stopping.isEmpty) {
        setState(
          () => _error = 'Could not read processes. Check the connection.',
        );
      }
    } finally {
      _reading = false;
    }
  }

  Future<void> _stop(Map job) async {
    final pid = (job['pid'] as num).toInt();
    final startTicks = (job['start_ticks'] as num).toInt();
    final procs = (job['procs'] as num?)?.toInt() ?? 1;
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('Stop this process?'),
        content: Text(
          '${job['name']}'
          '${procs > 1 ? '\n\nThis also stops the ${procs - 1} process${procs - 1 == 1 ? '' : 'es'} it started.' : ''}'
          '\n\nAnything it has not saved is lost.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          TextButton(
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Stop'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    setState(() => _stopping.add(pid));
    try {
      final u = await widget.client.stopProcess(
        widget.host,
        widget.id,
        pid,
        startTicks,
      );
      _cache[_key] = u;
      if (mounted) {
        setState(() {
          _usage = u;
          _error = null;
        });
      }
    } catch (_) {
      if (mounted) {
        setState(
          () => _error =
              'Could not stop the process. Check the list and try again.',
        );
      }
    } finally {
      if (mounted) setState(() => _stopping.remove(pid));
    }
  }

  static String _cpu(Object? v) {
    final n = (v as num?)?.toDouble() ?? 0;
    if (n < 0.5) return '0%';
    return n < 10 ? '${n.toStringAsFixed(1)}%' : '${n.round()}%';
  }

  static String _mem(Object? v) => formatBytesCompact((v as num?) ?? 0);

  static IconData _icon(String kind) => switch (kind) {
    'shell' => Icons.terminal,
    'browser' => Icons.public,
    'zombie' => Icons.block,
    _ => Icons.settings_applications_outlined,
  };

  String _detail(Map job) {
    final kind = '${job['kind']}';
    final procs = (job['procs'] as num?)?.toInt() ?? 1;
    final zombies = (job['zombies'] as num?)?.toInt() ?? 0;
    return [
      switch (kind) {
        'shell' => 'Shell',
        'browser' =>
          job['headless'] == true ? 'Headless browser' : 'Browser window',
        'zombie' => 'Ended, not collected',
        _ => 'Program',
      },
      if (procs > 1) '$procs processes',
      if (zombies > 0 && kind != 'zombie') '$zombies ended',
      if (job['detached'] == true) 'Detached',
    ].join(' · ');
  }

  Widget _usageText(AgentsPalette p, Map job) => SizedBox(
    width: 76,
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.end,
      mainAxisSize: MainAxisSize.min,
      children: [
        Text(
          _cpu(job['cpu']),
          style: TextStyle(
            fontSize: 13,
            fontWeight: FontWeight.w600,
            color: ((job['cpu'] as num?) ?? 0) >= 100
                ? p.warning
                : p.foreground,
            fontFeatures: const [FontFeature.tabularFigures()],
          ),
        ),
        Text(
          _mem(job['rss']),
          style: TextStyle(
            fontSize: 11,
            color: p.muted,
            fontFeatures: const [FontFeature.tabularFigures()],
          ),
        ),
      ],
    ),
  );

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final u = _usage;
    final jobs = ((u?['jobs'] as List?) ?? const []).whereType<Map>().toList();
    final count = jobs.fold<int>(
      0,
      (n, job) => n + ((job['procs'] as num?)?.toInt() ?? 1),
    );
    final agent = u?['agent'] is Map ? u!['agent'] as Map : null;
    final helpers = ((u?['helpers'] as List?) ?? const [])
        .whereType<Map>()
        .toList();
    var helperCpu = 0.0;
    var helperRss = 0;
    for (final h in helpers) {
      helperCpu += (h['cpu'] as num?)?.toDouble() ?? 0;
      helperRss += (h['rss'] as num?)?.toInt() ?? 0;
    }
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.8,
        ),
        child: ListView(
          shrinkWrap: true,
          padding: const EdgeInsets.fromLTRB(0, 0, 0, 12),
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
              child: Text(
                u == null
                    ? 'Processes'
                    : jobs.isEmpty
                    ? 'Nothing else running'
                    : processCountLabel(count),
                style: Theme.of(context).textTheme.titleMedium,
              ),
            ),
            if (_error != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
                child: Text(_error!, style: TextStyle(color: p.danger)),
              ),
            if (u == null && _slow)
              const Padding(
                padding: EdgeInsets.all(20),
                child: Center(child: CircularProgressIndicator()),
              ),
            for (final job in jobs)
              ListTile(
                key: ValueKey('chat-process-${job['pid']}'),
                leading: Icon(_icon('${job['kind']}'), color: p.muted),
                title: Text(
                  '${job['name']}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
                subtitle: Text(_detail(job)),
                trailing: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    _usageText(p, job),
                    SizedBox(
                      width: 48,
                      child: '${job['kind']}' == 'zombie'
                          ? null
                          : _stopping.contains((job['pid'] as num).toInt())
                          ? const Center(
                              child: SizedBox(
                                width: 16,
                                height: 16,
                                child: CircularProgressIndicator(
                                  strokeWidth: 2,
                                ),
                              ),
                            )
                          : IconButton(
                              key: ValueKey('chat-process-stop-${job['pid']}'),
                              tooltip: 'Stop',
                              icon: Icon(
                                Icons.stop_circle_outlined,
                                color: p.danger,
                              ),
                              onPressed: () => unawaited(_stop(job)),
                            ),
                    ),
                  ],
                ),
              ),
            if (agent != null) ...[
              const Divider(height: 16),
              ListTile(
                dense: true,
                leading: Icon(Icons.smart_toy_outlined, color: p.muted),
                title: Text('Agent (${agent['name']})'),
                subtitle: const Text('Stop the chat to end it'),
                trailing: Padding(
                  padding: const EdgeInsets.only(right: 48),
                  child: _usageText(p, agent),
                ),
              ),
              if (helpers.isNotEmpty)
                ExpansionTile(
                  dense: true,
                  leading: Icon(Icons.extension_outlined, color: p.muted),
                  title: Text(
                    '${helpers.length} MCP server${helpers.length == 1 ? '' : 's'}',
                  ),
                  subtitle: const Text('Part of the agent'),
                  trailing: Padding(
                    padding: const EdgeInsets.only(right: 48),
                    child: _usageText(p, {'cpu': helperCpu, 'rss': helperRss}),
                  ),
                  children: [
                    for (final h in helpers)
                      ListTile(
                        dense: true,
                        contentPadding: const EdgeInsets.fromLTRB(56, 0, 16, 0),
                        title: Text(
                          '${h['name']}',
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        ),
                        trailing: Padding(
                          padding: const EdgeInsets.only(right: 48),
                          child: _usageText(p, h),
                        ),
                      ),
                  ],
                ),
            ],
          ],
        ),
      ),
    );
  }
}
