import 'relay_screen.dart';

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/links.dart';
import 'addons.dart';
import '../core/ui_helpers.dart'
    show EnterSubmitField, plainError, showCoveyConfirm, showCoveyPrompt;
import 'network_card.dart';
import 'network_rules.dart';
import 'network_setup_settings.dart';
import 'remote_desktop.dart';
import 'ssh_names.dart';
import 'tailnet_panel.dart';
import 'traffic_details.dart';
import 'traffic_light.dart';

enum _LinkKind {
  wifi('Wi-Fi', Icons.wifi),
  ethernet('Ethernet', Icons.settings_ethernet),
  hotspot('Hotspot', Icons.wifi_tethering),
  wifiDirect('Wi-Fi Direct', Icons.wifi_find),
  usbNetwork('USB network', Icons.usb),
  cellular('Mobile data', Icons.signal_cellular_alt);

  const _LinkKind(this.label, this.icon);
  final String label;
  final IconData icon;

  static _LinkKind? of(Map<String, dynamic> network) {
    final iface = '${network['interface'] ?? ''}';
    return switch (network['kind']) {
      'hotspot' => hotspot,
      'wifi_direct' => wifiDirect,
      'usb_net' when iface.startsWith('eth') || iface.startsWith('en') =>
        ethernet,
      'usb_net' => usbNetwork,
      'ethernet' => ethernet,
      'cellular' => cellular,
      'wifi' || null => switch (iface) {
        _ when iface.startsWith('p2p') || iface.startsWith('cvp2p') =>
          wifiDirect,
        _ when iface.startsWith('ap') || iface.startsWith('swlan') => hotspot,
        _ when iface.startsWith('usb') || iface.startsWith('rndis') =>
          usbNetwork,
        _ when iface.startsWith('wwan') || iface.startsWith('rmnet') =>
          cellular,
        _ when iface.startsWith('eth') || iface.startsWith('en') => ethernet,
        _ when network['kind'] == 'wifi' || iface.startsWith('wl') => wifi,
        _ => null,
      },
      _ => null,
    };
  }

  String? get directKind => switch (this) {
    hotspot => 'hotspot',
    wifiDirect => 'wifi_direct',
    _ => null,
  };
}

bool _sameLink(Map<String, dynamic>? a, Map<String, dynamic>? b) {
  if (a == null || b == null) return false;
  final handle = '${a['network_handle'] ?? ''}';
  final otherHandle = '${b['network_handle'] ?? ''}';
  return a['interface'] == b['interface'] &&
      a['cidr'] == b['cidr'] &&
      (handle.isEmpty || otherHandle.isEmpty || handle == otherHandle);
}

String _address(Map<String, dynamic> network) => [
  network['interface'],
  network['cidr'],
].whereType<String>().where((part) => part.isNotEmpty).join(' · ');

typedef _ConnectionsSnapshot = ({
  List<Map<String, dynamic>> networks,
  Map<String, dynamic> caps,
  Map<String, dynamic> settings,
  NetworkRules rules,
  Map<String, dynamic> relay,
  Map<String, dynamic> relayLive,
  Map<String, dynamic> metered,
});

class ConnectionsHub extends StatefulWidget {
  const ConnectionsHub({
    super.key,
    required this.core,
    required this.listenerState,
  });

  final CoreBridge core;
  final String? listenerState;

  static final _runtimeCache = Expando<Map<String, dynamic>>();
  static final _snapshots = Expando<_ConnectionsSnapshot>();

  /// The agent status last read by Home or Networks.
  static Map<String, dynamic>? lastRuntime(CoreBridge core) =>
      _runtimeCache[core];

  static void rememberRuntime(CoreBridge core, Map<String, dynamic> status) {
    if (status.isNotEmpty) _runtimeCache[core] = status;
  }

  @override
  State<ConnectionsHub> createState() => _ConnectionsHubState();
}

