/// Agents workspace: all ~/@Projects and @ workspaces across this device and paired devices, agent chats (needs-you, working, recent), pull-based project borrowing, usage limits, new chats and resumes; on wide screens a sidebar beside the open chat, on phones a list with pushed chats.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../../core/debug_trace.dart';
import '../../core/formatters.dart' show pathLeaf, workspaceKey, workspaceName;
import '../../core/ui_helpers.dart' show showCoveyConfirm, showCoveyNotice;
import '../../core/bridge.dart';
import '../addons.dart';
import '../device_alerts.dart';
import '../local_terminal.dart' show TerminalWorkspaceScope;
import '../modules.dart';
import '../phone_files.dart' show FileManager;
import '../ssh_names.dart' show ExternalTerminal;
import 'agent_tiles.dart' show mergeKnownModels;
import 'agents_style.dart';
import 'agents_tab.dart';
import 'chat_client.dart';
import 'chat_controls.dart' show confirmChatRemoval;
import 'chat_processes.dart';
import 'chat_keys.dart';
import 'chat_limits_panel.dart';
import 'chat_move.dart';
import 'chat_new.dart';
import 'chat_thread.dart';
import 'folder_chat_tile.dart';
import 'project_inspect_sheet.dart';
import 'project_secrets_sheet.dart';
import 'new_project_sheet.dart';
import 'projects_screen.dart';
import 'provider_mark.dart';
import 'steady_order.dart';
import 'workspaces_sheet.dart';

/// The Agents tab.
/// A chat to open, from a tapped notification: [host] is the paired device it runs on
/// (null for this one).
class ChatOpenRequest {
  const ChatOpenRequest(this.host, this.id, {this.onBack});
  final String? host;
  final String id;

  /// Called as a full-screen chat opened by this request is closed, so the screen that asked
  /// (Home) can show itself again instead of the Agents list.
  final VoidCallback? onBack;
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
    this.onOpenTerminalPath,
    this.onOpenFiles,
    this.client,
    this.pollEvery = const Duration(seconds: 4),
  }) : recent = false,
       initialChat = null,
       initialSnapshot = null,
       initialOverviews = const {},
       initialHidden = const {};

  /// The same chat workspace, opened with the recent-chat sidebar.
  const AgentChatsTab.recent({
    super.key,
    required this.core,
    required this.peers,
    required this.client,
    this.selfId,
    this.onOpenTerminalPath,
    this.onOpenFiles,
    this.initialChat,
    this.initialSnapshot,
    this.initialOverviews = const {},
    this.initialHidden = const {},
  }) : recent = true,
       onOpenTerminal = null,
       pollEvery = const Duration(seconds: 4);

  final CoreBridge core;
  final List peers;
  final String? selfId;
  final void Function(Map<String, dynamic> peer)? onOpenTerminal;
  final Future<void> Function(Map<String, dynamic>? peer, String path)?
  onOpenTerminalPath;
  final void Function(Map<String, dynamic>? peer, String path)? onOpenFiles;

  /// The Agents tab's existing connection, or a socket client supplied by tests.
  final ChatClient? client;
  final Duration pollEvery;
  final bool recent;
  final ChatOpenRequest? initialChat;
  final ChatSnapshot? initialSnapshot;
  final Map<String?, Map<String, dynamic>> initialOverviews;
  final Set<String> initialHidden;

  static bool usesSidebar(double width) => width >= 900;

  @override
  State<AgentChatsTab> createState() => _AgentChatsTabState();
}

class _Chat {
  _Chat(this.host, this.info);
  final ChatHost host;
  final Map<String, dynamic> info;

  /// The chats this one took over from (a handoff at a usage limit), newest first. They list
  /// under it, folded, instead of as rows of their own.
  final List<_Chat> earlier = [];
  String get id => '${info['id']}';
  String get key => '${host.id}|$id';
  String get status => '${info['status'] ?? ''}';
  bool get needsAttention => chatNeedsAttention(info);
  int get updated => (info['updated'] as num?)?.toInt() ?? 0;
}

class _AgentChatsTabState extends State<AgentChatsTab> {
  ChatClient? _client;
  String? _clientError;
  final _overviews = <String?, Map<String, dynamic>>{};
  final _errors = <String?, String>{};

  /// Paired devices whose last reads failed for a temporary reason, with how many times in a
  /// row: each is asked again on the next ticks, up to five times, so a device that is only
  /// slow to connect when the tab opens shows up without a refresh (and an asleep one is
  /// not woken forever).
  final _transientFails = <String, int>{};
  final _loading = <String?, Future<bool>>{};
  final _manualRefreshes = <String?>{};
  List<Map<String, dynamic>> _quotas = [];
  String? _quotaHost;
  bool _quotaOpen = true;
  bool _limitsOpen = true; // the wide sidebar's limits list
  bool _quotaLoading = false;
  DateTime? _quotaAt;
  final _profileGroupsByHost = <String?, List<String>>{};

  /// The shown device's latest readout number, for waiting on its next one (null: the
  /// device is older and is asked again every two minutes instead).
  int? _quotaSeq;

  /// Bumped to stop the wait for the shown device's next readout.
  int _quotaWatch = 0;

  ChatThread? _thread;
  final _removedChats = <(String?, String)>{};
  final _removingGroups = <String>{};

  /// Devices whose overview shows what the agent remembered, until it is read live.
  final _remembered = <String?>{};

  /// The agent answered with its snapshot: its saved file is older and no longer shown.
  bool _liveSnapshot = false;
  final _openedAt = DateTime.now();

  /// A new chat being written in the main pane (wide screens): its device and folder.
  ({String? host, String? cwd, bool quick, Key key})? _composing;

  /// The project folder (`host|cwd`) of the chat the owner is working in (or last opened),
  /// shown as the current one. Opening a folder or chat never moves it in the list.
  String? _lastActiveFolderKey;

  /// Rows stay where they are while the owner points at the list.
  late final _steady = SteadyOrder(() {
    if (mounted) setState(() {});
  });

  /// When non-null, the Agents list drills into this folder's chats (`host|cwd`); null shows
  /// the Folder Tiles overview on both Android and laptop.
  String? _openFolderKey;

  /// Wide screens: the sidebar's width and the step viewer's, dragged by the owner and kept
  /// in the desktop settings.
  double _sidebarWidth = 290;
  double? _stepWidth;

  /// The Limits list's height in the sidebar, dragged by the owner (null: up to 38% of the
  /// window, as its rows need).
  double? _limitsHeight;

  Future<void> _loadLayout() async {
    if (Platform.isAndroid) return;
    try {
      final raw = (await widget.core.appSettings())['agents_layout'];
      if (raw is! String || raw.isEmpty || !mounted) return;
      final m = jsonDecode(raw) as Map;
      setState(() {
        _sidebarWidth = ((m['sidebar'] as num?)?.toDouble() ?? 290).clamp(
          220.0,
          560.0,
        );
        _stepWidth = (m['step'] as num?)?.toDouble();
        _limitsHeight = (m['limits'] as num?)?.toDouble();
      });
    } catch (_) {}
  }

  void _saveLayout() {
    if (Platform.isAndroid) return;
    unawaited(
      widget.core
          .appSettings(
            update: {
              'agents_layout': jsonEncode({
                'sidebar': _sidebarWidth.round(),
                if (_stepWidth != null) 'step': _stepWidth!.round(),
                if (_limitsHeight != null) 'limits': _limitsHeight!.round(),
              }),
            },
          )
          .then((_) {}, onError: (_) {}),
    );
  }

  /// Active workspace filter (`null` = all workspaces).
  String? _workspace;

  /// The search box's text: folders and chats whose path, name or title contain it.
  String _query = '';

  bool _textMatches(String text) =>
      text.toLowerCase().contains(_query.trim().toLowerCase());

  bool _chatMatches(_Chat c) =>
      _query.trim().isEmpty ||
      _textMatches('${c.info['title'] ?? ''}') ||
      _textMatches('${c.info['cwd'] ?? ''}') ||
      _textMatches(agentDisplayName('${c.info['provider'] ?? ''}'));

  bool _folderMatches(String key, List<_Chat> chats) =>
      _query.trim().isEmpty ||
      _textMatches(
        key.endsWith('|$kQuickChatFolderKey')
            ? 'Quick Chat'
            : _parseFolderKey(key).$2,
      ) ||
      chats.any(_chatMatches);

  Widget _searchBox({required double horizontal}) => Padding(
    padding: EdgeInsets.fromLTRB(horizontal, 2, horizontal, 4),
    child: AgentsSearchField(
      key: ValueKey(widget.recent ? 'recent-chat-search' : 'projects-search'),
      hint: widget.recent ? 'Search chats' : 'Search projects and chats',
      onChanged: (v) => setState(() => _query = v),
    ),
  );

  Widget _attentionButton(
    AgentsPalette p,
    List<_Chat> chats, {
    required bool wide,
  }) {
    final waiting = [
      for (final chat in chats) ...[
        if (chat.needsAttention) chat,
        for (final earlier in chat.earlier)
          if (earlier.needsAttention) earlier,
      ],
    ];
    if (!_steady.keep('needs-you', waiting.isNotEmpty)) {
      return const SizedBox.shrink();
    }
    return Padding(
      padding: EdgeInsets.fromLTRB(wide ? 12 : 16, 2, 12, 4),
      child: Align(
        alignment: AlignmentDirectional.centerStart,
        child: TextButton.icon(
          key: const ValueKey('chats-need-you'),
          style: TextButton.styleFrom(
            foregroundColor: p.warning,
            backgroundColor: p.warningBg,
            minimumSize: const Size(0, 40),
          ),
          icon: const Icon(Icons.front_hand_outlined, size: 16),
          label: Text('Needs you · ${waiting.length}'),
          onPressed: waiting.isEmpty
              ? null
              : () => unawaited(_showAttentionChats(waiting)),
        ),
      ),
    );
  }

  Future<void> _showAttentionChats(List<_Chat> chats) async {
    final chosen = await showDialog<_Chat>(
      context: context,
      builder: (context) => SimpleDialog(
        title: const Text('Needs you'),
        insetPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 24),
        children: [
          for (final chat in chats)
            ListTile(
              key: ValueKey('attention-chat-${chat.key}'),
              leading: ProviderMark(
                providerId: '${chat.info['provider']}',
                size: 22,
              ),
              title: Text(
                '${chat.info['title'] ?? ''}'.isEmpty
                    ? 'New chat'
                    : '${chat.info['title']}',
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
              ),
              subtitle: Text(
                [
                  if (isQuickChatInfo(chat.info))
                    'Quick Chat'
                  else if ('${chat.info['cwd'] ?? ''}'.isNotEmpty)
                    _tail('${chat.info['cwd']}'),
                  chat.host.name,
                ].join(' · '),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
              onTap: () => Navigator.pop(context, chat),
            ),
        ],
      ),
    );
    if (mounted && chosen != null) {
      _open(chosen.host.id, chosen.info, wide: _lastWide);
    }
  }

  Iterable<PopupMenuEntry<String>> get _agentActions sync* {
    if (Addons.of(widget.core).supported) {
      yield const PopupMenuItem(
        value: 'providers',
        child: ListTile(
          leading: Icon(Icons.extension_outlined),
          title: Text('Agents on this device'),
        ),
      );
    }
    for (final action in ModuleAction.forParent(WorkspaceModule.agents)) {
      yield PopupMenuItem<String>(
        key: ValueKey('agent-${action.name}'),
        value: action.name,
        child: ListTile(
          dense: true,
          leading: Icon(action.icon),
          title: Text(action.label),
        ),
      );
    }
  }

  Future<void> _openAccounts() => Navigator.push<void>(
    context,
    MaterialPageRoute(
      builder: (_) => Scaffold(
        appBar: AppBar(title: Text(ModuleAction.accounts.label)),
        body: SafeArea(
          child: AgentsTab(
            core: widget.core,
            peers: widget.peers,
            selfId: widget.selfId,
            client: widget.client,
          ),
        ),
      ),
    ),
  );

  /// New project or Borrow, from one button, so the bar keeps its room.
  Future<void> _projectMenu(BuildContext anchor, {required bool wide}) async {
    final box = anchor.findRenderObject() as RenderBox?;
    final overlay =
        Overlay.of(context).context.findRenderObject() as RenderBox?;
    if (box == null || overlay == null) return;
    final at = box.localToGlobal(Offset.zero, ancestor: overlay);
    final v = await showMenu<String>(
      context: context,
      position: RelativeRect.fromRect(
        at & box.size,
        Offset.zero & overlay.size,
      ),
      items: [
        ..._agentActions,
        const PopupMenuItem(
          key: ValueKey('project-menu-new'),
          value: 'new',
          child: ListTile(
            leading: Icon(Icons.create_new_folder_outlined),
            title: Text('Create project folder'),
          ),
        ),
        const PopupMenuItem(
          key: ValueKey('project-menu-borrow'),
          value: 'borrow',
          child: ListTile(
            leading: Icon(Icons.folder_copy_outlined),
            title: Text('Borrow from a device'),
          ),
        ),
      ],
    );
    if (!mounted) return;
    if (v == 'providers') {
      unawaited(openAddons(context, widget.core, parent: 'agents.host'));
      return;
    }
    if (v == ModuleAction.accounts.name) unawaited(_openAccounts());
    if (v == 'borrow') unawaited(_openBorrowProjects());
    if (v == 'new') unawaited(_newProject(wide: wide));
  }

  /// Creates a project on a device (in a workspace it holds), then starts a chat there.
  Future<void> _newProject({required bool wide}) async {
    final client = _client;
    if (client == null) return;
    final made = await showNewProjectSheet(
      context,
      client: client,
      hosts: _hosts,
    );
    if (made == null || !mounted) return;
    unawaited(_refresh(force: true));
    if (wide) {
      _compose(host: made.host, cwd: made.path);
    } else {
      unawaited(
        _newChat(wide: false, host: made.host, localProject: made.path),
      );
    }
  }

