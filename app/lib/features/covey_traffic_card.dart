// Compact Home card with Covey's own traffic (tsnet, Covey, terminal with SSH, files) by service, transport or link, a totals reset, and a red warning for heavy relay traffic on metered data.
import 'package:flutter/foundation.dart' show kDebugMode, visibleForTesting;
import 'package:material_ui/material_ui.dart';

import '../core/links.dart';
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

/// An open session or request: a paired device using this one ([incoming]) or this device
/// using a peer. [peer] is a device ID or a name.
class TrafficActivity {
  const TrafficActivity(
    this.service, {
    required this.incoming,
    this.peer = '',
    this.count = 1,
  });

  TrafficActivity.fromJson(Map m)
    : service = '${m['service'] ?? ''}',
      incoming = m['direction'] == 'in',
      peer = '${m['peer'] ?? ''}',
      count = (m['count'] as num?)?.toInt() ?? 1;

  final String service;
  final bool incoming;
  final String peer;
  final int count;
}

/// Services whose rows show who is using them.
const activityServices = {'desktop', 'files', 'terminal'};

/// The card's row for a counted service: SSH is shown as part of the Terminal row.
String serviceRow(String service) => service == 'ssh' ? 'terminal' : service;

List<TrafficActivity> trafficActivities(Map snapshot) => [
  for (final a in (snapshot['active'] as List? ?? const []))
    if (a is Map) TrafficActivity.fromJson(a),
];

