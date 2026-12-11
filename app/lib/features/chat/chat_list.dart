/// Agents tab: chats with coding agents on this device and paired devices (needs-you, working, recent), usage limits, new chats and resumes; a split view on wide screens, a pushed chat on phones.
library;

import 'dart:async';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart';
import '../agents_tab.dart';
import 'accounts_screen.dart';
import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_new.dart';
import 'chat_thread.dart';
import 'provider_mark.dart';
import 'tool_updates.dart';

/// The Agents tab.
/// A chat to open, from a tapped notification: [host] is the paired device it runs on
/// (null for this one).
class ChatOpenRequest {
  const ChatOpenRequest(this.host, this.id);
  final String? host;
  final String id;
}

/// Set when a chat's notification is tapped; the Agents tab opens that chat.
final chatOpenRequests = ValueNotifier<ChatOpenRequest?>(null);

class AgentChatsTab extends StatefulWidget {
  const AgentChatsTab({
    super.key,
    required this.core,
    required this.peers,
    this.selfId,
    this.onOpenTerminal,
    this.client,
    this.pollEvery = const Duration(seconds: 4),
  });

  final CoreBridge core;
  final List peers;
  final String? selfId;
  final void Function(Map<String, dynamic> peer)? onOpenTerminal;

  /// Overrides the socket client (tests).
  final ChatClient? client;
  final Duration pollEvery;

  @override
  State<AgentChatsTab> createState() => _AgentChatsTabState();
}

class _Chat {
  _Chat(this.host, this.info);
  final ChatHost host;
  final Map<String, dynamic> info;
  String get id => '${info['id']}';
  String get status => '${info['status'] ?? ''}';
  int get updated => (info['updated'] as num?)?.toInt() ?? 0;
}

class _AgentChatsTabState extends State<AgentChatsTab> {
  ChatClient? _client;
  String? _clientError;
  final _overviews = <String?, Map<String, dynamic>>{};
  final _errors = <String?, String>{};
  final _loading = <String?>{};
  List<Map<String, dynamic>> _quotas = [];
  String? _quotaHost;
  bool _quotaOpen = true;
  bool _quotaLoading = false;
  DateTime? _quotaAt;

  /// Agent CLI updates per device (null = this one); devices without the API are absent.
  final _updates = <String?, ToolUpdates>{};
  DateTime? _updatesAt;

  /// Host chip filter; [_all] shows every device.
  static const _all = '\u0000all';
  String? _filter = _all;

  ChatThread? _thread;

  /// A chat fills the screen (phones): only it is followed, the list waits.
  bool _routeOpen = false;
  Timer? _poll;
  Timer? _clock;
  bool _recentOpen = true;
  bool _lastWide = false;

  /// This device's subscriptions to paired devices' agent alerts (peer → on/paused), which
  /// also carry their chats' alerts; null until read.
  Map<String, String>? _following;
  final Set<String> _notifyBusy = {};

  /// Devices whose "notify this device" offer the owner dismissed.
  Set<String> _notifySkipped = {};

  @override
  void initState() {
    super.initState();
    if (widget.client != null) {
      _client = widget.client;
    } else if (widget.core is LocalCore) {
      _client = ChatClient('${(widget.core as LocalCore).stateDir}/chat.sock');
    } else {
      _clientError = 'Agent chats need the Covey agent on this device.';
    }
    unawaited(_refresh());
    unawaited(_loadQuota());
    unawaited(_readFollowing());
    chatOpenRequests.addListener(_takeOpenRequest);
    WidgetsBinding.instance.addPostFrameCallback((_) => _takeOpenRequest());
    _poll = Timer.periodic(widget.pollEvery, (_) => unawaited(_refresh()));
    _clock = Timer.periodic(const Duration(seconds: 30), (_) {
      if (mounted) setState(() {});
    });
  }

  @override
  void dispose() {
    chatOpenRequests.removeListener(_takeOpenRequest);
    _poll?.cancel();
    _clock?.cancel();
    _thread?.dispose();
    if (widget.client == null) _client?.close();
    super.dispose();
  }

  List<ChatHost> get _hosts => [
    const ChatHost(null, 'This device'),
    for (final p in widget.peers.whereType<Map>())
      if (p['status'] == 'paired' && p['id'] != widget.selfId)
        ChatHost('${p['id']}', '${p['name'] ?? p['id']}'),
  ];

  String _hostName(String? id) {
    if (id == null) return 'This device';
    for (final h in _hosts) {
      if (h.id == id) return h.name;
    }
    return id;
  }

