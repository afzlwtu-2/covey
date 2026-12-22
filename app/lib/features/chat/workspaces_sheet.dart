/// Workspaces sheet (Projects tab): every workspace with what it holds, New workspace, Add workspace home (a folder such as ~/@Teresol beside ~/@Projects, on any device) and removing empty workspaces or unlinking a home.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/formatters.dart' show workspaceKey, workspaceName;
import '../../core/ui_helpers.dart' show showCoveyConfirm;
import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_new.dart' show ChatDeviceField;

/// The folder workspaces an overview lists: @ folders directly in ~/@Projects, added homes
/// and the @ folders directly in either. An older Covey also sent plain folders and deeper
/// @ folders (gymfi/@BE); those are not workspaces.
List<String> folderWorkspaces(Map<dynamic, dynamic>? overview) {
  final raw = overview?['project_workspaces'];
  if (raw is! List) return const [];
  final homes = workspaceHomes(overview);
  return [
    for (final w in raw.map((w) => '$w'.trim()))
      if (homes.contains(w) ||
          homes.any((h) => w.startsWith('$h/@')) ||
          (w.split('/').length <= 2 &&
              w.split('/').every((s) => s.startsWith('@'))))
        w,
  ];
}

/// The folders the owner added beside ~/@Projects, relative to home.
Set<String> workspaceHomes(Map<dynamic, dynamic>? overview) => {
  for (final r in (overview?['workspace_roots'] as List?) ?? const [])
    if ('$r' != '@Projects') '$r',
};

/// Shows the Workspaces sheet. [overviews] and [chatCounts] (by [workspaceKey]) are read
/// again after [onChanged] finished refreshing them.
Future<void> showWorkspacesSheet(
  BuildContext context, {
  required ChatClient client,
  required List<ChatHost> hosts,
  required Map<String?, Map<String, dynamic>> Function() overviews,
  required Map<String, int> Function() chatCounts,
  required Future<String?> Function() onNew,
  required Future<void> Function() onChanged,
}) => showModalBottomSheet<void>(
  context: context,
  isScrollControlled: true,
  showDragHandle: true,
  builder: (_) => WorkspacesSheet(
    client: client,
    hosts: hosts,
    overviews: overviews,
    chatCounts: chatCounts,
    onNew: onNew,
    onChanged: onChanged,
  ),
);

enum _Kind { home, folder, name }

class _Row {
  const _Row(
    this.host,
    this.workspace,
    this.kind, {
    this.chats = 0,
    this.projects = 0,
    this.subs = 0,
  });

  final ChatHost host;
  final String workspace;
  final _Kind kind;
  final int chats;
  final int projects;

  /// Its subworkspaces.
  final int subs;

  bool get empty => chats == 0 && projects == 0 && subs == 0;
}

class WorkspacesSheet extends StatefulWidget {
  const WorkspacesSheet({
    super.key,
    required this.client,
    required this.hosts,
    required this.overviews,
    required this.chatCounts,
    required this.onNew,
    required this.onChanged,
  });

  final ChatClient client;
  final List<ChatHost> hosts;
  final Map<String?, Map<String, dynamic>> Function() overviews;
  final Map<String, int> Function() chatCounts;
  final Future<String?> Function() onNew;
  final Future<void> Function() onChanged;

  @override
  State<WorkspacesSheet> createState() => _WorkspacesSheetState();
}

class _WorkspacesSheetState extends State<WorkspacesSheet> {
  bool _busy = false;
  String? _error;

  List<_Row> _rows() {
    final overviews = widget.overviews();
    final counts = widget.chatCounts();
    final rows = <_Row>[];
    final inFolders = <String>{};
    for (final host in widget.hosts) {
      final overview = overviews[host.id];
      final homes = workspaceHomes(overview);
      final projects = [
        for (final p in (overview?['projects'] as List?) ?? const [])
          if (p is Map && p['is_workspace'] != true) '${p['relative'] ?? ''}',
      ];
      final folders = folderWorkspaces(overview);
      for (final w in folders) {
        inFolders.add(workspaceKey(w));
        rows.add(
          _Row(
            host,
            w,
            homes.contains(w) ? _Kind.home : _Kind.folder,
            chats: counts[workspaceKey(w)] ?? 0,
            projects: projects.where((p) => p.startsWith('$w/')).length,
            subs: folders.where((f) => f.startsWith('$w/')).length,
          ),
        );
      }
    }
    final names = <String>{};
    for (final w in (overviews[null]?['workspaces'] as List?) ?? const []) {
      final key = workspaceKey('$w');
      if (inFolders.contains(key) || !names.add(key)) continue;
      rows.add(
        _Row(
          const ChatHost(null, 'This device'),
          '$w',
          _Kind.name,
          chats: counts[key] ?? 0,
        ),
      );
    }
    return rows;
  }

