import 'dart:async';
import 'dart:io' show Platform;

import 'package:material_ui/material_ui.dart';

import '../core/app_cache.dart';
import '../core/bridge.dart';
import '../core/dev_server.dart';
import 'addons.dart';
import 'modules.dart';
import 'connections_hub.dart';
import 'covey_feedback.dart';
import 'covey_traffic_card.dart';
import 'chat/quick_chats.dart';
import 'device_software.dart';
import 'device_status.dart';
import 'process_network.dart';
import 'public_shares.dart';
import 'tailnet_panel.dart';
import 'terminal_traffic.dart';
import 'traffic_details.dart';
import 'traffic_light.dart';
import '../core/ui_helpers.dart';

class _HomeAlert {
  const _HomeAlert({
    required this.level,
    required this.title,
    required this.detail,
    required this.actionLabel,
    required this.onAction,
  });

  final TrafficLightLevel level;
  final String title;
  final String detail;
  final String actionLabel;
  final VoidCallback onAction;
}

class QuickTerminal {
  const QuickTerminal({
    required this.id,
    required this.name,
    required this.connection,
    required this.onOpen,
    this.battery,
    this.lastHandshake,
    this.openTabs = 0,
    this.onClose,
    this.onWake,
    this.wakeIcon = false,
    this.waking = false,
  });

  final String id;
  final String name;
  final String connection;
  final DeviceBattery? battery;
  final String? lastHandshake;
  final VoidCallback onOpen;

  /// Terminal tabs to this device that are open now (tapping returns to them).
  final int openTabs;

  /// Ends those tabs; shown only while [openTabs] is above zero.
  final VoidCallback? onClose;

  /// Manual wake & route verification (e.g. send one FCM wake to verify LAN/relay & battery).
  final VoidCallback? onWake;

  /// Shows a wake bolt only for sleeping/unreachable Android peers; non-Android/live peers use refresh.
  final bool wakeIcon;
  final bool waking;
}

/// Live traffic, SSH listener status, and alerts that need attention.
class HomeDashboard extends StatefulWidget {
  const HomeDashboard({
    super.key,
    required this.core,
    required this.identity,
    required this.peers,
    required this.listenerState,
    required this.onOpenNetworks,
    required this.onGoToTab,
    this.hidden = const {},
    this.permissionsStatus,
    this.onOpenPermissions,
    this.quickTerminals = const [],
    this.onOpenWorkspace,
    this.localTerminalTabs = 0,
    this.refreshDevices,
  });

  final CoreBridge core;
  final Map<String, dynamic>? identity;
  final List<dynamic> peers;
  final String? listenerState;
  final Future<void> Function() onOpenNetworks;
  final Set<WorkspaceModule> hidden;
  final ValueChanged<WorkspaceModule> onGoToTab;
  final Map<String, dynamic>? permissionsStatus;
  final VoidCallback? onOpenPermissions;
  final List<QuickTerminal> quickTerminals;

  /// Opens this device's terminal (the Workspace on Android), the first quick terminal.
  final VoidCallback? onOpenWorkspace;

  /// Terminal tabs open on this device itself.
  final int localTerminalTabs;
  final Future<void> Function({bool force})? refreshDevices;

  @override
  State<HomeDashboard> createState() => _HomeDashboardState();
}

