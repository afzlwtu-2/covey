// The Agent Hub's move into one folder (~/.afzl-covey): the status card on the Hub screen and the review sheet that scans, moves, repairs links and undoes.
import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';

/// The hub's folder state on the Hub screen: a move to review, agents that miss the
/// rules, or nothing at all when every link is in place.
class HubMigrationCard extends StatelessWidget {
  const HubMigrationCard({
    super.key,
    required this.migration,
    required this.client,
    required this.host,
    required this.onChanged,
  });

  final Map migration;
  final ChatClient client;
  final String? host;
  final VoidCallback onChanged;

  static List<Map> links(Map m) => [
    for (final l in (m['links'] as List?) ?? const [])
      if (l is Map) l,
  ];

  static List<Map> broken(Map m) => [
    for (final l in links(m))
      if (l['state'] == 'missing' ||
          l['state'] == 'old' ||
          l['state'] == 'broken')
        l,
  ];

  static Map? undoable(Map m) {
    final now = DateTime.now().millisecondsSinceEpoch;
    for (final r in (m['rollbacks'] as List?) ?? const []) {
      if (r is Map &&
          r['undone'] != true &&
          ((r['expires'] as num?) ?? 0) > now) {
        return r;
      }
    }
    return null;
  }

  /// Whether the card has anything to say.
  static bool shows(Map? m) {
    if (m == null) return false;
    if (m['migrated'] == true) {
      return broken(m).isNotEmpty || undoable(m) != null;
    }
    // Nothing in the old places (a new device): no move to offer.
    return ((m['old_paths'] as List?) ?? const []).isNotEmpty ||
        undoable(m) != null;
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final migrated = migration['migrated'] == true;
    final missing = broken(migration);
    final undo = undoable(migration);
    final String title;
    final String body;
    if (!migrated) {
      title = 'Move the agents\' files into one folder';
      body =
          'Rules, memories, guides and sessions go into ${_tilde(migration['hub'])}, and '
          'every agent reads the same rules from there. You can undo it for 7 days.';
    } else if (missing.isNotEmpty) {
      title = missing.length == 1
          ? '1 agent does not read the hub\'s rules'
          : '${missing.length} agents do not read the hub\'s rules';
      body = missing.map((l) => '${l['agent']}').toSet().join(', ');
    } else {
      title = 'Agents\' files are in ${_tilde(migration['hub'])}';
      body =
          'Undo is available until ${_date(undo?['expires'])}; the old paths still work until then.';
    }
    return AgentsCard(
      key: const ValueKey('hub-migration'),
      color: migrated && missing.isEmpty ? null : p.warningBg,
      padding: const EdgeInsets.fromLTRB(12, 10, 12, 8),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(
                migrated && missing.isEmpty
                    ? Icons.folder_special_outlined
                    : Icons.drive_file_move_outline,
                size: 18,
                color: migrated && missing.isEmpty ? p.primary : p.warning,
              ),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  title,
                  style: TextStyle(
                    fontWeight: FontWeight.w600,
                    color: p.foreground,
                  ),
                ),
              ),
            ],
          ),
          const SizedBox(height: 4),
          Text(body, style: TextStyle(fontSize: 12, color: p.muted)),
          Align(
            alignment: Alignment.centerRight,
            child: Wrap(
              spacing: 4,
              children: [
                if (migrated && undo != null)
                  TextButton(
                    key: const ValueKey('hub-migration-undo'),
                    onPressed: () => unawaited(_undo(context, '${undo['id']}')),
                    child: const Text('Undo'),
                  ),
                if (migrated && missing.isNotEmpty)
                  FilledButton.tonal(
                    key: const ValueKey('hub-links-repair'),
                    onPressed: () => unawaited(_repair(context)),
                    child: const Text('Repair'),
                  ),
                if (!migrated)
                  FilledButton.tonal(
                    key: const ValueKey('hub-migration-review'),
                    onPressed: () => unawaited(_review(context)),
                    child: const Text('Review'),
                  ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Future<void> _review(BuildContext context) async {
    final done = await showModalBottomSheet<bool>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (_) => HubMigrateSheet(client: client, host: host),
    );
    if (done == true) onChanged();
  }

  Future<void> _repair(BuildContext context) async {
    final messenger = ScaffoldMessenger.maybeOf(context);
    try {
      await client.hubRepairLinks(host);
      messenger?.showSnackBar(
        const SnackBar(content: Text('Every agent reads the hub\'s rules')),
      );
    } catch (e) {
      messenger?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
    }
    onChanged();
  }

  Future<void> _undo(BuildContext context, String id) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: const Text('Undo the move?'),
        content: const Text(
          'The files go back to ~/AGENTS.md, ~/AGENTSMD and ~/@TempAgentSessions, and each '
          'agent\'s rules link is put back as it was. The hub\'s copies are kept aside.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('hub-migration-undo-confirm'),
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Undo'),
          ),
        ],
      ),
    );
    if (ok != true || !context.mounted) return;
    final messenger = ScaffoldMessenger.maybeOf(context);
    try {
      await client.hubMigrateUndo(host, id);
      messenger?.showSnackBar(const SnackBar(content: Text('Move undone')));
    } catch (e) {
      messenger?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
    }
    onChanged();
  }
}

/// Scan → review → move. Pops true once the files moved.
class HubMigrateSheet extends StatefulWidget {
  const HubMigrateSheet({super.key, required this.client, required this.host});

  final ChatClient client;
  final String? host;

  @override
  State<HubMigrateSheet> createState() => _HubMigrateSheetState();
}