  ChatHost _host(String? id) => ChatHost(id, _hostName(id));

  Future<void> _refresh({bool force = false}) async {
    final client = _client;
    if (client == null || !mounted) return;
    // Battery: while one chat fills the screen, only that chat is followed; the others keep
    // working on their device and reach you through notifications.
    if (_routeOpen && !force) return;
    final state = WidgetsBinding.instance.lifecycleState;
    // A desktop window out of focus is "inactive" and still visible.
    if (!force &&
        (state == AppLifecycleState.paused ||
            state == AppLifecycleState.hidden ||
            state == AppLifecycleState.detached)) {
      return;
    }
    final hosts = _hosts.where((h) => _filter == _all || h.id == _filter);
    await Future.wait([
      for (final h in hosts)
        // Devices that refused (old Covey, no grant) are retried only on demand.
        if (force || h.id == null || !_errors.containsKey(h.id))
          _refreshHost(client, h.id),
    ]);
    unawaited(_loadUpdates(force: force));
  }

  /// Reads each reachable device's update status, at most once a minute unless forced.
  Future<void> _loadUpdates({bool force = false}) async {
    final client = _client;
    if (client == null || !mounted) return;
    final at = _updatesAt;
    if (!force && at != null && DateTime.now().difference(at).inSeconds < 60) {
      return;
    }
    _updatesAt = DateTime.now();
    await Future.wait([
      for (final h in _hosts)
        if (h.id == null ||
            (_overviews.containsKey(h.id) && !_errors.containsKey(h.id)))
          () async {
            try {
              final u = ToolUpdates(await client.updates(h.id));
              if (mounted) setState(() => _updates[h.id] = u);
            } catch (_) {
              // Covey there is older than the updates API, or the device went away.
              if (mounted && _updates.containsKey(h.id)) {
                setState(() => _updates.remove(h.id));
              }
            }
          }(),
    ]);
  }

