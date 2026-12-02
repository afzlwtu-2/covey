// Covey's [AgentsDirectory]: hosts are this device plus paired devices; every request goes
// through the local Covey agent's loopback gateway (`covey-core t3 gateway`), which reaches the
// host's T3 server locally or over Covey routes (LAN, Tailscale, WireGuard, covey-relay).

import 'dart:async';

import '../../core/bridge.dart';
import 'agents_backend.dart';
import 't3/t3_backend.dart';

class CoveyAgentsDirectory implements AgentsDirectory {
  CoveyAgentsDirectory(this.core);

  final CoreBridge core;
  Uri? _gateway;
  String? _token;

  Future<void> _ensureGateway() async {
    if (_gateway != null) return;
    final res = Map<String, dynamic>.from(
      await core.run(['t3', 'gateway']) as Map,
    );
    _gateway = Uri.parse(res['url'] as String);
    _token = res['token'] as String;
  }

  Uri _base(String deviceId) => _gateway!.replace(path: '/d/$deviceId/');

  Map<String, String> get _headers => {'X-Covey-Gateway': _token!};

  @override
  Future<List<AgentHost>> hosts() async {
    await _ensureGateway();
    final res = Map<String, dynamic>.from(
      await core.run(['t3', 'hosts']) as Map,
    );
    return [
      for (final h in res['hosts'] as List? ?? const [])
        AgentHost(
          deviceId: (h as Map)['device'] as String,
          name: h['name'] as String? ?? h['device'] as String,
          available: h['available'] == true,
          detail: h['detail'] as String?,
        ),
    ];
  }

  @override
  AgentsBackend open(AgentHost host) {
    if (_gateway == null) {
      throw StateError('call hosts() before open()');
    }
    return T3Backend(baseUri: _base(host.deviceId), headers: _headers);
  }
}
