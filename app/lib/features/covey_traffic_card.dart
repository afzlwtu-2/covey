// Compact Home card with Covey's own traffic (tsnet, Covey, terminal, files, SSH) by service, transport or link.
import 'package:material_ui/material_ui.dart';

import 'traffic_light.dart';

/// How the card groups Covey's traffic.
enum TrafficView { service, transport, link }

/// One line of the card: bytes since boot, plus whether they can be measured here.
class TrafficRow {
  const TrafficRow(
    this.id,
    this.label,
    this.icon, {
    this.rx = 0,
    this.tx = 0,
    this.measured = true,
  });

  final String id;
  final String label;
  final IconData icon;
  final int rx;
  final int tx;
  final bool measured;

  int get total => rx + tx;
}

class _Rec {
  _Rec(Map m)
    : service = '${m['service'] ?? ''}',
      transport = '${m['transport'] ?? ''}',
      link = '${m['link'] ?? ''}',
      inner = m['inner'] == true,
      rx = (m['rx'] as num?)?.toInt() ?? 0,
      tx = (m['tx'] as num?)?.toInt() ?? 0;

  final String service, transport, link;
  final bool inner;
  final int rx, tx;
}

List<_Rec> _records(Map snapshot) => [
  for (final r in (snapshot['records'] as List? ?? const []))
    if (r is Map) _Rec(r),
];

/// Bytes that crossed a network link (tunnelled bytes are counted once, as the tunnel's).
({int rx, int tx}) trafficWire(Map snapshot) {
  var rx = 0, tx = 0;
  for (final r in _records(snapshot)) {
    if (r.inner) continue;
    rx += r.rx;
    tx += r.tx;
  }
  return (rx: rx, tx: tx);
}

const _services = <(String, String, IconData)>[
  ('tsnet', 'tsnet (app Tailscale)', Icons.hub_outlined),
  ('covey', 'Covey', Icons.sync_alt),
  ('terminal', 'Terminal', Icons.terminal),
  ('files', 'File transfers', Icons.folder_copy_outlined),
  ('ssh', 'SSH', Icons.lock_outline),
  ('desktop', 'Remote desktop', Icons.desktop_windows_outlined),
];

const _transports = <String, (String, IconData)>{
  'lan': ('Direct (LAN)', Icons.lan_outlined),
  'relay': ('Covey relay', Icons.cloud_outlined),
  'tailnet': ('Tailscale', Icons.hub_outlined),
  'wireguard': ('WireGuard', Icons.vpn_lock_outlined),
  'internet': ('Internet (terminal)', Icons.public),
};

/// A friendly name for a network interface.
(String, IconData) linkName(String link) {
  String named(String kind) => link.isEmpty ? kind : '$kind ($link)';
  bool any(List<String> prefixes) => prefixes.any(link.startsWith);
  if (link == 'tsnet') return ('Tailscale (app)', Icons.hub_outlined);
  if (link == 'wireguard') return ('WireGuard (app)', Icons.vpn_lock_outlined);
  if (link == 'unknown' || link.isEmpty) return ('Other', Icons.device_unknown);
  if (any(['tailscale'])) return (named('Tailscale'), Icons.hub_outlined);
  if (any(['wg', 'covey-wg'])) {
    return (named('WireGuard'), Icons.vpn_lock_outlined);
  }
  if (any(['p2p'])) return (named('Wi-Fi Direct'), Icons.wifi_tethering);
  if (any(['ap', 'swlan'])) return (named('Hotspot'), Icons.wifi_tethering);
  if (any(['wlan', 'wl', 'wifi'])) return (named('Wi-Fi'), Icons.wifi);
  if (any(['rmnet', 'ccmni', 'wwan', 'ww', 'radio', 'v4-rmnet'])) {
    return (named('Mobile data'), Icons.signal_cellular_alt);
  }
  if (any(['usb', 'rndis', 'ncm'])) return (named('USB'), Icons.usb);
  if (any(['eth', 'en'])) return (named('Ethernet'), Icons.settings_ethernet);
  if (any(['tun', 'ppp'])) return (named('VPN'), Icons.vpn_key_outlined);
  return (link, Icons.device_hub);
}

