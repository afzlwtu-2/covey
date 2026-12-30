// Configures Covey's managed shell and agent traffic and shows the active platform backend.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart' show EnterSubmitField;
import 'terminal_traffic.dart';
import 'traffic_light.dart';

class ProcessNetworkScreen extends StatefulWidget {
  const ProcessNetworkScreen({super.key, required this.core});

  final CoreBridge core;

  @override
  State<ProcessNetworkScreen> createState() => _ProcessNetworkScreenState();
}

class _ProcessNetworkScreenState extends State<ProcessNetworkScreen> {
  final _blocked = TextEditingController();
  static final _cached = Expando<Map<String, dynamic>>();
  Map<String, dynamic> _previous = const {};
  Map<dynamic, dynamic> _android = const {};
  List<dynamic> _sessions = const [];
  final _rates = TerminalRates();
  List<TerminalProgram> _activePrograms = const [];
  Timer? _pollTimer;
  bool _loaded = false;
  bool _saving = false;
  bool _proxy = false;
  bool _proxyAvailable = false;
  int _blockedCount = 0;
  String _mode = 'off';
  String? _error;

  String get _platform => Platform.isAndroid ? 'android' : 'linux';

  @override
  void initState() {
    super.initState();
    if (_cached[widget.core] case final cached?) _populate(cached);
    unawaited(_load());
    _pollTimer = Timer.periodic(
      const Duration(seconds: 3),
      (_) => unawaited(_loadTrafficOnly()),
    );
  }

  @override
  void dispose() {
    _pollTimer?.cancel();
    _blocked.dispose();
    super.dispose();
  }

  Future<Map> _readProcesses() async {
    final core = widget.core;
    if (Platform.isAndroid) {
      return core is LocalCore ? await core.trafficConnections() : const {};
    }
    final r = await core.run(['netstats', 'processes']);
    return r is Map ? r : const {};
  }

  Future<void> _loadTrafficOnly() async {
    if (!mounted || _saving) return;
    try {
      final listing = await _readProcesses();
      if (!mounted) return;
      setState(() {
        _activePrograms = _rates.update(
          listing,
          DateTime.now(),
          includeApp: true,
        );
      });
    } catch (_) {}
  }

  void _populate(Map state) {
    _previous = Map<String, dynamic>.from(state['policy'] as Map);
    _mode = '${_previous[_platform] ?? 'off'}';
    _proxy = _previous['proxy'] == true;
    _proxyAvailable = state['proxy_available'] == true;
    final vpn = state['vpn'] is Map ? state['vpn'] as Map : const {};
    _blockedCount =
        ((vpn['blocked_connections'] as num?)?.toInt() ?? 0) +
        ((state['proxy_blocked'] as num?)?.toInt() ?? 0);
    _blocked.text = (_previous['deny'] as List? ?? const []).join('\n');
    _sessions = state['sessions'] as List? ?? const [];
    _loaded = true;
  }

  Future<void> _load() async {
    try {
      final raw = await widget.core.run(['network-process', 'status']);
      final state = Map<String, dynamic>.from(raw as Map);
      final android = await _androidStatus();
      final listing = await _readProcesses().catchError(
        (_) => const <String, dynamic>{},
      );
      if (!mounted) return;
      _cached[widget.core] = state;
      setState(() {
        if (!_loaded) {
          _populate(state);
        } else {
          _sessions = state['sessions'] as List? ?? const [];
          _proxyAvailable = state['proxy_available'] == true;
          final vpn = state['vpn'] is Map ? state['vpn'] as Map : const {};
          _blockedCount =
              ((vpn['blocked_connections'] as num?)?.toInt() ?? 0) +
              ((state['proxy_blocked'] as num?)?.toInt() ?? 0);
        }
        _android = android;
        _activePrograms = _rates.update(
          listing,
          DateTime.now(),
          includeApp: true,
        );
      });
    } catch (_) {
      if (mounted) {
        setState(() => _error = 'Could not read the network policy.');
      }
    }
  }

  Future<Map<dynamic, dynamic>> _androidStatus() async => Platform.isAndroid
      ? await LocalCore.channel.invokeMapMethod('processGatewayStatus') ?? {}
      : const {};

