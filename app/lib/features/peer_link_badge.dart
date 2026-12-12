// PeerLinkBadge: a small colour-coded chip (LAN, Tailscale, DERP, Relay…) showing the link a terminal or file manager is using to reach a paired device, read live from the agent's STATE/links records.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'chat/agents_style.dart';

/// One service's link to a peer, as `covey-core` records it in
/// `STATE/links/<peer>/<service>.json` (Go `internal/peerlink`).
class PeerLink {
  const PeerLink({
    required this.label,
    required this.tone,
    required this.transport,
    this.detail = '',
    this.network = '',
    this.open = false,
    this.seenMs = 0,
  });

  factory PeerLink.fromJson(Map json) => PeerLink(
    label: '${json['label'] ?? json['transport'] ?? 'Link'}',
    tone: '${json['tone'] ?? 'overlay'}',
    transport: '${json['transport'] ?? ''}',
    detail: '${json['detail'] ?? ''}',
    network: '${json['network'] ?? ''}',
    open: json['open'] == true,
    seenMs: (json['seen'] as num?)?.toInt() ?? 0,
  );

  final String label;

  /// `direct` (calm), `overlay` (a direct tunnel over the internet) or `relayed` (warning).
  final String tone;
  final String transport;
  final String detail;
  final String network;

  /// A running process (terminal, transfer) still uses this link.
  final bool open;
  final int seenMs;

  bool get relayed => tone == 'relayed';

  IconData get icon => switch (transport) {
    'relay' => Icons.cloud_outlined,
    'adb' => Icons.usb,
    'ssh' => Icons.vpn_key_outlined,
    'wireguard' when label == 'LAN' => Icons.lan_outlined,
    'wireguard' => Icons.vpn_lock_outlined,
    'tailnet' when relayed => Icons.cloud_sync_outlined,
    'tailnet' => Icons.hub_outlined,
    'lan' => switch (network) {
      'wifi' => Icons.wifi,
      'hotspot' => Icons.wifi_tethering,
      'wifi_direct' => Icons.wifi_protected_setup,
      'ethernet' => Icons.settings_ethernet,
      'usb' => Icons.usb,
      _ => Icons.lan_outlined,
    },
    _ => Icons.link,
  };

  /// The tooltip: what the link is, then whether it is in use or when it was last used.
  String describe(DateTime now) {
    final age = now.millisecondsSinceEpoch - seenMs;
    final when = open
        ? 'In use'
        : seenMs <= 0
        ? 'Last used'
        : age < 60000
        ? 'Used just now'
        : age < 3600000
        ? 'Last used ${age ~/ 60000} min ago'
        : age < 86400000
        ? 'Last used ${age ~/ 3600000} h ago'
        : 'Last used ${age ~/ 86400000} d ago';
    return [if (detail.isNotEmpty) detail, when].join('\n');
  }
}

/// Reads a peer's links by service (`files`, `ssh`, `desktop`).
typedef PeerLinkReader = Future<Map<String, PeerLink>> Function(String peer);

/// The reader for [core]: the agent's link files, read directly (no process start), so the
/// badge can refresh every few seconds. Null when the core has no local state folder.
PeerLinkReader? peerLinkReaderFor(CoreBridge core) {
  if (core is! LocalCore || core.stateDir.isEmpty) return null;
  return (peer) => readPeerLinks(core.stateDir, peer);
}

final _peerId = RegExp(r'^[0-9a-f]{64}$');

/// Reads `STATE/links/<peer>/*.json`; a held link whose heartbeat stopped reads as closed,
/// matching Go's `peerlink.Read`.
Future<Map<String, PeerLink>> readPeerLinks(
  String stateDir,
  String peer, {
  DateTime? now,
}) async {
  final id = peer.toLowerCase();
  if (!_peerId.hasMatch(id)) return const {};
  final at = (now ?? DateTime.now()).millisecondsSinceEpoch;
  final links = <String, PeerLink>{};
  for (final service in const ['files', 'ssh', 'desktop', 'chat']) {
    try {
      final raw = await File('$stateDir/links/$id/$service.json')
          .readAsString();
      final json = jsonDecode(raw) as Map;
      final link = PeerLink.fromJson(json);
      // Go peerlink.StaleAfter: three missed 15 s heartbeats.
      links[service] = link.open && at - link.seenMs > 45000
          ? PeerLink.fromJson({...json, 'open': false})
          : link;
    } catch (_) {
      // No record yet, or one being replaced: keep what the badge shows.
    }
  }
  return links;
}

/// A compact chip with the link [service] uses to reach [peer], refreshed every few seconds
/// while it is on screen. Relayed links are amber, direct LAN green, tunnels blue. Long-press
/// (or tap without [onTap]) shows the detail; it turns into an icon when space is short.
class PeerLinkBadge extends StatefulWidget {
  const PeerLinkBadge({
    super.key,
    required this.peer,
    required this.service,
    this.core,
    this.reader,
    this.onTap,
    this.tapTooltip,
    this.placeholder,
    this.interval = const Duration(seconds: 3),
  });

  final String peer;
  final String service;
  final CoreBridge? core;

