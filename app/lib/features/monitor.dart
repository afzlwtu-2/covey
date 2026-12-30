// CPU, memory and GPU use of this device or a paired one that allows it, read only while the screen is in view.
import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'addons.dart';

class MonitorScreen extends StatefulWidget {
  const MonitorScreen({super.key, required this.core, required this.peers});
  final CoreBridge core;
  final List peers;
  @override
  State<MonitorScreen> createState() => _MonitorScreenState();
}

class _MonitorScreenState extends State<MonitorScreen> {
  static const _every = Duration(seconds: 5);
  String _peer = '';
  Map? _values;
  bool? _allowed;
  bool _reading = false;
  String? _error;
  Timer? _timer;

  @override
  void initState() {
    super.initState();
    _choose('');
    _timer = Timer.periodic(_every, (_) {
      // Nothing is read behind another screen or while the app is in the background.
      final state = WidgetsBinding.instance.lifecycleState;
      if (ModalRoute.of(context)?.isCurrent == false ||
          state != null && state != AppLifecycleState.resumed) {
        return;
      }
      unawaited(_read());
    });
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  void _choose(String peer) {
    _peer = peer;
    _values = null;
    _allowed = null;
    _error = null;
    _reading = false;
    unawaited(_read());
    if (peer.isNotEmpty && hasAddon(widget.core, 'monitor.host')) {
      unawaited(_access(['monitor-access', peer]));
    }
  }

  Future<void> _read() async {
    if (_reading) return;
    _reading = true;
    final peer = _peer;
    Map? values;
    String? error;
    try {
      values = await widget.core.run(
        peer.isEmpty ? ['monitor'] : ['monitor-peer', peer],
      ) as Map;
    } catch (_) {
      error = peer.isEmpty
          ? 'Could not read this device.'
          : 'No readings from ${_name(peer)}. It must be connected, with Share readings on and this device allowed.';
    }
    if (!mounted || peer != _peer) return;
    setState(() {
      _reading = false;
      _values = values;
      _error = error;
    });
  }

  Future<void> _access(List<String> command) async {
    try {
      final reply = await widget.core.run(command) as Map;
      if (mounted && command[1] == _peer) {
        setState(() => _allowed = reply['allowed'] == true);
      }
    } catch (_) {
      if (mounted) setState(() => _error = 'Could not change the permission.');
    }
  }

  String _name(String id) =>
      '${widget.peers.whereType<Map>().where((p) => p['id'] == id).firstOrNull?['name'] ?? 'that device'}';

  @override
  Widget build(BuildContext context) {
    final paired = widget.peers.whereType<Map>().where(
      (p) => p['status'] == 'paired',
    );
    return ListView(
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 24),
      children: [
        DropdownButton<String>(
          key: const ValueKey('monitor-device'),
          value: _peer,
          isExpanded: true,
          items: [
            const DropdownMenuItem(value: '', child: Text('This device')),
            for (final p in paired)
              DropdownMenuItem(
                value: '${p['id']}',
                child: Text('${p['name']}', overflow: TextOverflow.ellipsis),
              ),
          ],
          onChanged: (v) => setState(() => _choose(v ?? '')),
        ),
        const SizedBox(height: 8),
        if (_error case final error?)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 12),
            child: Text(error),
          ),
        if (_values case final v?) ...[
          _meter(context, 'CPU', v['cpu_available'], v['cpu_percent']),
          _meter(
            context,
            'Memory',
            v['ram_available'],
            v['ram_percent'],
            detail: v['ram_total_gb'] is num
                ? '${(v['ram_used_gb'] as num? ?? 0).toStringAsFixed(1)} of ${(v['ram_total_gb'] as num).toStringAsFixed(1)} GB'
                : null,
          ),
          _meter(context, 'GPU', v['gpu_available'], v['gpu_percent']),
        ],
        if (_allowed case final allowed?)
          SwitchListTile(
            key: const ValueKey('monitor-allow'),
            contentPadding: const EdgeInsets.symmetric(horizontal: 4),
            value: allowed,
            onChanged: (v) =>
                _access(['monitor-access', _peer, v ? 'on' : 'off']),
            title: Text('Let ${_name(_peer)} see this device'),
          ),
      ],
    );
  }

  Widget _meter(
    BuildContext context,
    String label,
    Object? available,
    Object? percent, {
    String? detail,
  }) {
    final text = Theme.of(context).textTheme;
    final value = available == true ? (percent as num? ?? 0) : null;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Expanded(child: Text(label, style: text.titleMedium)),
                Text(
                  value == null ? 'Not available' : '${value.round()}%',
                  style: text.bodyLarge,
                ),
              ],
            ),
            if (value != null) ...[
              const SizedBox(height: 10),
              LinearProgressIndicator(value: (value / 100).clamp(0, 1)),
            ],
            if (value != null && detail != null) ...[
              const SizedBox(height: 6),
              Text(detail, style: text.bodySmall),
            ],
          ],
        ),
      ),
    );
  }
}
