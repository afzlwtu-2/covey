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
  const AgentsTab({super.key, required this.directory, this.clock});

  final AgentsDirectory directory;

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

  bool _providersExpanded = true;
  bool _archivedExpanded = false;
  int _gen = 0;
  Timer? _clockTimer;

  DateTime get _now => (widget.clock ?? DateTime.now)();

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
    final active =
        state == AppLifecycleState.resumed ||
        state == AppLifecycleState.inactive;
    for (final backend in _backends.values) {
      backend.setActive(active);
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

  Future<void> _loadHosts() async {
    setState(() {
      _loadingHosts = true;
      _hostsError = null;
    });
    try {
      final hosts = await _dir.hosts();
      if (!mounted) return;
      _checkEpoch();
      final keep = hosts.where((h) => h.key == _host?.key).firstOrNull;
      final pick =
          keep ??
          hosts.where((h) => h.available).firstOrNull ??
          hosts.firstOrNull;
      setState(() {
        _hosts = hosts;
        _loadingHosts = false;
      });
      final changed =
          pick?.key != _host?.key || pick?.available != _host?.available;
      if (pick != null && (changed || _backends[pick.key] == null)) {
        await _selectHost(pick);
      } else if (pick != null) {
        setState(() => _host = pick);
      }
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _hostsError = e;
        _loadingHosts = false;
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
    });
    if (!host.available) return;
    try {
      final backend = await _backendFor(host);
      final providers = await backend.providers(refresh: refresh);
      if (!mounted || gen != _gen) return;
      setState(() {
        _providers = providers;
        _connecting = false;
      });
      _listenThreads(backend, gen);
    } catch (e) {
      if (!mounted || gen != _gen) return;
      setState(() {
        _connecting = false;
        _connectError = e;
      });
    }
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

  Future<void> _refresh() async {
    final host = _host;
    if (_hostsError != null || _hosts == null || host == null) {
      await _loadHosts();
      return;
    }
    try {
      final hosts = await _dir.hosts();
      if (!mounted) return;
      _checkEpoch();
      setState(() => _hosts = hosts);
    } catch (_) {}
    final current = _hosts?.where((h) => h.key == host.key).firstOrNull ?? host;
    await _selectHost(current, refresh: true);
  }

  Future<void> _pickHost() async {
    final hosts = _hosts;
    if (hosts == null || hosts.isEmpty) return;
    final h = await showHostPicker(
      context,
      hosts: hosts,
      selectedId: _host?.key,
    );
    if (h != null && mounted) await _selectHost(h);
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
        await _selectHost(current); // the agent restarted while the thread was open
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
      _host != null &&
      _host!.available &&
      !_connecting &&
      _connectError == null &&
      _backends[_host!.key] != null;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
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
                        host: _host,
                        onTap: (_hosts?.isNotEmpty ?? false) ? _pickHost : null,
                      ),
                    ),
                    if (_demo) ...[
                      const SizedBox(width: 8),
                      AgentsPill(label: 'Demo', color: p.warning),
                    ],
                    const Spacer(),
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
                child: LayoutBuilder(
                  builder: (context, c) => c.maxWidth >= 760 && _connected
                      ? _wide(p)
                      : _scrollable(const ValueKey('agents-home-list'), [
                          ..._statusChildren(p),
                          ..._threadChildren(p),
                        ]),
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

  Widget _wide(AgentsPalette p) => Row(
    crossAxisAlignment: CrossAxisAlignment.stretch,
    children: [
      SizedBox(
        width: 360,
        child: _scrollable(
          const ValueKey('agents-status-list'),
          _statusChildren(p),
        ),
      ),
      VerticalDivider(width: 1, color: p.border),
      Expanded(
        child: _scrollable(
          const ValueKey('agents-home-list'),
          _threadChildren(p),
        ),
      ),
    ],
  );

  List<Widget> _statusChildren(AgentsPalette p) {
    if (_hostsError != null) {
      return [
        AgentsMessage(
          key: const ValueKey('agents-hosts-error'),
          icon: Icons.cloud_off_outlined,
          tone: p.danger,
          title: 'Agents are unavailable',
          body:
              'Covey could not reach its agent gateway: ${agentsErrorText(_hostsError!)}. '
              'The Agents tab needs the Covey agent running on this device.',
          actions: [
            OutlinedButton(
              key: const ValueKey('agents-retry'),
              onPressed: _loadHosts,
              child: const Text('Retry'),
            ),
            if (kDebugMode && !_demo) _demoButton(),
          ],
        ),
      ];
    }
    if (_hosts == null) {
      return const [
        SizedBox(height: 120),
        Center(child: CircularProgressIndicator()),
      ];
    }
    if (_hosts!.isEmpty) {
      return [
        AgentsMessage(
          key: const ValueKey('agents-no-hosts'),
          icon: Icons.devices_outlined,
          title: 'No hosts yet',
          body:
              'Agents run on your own computers and phones. Pair a device in Devices. '
              'Each device sets its own agents up when you share them there; nothing '
              'has to be installed by hand.',
          actions: [if (kDebugMode && !_demo) _demoButton()],
        ),
      ];
    }
    final host = _host!;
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
    if (_connecting) {
      return const [
        SizedBox(height: 120),
        Center(child: CircularProgressIndicator()),
      ];
    }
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
    final manageable = _setupApi != null;
    final shown = manageable
        ? _providers.where((pr) => pr.enabled).toList()
        : _providers;
    final ready = shown.where((pr) => pr.ready).length;
    return [
      AgentsSectionHeader(
        key: const ValueKey('agents-providers-header'),
        label: 'Agents',
        expanded: _providersExpanded,
        onToggle: () =>
            setState(() => _providersExpanded = !_providersExpanded),
        trailing: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(
              '$ready ready',
              style: TextStyle(fontSize: 12, color: p.tertiary),
            ),
            if (manageable && shown.isNotEmpty)
              TextButton(
                key: const ValueKey('agents-manage'),
                onPressed: _manage,
                style: TextButton.styleFrom(
                  visualDensity: VisualDensity.compact,
                ),
                child: const Text('Manage'),
              ),
          ],
        ),
      ),
      if (_providersExpanded)
        Padding(
          padding: const EdgeInsets.symmetric(
            horizontal: kAgentsPagePadding - 4,
          ),
          child: manageable && shown.isEmpty
              ? AgentsCard(
                  key: const ValueKey('agents-none-on'),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        'No agents are on yet. Turn them on and pick which '
                        'ones to install.',
                        style: TextStyle(
                          fontSize: 14,
                          color: p.muted,
                          height: 1.4,
                        ),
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
                )
              : ProviderStatusPanel(providers: shown, now: _now),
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
    if (threads == null) {
      return const [
        Padding(
          padding: EdgeInsets.all(32),
          child: Center(child: CircularProgressIndicator()),
        ),
      ];
    }
    final visible = threads.where(
      (t) => t.status != AgentThreadStatus.archived,
    );
    if (visible.isEmpty && threads.isEmpty) {
      // The "No agents are on" card already explains what to do.
      if (_noneSwitchedOn) return const [];
      return [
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
    return out;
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
