// Covey's [AgentsDirectory]: hosts are this device plus paired devices; every request goes
// through the local Covey agent's loopback gateway (`covey-core t3 gateway`), which reaches the
// host locally or over Covey routes (LAN, Tailscale, WireGuard, covey-relay).
//
// Hosts come from `covey-core agents hosts` (docs/AGENTS_ACP.md): each entry names its backend,
// `acp` (Covey's built-in agent host, `/d/<device>/agents/v1/`) or `t3` (T3 Code, `/d/<device>/`).
// An older core without that command falls back to `covey-core t3 hosts` (T3 only).

import 'dart:async';

import '../../core/bridge.dart';
import 'acp/acp_backend.dart';
import 'agents_backend.dart';
import 't3/t3_backend.dart';

class CoveyAgentsDirectory
    implements
        AgentsDirectory,
        AgentsDirectoryEpoch,
        AgentsTerminalPreparer,
        AgentsSharing {
  CoveyAgentsDirectory(this.core);

  final CoreBridge core;
  Uri? _gateway;
  String? _token;
  int _epoch = 0;

  @override
  int get epoch => _epoch;

  /// The agent picks a new gateway port and token each time it starts (a restart, an update or
  /// Android restarting it), so the address is read again on every host listing.
  Future<void> _refreshGateway() async {
    final res = Map<String, dynamic>.from(
      await core.run(['t3', 'gateway']) as Map,
    );
    final url = Uri.parse(res['url'] as String);
    final token = res['token'] as String;
    if (_gateway != null && (url != _gateway || token != _token)) _epoch++;
    _gateway = url;
    _token = token;
  }

  Uri _base(String deviceId) => _gateway!.replace(path: '/d/$deviceId/');

  Map<String, String> get _headers => {'X-Covey-Gateway': _token!};

  @override
  Future<bool> sharing() async {
    final res = await core.run(['agents', 'share']);
    return res is Map && res['share'] == true;
  }

  @override
  Future<void> setSharing(bool on) async {
    await core.run(['agents', 'share', on ? 'on' : 'off']);
  }

  @override
  Future<List<AgentHost>> hosts() async {
    await _refreshGateway();
    List<AgentHost> hosts;
    try {
      hosts = _parse(await core.run(['agents', 'hosts']), null);
    } catch (_) {
      // A core without the built-in agent host: T3 hosts only.
      hosts = _parse(await core.run(['t3', 'hosts']), 't3');
    }
    return _order(hosts);
  }

  /// Decodes `{"hosts":[{"device","name","backend","available","detail"}]}`; throws when the
  /// reply has no host list.
  static List<AgentHost> _parse(Object? reply, String? forcedBackend) {
    final list = (reply as Map)['hosts'] as List;
    return [
      for (final raw in list)
        if (raw is Map && raw['device'] is String)
          AgentHost(
            deviceId: raw['device'] as String,
            name: raw['name'] is String && (raw['name'] as String).isNotEmpty
                ? raw['name'] as String
                : (raw['device'] == 'local'
                      ? 'This device'
                      : raw['device'] as String),
            available: raw['available'] == true,
            detail: raw['detail'] is String ? raw['detail'] as String : null,
            backend: forcedBackend ?? (raw['backend'] == 't3' ? 't3' : 'acp'),
          ),
    ];
  }

  /// This device's built-in host first; a T3 host on a device that also has the built-in host
  /// is labelled "`<name>` · T3" so the two can be told apart.
  static List<AgentHost> _order(List<AgentHost> hosts) {
    final acpDevices = {
      for (final h in hosts)
        if (h.backend == 'acp') h.deviceId,
    };
    int rank(AgentHost h) =>
        h.deviceId == 'local' ? (h.backend == 'acp' ? 0 : 1) : 2;
    final indexed = hosts.indexed.toList()
      ..sort((a, b) {
        final r = rank(a.$2).compareTo(rank(b.$2));
        return r != 0 ? r : a.$1.compareTo(b.$1);
      });
    return [
      for (final (_, h) in indexed)
        if (h.backend == 't3' && acpDevices.contains(h.deviceId))
          AgentHost(
            deviceId: h.deviceId,
            name: '${h.name} · T3',
            available: h.available,
            detail: h.detail,
            backend: h.backend,
          )
        else
          h,
    ];
  }

  @override
  bool isLocal(AgentHost host) => host.deviceId == 'local';

  /// Installs Covey's Termux base and tools (the same setup the Terminal runs on first use).
  @override
  Future<void> prepareLocalTerminal() =>
      core.openConnectionSetup('terminal-setup');

  @override
  AgentsBackend open(AgentHost host) {
    if (_gateway == null) {
      throw StateError('call hosts() before open()');
    }
    final base = _base(host.deviceId);
    return host.backend == 't3'
        ? T3Backend(baseUri: base, headers: _headers)
        : AcpBackend(baseUri: base, headers: _headers);
  }
}