class _HomeDashboardState extends State<HomeDashboard>
    with WidgetsBindingObserver {
  Map<String, dynamic> _runtime = {};
  static DateTime? _runtimeSavedAt;
  bool _refreshing = false;
  bool _manualRefresh = false;
  bool _showRefreshProgress = false;
  int _shareInboxCount = 0;
  List<Map> _updateOffers = const [];

  Map<String, dynamic>? _activeTransfer;

  /// `covey-core netstats`: Covey's own traffic since boot, by service, transport and link.
  Map<String, dynamic>? _netstats;
  bool _terminalMeasured = false;
  static DateTime? _trafficSavedAt;
  StreamSubscription<Map<String, dynamic>>? _transferSub;
  StreamSubscription<Map<String, dynamic>>? _networkSub;
  Timer? _pollTimer;
  bool _routeVisible = false;
  bool _monitoring = false;
  AppLifecycleState? _lifecycleState;

  @override
  void initState() {
    super.initState();
    if (ConnectionsHub.lastRuntime(widget.core) case final known?) {
      _runtime = known;
    } else {
      // A freshly started app: the agent's copy shows until the first read.
      unawaited(
        AppCache.of(widget.core).read().then((cache) {
          final saved = cache['runtime'];
          final traffic = cache['traffic'];
          if (!mounted) return;
          setState(() {
            if (_runtime.isEmpty && saved is Map) {
              _runtime = Map<String, dynamic>.from(saved);
            }
            // Covey traffic shows its last totals at once instead of popping in.
            if (_netstats == null &&
                traffic is Map &&
                traffic['netstats'] is Map) {
              _netstats = Map<String, dynamic>.from(traffic['netstats'] as Map);
              _terminalMeasured = traffic['terminal_measured'] == true;
            }
          });
        }),
      );
    }
    _lifecycleState = WidgetsBinding.instance.lifecycleState;
    WidgetsBinding.instance.addObserver(this);
    DevServer.active.addListener(_developerChanged);
    _transferSub = widget.core.transferProgress.listen((p) {
      if (!mounted) return;
      final state = '${p['transfer_state'] ?? ''}';
      final done = const {
        'done',
        'completed',
        'cancelled',
        'finished',
      }.contains(state);
      final transfer = done ? null : Map<String, dynamic>.from(p);
      if (_monitoring) {
        setState(() => _activeTransfer = transfer);
      } else {
        _activeTransfer = transfer;
      }
    });
    _networkSub = widget.core.networkEvents.listen((_) {
      unawaited(_refresh());
    });
    PublicShareState.data.addListener(_sharesChanged);
    unawaited(_readFirewall());
  }

  /// Linux only: whether ufw or firewalld may be refusing phones, and whether Covey has
  /// already opened its port. Anywhere else, or on any error, there is nothing to show.
  Map<String, dynamic>? _firewall;
  bool _openingFirewall = false;

  /// Why the last Open port failed and the command that opens it by hand, shown in the
  /// firewall card itself until the next try (a notice would vanish before it is read).
  String? _firewallFailure;

  Future<void> _readFirewall() async {
    if (!Platform.isLinux) return;
    try {
      final r = await widget.core.run(['firewall', 'status']);
      if (!mounted || r is! Map) return;
      setState(() => _firewall = Map<String, dynamic>.from(r));
    } catch (_) {}
  }

  Future<void> _openFirewall() async {
    if (_openingFirewall) return;
    setState(() {
      _openingFirewall = true;
      _firewallFailure = null;
    });
    String? failure;
    try {
      final r = await widget.core.run(['firewall', 'open', '--prompt']);
      if (r is Map && '${r['error'] ?? ''}'.isNotEmpty) {
        failure =
            'Could not open the firewall: ${r['error']}. Run in a terminal: ${r['command']}';
      }
    } catch (e) {
      failure = 'Could not open the firewall: ${plainError(e)}';
    }
    if (!mounted) return;
    setState(() {
      _openingFirewall = false;
      _firewallFailure = failure;
    });
    await _readFirewall();
  }

  void _sharesChanged() {
    if (mounted) setState(() {});
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _routeVisible = ModalRoute.isCurrentOf(context) ?? true;
    _syncMonitoring();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    _lifecycleState = state;
    _syncMonitoring();
  }

  DateTime? _inboxCheckedAt;

  void _syncMonitoring() {
    final visible =
        _routeVisible &&
        (_lifecycleState == null ||
            _lifecycleState == AppLifecycleState.resumed);
    if (visible == _monitoring) return;
    _monitoring = visible;
    _pollTimer?.cancel();
    _inboxCheckedAt = null;
    if (!visible) return;
    unawaited(_refresh());
    _pollTimer = Timer.periodic(
      const Duration(seconds: 3),
      (_) => unawaited(_refresh()),
    );
  }

  @override
  void dispose() {
    PublicShareState.data.removeListener(_sharesChanged);
    WidgetsBinding.instance.removeObserver(this);
    DevServer.active.removeListener(_developerChanged);
    _pollTimer?.cancel();
    unawaited(_transferSub?.cancel());
    unawaited(_networkSub?.cancel());
    super.dispose();
  }

  void _developerChanged() {
    if (mounted) setState(() {});
  }

  Widget _activeTransferCard(ThemeData theme, double transferMiB) {
    final t = _activeTransfer!;
    final total = (t['total_bytes'] as num?) ?? 0;
    final done = (t['verified_bytes'] ?? t['sent_bytes']) as num? ?? 0;
    return Card(
      key: const ValueKey('home-active-transfer'),
      child: InkWell(
        borderRadius: BorderRadius.circular(16),
        onTap: () => Navigator.push<void>(
          context,
          MaterialPageRoute(builder: (_) => TrafficDetails(core: widget.core)),
        ),
        child: Padding(
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  const Icon(Icons.swap_vert_circle_outlined, size: 20),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      'Transferring${transferMiB > 0 ? ' · ${transferMiB.toStringAsFixed(2)} MiB/s' : ''}',
                      style: theme.textTheme.titleSmall,
                    ),
                  ),
                  TrafficLightPill(
                    level: t['transfer_state'] == 'waiting'
                        ? TrafficLightLevel.amber
                        : TrafficLightLevel.green,
                    label: '${t['transfer_state'] ?? 'active'}',
                    compact: true,
                  ),
                ],
              ),
              const SizedBox(height: 8),
              LinearProgressIndicator(
                value: total > 0 ? (done / total).clamp(0.0, 1.0) : null,
              ),
            ],
          ),
        ),
      ),
    );
  }

  /// Newer app versions that paired phones offered, still newer than ours.
  Future<void> _readUpdateOffers() async {
    try {
      final offers = (await widget.core.run(['update-offers']) as List)
          .whereType<Map>()
          .toList();
      final mine = await LocalSoftware.read(widget.core);
      final code = (mine['app_code'] as num?)?.toInt() ?? 0;
      final current = offers
          .where((o) => ((o['app_code'] as num?)?.toInt() ?? 0) > code)
          .toList();
      if (mounted) setState(() => _updateOffers = current);
    } catch (_) {}
  }

  Future<void> _refresh() async {
    if (!_monitoring || _refreshing) return;
    _refreshing = true;
    unawaited(widget.refreshDevices?.call());
    try {
      // The inbox needs a CLI process, so it refreshes every 15 s rather than
      // with every 3 s traffic sample.
      final now = DateTime.now();
      final inboxDue =
          _inboxCheckedAt == null ||
          now.difference(_inboxCheckedAt!) >= const Duration(seconds: 15);
      if (inboxDue) {
        _inboxCheckedAt = now;
        if (hasAddon(widget.core, 'public')) {
          unawaited(PublicShareState.refresh(widget.core));
        }
        unawaited(_readUpdateOffers());
      }
      final results = await Future.wait([
        widget.core.runtimeStatus().catchError((_) => <String, dynamic>{}),
        if (inboxDue && hasAddon(widget.core, 'share'))
          widget.core
              .run(['share-inbox'])
              .then((v) => (v as List).length)
              .catchError((_) => _shareInboxCount)
        else
          Future.value(_shareInboxCount),
      ]);
      if (!mounted || !_monitoring) return;
      final snap = results[0] as Map<String, dynamic>;
      ConnectionsHub.rememberRuntime(widget.core, snap);
      final saved = _runtimeSavedAt;
      if (snap.isNotEmpty &&
          (saved == null ||
              DateTime.now().difference(saved) > const Duration(minutes: 1))) {
        _runtimeSavedAt = DateTime.now();
        AppCache.of(widget.core).put('runtime', snap);
      }
      final inboxCount = results[1] as int;
      final traffic = await _readCoveyTraffic(snap);
      if (!mounted || !_monitoring) return;
      final trafficSaved = _trafficSavedAt;
      if (traffic != null &&
          (trafficSaved == null ||
              DateTime.now().difference(trafficSaved) >
                  const Duration(minutes: 1))) {
        _trafficSavedAt = DateTime.now();
        AppCache.of(widget.core).put('traffic', {
          'netstats': traffic.$1,
          'terminal_measured': traffic.$2,
        });
      }

      setState(() {
        _runtime = snap;
        if (traffic != null) {
          _netstats = traffic.$1;
          _terminalMeasured = traffic.$2;
        }
        _shareInboxCount = inboxCount;
      });
    } finally {
      _refreshing = false;
    }
  }

  /// Covey's own counts. Android passes its UID's bytes since boot: the terminal runs as
  /// the app, so its share is what the UID moved that Covey did not carry itself.
  Future<(Map<String, dynamic>, bool)?> _readCoveyTraffic(
    Map<String, dynamic> snap, {
    bool reset = false,
  }) async {
    final args = ['netstats', if (reset) 'reset'];
    final traffic = snap['traffic'];
    if (Platform.isAndroid && traffic is Map) {
      final rx = traffic['uid_rx_bytes'], tx = traffic['uid_tx_bytes'];
      if (rx is num && tx is num && rx >= 0 && tx >= 0) {
        args.addAll(['${rx.toInt()}', '${tx.toInt()}']);
      }
    }
    try {
      final r = await widget.core.run(args);
      if (r is Map) {
        final measured =
            r['terminal_measured'] == true || args.length == (reset ? 4 : 3);
        return (Map<String, dynamic>.from(r), measured);
      }
    } catch (_) {
      if (reset) rethrow;
    }
    return null;
  }

  /// Zeroes the day and week totals in the agent's history, so every view and restart agrees.
  Future<void> _resetCoveyTraffic() async {
    try {
      final traffic = await _readCoveyTraffic(_runtime, reset: true);
      if (traffic == null || !mounted) return;
      _trafficSavedAt = DateTime.now();
      AppCache.of(widget.core).put('traffic', {
        'netstats': traffic.$1,
        'terminal_measured': traffic.$2,
      });
      setState(() {
        _netstats = traffic.$1;
        _terminalMeasured = traffic.$2;
      });
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('Could not reset traffic: ${plainError(e)}')),
      );
    }
  }

  Map<String, dynamic> _map(String key) {
    final v = _runtime[key];
    return v is Map ? Map<String, dynamic>.from(v) : const <String, dynamic>{};
  }

  List<Map<String, dynamic>> _list(String key) {
    final v = _runtime[key];
    if (v is! List) return const [];
    return v.whereType<Map>().map((m) => Map<String, dynamic>.from(m)).toList();
  }

  Widget _workspaceSubtitle(ThemeData theme) {
    final ws = _map('workspace');
    final bgCount = (ws['background_count'] as num?)?.toInt() ?? 0;
    final tmuxRunning = ws['tmux_running'] == true;
    final running = widget.localTerminalTabs > 0 || bgCount > 0 || tmuxRunning;
    if (!running) {
      return const Text('This device');
    }
    final activeStyle = TextStyle(
      color: theme.colorScheme.primary,
      fontWeight: FontWeight.w600,
    );
    return Wrap(
      spacing: 12,
      runSpacing: 4,
      children: [
        if (widget.localTerminalTabs > 0)
          Text(
            widget.localTerminalTabs == 1
                ? '1 tab open'
                : '${widget.localTerminalTabs} tabs open',
            style: activeStyle,
          )
        else if (tmuxRunning && bgCount == 0)
          Text('Running', style: activeStyle),
        if (bgCount > 0)
          Text(
            bgCount == 1 ? '1 process running' : '$bgCount processes running',
            style: activeStyle,
          ),
        const Text('This device'),
      ],
    );
  }

  Future<void> _openTailnetSettings() async {
    await Navigator.push(
      context,
      MaterialPageRoute<void>(builder: (_) => TailnetPanel(core: widget.core)),
    );
    if (mounted) unawaited(_refresh());
  }

  Future<void> _refreshHome() async {
    if (_manualRefresh) return;
    _manualRefresh = true;
    final delay = Timer(const Duration(milliseconds: 300), () {
      if (mounted && Platform.isLinux) {
        setState(() => _showRefreshProgress = true);
      }
    });
    try {
      await Future.wait([
        ?widget.refreshDevices?.call(force: true),
        _refresh(),
      ]);
    } finally {
      delay.cancel();
      _manualRefresh = false;
      if (mounted && _showRefreshProgress) {
        setState(() => _showRefreshProgress = false);
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final ssh = _map('ssh');
    final tailnet = _map('tailnet_status');
    final transferMiB =
        (_activeTransfer?['mib_per_second'] as num?)?.toDouble() ?? 0;
    final tailnetRunning = tailnet['state'] == 'Running';
    final proxyAddress = '${tailnet['socks5_addr'] ?? ''}';
    final proxyStats = tailnet['proxy_stats'];
    final listenerState = widget.listenerState ?? _map('agent')['state'];
    final pendingCount = widget.peers
        .where((p) => p is Map && p['status'] == 'pending')
        .length;

    final alerts = <_HomeAlert>[
      if (DevServer.active.value)
        _HomeAlert(
          level: TrafficLightLevel.amber,
          title: 'Developer mode is on',
          detail: 'This device\'s Termux and paired devices with Terminal and commands can read Covey\'s logs and control its screens.',
          actionLabel: 'Turn off',
          onAction: () => unawaited(
            DevServer.setMode(widget.core.run, false).catchError((_) {}),
          ),
        ),
      if (widget.permissionsStatus?['all_essential_granted'] == false &&
          widget.onOpenPermissions != null)
        _HomeAlert(
          level: TrafficLightLevel.amber,
          title: 'Permissions needed',
          detail: 'Review what the services you use need from Android.',
          actionLabel: 'Review',
          onAction: widget.onOpenPermissions!,
        ),
      if (listenerState == 'receiver_error')
        _HomeAlert(
          level: TrafficLightLevel.red,
          title: 'Local connection unavailable',
          detail: 'Check the listener and discovery in Networks.',
          actionLabel: 'Networks',
          onAction: () => unawaited(widget.onOpenNetworks()),
        ),
      if (listenerState == 'stale_agent')
        _HomeAlert(
          level: TrafficLightLevel.red,
          title: 'An old agent is still running',
          detail:
              'An agent from an uninstalled copy of Covey keeps port 8731, so this one cannot start. '
              'Restart the phone, or enable Root to stop it automatically.',
          actionLabel: 'Networks',
          onAction: () => unawaited(widget.onOpenNetworks()),
        ),
      if (_firewall?['needed'] == true)
        _HomeAlert(
          level: TrafficLightLevel.amber,
          title: 'The firewall may block your phones',
          detail:
              _firewallFailure ??
              'Your phone changes address, so Covey opens TCP ${_firewall?['port'] ?? 8731} '
                  'for every address (each connection is still authenticated). Asks for your password once.',
          actionLabel: _openingFirewall ? 'Opening…' : 'Open port',
          onAction: _openFirewall,
        ),
      if (hasAddon(widget.core, 'tailnet') && tailnet['state'] == 'NeedsLogin')
        _HomeAlert(
          level: TrafficLightLevel.amber,
          title: 'Tailscale login required',
          detail: 'Sign in to connect to your tailnet.',
          actionLabel: 'Open Tailscale',
          onAction: () => unawaited(_openTailnetSettings()),
        ),
      if (pendingCount > 0)
        _HomeAlert(
          level: TrafficLightLevel.amber,
          title: '$pendingCount pending device pairing request(s)',
          detail: 'Review incoming pairing requests in Devices.',
          actionLabel: 'Devices',
          onAction: () => widget.onGoToTab(WorkspaceModule.devices),
        ),
      for (final offer in _updateOffers)
        _HomeAlert(
          level: TrafficLightLevel.green,
          title: '${offer['name']} offers Covey ${offer['app']}',
          detail:
              'Open ${offer['name']} in Devices and choose “Update this device”.',
          actionLabel: 'Devices',
          onAction: () => widget.onGoToTab(WorkspaceModule.devices),
        ),
      if (!widget.hidden.contains(WorkspaceModule.share) &&
          _shareInboxCount > 0)
        _HomeAlert(
          level: TrafficLightLevel.green,
          title: '$_shareInboxCount item(s) in Quick Share inbox',
          detail: 'Open Share to inspect or save received items.',
          actionLabel: 'Share',
          onAction: () => widget.onGoToTab(WorkspaceModule.share),
        ),
    ];

    return RefreshIndicator(
      onRefresh: _refreshHome,
      child: ListView(
        key: const ValueKey('home-dashboard'),
        physics: const AlwaysScrollableScrollPhysics(),
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(4, 0, 4, 8),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    widget.identity?['name'] as String? ?? 'Starting Covey…',
                    style: theme.textTheme.titleLarge?.copyWith(
                      fontWeight: FontWeight.w700,
                    ),
                  ),
                ),
                if (Platform.isLinux)
                  IconButton(
                    key: const ValueKey('home-refresh'),
                    tooltip: 'Refresh Home',
                    onPressed: _showRefreshProgress ? null : _refreshHome,
                    icon: _showRefreshProgress
                        ? const SizedBox.square(
                            dimension: 18,
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const Icon(Icons.refresh),
                  ),
              ],
            ),
          ),
          // Home shows a transfer only while one runs; Networks → Live
          // traffic has the bandwidth details.
          if (_activeTransfer != null) ...[
            _activeTransferCard(theme, transferMiB),
            const SizedBox(height: 8),
          ],
          if (_netstats case final traffic?) ...[
            CoveyTrafficCard(
              absent: {
                if (!hasAddon(widget.core, 'tailnet')) 'tsnet',
                if (!hasAddon(widget.core, 'files') &&
                    !hasAddon(widget.core, 'share'))
                  'files',
              },
              snapshot: traffic,
              terminalMeasured: _terminalMeasured,
              onReset: _resetCoveyTraffic,
              onOpenTerminal: () => Navigator.push<void>(
                context,
                MaterialPageRoute(
                  builder: (_) => TerminalTrafficScreen(core: widget.core),
                ),
              ),
              onOpenGateway: () => Navigator.push<void>(
                context,
                MaterialPageRoute(
                  builder: (_) => ProcessNetworkScreen(core: widget.core),
                ),
              ),
              extraActive: [
                // Connections to Termux's OpenSSH server (the laptop's system sshd is not Covey's).
                if (Platform.isAndroid &&
                    ((ssh['openssh_conns'] as num?)?.toInt() ?? 0) > 0) ...[
                  for (final service in ['ssh', 'terminal'])
                    TrafficActivity(
                      service,
                      incoming: true,
                      count: (ssh['openssh_conns'] as num).toInt(),
                    ),
                ],
              ],
              peerNames: {
                for (final p in widget.peers)
                  if (p is Map && p['id'] != null)
                    '${p['id']}': '${p['name'] ?? p['id']}',
              },
              onOpenDetails: () => Navigator.push<void>(
                context,
                MaterialPageRoute(
                  builder: (_) => TrafficDetails(core: widget.core),
                ),
              ),
            ),
            const SizedBox(height: 8),
          ],
          if (hasAddon(widget.core, 'public') &&
              (PublicShareState.active.isNotEmpty ||
                  PublicShareState.serverRunning)) ...[
            const SizedBox(height: 8),
            _PublicSharesCard(core: widget.core),
          ],
          // A new device starts with connections only: offer the services once, until one is on.
          if (Addons.of(widget.core).supported &&
              !Addons.of(widget.core).anyService)
            Card(
              child: ListTile(
                key: const ValueKey('home-choose-addons'),
                leading: const Icon(Icons.extension_outlined),
                title: const Text('Choose add-ons'),
                subtitle: const Text(
                  'Files, text sharing, agents, monitoring and more',
                ),
                trailing: const Icon(Icons.chevron_right),
                onTap: () => openAddons(context, widget.core),
              ),
            ),
          if (!widget.hidden.contains(WorkspaceModule.agents))
            QuickAgentChats(
              core: widget.core,
              peers: widget.peers,
              selfId: widget.identity?['id'] as String?,
              onOpenAgents: () => widget.onGoToTab(WorkspaceModule.agents),
              onBackHome: () => widget.onGoToTab(WorkspaceModule.home),
            ),
          if (widget.quickTerminals.isNotEmpty ||
              widget.onOpenWorkspace != null)
            Card(
              child: Column(
                children: [
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 4, 8, 0),
                    child: Row(
                      children: [
                        Expanded(
                          child: Text(
                            'Quick terminals',
                            style: theme.textTheme.titleMedium,
                          ),
                        ),
                        if (hasAddon(widget.core, 'terminal'))
                          TextButton(
                            onPressed: () =>
                                widget.onGoToTab(WorkspaceModule.devices),
                            child: const Text('All devices'),
                          ),
                      ],
                    ),
                  ),
                  if (widget.onOpenWorkspace case final open?)
                    ListTile(
                      key: const ValueKey('home-open-terminal'),
                      leading: const Icon(Icons.terminal),
                      title: Text(localTerminalName),
                      subtitle: _workspaceSubtitle(theme),
                      trailing: const Icon(Icons.chevron_right),
                      onTap: open,
                    ),
                  for (final terminal in widget.quickTerminals)
                    ListTile(
                      key: ValueKey('home-quick-terminal-${terminal.id}'),
                      leading: const Icon(Icons.terminal),
                      title: Text(terminal.name),
                      subtitle: Wrap(
                        spacing: 12,
                        runSpacing: 4,
                        children: [
                          if (terminal.openTabs > 0)
                            Text(
                              terminal.openTabs == 1
                                  ? 'Open'
                                  : '${terminal.openTabs} tabs open',
                              style: TextStyle(
                                color: theme.colorScheme.primary,
                                fontWeight: FontWeight.w600,
                              ),
                            ),
                          Text(terminal.connection),
                          if (terminal.battery case final battery?)
                            DeviceBatteryLabel(battery),
                          if (terminal.lastHandshake case final last?)
                            Text(last, style: theme.textTheme.bodySmall),
                        ],
                      ),
                      trailing: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          if (terminal.waking)
                            const Padding(
                              padding: EdgeInsets.symmetric(horizontal: 10),
                              child: SizedBox(
                                width: 18,
                                height: 18,
                                child: CircularProgressIndicator(
                                  strokeWidth: 2,
                                ),
                              ),
                            )
                          else if (terminal.onWake != null)
                            IconButton(
                              key: ValueKey(
                                'home-quick-terminal-wake-${terminal.id}',
                              ),
                              tooltip: terminal.wakeIcon
                                  ? 'Wake and refresh link'
                                  : 'Refresh link',
                              constraints: const BoxConstraints.tightFor(
                                width: 40,
                                height: 40,
                              ),
                              padding: EdgeInsets.zero,
                              icon: Icon(
                                terminal.wakeIcon
                                    ? Icons.bolt_outlined
                                    : Icons.refresh,
                                size: 20,
                              ),
                              onPressed: terminal.onWake,
                            ),
                          if (terminal.openTabs > 0 && terminal.onClose != null)
                            IconButton(
                              key: ValueKey(
                                'home-quick-terminal-close-${terminal.id}',
                              ),
                              tooltip: 'Close this terminal',
                              icon: const Icon(Icons.close),
                              onPressed: terminal.onClose,
                            )
                          else
                            const Icon(Icons.chevron_right),
                        ],
                      ),
                      onTap: terminal.onOpen,
                    ),
                ],
              ),
            ),
          if (alerts.isNotEmpty) ...[
            const SizedBox(height: 8),
            Card(
              key: const ValueKey('home-alerts-card'),
              child: Column(
                children: [
                  for (final alert in alerts)
                    ListTile(
                      leading: TrafficLightDot(level: alert.level, size: 10),
                      title: Text(alert.title),
                      subtitle: Text(alert.detail),
                      trailing: TextButton(
                        onPressed: alert.onAction,
                        child: Text(alert.actionLabel),
                      ),
                    ),
                ],
              ),
            ),
          ],
          if (hasAddon(widget.core, 'tailnet') &&
              (proxyAddress.isNotEmpty ||
                  _map('tailnet')['socks5_enabled'] == true)) ...[
            const SizedBox(height: 8),
            _ProxyUsageCard(
              address: proxyAddress,
              stats: proxyStats is Map ? proxyStats : const {},
              apps: _list('proxy_client_apps'),
              routed: tailnetRunning,
            ),
          ],
          Card(
            child: ListTile(
              key: const ValueKey('home-feedback'),
              leading: const Icon(Icons.feedback_outlined),
              title: const Text('Covey feedback'),
              subtitle: const Text('Note a problem or an idea'),
              trailing: const Icon(Icons.chevron_right),
              onTap: () => unawaited(
                openCoveyFeedback(
                  context,
                  core: widget.core,
                  peers: widget.peers,
                  selfId: widget.identity?['id'] as String?,
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// Running HTTP/FTP servers and what they share, with links and Stop.
/// What the local terminal is called on this platform.
/// Android opens the Workspace (terminal tabs, Files and the browser pane); Linux a terminal.
String get localTerminalName => Platform.isAndroid ? 'Workspace' : 'Terminal';

class _PublicSharesCard extends StatelessWidget {
  const _PublicSharesCard({required this.core});
  final CoreBridge core;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final data = PublicShareState.data.value ?? const {};
    final server = Map<String, dynamic>.from(data['server'] as Map? ?? {});
    final running = server['running'] == true;
    String listener(String key, String label) {
      final l = server[key] as Map?;
      if (l == null || l['port'] == 0) return '';
      return l['running'] == true
          ? '$label :${l['port']}'
          : '$label stopped (${l['error'] ?? 'error'})';
    }

    final listeners = [
      listener('http', 'HTTP'),
      listener('ftp', 'FTP'),
    ].where((t) => t.isNotEmpty).join(' · ');
    final active = PublicShareState.active;
    return Card(
      key: const ValueKey('home-public-shares'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 8, 8, 8),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Icon(
                  running ? Icons.wifi_tethering : Icons.portable_wifi_off,
                  size: 20,
                  color: running
                      ? theme.colorScheme.primary
                      : theme.colorScheme.error,
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        running
                            ? 'HTTP & FTP server running'
                            : 'HTTP & FTP server not running',
                        style: theme.textTheme.titleMedium,
                      ),
                      if (listeners.isNotEmpty)
                        Text(listeners, style: theme.textTheme.bodySmall),
                    ],
                  ),
                ),
                TextButton(
                  onPressed: () => Navigator.push<void>(
                    context,
                    MaterialPageRoute(
                      builder: (_) => PublicSharesScreen(core: core),
                    ),
                  ).then((_) => PublicShareState.refresh(core)),
                  child: const Text('Manage'),
                ),
              ],
            ),
            for (final share in active)
              ListTile(
                key: ValueKey('home-public-share-${share['id']}'),
                dense: true,
                contentPadding: const EdgeInsets.only(left: 28),
                title: Text(
                  '${share['name']}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
                subtitle: Text(
                  [
                    if ((share['http_urls'] as List?)?.firstOrNull
                        case final String url)
                      ?typedShareLink(url),
                    '${share['path']}',
                  ].join(' · '),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                ),
                onTap: () => showPublicShareLinks(context, core, share),
                trailing: IconButton(
                  tooltip: 'Stop sharing',
                  icon: const Icon(Icons.stop_circle_outlined),
                  onPressed: () => PublicShareState.stop(core, share),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _ProxyUsageCard extends StatelessWidget {
  const _ProxyUsageCard({
    required this.address,
    required this.stats,
    required this.apps,
    required this.routed,
  });

  final String address;
  final Map stats;
  final List<Map<String, dynamic>> apps;
  final bool routed;

  String _bytes(Object? value) =>
      formatBytesCompact(value is num ? value.toInt() : 0);

  @override
  Widget build(BuildContext context) {
    final destinations = (stats['destinations'] as List? ?? const [])
        .whereType<Map>();
    final active = stats['active_clients'];
    final clients = active is num ? active.toInt() : null;
    return Card(
      key: const ValueKey('home-socks5-usage'),
      child: ExpansionTile(
        leading: const Icon(Icons.hub_outlined),
        title: const Text('Local SOCKS5 proxy'),
        subtitle: Text(
          [
            if (address.isEmpty) 'Waiting for listener' else address,
            if (address.isNotEmpty && !routed) 'Waiting for Tailscale',
            if (clients != null) '$clients active connections',
          ].join(' · '),
        ),
        children: [
          if (stats.isEmpty)
            const ListTile(
              dense: true,
              subtitle: Text('Proxy counters are unavailable.'),
            )
          else
            ListTile(
              dense: true,
              title: const Text('Traffic since listener start'),
              subtitle: Text(
                '↓ ${_bytes(stats['rx_bytes'])} · ↑ ${_bytes(stats['tx_bytes'])} · ${stats['connections']} connections',
              ),
            ),
          if (clients != null && clients > 0)
            ListTile(
              dense: true,
              title: const Text('Connected apps'),
              subtitle: Text(
                apps.isEmpty
                    ? 'App identity unavailable for these connections.'
                    : apps
                          .map((app) {
                            final names = (app['packages'] as List? ?? const [])
                                .whereType<String>();
                            return names.isEmpty
                                ? 'UID ${app['uid']}'
                                : names.join(' / ');
                          })
                          .join(', '),
              ),
            ),
          for (final item in destinations)
            ListTile(
              dense: true,
              title: Text('${item['host']}', overflow: TextOverflow.ellipsis),
              subtitle: Text(
                '↓ ${_bytes(item['rx_bytes'])} · ↑ ${_bytes(item['tx_bytes'])}',
              ),
            ),
        ],
      ),
    );
  }
}
