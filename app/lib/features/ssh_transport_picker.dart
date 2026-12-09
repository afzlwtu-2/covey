import 'package:material_ui/material_ui.dart';

import 'network_rules.dart';

/// Renders the available SSH transport choices consistently across SSH screens.
class SshTransportSelector extends StatelessWidget {
  const SshTransportSelector({
    super.key,
    required this.transport,
    required this.rules,
    required this.runtime,
    required this.onTransportChanged,
    this.enabled = true,
    this.allowAuto = true,
    this.compact = false,
  });

  final String transport;
  final NetworkRules rules;
  final Map<String, dynamic> runtime;
  final ValueChanged<String> onTransportChanged;
  final bool enabled;
  final bool allowAuto, compact;

  @override
  Widget build(BuildContext context) {
    final usbConnected = (runtime['usb'] as Map?)?['usb_adb_connected'] == true;
    final items = <DropdownMenuItem<String>>[
      if (allowAuto ||
          transport == 'auto' ||
          (!rules.allows('direct') && !rules.allows('tailnet') && compact))
        const DropdownMenuItem(value: 'auto', child: Text('Automatic')),
      if (rules.allows('direct') || transport == 'direct')
        const DropdownMenuItem(value: 'direct', child: Text('Direct')),
      if (rules.allows('tailnet') || transport == 'tailnet')
        const DropdownMenuItem(value: 'tailnet', child: Text('Tailscale')),
      if ((!compact && rules.allows('wireguard')) || transport == 'wireguard')
        const DropdownMenuItem(
          value: 'wireguard',
          child: Text('WireGuard — configuration required'),
        ),
      if ((!compact && rules.allows('adb') && usbConnected) ||
          transport == 'adb')
        const DropdownMenuItem(
          value: 'adb',
          child: Text('ADB — loopback port mapping'),
        ),
    ];
    final current = items.any((item) => item.value == transport)
        ? transport
        : (items.first.value ?? 'direct');
    return DropdownButtonFormField<String>(
      key: const ValueKey('ssh-transport-dropdown'),
      isExpanded: true,
      initialValue: current,
      decoration: const InputDecoration(labelText: 'Transport'),
      items: items,
      onChanged: !enabled
          ? null
          : (value) {
              if (value != null) onTransportChanged(value);
            },
    );
  }
}
