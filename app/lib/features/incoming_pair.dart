// Asks whether a device that wants to pair is the right one, and whether it may use files here.
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'addons.dart';

class IncomingPairDialog extends StatefulWidget {
  const IncomingPairDialog({super.key, required this.core, required this.peer});
  final CoreBridge core;
  final Map<String, dynamic> peer;
  @override
  State<IncomingPairDialog> createState() => _IncomingPairDialogState();
}

class _IncomingPairDialogState extends State<IncomingPairDialog> {
  bool downloads = false;
  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text('Pair with ${widget.peer['name']}?'),
    content: SingleChildScrollView(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          const Text('Verify this fingerprint on the requesting device.'),
          const SizedBox(height: 12),
          SelectableText('${widget.peer['id']}'),
          if (accessAvailable(widget.core, 'files:read'))
            CheckboxListTile(
              value: downloads,
              onChanged: (v) => setState(() => downloads = v ?? false),
              title: const Text('Also let it use my files'),
              subtitle: const Text(
                'Every service starts off. Turn on what it needs in Access on the device’s page.',
              ),
            ),
        ],
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        onPressed: () => Navigator.pop(context, downloads),
        child: const Text('Approve pairing'),
      ),
    ],
  );
}