/// The sessions shown on [row]. An SSH terminal session is reported both as SSH and as
/// Terminal, so one device in one direction is listed once, with its larger count.
List<TrafficActivity> rowActivities(
  Iterable<TrafficActivity> active,
  String row,
) {
  final merged = <(bool, String), TrafficActivity>{};
  for (final a in active) {
    if (serviceRow(a.service) != row) continue;
    final key = (a.incoming, a.peer);
    final old = merged[key];
    if (old == null || a.count > old.count) merged[key] = a;
  }
  return merged.values.toList();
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
/// SSH is counted in the Terminal row: shells, commands and tunnels to and from paired devices.
/// Transports and links count only bytes on the wire. [terminalMeasured] is false where the
/// platform cannot tell the terminal's bytes apart (Linux without root). [absent] are services
/// this device does not have now; they show only what they carried before.
List<TrafficRow> trafficRows(
  Map snapshot,
  TrafficView view, {
  required bool terminalMeasured,
  Iterable<TrafficActivity> active = const [],
  Set<String> absent = const {},
}) {
  final records = _records(snapshot);
  final activeServices = {for (final a in active) serviceRow(a.service)};
  switch (view) {
    case TrafficView.service:
      final rx = <String, int>{}, tx = <String, int>{};
      for (final r in records) {
        final id = serviceRow(r.service);
        rx[id] = (rx[id] ?? 0) + r.rx;
        tx[id] = (tx[id] ?? 0) + r.tx;
      }
      return [
        for (final (id, label, icon) in _services)
          if (id != 'desktop' && !absent.contains(id) ||
              (rx[id] ?? 0) + (tx[id] ?? 0) > 0 ||
              activeServices.contains(id))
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
              _transports[id]?.$1 ?? pluginLinkName(id) ?? id,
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

/// Relay traffic above this rate (bytes per second, both directions) on a metered network
/// turns the card red.
const relayWarnRate = 500 * 1024;

/// The relay rate needs at least this much history before it can warn, so one burst between
/// two reads does not.
const relayWarnSpan = Duration(seconds: 5);

/// Debug builds only: `--dart-define=COVEY_FAKE_RELAY_KIBPS=820` shows that relay rate on a
/// metered network, to check the warning on a device with no relay traffic.
const _fakeRelayKiBps = int.fromEnvironment('COVEY_FAKE_RELAY_KIBPS');

/// A rate in words for the warning: "820 KiB/s", "1.4 MiB/s".
String relayRateWords(double bytesPerSec) => bytesPerSec < 1024 * 1024
    ? '${(bytesPerSec / 1024).round()} KiB/s'
    : '${(bytesPerSec / (1024 * 1024)).toStringAsFixed(1)} MiB/s';

/// Covey's own traffic on Home: a rate per row, and the total since the device started.
class CoveyTrafficCard extends StatefulWidget {
  const CoveyTrafficCard({
    super.key,
    required this.snapshot,
    required this.terminalMeasured,
    this.onOpenDetails,
    this.onOpenTerminal,
    this.onOpenGateway,
    this.onReset,
    this.extraActive = const [],
    this.peerNames = const {},
    this.absent = const {},
    @visibleForTesting this.clock = DateTime.now,
  });

  /// The latest `covey-core netstats` output.
  final Map snapshot;
  final bool terminalMeasured;
  final VoidCallback? onOpenDetails;

  /// Opens the programs in the terminal that use the network (the Terminal row).
  final VoidCallback? onOpenTerminal;

  /// Opens the Process network gateway settings (Android VPN/Root, Linux scopes/proxy).
  final VoidCallback? onOpenGateway;

  /// Zeroes the 24 h and 7 day totals (`covey-core netstats reset`), after the owner confirms.
  final Future<void> Function()? onReset;

  /// The time each snapshot arrives, for the rates.
  final DateTime Function() clock;

  /// Sessions the counters cannot see, such as connections to Termux's OpenSSH server.
  final List<TrafficActivity> extraActive;

  /// Device ID → name, for the dots' tooltips.
  final Set<String> absent;
  final Map<String, String> peerNames;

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
  static String _lastPeriod = 'day';
  String _period = _lastPeriod;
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
    var sshRx = 0, sshTx = 0;
    for (final r in _records(widget.snapshot)) {
      if (r.service != 'ssh') continue;
      sshRx += r.rx;
      sshTx += r.tx;
    }
    bytes['ssh'] = (sshRx, sshTx);
    for (final v in TrafficView.values) {
      for (final r in trafficRows(
        widget.snapshot,
        v,
        terminalMeasured: widget.terminalMeasured,
      )) {
        bytes['${v.name}:${r.id}'] = (r.rx, r.tx);
      }
    }
    final now = widget.clock();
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

  /// Relay bytes per second (both directions) while that is too much for a metered network,
  /// else null. The rate averages the window, which must span [relayWarnSpan].
  double? _relayWarning() {
    if (kDebugMode && _fakeRelayKiBps > 0) return _fakeRelayKiBps * 1024.0;
    if (widget.snapshot['metered'] != true || _samples.length < 2) return null;
    if (_samples.last.at.difference(_samples.first.at) < relayWarnSpan) {
      return null;
    }
    final (rx, tx) = _rate('transport:relay');
    return rx + tx > relayWarnRate ? rx + tx : null;
  }

  Future<void> _confirmReset() async {
    final reset = widget.onReset;
    if (reset == null) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('Reset Covey traffic totals?'),
        content: const Text(
          'The 24 h and 7 day totals start again from zero on this device, in every view. '
          'Live rates are not affected.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('home-traffic-reset-confirm'),
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Reset'),
          ),
        ],
      ),
    );
    if (ok == true) await reset();
  }

  /// The totals shown: the last 24 hours or 7 days. Rates always come from the live counts.
  Map _totals() {
    final w = (widget.snapshot['windows'] as Map?)?[_period];
    return w is Map ? w : widget.snapshot;
  }

  /// When the shown totals start, if Covey has been counting for less than the period.
  String _partialSince(Map totals) {
    final since = (totals['since'] as num?)?.toInt() ?? 0;
    final span = _period == 'week'
        ? const Duration(days: 7)
        : const Duration(days: 1);
    final start = DateTime.fromMillisecondsSinceEpoch(since);
    if (since <= 0 ||
        start.isBefore(
          DateTime.now().subtract(span).add(const Duration(minutes: 30)),
        )) {
      return '';
    }
    final d = DateTime.now().difference(start);
    if (d.inHours > 0) return '${d.inHours} h';
    return d.inMinutes > 0 ? '${d.inMinutes} min' : 'under a minute';
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final small = theme.textTheme.bodySmall;
    final muted = small?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    final active = [
      ...trafficActivities(widget.snapshot),
      ...widget.extraActive,
    ];
    final totals = _totals();
    final rows = trafficRows(
      totals,
      _view,
      terminalMeasured: widget.terminalMeasured,
      active: active,
      absent: widget.absent,
    );
    final (allRx, allTx) = _rate('all');
    final partial = _partialSince(totals);
    final relay = _relayWarning();
    final red = trafficLightColor(context, TrafficLightLevel.red);
    final cardShape = theme.cardTheme.shape;
    return Card(
      key: const ValueKey('home-covey-traffic'),
      // Heavy relay traffic on metered data turns the card red, in the theme's own shape.
      color: relay == null
          ? null
          : Color.alphaBlend(
              red.withValues(alpha: 0.14),
              theme.cardTheme.color ?? theme.colorScheme.surfaceContainerLow,
            ),
      shape: relay == null
          ? null
          : (cardShape is RoundedRectangleBorder
                    ? cardShape
                    : const RoundedRectangleBorder(
                        borderRadius: BorderRadius.all(Radius.circular(12)),
                      ))
                .copyWith(side: BorderSide(color: red, width: 1.5)),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 6, 8, 10),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Icon(
                  relay == null ? Icons.swap_vert : Icons.warning_amber_rounded,
                  size: 20,
                  color: relay == null ? null : red,
                ),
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
            if (relay != null)
              Padding(
                key: const ValueKey('home-traffic-relay-warning'),
                padding: const EdgeInsets.only(right: 8, bottom: 6),
                child: Text(
                  'Relay ${relayRateWords(relay)} on metered data',
                  style: small?.copyWith(
                    color: red,
                    fontWeight: FontWeight.w700,
                  ),
                ),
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
                  'No Covey traffic in the last ${_period == 'week' ? '7 days' : '24 hours'}.',
                  style: muted,
                ),
              ),
            for (final row in rows)
              _row(
                theme,
                row,
                _view == TrafficView.service
                    ? rowActivities(active, row.id)
                    : const [],
              ),
            if (widget.snapshot['gateway'] is Map ||
                widget.onOpenGateway != null)
              _gatewayRow(
                theme,
                widget.snapshot['gateway'] is Map
                    ? widget.snapshot['gateway'] as Map
                    : const {},
              ),
            Padding(
              padding: const EdgeInsets.only(top: 2, right: 8),
              child: Wrap(
                crossAxisAlignment: WrapCrossAlignment.center,
                runSpacing: 2,
                children: [
                  Text('Totals:', style: muted),
                  for (final (id, label) in const [
                    ('day', '24 h'),
                    ('week', '7 days'),
                  ])
                    Padding(
                      padding: const EdgeInsets.only(left: 6),
                      child: ChoiceChip(
                        key: ValueKey('home-traffic-period-$id'),
                        label: Text(label),
                        selected: _period == id,
                        visualDensity: const VisualDensity(
                          horizontal: -4,
                          vertical: -4,
                        ),
                        materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
                        labelStyle: TextStyle(fontSize: small?.fontSize),
                        showCheckmark: false,
                        onSelected: (_) => setState(() {
                          _period = id;
                          _lastPeriod = id;
                        }),
                      ),
                    ),
                  if (widget.onReset != null)
                    IconButton(
                      key: const ValueKey('home-traffic-reset'),
                      tooltip: 'Reset totals',
                      icon: const Icon(Icons.restart_alt, size: 18),
                      visualDensity: const VisualDensity(
                        horizontal: -4,
                        vertical: -4,
                      ),
                      padding: EdgeInsets.zero,
                      constraints: const BoxConstraints(
                        minWidth: 32,
                        minHeight: 32,
                      ),
                      color: theme.colorScheme.onSurfaceVariant,
                      onPressed: _confirmReset,
                    ),
                  const SizedBox(width: 8),
                  Text(
                    partial.isNotEmpty
                        ? 'Counting for $partial so far.'
                        : 'Only Covey\'s own connections${widget.terminalMeasured ? ' and its terminal' : ''}.',
                    style: muted,
                  ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }

  /// Who is using [service], one dot per direction: green while bytes flow, amber while a
  /// session is open but quiet. The arrow points into this device for a paired device using
  /// it, and out of it when this device uses a peer.
  List<Widget> _dots(
    String service,
    List<TrafficActivity> active,
    bool flowing,
  ) {
    if (!activityServices.contains(service)) return const [];
    final dots = <Widget>[];
    for (final incoming in [true, false]) {
      final sessions = active.where((a) => a.incoming == incoming).toList();
      if (sessions.isEmpty) continue;
      String name(String peer) =>
          widget.peerNames[peer] ?? (peer.isEmpty ? 'a device' : peer);
      final lines = <String>[
        for (final a in sessions)
          incoming
              ? '${a.peer.isEmpty ? 'A device' : name(a.peer)} → this device${a.count > 1 ? ' (${a.count})' : ''}'
              : 'This device → ${name(a.peer)}${a.count > 1 ? ' (${a.count})' : ''}',
      ];
      dots.add(
        Padding(
          padding: const EdgeInsets.only(left: 6),
          child: ActivityDot(
            key: ValueKey('home-activity-$service-${incoming ? 'in' : 'out'}'),
            incoming: incoming,
            flowing: flowing,
            tooltip:
                '${flowing ? 'Active' : 'Open, idle'}: ${lines.join('\n')}',
          ),
        ),
      );
    }
    return dots;
  }

  Widget _row(ThemeData theme, TrafficRow row, List<TrafficActivity> active) {
    final small = theme.textTheme.bodySmall;
    final muted = small?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    final (rx, tx) = _rate('${_view.name}:${row.id}');
    final idle = row.measured && row.total == 0 && active.isEmpty;
    // A terminal session's bytes travel as SSH, so its dot is green while SSH moves bytes.
    final (frx, ftx) = row.id == 'terminal' ? _rate('ssh') : (rx, tx);
    final dots = _dots(row.id, active, frx > 1 || ftx > 1);
    final open = row.id == 'terminal' && _view == TrafficView.service
        ? widget.onOpenTerminal
        : null;
    // Every row in the Service view keeps room for the Terminal row's chevron, so the totals
    // line up in one column.
    final chevronRoom =
        open == null &&
        _view == TrafficView.service &&
        widget.onOpenTerminal != null;
    final line = Padding(
      key: ValueKey('home-traffic-${_view.name}-${row.id}'),
      padding: const EdgeInsets.fromLTRB(0, 3, 8, 3),
      child: LayoutBuilder(
        builder: (context, box) => Row(
          children: [
            Icon(row.icon, size: 16, color: idle ? theme.disabledColor : null),
            const SizedBox(width: 8),
            // The name takes the room it needs (up to half the row); the rate fills the rest and
            // shrinks to fit, so the total always sits at the right edge with or without dots.
            ConstrainedBox(
              constraints: BoxConstraints(maxWidth: box.maxWidth * 0.5),
              child: Text(
                row.label,
                style: idle ? muted : theme.textTheme.bodyMedium,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
            ),
            ...dots,
            const SizedBox(width: 8),
            // Where the terminal's own programs are not counted (Linux without root), the row
            // still totals its SSH bytes.
            if (!row.measured && row.total == 0)
              Expanded(
                child: Align(
                  alignment: Alignment.centerRight,
                  child: Tooltip(
                    message: 'Linux keeps no per-program totals without the process gateway. Enable Process proxy in Gateway or tap to see live programs.',
                    child: Text('live only', style: muted),
                  ),
                ),
              )
            else ...[
              Expanded(
                child: rx > 1 || tx > 1
                    ? FittedBox(
                        fit: BoxFit.scaleDown,
                        alignment: Alignment.centerRight,
                        child: Text(
                          '↓ ${formatRateCompact(rx)} ↑ ${formatRateCompact(tx)}',
                          style: small,
                        ),
                      )
                    : const SizedBox.shrink(),
              ),
              SizedBox(
                width: 72,
                child: Tooltip(
                  message: row.measured ? '' : 'SSH only: enable Process proxy in Gateway to count terminal and agent traffic on Linux, or tap to see live programs.',
                  child: FittedBox(
                    fit: BoxFit.scaleDown,
                    alignment: Alignment.centerRight,
                    child: Text(
                      '${formatBytesCompact(row.total)}${row.measured ? '' : '+'}',
                      maxLines: 1,
                      textAlign: TextAlign.end,
                      style: small?.copyWith(fontWeight: FontWeight.w600),
                    ),
                  ),
                ),
              ),
            ],
            if (open != null)
              Icon(
                Icons.chevron_right,
                size: 16,
                color: theme.colorScheme.onSurfaceVariant,
              )
            else if (chevronRoom)
              const SizedBox(width: 16),
          ],
        ),
      ),
    );
    if (open == null) return line;
    return InkWell(
      key: const ValueKey('home-traffic-open-terminal'),
      borderRadius: BorderRadius.circular(8),
      onTap: open,
      child: line,
    );
  }

  /// Compact one-line summary of the unified gateway (Android VPN/Root, Linux scopes/proxy,
  /// blocked destinations, peer rules); tapping opens Process network settings.
  Widget _gatewayRow(ThemeData theme, Map gateway) {
    final mode = '${gateway['mode'] ?? 'off'}';
    final active = gateway['active'] == true;
    final proxy = gateway['proxy'] == true;
    final scopes = (gateway['scopes'] as num?)?.toInt() ?? 0;
    final deny = (gateway['deny_count'] as num?)?.toInt() ?? 0;
    final peerRules = (gateway['peer_rules'] as num?)?.toInt() ?? 0;
    final blocked = (gateway['blocked'] as num?)?.toInt() ?? 0;
    final modeLabel = switch (mode) {
      'vpn' => 'Covey VPN',
      'root' => 'Root firewall',
      'filter' => 'Filter sessions',
      'observe' => 'Monitor sessions',
      _ => proxy ? 'Process proxy' : 'Off',
    };
    final parts = <String>[
      modeLabel,
      if (scopes > 0) '$scopes session${scopes == 1 ? '' : 's'}',
      if (proxy && mode != 'off') 'proxy',
      if (blocked > 0)
        '$blocked blocked'
      else if (deny > 0)
        '$deny blocked net${deny == 1 ? '' : 's'}',
      if (peerRules > 0) '$peerRules peer rule${peerRules == 1 ? '' : 's'}',
    ];
    final small = theme.textTheme.bodySmall;
    final muted = small?.copyWith(color: theme.colorScheme.onSurfaceVariant);
    final green = trafficLightColor(context, TrafficLightLevel.green);
    final content = Padding(
      padding: const EdgeInsets.fromLTRB(0, 6, 8, 4),
      child: Row(
        children: [
          Icon(
            active ? Icons.shield_outlined : Icons.gpp_maybe_outlined,
            size: 16,
            color: active ? green : theme.colorScheme.onSurfaceVariant,
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              'Gateway · ${parts.join(' · ')}',
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: active
                  ? small?.copyWith(fontWeight: FontWeight.w600)
                  : muted,
            ),
          ),
          if (widget.onOpenGateway != null)
            Icon(
              Icons.chevron_right,
              size: 16,
              color: theme.colorScheme.onSurfaceVariant,
            ),
        ],
      ),
    );
    return Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        const Divider(height: 8),
        if (widget.onOpenGateway != null)
          InkWell(
            key: const ValueKey('home-traffic-gateway'),
            borderRadius: BorderRadius.circular(8),
            onTap: widget.onOpenGateway,
            child: content,
          )
        else
          KeyedSubtree(
            key: const ValueKey('home-traffic-gateway'),
            child: content,
          ),
      ],
    );
  }
}

/// A green (bytes flowing) or amber (open, quiet) dot with an arrow into or out of this device.
class ActivityDot extends StatelessWidget {
  const ActivityDot({
    super.key,
    required this.incoming,
    required this.flowing,
    required this.tooltip,
  });

  final bool incoming;
  final bool flowing;
  final String tooltip;

  @override
  Widget build(BuildContext context) {
    final color = trafficLightColor(
      context,
      flowing ? TrafficLightLevel.green : TrafficLightLevel.amber,
    );
    return Tooltip(
      message: tooltip,
      child: Container(
        width: 16,
        height: 16,
        decoration: BoxDecoration(
          shape: BoxShape.circle,
          color: color,
          boxShadow: [
            BoxShadow(color: color.withValues(alpha: 0.45), blurRadius: 8),
          ],
        ),
        child: Icon(
          incoming ? Icons.south_west : Icons.north_east,
          size: 11,
          color: Colors.black,
          semanticLabel: incoming ? 'incoming' : 'outgoing',
        ),
      ),
    );
  }
}