  Future<bool> _setAndroid(String backend, bool enabled) async {
    // The VPN runs in the WireGuard helper, which is a package of its own.
    if (enabled && backend == 'vpn') {
      await widget.core.run(['packages', 'ensure', 'wireguard']);
    }
    return await LocalCore.channel.invokeMethod<bool>(
          backend == 'vpn' ? 'processGatewayVpn' : 'processGatewayRoot',
          {'enabled': enabled},
        ) ??
        false;
  }

  Future<Map<dynamic, dynamic>> _waitForAndroid(
    String backend,
    bool active,
  ) async {
    var status = await _androidStatus();
    for (var i = 0; i < 12 && (status[backend] == true) != active; i++) {
      if (active && status['error'] != null) break;
      await Future<void>.delayed(const Duration(milliseconds: 300));
      status = await _androidStatus();
    }
    return status;
  }

  Future<void> _saveConfig(Map values) => widget.core.run([
    'network-process',
    'config',
    '-',
  ], input: jsonEncode(values));

  Future<void> _save() async {
    final previous = _previous;
    final next = <String, dynamic>{
      ...previous,
      _platform: _mode,
      'proxy': _proxy,
      'deny': _blocked.text
          .split(RegExp(r'[\s,]+'))
          .where((entry) => entry.isNotEmpty)
          .toList(),
    };
    setState(() {
      _saving = true;
      _error = null;
    });
    String? stopped;
    var wrote = false;
    try {
      final status = await _androidStatus();
      await _saveConfig(next);
      wrote = true;
      if (Platform.isAndroid) {
        for (final backend in ['vpn', 'root']) {
          if (backend != _mode && status[backend] == true) {
            await _setAndroid(backend, false);
            final after = await _waitForAndroid(backend, false);
            if (after[backend] == true) {
              throw PlatformException(
                code: 'stop',
                message: 'The active gateway could not be stopped.',
              );
            }
            stopped = backend;
          }
        }
        if (_mode != 'off' && (_mode == 'root' || status[_mode] != true)) {
          if (!await _setAndroid(_mode, true)) {
            throw PlatformException(
              code: 'cancelled',
              message: 'Android VPN permission was declined.',
            );
          }
          final after = await _waitForAndroid(_mode, true);
          if (after[_mode] != true) {
            throw PlatformException(
              code: 'start',
              message:
                  after['error'] as String? ??
                  'The selected gateway could not start.',
            );
          }
        }
      }
      _previous = next;
      _cached[widget.core] = {'policy': next, 'sessions': _sessions};
      final refreshed = await _androidStatus();
      if (mounted) setState(() => _android = refreshed);
    } catch (e) {
      String error = e is PlatformException
          ? e.message ?? 'Could not apply the network changes.'
          : 'Could not save the policy. Check that each blocked network is a CIDR.';
      if (wrote) {
        try {
          await _saveConfig(previous);
          if (stopped != null) await _setAndroid(stopped, true);
        } catch (_) {
          error =
              'Could not restore the previous gateway. Check the active mode.';
        }
      }
      if (mounted) setState(() => _error = error);
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final modes = Platform.isAndroid
        ? const {'off': 'Off', 'vpn': 'Covey VPN', 'root': 'Root firewall'}
        : const {
            'off': 'Off',
            'observe': 'Monitor sessions',
            'filter': 'Filter sessions',
          };
    final applied = Platform.isAndroid
        ? [
            _android['vpn'] == true
                ? 'Covey VPN active'
                : _android['root'] == true
                ? 'Root firewall active'
                : _proxyAvailable
                ? 'Process proxy active'
                : 'Gateway off',
            if (_blockedCount > 0) '$_blockedCount blocked',
          ].join(' · ')
        : [
            '${_sessions.length} managed session${_sessions.length == 1 ? '' : 's'}',
            if (_proxyAvailable) 'local proxy active',
            if (_blockedCount > 0) '$_blockedCount blocked',
          ].join(' · ');
    return Scaffold(
      appBar: AppBar(title: const Text('Process network')),
      body: ListView(
        padding: const EdgeInsets.all(16),
        children: [
          if (_loaded) ...[
            Text(applied, style: Theme.of(context).textTheme.titleMedium),
            const SizedBox(height: 12),
            DropdownButtonFormField<String>(
              key: const ValueKey('process-network-mode'),
              initialValue: _mode,
              decoration: const InputDecoration(labelText: 'Traffic control'),
              items: [
                for (final mode in modes.entries)
                  DropdownMenuItem(value: mode.key, child: Text(mode.value)),
              ],
              onChanged: _saving
                  ? null
                  : (mode) => setState(() => _mode = mode!),
            ),
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 12),
              child: Text(
                Platform.isAndroid
                    ? 'Covey VPN uses Android’s VPN slot for Covey and Termux only. Root firewall uses the app’s UID and leaves the VPN slot free.'
                    : 'New Covey agent and terminal sessions get their own systemd scope. Filtering needs the system firewall to allow Covey to add a scoped rule.',
              ),
            ),
            EnterSubmitField(
              controller: _blocked,
              onSubmit: () {
                if (!_saving) unawaited(_save());
              },
              builder: (context, focusNode) => TextField(
                key: const ValueKey('process-network-blocked'),
                controller: _blocked,
                focusNode: focusNode,
                enabled: !_saving,
                minLines: 2,
                maxLines: 4,
                textInputAction: TextInputAction.newline,
                autocorrect: false,
                decoration: const InputDecoration(
                  labelText: 'Blocked networks',
                  hintText: 'One CIDR per line',
                  border: OutlineInputBorder(),
                ),
              ),
            ),
            SwitchListTile.adaptive(
              contentPadding: EdgeInsets.zero,
              title: const Text('Proxy for shells and agents'),
              subtitle: const Text(
                'New commands that honor proxy settings use Covey’s local proxy.',
              ),
              value: _proxy,
              onChanged: _saving
                  ? null
                  : (value) => setState(() => _proxy = value),
            ),
            Align(
              alignment: AlignmentDirectional.centerEnd,
              child: FilledButton(
                onPressed: _saving ? null : _save,
                child: Text(_saving ? 'Applying…' : 'Apply'),
              ),
            ),
            const Divider(height: 28),
            Row(
              children: [
                Expanded(
                  child: Text(
                    'Active processes & traffic',
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                ),
                TextButton(
                  key: const ValueKey('process-network-open-traffic'),
                  onPressed: () => Navigator.of(context).push(
                    MaterialPageRoute<void>(
                      builder: (_) => TerminalTrafficScreen(core: widget.core),
                    ),
                  ),
                  child: const Text('Full monitor'),
                ),
              ],
            ),
            if (_activePrograms.isEmpty)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 8),
                child: Text(
                  'No active or recent process connections yet.',
                  style: Theme.of(context).textTheme.bodySmall?.copyWith(
                    color: Theme.of(context).colorScheme.onSurfaceVariant,
                  ),
                ),
              )
            else
              Card(
                key: const ValueKey('process-network-active-list'),
                child: Column(
                  children: [
                    for (final p in _activePrograms.take(15))
                      ExpansionTile(
                        dense: true,
                        title: Text(
                          p.name,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        ),
                        subtitle: Text(
                          [
                            if (p.pid > 0) 'PID ${p.pid}',
                            p.group == 'app' ? 'Covey app' : 'Terminal / Agent',
                            '${p.connections.length} conn',
                            formatBytesCompact(p.rx + p.tx),
                          ].join(' · '),
                        ),
                        trailing: Text(
                          '↓ ${formatRateCompact(p.rxRate)}\n↑ ${formatRateCompact(p.txRate)}',
                          textAlign: TextAlign.end,
                          style: Theme.of(context).textTheme.bodySmall,
                        ),
                        children: [
                          for (final c in p.connections.take(8))
                            ListTile(
                              dense: true,
                              visualDensity: VisualDensity.compact,
                              title: Text(
                                c,
                                style: Theme.of(context).textTheme.bodySmall,
                              ),
                            ),
                        ],
                      ),
                  ],
                ),
              ),
          ],
          if (_error != null)
            Text(
              _error!,
              style: TextStyle(color: Theme.of(context).colorScheme.error),
            ),
        ],
      ),
    );
  }
}
