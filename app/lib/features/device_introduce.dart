import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'device_groups.dart';
import '../core/ui_helpers.dart';

/// On a paired device's page: pair that device with another of my devices through this one, so
/// the two need no invitation. This device vouches for each to the other (each must have given
/// this device the "Introduce my other devices" access), and what the device gets on the other
/// is never more than this device has there.
class DeviceIntroduceCard extends StatefulWidget {
  const DeviceIntroduceCard({
    super.key,
    required this.core,
    required this.peer,
    this.onDone,
  });

  /// The device whose page this is.
  final Map<String, dynamic> peer;

  final CoreBridge core;
  final VoidCallback? onDone;

  @override
  State<DeviceIntroduceCard> createState() => _DeviceIntroduceCardState();
}

class _DeviceIntroduceCardState extends State<DeviceIntroduceCard> {
  String? busyId;
  String? message;
  bool failed = false;
  List<Map<String, dynamic>> others = const [];

  @override
  void initState() {
    super.initState();
    unawaited(_loadOthers());
  }

  Future<void> _loadOthers() async {
    try {
      final all = await widget.core.run(['peers']) as List;
      if (!mounted) return;
      setState(() {
        others = [
          for (final p in all)
            if ((p as Map)['status'] == 'paired') Map<String, dynamic>.from(p),
        ];
      });
    } catch (_) {}
  }

  String get _id => '${widget.peer['id']}';
  String get _name => '${widget.peer['name']}';
  String _short(String id) => id.length > 8 ? id.substring(0, 8) : id;

  Future<void> _introduce(Map<String, dynamic> other) async {
    final otherId = '${other['id']}';
    final otherName = '${other['name']}';
    DeviceGroups groups;
    try {
      groups = await DeviceGroups.load(widget.core);
    } catch (e) {
      setState(() {
        failed = true;
        message = plainError(e);
      });
      return;
    }
    if (!mounted) return;
    var group = groups.byId('owner') ?? groups.groups.first;
    final go = await showDialog<DeviceGroup>(
      context: context,
      builder: (d) => StatefulBuilder(
        builder: (d, setLocal) => AlertDialog(
          key: const ValueKey('introduce-dialog'),
          title: Text(
            'Pair $_name (${_short(_id)}) with $otherName (${_short(otherId)})?',
          ),
          content: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                'This device vouches for each to the other, so $_name and $otherName can connect with no invitation. Each gets at most the access this device has on the other.',
              ),
              const SizedBox(height: 12),
              DropdownButtonFormField<String>(
                key: const ValueKey('introduce-group'),
                initialValue: group.id,
                decoration: const InputDecoration(labelText: 'Group'),
                items: [
                  for (final g in groups.groups)
                    DropdownMenuItem(value: g.id, child: Text(g.name)),
                ],
                onChanged: (v) =>
                    setLocal(() => group = groups.byId(v) ?? group),
              ),
            ],
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(d),
              child: const Text('Cancel'),
            ),
            FilledButton(
              key: const ValueKey('introduce-confirm'),
              onPressed: () => Navigator.pop(d, group),
              child: const Text('Pair them'),
            ),
          ],
        ),
      ),
    );
    if (go == null || !mounted) return;
    setState(() {
      busyId = otherId;
      message = null;
      failed = false;
    });
    var addedOnOther = false;
    try {
      // Each device is told about the other; if the second fails the first is taken back.
      final first = await widget.core.run([
        'introduce',
        otherId,
        _id,
        '--group',
        go.id,
      ]) as Map;
      // Only take back what this call added, never an existing pairing.
      addedOnOther = first['status'] == 'introduced';
      await widget.core.run(['introduce', _id, otherId, '--group', go.id]);
      if (!mounted) return;
      setState(() {
        message = '$_name and $otherName are paired.';
        failed = false;
      });
      widget.onDone?.call();
    } catch (e) {
      if (addedOnOther) {
        try {
          await widget.core.run(['introduce', otherId, _id, '--remove']);
        } catch (_) {}
      }
      if (mounted) {
        setState(() {
          failed = true;
          message = _friendly('$e', otherName);
        });
      }
    } finally {
      if (mounted) setState(() => busyId = null);
    }
  }

  String _friendly(String raw, String otherName) {
    if (raw.contains('introduce_not_allowed') || raw.contains('403')) {
      return 'A device refused. Turn on “Introduce my other devices” for this device in $_name’s and $otherName’s access lists (under More), then try again.';
    }
    return raw.replaceFirst('Exception: ', '');
  }

  @override
  Widget build(BuildContext context) {
    final candidates = [
      for (final o in others)
        if ('${o['id']}' != _id && o['status'] == 'paired') o,
    ];
    if (candidates.isEmpty) return const SizedBox.shrink();
    return Card(
      key: const ValueKey('device-introduce-card'),
      margin: const EdgeInsets.only(bottom: 12),
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              'Pair with my other devices',
              style: Theme.of(context).textTheme.titleMedium,
            ),
            const SizedBox(height: 4),
            const Text(
              'Connect this device to another of your devices through this one, with no second invitation.',
            ),
            const SizedBox(height: 8),
            for (final o in candidates)
              ListTile(
                key: ValueKey('introduce-${o['id']}'),
                contentPadding: EdgeInsets.zero,
                leading: const Icon(Icons.link),
                title: Text('${o['name']}'),
                subtitle: Text(_short('${o['id']}')),
                trailing: busyId == '${o['id']}'
                    ? const SizedBox(
                        width: 24,
                        height: 24,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.chevron_right),
                onTap: busyId != null ? null : () => _introduce(o),
              ),
            if (message != null)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Text(
                  message!,
                  key: const ValueKey('introduce-message'),
                  style: TextStyle(
                    color: failed
                        ? Theme.of(context).colorScheme.error
                        : Theme.of(context).colorScheme.primary,
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}