/// Groups a `covey-core netstats` snapshot for [view].
///
/// Services count each byte once, by what it was for; tsnet is everything the app's own
/// Tailscale node carried, including the SSH, files and terminal bytes that went through it.
/// Transports and links count only bytes on the wire. [terminalMeasured] is false where the
/// platform cannot tell the terminal's bytes apart (Linux without root).
List<TrafficRow> trafficRows(
  Map snapshot,
  TrafficView view, {
  required bool terminalMeasured,
}) {
  final records = _records(snapshot);
  switch (view) {
    case TrafficView.service:
      final rx = <String, int>{}, tx = <String, int>{};
      for (final r in records) {
        rx[r.service] = (rx[r.service] ?? 0) + r.rx;
        tx[r.service] = (tx[r.service] ?? 0) + r.tx;
      }
      return [
        for (final (id, label, icon) in _services)
          if (id != 'desktop' || (rx[id] ?? 0) + (tx[id] ?? 0) > 0)
            TrafficRow(
              id,
              label,
              icon,
              rx: rx[id] ?? 0,
              tx: tx[id] ?? 0,
              measured: id != 'terminal' || terminalMeasured,
            ),
      ];
    case TrafficView.transport:
    case TrafficView.link:
      final rx = <String, int>{}, tx = <String, int>{};
      for (final r in records) {
        if (r.inner) continue;
        final id = view == TrafficView.transport ? r.transport : r.link;
        rx[id] = (rx[id] ?? 0) + r.rx;
        tx[id] = (tx[id] ?? 0) + r.tx;
      }
      final ids = rx.keys.toList()
        ..sort((a, b) => (rx[b]! + tx[b]!).compareTo(rx[a]! + tx[a]!));
      return [
        for (final id in ids)
          if (view == TrafficView.transport)
            TrafficRow(
              id,
              _transports[id]?.$1 ?? id,
              _transports[id]?.$2 ?? Icons.device_hub,
              rx: rx[id]!,
              tx: tx[id]!,
            )
          else
            TrafficRow(
              id,
              linkName(id).$1,
              linkName(id).$2,
              rx: rx[id]!,
              tx: tx[id]!,
            ),
      ];
  }
}

/// Covey's own traffic on Home: a rate per row, and the total since the device started.
class CoveyTrafficCard extends StatefulWidget {
  const CoveyTrafficCard({
    super.key,
    required this.snapshot,
    required this.terminalMeasured,
    this.onOpenDetails,
  });

  /// The latest `covey-core netstats` output.
  final Map snapshot;
  final bool terminalMeasured;
  final VoidCallback? onOpenDetails;

  @override
  State<CoveyTrafficCard> createState() => _CoveyTrafficCardState();
}

class _Sample {
  _Sample(this.at, this.bytes);
  final DateTime at;
  final Map<String, (int, int)> bytes;
}

class _CoveyTrafficCardState extends State<CoveyTrafficCard> {
  // Kept for the session, so Home opens on the grouping last chosen.
  static TrafficView _lastView = TrafficView.service;
  TrafficView _view = _lastView;
  final List<_Sample> _samples = [];

  /// Rates average over this window; processes report every few seconds.
  static const _window = Duration(seconds: 12);

  @override
  void initState() {
    super.initState();
    _sample();
  }

  @override
  void didUpdateWidget(CoveyTrafficCard old) {
    super.didUpdateWidget(old);
    if (!identical(old.snapshot, widget.snapshot)) _sample();
  }

  void _sample() {
    final bytes = <String, (int, int)>{};
    final wire = trafficWire(widget.snapshot);
    bytes['all'] = (wire.rx, wire.tx);
    for (final v in TrafficView.values) {
      for (final r in trafficRows(
        widget.snapshot,
        v,
        terminalMeasured: widget.terminalMeasured,
      )) {
        bytes['${v.name}:${r.id}'] = (r.rx, r.tx);
      }
    }
    final now = DateTime.now();
    // A new boot starts the counts again.
    if (_samples.isNotEmpty &&
        (bytes['all']!.$1 < _samples.last.bytes['all']!.$1 ||
            bytes['all']!.$2 < _samples.last.bytes['all']!.$2)) {
      _samples.clear();
    }
    _samples.add(_Sample(now, bytes));
    while (_samples.length > 2 && now.difference(_samples[1].at) >= _window) {
      _samples.removeAt(0);
    }
  }