  /// Overrides how links are read (tests).
  final PeerLinkReader? reader;
  final VoidCallback? onTap;

  /// What a tap does, added to the tooltip ("Connection method").
  final String? tapTooltip;

  /// Shown until a link has been recorded for this peer and service.
  final Widget? placeholder;
  final Duration interval;

  /// Replaces the file reader for every badge without its own [reader] (widget tests).
  @visibleForTesting
  static PeerLinkReader? debugReader;

  @override
  State<PeerLinkBadge> createState() => _PeerLinkBadgeState();
}

const _pillPadding = EdgeInsets.symmetric(horizontal: 6, vertical: 3);

/// The width the pill needs for [label] at AgentsPill's text style: padding, icon, gap, word.
double _pillWidth(BuildContext context, String label) {
  final painter = TextPainter(
    // The same style AgentsPill's Text resolves to: the theme's font, at 11 px bold.
    text: TextSpan(
      text: label,
      style: DefaultTextStyle.of(context).style.merge(
        const TextStyle(fontSize: 11, fontWeight: FontWeight.w700, height: 1.2),
      ),
    ),
    maxLines: 1,
    textDirection: TextDirection.ltr,
    textScaler: MediaQuery.textScalerOf(context),
  )..layout();
  final width =
      _pillPadding.horizontal + 12 + 4 + painter.width.ceilToDouble() + 2;
  painter.dispose();
  return width;
}

class _PeerLinkBadgeState extends State<PeerLinkBadge> {
  PeerLink? _link;
  Timer? _timer;
  bool _reading = false;

  PeerLinkReader? get _reader =>
      widget.reader ??
      PeerLinkBadge.debugReader ??
      (widget.core == null ? null : peerLinkReaderFor(widget.core!));

  @override
  void initState() {
    super.initState();
    unawaited(_read());
    _timer = Timer.periodic(widget.interval, (_) {
      // Hidden (an offstage terminal, a covered route): skip the read.
      if (mounted && TickerMode.valuesOf(context).enabled) unawaited(_read());
    });
  }

  @override
  void didUpdateWidget(PeerLinkBadge old) {
    super.didUpdateWidget(old);
    if (old.peer != widget.peer || old.service != widget.service) {
      _link = null;
      unawaited(_read());
    }
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  Future<void> _read() async {
    final reader = _reader;
    if (reader == null || _reading) return;
    _reading = true;
    final peer = widget.peer, service = widget.service;
    try {
      final link = (await reader(peer))[service];
      if (!mounted || peer != widget.peer || service != widget.service) return;
      if (link != null &&
          (_link == null ||
              link.label != _link!.label ||
              link.tone != _link!.tone ||
              link.detail != _link!.detail ||
              link.open != _link!.open ||
              link.seenMs ~/ 60000 != _link!.seenMs ~/ 60000)) {
        setState(() => _link = link);
      }
    } catch (_) {
      // Keep the last link shown.
    } finally {
      _reading = false;
    }
  }

  @override
  Widget build(BuildContext context) {
    final link = _link;
    if (link == null) return widget.placeholder ?? const SizedBox.shrink();
    final p = AgentsPalette.of(context);
    final color = switch (link.tone) {
      'direct' => p.success,
      'relayed' => p.warning,
      _ => p.working,
    };
    // A link no longer in use and not refreshed for a while is history: dim it.
    final stale =
        !link.open &&
        DateTime.now().millisecondsSinceEpoch - link.seenMs > 600000;
    final message = [
      link.describe(DateTime.now()),
      if (widget.tapTooltip != null) 'Tap: ${widget.tapTooltip}',
    ].join('\n');
    return Semantics(
      container: true,
      label: 'Link: ${link.label}',
      button: widget.onTap != null,
      excludeSemantics: true,
      child: Tooltip(
        key: ValueKey('peer-link-${widget.service}-${link.label}'),
        message: message,
        triggerMode: widget.onTap == null
            ? TooltipTriggerMode.tap
            : TooltipTriggerMode.longPress,
        child: InkWell(
          borderRadius: BorderRadius.circular(999),
          onTap: widget.onTap,
          child: Opacity(
            opacity: stale ? 0.6 : 1,
            child: LayoutBuilder(
              builder: (context, box) {
                final needed = _pillWidth(context, link.label);
                return needed <= box.maxWidth
                    // Bounded, so the pill's row never sees an unbounded width.
                    ? ConstrainedBox(
                        constraints: BoxConstraints(maxWidth: needed),
                        child: AgentsPill(
                          key: const ValueKey('peer-link-pill'),
                          label: link.label,
                          color: color,
                          icon: link.icon,
                          padding: _pillPadding,
                        ),
                      )
                    // Not enough room for the word: the coloured icon alone (never a cut word).
                    : Container(
                        key: const ValueKey('peer-link-icon'),
                        width: 24,
                        height: 24,
                        decoration: BoxDecoration(
                          color: color.withValues(alpha: 0.14),
                          shape: BoxShape.circle,
                        ),
                        child: Icon(link.icon, size: 14, color: color),
                      );
              },
            ),
          ),
        ),
      ),
    );
  }
}
