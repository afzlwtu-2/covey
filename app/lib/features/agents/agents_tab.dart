// The Agents tab: pick a host, see each agent's status and usage, browse threads grouped like
// the T3 Code home list (apps/mobile/src/features/home/HomeScreen.tsx), and start or open a
// thread. Everything goes through [AgentsDirectory] / [AgentsBackend], so the tab is independent
// of the agent server's wire protocol.

import 'dart:async';

import 'package:flutter/foundation.dart' show kDebugMode;
import 'package:material_ui/material_ui.dart';

import 'agents_backend.dart';
import 'ui/manage_agents_sheet.dart';
import 'ui/agents_style.dart';
import 'ui/demo_agents.dart';
import 'ui/home_widgets.dart';
import 'ui/new_thread_sheet.dart';
import 'ui/thread_screen.dart';

class AgentsTab extends StatefulWidget {
  const AgentsTab({
    super.key,
    required this.directory,
    this.localDeviceName,
    this.openAgentServices,
    this.clock,
    this.active = true,
  });

  /// False while another tab or the terminal covers this one. The tab stays
  /// mounted with its hosts and threads; live streams pause until it returns.
  final bool active;

  final AgentsDirectory directory;
  final String? localDeviceName;
  final VoidCallback? openAgentServices;

  /// Time source for relative times and countdowns (tests pass a fixed clock).
  final DateTime Function()? clock;

  @override
  State<AgentsTab> createState() => _AgentsTabState();
}

class _AgentsTabState extends State<AgentsTab> with WidgetsBindingObserver {
  late AgentsDirectory _dir = widget.directory;
  bool _demo = false;

  List<AgentHost>? _hosts;
  Object? _hostsError;
  bool _loadingHosts = true;

  AgentHost? _host;

  /// The user chose a host or asked for a refresh, so the wait shows progress.
  /// Opening the tab connects quietly.
  bool _asked = false;
  bool _inFront = true;
  final _backends = <String, AgentsBackend>{};
  final _pending = <String, Future<AgentsBackend>>{};

  /// Bumped whenever cached backends are dropped, so a connect still in flight does not put a
  /// stale backend back.
  int _backendsGen = 0;

  /// The directory epoch the cached backends were opened under.
  int? _seenEpoch;
  bool _connecting = false;
  Object? _connectError;

  List<AgentProvider> _providers = const [];
  StreamSubscription<List<AgentThreadSummary>>? _threadsSub;
  List<AgentThreadSummary>? _threads;
  Object? _threadsError;

  bool _archivedExpanded = false;

  /// The host agents' own sessions outside Covey (null: not loaded or not supported).
  List<AgentExternalSession>? _external;
  bool _earlierExpanded = false;
  int _gen = 0;
  Timer? _clockTimer;

  DateTime get _now => (widget.clock ?? DateTime.now)();

  List<AgentHost> get _hostChoices =>
      _withLocalHost(_hostsError == null ? _hosts ?? const [] : const []);

