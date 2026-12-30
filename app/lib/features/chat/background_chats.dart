/// Background chats an agent started from a chat: the app-bar button with their count and state, the sheet that opens, keeps or deletes them, and Stop everything, which names what it ends.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';
import 'provider_mark.dart';

/// How many background chats a chat has, how many work and how many wait for the owner
/// (null: none).
({int total, int working, int waiting})? backgroundChatCounts(Map info) {
  final c = info['children'];
  if (c is! Map) return null;
  int n(String k) => (c[k] as num?)?.toInt() ?? 0;
  if (n('total') == 0) return null;
  return (total: n('total'), working: n('working'), waiting: n('waiting'));
}

String _count(int n, String what) => '$n $what${n == 1 ? '' : 's'}';

/// "4 helpers", "1 helper, 2 background tasks": what the agent runs beside its reply.
String helpersText(Map info) {
  final all = (info['background'] as num?)?.toInt() ?? 0;
  final helpers = ((info['background_tasks'] as List?) ?? const [])
      .where((t) => t is Map && t['kind'] == 'helper')
      .length;
  return [
    if (helpers > 0) _count(helpers, 'helper'),
    if (all > helpers) _count(all - helpers, 'background task'),
  ].join(', ');
}

/// What Stop everything ends besides the running reply (empty: nothing more).
String alsoStops(Map info) {
  final c = backgroundChatCounts(info);
  final busy = c == null ? 0 : c.working + c.waiting;
  return [
    if (((info['background'] as num?)?.toInt() ?? 0) > 0) helpersText(info),
    if (busy > 0) _count(busy, 'background chat'),
  ].join(', ');
}

/// Asks before ending the reply, the helpers and the background chats.
Future<bool> confirmStopEverything(BuildContext context, Map info) async {
  final working = '${info['status']}' == 'working';
  return await showDialog<bool>(
        context: context,
        builder: (c) => AlertDialog(
          title: const Text('Stop everything?'),
          content: Text(
            'This stops ${working ? 'the reply, ' : ''}${alsoStops(info)}. '
            'Files they already wrote stay.',
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(c, false),
              child: const Text('Cancel'),
            ),
            TextButton(
              key: const ValueKey('stop-everything'),
              onPressed: () => Navigator.pop(c, true),
              child: const Text('Stop everything'),
            ),
          ],
        ),
      ) ??
      false;
}

/// The app bar's button for a chat's background chats: their count, in the colour of their state.
class BackgroundChatsButton extends StatelessWidget {
  const BackgroundChatsButton({
    super.key,
    required this.counts,
    required this.onTap,
  });

  final ({int total, int working, int waiting}) counts;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final c = counts;
    final color = c.waiting > 0
        ? p.warning
        : c.working > 0
        ? p.working
        : p.muted;
    return IconButton(
      tooltip: [
        _count(c.total, 'background chat'),
        if (c.working > 0) '${c.working} working',
        if (c.waiting > 0) '${c.waiting} waiting for you',
      ].join(' · '),
      visualDensity: VisualDensity.compact,
      onPressed: onTap,
      icon: Badge(
        backgroundColor: color,
        textColor: p.dark ? Colors.black : Colors.white,
        label: Text('${c.total}'),
        child: Icon(Icons.forum_outlined, size: 20, color: color),
      ),
    );
  }
}

/// Lists the background chats of chat [id] on [host] (null: this device).
Future<void> showBackgroundChats(
  BuildContext context, {
  required ChatClient client,
  required String? host,
  required String id,
  required void Function(Map<String, dynamic> info) onOpen,
}) => showModalBottomSheet<void>(
  context: context,
  showDragHandle: true,
  isScrollControlled: true,
  builder: (_) =>
      BackgroundChatsSheet(client: client, host: host, id: id, onOpen: onOpen),
);

class BackgroundChatsSheet extends StatefulWidget {
  const BackgroundChatsSheet({
    super.key,
    required this.client,
    required this.host,
    required this.id,
    required this.onOpen,
  });

  final ChatClient client;
  final String? host;
  final String id;
  final void Function(Map<String, dynamic> info) onOpen;

  @override
  State<BackgroundChatsSheet> createState() => _BackgroundChatsSheetState();
}

class _BackgroundChatsSheetState extends State<BackgroundChatsSheet> {
  /// Last lists by chat, so reopening shows them at once.
  static final _cache = <String, List<Map<String, dynamic>>>{};

  List<Map<String, dynamic>>? _chats;
  String? _error;
  bool _slow = false;
  bool _reading = false;
  Timer? _slowTimer;
  Timer? _timer;

  String get _key => '${widget.host}|${widget.id}';

