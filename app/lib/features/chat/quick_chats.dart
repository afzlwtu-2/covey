// The Home and Agents chat cards show cached recent chats and open the shared chat workspace.
import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart';
import '../device_alerts.dart' show readHiddenDevices;
import 'agent_tiles.dart' show mergeKnownModels;
import 'agents_style.dart';
import 'chat_processes.dart';
import 'chat_client.dart';
import 'chat_list.dart' show AgentChatsTab, ChatOpenRequest, chatOpenRequests;
import 'chat_new.dart' show NewChatSheet, OpenChat;
import 'folder_chat_tile.dart' show chatBackgroundCount, isQuickChatInfo;
import 'provider_mark.dart';

class QuickAgentChats extends StatefulWidget {
  const QuickAgentChats({
    super.key,
    required this.core,
    required this.peers,
    this.onOpenAgents,
    this.onBackHome,
    this.selfId,
    this.client,
    this.count = 3,
    this.quickOnly = false,
  });

  /// Lists only Quick chats (chats without a project folder), for the Agents tab.
  final bool quickOnly;

  final CoreBridge core;
  final List peers;
  final String? selfId;

  /// Shows Projects for chats opened from Home.
  final VoidCallback? onOpenAgents;

  /// Shows Home again when a chat opened from here is closed.
  final VoidCallback? onBackHome;
  final ChatClient? client;
  final int count;

  @override
  State<QuickAgentChats> createState() => _QuickAgentChatsState();
}

