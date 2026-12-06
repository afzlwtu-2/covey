import 'package:material_ui/material_ui.dart';

String deviceNetworkKey(Map<String, dynamic>? network) =>
    '${network?['interface']}:${network?['cidr']}:${network?['ssid']}';

class DeviceBattery {
  const DeviceBattery(this.percent, this.charging);

  static DeviceBattery? from(Object? data) {
    if (data is! Map || data['percent'] is! int) return null;
    final percent = data['percent'] as int;
    if (percent < 0 || percent > 100) return null;
    return DeviceBattery(percent, data['charging'] == true);
  }

  final int percent;
  final bool charging;
}

class DeviceBatteryLabel extends StatelessWidget {
  const DeviceBatteryLabel(this.battery, {super.key});

  final DeviceBattery battery;

  @override
  Widget build(BuildContext context) {
    final description =
        'Battery ${battery.percent}%${battery.charging ? ', charging' : ''}';
    return Tooltip(
      message: description,
      excludeFromSemantics: true,
      child: Semantics(
        label: description,
        excludeSemantics: true,
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(
              battery.charging
                  ? Icons.battery_charging_full
                  : battery.percent <= 15
                  ? Icons.battery_alert
                  : Icons.battery_std,
              size: 16,
            ),
            const SizedBox(width: 3),
            Text('${battery.percent}%'),
          ],
        ),
      ),
    );
  }
}