  static const _defaultWorkspaces = ['Personal'];

  List<String> get _workspaces {
    final seen = <String>{};
    final out = <String>[];
    void add(String raw) {
      final w = raw.trim();
      if (w.isEmpty) return;
      // `@Teresol` (a folder) and a saved `Teresol` are one workspace.
      if (seen.add(workspaceKey(w))) out.add(w);
    }

    // Folder workspaces first, then the saved names and those chats are in.
    for (final overview in _overviews.values) {
      folderWorkspaces(overview).forEach(add);
    }

    final local = _overviews[null]?['workspaces'];
    if (local is List && local.isNotEmpty) {
      for (final w in local) {
        add('$w');
      }
    } else {
      for (final w in _defaultWorkspaces) {
        add(w);
      }
    }
    for (final e in _overviews.values) {
      for (final s in (e['sessions'] as List?) ?? const []) {
        if (s is Map) add('${s['workspace'] ?? ''}');
      }
    }
    return out;
  }

  List<Map<String, dynamic>> _catalogProjectsFor(String? hostId) {
    final raw = _overviews[hostId]?['projects'];
    if (raw is! List) return const [];
    return [
      for (final item in raw)
        if (item is Map) Map<String, dynamic>.from(item),
    ];
  }

  Map<String, dynamic>? _catalogItemFor(String? hostId, String cwd) {
    final norm = normalizeFolderPath(cwd);
    if (norm.isEmpty) return null;
    for (final item in _catalogProjectsFor(hostId)) {
      final p = normalizeFolderPath('${item['path'] ?? ''}');
      if (p.isNotEmpty && p == norm) return item;
    }
    return null;
  }

  bool _projectMatchesWorkspace(Map<String, dynamic> item, String target) {
    final targetLower = workspaceKey(target);
    final ws = workspaceKey('${item['workspace'] ?? ''}');
    // A workspace holds its subworkspaces' projects too.
    if (ws == targetLower || ws.startsWith('$targetLower/')) return true;
    final rel = workspaceKey('${item['relative'] ?? ''}');
    if (rel == targetLower || rel.startsWith('$targetLower/')) return true;
    final path = '${item['path'] ?? ''}'.replaceAll('\\', '/');
    final parts = path.split('/').map(workspaceKey).toList();
    if (targetLower != 'personal' && parts.any((p) => p == targetLower)) {
      return true;
    }
    if (targetLower == 'personal' && ws.isEmpty) return true;
    return false;
  }

  String _chatWorkspace(_Chat c) {
    final explicit = '${c.info['workspace'] ?? ''}'.trim();
    if (explicit.isNotEmpty) return explicit;
    final normCwd = normalizeFolderPath('${c.info['cwd'] ?? ''}');
    if (normCwd.isNotEmpty) {
      final cat = _catalogItemFor(c.host.id, normCwd);
      final catWs = '${cat?['workspace'] ?? ''}'.trim();
      if (catWs.isNotEmpty) return catWs;
    }
    final ws = _workspaces;
    final cwd = '${c.info['cwd'] ?? ''}'.replaceAll('\\', '/');
    final parts = cwd.split('/').map(workspaceKey).toList();
    for (final w in ws) {
      final wl = workspaceKey(w);
      if (wl == 'personal') continue;
      if (parts.any((p) => p == wl || p.contains(wl))) return w;
    }
    return ws.firstWhere(
      (w) => w.toLowerCase() == 'personal',
      orElse: () => ws.isEmpty ? 'Personal' : ws.first,
    );
  }

  /// A chat fills the screen (phones): only it is followed, the list waits.
  bool _routeOpen = false;

  /// The full-screen chat's route and the chat it shows, which Ctrl+B n/p/w swap in place.
  Route<void>? _chatRoute;
  ValueNotifier<ChatThread>? _routeThread;

  /// The chat open before the current one (Ctrl+B l), as host|id.
  String? _lastChat;

  /// tmux's keys on a hardware keyboard (Ctrl+B prefix, Ctrl+D).
  late final _keys = ChatPrefixKeys(
    active: _keysActive,
    chatOpen: () =>
        _routeThread != null || _thread != null || _composing != null,
    onCommand: _onKey,
  );

  /// This tab's own route, read in build.
  ModalRoute<Object?>? _ownRoute;
  Timer? _poll;
  Timer? _clock;

  /// Handoff chains shown unfolded (the last chat's host|id).
  final _openChains = <String>{};
  bool _lastWide = false;

  /// This device's subscriptions to paired devices' agent alerts (peer → on/paused), which
  /// also carry their chats' alerts; null until read.
  Map<String, String>? _following;

  /// Paired devices whose chats this device hides (Chats from devices → Hidden).
  Set<String> _hidden = {};
  final Set<String> _notifyBusy = {};