  (double, double) _rate(String key) {
    if (_samples.length < 2) return (0, 0);
    final a = _samples.first, b = _samples.last;
    final secs = b.at.difference(a.at).inMilliseconds / 1000;
    if (secs <= 0) return (0, 0);
    final (arx, atx) = a.bytes[key] ?? (0, 0);
    final (brx, btx) = b.bytes[key] ?? (0, 0);
    return (
      (brx - arx).clamp(0, 1 << 52) / secs,
      (btx - atx).clamp(0, 1 << 52) / secs,
    );
  }

  String _since() {
    final since = (widget.snapshot['since'] as num?)?.toInt() ?? 0;
    if (since <= 0) return '';
    final d = DateTime.now().difference(
      DateTime.fromMillisecondsSinceEpoch(since),
    );
    if (d.inDays > 0) return '${d.inDays} d ${d.inHours % 24} h';
    if (d.inHours > 0) return '${d.inHours} h ${d.inMinutes % 60} min';
    return '${d.inMinutes} min';
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final small = theme.textTheme.bodySmall;
    final muted = small?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    final rows = trafficRows(
      widget.snapshot,
      _view,
      terminalMeasured: widget.terminalMeasured,
    );
    final (allRx, allTx) = _rate('all');
    final since = _since();
    return Card(
      key: const ValueKey('home-covey-traffic'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 6, 8, 10),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                const Icon(Icons.swap_vert, size: 20),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    'Covey traffic',
                    style: theme.textTheme.titleSmall,
                  ),
                ),
                Text(
                  '↓ ${formatRateCompact(allRx)}  ↑ ${formatRateCompact(allTx)}',
                  style: small,
                ),
                IconButton(
                  tooltip: 'Live traffic details',
                  visualDensity: VisualDensity.compact,
                  icon: const Icon(Icons.chevron_right, size: 20),
                  onPressed: widget.onOpenDetails,
                ),
              ],
            ),
            Padding(
              padding: const EdgeInsets.only(right: 8, bottom: 4),
              child: SegmentedButton<TrafficView>(
                key: const ValueKey('home-traffic-view'),
                showSelectedIcon: false,
                style: const ButtonStyle(
                  visualDensity: VisualDensity(horizontal: -3, vertical: -3),
                  tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                ),
                segments: const [
                  ButtonSegment(
                    value: TrafficView.service,
                    label: Text('Service'),
                  ),
                  ButtonSegment(
                    value: TrafficView.transport,
                    label: Text('Transport'),
                  ),
                  ButtonSegment(value: TrafficView.link, label: Text('Link')),
                ],
                selected: {_view},
                onSelectionChanged: (s) => setState(() {
                  _view = s.first;
                  _lastView = _view;
                }),
              ),
            ),
            if (rows.isEmpty)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 6),
                child: Text(
                  'No Covey traffic since the device started.',
                  style: muted,
                ),
              ),
            for (final row in rows) _row(theme, row),
            if (since.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 4, right: 8),
                child: Text(
                  'Totals since the device started $since ago. Only Covey\'s own connections'
                  '${widget.terminalMeasured ? ' and its terminal' : ''}.',
                  style: muted,
                ),
              ),
          ],
        ),
      ),
    );
  }

  Widget _row(ThemeData theme, TrafficRow row) {
    final small = theme.textTheme.bodySmall;
    final muted = small?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    final (rx, tx) = _rate('${_view.name}:${row.id}');
    final idle = row.measured && row.total == 0;
    return Padding(
      key: ValueKey('home-traffic-${_view.name}-${row.id}'),
      padding: const EdgeInsets.fromLTRB(0, 3, 8, 3),
      child: Row(
        children: [
          Icon(row.icon, size: 16, color: idle ? theme.disabledColor : null),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              row.label,
              style: idle ? muted : theme.textTheme.bodyMedium,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
          ),
          if (!row.measured)
            Tooltip(
              message: 'Linux does not tell programs in the terminal apart without root.',
              child: Text('not measured', style: muted),
            )
          else ...[
            if (rx > 1 || tx > 1)
              Text(
                '↓ ${formatRateCompact(rx)} ↑ ${formatRateCompact(tx)}  ',
                style: small,
              ),
            SizedBox(
              width: 72,
              child: Text(
                formatBytesCompact(row.total),
                textAlign: TextAlign.end,
                style: small?.copyWith(fontWeight: FontWeight.w600),
              ),
            ),
          ],
        ],
      ),
    );
  }
}