  // The current device's identity is available before its gateway responds.
  List<AgentHost> _withLocalHost(List<AgentHost> hosts) {
    if (hosts.any((host) => host.deviceId == 'local')) return hosts;
    final name = widget.localDeviceName?.trim();
    return [
      AgentHost(
        deviceId: 'local',
        name: name == null || name.isEmpty
            ? 'This device'
            : '$name (this device)',
        detail: _loadingHosts
            ? 'Checking local agent…'
            : 'Local agent unavailable',
      ),
      ...hosts,
    ];
  }

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    _clockTimer = Timer.periodic(const Duration(seconds: 30), (_) {
      if (mounted) setState(() {});
    });
    unawaited(_loadHosts());
  }

  @override
  void didUpdateWidget(AgentsTab oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!identical(oldWidget.directory, widget.directory) && !_demo) {
      _switchDirectory(widget.directory);
    }
    if (oldWidget.active != widget.active) _setStreams();
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    _clockTimer?.cancel();
    unawaited(_threadsSub?.cancel());
    _closeBackends();
    super.dispose();
  }

  /// With the app out of sight nothing needs the agents' live logs; streams stop and pick up
  /// from where they were when the app returns. Alerts still arrive on their own channel.
  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    // `inactive` is still on screen (split screen, a dialog over the app).
    _inFront =
        state == AppLifecycleState.resumed ||
        state == AppLifecycleState.inactive;
    _setStreams();
  }

  void _setStreams() {
    for (final backend in _backends.values) {
      backend.setActive(_inFront && widget.active);
    }
  }

  void _closeBackends() {
    _backendsGen++;
    for (final b in _backends.values) {
      unawaited(b.close().catchError((_) {}));
    }
    _backends.clear();
    _pending.clear();
  }

  /// After a host listing: the agent restarted with a new gateway, so drop every backend opened
  /// through the old one (their requests would be refused).
  void _checkEpoch() {
    final dir = _dir;
    if (dir is! AgentsDirectoryEpoch) return;
    final epoch = (dir as AgentsDirectoryEpoch).epoch;
    if (_seenEpoch != null && _seenEpoch != epoch) _closeBackends();
    _seenEpoch = epoch;
  }

  void _switchDirectory(AgentsDirectory dir) {
    unawaited(_threadsSub?.cancel());
    _threadsSub = null;
    _closeBackends();
    _seenEpoch = null;
    setState(() {
      _dir = dir;
      _hosts = null;
      _host = null;
      _threads = null;
      _providers = const [];
      _connectError = null;
    });
    unawaited(_loadHosts());
  }

  Future<void> _loadHosts({bool refresh = false}) async {
    setState(() {
      _loadingHosts = true;
      _hostsError = null;
    });
    try {
      final hosts = await _dir.hosts();
      if (!mounted) return;
      _checkEpoch();
      setState(() {
        _hosts = hosts;
        _loadingHosts = false;
      });
      final choices = _withLocalHost(hosts);
      final keep = choices.where((h) => h.key == _host?.key).firstOrNull;
      final pick =
          keep ??
          choices.where((h) => h.available).firstOrNull ??
          hosts.firstOrNull ??
          choices.first;
      final changed =
          pick.key != _host?.key || pick.available != _host?.available;
      if (refresh || changed || _backends[pick.key] == null) {
        await _selectHost(pick, refresh: refresh);
      } else {
        setState(() => _host = pick);
      }
    } catch (e) {
      if (!mounted) return;
      _gen++;
      unawaited(_threadsSub?.cancel());
      _threadsSub = null;
      _closeBackends();
      setState(() {
        _asked = false;
        _hostsError = e;
        _hosts = null;
        _loadingHosts = false;
        _connecting = false;
      });
    }
  }

  Future<AgentsBackend> _backendFor(AgentHost host) {
    final cached = _backends[host.key];
    if (cached != null) return Future.value(cached);
    final inFlight = _pending[host.key];
    if (inFlight != null) return inFlight;
    final gen = _backendsGen;
    final future = () async {
      AgentsBackend? b;
      try {
        // Inside the try: a directory that cannot open the host must not leave a failed
        // attempt cached for good.
        b = _dir.open(host);
        await b.connect();
        if (gen != _backendsGen || !mounted) {
          throw StateError('the agent host changed; try again');
        }
        _backends[host.key] = b;
        if (!widget.active) b.setActive(false);
        return b;
      } catch (e) {
        if (b != null) unawaited(b.close().catchError((_) {}));
        rethrow;
      }
    }();
    _pending[host.key] = future;
    unawaited(
      future.then<void>((_) {}, onError: (_) {}).whenComplete(() {
        if (identical(_pending[host.key], future)) _pending.remove(host.key);
      }),
    );
    return future;
  }

  Future<void> _selectHost(AgentHost host, {bool refresh = false}) async {
    final gen = ++_gen;
    unawaited(_threadsSub?.cancel());
    _threadsSub = null;
    setState(() {
      _host = host;
      _providers = const [];
      _threads = null;
      _threadsError = null;
      _connectError = null;
      _connecting = host.available;
      _external = null;
    });
    if (!host.available) {
      _asked = false;
      return;
    }
    try {
      final backend = await _backendFor(host);
      final providers = await backend.providers(refresh: refresh);
      if (!mounted || gen != _gen) return;
      setState(() {
        _providers = providers;
        _connecting = false;
        _asked = false;
      });
      _listenThreads(backend, gen);
      unawaited(_loadExternal(backend, providers, gen));
    } catch (e) {
      if (!mounted || gen != _gen) return;
      setState(() {
        _connecting = false;
        _asked = false;
        _connectError = e;
      });
    }
  }

  /// Asks each ready agent for the sessions it keeps outside Covey (terminal runs). Asked once
  /// per visit and on refresh; nothing streams.
  Future<void> _loadExternal(
    AgentsBackend backend,
    List<AgentProvider> providers,
    int gen,
  ) async {
    if (backend is! AgentExternalSessions) return;
    final api = backend as AgentExternalSessions;
    final lists = await Future.wait([
      for (final pr in providers)
        if (pr.enabled && pr.ready)
          api
              .externalSessions(pr.id)
              .then<List<AgentExternalSession>?>((l) => l)
              .catchError((Object _) => null),
    ]);
    if (!mounted || gen != _gen) return;
    final all = [for (final l in lists) ...?l]
      ..sort(
        (a, b) =>
            (b.updatedAt ?? DateTime(0)).compareTo(a.updatedAt ?? DateTime(0)),
      );
    setState(() => _external = all);
  }

  Future<void> _continueExternal(
    AgentHost host,
    AgentExternalSession session,
  ) async {
    final AgentsBackend backend;
    try {
      backend = await _backendFor(host);
    } catch (e) {
      _toast('Could not continue: ${agentsErrorText(e)}');
      return;
    }
    if (backend is! AgentExternalSessions || !mounted) return;
    if (session.active) {
      final go = await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: const Text('Still open on that device'),
          content: Text(
            'This session changed in the last few minutes, so it is probably still '
            'open in a terminal on ${host.name}. Covey cannot join that window; it '
            'continues the conversation in a thread of its own. Messages sent in both '
            'places go to the same conversation, so close the other one first if you can.',
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              key: const ValueKey('agents-external-continue'),
              onPressed: () => Navigator.pop(context, true),
              child: const Text('Continue here'),
            ),
          ],
        ),
      );
      if (go != true || !mounted) return;
    }
    final String id;
    try {
      id = await (backend as AgentExternalSessions).continueExternal(session);
    } catch (e) {
      _toast('Could not continue: ${agentsErrorText(e)}');
      return;
    }
    if (!mounted) return;
    setState(
      () => _external = [
        for (final e in _external ?? const <AgentExternalSession>[])
          if (e.sessionId != session.sessionId ||
              e.providerId != session.providerId)
            e,
      ],
    );
    await _openThread(host, id);
  }

  void _showStatus() {
    final host = _host;
    if (host == null) return;
    final shown = _setupApi != null
        ? _providers.where((pr) => pr.enabled).toList()
        : _providers;
    unawaited(
      showModalBottomSheet<void>(
        context: context,
        isScrollControlled: true,
        showDragHandle: true,
        useSafeArea: true,
        builder: (context) => Padding(
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 24),
          child: ConstrainedBox(
            constraints: BoxConstraints(
              maxHeight: MediaQuery.sizeOf(context).height * 0.8,
            ),
            child: ListView(
              key: const ValueKey('agents-status-sheet'),
              shrinkWrap: true,
              children: [
                Text(
                  'Agents on ${host.name}',
                  style: const TextStyle(
                    fontSize: 20,
                    fontWeight: FontWeight.w600,
                  ),
                ),
                const SizedBox(height: 12),
                ProviderStatusPanel(providers: shown, now: _now),
              ],
            ),
          ),
        ),
      ),
    );
  }

  void _listenThreads(AgentsBackend backend, int gen) {
    unawaited(_threadsSub?.cancel());
    _threadsSub = backend.threads().listen(
      (list) {
        if (mounted && gen == _gen) {
          setState(() {
            _threads = list;
            _threadsError = null;
          });
        }
      },
      onError: (Object e) {
        if (mounted && gen == _gen) setState(() => _threadsError = e);
      },
    );
  }

  Future<void> _refresh() {
    _asked = true;
    return _loadHosts(refresh: true);
  }

  Future<void> _pickHost() async {
    final h = await showHostPicker(
      context,
      hosts: _hostChoices,
      selectedId: _host?.key,
    );
    if (h == null || !mounted) return;
    final current = _hostChoices.where((host) => host.key == h.key).firstOrNull;
    if (current != null) {
      _asked = true;
      await _selectHost(current);
    }
  }

  Future<void> _openThread(
    AgentHost host,
    String threadId, {
    AgentThreadSummary? summary,
  }) async {
    final AgentsBackend backend;
    try {
      backend = await _backendFor(host);
    } catch (e) {
      _toast('Could not open thread: ${agentsErrorText(e)}');
      return;
    }
    if (!mounted) return;
    // The list is hidden behind the thread: stop its stream until the thread closes.
    final gen = _gen;
    final listening = _threadsSub != null && host.key == _host?.key;
    if (listening) {
      unawaited(_threadsSub?.cancel());
      _threadsSub = null;
    }
    await Navigator.of(context).push<void>(
      MaterialPageRoute(
        builder: (_) => AgentThreadScreen(
          backend: backend,
          threadId: threadId,
          hostName: host.name,
          providers: host.key == _host?.key ? _providers : const [],
          initialSummary: summary,
        ),
      ),
    );
    if (listening && mounted && gen == _gen && _threadsSub == null) {
      final current = _host;
      if (identical(_backends[host.key], backend)) {
        _listenThreads(backend, gen);
      } else if (current != null) {
        await _selectHost(
          current,
        ); // the agent restarted while the thread was open
      }
    }
  }

  Future<void> _newThread() async {
    final host = _host;
    final hosts = _hosts;
    if (host == null || hosts == null) return;
    final result = await showNewThreadSheet(
      context,
      hosts: hosts,
      initialHost: host,
      backendFor: _backendFor,
      initialProviders: _providers,
    );
    if (result == null || !mounted) return;
    if (result.host.key != _host?.key) {
      unawaited(_selectHost(result.host));
    }
    await _openThread(result.host, result.threadId);
  }

  /// A manageable host where no agent is switched on yet.
  bool get _noneSwitchedOn =>
      _setupApi != null && !_providers.any((pr) => pr.enabled);

  AgentSetupApi? get _setupApi {
    final host = _host;
    if (host == null) return null;
    final b = _backends[host.key];
    return b is AgentSetupApi ? b as AgentSetupApi : null;
  }

  Future<void> _manage() async {
    final host = _host;
    final api = _setupApi;
    if (host == null || api == null) return;
    final Object dir = _dir;
    final prep = dir is AgentsTerminalPreparer && dir.isLocal(host)
        ? dir
        : null;
    final changed = await showManageAgentsSheet(
      context,
      api: api,
      hostName: host.name,
      prepareTerminal: prep?.prepareLocalTerminal,
      sharing: dir is AgentsSharing && prep != null ? dir : null,
    );
    if (changed && mounted && _host?.key == host.key) {
      await _selectHost(host, refresh: true);
    }
  }

  void _toast(String text) =>
      ScaffoldMessenger.maybeOf(context)
          ?.showSnackBar(SnackBar(content: Text(text)));

  bool get _connected =>
      !_loadingHosts &&
      _hostsError == null &&
      _host != null &&
      _host!.available &&
      !_connecting &&
      _connectError == null &&
      _backends[_host!.key] != null;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final displayedHost =
        (_hostsError == null ? _host : null) ?? _hostChoices.first;
    return ColoredBox(
      key: const ValueKey('agents-tab'),
      color: p.screen,
      child: Stack(
        children: [
          Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(
                  kAgentsPagePadding - 4,
                  10,
                  8,
                  2,
                ),
                child: Row(
                  children: [
                    Flexible(
                      child: HostSwitcherButton(
                        host: displayedHost,
                        onTap: _pickHost,
                      ),
                    ),
                    if (_demo) ...[
                      const SizedBox(width: 8),
                      AgentsPill(label: 'Demo', color: p.warning),
                    ],
                    const Spacer(),
                    if (_connected && _providers.isNotEmpty)
                      IconButton(
                        key: const ValueKey('agents-status'),
                        tooltip: 'Agent status and usage',
                        onPressed: _showStatus,
                        icon: const Icon(Icons.speed_outlined),
                      ),
                    if (_connected && _setupApi != null)
                      IconButton(
                        key: const ValueKey('agents-manage'),
                        tooltip: 'Manage agents',
                        onPressed: _manage,
                        icon: const Icon(Icons.tune),
                      ),
                    IconButton(
                      key: const ValueKey('agents-refresh'),
                      tooltip: 'Refresh',
                      onPressed: _loadingHosts || _connecting ? null : _refresh,
                      icon: const Icon(Icons.refresh),
                    ),
                  ],
                ),
              ),
              Expanded(
                child: Center(
                  child: ConstrainedBox(
                    constraints: const BoxConstraints(maxWidth: 860),
                    child: _scrollable(const ValueKey('agents-home-list'), [
                      ..._statusChildren(p),
                      ..._threadChildren(p),
                    ]),
                  ),
                ),
              ),
            ],
          ),
          // Nothing can start until an agent is switched on (Manage agents says so).
          if (_connected && !_noneSwitchedOn)
            Positioned(
              right: 16,
              bottom: 16,
              child: FloatingActionButton.extended(
                key: const ValueKey('agents-new-thread'),
                heroTag: null,
                onPressed: _newThread,
                icon: const Icon(Icons.edit_outlined),
                label: const Text('New thread'),
              ),
            ),
        ],
      ),
    );
  }

  Widget _scrollable(Key key, List<Widget> children) => RefreshIndicator(
    onRefresh: _refresh,
    child: ListView(
      key: key,
      physics: const AlwaysScrollableScrollPhysics(),
      padding: const EdgeInsets.only(bottom: 96),
      children: children,
    ),
  );

  List<Widget> get _waiting => _asked
      ? const [
          SizedBox(height: 120),
          Center(child: CircularProgressIndicator()),
        ]
      : const [];

  List<Widget> _statusChildren(AgentsPalette p) {
    final hostsError = _hostsError;
    final host = _host;
    final localUnavailable =
        host?.deviceId == 'local' && host?.available == false;
    if (hostsError != null || (!_loadingHosts && localUnavailable)) {
      return [
        AgentsMessage(
          key: const ValueKey('agents-hosts-error'),
          icon: Icons.cloud_off_outlined,
          tone: p.danger,
          title: hostsError == null
              ? 'Local agent unavailable'
              : 'Agents are unavailable',
          body: hostsError == null
              ? 'Covey could not reach the local agent. Start the Covey agent on this device and retry.'
              : 'Covey could not reach its agent gateway: ${agentsErrorText(hostsError)}. '
                    'The Agents tab needs the Covey agent running on this device.',
          actions: [
            OutlinedButton(
              key: const ValueKey('agents-retry'),
              onPressed: () {
                _asked = true;
                unawaited(_loadHosts());
              },
              child: const Text('Retry'),
            ),
            if (widget.openAgentServices case final open?)
              TextButton(
                onPressed: open,
                child: const Text('Open agent settings'),
              ),
            if (kDebugMode && !_demo) _demoButton(),
          ],
        ),
      ];
    }
    if (_loadingHosts || host == null) return _waiting;
    if (!host.available) {
      final detail = host.detail ?? '';
      final notShared = detail.contains('not shared');
      return [
        AgentsMessage(
          key: const ValueKey('agents-host-unavailable'),
          icon: Icons.terminal,
          tone: p.warning,
          title: notShared
              ? '${host.name} has not shared its agents'
              : 'Agents are not available on ${host.name}',
          body: notShared
              ? 'On ${host.name}, open Covey, go to Agents, choose Manage and turn on '
                    '"Share with paired devices". That device then switches its agent host '
                    'on and sets itself up. There is nothing to type here or there.'
              : '${detail.isEmpty ? '' : '$detail. '}'
                    'Open Covey on ${host.name} and check Agents there, then check again '
                    'here. Covey reaches it over your paired routes, including the relay.',
          actions: [
            OutlinedButton(
              key: const ValueKey('agents-retry'),
              onPressed: _refresh,
              child: const Text('Check again'),
            ),
          ],
        ),
      ];
    }
    if (_connecting) return _waiting;
    if (_connectError != null) {
      final mismatch = _connectError is AgentProtocolMismatch;
      return [
        AgentsMessage(
          key: const ValueKey('agents-connect-error'),
          icon: mismatch ? Icons.system_update_outlined : Icons.link_off,
          tone: mismatch ? p.warning : p.danger,
          title: mismatch
              ? 'Update Covey to use ${host.name}'
              : 'Could not connect to ${host.name}',
          body: mismatch
              ? '${agentsErrorText(_connectError!)}. Update Covey, or use the agent server’s own '
                    'web app on that host.'
              : agentsErrorText(_connectError!),
          actions: [
            // Lists the hosts again too, which picks up a restarted agent's new gateway.
            OutlinedButton(
              key: const ValueKey('agents-retry'),
              onPressed: _refresh,
              child: const Text('Retry'),
            ),
          ],
        ),
      ];
    }
    // Which agents there are is chosen when a thread starts; this screen only says what
    // needs attention.
    if (_noneSwitchedOn) {
      return [
        Padding(
          padding: const EdgeInsets.fromLTRB(
            kAgentsPagePadding - 4,
            8,
            kAgentsPagePadding - 4,
            0,
          ),
          child: AgentsCard(
            key: const ValueKey('agents-none-on'),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  'No agents are on yet. Turn them on and pick which '
                  'ones to install.',
                  style: TextStyle(fontSize: 14, color: p.muted, height: 1.4),
                ),
                const SizedBox(height: 10),
                FilledButton.icon(
                  key: const ValueKey('agents-manage-empty'),
                  onPressed: _manage,
                  icon: const Icon(Icons.tune),
                  label: const Text('Manage agents'),
                ),
              ],
            ),
          ),
        ),
      ];
    }
    final manageable = _setupApi != null;
    final notReady = _providers.where(
      (pr) => pr.enabled && pr.installed && !pr.ready,
    );
    return [
      for (final pr in notReady)
        Padding(
          key: ValueKey('agents-not-ready-${pr.id}'),
          padding: const EdgeInsets.fromLTRB(
            kAgentsPagePadding - 4,
            6,
            kAgentsPagePadding - 4,
            0,
          ),
          child: Material(
            color: p.warningBg,
            borderRadius: BorderRadius.circular(10),
            child: InkWell(
              borderRadius: BorderRadius.circular(10),
              onTap: manageable ? _manage : _showStatus,
              child: Padding(
                padding: const EdgeInsets.fromLTRB(12, 10, 8, 10),
                child: Row(
                  children: [
                    Icon(Icons.key_off_outlined, size: 18, color: p.warning),
                    const SizedBox(width: 10),
                    Expanded(
                      child: Text(
                        '${pr.label}: ${pr.message ?? 'not signed in'}',
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 13, color: p.foreground),
                      ),
                    ),
                    Text(
                      manageable ? 'Fix' : 'Details',
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w600,
                        color: p.warning,
                      ),
                    ),
                  ],
                ),
              ),
            ),
          ),
        ),
    ];
  }

  List<Widget> _threadChildren(AgentsPalette p) {
    if (!_connected) return const [];
    final host = _host!;
    if (_threadsError != null) {
      return [
        Padding(
          padding: const EdgeInsets.all(kAgentsPagePadding),
          child: Text(
            'Threads could not be loaded: ${agentsErrorText(_threadsError!)}',
            key: const ValueKey('agents-threads-error'),
            style: TextStyle(color: p.danger),
          ),
        ),
      ];
    }
    final threads = _threads;
    // The thread list follows the connection within a moment.
    if (threads == null) return const [];
    final visible = threads.where(
      (t) => t.status != AgentThreadStatus.archived,
    );
    if (visible.isEmpty && threads.isEmpty) {
      // The "No agents are on" card already explains what to do.
      if (_noneSwitchedOn) return const [];
      return [
        ..._externalChildren(host),
        AgentsMessage(
          key: const ValueKey('agents-no-threads'),
          icon: Icons.chat_bubble_outline,
          title: 'No threads yet',
          body: _providers.any((pr) => pr.ready && pr.enabled)
              ? 'Start one with New thread.'
              : 'No agent is signed in on ${host.name}. Sign in to one there '
                    '(for example `codex login`), then pull to refresh.',
        ),
      ];
    }
    final labels = {for (final pr in _providers) pr.id: pr.label};
    final groups = groupThreads(threads);
    final out = <Widget>[];
    for (final entry in groups.entries) {
      final archived = entry.key == ThreadGroup.archived;
      out.add(
        AgentsSectionHeader(
          key: ValueKey('agents-group-${entry.key.name}'),
          label: archived && !_archivedExpanded
              ? '${threadGroupLabel(entry.key)} (${entry.value.length})'
              : threadGroupLabel(entry.key),
          expanded: archived ? _archivedExpanded : null,
          onToggle: archived
              ? () => setState(() => _archivedExpanded = !_archivedExpanded)
              : null,
        ),
      );
      if (archived && !_archivedExpanded) continue;
      for (final t in entry.value) {
        out.add(
          ThreadRow(
            thread: t,
            now: _now,
            providerLabel: labels[t.providerId],
            onTap: () => _openThread(host, t.id, summary: t),
          ),
        );
      }
    }
    // Sessions still open elsewhere come first; earlier ones after the threads.
    final external = _externalChildren(host);
    final split = external.indexWhere(
      (w) => w.key == const ValueKey('agents-group-external'),
    );
    if (split < 0) return [...external, ...out];
    return [...external.sublist(0, split), ...out, ...external.sublist(split)];
  }

  /// The agents' own sessions on this host: the ones open elsewhere right now, then the
  /// earlier ones (collapsed). Tapping one continues it in a thread here.
  List<Widget> _externalChildren(AgentHost host) {
    final external = _external;
    if (external == null || external.isEmpty) return const [];
    final labels = {for (final pr in _providers) pr.id: pr.label};
    final active = external.where((e) => e.active).toList();
    final earlier = external.where((e) => !e.active).take(40).toList();
    Widget row(AgentExternalSession e) => ExternalSessionRow(
      session: e,
      now: _now,
      providerLabel: labels[e.providerId],
      onTap: () => _continueExternal(host, e),
    );
    return [
      if (active.isNotEmpty) ...[
        AgentsSectionHeader(
          key: const ValueKey('agents-group-external-active'),
          label: 'Open elsewhere on ${host.name}',
        ),
        for (final e in active) row(e),
      ],
      if (earlier.isNotEmpty) ...[
        AgentsSectionHeader(
          key: const ValueKey('agents-group-external'),
          label: _earlierExpanded
              ? 'Earlier sessions on ${host.name}'
              : 'Earlier sessions on ${host.name} (${earlier.length})',
          expanded: _earlierExpanded,
          onToggle: () => setState(() => _earlierExpanded = !_earlierExpanded),
        ),
        if (_earlierExpanded)
          for (final e in earlier) row(e),
      ],
    ];
  }

  Widget _demoButton() => TextButton(
    key: const ValueKey('agents-demo'),
    onPressed: () {
      _demo = true;
      _switchDirectory(DemoAgentsDirectory());
    },
    child: const Text('Open demo'),
  );
}