class _ConnectionsHubState extends State<ConnectionsHub>
    with WidgetsBindingObserver {
  NetworkLayer _view = NetworkLayer.services;
  final _usbLink = GlobalKey();

  bool _working = false;
  int _loadGeneration = 0;
  String? _error;
  List<Map<String, dynamic>> _availableNetworks = [];
  Map<String, dynamic> _caps = {};
  Map<String, dynamic> _runtime = {};
  Map<String, dynamic> _settings = {};
  NetworkRules _rules = const NetworkRules();
  List<Map> _pluginLinks = const [];
  Map? _tailnet;
  Map? _wireguard;

  /// covey-relay: saved settings (local) and live per-relay state (needs the network).
  Map<String, dynamic> _relay = const {};
  Map<String, dynamic> _relayLive = const {};
  Map<String, dynamic> _metered = const {};
  StreamSubscription<Map<String, dynamic>>? _netSub;

  bool get _busy => _working;
  bool get _android =>
      Platform.isAndroid ||
      _runtime['os'] == 'android' ||
      _caps['os'] == 'android';
  bool get _tailnetRunning => _tailnet?['state'] == 'Running';
  bool get _wireguardRunning =>
      _wireguard?['configured'] == true &&
      (_wireguard?['running'] == true ||
          _wireguard?['state'] == 'Running' ||
          _map('wireguard')['process_running'] == true);
  Map<String, dynamic> get _directSession => _map('direct_link');
  String? _sessionLinkKind(Map<String, dynamic> session) {
    if (session['active'] != true) return null;
    final kind = session['kind'] as String?;
    if (kind == 'wifi_join') {
      return (session['saved'] as Map?)?['kind'] as String?;
    }
    return kind;
  }

  Map<String, dynamic> get _usb => _map('usb');
  bool get _wiredAdb =>
      _usb['usb_adb_connected'] == true || _caps['usb_adb_connected'] == true;
  bool get _usbCable => _wiredAdb || _usb['cable_plugged'] == true;
  bool get _usbReverse => _wiredAdb && _usb['usb_adb_reverse_active'] == true;
  String get _usbSerial {
    final serial = '${_usb['serial'] ?? _caps['usb_serial'] ?? ''}'.trim();
    return RegExp(r'^[A-Za-z0-9_-]+$').hasMatch(serial) ? serial : '';
  }

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    if (ConnectionsHub._snapshots[widget.core] case final cached?) {
      _availableNetworks = cached.networks;
      _caps = cached.caps;
      _settings = cached.settings;
      _rules = cached.rules;
      _relay = cached.relay;
      _relayLive = cached.relayLive;
      _metered = cached.metered;
    }
    if (ConnectionsHub._runtimeCache[widget.core] case final runtime?) {
      _applyRuntime(runtime);
    }
    _netSub = widget.core.networkEvents.listen((_) => unawaited(_load()));
    unawaited(_load());
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed) unawaited(_load());
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    unawaited(_netSub?.cancel());
    super.dispose();
  }

  void _applyRuntime(Map<String, dynamic> runtime) {
    _runtime = runtime;
    _tailnet = runtime['tailnet_status'] as Map?;
    _wireguard = runtime['wireguard_status'] as Map?;
  }

  void _saveSnapshot() {
    ConnectionsHub._snapshots[widget.core] = (
      networks: _availableNetworks,
      caps: _caps,
      settings: _settings,
      rules: _rules,
      relay: _relay,
      relayLive: _relayLive,
      metered: _metered,
    );
  }

  Future<void> _load() async {
    if (!mounted) return;
    final generation = ++_loadGeneration;
    final results = await Future.wait([
      widget.core.networks().catchError((_) => _availableNetworks),
      widget.core.platformCapabilities().catchError((_) => _caps),
      widget.core.runtimeStatus().catchError((_) => _runtime),
      widget.core.appSettings().catchError((_) => _settings),
      NetworkRules.load(widget.core).catchError((_) => _rules),
      widget.core
          .run(['metered', '--json'])
          .then((r) => r is Map ? Map<String, dynamic>.from(r) : _metered)
          .catchError((_) => _metered),
    ]);
    if (!mounted || generation != _loadGeneration) return;
    setState(() {
      _availableNetworks = results[0] as List<Map<String, dynamic>>;
      _caps = results[1] as Map<String, dynamic>;
      _applyRuntime(results[2] as Map<String, dynamic>);
      _settings = results[3] as Map<String, dynamic>;
      _rules = results[4] as NetworkRules;
      _metered = results[5] as Map<String, dynamic>;
    });
    ConnectionsHub.rememberRuntime(widget.core, _runtime);
    _saveSnapshot();
    unawaited(_loadRelay());
    unawaited(_loadPluginLinks());
  }

  /// The links that plugins add, with how they are.
  Future<void> _loadPluginLinks() async {
    final plugins = DeviceLinks.of(widget.core).plugins;
    var links = const <Map>[];
    if (plugins.isNotEmpty) {
      try {
        final reply = await widget.core.run(['links']) as Map;
        links = [
          for (final l in (reply['links'] as List).cast<Map>())
            if (plugins.containsKey(l['id'])) l,
        ];
      } catch (_) {
        return; // what is shown stays
      }
    }
    if (mounted) setState(() => _pluginLinks = links);
  }

  Future<void> _editFreeWiFi(List<String> args) async {
    if (_busy) return;
    setState(() {
      _working = true;
      _error = null;
    });
    try {
      final res = await widget.core.run(['metered', ...args]);
      if (!mounted) return;
      if (res is Map) {
        setState(() => _metered = Map<String, dynamic>.from(res));
        _saveSnapshot();
      }
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  Future<void> _promptAddFreeWiFi() async {
    final name = await showCoveyPrompt(
      context,
      title: 'Unmetered Wi-Fi',
      hintText: 'Exact Wi-Fi network name (SSID)',
      confirmLabel: 'Add',
    );
    if (!mounted || name == null || name.trim().isEmpty) return;
    await _editFreeWiFi(['add', name.trim()]);
  }

  Widget _unmeteredWiFiCard() {
    final freeWiFi = [
      for (final w in (_metered['free_wifi'] as List?) ?? const [])
        if ('$w'.trim().isNotEmpty) '$w'.trim(),
    ];
    final hasReading = _metered.isNotEmpty;
    final isFree = _metered['free'] == true;
    final ssid = '${_metered['ssid'] ?? ''}'.trim();
    final why = '${_metered['detail'] ?? ''}'.trim();
    final synced = hasAddon(widget.core, 'agents.host')
        ? ' The list syncs through the Agent Hub.'
        : '';
    final desc = freeWiFi.isEmpty
        ? '${why.isNotEmpty ? '$why · ' : ''}Android or the desktop decides whether this network is metered.$synced'
        : '${why.isNotEmpty ? '$why · ' : ''}Only listed Wi-Fi networks count as unmetered for agents, MCP and updates.$synced';
    return NetworkCard(
      key: const ValueKey('networks-unmetered-wifi-card'),
      icon: Icons.data_usage,
      title: 'Unmetered Wi-Fi',
      status: hasReading ? (isFree ? 'Unmetered' : 'Metered') : null,
      level: isFree ? TrafficLightLevel.green : TrafficLightLevel.amber,
      detail: desc,
      extra: Padding(
        padding: const EdgeInsets.only(top: 8),
        child: Wrap(
          spacing: 6,
          runSpacing: 4,
          children: [
            for (final name in freeWiFi)
              InputChip(
                key: ValueKey('networks-free-wifi-$name'),
                label: Text(name),
                visualDensity: VisualDensity.compact,
                onDeleted: _busy
                    ? null
                    : () => unawaited(_editFreeWiFi(['remove', name])),
              ),
            if (ssid.isNotEmpty && !freeWiFi.contains(ssid))
              ActionChip(
                key: const ValueKey('networks-free-wifi-current'),
                avatar: const Icon(Icons.add, size: 16),
                label: Text('$ssid (this one)'),
                visualDensity: VisualDensity.compact,
                onPressed: _busy
                    ? null
                    : () => unawaited(_editFreeWiFi(['add', ssid])),
              ),
            ActionChip(
              key: const ValueKey('networks-free-wifi-add'),
              avatar: const Icon(Icons.add, size: 16),
              label: const Text('Add'),
              visualDensity: VisualDensity.compact,
              onPressed: _busy ? null : () => unawaited(_promptAddFreeWiFi()),
            ),
          ],
        ),
      ),
    );
  }

  Future<void> _loadRelay() async {
    if (!DeviceLinks.of(widget.core).has('relay')) return;
    try {
      final settings = await widget.core.run(['relay', 'settings']);
      if (!mounted || settings is! Map) return;
      setState(() {
        _relay = Map<String, dynamic>.from(settings['settings'] as Map? ?? {});
      });
      _saveSnapshot();
      if (_relay['enabled'] != true) return;
      final status = await widget.core.run(['relay', 'status']);
      if (!mounted || status is! Map) return;
      final agent = status['agent'] as Map? ?? const {};
      setState(() {
        _relayLive = Map<String, dynamic>.from(agent['relays'] as Map? ?? {});
      });
      _saveSnapshot();
    } catch (_) {
      // Older cores or no relay command: the card shows Off.
    }
  }

  Widget _relayCard() {
    final allowed = _rules.allows('relay');
    final enabled = allowed && _relay['enabled'] == true;
    final relays = [
      for (final r in _relay['relays'] as List? ?? const [])
        if (r is Map && '${r['name'] ?? ''}'.isNotEmpty) '${r['name']}',
    ];
    final connected = relays.where((n) => _relayLive[n] == 'connected').length;
    final status = !allowed
        ? 'Not allowed'
        : !enabled
        ? 'Off'
        : relays.isEmpty
        ? 'No relay'
        : connected > 0
        ? 'Connected'
        : 'Connecting';
    return NetworkCard(
      key: const ValueKey('networks-relay'),
      icon: Icons.cloud_sync_outlined,
      title: 'Covey relay',
      status: status,
      level: !enabled || relays.isEmpty
          ? TrafficLightLevel.off
          : connected > 0
          ? TrafficLightLevel.green
          : TrafficLightLevel.amber,
      detail: !allowed
          ? 'Turned off in Network settings → Connection availability.'
          : !enabled
          ? 'Optional · reach devices over mobile data. Off keeps Covey local-only.'
          : relays.isEmpty
          ? 'Add a relay by host name or IP.'
          : '${relays.join(', ')} · $connected of ${relays.length} connected. Direct LAN routes are still preferred.',
      actions: [
        FilledButton.tonal(
          key: const ValueKey('networks-relay-manage'),
          onPressed: _busy
              ? null
              : () async {
                  await Navigator.push(
                    context,
                    MaterialPageRoute<void>(
                      builder: (_) => RelayScreen(core: widget.core),
                    ),
                  );
                  if (mounted) unawaited(_loadRelay());
                },
          child: const Text('Manage relays'),
        ),
      ],
    );
  }

  Future<void> _perform(Future<void> Function() action) async {
    if (_busy) return;
    setState(() => _working = true);
    try {
      await _navigate(action);
    } finally {
      if (mounted) setState(() => _working = false);
    }
  }

  Future<void> _navigate(Future<void> Function() action) async {
    setState(() => _error = null);
    try {
      await action();
    } catch (error) {
      if (mounted) setState(() => _error = plainError(error));
    } finally {
      await _load();
    }
  }

  Map<String, dynamic> _map(String key) {
    final value = _runtime[key];
    return value is Map ? Map<String, dynamic>.from(value) : {};
  }

  void _show(NetworkLayer view, {GlobalKey? anchor}) {
    setState(() => _view = view);
    if (anchor == null) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      final target = anchor.currentContext;
      if (mounted && _view == view && target != null) {
        Scrollable.ensureVisible(
          target,
          duration: const Duration(milliseconds: 180),
        );
      }
    });
  }

  Map<String, dynamic> _withDirectKind(Map<String, dynamic> network) {
    final session = _directSession;
    final sessionKind = _sessionLinkKind(session);
    final selected = widget.core.network;
    if (const {'hotspot', 'wifi_direct'}.contains(sessionKind) &&
        _sameLink(session, network)) {
      return {...network, 'kind': sessionKind};
    }
    if (_sameLink(selected, network) &&
        selected?['direct'] == true &&
        const {'hotspot', 'wifi_direct'}.contains(selected?['kind'])) {
      return {...network, 'kind': selected!['kind']};
    }
    return network;
  }

  List<Map<String, dynamic>> _directLinks(List<Map<String, dynamic>> networks) {
    final links = <Map<String, dynamic>>[];
    for (final raw in networks) {
      final link = _withDirectKind(raw);
      final kind = _LinkKind.of(link);
      if (kind == null ||
          !_rules.link(kind.directKind ?? kind.name) ||
          kind == _LinkKind.cellular ||
          link['connected'] == false ||
          (link['interface'] as String? ?? '').isEmpty ||
          (link['cidr'] as String? ?? '').isEmpty) {
        continue;
      }
      if (!links.any((other) => _sameLink(other, link))) links.add(link);
    }
    return links;
  }

  List<Map<String, dynamic>> _linksOfKind(_LinkKind kind) {
    final live = (_runtime['physical_networks'] as List? ?? const [])
        .whereType<Map>()
        .map((v) => Map<String, dynamic>.from(v));
    final result = <Map<String, dynamic>>[];
    for (final raw in [...live, ..._availableNetworks]) {
      final link = _withDirectKind(raw);
      if (_LinkKind.of(link) == kind &&
          link['connected'] != false &&
          !result.any((other) => _sameLink(other, link))) {
        result.add(link);
      }
    }
    return result;
  }

  Future<void> _bindLink(Map<String, dynamic> target) => _perform(() async {
    final available = _directLinks(await widget.core.networks());
    final current = available
        .where((link) => _sameLink(target, link))
        .firstOrNull;
    if (current == null) {
      throw StateError('That link changed. Choose a currently connected link.');
    }
    final kind = _LinkKind.of(current)!;
    await widget.core.useNetwork({
      ...current,
      if (kind.directKind case final direct?) ...{
        'kind': direct,
        'direct': true,
      },
    });
  });

  Future<void> _chooseDirectLink(_LinkKind kind) async {
    final links = _directLinks(_availableNetworks)
        .where((link) => _LinkKind.of(link) == kind);
    final active = widget.core.network;
    final picked = await showModalBottomSheet<Map<String, dynamic>>(
      context: context,
      useSafeArea: true,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (ctx) => ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(ctx).height * .65,
        ),
        child: SafeArea(
          top: false,
          child: ListView(
            shrinkWrap: true,
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
            children: [
              Text(
                'Listen on ${kind.label}',
                style: Theme.of(ctx).textTheme.titleLarge,
              ),
              const SizedBox(height: 8),
              Text(
                _android
                    ? 'Covey listens on a link by itself. Pick one to prefer it; changing it can interrupt direct connections.'
                    : 'This sets the local link for the app’s outbound direct connections.',
              ),
              const SizedBox(height: 8),
              for (final link in links)
                ListTile(
                  key: ValueKey("l4-direct-underlay-${link['interface']}"),
                  shape: RoundedRectangleBorder(
                    borderRadius: BorderRadius.circular(12),
                  ),
                  leading: Icon(_LinkKind.of(link)!.icon),
                  title: Text(_LinkKind.of(link)!.label),
                  subtitle: Text(_address(link)),
                  selected: _sameLink(active, link),
                  trailing: _sameLink(active, link)
                      ? const Icon(Icons.check)
                      : null,
                  onTap: () => Navigator.pop(ctx, link),
                ),
            ],
          ),
        ),
      ),
    );
    if (!mounted || picked == null || _sameLink(widget.core.network, picked)) {
      return;
    }
    await _bindLink(picked);
  }

  bool _canStart(_LinkKind kind) =>
      _rules.allows(kind.directKind!) &&
      _android &&
      _caps[kind == _LinkKind.hotspot ? 'hotspot_ap' : 'wifi_direct'] == true;

  Future<void> _stopDirect(String expectedKind) => _perform(() async {
    final session = await widget.core.activeDirectLink();
    if (session['active'] != true || session['kind'] != expectedKind) {
      throw StateError(
        'The direct link changed. Refresh its status and try again.',
      );
    }
    await widget.core.stopDirectLink(forget: true);
  });

  Future<void> _openSetup(String kind) =>
      _perform(() => widget.core.openConnectionSetup(kind));

  Future<void> _manageTailnet() => _navigate(
    () => Navigator.push<void>(
      context,
      MaterialPageRoute(builder: (_) => TailnetPanel(core: widget.core)),
    ),
  );

  Future<void> _importWireguard() => _navigate(() async {
    await showDialog<bool>(
      context: context,
      builder: (_) => _WireguardImportDialog(core: widget.core),
    );
  });

  Future<void> _removeWireguard() async {
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('Remove WireGuard configuration?'),
        content: const Text(
          'You will need the .conf file to set up this tunnel again.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('Remove'),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted) return;
    await _perform(() async {
      await widget.core.enableWireguard(false);
      await widget.core.run(['wireguard', 'remove-conf']);
    });
  }

  Future<({bool triggered, String? hostName, String? detail})>
  _triggerHostAdbReverseViaPeers(String usbSerial) async {
    final raw = await widget.core
        .run(['peers'])
        .timeout(const Duration(seconds: 2));
    if (raw is! List) return (triggered: false, hostName: null, detail: null);
    final payload = jsonEncode({'kind': 'adb_usb', 'serial': usbSerial});
    final transportPrefixes = <List<String>>[
      if (_directLinks(_availableNetworks)
          .any((link) => _sameLink(link, widget.core.network)))
        const <String>[],
      if (_tailnetRunning) const ['--transport', 'tailnet'],
      if (_wireguardRunning) const ['--transport', 'wireguard'],
    ];
    for (final peer in raw.whereType<Map>()) {
      final kind = '${peer['os'] ?? ''}'.toLowerCase();
      final id = '${peer['id'] ?? ''}';
      if (peer['status'] != 'paired' || kind != 'linux' || id.isEmpty) continue;
      for (final prefix in transportPrefixes) {
        try {
          final res = await widget.core
              .run([...prefix, 'prepare-link', id, '-'], input: payload)
              .timeout(const Duration(seconds: 6));
          if (res is! Map || res['ok'] != true) continue;
          return (
            triggered: true,
            hostName: '${peer['name'] ?? id}',
            detail: null,
          );
        } catch (_) {
          // The host may be offline or may have a different Android device attached.
        }
      }
    }
    return (
      triggered: false,
      hostName: null,
      detail: 'No reachable paired Linux host accepted this USB serial. Run the command on the attached computer.',
    );
  }

  Future<void> _openUsbAdbDialog() => _navigate(() async {
    String? result;
    bool checking = false;
    await showDialog<void>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, update) {
          final serial = _usbSerial;
          final command =
              'adb -s ${serial.isEmpty ? '<serial>' : serial} reverse tcp:18731 tcp:8731';
          return AlertDialog(
            key: const ValueKey('usb-adb-dialog'),
            title: const Text('USB ADB reverse'),
            content: SingleChildScrollView(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(_usbAdbStatus()),
                  const SizedBox(height: 12),
                  const Text(
                    'On the attached computer, check the phone with adb devices -l, then run:',
                  ),
                  ListTile(
                    contentPadding: EdgeInsets.zero,
                    title: SelectableText(
                      command,
                      style: const TextStyle(
                        fontFamily: 'monospace',
                        fontSize: 12,
                      ),
                    ),
                    trailing: IconButton(
                      tooltip: 'Copy adb reverse command',
                      icon: const Icon(Icons.copy),
                      onPressed: serial.isEmpty
                          ? null
                          : () =>
                                Clipboard.setData(ClipboardData(text: command)),
                    ),
                  ),
                  if (serial.isEmpty)
                    const Text(
                      'Replace <serial> with the serial shown by adb devices -l.',
                    ),
                  if (result != null) Text(result!),
                  if (checking) const LinearProgressIndicator(),
                ],
              ),
            ),
            actions: [
              if (_usb['adb_enabled'] != true && _caps['adb_enabled'] != true)
                TextButton(
                  onPressed: checking
                      ? null
                      : () async {
                          try {
                            await widget.core.openConnectionSetup('adb');
                          } catch (error) {
                            if (ctx.mounted) {
                              update(() => result = plainError(error));
                            }
                          }
                        },
                  child: const Text('Developer options'),
                ),
              TextButton(
                onPressed: checking ? null : () => Navigator.pop(ctx),
                child: const Text('Close'),
              ),
              if (!_usbReverse && _wiredAdb && serial.isNotEmpty)
                FilledButton(
                  key: const ValueKey('usb-adb-activate'),
                  onPressed: checking
                      ? null
                      : () async {
                          update(() {
                            result = null;
                            checking = true;
                          });
                          try {
                            await _load();
                            if (!ctx.mounted) return;
                            if (!_wiredAdb ||
                                _usbSerial != serial ||
                                _usbReverse) {
                              return;
                            }
                            final host = await _triggerHostAdbReverseViaPeers(
                              serial,
                            );
                            await _load();
                            if (!ctx.mounted) return;
                            result = host.triggered
                                ? 'Command accepted by ${host.hostName}. Check the paired device route to verify the agent.'
                                : host.detail;
                          } catch (error) {
                            result = plainError(error);
                          } finally {
                            if (ctx.mounted) update(() => checking = false);
                          }
                        },
                  child: const Text('Activate on paired host'),
                )
              else
                TextButton(
                  onPressed: checking
                      ? null
                      : () async {
                          await _load();
                          if (ctx.mounted) update(() {});
                        },
                  child: const Text('Check status'),
                ),
            ],
          );
        },
      ),
    );
  });

  String _usbAdbStatus() {
    if (_usbReverse) return 'Reverse listener detected on 127.0.0.1:18731';
    if (_wiredAdb) {
      return _android
          ? 'Wired ADB detected. The attached computer can start the reverse tunnel.'
          : 'Wired Android device detected. Choose its paired route.';
    }
    if (!_usbCable) {
      return 'Connect Android and the computer with a USB data cable.';
    }
    if (_usb['adb_enabled'] != true && _caps['adb_enabled'] != true) {
      return 'Enable USB debugging in Android Developer options.';
    }
    return 'Check the USB data cable and approve the debugging prompt on Android.';
  }

  String _linkStatus(_LinkKind kind, List<Map<String, dynamic>> links) {
    if (links.isEmpty) {
      return kind == _LinkKind.cellular ? 'Inactive' : 'Disconnected';
    }
    return links.map(_address).where((part) => part.isNotEmpty).join('\n');
  }

  List<Widget> _services() {
    final agent = _map('agent');
    final ssh = _map('ssh');
    final running = agent['running'] == true || agent['file_running'] == true;
    final agentSsh = _rules.allows('agent_ssh');
    final tailnetSsh = _settings['tsnet_ssh_enabled'] == true;
    final openssh = _settings['tsnet_openssh_enabled'] == true;
    final terminalReady = !_android || ssh['terminal_ready'] != false;
    final openSshReady = ssh['openssh_ready'] != false;
    final openSshAddress = ssh['openssh_address'] as String?;
    final openSshError = ssh['openssh_error'] as String?;
    Widget toggle(
      String id,
      String title,
      String detail,
      bool enabled,
      Future<void> Function(bool) apply,
    ) => SwitchListTile.adaptive(
      key: ValueKey('ssh-backend-$id'),
      contentPadding: EdgeInsets.zero,
      title: Text(title),
      subtitle: Text(detail),
      value: enabled,
      onChanged: _busy
          ? null
          : (value) => _perform(() async {
              if (!value) {
                setState(() => _working = false);
                final confirmed = await showDialog<bool>(
                  context: context,
                  builder: (context) => AlertDialog(
                    title: Text('Disable $title?'),
                    content: Text(
                      id == 'service'
                          ? 'Paired devices will disconnect from this one.'
                          : 'New incoming sessions will be blocked. Existing sessions using this backend may disconnect. Other SSH methods and file access remain available.',
                    ),
                    actions: [
                      TextButton(
                        onPressed: () => Navigator.pop(context),
                        child: const Text('Cancel'),
                      ),
                      FilledButton(
                        onPressed: () => Navigator.pop(context, true),
                        child: const Text('Disable'),
                      ),
                    ],
                  ),
                );
                if (confirmed != true) return;
                if (!mounted) return;
                setState(() => _working = true);
              }
              await apply(value);
            }),
    );
    return [
      NetworkCard(
        icon: Icons.memory_outlined,
        title: 'Covey agent',
        status: _settings['agent_enabled'] == false
            ? (running ? 'Stopping' : 'Off')
            : running
            ? 'Running'
            : 'Standby',
        level: running ? TrafficLightLevel.green : TrafficLightLevel.off,
        detail: '${agent['active_conns'] ?? 0} active connections',
        extra: _android
            ? Column(
                children: [
                  toggle(
                    'service',
                    'Agent service',
                    'Accept connections from paired devices',
                    _settings['agent_enabled'] != false,
                    (value) async {
                      await widget.core.appSettings(
                        update: {'agent_enabled': value},
                      );
                    },
                  ),
                  SwitchListTile.adaptive(
                    key: const ValueKey('agent-stay-online'),
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Stay online in the background'),
                    subtitle: const Text(
                      'Your devices can still reach this phone after you close Covey',
                    ),
                    value: _settings['stay_online_background'] != false,
                    onChanged: _busy
                        ? null
                        : (value) => _perform(() async {
                            await widget.core.appSettings(
                              update: {'stay_online_background': value},
                            );
                          }),
                  ),
                  if (_settings['stay_online_background'] != false &&
                      _settings['battery_unrestricted'] != true)
                    ListTile(
                      key: const ValueKey('battery-unrestricted'),
                      contentPadding: EdgeInsets.zero,
                      leading: const Icon(Icons.battery_alert_outlined),
                      title: const Text('Unrestricted battery use'),
                      subtitle: const Text(
                        'Recommended, so Android never pauses Covey',
                      ),
                      trailing: TextButton(
                        onPressed: _busy
                            ? null
                            : () => _perform(() async {
                                await LocalCore.channel.invokeMethod<bool>(
                                  'requestBatteryExemption',
                                );
                              }),
                        child: const Text('Allow'),
                      ),
                    ),
                ],
              )
            : null,
        actions: [
          if (_android || Platform.isLinux)
            OutlinedButton(
              key: const ValueKey('connections-restart-agent'),
              onPressed: _busy
                  ? null
                  : () async {
                      final ok = await showCoveyConfirm(
                        context,
                        title: 'Restart covey-agent?',
                        message: 'Paired devices and active transfers will briefly disconnect while covey-agent restarts.',
                        confirmLabel: 'Restart',
                      );
                      if (ok && mounted) {
                        await _perform(widget.core.restartAgent);
                      }
                    },
              child: const Text('Restart agent'),
            ),
        ],
      ),
      // Without its add-on a service does not run here, so it has nothing to set up.
      if (hasAddon(widget.core, 'terminal'))
        NetworkCard(
          key: const ValueKey('network-ssh-service'),
          icon: Icons.terminal,
          title: 'SSH',
          detail: 'Incoming SSH to this device',
          extra: Column(
            children: [
              toggle(
                'agent',
                'Agent SSH',
                agentSsh
                    ? !terminalReady
                          ? 'Terminal setup required'
                          : _settings['agent_enabled'] == false
                          ? 'Turn on the Agent service to accept sessions'
                          : '${running ? 'Available through Agent' : 'Waiting for Agent'} · ${agent['active_ssh'] ?? ssh['agent_ssh_conns'] ?? 0} sessions'
                    : 'Off · Agent files and sharing stay available',
                agentSsh,
                (value) => NetworkRules.save(widget.core, 'agent_ssh', value),
              ),
              if (_android && hasAddon(widget.core, 'tailnet'))
                toggle(
                  'tailnet',
                  'Tailscale SSH',
                  tailnetSsh
                      ? !terminalReady
                            ? 'Terminal setup required'
                            : !_rules.allows('tailnet')
                            ? 'Tailscale is off in Network settings → Connection availability'
                            : '${_tailnetRunning ? 'Tailnet port 22' : 'Sign in to Tailscale first'} · ${_tailnet?['active_ssh_conns'] ?? 0} sessions'
                      : 'Off · Tailscale transport stays available',
                  tailnetSsh,
                  (value) async {
                    await widget.core.appSettings(
                      update: {'tsnet_ssh_enabled': value},
                    );
                  },
                ),
              SshNameSettings(core: widget.core),
              if (!terminalReady)
                TextButton(
                  onPressed: _busy
                      ? null
                      : () => _perform(
                          () =>
                              widget.core.openConnectionSetup('terminal-setup'),
                        ),
                  child: const Text('Set up Terminal for incoming SSH'),
                ),
              if (_android)
                toggle(
                  'openssh',
                  'Termux OpenSSH',
                  openssh
                      ? openSshError ??
                            (openSshAddress == null
                                ? 'Waiting for the selected LAN link'
                                : 'Listening on $openSshAddress:8022 · Key auth only')
                      : 'Off · key-based, on the selected LAN link',
                  openssh,
                  (value) async {
                    if (value && !openSshReady) {
                      await widget.core.openConnectionSetup('terminal-openssh');
                    }
                    await widget.core.appSettings(
                      update: {'tsnet_openssh_enabled': value},
                    );
                  },
                ),
              if (!_android)
                const ListTile(
                  contentPadding: EdgeInsets.zero,
                  title: Text('System OpenSSH'),
                  subtitle: Text(
                    'Manage the existing SSH service in system settings.',
                  ),
                ),
            ],
          ),
        ),
      if (hasAddon(widget.core, 'desktop'))
        NetworkCard(
          key: const ValueKey('network-screen-sharing'),
          icon: Icons.screen_share_outlined,
          title: 'Screen sharing',
          detail: 'Remote desktop to this device',
          extra: DesktopHostSettings(
            contentPadding: EdgeInsets.zero,
            core: widget.core,
          ),
        ),
    ];
  }

  List<Widget> _transports() {
    final agent = _map('agent');
    final linkDetails = _map('link_details');
    final selected = widget.core.network;
    final live = _directLinks(_availableNetworks)
        .where((link) => _sameLink(link, selected))
        .firstOrNull;
    final liveKind = live == null ? null : _LinkKind.of(live);
    // Android reports the listener's network; the Linux agent writes its
    // interface and CIDR to its status file.
    final receiverNetwork = agent['network'] is Map
        ? Map<String, dynamic>.from(agent['network'] as Map)
        : '${agent['interface'] ?? ''}'.isNotEmpty
        ? <String, dynamic>{
            'interface': agent['interface'],
            'cidr': agent['cidr'],
          }
        : null;
    final listenerUp =
        _sameLink(live, receiverNetwork) &&
        (agent['state'] ?? widget.listenerState) == 'active';
    // A selected link whose kind is switched off in Network settings.
    final selectedKind = selected == null
        ? null
        : _LinkKind.of(_withDirectKind(selected));
    final selectedBlocked =
        live == null &&
        selectedKind != null &&
        !_rules.link(selectedKind.directKind ?? selectedKind.name);
    final tsState = switch (_tailnet?['state']) {
      'Running' => 'Running',
      'NeedsLogin' => 'Sign-in needed',
      'NeedsMachineAuth' => 'Approval needed',
      'Starting' => 'Starting',
      'Stopped' => 'Stopped',
      _ => 'Unavailable',
    };
    final hostname = '${_tailnet?['hostname'] ?? ''}';
    final tsIp = (_tailnet?['ips'] as List?)?.firstOrNull;
    final wgConfigured = _wireguard?['configured'] == true;
    final wgRunning = _wireguardRunning;
    final wgIp = '${_wireguard?['local_tunnel_ip'] ?? ''}';
    final wgBackend = '${_wireguard?['backend'] ?? ''}';
    final wgAllowed = (_wireguard?['scoped_allowed_ips'] as List? ?? const [])
        .join(', ');
    return [
      if (_rules.allows('direct'))
        NetworkCard(
          key: const ValueKey('networks-direct-tls'),
          icon: Icons.lan_outlined,
          title: 'Direct TCP',
          status: listenerUp
              ? 'Listening'
              : live != null
              ? 'Link selected'
              : 'Needs link',
          level: listenerUp ? TrafficLightLevel.green : TrafficLightLevel.amber,
          detail: live == null
              ? selected == null
                    ? 'TCP with mutual TLS. Bind a local interface under Links.'
                    : selectedBlocked
                    ? '${selectedKind.label} is off in Network settings → Connection availability. Choose another link under Links.'
                    : 'The local interface is unavailable. Check Links.'
              : [
                  '${liveKind!.label} · ${_address(live)}',
                  if ('${linkDetails['wifi_standard'] ?? ''}'.isNotEmpty)
                    '${linkDetails['wifi_standard']}',
                  if ('${linkDetails['band'] ?? ''}'.isNotEmpty)
                    '${linkDetails['band']}',
                  if ((linkDetails['channel'] as num? ?? 0) > 0)
                    'Ch ${linkDetails['channel']}',
                ].join(' · '),
        ),
      if (_rules.allows('tailnet') || _tailnetRunning)
        NetworkCard(
          key: const ValueKey('connections-tailscale'),
          icon: Icons.vpn_lock_outlined,
          title: 'Tailscale',
          status: tsState,
          level: _tailnetRunning
              ? TrafficLightLevel.green
              : TrafficLightLevel.off,
          detail: [
            if (hostname.isNotEmpty || tsIp != null)
              [if (hostname.isNotEmpty) hostname, ?tsIp].join(' · '),
            if (_android)
              'Uses Android’s default internet link when available. Check Direct or Relay under the paired device.'
            else
              'Uses system routing. Check Direct or Relay under the paired device.',
          ].join('\n'),
          actions: [
            FilledButton.tonal(
              onPressed: _busy ? null : _manageTailnet,
              child: const Text('Manage Tailscale'),
            ),
          ],
        ),
      if (_rules.allows('wireguard') || wgConfigured)
        NetworkCard(
          icon: Icons.vpn_key_outlined,
          title: 'WireGuard',
          status: wgRunning
              ? 'Running'
              : wgConfigured
              ? 'Configured'
              : 'Setup needed',
          level: wgRunning
              ? TrafficLightLevel.green
              : wgConfigured
              ? TrafficLightLevel.amber
              : TrafficLightLevel.off,
          detail: wgConfigured
              ? [
                  if (wgBackend.isNotEmpty) wgBackend,
                  if (wgIp.isNotEmpty) wgIp,
                  if (wgAllowed.isNotEmpty) 'Tunnel routes: $wgAllowed',
                  if (_wireguard?['default_route_stripped'] == true)
                    'Default routes stripped from this app-scoped tunnel.',
                  _android
                      ? 'Uses the shared LAN selection. Android may keep Wi-Fi for the tunnel while hosting a direct link.'
                      : 'The system routes traffic to the WireGuard endpoint.',
                ].join('\n')
              : 'Import a configuration for Covey tunnel routes.',
          actions: [
            FilledButton.tonal(
              onPressed: _busy ? null : _importWireguard,
              child: Text(wgConfigured ? 'Replace .conf' : 'Import .conf'),
            ),
            if (wgConfigured) ...[
              TextButton(
                onPressed: _busy ? null : _removeWireguard,
                child: const Text('Remove'),
              ),
            ],
          ],
        ),
      if (_rules.allows('relay') || _relay['enabled'] == true) _relayCard(),
      if (_rules.allows('adb') && _usbCable)
        NetworkCard(
          icon: Icons.developer_mode,
          title: 'USB ADB reverse',
          status: _usbReverse
              ? 'Listener detected'
              : _wiredAdb
              ? 'Wired ADB'
              : 'Needs USB',
          level: _usbReverse
              ? TrafficLightLevel.green
              : TrafficLightLevel.amber,
          detail: _usbAdbStatus(),
          actions: [
            if (_android)
              FilledButton.tonal(
                key: const ValueKey('usb-adb-start'),
                onPressed: _busy ? null : _openUsbAdbDialog,
                child: Text(_usbReverse ? 'Tunnel details' : 'USB setup'),
              ),
            TextButton.icon(
              onPressed: () => _show(NetworkLayer.links, anchor: _usbLink),
              icon: const Icon(Icons.arrow_downward),
              label: const Text('USB cable'),
            ),
          ],
        ),
      for (final link in _pluginLinks)
        NetworkCard(
          key: ValueKey('connections-link-${link['id']}'),
          icon: Icons.cable_outlined,
          title: '${link['name']}',
          status: link['state'] == 'running' ? 'Running' : 'Not running',
          level: link['state'] == 'running'
              ? TrafficLightLevel.green
              : TrafficLightLevel.off,
          detail: '${link['error'] ?? link['detail'] ?? ''}',
        ),
      ListTile(
        key: const ValueKey('connections-add'),
        contentPadding: const EdgeInsets.symmetric(horizontal: 4),
        leading: const Icon(Icons.add_link),
        title: const Text('More ways to connect'),
        subtitle: const Text('Relay, Tailscale, WireGuard and plugins'),
        trailing: const Icon(Icons.chevron_right),
        onTap: () async {
          await openAddons(context, widget.core, links: true);
          if (mounted) unawaited(_load());
        },
      ),
    ];
  }

  Widget? _bindAction(_LinkKind kind) {
    final available = _directLinks(_availableNetworks).any(
      (link) =>
          _LinkKind.of(link) == kind && !_sameLink(link, widget.core.network),
    );
    if (!available ||
        !_rules.link(kind.directKind ?? kind.name) ||
        !_rules.allows('direct')) {
      return null;
    }
    return TextButton(
      key: ValueKey('bind-local-link-${kind.name}'),
      onPressed: _busy ? null : () => _chooseDirectLink(kind),
      child: const Text('Listen here'),
    );
  }

  String _formatCheckedAge(dynamic ts) {
    final sec = (ts as num?)?.toInt() ?? 0;
    if (sec <= 0) return '';
    final delta = ((DateTime.now().millisecondsSinceEpoch ~/ 1000) - sec).clamp(
      0,
      86400 * 365,
    );
    if (delta < 60) return 'Checked just now';
    if (delta < 3600) return 'Checked ${delta ~/ 60}m ago';
    return 'Checked ${delta ~/ 3600}h ago';
  }

  List<Widget> _links() {
    final wifi = _linksOfKind(_LinkKind.wifi);
    final ethernet = _linksOfKind(_LinkKind.ethernet);
    final usbNetwork = _linksOfKind(_LinkKind.usbNetwork);
    final cellular = _linksOfKind(_LinkKind.cellular);
    final session = _directSession;
    final capFreshness = _formatCheckedAge(_caps['checked_at_utc']);
    return [
      if (_caps.isEmpty && _runtime.isEmpty)
        NetworkCard(
          icon: Icons.help_outline,
          title: 'Local link support unknown',
          detail: 'Hardware capabilities have not been checked yet.',
          actions: [
            TextButton(
              onPressed: _busy ? null : _load,
              child: const Text('Check support'),
            ),
          ],
        ),
      if (capFreshness.isNotEmpty)
        Padding(
          padding: const EdgeInsets.only(bottom: 8),
          child: Text(
            capFreshness,
            style: Theme.of(context).textTheme.bodySmall,
          ),
        ),
      if (wifi.isNotEmpty ||
          _caps['wifi'] == true ||
          _caps['hotspot_sta'] == true)
        NetworkCard(
          icon: _LinkKind.wifi.icon,
          title: _LinkKind.wifi.label,
          detail:
              _linkStatus(_LinkKind.wifi, wifi) +
              (_android ? '' : '\nChange Wi-Fi in desktop network settings.'),
          actions: [
            if (_android)
              FilledButton.tonal(
                onPressed: _busy ? null : () => _openSetup('wifi'),
                child: const Text('Wi-Fi settings'),
              ),
            ?_bindAction(_LinkKind.wifi),
          ],
        ),
      _unmeteredWiFiCard(),
      if (ethernet.isNotEmpty)
        NetworkCard(
          icon: _LinkKind.ethernet.icon,
          title: _LinkKind.ethernet.label,
          detail: _linkStatus(_LinkKind.ethernet, ethernet),
          actions: [?_bindAction(_LinkKind.ethernet)],
        ),
      if (session['active'] == true &&
          session['kind'] == 'wifi_join' &&
          !const {'hotspot', 'wifi_direct'}.contains(_sessionLinkKind(session)))
        NetworkCard(
          icon: Icons.wifi,
          title: 'Joined direct link',
          detail: _address(session),
          actions: [
            TextButton(
              onPressed: _busy ? null : () => _stopDirect('wifi_join'),
              child: const Text('Disconnect'),
            ),
          ],
        ),
      for (final kind in [_LinkKind.hotspot, _LinkKind.wifiDirect])
        if (_canStart(kind) ||
            _linksOfKind(kind).isNotEmpty ||
            _sessionLinkKind(session) == kind.directKind)
          NetworkCard(
            icon: kind.icon,
            title: kind.label,
            detail: [
              _linkStatus(kind, _linksOfKind(kind)),
              'Start a link with a paired device from its Connections tab.',
            ].join('\n'),
            actions: [
              ?_bindAction(kind),
              if (_sessionLinkKind(session) == kind.directKind)
                TextButton(
                  key: ValueKey('direct-stop-${kind.directKind}'),
                  onPressed: _busy
                      ? null
                      : () => _stopDirect(
                          session['kind'] as String? ?? kind.directKind!,
                        ),
                  // A joined peer network is left, not stopped.
                  child: Text(
                    session['kind'] == 'wifi_join'
                        ? 'Disconnect'
                        : 'Stop ${kind.label}',
                  ),
                ),
            ],
          ),
      if (_usbCable || usbNetwork.isNotEmpty)
        KeyedSubtree(
          key: _usbLink,
          child: NetworkCard(
            icon: Icons.usb,
            title: 'USB cable',
            detail: [
              if (usbNetwork.isNotEmpty)
                'USB networking · ${_linkStatus(_LinkKind.usbNetwork, usbNetwork)}',
              if (_wiredAdb)
                'Wired ADB detected'
              else if (_usbCable)
                'Cable detected · Check data and debugging'
              else if (usbNetwork.isEmpty)
                'Disconnected',
            ].join('\n'),
            actions: [
              ?_bindAction(_LinkKind.usbNetwork),
              if (_android)
                TextButton(
                  key: const ValueKey('usb-cable-setup'),
                  onPressed: _busy ? null : _openUsbAdbDialog,
                  child: const Text('USB ADB setup'),
                ),
            ],
          ),
        ),
      if (cellular.isNotEmpty || _caps['cellular'] == true)
        NetworkCard(
          icon: _LinkKind.cellular.icon,
          title: _LinkKind.cellular.label,
          detail: [
            _linkStatus(_LinkKind.cellular, cellular),
            if (_android) 'Managed in Android network settings.',
          ].join('\n'),
          actions: [
            if (_android)
              TextButton(
                onPressed: _busy ? null : () => _openSetup('cellular'),
                child: const Text('Mobile network settings'),
              ),
          ],
        ),
    ];
  }

  Future<void> _openNetworkSettings() => _navigate(
    () => Navigator.push<void>(
      context,
      MaterialPageRoute(
        builder: (_) => NetworkSetupSettings(core: widget.core),
      ),
    ),
  );

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('Networks'),
        actions: [
          IconButton(
            key: const ValueKey('open-live-traffic'),
            onPressed: () => Navigator.push<void>(
              context,
              MaterialPageRoute(
                builder: (_) => TrafficDetails(core: widget.core),
              ),
            ),
            tooltip: 'Live traffic',
            icon: const Icon(Icons.swap_vert_circle_outlined),
          ),
          IconButton(
            key: const ValueKey('network-settings-button'),
            onPressed: _busy ? null : _openNetworkSettings,
            tooltip: 'Network settings',
            icon: const Icon(Icons.settings_outlined),
          ),
          IconButton(
            onPressed: _busy ? null : _load,
            icon: const Icon(Icons.refresh),
            tooltip: 'Refresh networks',
          ),
        ],
      ),
      body: SafeArea(
        top: false,
        child: Column(
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
              child: SegmentedButton<NetworkLayer>(
                showSelectedIcon: false,
                segments: [
                  for (final view in NetworkLayer.values)
                    ButtonSegment(
                      value: view,
                      label: Text(
                        view.label,
                        key: ValueKey('networks-${view.name}'),
                      ),
                    ),
                ],
                selected: {_view},
                onSelectionChanged: (selection) => _show(selection.single),
              ),
            ),
            SizedBox(
              height: 3,
              child: _busy ? const LinearProgressIndicator() : null,
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(12, 5, 12, 4),
              child: Text(
                _view.description,
                style: Theme.of(context).textTheme.labelLarge,
                textAlign: TextAlign.center,
              ),
            ),
            if (_error case final error?)
              MaterialBanner(
                content: SelectableText(error),
                actions: [
                  TextButton(
                    onPressed: () => setState(() => _error = null),
                    child: const Text('Dismiss'),
                  ),
                ],
              ),
            Expanded(
              child: RefreshIndicator(
                onRefresh: _load,
                child: SingleChildScrollView(
                  key: ValueKey('networks-content-${_view.name}'),
                  physics: const AlwaysScrollableScrollPhysics(),
                  padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
                  child: Center(
                    child: ConstrainedBox(
                      constraints: const BoxConstraints(maxWidth: 720),
                      child: Column(
                        key: const ValueKey('networks-hub'),
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [
                          ...switch (_view) {
                            NetworkLayer.services => _services(),
                            NetworkLayer.transports => _transports(),
                            NetworkLayer.links => _links(),
                          },
                        ],
                      ),
                    ),
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _WireguardImportDialog extends StatefulWidget {
  const _WireguardImportDialog({required this.core});
  final CoreBridge core;

  @override
  State<_WireguardImportDialog> createState() => _WireguardImportDialogState();
}

class _WireguardImportDialogState extends State<_WireguardImportDialog> {
  final confCtrl = TextEditingController();
  final pathCtrl = TextEditingController();
  String? dialogErr;
  bool importing = false;

  @override
  void dispose() {
    confCtrl.dispose();
    pathCtrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('Import WireGuard .conf'),
    content: SizedBox(
      width: 460,
      child: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            const Text(
              'Imports your server .conf purely for internal Covey tunnel connections. Default routes (0.0.0.0/0, ::/0) and DNS overrides are stripped so general mobile traffic never routes through WireGuard.',
              style: TextStyle(fontSize: 12),
            ),
            const SizedBox(height: 12),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                OutlinedButton.icon(
                  onPressed: importing
                      ? null
                      : () async {
                          try {
                            final picked = await widget.core.pickConfText();
                            if (picked != null && picked.trim().isNotEmpty) {
                              setState(() {
                                confCtrl.text = picked;
                                dialogErr = null;
                              });
                            }
                          } catch (e) {
                            setState(() => dialogErr = plainError(e));
                          }
                        },
                  icon: const Icon(Icons.file_open_outlined),
                  label: const Text('Choose .conf file'),
                ),
              ],
            ),
            if (!Platform.isAndroid) ...[
              const SizedBox(height: 8),
              Row(
                children: [
                  Expanded(
                    child: TextField(
                      controller: pathCtrl,
                      decoration: const InputDecoration(
                        labelText: 'Or .conf file path',
                        hintText: '/path/to/wg0.conf',
                      ),
                    ),
                  ),
                  const SizedBox(width: 8),
                  TextButton(
                    onPressed: importing
                        ? null
                        : () async {
                            final p = pathCtrl.text.trim();
                            if (p.isEmpty) return;
                            try {
                              final text = await File(p).readAsString();
                              setState(() {
                                confCtrl.text = text;
                                dialogErr = null;
                              });
                            } catch (e) {
                              setState(() => dialogErr = plainError(e));
                            }
                          },
                    child: const Text('Load'),
                  ),
                ],
              ),
            ],
            const SizedBox(height: 10),
            EnterSubmitField(
              controller: confCtrl,
              onSubmit: () {
                if (importing) return;
                final raw = confCtrl.text.trim();
                if (raw.isEmpty) {
                  setState(
                    () => dialogErr = 'Choose or paste a WireGuard .conf file.',
                  );
                  return;
                }
                setState(() {
                  importing = true;
                  dialogErr = null;
                });
                unawaited(
                  widget.core
                      .run(['wireguard', 'import-conf', '-'], input: raw)
                      .then((_) => widget.core.enableWireguard(true))
                      .then((_) {
                        if (mounted) Navigator.pop(this.context, true);
                      })
                      .catchError((Object e) {
                        setState(() {
                          importing = false;
                          dialogErr = plainError(e);
                        });
                      }),
                );
              },
              builder: (context, focusNode) => TextField(
                controller: confCtrl,
                focusNode: focusNode,
                maxLines: 8,
                textInputAction: TextInputAction.newline,
                decoration: const InputDecoration(
                  labelText: 'WireGuard .conf contents',
                  hintText: '[Interface]\nPrivateKey = ...\nAddress = 10.x.x.x/24\n\n[Peer]\nPublicKey = ...\nEndpoint = dubai.example:51820\nAllowedIPs = 10.x.x.0/24',
                  alignLabelWithHint: true,
                  border: OutlineInputBorder(),
                ),
              ),
            ),
            if (dialogErr != null) ...[
              const SizedBox(height: 8),
              Text(
                dialogErr!,
                style: TextStyle(
                  color: Theme.of(context).colorScheme.error,
                  fontSize: 12,
                ),
              ),
            ],
          ],
        ),
      ),
    ),
    actions: [
      TextButton(
        onPressed: importing ? null : () => Navigator.pop(context, false),
        child: const Text('Cancel'),
      ),
      FilledButton(
        onPressed: importing
            ? null
            : () async {
                final raw = confCtrl.text.trim();
                if (raw.isEmpty) {
                  setState(
                    () => dialogErr = 'Choose or paste a WireGuard .conf file.',
                  );
                  return;
                }
                setState(() {
                  importing = true;
                  dialogErr = null;
                });
                try {
                  await widget.core.run([
                    'wireguard',
                    'import-conf',
                    '-',
                  ], input: raw);
                  await widget.core.enableWireguard(true);
                  if (mounted) {
                    Navigator.pop(this.context, true);
                  }
                } catch (e) {
                  setState(() {
                    importing = false;
                    dialogErr = plainError(e);
                  });
                }
              },
        child: Text(importing ? 'Importing…' : 'Import'),
      ),
    ],
  );
}