  /// Runs [change], refreshes the lists behind the sheet and shows why it failed.
  Future<void> _run(Future<void> Function() change) async {
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await change();
      await widget.onChanged();
    } catch (e) {
      if (mounted) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _remove(_Row r) async {
    // Unlinking a home or dropping a name is undone by adding it again; only deleting a
    // folder asks first.
    if (r.kind == _Kind.folder) {
      final ok = await showCoveyConfirm(
        context,
        title: 'Delete ${workspaceName(r.workspace)}?',
        message:
            'Deletes the empty folder ${_folderPath(r)} on '
            '${r.host.id == null ? 'this device' : r.host.name}.',
        confirmLabel: 'Delete',
        destructive: true,
        confirmKey: const ValueKey('workspace-delete-confirm'),
      );
      if (!ok || !mounted) return;
    }
    await _run(() => widget.client.removeWorkspace(r.host.id, r.workspace));
  }

  Future<void> _addHome() async {
    final added = await showDialog<bool>(
      context: context,
      builder: (_) =>
          _AddWorkspaceHomeDialog(client: widget.client, hosts: widget.hosts),
    );
    if (added == true && mounted) await _run(() async {});
  }

  String _folderPath(_Row r) {
    final homes = workspaceHomes(widget.overviews()[r.host.id]);
    final inHome = homes.any(
      (h) => r.workspace == h || r.workspace.startsWith('$h/'),
    );
    return inHome ? '~/${r.workspace}' : '~/@Projects/${r.workspace}';
  }

  static String _count(int n, String what) => '$n $what${n == 1 ? '' : 's'}';

  String _subtitle(_Row r) => [
    if (r.kind != _Kind.name) _folderPath(r),
    if (r.host.id != null) r.host.name,
    if (r.projects > 0) _count(r.projects, 'project'),
    if (r.subs > 0) _count(r.subs, 'subworkspace'),
    if (r.chats > 0) _count(r.chats, 'chat'),
    if (r.empty) 'Empty',
  ].join(' · ');

  Widget? _removeButton(_Row r) {
    final home = r.kind == _Kind.home;
    if (!home &&
        (!r.empty ||
            (r.kind == _Kind.name &&
                workspaceKey(r.workspace) == 'personal'))) {
      return null;
    }
    return IconButton(
      key: ValueKey('workspace-remove-${r.host.id}|${r.workspace}'),
      tooltip: home ? 'Remove from Covey (files stay)' : 'Delete workspace',
      constraints: const BoxConstraints.tightFor(width: 40, height: 40),
      padding: EdgeInsets.zero,
      icon: Icon(home ? Icons.link_off : Icons.delete_outline, size: 20),
      onPressed: _busy ? null : () => unawaited(_remove(r)),
    );
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.8,
        ),
        child: ListView(
          key: const ValueKey('workspaces-sheet'),
          shrinkWrap: true,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
              child: Text(
                'Workspaces',
                style: TextStyle(
                  fontSize: 18,
                  fontWeight: FontWeight.w700,
                  color: p.foreground,
                ),
              ),
            ),
            if (_error != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
                child: Text(_error!, style: TextStyle(color: p.warning)),
              ),
            ListTile(
              key: const ValueKey('workspace-new'),
              dense: true,
              enabled: !_busy,
              leading: const Icon(Icons.add),
              title: const Text('New workspace…'),
              subtitle: const Text('A name to group chats under'),
              onTap: () => unawaited(_run(() async => await widget.onNew())),
            ),
            ListTile(
              key: const ValueKey('workspace-add-home'),
              dense: true,
              enabled: !_busy,
              leading: const Icon(Icons.create_new_folder_outlined),
              title: const Text('Add workspace home…'),
              subtitle: const Text(
                'Another folder of projects, like ~/@Projects',
              ),
              onTap: () => unawaited(_addHome()),
            ),
            const Divider(height: 8),
            for (final r in _rows())
              ListTile(
                dense: true,
                leading: Icon(
                  r.kind == _Kind.name
                      ? Icons.workspaces_outlined
                      : Icons.folder_outlined,
                ),
                title: Text(
                  workspaceName(r.workspace),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
                subtitle: Text(
                  _subtitle(r),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                ),
                trailing: _removeButton(r),
              ),
            const SizedBox(height: 8),
          ],
        ),
      ),
    );
  }
}

/// Asks for the folder (and the device, when there are several) and adds it as a home; stays
/// open with the reason when the device refuses it.
class _AddWorkspaceHomeDialog extends StatefulWidget {
  const _AddWorkspaceHomeDialog({required this.client, required this.hosts});

  final ChatClient client;
  final List<ChatHost> hosts;

  @override
  State<_AddWorkspaceHomeDialog> createState() =>
      _AddWorkspaceHomeDialogState();
}

class _AddWorkspaceHomeDialogState extends State<_AddWorkspaceHomeDialog> {
  final _path = TextEditingController();
  String? _host;
  bool _busy = false;
  String? _error;

  @override
  void dispose() {
    _path.dispose();
    super.dispose();
  }

  Future<void> _add() async {
    final path = _path.text.trim();
    if (path.isEmpty || _busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await widget.client.addWorkspaceRoot(_host, path);
      if (mounted) Navigator.pop(context, true);
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = agentsErrorText(e);
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('Add workspace home'),
    content: SingleChildScrollView(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (widget.hosts.length > 1) ...[
            ChatDeviceField(
              key: const ValueKey('workspace-home-device'),
              devices: widget.hosts,
              selected: _host,
              onChanged: _busy ? null : (h) => setState(() => _host = h?.id),
            ),
            const SizedBox(height: 8),
          ],
          TextField(
            key: const ValueKey('workspace-home-path'),
            controller: _path,
            enabled: !_busy,
            autofocus: true,
            textInputAction: TextInputAction.done,
            onSubmitted: (_) => unawaited(_add()),
            decoration: InputDecoration(
              labelText: 'Folder',
              hintText: '~/@Work',
              helperText:
                  'An existing folder in your home that holds projects. '
                  '~/@Projects stays.',
              helperMaxLines: 3,
              errorText: _error,
              errorMaxLines: 3,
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
        key: const ValueKey('workspace-home-add'),
        onPressed: _busy ? null : () => unawaited(_add()),
        child: const Text('Add'),
      ),
    ],
  );
}