class _HubMigrateSheetState extends State<HubMigrateSheet> {
  Map<String, dynamic>? _scan;
  Object? _error;
  bool _moving = false;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final s = await widget.client.hubMigrateScan(widget.host);
      if (mounted) setState(() => _scan = s);
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _move() async {
    setState(() {
      _moving = true;
      _error = null;
    });
    try {
      await widget.client.hubMigrate(widget.host);
      if (mounted) Navigator.pop(context, true);
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = e;
          _moving = false;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final s = _scan;
    final moves = [
      for (final m in (s?['moves'] as List?) ?? const [])
        if (m is Map) m,
    ];
    final count = <String, int>{};
    for (final m in moves) {
      count['${m['kind']}'] = (count['${m['kind']}'] ?? 0) + 1;
    }
    final links = s == null ? const <Map>[] : HubMigrationCard.links(s);
    final conflicts = [
      for (final c in (s?['conflicts'] as List?) ?? const []) '$c',
    ];
    final plaintext = [
      for (final c in (s?['plaintext'] as List?) ?? const []) '$c',
    ];
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.85,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Flexible(
              child: ListView(
                key: const ValueKey('hub-migrate-sheet'),
                shrinkWrap: true,
                padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
                children: [
                  Text(
                    'Move into ${_tilde(s?['hub'] ?? '~/.afzl-covey')}',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const SizedBox(height: 8),
                  if (s == null && _error == null)
                    const Padding(
                      padding: EdgeInsets.all(24),
                      child: Center(child: CircularProgressIndicator()),
                    ),
                  if (s != null) ...[
                    Text(
                      '${s['files']} files · ${_size((s['bytes'] as num?) ?? 0)}, each checked after the copy.',
                      style: TextStyle(color: p.foreground),
                    ),
                    const SizedBox(height: 6),
                    for (final e in const [
                      ('rules', 'AGENTS.md', 'AGENTS.md'),
                      ('memories', 'Memories', 'memories/'),
                      ('guides', 'Guides', 'guides/'),
                      ('sessions', 'Session files', 'sessions/'),
                    ])
                      if ((count[e.$1] ?? 0) > 0)
                        _line(p, '${e.$2} · ${count[e.$1]}', '→ ${e.$3}'),
                    const SizedBox(height: 10),
                    Text(
                      'Agents',
                      style: TextStyle(
                        fontWeight: FontWeight.w600,
                        color: p.foreground,
                      ),
                    ),
                    for (final l in links)
                      _line(p, '${l['agent']}', switch ('${l['state']}') {
                        'ok' => 'already reads the hub',
                        'custom' => 'keeps its own rules (${l['now'] ?? ''})',
                        'conflict' => 'left alone',
                        _ =>
                          l['kind'] == 'import'
                              ? 'imports ${l['want']}'
                              : 'links to the hub\'s AGENTS.md',
                      }),
                    const SizedBox(height: 10),
                    Text(
                      'Paths inside AGENTS.md, memories and guides change to the new folder. '
                      '~/AGENTS.md is removed; ~/AGENTSMD and ~/@TempAgentSessions keep working '
                      'as links for 7 days, and Undo puts everything back until then.',
                      style: TextStyle(fontSize: 12, color: p.muted),
                    ),
                    if (plaintext.isNotEmpty) ...[
                      const SizedBox(height: 8),
                      Text(
                        'Credentials in ${plaintext.map(_tilde).join(', ')} are not moved. '
                        'Set up the encrypted store under Credentials to import them.',
                        style: TextStyle(fontSize: 12, color: p.warning),
                      ),
                    ],
                    for (final c in conflicts)
                      Padding(
                        padding: const EdgeInsets.only(top: 6),
                        child: Text(c, style: TextStyle(color: p.danger)),
                      ),
                  ],
                  if (_error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: 8),
                      child: Text(
                        agentsErrorText(_error!),
                        style: TextStyle(color: p.danger),
                      ),
                    ),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 4, 20, 12),
              child: Align(
                alignment: Alignment.centerRight,
                child: FilledButton(
                  key: const ValueKey('hub-migrate-move'),
                  onPressed:
                      s == null ||
                          _moving ||
                          conflicts.isNotEmpty ||
                          moves.isEmpty
                      ? null
                      : () => unawaited(_move()),
                  child: Text(_moving ? 'Moving…' : 'Move'),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _line(AgentsPalette p, String a, String b) => Padding(
    padding: const EdgeInsets.only(top: 3),
    child: Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Expanded(
          flex: 5,
          child: Text(a, style: TextStyle(fontSize: 13, color: p.foreground)),
        ),
        const SizedBox(width: 8),
        Expanded(
          flex: 6,
          child: Text(b, style: TextStyle(fontSize: 13, color: p.muted)),
        ),
      ],
    ),
  );
}

String _tilde(Object? path) {
  final s = '$path';
  final m = RegExp(
    r'^(/home/[^/]+|/data/data/com\.termux/files/home|/data/user/0/com\.termux/files/home)(/|$)',
  ).firstMatch(s);
  return m == null ? s : '~${s.substring(m.group(1)!.length)}';
}

String _size(num bytes) {
  if (bytes < 1024) return '$bytes B';
  if (bytes < 1 << 20) return '${(bytes / 1024).toStringAsFixed(0)} KB';
  return '${(bytes / (1 << 20)).toStringAsFixed(1)} MB';
}

String _date(Object? ms) {
  final v = (ms as num?)?.toInt();
  if (v == null) return 'a week from the move';
  final d = DateTime.fromMillisecondsSinceEpoch(v);
  const months = [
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
  return '${d.day} ${months[d.month - 1]}';
}
