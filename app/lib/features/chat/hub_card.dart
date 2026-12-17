/// The Agents tab's Hub card and its picker: which device owns and lends the owner's agent seats (a Server Agent when there is one), who takes over while it is down, and a one-tap offer to use a paired Server Agent as the Hub.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';

/// The Hub's state as `GET /v1/chat/seat-hub` answers it.
class SeatHub {
  SeatHub(this.raw);

  final Map<String, dynamic> raw;

  Map? get hub => raw['hub'] as Map?;
  Map? get backup => raw['backup'] as Map?;
  Map? get serving => raw['serving'] as Map?;
  Map? get offer => raw['offer'] as Map?;
  bool get down => raw['down'] == true;
  bool get isHub => raw['is_hub'] == true;
  List<Map> get devices => [
    for (final d in (raw['devices'] as List? ?? const [])) d as Map,
  ];

  /// The device whose seats the Agents tab shows: the one serving now (null: this device).
  String? get shownHost {
    final s = serving;
    if (s == null || s['self'] == true) return null;
    return '${s['id']}';
  }

  String get shownName => '${serving?['name'] ?? 'This device'}';
}

String _deviceLine(Map d) =>
    '${d['name']}${d['server'] == true ? ' · Server Agent' : ''}';

/// The card under the Agent Hub row: who owns the seats now, and its backup.
class HubCard extends StatelessWidget {
  const HubCard({
    super.key,
    required this.hub,
    required this.onChange,
    required this.onUseOffer,
    this.card = false,
  });

  final SeatHub hub;
  final VoidCallback onChange;
  final VoidCallback onUseOffer;

  /// Wraps the tile in an [AgentsCard] (for the desktop two-column top row).
  final bool card;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final offer = hub.offer;
    Widget tile;
    if (hub.hub == null && offer != null) {
      tile = ListTile(
        key: const ValueKey('hub-offer'),
        leading: const Icon(Icons.cloud_outlined),
        title: Text('Use ${offer['name']} as your seat Hub'),
        subtitle: const Text(
          'Coordinates seat ownership and backs up updated tokens across your devices',
          maxLines: 2,
          overflow: TextOverflow.ellipsis,
        ),
        trailing: FilledButton.tonal(
          key: const ValueKey('hub-offer-use'),
          onPressed: onUseOffer,
          child: const Text('Use'),
        ),
        onTap: onChange,
      );
    } else {
      final serving = hub.serving;
      final title = hub.hub == null
          ? 'No seat Hub'
          : hub.down && serving != null
          ? '${serving['name']} is serving'
          : '${hub.hub!['name']}';
      final subtitle = hub.hub == null
          ? 'Each device keeps its own seats. Choose a Hub to sync them across devices.'
          : hub.down
          ? '${hub.hub!['name']} is not answering'
          : hub.backup == null
          ? 'Seat Hub · no backup'
          : 'Seat Hub · backup ${hub.backup!['name']}';
      tile = ListTile(
        key: const ValueKey('hub-card'),
        leading: Icon(
          hub.down
              ? Icons.cloud_off
              : hub.hub?['server'] == true
              ? Icons.cloud_outlined
              : Icons.event_seat_outlined,
          color: hub.down ? p.warning : null,
        ),
        title: Text(title, maxLines: 1, overflow: TextOverflow.ellipsis),
        subtitle: Text(subtitle, maxLines: 2, overflow: TextOverflow.ellipsis),
        trailing: const Icon(Icons.chevron_right),
        onTap: onChange,
      );
    }
    if (!card) return tile;
    return AgentsCard(
      padding: const EdgeInsets.symmetric(vertical: 2),
      child: Material(type: MaterialType.transparency, child: tile),
    );
  }
}

/// Chooses the Hub and its backup. Picking closes the sheet; nothing else is asked.
Future<void> showHubSheet(
  BuildContext context, {
  required ChatClient client,
  required SeatHub hub,
  required Future<void> Function() onChanged,
}) async {
  String hubId = '${hub.hub?['id'] ?? ''}';
  String backupId = '${hub.backup?['id'] ?? ''}';
  await showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (sheet) => SafeArea(
      child: StatefulBuilder(
        builder: (context, setState) {
          Future<void> save() async {
            try {
              await client.setSeatHub(hubId, backupId);
            } catch (_) {}
            if (sheet.mounted) Navigator.pop(sheet);
            await onChanged();
          }

          final others = [
            for (final d in hub.devices)
              if ('${d['id']}' != hubId) d,
          ];
          return SingleChildScrollView(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text('Seat Hub', style: Theme.of(context).textTheme.titleMedium),
                const SizedBox(height: 4),
                Text(
                  'Coordinates seat ownership across your devices and keeps encrypted '
                  'token backups. Devices own seats locally, sync updated tokens here, '
                  'and can claim any idle or offline device\'s seat.',
                  style: Theme.of(context).textTheme.bodySmall,
                ),
                RadioGroup<String>(
                  groupValue: hubId,
                  onChanged: (v) => setState(() {
                    hubId = v ?? '';
                    if (backupId == hubId) backupId = '';
                  }),
                  child: Column(
                    children: [
                      const RadioListTile<String>(
                        key: ValueKey('hub-none'),
                        value: '',
                        title: Text('No seat Hub'),
                        subtitle: Text('Each device keeps its own seats'),
                        dense: true,
                      ),
                      for (final d in hub.devices)
                        RadioListTile<String>(
                          key: ValueKey('hub-pick-${d['id']}'),
                          value: '${d['id']}',
                          title: Text(
                            d['self'] == true
                                ? '${d['name']} (this device)'
                                : _deviceLine(d),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          dense: true,
                        ),
                    ],
                  ),
                ),
                if (hubId.isNotEmpty && others.isNotEmpty) ...[
                  const Divider(),
                  Text(
                    'Backup',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const SizedBox(height: 4),
                  Text(
                    'Keeps encrypted recovery snapshots of your seats.',
                    style: Theme.of(context).textTheme.bodySmall,
                  ),
                  RadioGroup<String>(
                    groupValue: backupId,
                    onChanged: (v) => setState(() => backupId = v ?? ''),
                    child: Column(
                      children: [
                        const RadioListTile<String>(
                          key: ValueKey('backup-none'),
                          value: '',
                          title: Text('No backup'),
                          dense: true,
                        ),
                        for (final d in others)
                          RadioListTile<String>(
                            key: ValueKey('backup-pick-${d['id']}'),
                            value: '${d['id']}',
                            title: Text(
                              d['self'] == true
                                  ? '${d['name']} (this device)'
                                  : _deviceLine(d),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                            dense: true,
                          ),
                      ],
                    ),
                  ),
                ],
                const SizedBox(height: 8),
                Align(
                  alignment: Alignment.centerRight,
                  child: FilledButton(
                    key: const ValueKey('hub-save'),
                    onPressed: () => unawaited(save()),
                    child: const Text('Save'),
                  ),
                ),
              ],
            ),
          );
        },
      ),
    ),
  );
}