class _QuickAgentChatsState extends State<QuickAgentChats>
    with WidgetsBindingObserver {
  ChatClient? _client;
  ChatSnapshot? _snap;
  Map<String, dynamic>? _local;

  /// Other devices' overviews Home read itself, with when: the snapshot only follows them
  /// while the Agents tab is open, so on its own Home kept a finished chat "working".
  final Map<String, ({DateTime at, Map<String, dynamic> body})> _remote = {};

  /// How old another device's chats may be before Home reads them again.
  static const _refreshAfter = Duration(seconds: 45);

  /// Past this, a device's chats are shown as last seen, never as working.
  static const _staleAfter = Duration(minutes: 2);
  Timer? _poll;

  /// Paired devices whose chats this device hides (Chats from devices → Hidden).
  Set<String> _hidden = {};

  /// Looks again soon while the agent is starting (its answers come from its file meanwhile).
  Timer? _retry;
  int _retries = 0;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    unawaited(_connect());
    _poll = Timer.periodic(
      const Duration(seconds: 15),
      (_) => unawaited(_load()),
    );
  }

  /// Home is built before the app has asked where the agent keeps its state; wait for that
  /// instead of giving up, or the card would only appear after Home is rebuilt.
  Future<void> _connect() async {
    var client = widget.client;
    final core = widget.core;
    if (client == null && core is LocalCore) {
      final local = core;
      try {
        await local.prepare();
      } catch (_) {
        return;
      }
      if (!mounted || local.stateDir.isEmpty) return;
      client = ChatClient('${local.stateDir}/chat.sock');
    }
    if (client == null || !mounted) return;
    setState(() => _client = client);
    // What the agent last saved shows at once, even while it is still starting.
    unawaited(
      client.snapshotFromDisk().then((saved) {
        if (saved != null && mounted && _snap == null) {
          setState(() => _snap = saved);
        }
      }),
    );
    await _load();
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _poll?.cancel();
    _retry?.cancel();
    if (widget.client == null) _client?.close();
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) unawaited(_load());
  }

  /// Reads the agent's snapshot (cheap: it answers from memory) and this device's chats. The
  /// snapshot carries the followed devices' chats, which the Agents tab keeps current.
  Future<void> _load() async {
    final client = _client;
    final life = WidgetsBinding.instance.lifecycleState;
    if (client == null ||
        !mounted ||
        (life != null && life != AppLifecycleState.resumed)) {
      return;
    }
    final snap = await client.snapshot();
    final hidden = await readHiddenDevices(widget.core);
    if (!mounted) return;
    setState(() {
      if (snap != null) _snap = snap;
      _hidden = hidden;
    });
    var live = snap != null && !snap.fromDisk;
    try {
      final o = await client.overview(null);
      if (mounted) setState(() => _local = o);
    } catch (_) {
      live = false;
    }
    await _refreshRemote(client);
    if (live) {
      _retries = 0;
    } else if (_retries < 45 && !(_retry?.isActive ?? false)) {
      _retries++;
      _retry = Timer(const Duration(seconds: 2), () => unawaited(_load()));
    }
  }

  /// Whether [host]'s last known overview shows an active chat that still needs polling.
  /// Idle sleeping phones are never woken by Home's background refresh.
  bool _hostHasActiveChat(String host) {
    final ov = _remote[host]?.body ?? _snap?.overviews[host];
    final sessions = ov?['sessions'];
    if (sessions is! List) return false;
    for (final s in sessions) {
      if (s is Map &&
          const {'working', 'waiting', 'starting'}.contains('${s['status']}')) {
        return true;
      }
    }
    return false;
  }

  /// Reads again the overviews of listed devices that currently have active chats and are
  /// older than [_refreshAfter].
  Future<void> _refreshRemote(ChatClient client) async {
    final now = DateTime.now();
    final due = [
      for (final host in _listedHosts())
        if (_hostHasActiveChat(host))
          if (_at(host) case final at
              when at == null || now.difference(at) > _refreshAfter)
            host,
    ];
    await Future.wait([
      for (final host in due)
        client
            .overview(host)
            .then((o) {
              if (mounted) {
                setState(() => _remote[host] = (at: DateTime.now(), body: o));
              }
            })
            .catchError((_) {}),
    ]);
  }

  /// When [host]'s chats were last read, by Home or through the snapshot.
  DateTime? _at(String host) {
    final a = _snap?.overviewAt(host);
    final b = _remote[host]?.at;
    if (a == null) return b;
    if (b == null) return a;
    return a.isAfter(b) ? a : b;
  }

  /// The paired devices whose chats Home lists: followed ones, and ones this device started
  /// chats on.
  Iterable<String> _listedHosts() sync* {
    final paired = {
      for (final p in widget.peers.whereType<Map>())
        if (p['status'] == 'paired' && p['id'] != widget.selfId) '${p['id']}',
    };
    final following = _snap?.following ?? const {};
    final started = _snap?.started ?? const {};
    for (final host in paired) {
      if (_hidden.contains(host)) continue;
      final f = following[host];
      if (f == 'on' || f == 'paused' || started.contains(host)) yield host;
    }
  }

  String _hostName(String? id) {
    if (id == null) return 'This device';
    for (final p in widget.peers.whereType<Map>()) {
      if (p['id'] == id) return '${p['name'] ?? id}';
    }
    return id;
  }

  /// The newest chats this device lists: all of its own and of followed devices, and the
  /// ones it started on other devices.
  List<(String?, Map<String, dynamic>)> get _chats =>
      _allChats.take(widget.count).toList();

  /// Every chat this device lists, newest first.
  List<(String?, Map<String, dynamic>)> get _allChats {
    final paired = {
      for (final p in widget.peers.whereType<Map>())
        if (p['status'] == 'paired' && p['id'] != widget.selfId) '${p['id']}',
    };
    final following = _snap?.following ?? const {};
    final started = _snap?.started ?? const {};
    final out = <(String?, Map<String, dynamic>)>[];
    for (final e in _overviews.entries) {
      final host = e.key;
      if (host != null && (!paired.contains(host) || _hidden.contains(host))) {
        continue;
      }
      final all =
          host == null ||
          following[host] == 'on' ||
          following[host] == 'paused';
      if (!all && !started.contains(host)) continue;
      for (final s in (e.value['sessions'] as List?) ?? const []) {
        if (s is Map &&
            (all || s['mine'] == true) &&
            (!widget.quickOnly || isQuickChatInfo(s))) {
          out.add((host, Map<String, dynamic>.from(s)));
        }
      }
    }
    int updated(Map m) => (m['updated'] as num?)?.toInt() ?? 0;
    out.sort((a, b) => updated(b.$2).compareTo(updated(a.$2)));
    return out;
  }

  Map<String?, Map<String, dynamic>> get _overviews => {
    ...?_snap?.overviews,
    for (final e in _remote.entries)
      if (_snap?.overviewAt(e.key) case final at
          when at == null || e.value.at.isAfter(at))
        e.key: e.value.body,
    null: ?_local,
  };

  void _open(String? host, String id) {
    if (widget.quickOnly) {
      unawaited(_openRecentWorkspace(ChatOpenRequest(host, id)));
      return;
    }
    chatOpenRequests.value = ChatOpenRequest(
      host,
      id,
      onBack: widget.onBackHome,
    );
    widget.onOpenAgents?.call();
  }

  Map<String, dynamic> _knownModels() {
    var known = <String, dynamic>{};
    for (final data in [
      ...(_snap?.overviews.values ?? const <Map<String, dynamic>>[]),
      for (final entry in _remote.values) entry.body,
    ]) {
      final models = data['known_models'];
      if (models is Map) known = mergeKnownModels(known, models);
    }
    return known;
  }

  Future<void> _newQuick() async {
    if (AgentChatsTab.usesSidebar(MediaQuery.sizeOf(context).width)) {
      await _openRecentWorkspace();
      return;
    }
    final open = await _pickNewQuick();
    if (open == null || !mounted) return;
    await _openRecentWorkspace(
      ChatOpenRequest(open.host, '${open.info['id']}'),
    );
  }

  Future<OpenChat?> _pickNewQuick() async {
    final client = _client;
    if (client == null) return null;
    return showModalBottomSheet<OpenChat>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => NewChatSheet(
        client: client,
        core: widget.core,
        host: const ChatHost(null, 'This device'),
        hosts: [
          const ChatHost(null, 'This device'),
          for (final p in widget.peers.whereType<Map>())
            if (p['status'] == 'paired' && p['id'] != widget.selfId)
              ChatHost.peer(p),
        ],
        quick: true,
        fallbackKnownModels: _knownModels(),
      ),
    );
  }

  Future<void> _openRecentWorkspace([ChatOpenRequest? initialChat]) async {
    final client = _client;
    if (client == null) return;
    await Navigator.of(context).push<void>(
      MaterialPageRoute(
        builder: (_) => Scaffold(
          resizeToAvoidBottomInset: false,
          backgroundColor: Colors.transparent,
          body: SafeArea(
            bottom: false,
            child: AgentChatsTab.recent(
              core: widget.core,
              peers: widget.peers,
              selfId: widget.selfId,
              client: client,
              initialChat: initialChat,
              initialSnapshot: _snap,
              initialOverviews: _overviews,
              initialHidden: _hidden,
            ),
          ),
        ),
      ),
    );
    if (mounted) unawaited(_load());
  }

  @override
  Widget build(BuildContext context) {
    if (_client == null) return const SizedBox.shrink();
    final chats = _chats;
    if (chats.isEmpty && !widget.quickOnly) {
      return const SizedBox.shrink();
    }
    final theme = Theme.of(context);
    final p = AgentsPalette.of(context);
    final now = DateTime.now();
    final manyHosts = chats.any((c) => c.$1 != null);
    return Card(
      key: ValueKey(widget.quickOnly ? 'quick-chats-card' : 'home-quick-chats'),
      child: Column(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 4, 8, 0),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    widget.quickOnly ? 'Quick chats' : 'Quick agent chats',
                    style: theme.textTheme.titleMedium,
                  ),
                ),
                if (widget.quickOnly)
                  TextButton.icon(
                    key: const ValueKey('quick-chat-new'),
                    onPressed: () => unawaited(_newQuick()),
                    icon: const Icon(Icons.add, size: 18),
                    label: const Text('New'),
                  )
                else
                  TextButton(
                    key: const ValueKey('home-all-chats'),
                    onPressed: widget.onOpenAgents,
                    child: const Text('All chats'),
                  ),
              ],
            ),
          ),
          if (chats.isEmpty)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
              child: Align(
                alignment: Alignment.centerLeft,
                child: Text(
                  'Ask any agent without picking a project folder.',
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
              ),
            ),
          for (final (host, info) in chats)
            _row(p, theme, host, info, now, manyHosts),
        ],
      ),
    );
  }

  Widget _row(
    AgentsPalette p,
    ThemeData theme,
    String? host,
    Map<String, dynamic> info,
    DateTime now,
    bool manyHosts,
  ) {
    final at = host == null ? null : _at(host);
    // A device not heard from lately: its chat may have finished long ago.
    final stale = at != null && now.difference(at) > _staleAfter;
    final status = '${info['status'] ?? ''}';
    final running = !stale && (status == 'working' || status == 'starting');
    final title = '${info['title'] ?? ''}'.isEmpty
        ? 'New chat'
        : '${info['title']}';
    final activity = '${info['activity'] ?? ''}';
    final updated = (info['updated'] as num?)?.toInt() ?? 0;
    final processes = stale ? 0 : chatProcessCount(info);
    final background = stale ? 0 : chatBackgroundCount(info);
    final detail = [
      switch (status) {
        _ when stale && (status == 'working' || status == 'starting') =>
          'Not heard from for ${agentsRelativeTime(at, now)}',
        'waiting' => 'Needs you',
        'error' => 'Stopped with an error',
        _ when running && activity.isNotEmpty => activity,
        _ when running => 'Working',
        _ when background > 0 =>
          background == 1 ? 'Background' : 'Background · $background',
        _ => '${info['provider_name'] ?? info['provider'] ?? ''}',
      },
      if (manyHosts) _hostName(host),
    ].where((s) => s.isNotEmpty).join(' · ');
    return ListTile(
      key: ValueKey('home-quick-chat-${info['id']}'),
      leading: ProviderMark(
        providerId: '${info['provider']}',
        size: 24,
        running: running,
      ),
      title: Text(
        title,
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: info['unread'] == true
            ? const TextStyle(fontWeight: FontWeight.w700)
            : null,
      ),
      subtitle: Text(
        detail,
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: TextStyle(
          color: status == 'error'
              ? p.danger
              : status == 'waiting'
              ? p.warning
              : (running || background > 0 ? p.working : null),
        ),
      ),
      trailing: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.end,
        children: [
          if (updated > 0)
            Text(
              agentsRelativeTime(
                DateTime.fromMillisecondsSinceEpoch(updated),
                now,
              ),
              style: theme.textTheme.bodySmall,
            ),
          if (processes > 0) ChatProcessBadge(count: processes),
        ],
      ),
      onTap: () => _open(host, '${info['id']}'),
    );
  }
}
