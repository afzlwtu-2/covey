// Terminal traffic: programs in Covey's terminal using the network now, and the terminal's totals for 24 hours or 7 days.
import 'dart:async';
import 'dart:io' show Platform;

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'covey_traffic_card.dart';
import 'traffic_light.dart';

/// A program in the terminal with open connections, and how fast it moves bytes now.
class TerminalProgram {
  TerminalProgram(
    this.pid,
    this.name,
    this.connections,
    this.rx,
    this.tx,
    this.rxRate,
    this.txRate, {
    this.group = 'termux',
    this.sources = const {},
    this.blocked = 0,
  });

  final int pid;
  final String name;
  final List<String> connections;
  final int rx;
  final int tx;
  final double rxRate;
  final double txRate;
  final String group;
  final Set<String> sources;
  final int blocked;

  double get rate => rxRate + txRate;
}

/// Turns two socket listings into per-program rates. Each connection is compared with itself,
/// so a connection that closed does not count as negative traffic.
class TerminalRates {
  final Map<String, (int, int)> _previous = {};
  DateTime? _previousAt;

  List<TerminalProgram> update(
    Map listing,
    DateTime now, {
    bool includeApp = false,
  }) {
    final secs = _previousAt == null
        ? 0.0
        : now.difference(_previousAt!).inMilliseconds / 1000;
    final next = <String, (int, int)>{};
    final out = <TerminalProgram>[];
    for (final p in (listing['processes'] as List? ?? const [])) {
      if (p is! Map) continue;
      final group = '${p['group'] ?? 'termux'}';
      if (!includeApp && group == 'app') continue;
      final pid = (p['pid'] as num?)?.toInt() ?? 0;
      var rx = 0, tx = 0;
      var drx = 0, dtx = 0;
      var blocked = 0;
      final peers = <String>[];
      final sources = <String>{};
      final seenConn = <String>{};
      for (final c in (p['connections'] as List? ?? const [])) {
        if (c is! Map) continue;
        final peer = '${c['peer'] ?? ''}';
        final proto = '${c['proto'] ?? ''}';
        final source = '${c['source'] ?? ''}';
        final isBlocked = c['blocked'] == true;
        final crx = (c['bytes_received'] as num?)?.toInt() ?? 0;
        final ctx = (c['bytes_sent'] as num?)?.toInt() ?? 0;
        final key = '$pid|$proto|$source|$peer';
        if (!seenConn.add(key)) continue;
        next[key] = (crx, ctx);
        rx += crx;
        tx += ctx;
        if (isBlocked) blocked++;
        if (source.isNotEmpty) sources.add(source);
        final (prx, ptx) = _previous[key] ?? (crx, ctx);
        drx += (crx - prx).clamp(0, 1 << 52);
        dtx += (ctx - ptx).clamp(0, 1 << 52);
        if (peer.isNotEmpty) {
          final tag = [
            if (source == 'vpn') 'VPN',
            if (source == 'proxy') 'Proxy',
            if (isBlocked) 'Blocked',
          ].join(' · ');
          peers.add(tag.isEmpty ? peer : '$peer ($tag)');
        }
      }
      if (peers.isEmpty) continue;
      out.add(
        TerminalProgram(
          pid,
          '${p['name'] ?? pid}',
          peers,
          rx,
          tx,
          secs > 0 ? drx / secs : 0,
          secs > 0 ? dtx / secs : 0,
          group: group,
          sources: sources,
          blocked: blocked,
        ),
      );
    }
    _previous
      ..clear()
      ..addAll(next);
    _previousAt = now;
    out.sort((a, b) {
      final byRate = b.rate.compareTo(a.rate);
      return byRate != 0 ? byRate : (b.rx + b.tx).compareTo(a.rx + a.tx);
    });
    return out;
  }
}

class TerminalTrafficScreen extends StatefulWidget {
  const TerminalTrafficScreen({super.key, required this.core});

  final CoreBridge core;

  @override
  State<TerminalTrafficScreen> createState() => _TerminalTrafficScreenState();
}

class _TerminalTrafficScreenState extends State<TerminalTrafficScreen> {
  static String _lastPeriod = 'now';
  String _period = _lastPeriod;
  Timer? _timer;
  bool _busy = false;
  final _rates = TerminalRates();
  List<TerminalProgram> _programs = const [];
  List<TerminalProgram> _appPrograms = const [];
  bool? _socketAccess;
  Map _snapshot = const {};
  final List<(DateTime, int, int)> _terminalSamples = [];

