import 'package:material_ui/material_ui.dart';

import '../core/links.dart';

String deviceNetworkKey(Map<String, dynamic>? network) =>
    '${network?['interface']}:${network?['cidr']}:${network?['ssid']}';

const _kShortMonths = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
];

String formatCompactHandshakeTime(DateTime time, {DateTime? now}) {
  final local = time.toLocal();
  final ref = (now ?? DateTime.now()).toLocal();
  final diff = ref.difference(local);
  if (diff.inSeconds < 60) {
    final secs = diff.inSeconds < 0 ? 0 : diff.inSeconds;
    return '${secs}s ago';
  }
  if (diff.inMinutes < 60) return '${diff.inMinutes}m ago';
  if (diff.inHours < 24) return '${diff.inHours}h ago';
  final month = _kShortMonths[local.month - 1];
  final hh = local.hour.toString().padLeft(2, '0');
  final mm = local.minute.toString().padLeft(2, '0');
  if (local.year != ref.year) {
    return '$month ${local.day} ${local.year}, $hh:$mm';
  }
  return '$month ${local.day}, $hh:$mm';
}

String? deviceHandshakeText(
  BuildContext context,
  Map? reading, {
  DateTime? now,
}) {
  final seconds = (reading?['last_handshake_at'] as num?)?.toInt() ?? 0;
  if (seconds <= 0) return null;
  final time = DateTime.fromMillisecondsSinceEpoch(seconds * 1000);
  final route = switch (reading?['last_handshake_transport'] ??
      reading?['transport']) {
    'lan' || 'direct-lan-v1' => 'LAN',
    'relay' => 'Relay',
    'tailnet' || 'tsnet-v1' || 'tailscaled-v1' => 'Tailscale',
    'wireguard' || 'wireguard-v1' => 'WireGuard',
    'adb' => 'USB',
    'ssh' => 'SSH',
    final other => pluginLinkName(other),
  };
  final when = formatCompactHandshakeTime(time, now: now);
  return route == null
      ? 'Last handshake: $when'
      : 'Last handshake: $route · $when';
}

class DeviceBattery {
  const DeviceBattery(this.percent, this.charging, {bool plugged = false})
    : plugged = plugged || charging;

  static DeviceBattery? from(Object? data) {
    if (data is! Map || data['percent'] is! int) return null;
    final percent = data['percent'] as int;
    if (percent < 0 || percent > 100) return null;
    return DeviceBattery(
      percent,
      data['charging'] == true,
      plugged: data['plugged'] == true,
    );
  }

  final int percent;
  final bool charging;

  /// External power is connected, also when the battery is full or a charge
  /// limit holds it and it is not charging.
  final bool plugged;
}

class DeviceBatteryLabel extends StatelessWidget {
  const DeviceBatteryLabel(this.battery, {super.key});

  final DeviceBattery battery;

  @override
  Widget build(BuildContext context) {
    final description =
        'Battery ${battery.percent}%${battery.charging
            ? ', charging'
            : battery.plugged
            ? ', plugged in'
            : ''}';
    return Tooltip(
      message: description,
      excludeFromSemantics: true,
      child: Semantics(
        label: description,
        excludeSemantics: true,
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            BatteryGlyph(battery),
            const SizedBox(width: 3),
            Text('${battery.percent}%'),
          ],
        ),
      ),
    );
  }
}

/// A battery filled to its level, with a bolt inside while charging and a plug
/// inside while external power is connected without charging.
class BatteryGlyph extends StatelessWidget {
  const BatteryGlyph(this.battery, {super.key, this.size = 16});

  final DeviceBattery battery;
  final double size;

  @override
  Widget build(BuildContext context) {
    final color =
        IconTheme.of(context).color ??
        DefaultTextStyle.of(context).style.color ??
        Colors.white;
    final low = battery.percent <= 15 && !battery.plugged;
    return SizedBox.square(
      dimension: size,
      child: CustomPaint(
        key: ValueKey(
          battery.charging
              ? 'battery-charging'
              : battery.plugged
              ? 'battery-plugged'
              : 'battery-level',
        ),
        painter: _BatteryPainter(
          level: battery.percent / 100,
          color: low ? Theme.of(context).colorScheme.error : color,
          symbol: battery.charging
              ? _BatterySymbol.bolt
              : battery.plugged
              ? _BatterySymbol.plug
              : _BatterySymbol.none,
        ),
      ),
    );
  }
}

enum _BatterySymbol { none, bolt, plug }

class _BatteryPainter extends CustomPainter {
  _BatteryPainter({
    required this.level,
    required this.color,
    required this.symbol,
  });

  final double level;
  final Color color;
  final _BatterySymbol symbol;

  // Drawn on a 16 × 16 grid like the Material battery icons.
  static final _bolt = Path()
    ..moveTo(8.9, 4.6)
    ..lineTo(5.6, 9.4)
    ..lineTo(7.9, 9.4)
    ..lineTo(7.1, 13.4)
    ..lineTo(10.4, 8.4)
    ..lineTo(8.1, 8.4)
    ..close();

  static final _plug = Path()
    ..addRect(const Rect.fromLTWH(6.3, 4.8, 1.1, 2.2))
    ..addRect(const Rect.fromLTWH(8.6, 4.8, 1.1, 2.2))
    ..addRRect(
      RRect.fromRectAndRadius(
        const Rect.fromLTWH(5.5, 7, 5, 3.2),
        const Radius.circular(1.2),
      ),
    )
    ..addRect(const Rect.fromLTWH(7.4, 10.2, 1.2, 2.8));

  @override
  void paint(Canvas canvas, Size size) {
    canvas.scale(size.width / 16, size.height / 16);
    canvas.saveLayer(const Rect.fromLTWH(0, 0, 16, 16), Paint());
    final fill = Paint()..color = color;
    final outline = Paint()
      ..color = color
      ..style = PaintingStyle.stroke
      ..strokeWidth = 1.3;
    canvas.drawRRect(
      RRect.fromRectAndRadius(
        const Rect.fromLTWH(6, 0.8, 4, 1.8),
        const Radius.circular(0.5),
      ),
      fill,
    );
    canvas.drawRRect(
      RRect.fromRectAndRadius(
        const Rect.fromLTWH(3.9, 2.4, 8.2, 12.8),
        const Radius.circular(1.4),
      ),
      outline,
    );
    final inside = const Rect.fromLTWH(5.4, 3.9, 5.2, 9.8);
    final height = inside.height * level.clamp(0.0, 1.0);
    if (height > 0) {
      canvas.drawRect(
        Rect.fromLTRB(
          inside.left,
          inside.bottom - height,
          inside.right,
          inside.bottom,
        ),
        fill,
      );
    }
    final mark = switch (symbol) {
      _BatterySymbol.bolt => _bolt,
      _BatterySymbol.plug => _plug,
      _BatterySymbol.none => null,
    };
    if (mark != null) {
      // Cut out of the filled part, solid over the empty part, so the symbol
      // reads at every level.
      final top = inside.bottom - height;
      canvas.save();
      canvas.clipRect(Rect.fromLTRB(0, top, 16, 16));
      canvas.drawPath(mark, Paint()..blendMode = BlendMode.clear);
      canvas.restore();
      canvas.save();
      canvas.clipRect(Rect.fromLTRB(0, 0, 16, top));
      canvas.drawPath(mark, fill);
      canvas.restore();
    }
    canvas.restore();
  }

  @override
  bool shouldRepaint(_BatteryPainter old) =>
      old.level != level || old.color != color || old.symbol != symbol;
}
