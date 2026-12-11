// Ring, notify or vibrate a paired device (to find it or get attention), from its details page or from Home.
import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'device_alerts.dart' show agentErrorText;

/// The ways a paired device can be rung, as `covey ring PEER MODE` takes them.
enum RingMode {
  ring(
    'ring',
    'Ring',
    Icons.notifications_active_outlined,
    'Alarm sound at full volume, even on silent, until a button is pressed',
  ),
  notify(
    'notify',
    'Notify',
    Icons.notifications_outlined,
    'A notification with its normal sound',
  ),
  vibrate(
    'vibrate',
    'Vibrate',
    Icons.vibration,
    'A few seconds of vibration, even on silent',
  ),
  stop(
    'stop',
    'Stop ringing',
    Icons.notifications_off_outlined,
    'Silence a ring started from here',
  );

  const RingMode(this.arg, this.label, this.icon, this.detail);
  final String arg;
  final String label;
  final IconData icon;
  final String detail;
}

/// Sends one ring request and returns what happened, in words. A dozing phone is woken
/// through its relay first, so this can take a few seconds.
Future<({bool ok, String text})> sendRing(
  CoreBridge core, {
  required String peerId,
  required String name,
  required RingMode mode,
}) async {
  try {
    await core.run(['ring', peerId, mode.arg]);
    return (
      ok: true,
      text: switch (mode) {
        RingMode.ring => '$name is ringing. Any button on it stops the ring.',
        RingMode.notify => '$name got a notification.',
        RingMode.vibrate => '$name is vibrating.',
        RingMode.stop => '$name stopped ringing.',
      },
    );
  } catch (e) {
    return (ok: false, text: 'Could not reach $name: ${agentErrorText(e)}');
  }
}

/// [sendRing] with the progress and result in a snack bar.
Future<bool> ringDevice(
  BuildContext context,
  CoreBridge core, {
  required String peerId,
  required String name,
  required RingMode mode,
}) async {
  final messenger = ScaffoldMessenger.maybeOf(context);
  messenger?.showSnackBar(
    SnackBar(
      content: Text('${mode.label}: reaching $name…'),
      duration: const Duration(seconds: 2),
    ),
  );
  final r = await sendRing(core, peerId: peerId, name: name, mode: mode);
  messenger?.hideCurrentSnackBar();
  messenger?.showSnackBar(SnackBar(content: Text(r.text)));
  return r.ok;
}

/// The "Find" button on a device's page: a menu of ring modes.
class DeviceRingButton extends StatelessWidget {
  const DeviceRingButton({
    super.key,
    required this.core,
    required this.peerId,
    required this.name,
    this.enabled = true,
  });

  final CoreBridge core;
  final String peerId;
  final String name;
  final bool enabled;

  @override
  Widget build(BuildContext context) {
    return PopupMenuButton<RingMode>(
      key: const ValueKey('device-ring'),
      enabled: enabled,
      tooltip: 'Ring, notify or vibrate $name',
      onSelected: (mode) => unawaited(
        ringDevice(context, core, peerId: peerId, name: name, mode: mode),
      ),
      itemBuilder: (_) => [
        for (final mode in RingMode.values)
          PopupMenuItem(
            key: ValueKey('device-ring-${mode.arg}'),
            value: mode,
            child: ListTile(
              contentPadding: EdgeInsets.zero,
              leading: Icon(mode.icon),
              title: Text(mode.label),
              subtitle: Text(mode.detail),
            ),
          ),
      ],
      child: IgnorePointer(
        child: FilledButton.tonalIcon(
          onPressed: enabled ? () {} : null,
          icon: const Icon(Icons.notifications_active_outlined),
          label: const Text('Find'),
        ),
      ),
    );
  }
}

/// Home's "Find a device" sheet: every paired device with Ring, Notify and Vibrate.
Future<void> showRingDevicesSheet(
  BuildContext context,
  CoreBridge core,
  List<dynamic> peers,
) {
  final paired = [
    for (final p in peers)
      if (p is Map && p['status'] == 'paired') p,
  ];
  final status = <String, String>{};
  return showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    builder: (sheet) => StatefulBuilder(
      builder: (sheet, setSheet) => SafeArea(
        child: ListView(
          key: const ValueKey('ring-devices-sheet'),
          shrinkWrap: true,
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
          children: [
            Text('Find a device', style: Theme.of(sheet).textTheme.titleLarge),
            const SizedBox(height: 4),
            Text(
              'A ring plays at full volume even on silent. Any button on that device stops it.',
              style: Theme.of(sheet).textTheme.bodySmall,
            ),
            const SizedBox(height: 8),
            if (paired.isEmpty) const Text('No paired devices yet.'),
            for (final p in paired)
              ListTile(
                key: ValueKey('ring-device-${p['id']}'),
                contentPadding: EdgeInsets.zero,
                title: Text('${p['name'] ?? p['id']}'),
                subtitle: status['${p['id']}'] == null
                    ? null
                    : Text(status['${p['id']}']!),
                trailing: Wrap(
                  children: [
                    for (final mode in RingMode.values)
                      IconButton(
                        key: ValueKey('ring-device-${p['id']}-${mode.arg}'),
                        tooltip: mode.label,
                        icon: Icon(mode.icon),
                        onPressed: () async {
                          final id = '${p['id']}';
                          final name = '${p['name'] ?? 'the device'}';
                          setSheet(
                            () => status[id] = '${mode.label}: reaching $name…',
                          );
                          final r = await sendRing(
                            core,
                            peerId: id,
                            name: name,
                            mode: mode,
                          );
                          if (sheet.mounted) {
                            setSheet(() => status[id] = r.text);
                          }
                        },
                      ),
                  ],
                ),
              ),
          ],
        ),
      ),
    ),
  );
}