  @override
  void initState() {
    super.initState();
    unawaited(_refresh());
    _timer = Timer.periodic(
      const Duration(seconds: 2),
      (_) => unawaited(_refresh()),
    );
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  Future<Map> _listing() async {
    final core = widget.core;
    if (Platform.isAndroid) {
      return core is LocalCore ? await core.trafficConnections() : const {};
    }
    final r = await core.run(['netstats', 'processes']);
    return r is Map ? r : const {};
  }

  Future<Map> _counts() async {
    final args = ['netstats'];
    if (Platform.isAndroid) {
      final status = await widget.core.runtimeStatus().catchError(
        (_) => <String, dynamic>{},
      );
      final t = status['traffic'];
      if (t is Map && t['uid_rx_bytes'] is num && t['uid_tx_bytes'] is num) {
        args.addAll([
          '${(t['uid_rx_bytes'] as num).toInt()}',
          '${(t['uid_tx_bytes'] as num).toInt()}',
        ]);
      }
    }
    final r = await widget.core.run(args);
    return r is Map ? r : const {};
  }

  Future<void> _refresh() async {
    if (_busy) return;
    _busy = true;
    try {
      final results = await Future.wait([
        _listing().catchError((_) => const <String, dynamic>{}),
        _counts().catchError((_) => const <String, dynamic>{}),
      ]);
      if (!mounted) return;
      final now = DateTime.now();
      final listing = results[0];
      final counts = results[1];
      final terminal = trafficRows(
        counts,
        TrafficView.service,
        terminalMeasured: true,
      ).where((r) => r.id == 'terminal').firstOrNull;
      final all = _rates.update(listing, now, includeApp: true);
      setState(() {
        _programs = all.where((p) => p.group != 'app').toList();
        _appPrograms = all.where((p) => p.group == 'app').toList();
        _socketAccess = listing.isEmpty
            ? false
            : listing['socket_access'] == true;
        if (counts.isNotEmpty) _snapshot = counts;
        if (terminal != null) {
          _terminalSamples.add((now, terminal.rx, terminal.tx));
          while (_terminalSamples.length > 2 &&
              now.difference(_terminalSamples[1].$1) >=
                  const Duration(seconds: 12)) {
            _terminalSamples.removeAt(0);
          }
        }
      });
    } finally {
      _busy = false;
    }
  }

  /// The terminal's whole rate: Android counts it for the app, Linux only per connection.
  (double, double) _terminalRate() {
    if (Platform.isAndroid && _terminalSamples.length >= 2) {
      final a = _terminalSamples.first, b = _terminalSamples.last;
      final secs = b.$1.difference(a.$1).inMilliseconds / 1000;
      if (secs > 0) {
        return (
          (b.$2 - a.$2).clamp(0, 1 << 52) / secs,
          (b.$3 - a.$3).clamp(0, 1 << 52) / secs,
        );
      }
    }
    var rx = 0.0, tx = 0.0;
    for (final p in _programs) {
      rx += p.rxRate;
      tx += p.txRate;
    }
    return (rx, tx);
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final muted = theme.textTheme.bodySmall?.copyWith(
      color: theme.colorScheme.onSurfaceVariant,
    );
    return Scaffold(
      appBar: AppBar(title: const Text('Terminal traffic')),
      body: ListView(
        padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
        children: [
          SegmentedButton<String>(
            key: const ValueKey('terminal-traffic-period'),
            showSelectedIcon: false,
            segments: const [
              ButtonSegment(value: 'now', label: Text('Now')),
              ButtonSegment(value: 'day', label: Text('24 h')),
              ButtonSegment(value: 'week', label: Text('7 days')),
            ],
            selected: {_period},
            onSelectionChanged: (s) => setState(() {
              _period = s.first;
              _lastPeriod = _period;
            }),
          ),
          const SizedBox(height: 12),
          if (_period == 'now')
            ..._now(theme, muted)
          else
            ..._totals(theme, muted),
        ],
      ),
    );
  }

  Widget _programListCard(
    ThemeData theme,
    TextStyle? muted,
    List<TerminalProgram> items,
  ) => Card(
    child: Column(
      children: [
        for (final p in items.take(30))
          ExpansionTile(
            key: ValueKey('terminal-program-${p.pid}'),
            dense: true,
            leading: p.rate > 1
                ? const ActivityDot(
                    incoming: false,
                    flowing: true,
                    tooltip: 'Moving data now',
                  )
                : const SizedBox(width: 16),
            title: Text(
              p.name,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
            subtitle: Text(
              [
                if (p.pid > 0) 'PID ${p.pid}',
                '${p.connections.length} connection${p.connections.length == 1 ? '' : 's'}',
                formatBytesCompact(p.rx + p.tx),
                if (p.sources.contains('vpn')) 'Covey VPN',
                if (p.sources.contains('proxy')) 'Proxy',
                if (p.blocked > 0) '${p.blocked} blocked',
              ].join(' · '),
              style: muted,
            ),
            trailing: Text(
              '↓ ${formatRateCompact(p.rxRate)}\n↑ ${formatRateCompact(p.txRate)}',
              textAlign: TextAlign.end,
              style: theme.textTheme.bodySmall,
            ),
            children: [
              for (final c in p.connections.take(12))
                ListTile(
                  dense: true,
                  visualDensity: VisualDensity.compact,
                  title: Text(c, style: muted),
                ),
            ],
          ),
      ],
    ),
  );

  List<Widget> _now(ThemeData theme, TextStyle? muted) {
    final (rx, tx) = _terminalRate();
    return [
      Card(
        child: ListTile(
          leading: const Icon(Icons.terminal),
          title: const Text('Terminal & agents now'),
          subtitle: Text(
            Platform.isAndroid
                ? 'Programs in Termux and Covey gateway traffic'
                : 'Open connections of terminal, agent and scoped programs',
          ),
          trailing: Text(
            '↓ ${formatRateCompact(rx)}\n↑ ${formatRateCompact(tx)}',
            textAlign: TextAlign.end,
          ),
        ),
      ),
      const SizedBox(height: 8),
      Padding(
        padding: const EdgeInsets.fromLTRB(4, 4, 4, 6),
        child: Text(
          'Programs using the network now',
          style: theme.textTheme.titleSmall,
        ),
      ),
      if (_socketAccess == false)
        Card(
          key: const ValueKey('terminal-traffic-no-access'),
          child: Padding(
            padding: const EdgeInsets.all(14),
            child: Text(
              Platform.isAndroid
                  ? 'Enable Covey VPN (Process network), the local process proxy, or Settings → Root → Root link diagnostics to list per-program connections here.'
                  : 'Covey could not read the connection list (the ss program from iproute2 is needed).',
              style: muted,
            ),
          ),
        )
      else if (_socketAccess == null)
        const Padding(
          padding: EdgeInsets.all(16),
          child: Center(child: CircularProgressIndicator()),
        )
      else if (_programs.isEmpty)
        Padding(
          padding: const EdgeInsets.all(8),
          child: Text(
            'No program in the terminal or agents has an active or recent connection.',
            style: muted,
          ),
        )
      else
        _programListCard(theme, muted, _programs),
      if (_appPrograms.isNotEmpty) ...[
        const SizedBox(height: 12),
        Padding(
          padding: const EdgeInsets.fromLTRB(4, 4, 4, 6),
          child: Text(
            'Covey app processes',
            style: theme.textTheme.titleSmall,
          ),
        ),
        _programListCard(theme, muted, _appPrograms),
      ],
      Padding(
        padding: const EdgeInsets.fromLTRB(4, 8, 4, 0),
        child: Text(
          'Active connections and recent gateway flows (last 30 s) are listed by process.',
          style: muted,
        ),
      ),
    ];
  }

  List<Widget> _totals(ThemeData theme, TextStyle? muted) {
    final window = (_snapshot['windows'] as Map?)?[_period];
    final records = [
      for (final r
          in (window is Map
              ? window['records'] as List? ?? const []
              : const []))
        if (r is Map && r['service'] == 'terminal') r,
    ];
    var rx = 0, tx = 0;
    for (final r in records) {
      rx += (r['rx'] as num?)?.toInt() ?? 0;
      tx += (r['tx'] as num?)?.toInt() ?? 0;
    }
    final label = _period == 'week' ? 'Last 7 days' : 'Last 24 hours';
    if (!Platform.isAndroid) {
      return [
        Card(
          child: Padding(
            padding: const EdgeInsets.all(14),
            child: Text(
              'Linux does not count the terminal\'s traffic without root, so there are no totals. '
              'Now lists the programs using the network.',
              style: muted,
            ),
          ),
        ),
      ];
    }
    return [
      Card(
        key: const ValueKey('terminal-traffic-total'),
        child: ListTile(
          leading: const Icon(Icons.terminal),
          title: Text(label),
          subtitle: const Text('Programs in the terminal'),
          trailing: Text(
            '↓ ${formatBytesCompact(rx)}\n↑ ${formatBytesCompact(tx)}',
            textAlign: TextAlign.end,
          ),
        ),
      ),
      if (records.length > 1)
        Card(
          child: Column(
            children: [
              for (final r in records)
                ListTile(
                  dense: true,
                  leading: Icon(linkName('${r['link']}').$2, size: 18),
                  title: Text(
                    r['inner'] == true
                        ? 'Through the app\'s Tailscale proxy'
                        : linkName('${r['link']}').$1,
                  ),
                  trailing: Text(
                    formatBytesCompact(
                      ((r['rx'] as num?) ?? 0) + ((r['tx'] as num?) ?? 0),
                    ),
                    style: theme.textTheme.bodySmall,
                  ),
                ),
            ],
          ),
        ),
      Padding(
        padding: const EdgeInsets.fromLTRB(4, 8, 4, 0),
        child: Text(
          'Covey samples the counts every hour, so the period is accurate to about an hour. '
          'Android counts this app\'s traffic as a whole; the terminal\'s share is what Covey did not carry '
          'itself. Per-program detail is only available under Now.',
          style: muted,
        ),
      ),
    ];
  }
}