  Future<void> _openUpdates(String? host) async {
    final client = _client;
    if (client == null) return;
    await showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (c) => ToolUpdatesSheet(
        client: client,
        host: host,
        hostName: _hostName(host),
        initial: _updates[host],
      ),
    );
    if (mounted) unawaited(_loadUpdates(force: true));
  }

  Future<void> _refreshHost(ChatClient client, String? host) async {
    if (_loading.contains(host)) return;
    _loading.add(host);
    try {
      final o = await client.overview(host);
      if (!mounted) return;
      setState(() {
        _overviews[host] = o;
        _errors.remove(host);
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _errors[host] = agentsErrorText(e);
        if (host != null) _overviews.remove(host);
      });
    } finally {
      _loading.remove(host);
    }
  }

  String? get _quotaTarget => _filter == _all ? null : _filter;

  Future<void> _loadQuota({bool refresh = false}) async {
    final client = _client;
    if (client == null) return;
    final host = _quotaTarget;
    setState(() => _quotaLoading = true);
    try {
      final q = await client.quota(host, refresh: refresh);
      if (!mounted) return;
      setState(() {
        _quotas = q;
        _quotaHost = host;
        _quotaAt = DateTime.now();
      });
    } catch (_) {
      if (mounted && _quotaHost != host) setState(() => _quotas = []);
    } finally {
      if (mounted) setState(() => _quotaLoading = false);
    }
  }

  List<_Chat> get _chats {
    final out = <_Chat>[];
    for (final e in _overviews.entries) {
      if (_filter != _all && e.key != _filter) continue;
      for (final s in (e.value['sessions'] as List?) ?? const []) {
        if (s is Map) {
          out.add(_Chat(_host(e.key), Map<String, dynamic>.from(s)));
        }
      }
    }
    out.sort((a, b) => b.updated.compareTo(a.updated));
    return out;
  }

  bool _wide(BoxConstraints c) => c.maxWidth >= 900;

  /// Opens the chat a tapped notification is about.
  void _takeOpenRequest() {
    final r = chatOpenRequests.value;
    if (r == null || !mounted || _client == null) return;
    chatOpenRequests.value = null;
    final host = r.host == null || r.host == widget.selfId ? null : r.host;
    if (host != null && !_hosts.any((h) => h.id == host)) {
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
        const SnackBar(
          content: Text('That device is no longer paired with this one.'),
        ),
      );
      return;
    }
    _open(host, {'id': r.id}, wide: _lastWide);
  }

  File? get _skipFile {
    final core = widget.core;
    if (core is! LocalCore || core.stateDir.isEmpty) return null;
    return File('${core.stateDir}/chat-notify-skipped');
  }

  Future<void> _readFollowing() async {
    try {
      final skip = _skipFile;
      if (skip != null && await skip.exists()) {
        _notifySkipped = (await skip.readAsLines())
            .where((l) => l.trim().isNotEmpty)
            .toSet();
      }
    } catch (_) {}
    try {
      final r = await widget.core.run(['agents']);
      final list = r is Map && r['following'] is List
          ? r['following'] as List
          : const [];
      if (!mounted) return;
      setState(() {
        _following = {
          for (final f in list.whereType<Map>())
            '${f['peer']}': '${f['state']}',
        };
      });
    } catch (_) {}
  }

  /// Subscribes this device to [peer]'s agent alerts, which include its chats'.
  Future<void> _notifyFrom(String peer) async {
    setState(() => _notifyBusy.add(peer));
    try {
      await widget.core.run(['agents', 'subscribe', peer, 'on']);
      if (!mounted) return;
      setState(() => _following = {...?_following, peer: 'on'});
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
        SnackBar(
          content: Text(
            'This device now gets ${_hostName(peer)}\'s chat and agent alerts.',
          ),
        ),
      );
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)
            ?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
      }
    } finally {
      if (mounted) setState(() => _notifyBusy.remove(peer));
    }
  }

  Future<void> _skipNotify(String peer) async {
    setState(() => _notifySkipped = {..._notifySkipped, peer});
    try {
      await _skipFile?.writeAsString('${_notifySkipped.join('\n')}\n');
    } catch (_) {}
  }

  /// Offers alerts from a paired device whose chats this device can reach but does not
  /// follow: one compact line per device, shown until accepted or dismissed.
  Widget _notifyOffers(AgentsPalette p) {
    final following = _following;
    if (following == null) return const SizedBox.shrink();
    final offers = [
      for (final h in _hosts)
        if (h.id != null &&
            (_filter == _all || _filter == h.id) &&
            _overviews.containsKey(h.id) &&
            !_errors.containsKey(h.id) &&
            following[h.id] != 'on' &&
            !_notifySkipped.contains(h.id))
          h,
    ];
    if (offers.isEmpty) return const SizedBox.shrink();
    return Column(
      children: [
        for (final h in offers)
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
            child: AgentsCard(
              key: ValueKey('chat-notify-${h.id}'),
              padding: const EdgeInsets.fromLTRB(12, 4, 4, 4),
              child: Row(
                children: [
                  Icon(Icons.notifications_none, size: 18, color: p.muted),
                  const SizedBox(width: 10),
                  Expanded(
                    child: Text(
                      following[h.id] == 'paused'
                          ? 'Alerts from ${h.name} are paused here'
                          : 'Notify this device when chats on ${h.name} need you or finish',
                      style: TextStyle(color: p.muted, fontSize: 13),
                    ),
                  ),
                  TextButton(
                    key: ValueKey('chat-notify-on-${h.id}'),
                    onPressed: _notifyBusy.contains(h.id)
                        ? null
                        : () => unawaited(_notifyFrom(h.id!)),
                    child: Text(
                      following[h.id] == 'paused' ? 'Resume' : 'Turn on',
                    ),
                  ),
                  IconButton(
                    key: ValueKey('chat-notify-skip-${h.id}'),
                    tooltip: 'Not now',
                    visualDensity: VisualDensity.compact,
                    icon: const Icon(Icons.close, size: 18),
                    onPressed: () => unawaited(_skipNotify(h.id!)),
                  ),
                ],
              ),
            ),
          ),
      ],
    );
  }

  void _open(String? host, Map<String, dynamic> info, {required bool wide}) {
    final client = _client!;
    final id = '${info['id']}';
    if (wide) {
      if (_thread?.id == id && _thread?.host == host) return;
      _thread?.dispose();
      setState(() => _thread = ChatThread(client, host, id));
      return;
    }
    final thread = ChatThread(client, host, id);
    _routeOpen = true;
    unawaited(
      Navigator.of(context)
          .push(
            MaterialPageRoute<void>(
              builder: (c) => ChatThreadView(
                thread: thread,
                hostName: _hostName,
                onClose: () => Navigator.pop(c),
                onDeleted: () => Navigator.pop(c),
              ),
            ),
          )
          .whenComplete(() {
            thread.dispose();
            _routeOpen = false;
            unawaited(_refresh());
          }),
    );
  }

  Future<void> _newChat({required bool wide}) async {
    final client = _client;
    if (client == null) return;
    final open = await showModalBottomSheet<OpenChat>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => NewChatSheet(
        client: client,
        hosts: _hosts,
        host: _host(_filter == _all ? null : _filter),
        quotas: _quotaHost == _quotaTarget ? _quotas : const [],
      ),
    );
    if (open == null || !mounted) return;
    unawaited(_refresh(force: true));
    _open(open.host, open.info, wide: wide);
  }

  Future<void> _history({required bool wide}) async {
    final client = _client;
    if (client == null) return;
    final open = await showModalBottomSheet<OpenChat>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => HistorySheet(
        client: client,
        hosts: _hosts,
        host: _host(_filter == _all ? null : _filter),
      ),
    );
    if (open == null || !mounted) return;
    unawaited(_refresh(force: true));
    _open(open.host, open.info, wide: wide);
  }

  /// The device's answer mode (~/.agent-mode) for the device the list shows.
  Widget _modeChip(AgentsPalette p) {
    final o = _overviews[_quotaTarget];
    final mode = '${o?['mode'] ?? ''}';
    if (mode.isEmpty) return const SizedBox.shrink();
    final attended = mode == 'attended';
    return IconButton(
      key: const ValueKey('agent-mode'),
      tooltip: attended
          ? 'Attended: questions wait 2 minutes for you. Tap for unattended.'
          : 'Unattended: questions get the recommended answer at once. Tap for attended.',
      icon: Icon(attended ? Icons.person_outline : Icons.smart_toy_outlined),
      onPressed: () async {
        try {
          await _client!.setMode(
            _quotaTarget,
            attended ? 'unattended' : 'attended',
          );
        } catch (e) {
          if (mounted) {
            ScaffoldMessenger.maybeOf(context)
                ?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
          }
        }
        unawaited(_refresh(force: true));
      },
    );
  }

  void _accounts() {
    final host = _quotaTarget;
    unawaited(
      Navigator.of(context)
          .push(
            MaterialPageRoute<void>(
              builder: (c) => AccountsScreen(
                client: _client!,
                host: host,
                hostName: _hostName(host),
                peers: [
                  for (final h in _hosts)
                    if (h.id != null) h,
                ],
              ),
            ),
          )
          .whenComplete(() => unawaited(_loadQuota())),
    );
  }

  /// Long press on a chat: quick actions without opening it.
  Future<void> _rowMenu(_Chat c) async {
    final info = c.info;
    final v = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (s) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            ListTile(
              leading: const Icon(Icons.all_inclusive),
              title: Text(
                info['loop'] == true ? 'Stop loop mode' : 'Loop mode',
              ),
              onTap: () => Navigator.pop(s, 'loop'),
            ),
            if (c.status == 'working')
              ListTile(
                leading: const Icon(Icons.stop),
                title: const Text('Stop this turn'),
                onTap: () => Navigator.pop(s, 'cancel'),
              ),
            if (info['live'] == true)
              ListTile(
                leading: const Icon(Icons.power_settings_new),
                title: const Text('Stop the agent (resume later)'),
                onTap: () => Navigator.pop(s, 'stop'),
              ),
            ListTile(
              leading: const Icon(Icons.delete_outline),
              title: const Text('Remove from Covey'),
              onTap: () => Navigator.pop(s, 'delete'),
            ),
          ],
        ),
      ),
    );
    final client = _client;
    if (v == null || client == null) return;
    try {
      switch (v) {
        case 'loop':
          await client.configure(c.host.id, c.id, {
            'loop': info['loop'] != true,
          });
        case 'cancel' || 'stop':
          await client.action(c.host.id, c.id, v);
        case 'delete':
          await client.delete(c.host.id, c.id);
      }
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)
            ?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
      }
    }
    unawaited(_refresh(force: true));
  }

  void _terminalAlerts() {
    unawaited(
      Navigator.of(context).push(
        MaterialPageRoute<void>(
          builder: (c) => Scaffold(
            appBar: AppBar(title: const Text('Terminal agent alerts')),
            body: AgentsTab(
              core: widget.core,
              peers: widget.peers,
              selfId: widget.selfId,
              onOpenTerminal: widget.onOpenTerminal,
            ),
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return LayoutBuilder(
      builder: (context, c) {
        final wide = _wide(c);
        _lastWide = wide;
        final list = _list(p, wide: wide);
        if (!wide) return list;
        final t = _thread;
        return Row(
          children: [
            SizedBox(width: 360, child: list),
            Container(width: 1, color: p.border),
            Expanded(
              child: t == null
                  ? ColoredBox(
                      color: p.screen,
                      child: Center(
                        child: Column(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Icon(
                              Icons.forum_outlined,
                              size: 40,
                              color: p.tertiary,
                            ),
                            const SizedBox(height: 10),
                            Text(
                              'Pick a chat or start a new one',
                              style: TextStyle(color: p.muted),
                            ),
                            const SizedBox(height: 14),
                            FilledButton.icon(
                              onPressed: () => unawaited(_newChat(wide: true)),
                              icon: const Icon(Icons.add),
                              label: const Text('New chat'),
                            ),
                          ],
                        ),
                      ),
                    )
                  : ChatThreadView(
                      key: ValueKey('${t.host}|${t.id}'),
                      thread: t,
                      hostName: _hostName,
                      onDeleted: () {
                        _thread?.dispose();
                        setState(() => _thread = null);
                        unawaited(_refresh(force: true));
                      },
                    ),
            ),
          ],
        );
      },
    );
  }

  Widget _list(AgentsPalette p, {required bool wide}) {
    final chats = _chats;
    final waiting = chats.where((c) => c.status == 'waiting').toList();
    final working = chats
        .where((c) => c.status == 'working' || c.status == 'starting')
        .toList();
    final rest = chats
        .where((c) => !waiting.contains(c) && !working.contains(c))
        .toList();
    final hosts = _hosts;
    final localError = _errors[null];
    return Material(
      color: p.screen,
      child: Stack(
        children: [
          RefreshIndicator(
            onRefresh: () async {
              await Future.wait([
                _refresh(force: true),
                _loadQuota(refresh: true),
              ]);
            },
            child: ListView(
              key: const ValueKey('agent-chats'),
              padding: const EdgeInsets.only(bottom: 96),
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(
                    kAgentsPagePadding,
                    10,
                    8,
                    0,
                  ),
                  child: Row(
                    children: [
                      Expanded(
                        child: Text(
                          'Agents',
                          style: TextStyle(
                            fontSize: 22,
                            fontWeight: FontWeight.w700,
                            color: p.foreground,
                          ),
                        ),
                      ),
                      IconButton(
                        key: const ValueKey('agent-history'),
                        tooltip: 'Resume a session',
                        icon: const Icon(Icons.history),
                        onPressed: _client == null
                            ? null
                            : () => unawaited(_history(wide: wide)),
                      ),
                      _modeChip(p),
                      IconButton(
                        key: const ValueKey('agent-accounts'),
                        tooltip: 'Accounts & limits',
                        icon: const Icon(Icons.local_gas_station_outlined),
                        onPressed: _client == null ? null : _accounts,
                      ),
                      _updatesButton(),
                      IconButton(
                        tooltip: 'Terminal agent alerts',
                        icon: const Icon(Icons.notifications_active_outlined),
                        onPressed: _terminalAlerts,
                      ),
                    ],
                  ),
                ),
                if (hosts.length > 1)
                  SizedBox(
                    height: 46,
                    child: ListView(
                      scrollDirection: Axis.horizontal,
                      padding: const EdgeInsets.symmetric(
                        horizontal: 16,
                        vertical: 6,
                      ),
                      children: [
                        _hostChip(p, _all, 'All devices'),
                        for (final h in hosts) _hostChip(p, h.id, h.name),
                      ],
                    ),
                  ),
                if (_clientError != null || localError != null)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
                    child: AgentsCard(
                      color: p.warningBg,
                      padding: const EdgeInsets.all(12),
                      child: Text(
                        _clientError ?? localError!,
                        style: TextStyle(color: p.warning),
                      ),
                    ),
                  ),
                if (_filter != _all &&
                    _filter != null &&
                    _errors[_filter] != null)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
                    child: AgentsCard(
                      color: p.warningBg,
                      padding: const EdgeInsets.all(12),
                      child: Text(
                        '${_errors[_filter]}',
                        style: TextStyle(color: p.warning),
                      ),
                    ),
                  ),
                ToolUpdatesStrip(
                  updates: {
                    for (final e in _updates.entries)
                      if (_filter == _all || e.key == _filter) e.key: e.value,
                  },
                  hostName: _hostName,
                  onOpen: (h) => unawaited(_openUpdates(h)),
                ),
                _quotaStrip(p),
                _notifyOffers(p),
                if (waiting.isNotEmpty) ...[
                  AgentsSectionHeader(label: 'Needs you · ${waiting.length}'),
                  for (final c in waiting) _row(p, c, wide: wide),
                ],
                if (working.isNotEmpty) ...[
                  AgentsSectionHeader(label: 'Working · ${working.length}'),
                  for (final c in working) _row(p, c, wide: wide),
                ],
                if (rest.isNotEmpty) ...[
                  AgentsSectionHeader(
                    label: 'Recent',
                    expanded: _recentOpen,
                    onToggle: () => setState(() => _recentOpen = !_recentOpen),
                  ),
                  if (_recentOpen)
                    for (final c in rest) _row(p, c, wide: wide),
                ],
                if (chats.isEmpty && _client != null)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(32, 48, 32, 0),
                    child: Column(
                      children: [
                        Icon(
                          Icons.smart_toy_outlined,
                          size: 44,
                          color: p.tertiary,
                        ),
                        const SizedBox(height: 12),
                        Text(
                          'Chat with Claude Code, Codex, Antigravity, Qwen and other agents '
                          'on this device or a paired one, without a terminal.',
                          textAlign: TextAlign.center,
                          style: TextStyle(color: p.muted),
                        ),
                        const SizedBox(height: 12),
                        TextButton.icon(
                          onPressed: () => unawaited(_history(wide: wide)),
                          icon: const Icon(Icons.history),
                          label: const Text(
                            'Resume a session started in a terminal',
                          ),
                        ),
                      ],
                    ),
                  ),
              ],
            ),
          ),
          Positioned(
            right: 16,
            bottom: 16,
            child: FloatingActionButton.extended(
              key: const ValueKey('agent-new-chat'),
              heroTag: 'agent-new-chat',
              onPressed: _client == null
                  ? null
                  : () => unawaited(_newChat(wide: wide)),
              icon: const Icon(Icons.add),
              label: const Text('New chat'),
            ),
          ),
        ],
      ),
    );
  }

  /// Tool updates of the device the list shows (this one under All devices), with a count.
  Widget _updatesButton() {
    final host = _quotaTarget;
    final u = _updates[host];
    if (u == null) return const SizedBox.shrink();
    final n = u.pending.length;
    return IconButton(
      key: const ValueKey('agent-tool-updates'),
      tooltip: 'Tool updates · ${u.plan}',
      icon: Badge(
        isLabelVisible: n > 0,
        label: Text('$n'),
        child: const Icon(Icons.system_update_alt),
      ),
      onPressed: () => unawaited(_openUpdates(host)),
    );
  }

  Widget _hostChip(AgentsPalette p, String? id, String label) {
    final failed = id != _all && _errors.containsKey(id);
    return Padding(
      padding: const EdgeInsets.only(right: 6),
      child: ChoiceChip(
        tooltip: failed ? '$label cannot be reached: ${_errors[id]}' : null,
        label: Text(label),
        avatar: failed
            ? Icon(Icons.cloud_off, size: 14, color: p.warning)
            : null,
        selected: _filter == id,
        onSelected: (_) {
          setState(() => _filter = id);
          unawaited(_refresh(force: true));
          if (_quotaHost != _quotaTarget) unawaited(_loadQuota());
        },
      ),
    );
  }

  Widget _quotaStrip(AgentsPalette p) {
    final quotas = [
      for (final q in _quotas)
        if ((q['limits'] as List?)?.isNotEmpty == true ||
            '${q['text'] ?? ''}'.isNotEmpty ||
            '${q['error'] ?? ''}'.isNotEmpty)
          q,
    ];
    if (quotas.isEmpty && !_quotaLoading) return const SizedBox.shrink();
    final now = DateTime.now();
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
      child: AgentsCard(
        padding: const EdgeInsets.fromLTRB(14, 4, 6, 10),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            InkWell(
              onTap: () => setState(() => _quotaOpen = !_quotaOpen),
              child: Row(
                children: [
                  Icon(Icons.speed, size: 16, color: p.muted),
                  const SizedBox(width: 6),
                  Expanded(
                    child: Text(
                      [
                        'Usage limits${_quotaHost == null ? '' : ' · ${_hostName(_quotaHost)}'}',
                        if (!_quotaOpen && quotas.isNotEmpty)
                          '${quotas.length} sign-ins${_leastLeft(quotas) == null ? '' : ' · lowest ${_leastLeft(quotas)}% left'}',
                      ].join(' · '),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w600,
                        color: p.foreground,
                      ),
                    ),
                  ),
                  if (_quotaAt != null)
                    Text(
                      agentsRelativeTime(_quotaAt, now),
                      style: TextStyle(fontSize: 11, color: p.tertiary),
                    ),
                  IconButton(
                    visualDensity: VisualDensity.compact,
                    tooltip: 'Check again',
                    icon: _quotaLoading
                        ? const SizedBox.square(
                            dimension: 14,
                            child: CircularProgressIndicator(strokeWidth: 1.6),
                          )
                        : const Icon(Icons.refresh, size: 18),
                    onPressed: _quotaLoading
                        ? null
                        : () => unawaited(_loadQuota(refresh: true)),
                  ),
                  Icon(
                    _quotaOpen ? Icons.expand_less : Icons.expand_more,
                    size: 18,
                    color: p.muted,
                  ),
                ],
              ),
            ),
            if (_quotaOpen)
              for (final q in quotas) _quotaRow(p, q, now),
          ],
        ),
      ),
    );
  }

  /// One line per sign-in: its mark, account and a small bar per limit window; the details
  /// (reset times, the agent's own text or error) are in the tooltip.
  Widget _quotaRow(AgentsPalette p, Map<String, dynamic> q, DateTime now) {
    final limits = [
      for (final l in (q['limits'] as List?) ?? const [])
        if (l is Map) l,
    ];
    final text = '${q['text'] ?? ''}'.trim();
    final error = '${q['error'] ?? ''}'.trim();
    final account = '${q['account'] ?? ''}';
    final name = account.isEmpty ? '${q['name'] ?? q['provider']}' : account;
    final details = [
      '${q['name'] ?? q['provider']}${'${q['plan'] ?? ''}'.isEmpty ? '' : ' (${q['plan']})'}',
      for (final l in limits) _limitText(l, now),
      if (limits.isEmpty && text.isNotEmpty) text,
      if (error.isNotEmpty) error,
      if (q['active'] == true)
        '● the active sign-in: the one terminal agents use now',
      if (limits.isNotEmpty)
        'Bars show what is left: green, yellow under 30%, red under 10%',
    ].join('\n');
    return Tooltip(
      message: details,
      triggerMode: TooltipTriggerMode.tap,
      showDuration: const Duration(seconds: 6),
      waitDuration: const Duration(milliseconds: 400),
      child: Padding(
        padding: const EdgeInsets.only(top: 6, right: 8),
        child: Row(
          key: ValueKey('quota-${q['provider']}-$account'),
          children: [
            ProviderMark(providerId: '${q['provider']}', size: 14),
            const SizedBox(width: 6),
            Expanded(
              child: Text.rich(
                TextSpan(
                  text: name,
                  children: [
                    if (q['active'] == true)
                      TextSpan(
                        text: ' ●',
                        style: TextStyle(color: p.success, fontSize: 9),
                      ),
                  ],
                ),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w600,
                  color: p.foreground,
                ),
              ),
            ),
            if (limits.isNotEmpty)
              // The tightest windows first; a phone has room for two.
              for (final l
                  in (limits.toList()..sort(
                        (a, b) => ((b['used_percent'] as num?) ?? 0).compareTo(
                          (a['used_percent'] as num?) ?? 0,
                        ),
                      ))
                      .take(MediaQuery.sizeOf(context).width >= 600 ? 4 : 2))
                _miniLimit(p, l)
            else
              Flexible(
                flex: 2,
                child: Text(
                  (text.isNotEmpty ? text : error).split('\n').first,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  textAlign: TextAlign.end,
                  style: TextStyle(fontSize: 11, color: p.tertiary),
                ),
              ),
          ],
        ),
      ),
    );
  }

  static int? _leastLeft(List<Map<String, dynamic>> quotas) {
    int? least;
    for (final q in quotas) {
      for (final l in (q['limits'] as List?) ?? const []) {
        if (l is! Map) continue;
        final left = 100 - ((l['used_percent'] as num?)?.round() ?? 0);
        if (least == null || left < least) least = left;
      }
    }
    return least?.clamp(0, 100);
  }

  String _limitText(Map l, DateTime now) {
    final used = ((l['used_percent'] as num?)?.toDouble() ?? 0).clamp(0, 100);
    final resets = (l['resets_at'] as num?)?.toInt() ?? 0;
    return '${l['window']}: ${(100 - used).round()}% left'
        '${resets > 0 ? ', ${agentsResetLabel(DateTime.fromMillisecondsSinceEpoch(resets * 1000), now)}' : ''}';
  }

  Widget _miniLimit(AgentsPalette p, Map l) {
    final used = ((l['used_percent'] as num?)?.toDouble() ?? 0)
        .clamp(0, 100)
        .toDouble();
    final color = used >= 90 ? p.danger : (used >= 70 ? p.warning : p.success);
    return Padding(
      padding: const EdgeInsets.only(left: 10),
      child: SizedBox(
        width: 96,
        child: Row(
          children: [
            Text(
              agentsWindowLabel('${l['window']}'),
              style: TextStyle(fontSize: 10, color: p.muted),
            ),
            const SizedBox(width: 3),
            Expanded(
              child: ClipRRect(
                borderRadius: BorderRadius.circular(99),
                child: LinearProgressIndicator(
                  value: ((100 - used) / 100).clamp(0.0, 1.0),
                  minHeight: 4,
                  color: color,
                  backgroundColor: p.subtle,
                ),
              ),
            ),
            const SizedBox(width: 3),
            SizedBox(
              width: 28,
              child: Text(
                '${(100 - used).round()}%',
                textAlign: TextAlign.end,
                style: TextStyle(fontSize: 10, color: p.muted),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _row(AgentsPalette p, _Chat c, {required bool wide}) {
    final info = c.info;
    final status = c.status;
    final selected = wide && _thread?.id == c.id && _thread?.host == c.host.id;
    final running = status == 'working' || status == 'starting';
    final now = DateTime.now();
    final background = (info['background'] as num?)?.toInt() ?? 0;
    final subtitle = [
      [
        '${info['provider_name'] ?? info['provider']}',
        if ('${info['account'] ?? ''}'.isNotEmpty) '${info['account']}',
      ].join(' · '),
      if (info['loop'] == true) '∞ loop',
      if ('${info['group'] ?? ''}'.isNotEmpty) 'parallel',
      if (background > 0) '$background in background',
      if (_filter == _all && _hosts.length > 1) c.host.name,
      _tail('${info['cwd'] ?? ''}'),
    ].where((s) => s.isNotEmpty).join(' · ');
    final activity = '${info['activity'] ?? ''}';
    final error = '${info['error'] ?? ''}';
    return Material(
      color: selected ? p.primary.withValues(alpha: 0.10) : Colors.transparent,
      child: InkWell(
        key: ValueKey('chat-row-${c.id}'),
        onTap: () => _open(c.host.id, info, wide: wide),
        onLongPress: () => unawaited(_rowMenu(c)),
        child: Padding(
          padding: const EdgeInsets.fromLTRB(kAgentsPagePadding, 10, 16, 10),
          child: Row(
            children: [
              ProviderMark(
                providerId: '${info['provider']}',
                size: 26,
                running: running,
              ),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      '${info['title'] ?? ''}'.isEmpty
                          ? 'New chat'
                          : '${info['title']}',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 14,
                        color: p.foreground,
                        fontWeight: info['unread'] == true
                            ? FontWeight.w700
                            : FontWeight.w500,
                      ),
                    ),
                    const SizedBox(height: 2),
                    Text(
                      status == 'working' && activity.isNotEmpty
                          ? activity
                          : status == 'error' && error.isNotEmpty
                          ? error
                          : subtitle,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 12,
                        color: status == 'error'
                            ? p.danger
                            : (running ? p.working : p.muted),
                      ),
                    ),
                  ],
                ),
              ),
              const SizedBox(width: 8),
              Column(
                crossAxisAlignment: CrossAxisAlignment.end,
                children: [
                  Text(
                    agentsRelativeTime(
                      DateTime.fromMillisecondsSinceEpoch(c.updated),
                      now,
                    ),
                    style: TextStyle(fontSize: 11, color: p.tertiary),
                  ),
                  const SizedBox(height: 4),
                  switch (status) {
                    'waiting' => AgentsPill(
                      label: 'Needs you',
                      color: p.warning,
                      icon: Icons.front_hand_outlined,
                    ),
                    'working' || 'starting' => AgentsPill(
                      label: 'Working',
                      color: p.working,
                    ),
                    'error' => AgentsPill(label: 'Error', color: p.danger),
                    _ when info['unread'] == true => Container(
                      width: 8,
                      height: 8,
                      decoration: BoxDecoration(
                        color: p.primary,
                        shape: BoxShape.circle,
                      ),
                    ),
                    _ => const SizedBox(height: 8),
                  },
                ],
              ),
            ],
          ),
        ),
      ),
    );
  }
}

String _tail(String path) {
  final parts = path.split('/').where((s) => s.isNotEmpty).toList();
  return parts.isEmpty ? path : parts.last;
}