  @override
  void initState() {
    super.initState();
    _chats = _cache[_key];
    _slowTimer = Timer(const Duration(milliseconds: 300), () {
      if (mounted && _chats == null) setState(() => _slow = true);
    });
    unawaited(_load());
    _timer = Timer.periodic(const Duration(seconds: 3), (_) => _load());
  }

  @override
  void dispose() {
    _slowTimer?.cancel();
    _timer?.cancel();
    super.dispose();
  }

  Future<void> _load() async {
    if (_reading) return;
    _reading = true;
    try {
      final list = await widget.client.backgroundChats(widget.host, widget.id);
      _cache[_key] = list;
      if (mounted) {
        setState(() {
          _chats = list;
          _error = null;
        });
      }
    } catch (e) {
      if (mounted) setState(() => _error = agentsErrorText(e));
    } finally {
      _reading = false;
    }
  }

  Future<void> _change(Future<void> Function() run) async {
    try {
      await run();
      await _load();
    } catch (e) {
      if (mounted) setState(() => _error = agentsErrorText(e));
    }
  }

  Future<void> _delete(Map<String, dynamic> chat) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('Delete this background chat?'),
        content: Text(
          '“${chat['title']}”'
          '${chat['quick'] == true ? ' and the files in its temporary folder are' : ' is'} '
          'removed.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          TextButton(
            key: const ValueKey('background-chat-delete'),
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Delete'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    await _change(() => widget.client.delete(widget.host, '${chat['id']}'));
  }

  (String, Color) _state(AgentsPalette p, Map chat) {
    int n(String k) => (chat[k] as num?)?.toInt() ?? 0;
    return switch ('${chat['status']}') {
      'waiting' => ('Waiting for you', p.warning),
      'working' || 'starting' => ('Working', p.working),
      'error' => ('Failed', p.danger),
      _ when chat['secret_wait'] is Map => ('Waiting for you', p.warning),
      _ when n('retrying') > 0 || n('quota_wait') > 0 || n('background') > 0 =>
        ('Working', p.working),
      _ => ('Finished', p.muted),
    };
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final chats = _chats;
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
              padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
              child: Text(
                'Background chats',
                style: Theme.of(context).textTheme.titleMedium,
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
              child: Text(
                'Started by this chat’s agent. Unused ones go after 7 days.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ),
            if (_error != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
                child: Text(_error!, style: TextStyle(color: p.danger)),
              ),
            if (chats == null && _slow && _error == null)
              const Padding(
                padding: EdgeInsets.all(20),
                child: Center(child: CircularProgressIndicator()),
              ),
            if (chats != null && chats.isEmpty)
              const Padding(
                padding: EdgeInsets.fromLTRB(20, 8, 20, 12),
                child: Text('None left'),
              ),
            for (final chat in chats ?? const <Map<String, dynamic>>[])
              _row(p, chat),
          ],
        ),
      ),
    );
  }

  Widget _row(AgentsPalette p, Map<String, dynamic> chat) {
    final id = '${chat['id']}';
    final (state, color) = _state(p, chat);
    final account = '${chat['account_label'] ?? chat['account'] ?? ''}';
    return ListTile(
      key: ValueKey('background-chat-$id'),
      contentPadding: const EdgeInsets.only(left: 20, right: 8),
      leading: ProviderMark(
        providerId: '${chat['provider'] ?? ''}',
        size: 22,
        running: state == 'Working',
      ),
      title: Text(
        '${chat['title'] ?? 'Chat'}',
        maxLines: 2,
        overflow: TextOverflow.ellipsis,
      ),
      subtitle: Text.rich(
        TextSpan(
          children: [
            TextSpan(
              text: state,
              style: TextStyle(color: color),
            ),
            TextSpan(
              text: [
                '',
                '${chat['provider_name'] ?? chat['provider'] ?? ''}',
                if (account.isNotEmpty) account,
              ].join(' · '),
            ),
          ],
        ),
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: TextStyle(fontSize: 12, color: p.muted),
      ),
      onTap: () {
        Navigator.pop(context);
        widget.onOpen(chat);
      },
      trailing: PopupMenuButton<String>(
        key: ValueKey('background-chat-menu-$id'),
        tooltip: 'More',
        onSelected: (v) => unawaited(
          v == 'keep'
              ? _change(() => widget.client.action(widget.host, id, 'keep'))
              : _delete(chat),
        ),
        itemBuilder: (_) => [
          const PopupMenuItem(
            value: 'keep',
            child: Text('Keep as normal chat'),
          ),
          PopupMenuItem(
            value: 'delete',
            child: Text('Delete', style: TextStyle(color: p.danger)),
          ),
        ],
      ),
    );
  }
}