  /// Devices this one started or used chats on lately: those chats are listed (only those)
  /// and alert here without following the device.
  Set<String> _started = {};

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
    if (widget.recent) {
      _hidden = widget.initialHidden;
      if (widget.initialSnapshot case final snapshot?) _showSnapshot(snapshot);
      final hosts = _hosts.map((host) => host.id).toSet();
      _overviews.addEntries(
        widget.initialOverviews.entries.where((e) => hosts.contains(e.key)),
      );
      _remembered.removeAll(widget.initialOverviews.keys);
      if (_client case final client?) {
        final initial = widget.initialChat;
        if (initial == null) {
          _compose(quick: true);
        } else {
          _thread = ChatThread(client, initial.host, initial.id);
        }
      }
    } else {
      chatOpenRequests.addListener(_takeOpenRequest);
      WidgetsBinding.instance.addPostFrameCallback((_) => _takeOpenRequest());
    }
    unawaited(_start());
    unawaited(_loadLayout());
    _keys.attach();
    _poll = Timer.periodic(widget.pollEvery, (_) => unawaited(_refresh()));
    _clock = Timer.periodic(const Duration(seconds: 30), (_) {
      if (!mounted) return;
      setState(() {});
      // An older Covey cannot say when it read its limits again: ask every two minutes
      // on this device only (never wake a remote sleeping phone on a background timer).
      final at = _quotaAt;
      if (_quotaTarget == null &&
          _quotaSeq == null &&
          !_quotaLoading &&
          _visible &&
          at != null &&
          DateTime.now().difference(at) > const Duration(minutes: 2)) {
        unawaited(_loadQuota());
      }
    });
  }

  /// Shows what the agent remembers at once, then reads every device again behind it.
  Future<void> _start() async {
    // What the agent last saved shows at once, even while it is still starting; its live
    // memory, when it answers, is newer still.
    final client = _client;
    unawaited(
      client?.snapshotFromDisk().then((saved) {
        if (saved != null && mounted && !_liveSnapshot) _showSnapshot(saved);
      }),
    );
    final snap = await client?.snapshot();
    if (snap != null && mounted) {
      _liveSnapshot = !snap.fromDisk;
      _showSnapshot(snap);
    }
    unawaited(_refresh());
    unawaited(_loadQuota());
    unawaited(_readFollowing());
  }

  void _showSnapshot(ChatSnapshot snap) {
    setState(() {
      final peers = {for (final h in _hosts) h.id};
      for (final e in snap.overviews.entries) {
        if (!peers.contains(e.key)) continue;
        // A remembered overview never replaces one read live.
        if (!_overviews.containsKey(e.key) || _remembered.contains(e.key)) {
          _overviews[e.key] = e.value;
          _remembered.add(e.key);
        }
      }
      _following ??= snap.following;
      if (_started.isEmpty) _started = snap.started;
      final q = snap.quota(_quotaTarget);
      // Only while no live readout is shown: a live one is always newer.
      if (q != null && _quotas.isEmpty) {
        final quotas = [
          for (final x in (q['quotas'] as List?) ?? const [])
            if (x is Map) Map<String, dynamic>.from(x),
        ];
        var read = 0;
        for (final x in quotas) {
          final u = (x['updated'] as num?)?.toInt() ?? 0;
          if (u > read) read = u;
        }
        _quotas = quotas;
        _quotaHost = _quotaTarget;
        if (read > 0) {
          _quotaAt = DateTime.fromMillisecondsSinceEpoch(read * 1000);
        }
      }
    });
  }

  @override
  void dispose() {
    _quotaWatch++;
    _steady.dispose();
    if (!widget.recent) chatOpenRequests.removeListener(_takeOpenRequest);
    _poll?.cancel();
    _clock?.cancel();
    _thread?.dispose();
    _keys.dispose();
    if (widget.client == null) _client?.close();
    super.dispose();
  }

  List<ChatHost> get _hosts => [
    const ChatHost(null, 'This device'),
    for (final p in widget.peers.whereType<Map>())
      if (p['status'] == 'paired' &&
          p['id'] != widget.selfId &&
          !_hidden.contains('${p['id']}'))
        ChatHost.peer(p),
  ];

  String _hostName(String? id) {
    if (id == null) return 'This device';
    for (final p in widget.peers.whereType<Map>()) {
      if ('${p['id']}' == id) return '${p['name'] ?? id}';
    }
    return id;
  }

  ChatHost _host(String? id) => ChatHost(id, _hostName(id));

  /// The answer mode [host]'s chats follow by default, from its overview.
  String? _deviceMode(String? host) {
    final m = '${_overviews[host]?['mode'] ?? ''}';
    return m.isEmpty ? null : m;
  }

  /// Whether a remote paired device should be polled on background timer ticks.
  /// Idle sleeping phones are never polled in the background (neither on LAN nor via
  /// covey-relay FCM); they are only queried on demand (selecting the device, tapping
  /// Refresh, opening New chat) or while a chat on that device is actively running.
  bool _remoteHostNeedsPoll(String hostId) {
    if ((_transientFails[hostId] ?? 0) case final n when n > 0 && n <= 5) {
      return true;
    }
    final openThread = _thread?.host == hostId
        ? _thread
        : (_routeThread?.value.host == hostId ? _routeThread!.value : null);
    if (openThread != null &&
        (openThread.working || openThread.status == 'waiting')) {
      return true;
    }
    final sessions = _overviews[hostId]?['sessions'];
    if (sessions is List) {
      for (final s in sessions) {
        if (s is Map &&
            const {
              'working',
              'waiting',
              'starting',
            }.contains('${s['status']}')) {
          return true;
        }
      }
    }
    return false;
  }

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
    final hosts = _hosts.where((h) => _listed(h.id) || _started.contains(h.id));
    await Future.wait([
      for (final h in hosts)
        // Devices that refused (old Covey, no grant) are retried only on demand;
        // idle remote devices are not woken on background 6 s ticks.
        if (h.id == null ||
            ((force || !_errors.containsKey(h.id)) &&
                (force || _remoteHostNeedsPoll(h.id!))))
          _refreshHost(client, h.id),
    ]);
  }

  Future<bool> _refreshHost(ChatClient client, String? host) =>
      _loading.putIfAbsent(
        host,
        () => _readOverview(client, host).whenComplete(() {
          _loading.remove(host);
        }),
      );

  Future<bool> _readOverview(ChatClient client, String? host) async {
    try {
      final o = await client.overview(host);
      if (!mounted) return false;
      setState(() {
        _overviews[host] = o;
        _remembered.remove(host);
        _errors.remove(host);
        _transientFails.remove(host);
      });
      return true;
    } catch (e) {
      if (!mounted) return false;
      // The agent starts again after Android or the owner stopped the app: keep showing
      // what it remembered for a while instead of an error.
      if (e is ChatError &&
          e.code == 'agent_down' &&
          _overviews.containsKey(host) &&
          DateTime.now().difference(_openedAt) < const Duration(seconds: 30)) {
        return false;
      }
      // A paired device that fails for a temporary reason (its link is still coming up, a
      // slow answer) keeps the chats last read from it and is asked again on the next tick;
      // only a refusal or an old Covey drops it until the owner refreshes.
      if (host != null && !isLastingChatError(e)) {
        _transientFails[host] = (_transientFails[host] ?? 0) + 1;
        DebugTrace.logFlow(
          'Projects',
          '${_hostName(host)} did not answer (try ${_transientFails[host]}); kept its last chats',
          detail: e,
        );
        if (_overviews.containsKey(host)) return false;
        setState(() {});
        return false;
      }
      setState(() {
        _errors[host] = agentsErrorText(e);
        if (host != null) _overviews.remove(host);
      });
      return false;
    }
  }

  Future<void> _refreshChatList(String? folderKey) async {
    final client = _client;
    if (client == null || !_manualRefreshes.add(folderKey)) return;
    setState(() {});
    final isQuickFolder =
        folderKey != null &&
        _parseFolderKey(folderKey).$2 == kQuickChatFolderKey;
    final hosts = folderKey != null && !isQuickFolder
        ? [_host(_parseFolderKey(folderKey).$1)]
        : _hosts.where((h) => _listed(h.id) || _started.contains(h.id));
    final missed = await Future.wait([
      for (final host in hosts)
        _refreshHost(client, host.id).then((ok) => ok ? null : host.name),
    ]);
    if (!mounted) return;
    setState(() => _manualRefreshes.remove(folderKey));
    _steady.release();
    final names = missed.nonNulls.join(', ');
    if (names.isNotEmpty) {
      showCoveyNotice(context, 'Could not refresh chats on $names. Try again.');
    }
  }

  Widget _refreshChatsButton([String? folderKey]) => IconButton(
    key: ValueKey(
      folderKey == null ? 'refresh-chat-list' : 'refresh-folder-chats',
    ),
    tooltip: 'Refresh chats',
    constraints: const BoxConstraints.tightFor(width: 40, height: 40),
    padding: EdgeInsets.zero,
    icon: const Icon(Icons.refresh, size: 18),
    onPressed: _client == null || _manualRefreshes.contains(folderKey)
        ? null
        : () => unawaited(_refreshChatList(folderKey)),
  );

  /// Whose usage limits and new chats the screen shows: always this device
  /// (its own sign-ins and the seats it borrowed from the Hub).
  String? get _quotaTarget => null;

  /// Returns the cached quotas belonging specifically to [hostId] (never another device's).
  List<Map<String, dynamic>> _quotasForHost(String? hostId) {
    if (_quotaHost == hostId && _quotas.isNotEmpty) return _quotas;
    final ov = _overviews[hostId];
    if (ov != null && ov['quotas'] is List) {
      return [
        for (final q in ov['quotas'] as List)
          if (q is Map) Map<String, dynamic>.from(q),
      ];
    }
    return const [];
  }

  /// Known models collected across all known devices' overviews, used as a fallback so a
  /// freshly borrowed sign-in (or a device that has not run an agent yet) still offers
  /// the full model & effort list everywhere.
  Map<String, dynamic> _fallbackKnownModels() {
    var merged = const <String, dynamic>{};
    for (final ov in _overviews.values) {
      final km = ov['known_models'];
      if (km is Map && km.isNotEmpty) {
        merged = mergeKnownModels(merged, km);
      }
    }
    return merged;
  }

  /// Whether [host]'s chats are listed: this device, and paired devices this one follows
  /// (Covey reaches only those that gave it Terminal and commands).
  bool _listed(String? host) {
    if (host == null) return true;
    final f = _following?[host];
    return f == 'on' || f == 'paused';
  }

  /// Whether the app is in front (a desktop window out of focus still counts).
  bool get _visible {
    final state = WidgetsBinding.instance.lifecycleState;
    return state != AppLifecycleState.paused &&
        state != AppLifecycleState.hidden &&
        state != AppLifecycleState.detached;
  }

  Future<void> _loadQuota({bool refresh = false}) async {
    final client = _client;
    if (client == null) return;
    final host = _quotaTarget;
    // Remembered limits stay on screen while they are read again behind them; the spinner
    // is for a check the owner asked for, or when there is nothing to show yet.
    final shown = _quotaHost == host && _quotas.isNotEmpty;
    if (refresh || !shown) setState(() => _quotaLoading = true);
    try {
      final r = await client.quotaRead(host, refresh: refresh);
      // The owner may have picked another device meanwhile.
      if (!mounted || host != _quotaTarget) return;
      _showQuota(host, r);
      _watchQuota(client, host);
    } catch (_) {
      if (mounted && host == _quotaTarget && _quotaHost != host) {
        setState(() => _quotas = []);
      }
    } finally {
      if (mounted && host == _quotaTarget) {
        setState(() => _quotaLoading = false);
      }
    }
  }

  void _showQuota(
    String? host,
    ({List<Map<String, dynamic>> quotas, int? seq, List<String> profileGroups})
    r,
  ) {
    // When the device read them, not when this one asked.
    var read = 0;
    for (final q in r.quotas) {
      final u = (q['updated'] as num?)?.toInt() ?? 0;
      if (u > read) read = u;
    }
    setState(() {
      _quotas = r.quotas;
      _quotaHost = host;
      _quotaSeq = r.seq;
      if (r.profileGroups.isNotEmpty) {
        _profileGroupsByHost[host] = r.profileGroups;
      }
      _quotaAt = read > 0
          ? DateTime.fromMillisecondsSinceEpoch(read * 1000)
          : DateTime.now();
    });
  }

  List<String> get _profileGroups {
    final host = _quotaTarget;
    final fromOverview = [
      for (final g
          in (_overviews[host]?['profile_groups'] as List?) ?? const [])
        if ('$g'.trim().isNotEmpty) '$g'.trim(),
    ];
    final base = _profileGroupsByHost[host]?.isNotEmpty == true
        ? _profileGroupsByHost[host]!
        : fromOverview;
    return normalizeProfileGroups(
      base,
      _quotaHost == host ? _quotas : const [],
    );
  }

  /// Waits on this device for its next readout of its limits and shows it, until another
  /// device is picked or the tab closes. Remote devices are never long-polled for limits
  /// so an open connection cannot pin a paired phone awake on LAN or over covey-relay.
  void _watchQuota(ChatClient client, String? host) {
    final gen = ++_quotaWatch;
    if (host != null) return;
    unawaited(() async {
      while (mounted && gen == _quotaWatch && host == _quotaTarget) {
        final seq = _quotaSeq;
        if (seq == null) return; // an older Covey: the clock asks again instead
        if (!_visible) {
          await Future<void>.delayed(const Duration(seconds: 5));
          continue;
        }
        try {
          final r = await client.quotaRead(host, since: seq);
          if (!mounted || gen != _quotaWatch || host != _quotaTarget) return;
          if (r.seq != seq || r.seq == null) _showQuota(host, r);
        } catch (_) {
          await Future<void>.delayed(const Duration(seconds: 30));
        }
      }
    }());
  }

  List<_Chat> get _chats {
    final out = <_Chat>[];
    for (final e in _overviews.entries) {
      if (e.key != null && _hidden.contains(e.key)) continue;
      // An unfollowed device lists only the chats this device started there.
      final all = _listed(e.key);
      if (!all && !_started.contains(e.key)) continue;
      for (final s in (e.value['sessions'] as List?) ?? const []) {
        if (s is Map &&
            (all || s['mine'] == true) &&
            !_removedChats.contains((e.key, '${s['id']}'))) {
          out.add(_Chat(_host(e.key), Map<String, dynamic>.from(s)));
        }
      }
    }
    out.sort((a, b) => b.updated.compareTo(a.updated));
    final folded = foldHandoffs(out);
    if (_workspace == null) return folded;
    final target = workspaceKey(_workspace!);
    return [
      for (final c in folded)
        if (workspaceKey(_chatWorkspace(c)) == target) c,
    ];
  }

  /// Agent CLIs running in a terminal on the listed devices (`covey agents`, or started by
  /// hand), except those that continue a listed chat: that chat's row says "In terminal".
  List<_Chat> get _terminalSessions {
    final out = <_Chat>[];
    for (final e in _overviews.entries) {
      if (e.key != null && (_hidden.contains(e.key) || !_listed(e.key))) {
        continue;
      }
      final held = <String>{
        for (final s in (e.value['sessions'] as List?) ?? const [])
          if (s is Map && '${s['in_terminal'] ?? ''}'.isNotEmpty)
            '${s['in_terminal']}',
      };
      for (final s in (e.value['cli_sessions'] as List?) ?? const []) {
        if (s is! Map || held.contains('${s['id']}')) continue;
        out.add(
          _Chat(_host(e.key), {
            ...Map<String, dynamic>.from(s),
            'updated': s['started'],
          }),
        );
      }
    }
    out.sort((a, b) => b.updated.compareTo(a.updated));
    if (_workspace == null) return out;
    final target = workspaceKey(_workspace!);
    return [
      for (final c in out)
        if (workspaceKey(_chatWorkspace(c)) == target) c,
    ];
  }

  /// A chat that handed its work to another (its `next` is listed, or another chat names it
  /// in `from`) folds under the last chat of the chain, unless it needs the owner.
  List<_Chat> foldHandoffs(List<_Chat> chats) {
    final byKey = {for (final c in chats) c.key: c};
    final forward = <String, String>{};
    for (final c in chats) {
      final next = '${c.info['next'] ?? ''}';
      if (next.isNotEmpty) forward[c.key] = '${c.host.id}|$next';
      final from = '${c.info['from'] ?? ''}';
      if (from.isNotEmpty) {
        forward.putIfAbsent('${c.host.id}|$from', () => c.key);
      }
    }
    _Chat? last(_Chat c) {
      var cur = c;
      final seen = <String>{c.key};
      while (true) {
        final nextKey = forward[cur.key];
        if (nextKey == null || nextKey.isEmpty) {
          return identical(cur, c) ? null : cur;
        }
        final n = byKey[nextKey];
        if (n == null || !seen.add(n.key)) {
          return identical(cur, c) ? null : cur;
        }
        cur = n;
      }
    }

    final out = <_Chat>[];
    for (final c in chats) {
      final head = c.status == 'waiting' ? null : last(c);
      if (head == null) {
        out.add(c);
      } else {
        head.earlier.add(c);
      }
    }
    return out;
  }

  /// Unfolds the earlier chats this chat took over from.
  Widget _chainToggle(AgentsPalette p, _Chat c) {
    final open = _openChains.contains(c.key);
    final n = c.earlier.length;
    return Tooltip(
      message: open
          ? 'Hide the chats this one took over from'
          : 'Took over from $n earlier chat${n == 1 ? '' : 's'}',
      child: InkWell(
        key: ValueKey('chat-chain-${c.id}'),
        borderRadius: BorderRadius.circular(8),
        onTap: () => setState(
          () => open ? _openChains.remove(c.key) : _openChains.add(c.key),
        ),
        child: Container(
          constraints: const BoxConstraints(minHeight: 32),
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
          decoration: BoxDecoration(
            borderRadius: BorderRadius.circular(8),
            border: Border.all(color: p.border),
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(Icons.swap_horiz, size: 12, color: p.muted),
              const SizedBox(width: 2),
              Text('$n', style: TextStyle(fontSize: 11, color: p.muted)),
              Icon(
                open ? Icons.expand_less : Icons.expand_more,
                size: 12,
                color: p.muted,
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// A chat's row, and the chats it took over from when its chain is unfolded.
  List<Widget> _rows(
    AgentsPalette p,
    _Chat c, {
    required bool wide,
    bool inFolder = false,
  }) => [
    _row(p, c, wide: wide, inFolder: inFolder),
    if (_openChains.contains(c.key))
      for (final e in c.earlier)
        _row(p, e, wide: wide, earlier: true, inFolder: inFolder),
  ];

  void _openHandoff(
    String? host,
    Map<String, dynamic> info, {
    required bool wide,
  }) {
    _open(host, info, wide: wide);
    unawaited(_refresh(force: true));
  }

  /// Opens the chat a tapped notification is about.
  void _takeOpenRequest() {
    final r = chatOpenRequests.value;
    if (r == null || !mounted || _client == null) return;
    chatOpenRequests.value = null;
    final host = r.host == null || r.host == widget.selfId ? null : r.host;
    if (host != null && !_hosts.any((h) => h.id == host)) {
      showCoveyNotice(
        context,
        'That device is no longer paired with this one.',
      );
      return;
    }
    _open(host, {'id': r.id}, wide: _lastWide, onBack: r.onBack);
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
    final hidden = await readHiddenDevices(widget.core);
    if (mounted) {
      setState(() {
        _hidden = hidden;
      });
    }
    try {
      final r = await widget.core.run(['agents']);
      final list = r is Map && r['following'] is List
          ? r['following'] as List
          : const [];
      if (!mounted) return;
      final started = r is Map && r['started'] is List
          ? r['started'] as List
          : const [];
      setState(() {
        _following = {
          for (final f in list.whereType<Map>())
            '${f['peer']}': '${f['state']}',
        };
        _started = {for (final f in started.whereType<Map>()) '${f['peer']}'};
      });
      // Followed devices' chats join the list now rather than at the next poll.
      unawaited(_refresh(force: true));
    } catch (_) {}
  }

  /// Subscribes this device to [peer]'s agent alerts, which include its chats'.
  Future<void> _notifyFrom(String peer) async {
    setState(() => _notifyBusy.add(peer));
    try {
      await widget.core.run(['agents', 'subscribe', peer, 'on']);
      if (!mounted) return;
      setState(() => _following = {...?_following, peer: 'on'});
      unawaited(_refresh(force: true));
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
        SnackBar(
          content: Text(
            'This device now gets ${_hostName(peer)}\'s chat alerts.',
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
                          : 'Show ${h.name}\'s chats here and notify this device when they need you or finish',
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

  String? get _currentFolderKey {
    final t = _thread ?? _routeThread?.value;
    if (t != null) {
      if (isQuickChatInfo(t.info)) return _quickKeyFor(null);
      final cwd = normalizeFolderPath('${t.info['cwd'] ?? ''}');
      if (cwd.isNotEmpty) return '${t.host}|$cwd';
    }
    final c = _composing;
    if (c != null) {
      if (c.quick) return _quickKeyFor(null);
      final cwd = normalizeFolderPath(c.cwd ?? '');
      if (cwd.isNotEmpty) return '${c.host}|$cwd';
    }
    return _lastActiveFolderKey;
  }

  void _noteActiveFolder(String? host, String cwd) {
    final clean = normalizeFolderPath(cwd);
    if (clean.isEmpty) return;
    _lastActiveFolderKey = isQuickChatPath(clean)
        ? _quickKeyFor(null)
        : '$host|$clean';
  }

  List<String> _pinnedFoldersFor(String? host) {
    final raw = _overviews[host]?['pinned_folders'];
    if (raw is! List) return const [];
    return [
      for (final p in raw)
        if ('$p'.trim().isNotEmpty) normalizeFolderPath('$p'),
    ];
  }

  bool _isFolderPinned(String? host, String cwd) {
    final clean = normalizeFolderPath(cwd);
    if (clean.isEmpty) return false;
    return _pinnedFoldersFor(host).contains(clean);
  }

  String _hostHome(String? host) => '${_overviews[host]?['home'] ?? ''}';

  String _quickKeyFor(String? host) => '$host|$kQuickChatFolderKey';

  Future<void> _togglePinFolder(String? host, String cwd) async {
    final client = _client;
    if (client == null || cwd.isEmpty) return;
    final nextPinned = !_isFolderPinned(host, cwd);
    try {
      final list = await client.togglePinFolder(host, cwd, nextPinned);
      if (!mounted) return;
      setState(() {
        final ov = _overviews[host];
        if (ov != null) ov['pinned_folders'] = list;
      });
      _steady.release();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)
            ?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
      }
    }
  }

  Future<void> _removeGroupChats(
    String key,
    String name,
    List<_Chat> chats,
  ) async {
    final client = _client;
    if (client == null || chats.isEmpty || !_removingGroups.add(key)) return;
    final (host, path) = _parseFolderKey(key);
    final unique = <String, _Chat>{
      for (final chat in chats) '${chat.host.id}|${chat.id}': chat,
    };
    try {
      final confirmed = await showCoveyConfirm(
        context,
        title:
            'Remove ${unique.length} ${unique.length == 1 ? 'chat' : 'chats'} from Covey?',
        message: path == kQuickChatFolderKey
            ? 'The chats, their attachments and their temporary folders will be removed.'
            : 'This removes the listed chats in $name and their attachments. '
                  'Any running agents will stop. Project files and saved agent sessions stay.',
        confirmLabel: 'Remove',
        destructive: true,
      );
      if (!confirmed || !mounted) return;
      final removedByHost = <String?, Set<String>>{};
      try {
        for (final chat in unique.values) {
          final targetHost = path == kQuickChatFolderKey ? chat.host.id : host;
          await client.delete(targetHost, chat.id);
          removedByHost.putIfAbsent(targetHost, () => {}).add(chat.id);
        }
      } catch (e) {
        if (mounted) {
          showCoveyNotice(
            context,
            'Could not finish removing chats. ${agentsErrorText(e)}',
          );
        }
      }
      if (mounted) {
        for (final entry in removedByHost.entries) {
          _chatsRemoved(entry.key, entry.value);
        }
      }
    } finally {
      _removingGroups.remove(key);
    }
  }

  ({Map<String, List<_Chat>> groups, List<String> order}) _groupedChats(
    List<_Chat> chats, {
    bool skipWaiting = false,
  }) {
    final groups = <String, List<_Chat>>{};
    final primaryQuickKey = _quickKeyFor(null);
    // Keep one shared Quick Chat card at the top across this device and paired devices.
    groups[primaryQuickKey] = [];
    for (final c in chats) {
      if (skipWaiting && c.status == 'waiting') continue;
      final cwd = normalizeFolderPath('${c.info['cwd'] ?? ''}');
      if (isHomeDirectory(cwd, _hostHome(c.host.id))) continue;
      final key = isQuickChatInfo(c.info)
          ? primaryQuickKey
          : '${c.host.id}|$cwd';
      groups.putIfAbsent(key, () => []).add(c);
    }
    final activeWorkspace = _workspace;
    // Include active borrowed/lent project folders even before any chat is started in them.
    for (final h in _hosts) {
      for (final loan in _projectLoansFor(h.id)) {
        final st = '${loan['status'] ?? ''}';
        if (st != 'borrowed' && st != 'lent') continue;
        final lp = normalizeFolderPath('${loan['path'] ?? ''}');
        if (lp.isEmpty) continue;
        if (activeWorkspace != null &&
            !_projectMatchesWorkspace(loan, activeWorkspace)) {
          continue;
        }
        groups.putIfAbsent('${h.id}|$lp', () => []);
      }
    }
    // Include ~/@Projects folders and @ workspaces from each device's catalog (without
    // duplicating folders that already have chats or loans).
    final catalogOnlyKeys = <String>[];
    final catalogSortKey = <String, String>{};
    for (final h in _hosts) {
      final catalog = _catalogProjectsFor(h.id);
      if (catalog.isEmpty) continue;
      final wsWithChildren = <String>{};
      for (final item in catalog) {
        if (item['is_workspace'] == true || item['is_subproject'] == true) {
          continue;
        }
        final ws = '${item['workspace'] ?? ''}'.trim();
        if (ws.isNotEmpty) wsWithChildren.add(ws);
      }
      for (final item in catalog) {
        if (item['is_subproject'] == true) continue;
        final rel = '${item['relative'] ?? ''}'.trim();
        if (item['is_workspace'] == true && wsWithChildren.contains(rel)) {
          continue;
        }
        if (activeWorkspace != null &&
            !_projectMatchesWorkspace(item, activeWorkspace)) {
          continue;
        }
        final p = normalizeFolderPath('${item['path'] ?? ''}');
        if (p.isEmpty || isHomeDirectory(p, _hostHome(h.id))) continue;
        final key = '${h.id}|$p';
        if (!groups.containsKey(key)) {
          groups[key] = [];
          catalogOnlyKeys.add(key);
          catalogSortKey[key] =
              '${rel.isNotEmpty ? rel : _tail(p).toLowerCase()}|${h.name.toLowerCase()}';
        }
      }
    }
    catalogOnlyKeys.sort(
      (a, b) => (catalogSortKey[a] ?? a).toLowerCase().compareTo(
        (catalogSortKey[b] ?? b).toLowerCase(),
      ),
    );
    final catalogSet = catalogOnlyKeys.toSet();
    final primaryKeys = [
      for (final k in groups.keys)
        if (!catalogSet.contains(k)) k,
    ];
    final pinnedKeys = <String>[
      for (final h in _hosts)
        for (final dir in _pinnedFoldersFor(h.id)) '${h.id}|$dir',
    ];
    final order = orderFolderKeys(
      allKeys: [...primaryKeys, ...catalogOnlyKeys],
      primaryQuickKey: primaryQuickKey,
      pinnedKeys: pinnedKeys,
      isWorking: (k) => (groups[k] ?? const []).any(
        (c) => isChatActive(c.info) || c.earlier.any((e) => e.needsAttention),
      ),
      lastWorkedMs: (k) => [
        for (final c in groups[k] ?? const <_Chat>[]) chatLastWorkedMs(c.info),
      ].fold(0, (a, b) => b > a ? b : a),
    );
    return (
      groups: groups,
      order: _steady.apply('folders ${_workspace ?? ''}', order),
    );
  }

  /// [chats] in the order the list keeps while the owner points at it.
  List<_Chat> _steadyChats(String list, List<_Chat> chats) {
    String key(_Chat c) => '${c.host.id}|${c.id}';
    final byKey = {for (final c in chats) key(c): c};
    return [
      for (final k in _steady.apply(list, [for (final c in chats) key(c)]))
        byKey[k]!,
    ];
  }

  void _open(
    String? host,
    Map<String, dynamic> info, {
    required bool wide,
    VoidCallback? onBack,
  }) {
    final client = _client!;
    final id = '${info['id']}';
    if (_removedChats.contains((host, id))) return;
    var cwd = '${info['cwd'] ?? ''}';
    if (cwd.isEmpty) {
      for (final c in _chats) {
        if (c.host.id == host && c.id == id) {
          cwd = '${c.info['cwd'] ?? ''}';
          break;
        }
      }
    }
    final was = _currentKey;
    if (was != null && was != '$host|$id') _lastChat = was;
    if (wide || widget.recent) {
      final open = _thread;
      if (open != null && open.id == id && open.host == host) {
        if (_composing != null || cwd.isNotEmpty) {
          setState(() {
            _composing = null;
            _noteActiveFolder(host, cwd);
          });
        }
        open.requestComposerFocus();
        return;
      }
      _thread?.dispose();
      final next = ChatThread(client, host, id);
      setState(() {
        _composing = null;
        _thread = next;
        _noteActiveFolder(host, cwd);
      });
      return;
    }
    if (cwd.isNotEmpty) {
      setState(() => _noteActiveFolder(host, cwd));
    }
    // A chat already fills the screen: show the other one in its place, without a new page.
    final shown = _routeThread;
    if (shown != null) {
      if (shown.value.id == id && shown.value.host == host) return;
      final old = shown.value;
      final next = ChatThread(client, host, id);
      shown.value = next;
      old.dispose();
      return;
    }
    final current = ValueNotifier(ChatThread(client, host, id));
    final route = MaterialPageRoute<void>(
      // A Scaffold of its own, so the chat's messages (snack bars) show above it.
      builder: (c) => Scaffold(
        resizeToAvoidBottomInset: false,
        backgroundColor: Colors.transparent,
        body: ValueListenableBuilder<ChatThread>(
          valueListenable: current,
          builder: (c, thread, _) => Stack(
            children: [
              ChatThreadView(
                key: ValueKey('${thread.host}|${thread.id}'),
                core: widget.core,
                thread: thread,
                selfId: widget.selfId,
                hostName: _hostName,
                deviceMode: _deviceMode,
                fallbackKnownModels: _fallbackKnownModels(),
                onClose: () => Navigator.pop(c),
                onDeleted: () => _chatsRemoved(thread.host, {thread.id}),
                onMissing: () => _missingChat(thread),
                onOpenChat: (info) =>
                    _openHandoff(thread.host, info, wide: false),
              ),
              Positioned.fill(
                child: IgnorePointer(
                  child: SafeArea(
                    // Above the message box and its option row.
                    child: ChatPrefixHint(armed: _keys.armed, bottom: 112),
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
    _routeOpen = true;
    _routeThread = current;
    _chatRoute = route;
    // As the pop starts, so the screen below is already the right one while it slides away.
    if (onBack != null) unawaited(route.popped.then((_) => onBack()));
    unawaited(
      Navigator.of(context).push(route).whenComplete(() {
        if (!_removedChats.contains((current.value.host, current.value.id))) {
          _lastChat = '${current.value.host}|${current.value.id}';
        }
        current.value.dispose();
        current.dispose();
        if (identical(_routeThread, current)) {
          _routeThread = null;
          _chatRoute = null;
        }
        _routeOpen = false;
        unawaited(_refresh());
      }),
    );
  }

  /// The open chat as host|id, on either layout.
  String? get _currentKey {
    final t = _routeThread?.value ?? _thread;
    return t == null ? null : '${t.host}|${t.id}';
  }

  void _missingChat(ChatThread thread) {
    if (_thread != thread && _routeThread?.value != thread) return;
    _chatsRemoved(thread.host, {thread.id});
    showCoveyNotice(context, 'This chat is no longer on its device.');
  }

  void _chatsRemoved(String? host, Set<String> ids) {
    bool matches(ChatThread? thread) =>
        thread != null && thread.host == host && ids.contains(thread.id);
    final closeRoute = matches(_routeThread?.value);
    final closeRecent = widget.recent && !_lastWide && matches(_thread);
    setState(() {
      for (final id in ids) {
        _removedChats.add((host, id));
        if (_lastChat == '$host|$id') _lastChat = null;
      }
      if (matches(_thread)) {
        _thread!.dispose();
        _thread = null;
      }
    });
    if (closeRoute) _closeChat();
    if (closeRecent) unawaited(Navigator.maybePop(context));
    if (_client case final client?) unawaited(_refreshHost(client, host));
  }

  /// Chats in the order they were started, like tmux's window numbers: steady while their
  /// activity reorders the list.
  List<_Chat> get _chatsByStart {
    final out = _chats
      ..sort((a, b) {
        final ca = (a.info['created'] as num?)?.toInt() ?? a.updated;
        final cb = (b.info['created'] as num?)?.toInt() ?? b.updated;
        final c = ca.compareTo(cb);
        return c != 0 ? c : a.id.compareTo(b.id);
      });
    return out;
  }

  /// Keys count only while this tab or the chat it opened is in front.
  bool _keysActive() {
    if (!mounted || _client == null) return false;
    if (_chatRoute?.isCurrent ?? false) return true;
    return _routeThread == null && (_ownRoute?.isCurrent ?? true);
  }

  void _onKey(ChatKeyCommand cmd) {
    if (!mounted || _client == null) return;
    final wide = _lastWide;
    switch (cmd.key) {
      case ChatKey.next || ChatKey.previous:
        final chats = _chatsByStart;
        if (chats.isEmpty) return;
        final at = chats.indexWhere(
          (c) => '${c.host.id}|${c.id}' == _currentKey,
        );
        final step = cmd.key == ChatKey.next ? 1 : -1;
        final i = at < 0
            ? (step > 0 ? 0 : chats.length - 1)
            : (at + step + chats.length) % chats.length;
        _open(chats[i].host.id, chats[i].info, wide: wide);
      case ChatKey.jump:
        final chats = _chatsByStart;
        final i = cmd.index ?? 0;
        if (i < chats.length) {
          _open(chats[i].host.id, chats[i].info, wide: wide);
        }
      case ChatKey.last:
        final last = _lastChat;
        if (last == null) return;
        for (final c in [
          for (final h in _chats) ...[h, ...h.earlier],
        ]) {
          if ('${c.host.id}|${c.id}' == last) {
            _open(c.host.id, c.info, wide: wide);
            return;
          }
        }
      case ChatKey.create:
        _newChatHere(wide: wide);
      case ChatKey.pick:
        unawaited(_pickChat(wide: wide));
      case ChatKey.close:
        _closeChat();
      case ChatKey.help:
        unawaited(_keysHelp());
    }
  }

  /// Ctrl+D or Ctrl+B d: closes the open chat (or New chat) and goes back to the list.
  void _closeChat() {
    final route = _chatRoute;
    if (route != null && route.isActive) {
      if (route.isCurrent) {
        Navigator.of(context).pop();
      } else {
        Navigator.of(context).removeRoute(route);
      }
      return;
    }
    if (_composing != null) {
      _closeComposer();
      return;
    }
    final t = _thread;
    if (t != null) {
      _lastChat = '${t.host}|${t.id}';
      t.dispose();
      setState(() => _thread = null);
    }
  }

  /// Ctrl+B w: every chat in start order, to find one and open it.
  Future<void> _pickChat({required bool wide}) async {
    final chats = _chatsByStart;
    final current = _currentKey;
    final multi = _hosts.length > 1;
    final pick = await showChatPicker(context, [
      for (final c in chats)
        ChatPickEntry(
          title: '${c.info['title'] ?? ''}'.isEmpty
              ? 'New chat'
              : '${c.info['title']}',
          detail: [
            '${c.info['provider_name'] ?? c.info['provider']}',
            if (multi) c.host.name,
            _tail('${c.info['cwd'] ?? ''}'),
          ].where((s) => s.isNotEmpty).join(' · '),
          status: switch (c.status) {
            'waiting' => 'needs you',
            'working' || 'starting' => 'working',
            'error' => 'error',
            _ => '',
          },
          current: '${c.host.id}|${c.id}' == current,
        ),
    ]);
    if (pick == null || !mounted || pick >= chats.length) return;
    _open(chats[pick].host.id, chats[pick].info, wide: _lastWide);
  }

  Future<void> _keysHelp() => showDialog<void>(
    context: context,
    builder: (c) => AlertDialog(
      key: const ValueKey('chat-keys-help'),
      title: const Text('Keyboard'),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          const Text('Press Ctrl+B, let go, then:'),
          const SizedBox(height: 8),
          for (final (k, what) in [
            ('n / p', 'next or previous chat'),
            ('l', 'the chat you had open before'),
            ('0–9', 'chat by number, as Ctrl+B w numbers them'),
            ('c', 'new chat'),
            ('w', 'find a chat'),
            ('d', 'close the chat'),
          ])
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 2),
              child: Row(
                children: [
                  SizedBox(
                    width: 64,
                    child: Text(
                      k,
                      style: const TextStyle(
                        fontFamily: 'monospace',
                        fontWeight: FontWeight.w700,
                      ),
                    ),
                  ),
                  Expanded(child: Text(what)),
                ],
              ),
            ),
          const SizedBox(height: 8),
          const Text('Ctrl+D in an empty message box closes the chat.'),
        ],
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(c), child: const Text('OK')),
      ],
    ),
  );

  /// The agent noted the chat started on [host]; list it at once.
  void _noteStarted(String? host) {
    if (host != null && !_started.contains(host)) {
      setState(() => _started = {..._started, host});
    }
  }

  /// The project whose chats are shown, which New chat then starts in; null in the list of all.
  ({String? host, String? cwd, bool quick})? get _shownProject {
    final key = _openFolderKey;
    if (key == null) return null;
    final (host, path) = _parseFolderKey(key);
    final quick = path == kQuickChatFolderKey;
    return (host: host, cwd: quick || path.isEmpty ? null : path, quick: quick);
  }

  void _newChatHere({required bool wide}) {
    final shown = _shownProject;
    unawaited(
      _newChat(
        wide: wide,
        host: shown?.host,
        localProject: shown?.cwd,
        quick: shown?.quick ?? false,
      ),
    );
  }

  /// Opens New chat in the main pane (wide screens), for [cwd] on [host] when given.
  void _compose({String? host, String? cwd, bool quick = false}) {
    if (_client == null) return;
    final quickChat = quick || widget.recent;
    final targetHost = host;
    setState(() {
      _composing = (
        host: targetHost,
        cwd: quickChat ? null : cwd,
        quick: quickChat,
        key: UniqueKey(),
      );
      if (quickChat) {
        _lastActiveFolderKey = _quickKeyFor(null);
      } else if (cwd != null && cwd.isNotEmpty) {
        _noteActiveFolder(targetHost, cwd);
      }
    });
  }

  void _closeComposer() {
    if (widget.recent && _thread == null) {
      unawaited(Navigator.maybePop(context));
    } else {
      setState(() => _composing = null);
    }
  }

  Future<void> _newChat({
    required bool wide,
    String? localProject,
    String? host,
    bool quick = false,
  }) async {
    final client = _client;
    if (client == null) return;
    if (wide || widget.recent) {
      _compose(host: host, cwd: localProject, quick: quick);
      return;
    }
    final targetHost = _host(host);
    final open = await showModalBottomSheet<OpenChat>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => NewChatSheet(
        client: client,
        core: widget.core,
        host: targetHost,
        hosts: localProject == null ? _hosts : const [],
        cwd: quick ? null : localProject,
        quick: quick,
        quotas: _quotasForHost(targetHost.id),
        profileGroups: _quotaHost == targetHost.id ? _profileGroups : const [],
        fallbackKnownModels: _fallbackKnownModels(),
        onProfileGroupsChanged: () {
          unawaited(_refresh(force: true));
          unawaited(_loadQuota());
        },
      ),
    );
    if (open == null || !mounted) return;
    if (_workspace != null && open.info['id'] != null) {
      unawaited(
        client
            .configure(open.host, '${open.info['id']}', {
              'workspace': _workspace,
            })
            .catchError((_) => const <String, dynamic>{}),
      );
    }
    _noteStarted(open.host);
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
      builder: (_) =>
          HistorySheet(client: client, hosts: _hosts, host: _host(null)),
    );
    if (open == null || !mounted) return;
    _noteStarted(open.host);
    unawaited(_refresh(force: true));
    _open(open.host, open.info, wide: wide);
  }

  /// The device's answer mode (Covey's settings; agents read it via `covey mcp`) for the device the list shows.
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

  /// Long press on a chat: quick actions without opening it.
  /// Whether this device gets the chat's alerts: its subscriber list once set, else the
  /// device that started it (the chat's own device when nobody else did).
  bool _alertsHere(_Chat c) {
    final info = c.info;
    final me = c.host.id == null ? 'self' : widget.selfId;
    if (info['alerts_set'] == true) {
      return ((info['alerts_to'] as List?) ?? const []).contains(me);
    }
    final origin = '${info['origin'] ?? ''}';
    if (origin.isEmpty) return c.host.id == null;
    return origin == me || info['mine'] == true;
  }

  Future<void> _rowMenu(_Chat c) async {
    final info = c.info;
    final alertsOn = _alertsHere(c);
    final cwd = '${info['cwd'] ?? ''}'.trim();
    final v = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (s) => SafeArea(
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              if (cwd.isNotEmpty) ...[
                // A phone always has its own terminal; every other one is an add-on.
                if (hasAddon(widget.core, 'terminal') ||
                    c.host.id == null && Platform.isAndroid)
                  ListTile(
                    key: const ValueKey('chat-row-terminal'),
                    leading: const Icon(Icons.terminal),
                    title: const Text('Open in terminal'),
                    onTap: () => Navigator.pop(s, 'terminal'),
                  ),
                if (hasAddon(widget.core, 'files'))
                  ListTile(
                    key: const ValueKey('chat-row-files'),
                    leading: const Icon(Icons.folder_outlined),
                    title: const Text('Open in Files'),
                    onTap: () => Navigator.pop(s, 'files'),
                  ),
              ],
              ListTile(
                key: const ValueKey('chat-row-workspace'),
                leading: const Icon(Icons.workspaces_outlined),
                title: const Text('Move to workspace…'),
                subtitle: Text(workspaceName(_chatWorkspace(c))),
                onTap: () => Navigator.pop(s, 'workspace'),
              ),
              if (canMoveChat(info))
                ListTile(
                  key: const ValueKey('chat-row-project'),
                  leading: const Icon(Icons.drive_file_move_outline),
                  title: const Text('Move to project…'),
                  onTap: () => Navigator.pop(s, 'project'),
                ),
              ListTile(
                leading: const Icon(Icons.all_inclusive),
                title: Text(
                  info['loop'] == true ? 'Stop loop mode' : 'Loop mode',
                ),
                onTap: () => Navigator.pop(s, 'loop'),
              ),
              ListTile(
                key: const ValueKey('chat-row-alerts'),
                leading: Icon(
                  alertsOn
                      ? Icons.notifications_off_outlined
                      : Icons.notifications_active_outlined,
                ),
                title: Text(
                  alertsOn
                      ? 'Stop alerts on this device'
                      : 'Get alerts on this device',
                ),
                onTap: () => Navigator.pop(s, 'alerts'),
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
                title: const Text('Remove from Covey…'),
                onTap: () => Navigator.pop(s, 'delete'),
              ),
            ],
          ),
        ),
      ),
    );
    if (v == null || !mounted) return;
    if (v == 'terminal') {
      await _openChatInTerminal(c, cwd);
      return;
    }
    if (v == 'files') {
      _openChatInFiles(c, cwd);
      return;
    }
    final client = _client;
    if (client == null) return;
    try {
      switch (v) {
        case 'workspace':
          await _moveChatWorkspace(c);
        case 'project':
          await moveChatToProject(context, client, c.host.id, info);
        case 'loop':
          await client.configure(c.host.id, c.id, {
            'loop': info['loop'] != true,
          });
        case 'alerts':
          await client.setChatAlert(c.host.id, c.id, on: !alertsOn);
        case 'cancel' || 'stop':
          await client.action(c.host.id, c.id, v);
        case 'delete':
          final confirmed = await confirmChatRemoval(context, c.info);
          if (!confirmed || !mounted) return;
          await client.delete(c.host.id, c.id);
          if (mounted) _chatsRemoved(c.host.id, {c.id});
          return;
      }
    } catch (e) {
      if (mounted) {
        final action = v == 'delete' ? 'Could not remove the chat. ' : '';
        showCoveyNotice(context, '$action${agentsErrorText(e)}');
      }
    }
    unawaited(_refresh(force: true));
  }

  Future<void> _openChatInTerminal(_Chat c, String cwd) async {
    final peer = c.host.id == null
        ? null
        : <String, dynamic>{'id': c.host.id, 'name': c.host.name};
    try {
      if (widget.onOpenTerminalPath != null) {
        await widget.onOpenTerminalPath!(peer, cwd);
        return;
      }
      final workspace = TerminalWorkspaceScope.of(context);
      if (peer == null) {
        if (workspace?.openLocalPath != null) {
          await workspace!.openLocalPath!(cwd);
          return;
        }
        if (Platform.isLinux) {
          final opened = await ExternalTerminal.open(widget.core, dir: cwd);
          if (opened == null && mounted) {
            showCoveyNotice(context, 'tmux is not installed on this device.');
          }
          return;
        }
      } else {
        if (workspace?.openRemotePath != null) {
          await workspace!.openRemotePath!(peer, cwd);
          return;
        }
        if (widget.onOpenTerminal != null) {
          widget.onOpenTerminal!(peer);
          return;
        }
      }
      if (mounted) {
        showCoveyNotice(context, 'Terminal is not available from this view.');
      }
    } catch (e) {
      if (mounted) showCoveyNotice(context, agentsErrorText(e));
    }
  }

  void _openChatInFiles(_Chat c, String cwd) {
    final peer = c.host.id == null
        ? null
        : <String, dynamic>{'id': c.host.id, 'name': c.host.name};
    if (widget.onOpenFiles != null) {
      widget.onOpenFiles!(peer, cwd);
      return;
    }
    unawaited(
      Navigator.of(context).push(
        MaterialPageRoute<void>(
          builder: (_) => FileManager(
            core: widget.core,
            remotePeer: peer,
            openPath: cwd,
            openPathIsDirectory: true,
          ),
        ),
      ),
    );
  }

  Future<void> _moveChatWorkspace(_Chat c) async {
    final client = _client;
    if (client == null || !mounted) return;
    final target = await showMoveToNamedGroupSheet(
      context,
      title: 'Move chat to workspace',
      current: workspaceName(_chatWorkspace(c)),
      groups: [for (final w in _workspaces) workspaceName(w)],
      pickKeyPrefix: 'workspace-pick-',
      newKey: const ValueKey('workspace-pick-new'),
      newLabel: 'New workspace…',
      onAdd: _addWorkspaceDialog,
    );
    if (target == null || !mounted) return;
    await client.configure(c.host.id, c.id, {'workspace': target});
    unawaited(_refresh(force: true));
  }

  Future<String?> _addWorkspaceDialog() async {
    final name = await showAddNamedGroupDialog(
      context,
      title: 'New workspace',
      hintText: 'Workspace name',
      inputKey: const ValueKey('workspace-new-input'),
      saveKey: const ValueKey('workspace-new-save'),
    );
    if (name == null || name.isEmpty || _client == null) return null;
    if (!_workspaces.any((w) => workspaceKey(w) == workspaceKey(name))) {
      // Only this device's names: folder workspaces come from its folders, and one saved
      // here as a name would outlive its folder.
      final saved = _overviews[null]?['workspaces'];
      final next = [
        for (final w
            in saved is List && saved.isNotEmpty ? saved : _defaultWorkspaces)
          '$w',
        name,
      ];
      try {
        await _client!.saveWorkspaces(null, next);
      } catch (_) {}
      if (mounted) {
        setState(() {
          final local = _overviews[null];
          if (local != null) local['workspaces'] = next;
        });
      }
    }
    return name;
  }

  /// Chats per workspace ([workspaceKey]) on every device, whatever the filters show.
  Map<String, int> _workspaceChatCounts() {
    final counts = <String, int>{};
    for (final e in _overviews.entries) {
      for (final s in (e.value['sessions'] as List?) ?? const []) {
        if (s is! Map || _removedChats.contains((e.key, '${s['id']}'))) {
          continue;
        }
        final chat = _Chat(_host(e.key), Map<String, dynamic>.from(s));
        final key = workspaceKey(_chatWorkspace(chat));
        counts[key] = (counts[key] ?? 0) + 1;
      }
    }
    return counts;
  }

  Future<void> _manageWorkspaces() async {
    final client = _client;
    if (client == null) return;
    await showWorkspacesSheet(
      context,
      client: client,
      hosts: [
        for (final h in _hosts)
          if (h.id == null || _listed(h.id)) h,
      ],
      overviews: () => _overviews,
      chatCounts: _workspaceChatCounts,
      onNew: _addWorkspaceDialog,
      onChanged: () => _refresh(force: true),
    );
    if (!mounted || _workspace == null) return;
    // The workspace the list was filtered by may be gone.
    final open = workspaceKey(_workspace!);
    if (!_workspaces.any((w) => workspaceKey(w) == open)) {
      setState(() => _workspace = null);
    }
  }

  /// The workspace filters, with Edit pinned beside them so it never scrolls out of sight.
  Widget _workspaceStrip(AgentsPalette p, {required double horizontal}) => Row(
    children: [
      Expanded(
        child: WorkspaceChipStrip(
          items: _workspaces,
          selected: _workspace,
          onSelect: (w) => setState(() {
            _workspace = w;
            _openFolderKey = null;
          }),
          horizontalPadding: horizontal,
          stripKey: const ValueKey('chat-workspaces'),
          allKey: const ValueKey('workspace-chip-all'),
          itemKeyPrefix: 'workspace-chip-',
          labelOf: workspaceName,
          height: 40,
        ),
      ),
      IconButton(
        key: const ValueKey('workspaces-edit'),
        tooltip: 'Edit workspaces',
        constraints: const BoxConstraints.tightFor(width: 40, height: 40),
        padding: EdgeInsets.zero,
        icon: Icon(Icons.edit_outlined, size: 18, color: p.muted),
        onPressed: _client == null
            ? null
            : () => unawaited(_manageWorkspaces()),
      ),
      SizedBox(width: horizontal / 2),
    ],
  );

  void _deviceAlerts() {
    unawaited(
      Navigator.of(context)
          .push(
            MaterialPageRoute<void>(
              builder: (c) => Scaffold(
                appBar: AppBar(title: const Text('Chats from devices')),
                body: DeviceAlertsScreen(
                  core: widget.core,
                  peers: widget.peers,
                  selfId: widget.selfId,
                ),
              ),
            ),
          )
          .then((_) => _readFollowing()),
    );
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    _ownRoute = ModalRoute.of(context);
    return Stack(
      children: [
        Positioned.fill(child: _layout(p)),
        Positioned.fill(
          child: IgnorePointer(
            // Above the New chat button.
            child: ChatPrefixHint(armed: _keys.armed, bottom: 84),
          ),
        ),
      ],
    );
  }

  Widget _layout(AgentsPalette p) {
    return LayoutBuilder(
      builder: (context, c) {
        final wide = AgentChatsTab.usesSidebar(c.maxWidth);
        _lastWide = wide;
        if (!wide) {
          return widget.recent
              ? _mainPane(p, compact: true)
              : _list(p, wide: false);
        }
        final sidebarWidth = _sidebarWidth
            .clamp(220.0, max(220.0, c.maxWidth - 560))
            .toDouble();
        return CallbackShortcuts(
          bindings: {
            const SingleActivator(LogicalKeyboardKey.keyN, control: true): () =>
                _compose(),
          },
          child: Focus(
            autofocus: true,
            child: Row(
              children: [
                SizedBox(
                  width: sidebarWidth,
                  child: _sidebar(
                    p,
                    compactHeader:
                        sidebarWidth < 350 ||
                        MediaQuery.textScalerOf(context).scale(18) > 20,
                  ),
                ),
                PaneResizeHandle(
                  key: const ValueKey('agents-sidebar-resize'),
                  color: p.border,
                  onDrag: (dx) => setState(
                    () => _sidebarWidth = (_sidebarWidth + dx).clamp(
                      220.0,
                      min(560.0, max(220.0, c.maxWidth - 560)),
                    ),
                  ),
                  onDragEnd: _saveLayout,
                ),
                Expanded(child: _mainPane(p)),
              ],
            ),
          ),
        );
      },
    );
  }

  /// The wide screen's right side: New chat, the open chat, or an overview.
  Widget _mainPane(AgentsPalette p, {bool compact = false}) {
    final c = _composing;
    final t = _thread;
    final shown = _shownProject;
    if (c != null) {
      return Material(
        color: p.screen,
        child: Align(
          alignment: Alignment.topCenter,
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 780),
            child: Padding(
              padding: const EdgeInsets.only(top: 16),
              child: NewChatSheet(
                key: c.key,
                client: _client!,
                core: widget.core,
                host: _host(c.host),
                hosts: c.cwd == null ? _hosts : const [],
                cwd: c.cwd,
                quick: c.quick,
                quotas: _quotasForHost(_host(c.host).id),
                profileGroups: _quotaHost == _host(c.host).id
                    ? _profileGroups
                    : const [],
                fallbackKnownModels: _fallbackKnownModels(),
                onProfileGroupsChanged: () {
                  unawaited(_refresh(force: true));
                  unawaited(_loadQuota());
                },
                onOpen: (open) {
                  _noteStarted(open.host);
                  setState(() => _composing = null);
                  unawaited(_refresh(force: true));
                  _open(open.host, open.info, wide: true);
                },
                onClose: widget.recent && t == null && !compact
                    ? null
                    : _closeComposer,
              ),
            ),
          ),
        ),
      );
    }
    if (t != null) {
      return ChatThreadView(
        key: ValueKey('${t.host}|${t.id}'),
        core: widget.core,
        thread: t,
        selfId: widget.selfId,
        hostName: _hostName,
        deviceMode: _deviceMode,
        fallbackKnownModels: _fallbackKnownModels(),
        onClose: compact ? () => Navigator.pop(context) : null,
        stepWidth: _stepWidth,
        onStepWidth: (w) {
          _stepWidth = w;
          _saveLayout();
        },
        onOpenChat: (info) => _openHandoff(t.host, info, wide: true),
        onDeleted: () => _chatsRemoved(t.host, {t.id}),
        onMissing: () => _missingChat(t),
      );
    }
    // Nothing open: the agents to start a chat with, right away.
    if (_client != null) {
      return Material(
        key: const ValueKey('agents-overview'),
        color: p.screen,
        child: Align(
          alignment: Alignment.topCenter,
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 900),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(8, 8, 8, 0),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [_notifyOffers(p)],
                  ),
                ),
                Expanded(
                  child: Padding(
                    padding: const EdgeInsets.only(top: 12),
                    child: NewChatSheet(
                      key: const ValueKey('start'),
                      client: _client!,
                      core: widget.core,
                      host: _host(shown?.host),
                      hosts: shown?.cwd == null ? _hosts : const [],
                      cwd: shown?.cwd,
                      quick: widget.recent || (shown?.quick ?? false),
                      onClose: widget.recent && compact
                          ? () => Navigator.pop(context)
                          : null,
                      quotas: _quotasForHost(shown?.host),
                      profileGroups: _quotaHost == shown?.host
                          ? _profileGroups
                          : const [],
                      fallbackKnownModels: _fallbackKnownModels(),
                      onProfileGroupsChanged: () {
                        unawaited(_refresh(force: true));
                        unawaited(_loadQuota());
                      },
                      onOpen: (open) {
                        _noteStarted(open.host);
                        unawaited(_refresh(force: true));
                        _open(open.host, open.info, wide: true);
                      },
                    ),
                  ),
                ),
              ],
            ),
          ),
        ),
      );
    }
    return ColoredBox(
      color: p.screen,
      child: Align(
        alignment: Alignment.topCenter,
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 820),
          child: ListView(
            key: const ValueKey('agents-overview'),
            padding: const EdgeInsets.fromLTRB(8, 28, 8, 24),
            children: [
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 16),
                child: Row(
                  children: [
                    Icon(Icons.forum_outlined, size: 22, color: p.tertiary),
                    const SizedBox(width: 10),
                    Expanded(
                      child: Text(
                        'Pick a chat or start a new one',
                        style: TextStyle(fontSize: 15, color: p.muted),
                      ),
                    ),
                    Text(
                      'Ctrl+N',
                      style: TextStyle(fontSize: 12, color: p.tertiary),
                    ),
                  ],
                ),
              ),
              const SizedBox(height: 12),
              _notifyOffers(p),
            ],
          ),
        ),
      ),
    );
  }

  /// The wide screen's sidebar: one New chat, the device filter, chats that need you, then
  /// project Folder Tiles (tap to drill into that folder's chats), and the tab's tools below.
  Widget _sidebar(AgentsPalette p, {required bool compactHeader}) {
    // Rows keep their place while chats work: newest started first, never by last
    // activity, so two working chats do not swap places under the pointer. Folders with
    // work move up, but never while the pointer is on the list (SteadyOrder).
    final chats = widget.recent
        ? _steadyChats('recent', _chats)
        : _chatsByStart.reversed.toList();
    final (:groups, :order) = widget.recent
        ? (groups: const <String, List<_Chat>>{}, order: const <String>[])
        : _groupedChats(chats);
    final recentMatches = widget.recent
        ? chats.where(_chatMatches)
        : const <_Chat>[];
    final openFolder = _openFolderKey;
    final localError = _errors[null];
    final error = _clientError ?? localError;
    return Material(
      color: p.screen,
      child: Column(
        children: [
          Padding(
            padding: widget.recent
                ? const EdgeInsets.fromLTRB(2, 12, 6, 6)
                : const EdgeInsets.fromLTRB(16, 12, 10, 6),
            child: Row(
              children: [
                if (widget.recent)
                  BackButton(
                    key: const ValueKey('recent-chats-back'),
                    onPressed: () => Navigator.maybePop(context),
                  ),
                Expanded(
                  child: Text(
                    widget.recent ? 'Recent chats' : 'Projects',
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 18,
                      fontWeight: FontWeight.w700,
                      color: p.foreground,
                    ),
                  ),
                ),
                if (openFolder == null) _refreshChatsButton(),
                if (!widget.recent)
                  Builder(
                    builder: (anchor) => IconButton(
                      key: const ValueKey('project-button'),
                      tooltip: 'Agent and project actions',
                      visualDensity: VisualDensity.compact,
                      icon: const Icon(Icons.more_vert, size: 19),
                      onPressed: () =>
                          unawaited(_projectMenu(anchor, wide: true)),
                    ),
                  ),
                if (compactHeader)
                  IconButton.filledTonal(
                    key: const ValueKey('agent-new-chat'),
                    tooltip: 'New chat (Ctrl+N)',
                    onPressed: _client == null
                        ? null
                        : () => _newChatHere(wide: true),
                    icon: const Icon(Icons.add, size: 18),
                  )
                else
                  Tooltip(
                    message: 'New chat (Ctrl+N)',
                    child: FilledButton.tonalIcon(
                      key: const ValueKey('agent-new-chat'),
                      style: widget.recent
                          ? FilledButton.styleFrom(
                              padding: const EdgeInsets.symmetric(
                                horizontal: 12,
                              ),
                            )
                          : null,
                      onPressed: _client == null
                          ? null
                          : () => _newChatHere(wide: true),
                      icon: const Icon(Icons.add, size: 18),
                      label: const Text('New chat'),
                    ),
                  ),
              ],
            ),
          ),
          _workspaceStrip(p, horizontal: 12),
          if (_query.isNotEmpty || order.length > 1 || chats.isNotEmpty)
            _searchBox(horizontal: 12),
          if (error != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(12, 6, 12, 0),
              child: AgentsCard(
                color: p.warningBg,
                padding: const EdgeInsets.all(10),
                child: Text(
                  error,
                  style: TextStyle(fontSize: 12, color: p.warning),
                ),
              ),
            ),
          _attentionButton(p, chats, wide: true),
          Expanded(
            child: _steady.region(
              child: RefreshIndicator(
                onRefresh: () => _refreshChatList(openFolder),
                child: ListView(
                  key: ValueKey(
                    widget.recent ? 'quick-chats-sidebar' : 'agent-chats',
                  ),
                  padding: const EdgeInsets.only(bottom: 12),
                  physics: const AlwaysScrollableScrollPhysics(),
                  children: [
                    if (openFolder != null)
                      ..._openFolderWidgets(
                        p,
                        openFolder,
                        groups[openFolder] ?? const [],
                        wide: true,
                      )
                    else ...[
                      if (widget.recent) ...[
                        for (final c in recentMatches)
                          ..._rows(p, c, wide: true),
                        if (_query.trim().isNotEmpty && recentMatches.isEmpty)
                          _noMatch(p),
                      ] else ...[
                        for (final k in order)
                          if (_folderMatches(k, groups[k]!))
                            _folderTile(p, k, groups[k]!, wide: true),
                        if (_query.trim().isNotEmpty &&
                            !order.any((k) => _folderMatches(k, groups[k]!)))
                          _noMatch(p),
                      ],
                    ],
                    if (chats.isEmpty && order.length <= 1 && _client != null)
                      Padding(
                        padding: const EdgeInsets.fromLTRB(20, 32, 20, 0),
                        child: Text(
                          widget.recent
                              ? 'No recent chats'
                              : 'Chat with Claude Code, Codex, Antigravity, Qwen and other agents '
                                    'on this device or a paired one, without a terminal.',
                          textAlign: TextAlign.center,
                          style: TextStyle(color: p.muted),
                        ),
                      ),
                  ],
                ),
              ),
            ),
          ),
          if (_limitsOpen)
            PaneResizeHandle(
              key: const ValueKey('agents-limits-resize'),
              axis: Axis.vertical,
              color: p.border,
              onDrag: (dy) => setState(() {
                final screen = MediaQuery.sizeOf(context).height;
                _limitsHeight = ((_limitsHeight ?? screen * 0.38) - dy).clamp(
                  60.0,
                  max(60.0, screen * 0.75),
                );
              }),
              onDragEnd: _saveLayout,
            ),
          AccountLimitsPanel(
            quotas: _quotaHost == _quotaTarget ? _quotas : const [],
            open: _limitsOpen,
            onToggle: () => setState(() => _limitsOpen = !_limitsOpen),
            title:
                'Limits${_quotaHost == null ? '' : ' · ${_hostName(_quotaHost)}'}',
            checkedAt: _quotaAt,
            loading: _quotaLoading,
            onRefresh: () => unawaited(_loadQuota(refresh: true)),
            onSignIn: (q) => unawaited(_signIn(q)),
            highlight: _thread != null && _thread!.host == _quotaHost
                ? '${_thread!.info['provider'] ?? ''}/${_thread!.info['account'] ?? ''}'
                : null,
            inUse: {
              for (final c in _chats)
                if (c.host.id == _quotaHost &&
                    (c.status == 'working' ||
                        c.status == 'starting' ||
                        c.status == 'waiting'))
                  '${c.info['provider'] ?? ''}/${c.info['account'] ?? ''}',
            },
            showGroupStrip: false,
            maxHeight:
                (_limitsHeight ?? MediaQuery.sizeOf(context).height * 0.38)
                    .clamp(
                      60.0,
                      max(60.0, MediaQuery.sizeOf(context).height * 0.75),
                    ),
            fill: _limitsHeight != null,
          ),
          Container(height: 1, color: p.border),
          // The system's navigation bar must not cover the toolbar (the chat pane beside it
          // keeps its own SafeArea).
          SafeArea(
            top: false,
            left: false,
            right: false,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 2),
              // Six actions in the sidebar's width: compact buttons.
              child: IconButtonTheme(
                data: IconButtonThemeData(
                  style: IconButton.styleFrom(
                    visualDensity: VisualDensity.compact,
                  ),
                ),
                child: Row(
                  children: [
                    IconButton(
                      key: const ValueKey('agent-history'),
                      tooltip: 'Resume a session',
                      icon: const Icon(Icons.history, size: 20),
                      onPressed: _client == null
                          ? null
                          : () => unawaited(_history(wide: true)),
                    ),
                    IconButton(
                      key: const ValueKey('agent-devices'),
                      tooltip: 'Chats from devices',
                      icon: const Icon(Icons.devices_outlined, size: 20),
                      onPressed: _deviceAlerts,
                    ),
                    const Spacer(),
                    _modeChip(p),
                  ],
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }

  /// Signs a signed-out account in again, then reads the limits anew.
  Future<void> _signIn(Map q) async {
    final client = _client;
    if (client == null) return;
    final added = await ChatProfileActions.reSignIn(
      context,
      client: client,
      host: _quotaHost,
      quota: q,
    );
    if (added == null || !mounted) return;
    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
      SnackBar(content: Text('${q['name'] ?? q['provider']} signed in')),
    );
    await _loadQuota(refresh: true);
  }

  (String?, String) _parseFolderKey(String key) {
    final sep = key.indexOf('|');
    if (sep < 0) return (null, key);
    final rawHost = key.substring(0, sep);
    final path = key.substring(sep + 1);
    return (rawHost == 'null' || rawHost.isEmpty ? null : rawHost, path);
  }

  List<Map<String, dynamic>> _projectLoansFor(String? hostId) {
    final raw = _overviews[hostId]?['project_loans'];
    if (raw is! List) return const [];
    return [
      for (final item in raw)
        if (item is Map) Map<String, dynamic>.from(item),
    ];
  }

  Map<String, dynamic>? _loanForFolder(String? hostId, String cwd) {
    final norm = normalizeFolderPath(cwd);
    if (norm.isEmpty) return null;
    for (final loan in _projectLoansFor(hostId)) {
      final st = '${loan['status'] ?? ''}';
      if (st != 'lent' && st != 'borrowed' && st != 'pending') continue;
      final lp = normalizeFolderPath('${loan['path'] ?? ''}');
      if (lp.isEmpty) continue;
      if (norm == lp || norm.startsWith('$lp/')) return loan;
    }
    return null;
  }

  Future<void> _openBorrowProjects() async {
    final client = _client;
    if (client == null) return;
    await Navigator.of(context).push<String>(
      MaterialPageRoute(
        builder: (_) =>
            ProjectsScreen(client: client, peers: _hosts, borrowMode: true),
      ),
    );
    if (mounted) unawaited(_refresh(force: true));
  }

  Future<void> _openProjectSecrets(String? hostId, String cwd) async {
    final client = _client;
    if (client == null || cwd.isEmpty) return;
    await showProjectSecretsSheet(
      context,
      client: client,
      hostId: hostId,
      hostName: _hostName(hostId),
      folderPath: cwd,
      onChanged: () => unawaited(_refresh(force: true)),
    );
  }

  Future<void> _openProjectInspect(
    String? hostId,
    String cwd, {
    int initialTab = 0,
  }) async {
    final client = _client;
    if (client == null || cwd.isEmpty) return;
    await showProjectInspectSheet(
      context,
      client: client,
      hostId: hostId,
      hostName: _hostName(hostId),
      folderPath: cwd,
      peers: _hosts,
      localHostId: widget.selfId,
      initialTab: initialTab,
      onChanged: () => unawaited(_refresh(force: true)),
    );
  }

  Future<void> _returnFolderLoan(
    String? hostId,
    Map<String, dynamic> loan,
  ) async {
    final client = _client;
    final id = '${loan['id'] ?? ''}';
    if (client == null || id.isEmpty) return;
    try {
      await client.returnProject(id, host: hostId);
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          const SnackBar(
            duration: Duration(seconds: 4),
            content: Text('Changes returned and folder unlocked.'),
          ),
        );
      }
      unawaited(_refresh(force: true));
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          SnackBar(
            duration: const Duration(seconds: 4),
            content: Text(agentsErrorText(e)),
          ),
        );
      }
    }
  }

  List<_Chat> _folderChatMembers(String path, List<_Chat> chats) => [
    for (final chat in chats) ...[
      chat,
      for (final earlier in chat.earlier)
        if (path == kQuickChatFolderKey
            ? isQuickChatInfo(earlier.info)
            : normalizeFolderPath('${earlier.info['cwd'] ?? ''}') == path)
          earlier,
    ],
  ];

  /// Folder Tile for one project folder (used identically on laptop sidebar and Android phone).
  Widget _folderTile(
    AgentsPalette p,
    String key,
    List<_Chat> chats, {
    required bool wide,
  }) {
    final (hostId, rawPath) = _parseFolderKey(key);
    final isQuick = rawPath == kQuickChatFolderKey;
    final cwd = isQuick ? '' : rawPath;
    final name = isQuick
        ? 'Quick Chat'
        : (cwd.isEmpty ? 'No folder' : _tail(cwd));
    final hostLabel = hostId == null ? null : _hostName(hostId);
    final pinned = !isQuick && _isFolderPinned(hostId, cwd);
    final catalog = isQuick ? null : _catalogItemFor(hostId, cwd);
    final loan = isQuick ? null : _loanForFolder(hostId, cwd);
    final loanStatus = loan != null
        ? '${loan['status'] ?? ''}'
        : (catalog != null && '${catalog['status'] ?? ''}' == 'lent'
              ? 'lent'
              : null);
    final loanPeer = loan != null
        ? '${loan['peer_name'] ?? loan['peer'] ?? ''}'
        : (catalog != null && '${catalog['lent_to'] ?? ''}'.isNotEmpty
              ? '${catalog['lent_to']}'
              : null);
    final isWs = catalog?['is_workspace'] == true;
    var rawWs = '${catalog?['workspace'] ?? ''}'.trim();
    // A workspace card is titled with its own name; its badge names only
    // the workspace it belongs to (Firm on the Firm/Abc card).
    if (isWs) {
      final cut = rawWs.lastIndexOf('/');
      rawWs = cut > 0 ? rawWs.substring(0, cut) : '';
    }
    final showWs =
        rawWs.isNotEmpty &&
        (_workspace == null ||
            workspaceKey(rawWs) != workspaceKey(_workspace!));
    final now = DateTime.now();
    final members = _folderChatMembers(rawPath, chats);
    final summary = FolderChatSummary.fromChats([
      for (final c in members) c.info,
    ], now);
    void openFolderList() => setState(() {
      _openFolderKey = key;
      if (isQuick) {
        _lastActiveFolderKey = key;
      } else if (cwd.isNotEmpty) {
        _noteActiveFolder(hostId, cwd);
      }
    });
    return FolderChatTile(
      tileKey: ValueKey('project-$key'),
      openListKey: ValueKey('project-list-$key'),
      inspectKey: ValueKey('project-inspect-$key'),
      secretsKey: ValueKey('project-secrets-$key'),
      folderName: isWs ? workspaceName(name) : name,
      fullPath: cwd,
      hostName: hostLabel,
      workspaceLabel: showWs ? rawWs : null,
      isWorkspace: isWs,
      summary: summary,
      now: now,
      isCurrentFolder: key == _currentFolderKey,
      isQuickChat: isQuick,
      isPinned: pinned,
      loanStatus: loanStatus,
      loanPeerName: loanPeer,
      onTap: () {
        final last = summary.lastChat;
        if (last != null && _client != null) {
          final lastId = '${last['id'] ?? ''}';
          final targetHost = isQuick
              ? (members
                        .where((c) => c.id == lastId)
                        .map((c) => c.host.id)
                        .firstOrNull ??
                    hostId)
              : hostId;
          _open(targetHost, last, wide: wide);
          return;
        }
        openFolderList();
      },
      onOpenList: openFolderList,
      onInspect: (_client == null || isQuick || cwd.isEmpty)
          ? null
          : () => unawaited(_openProjectInspect(hostId, cwd)),
      onSecrets: (_client == null || isQuick || cwd.isEmpty)
          ? null
          : () => unawaited(_openProjectSecrets(hostId, cwd)),
      onBorrow: (_client == null || isQuick || cwd.isEmpty || hostId == null)
          ? null
          : () => unawaited(_openProjectInspect(hostId, cwd, initialTab: 2)),
      onReturnProject:
          (_client == null || loan == null || loanStatus != 'borrowed')
          ? null
          : () => unawaited(_returnFolderLoan(hostId, loan)),
      onNewChat: _client == null
          ? null
          : () => unawaited(
              _newChat(
                wide: wide,
                host: hostId,
                localProject: cwd,
                quick: isQuick,
              ),
            ),
      onTogglePin: (_client == null || isQuick || cwd.isEmpty)
          ? null
          : () => unawaited(_togglePinFolder(hostId, cwd)),
    );
  }

  /// Drill-in view showing one folder's header bar and all of its chats.
  List<Widget> _openFolderWidgets(
    AgentsPalette p,
    String key,
    List<_Chat> chats, {
    required bool wide,
  }) {
    final (hostId, rawPath) = _parseFolderKey(key);
    final isQuick = rawPath == kQuickChatFolderKey;
    final cwd = isQuick ? '' : rawPath;
    final name = isQuick
        ? 'Quick Chat'
        : (cwd.isEmpty ? 'No folder' : _tail(cwd));
    final hostLabel = hostId == null ? null : _hostName(hostId);
    final pinned = !isQuick && _isFolderPinned(hostId, cwd);
    final now = DateTime.now();
    final groupChats = _folderChatMembers(rawPath, chats);
    final summary = FolderChatSummary.fromChats([
      for (final chat in groupChats) chat.info,
    ], now);
    return [
      FolderChatsHeader(
        folderName: name,
        fullPath: cwd,
        hostName: hostLabel,
        summary: summary,
        now: now,
        isQuickChat: isQuick,
        isPinned: pinned,
        onBack: () => setState(() => _openFolderKey = null),
        refreshButton: _refreshChatsButton(key),
        onSecrets: (_client == null || isQuick || cwd.isEmpty)
            ? null
            : () => unawaited(_openProjectSecrets(hostId, cwd)),
        onNewChat: _client == null
            ? null
            : () => unawaited(
                _newChat(
                  wide: wide,
                  host: hostId,
                  localProject: cwd,
                  quick: isQuick,
                ),
              ),
        onTogglePin: (_client == null || isQuick || cwd.isEmpty)
            ? null
            : () => unawaited(_togglePinFolder(hostId, cwd)),
        onDeleteFolder: (_client == null || groupChats.isEmpty)
            ? null
            : () => unawaited(_removeGroupChats(key, name, groupChats)),
      ),
      if (chats.isEmpty && !isQuick)
        const Padding(
          padding: EdgeInsets.symmetric(horizontal: 16, vertical: 12),
          child: Text('No chats in this folder.'),
        ),
      if (chats.isEmpty && isQuick)
        Padding(
          padding: const EdgeInsets.all(20),
          child: Text(
            'Use + to start a chat in its own temporary folder.',
            textAlign: TextAlign.center,
            style: TextStyle(color: p.muted),
          ),
        ),
      for (final c in _steadyChats(
        'chats $key',
        orderFolderChats(chats, (chat) => chat.info),
      ))
        ..._rows(p, c, wide: wide, inFolder: true),
    ];
  }

  Widget _projectsHeader(AgentsPalette p, {required bool wide}) => Padding(
    padding: const EdgeInsets.fromLTRB(kAgentsPagePadding, 10, 8, 0),
    child: IconButtonTheme(
      data: IconButtonThemeData(
        style: IconButton.styleFrom(visualDensity: VisualDensity.compact),
      ),
      child: Row(
        children: [
          Expanded(
            child: Text(
              'Projects',
              maxLines: 1,
              softWrap: false,
              overflow: TextOverflow.fade,
              style: TextStyle(
                fontSize: 22,
                fontWeight: FontWeight.w700,
                color: p.foreground,
              ),
            ),
          ),
          _modeChip(p),
          _refreshChatsButton(),
          IconButton(
            key: const ValueKey('agent-devices'),
            tooltip: 'Chats from devices',
            icon: const Icon(Icons.devices_outlined),
            onPressed: _deviceAlerts,
          ),
          PopupMenuButton<String>(
            key: const ValueKey('project-button'),
            tooltip: 'Agent and project actions',
            icon: const Icon(Icons.more_vert),
            onSelected: (v) {
              if (v == 'providers') {
                unawaited(
                  openAddons(context, widget.core, parent: 'agents.host'),
                );
                return;
              }
              if (v == ModuleAction.accounts.name) {
                unawaited(_openAccounts());
              } else if (v == 'new') {
                unawaited(_newProject(wide: wide));
              } else if (v == 'borrow') {
                unawaited(_openBorrowProjects());
              } else if (v == 'history') {
                unawaited(_history(wide: wide));
              }
            },
            itemBuilder: (_) => [
              ..._agentActions,
              const PopupMenuItem(
                key: ValueKey('project-menu-new'),
                value: 'new',
                child: ListTile(
                  dense: true,
                  leading: Icon(Icons.create_new_folder_outlined),
                  title: Text('Create project folder'),
                ),
              ),
              const PopupMenuItem(
                key: ValueKey('project-menu-borrow'),
                value: 'borrow',
                child: ListTile(
                  dense: true,
                  leading: Icon(Icons.folder_copy_outlined),
                  title: Text('Borrow from a device'),
                ),
              ),
              const PopupMenuItem(
                key: ValueKey('agent-history'),
                value: 'history',
                child: ListTile(
                  dense: true,
                  leading: Icon(Icons.history),
                  title: Text('Resume a session'),
                ),
              ),
            ],
          ),
        ],
      ),
    ),
  );

  Widget _list(AgentsPalette p, {required bool wide}) {
    // Rows keep their start order (never last-activity order) so chats and folders do
    // not jump up and down while agents work; folders with work move up, but never under
    // the pointer (SteadyOrder).
    final chats = _chatsByStart.reversed.toList();
    final terminals = _terminalSessions.where(_chatMatches).toList();
    final (:groups, :order) = _groupedChats(chats);
    final openFolder = _openFolderKey;
    final localError = _errors[null];
    return PopScope(
      canPop: openFolder == null,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop && _openFolderKey != null) {
          setState(() => _openFolderKey = null);
        }
      },
      child: Material(
        color: p.screen,
        child: Stack(
          children: [
            Column(
              children: [
                if (openFolder == null) _projectsHeader(p, wide: wide),
                _attentionButton(p, chats, wide: wide),
                Expanded(
                  child: _steady.region(
                    child: RefreshIndicator(
                      onRefresh: () => _refreshChatList(openFolder),
                      child: ListView(
                        key: const ValueKey('agent-chats'),
                        padding: const EdgeInsets.only(bottom: 96),
                        physics: const AlwaysScrollableScrollPhysics(),
                        children: [
                          if (openFolder != null)
                            ..._openFolderWidgets(
                              p,
                              openFolder,
                              groups[openFolder] ?? const [],
                              wide: wide,
                            )
                          else ...[
                            _workspaceStrip(p, horizontal: 16),
                            if (_query.isNotEmpty ||
                                order.length > 1 ||
                                chats.isNotEmpty)
                              _searchBox(horizontal: 16),
                            if (_clientError != null || localError != null)
                              Padding(
                                padding: const EdgeInsets.fromLTRB(
                                  16,
                                  8,
                                  16,
                                  0,
                                ),
                                child: AgentsCard(
                                  color: p.warningBg,
                                  padding: const EdgeInsets.all(12),
                                  child: Text(
                                    _clientError ?? localError!,
                                    style: TextStyle(color: p.warning),
                                  ),
                                ),
                              ),
                            _quotaStrip(p),
                            _notifyOffers(p),
                            if (terminals.isNotEmpty) ...[
                              AgentsSectionHeader(
                                label: 'In terminals · ${terminals.length}',
                              ),
                              for (final c in terminals) _terminalRow(p, c),
                            ],
                            for (final k in order)
                              if (_folderMatches(k, groups[k]!))
                                _folderTile(p, k, groups[k]!, wide: wide),
                            if (_query.trim().isNotEmpty &&
                                !order.any(
                                  (k) => _folderMatches(k, groups[k]!),
                                ))
                              _noMatch(p),
                            if (chats.isEmpty &&
                                terminals.isEmpty &&
                                order.length <= 1 &&
                                _client != null)
                              Padding(
                                padding: const EdgeInsets.fromLTRB(
                                  32,
                                  48,
                                  32,
                                  0,
                                ),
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
                                    if (Addons.of(widget.core)
                                        .hasChild('agents.host'))
                                      TextButton.icon(
                                        onPressed: () =>
                                            unawaited(_history(wide: wide)),
                                        icon: const Icon(Icons.history),
                                        label: const Text(
                                          'Resume a session started in a terminal',
                                        ),
                                      )
                                    else
                                      ChooseAgentsButton(
                                        key: const ValueKey(
                                          'agents-choose-cli',
                                        ),
                                        core: widget.core,
                                      ),
                                  ],
                                ),
                              ),
                          ],
                        ],
                      ),
                    ),
                  ),
                ),
              ],
            ),
            if (openFolder == null)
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
      ),
    );
  }

  Widget _noMatch(AgentsPalette p) => Padding(
    padding: const EdgeInsets.fromLTRB(20, 24, 20, 0),
    child: Text(
      widget.recent
          ? 'No chat matches "${_query.trim()}".'
          : 'No project or chat matches "${_query.trim()}".',
      textAlign: TextAlign.center,
      style: TextStyle(color: p.muted),
    ),
  );

  Widget _quotaStrip(AgentsPalette p) {
    final quotas = _quotaHost == _quotaTarget
        ? _quotas
        : const <Map<String, dynamic>>[];
    if (quotas.isEmpty && !_quotaLoading) return const SizedBox.shrink();
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
      child: AgentsCard(
        padding: EdgeInsets.zero,
        child: AccountLimitsPanel(
          quotas: quotas,
          open: _quotaOpen,
          onToggle: () => setState(() => _quotaOpen = !_quotaOpen),
          // The device chip above says whose limits these are.
          title: 'Usage limits',
          checkedAt: _quotaAt,
          loading: _quotaLoading,
          onRefresh: () => unawaited(_loadQuota(refresh: true)),
          onSignIn: (q) => unawaited(_signIn(q)),
          topBorder: false,
          itemKeyPrefix: 'quota',
          showGroupStrip: false,
          maxHeight: 340,
        ),
      ),
    );
  }

  /// An agent CLI running in a terminal: read-only here, since its own terminal drives it.
  Widget _terminalRow(AgentsPalette p, _Chat c) {
    final info = c.info;
    // The folder leads, so a narrow screen clips the details after it, not the folder.
    final account = '${info['account_label'] ?? ''}';
    final subtitle = [
      _tail('${info['cwd'] ?? ''}'),
      '${info['provider_name'] ?? info['provider']}',
      if (account.isNotEmpty && account != 'default') account,
      if (info['permissions'] == 'yolo') 'YOLO',
    ].where((s) => s.isNotEmpty).join(' · ');
    return InkWell(
      key: ValueKey('terminal-row-${c.id}'),
      onTap: () => unawaited(_terminalDetails(p, c)),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(kAgentsPagePadding, 10, 16, 10),
        child: Row(
          children: [
            ProviderMark(providerId: '${info['provider']}', size: 26),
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
                    style: TextStyle(fontSize: 14, color: p.foreground),
                  ),
                  const SizedBox(height: 2),
                  Text(
                    subtitle,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: p.muted),
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }

  Future<void> _terminalDetails(AgentsPalette p, _Chat c) async {
    final info = c.info;
    final rows = <(String, String)>[
      ('Agent', '${info['provider_name'] ?? info['provider']}'),
      ('Sign-in', '${info['account_label'] ?? ''}'),
      ('Device', c.host.name),
      ('Folder', '${info['cwd'] ?? ''}'),
      ('Approvals', info['permissions'] == 'yolo' ? 'YOLO (none)' : 'Asks'),
      if ('${info['model'] ?? ''}'.isNotEmpty) ('Model', '${info['model']}'),
      if ('${info['remote'] ?? ''}'.isNotEmpty)
        ('SSH from', '${info['remote']}'),
      ('Process', '${info['pid'] ?? ''}'),
    ];
    await showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (ctx) => SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(20, 0, 20, 16),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                '${info['title'] ?? ''}'.isEmpty
                    ? 'New chat'
                    : '${info['title']}',
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 16,
                  fontWeight: FontWeight.w600,
                  color: p.foreground,
                ),
              ),
              const SizedBox(height: 4),
              Text(
                'Running in a terminal with Covey\'s rules, sign-in, mode and '
                'credentials. Continue it there, or from `covey agents` once it ends.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
              const SizedBox(height: 12),
              for (final (k, v) in rows)
                if (v.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.symmetric(vertical: 3),
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        SizedBox(
                          width: 88,
                          child: Text(
                            k,
                            style: TextStyle(fontSize: 13, color: p.muted),
                          ),
                        ),
                        Expanded(
                          child: Text(
                            v,
                            style: TextStyle(fontSize: 13, color: p.foreground),
                          ),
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

  Widget _row(
    AgentsPalette p,
    _Chat c, {
    required bool wide,
    bool earlier = false,
    bool inFolder = false,
  }) {
    final info = c.info;
    final status = c.status;
    final selected =
        wide &&
        _composing == null &&
        _thread?.id == c.id &&
        _thread?.host == c.host.id;
    final running = status == 'working' || status == 'starting';
    final hiddenAttention =
        !_openChains.contains(c.key) && c.earlier.any((e) => e.needsAttention);
    final needsAttention = c.needsAttention || hiddenAttention;
    final now = DateTime.now();
    final background = (info['background'] as num?)?.toInt() ?? 0;
    final lastRunMs = chatLastRunMs(info, now);
    final totalWorkedMs = chatTotalWorkedMs(info, now);
    final subtitle = [
      if (isQuickChatInfo(info) && c.host.id != null) c.host.name,
      [
        '${info['provider_name'] ?? info['provider']}',
        if ('${info['account_label'] ?? info['account'] ?? ''}'.isNotEmpty)
          '${info['account_label'] ?? info['account']}',
      ].join(' · '),
      if (info['loop'] == true)
        ((info['quota_wait'] as num?)?.toInt() ?? 0) > 0
            ? '∞ waiting for quota'
            : '∞ loop',
      if ('${info['group'] ?? ''}'.isNotEmpty) 'parallel',
      if (background > 0) '$background in background',
      if (chatProcessCount(info) > 0) processCountLabel(chatProcessCount(info)),
      if (info['lost_work'] != null) 'background work stopped',
      if (lastRunMs > 0) 'Run ${formatWorkedDuration(lastRunMs)}',
      if (totalWorkedMs > 0 && totalWorkedMs != lastRunMs)
        'Total ${formatWorkedDuration(totalWorkedMs)}',
    ].where((s) => s.isNotEmpty).join(' · ');
    final activity = '${info['activity'] ?? ''}';
    final error = '${info['error'] ?? ''}';
    // The agent keeps hitting the same failure (the chat's banner says which).
    final stuck =
        info['stuck'] is Map && status != 'error' && status != 'waiting';
    final row = Material(
      color: selected ? p.primary.withValues(alpha: 0.10) : Colors.transparent,
      child: InkWell(
        key: ValueKey('chat-row-${c.id}'),
        onTap: () {
          if (hiddenAttention && !c.needsAttention) {
            setState(() => _openChains.add(c.key));
          } else {
            _open(c.host.id, info, wide: wide);
          }
        },
        onLongPress: () => unawaited(_rowMenu(c)),
        onSecondaryTap: () => unawaited(_rowMenu(c)),
        child: Padding(
          padding: EdgeInsets.fromLTRB(
            kAgentsPagePadding + (earlier ? 26 : 0),
            earlier ? 6 : 10,
            16,
            earlier ? 6 : 10,
          ),
          child: Row(
            children: [
              ProviderMark(
                providerId: '${info['provider']}',
                size: earlier ? 20 : 26,
                running: running,
              ),
              SizedBox(width: earlier ? 10 : 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      '${info['title'] ?? ''}'.isEmpty
                          ? 'New chat'
                          : '${info['title']}',
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: earlier ? 13 : 14,
                        color: earlier ? p.muted : p.foreground,
                        fontWeight: info['unread'] == true
                            ? FontWeight.w700
                            : FontWeight.w500,
                      ),
                    ),
                    const SizedBox(height: 2),
                    Text(
                      status == 'waiting' &&
                              activity.isNotEmpty &&
                              activity != 'Waiting for you'
                          ? activity
                          : stuck
                          ? 'Repeats an error · ${status == 'working' && activity.isNotEmpty ? activity : subtitle}'
                          : status == 'working' && activity.isNotEmpty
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
                            : needsAttention || stuck
                            ? p.warning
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
                  if (!inFolder && _hosts.length > 1)
                    Padding(
                      padding: const EdgeInsets.only(top: 2),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Icon(
                            c.host.id == null
                                ? Icons.computer
                                : Icons.devices_other,
                            size: 11,
                            color: p.tertiary,
                          ),
                          const SizedBox(width: 3),
                          ConstrainedBox(
                            constraints: const BoxConstraints(maxWidth: 90),
                            child: Text(
                              c.host.name,
                              key: ValueKey('chat-device-${c.id}'),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 10.5,
                                color: p.tertiary,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  const SizedBox(height: 4),
                  switch (status) {
                    'working' || 'starting' => AgentsPill(
                      label: 'Working',
                      color: p.working,
                    ),
                    'error' => AgentsPill(label: 'Error', color: p.danger),
                    _ when '${info['in_terminal'] ?? ''}'.isNotEmpty =>
                      AgentsPill(
                        label: 'In terminal',
                        color: p.working,
                        icon: Icons.terminal,
                      ),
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
                  if (c.earlier.isNotEmpty) _chainToggle(p, c),
                ],
              ),
              IconButton(
                key: ValueKey('chat-actions-${c.id}'),
                tooltip: 'Chat actions',
                constraints: const BoxConstraints.tightFor(
                  width: 40,
                  height: 40,
                ),
                padding: EdgeInsets.zero,
                icon: const Icon(Icons.more_vert, size: 18),
                onPressed: () => unawaited(_rowMenu(c)),
              ),
            ],
          ),
        ),
      ),
    );
    return ChatAttentionOutline(
      active: needsAttention,
      color: p.warning,
      child: row,
    );
  }
}

String _tail(String path) => pathLeaf(path);
