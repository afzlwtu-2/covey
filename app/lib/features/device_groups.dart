import 'dart:async';
import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/screen_cache.dart';
import '../core/ui_helpers.dart';
import 'addons.dart';

/// Plain-words names for the access scopes a group (or a device) can hold.
const accessLabels = <String, String>{
  'files:browse': 'Browse files',
  'files:read': 'Download files',
  'ssh': 'SSH',
  'desktop:view': 'View the screen',
  'desktop:control': 'Control the screen',
  'share:text': 'Quick Share text',
  'share:file': 'Quick Share files',
  'sync': 'Folder sync',
  'termux': 'Termux files',
  'actions': 'Agent actions',
  'link': 'Direct link setup',
  'introduce': 'Introduce my other devices',
  'hub:names': 'Agent Hub · names',
  'hub:read': 'Agent Hub · read',
  'hub:manage': 'Agent Hub · manage',
};

/// What [access] gives on this device now, in words: permissions of add-ons it does not have are
/// left out.
String accessSummary(CoreBridge core, List<String> access, {int? limit}) {
  final names = [
    for (final a in access)
      if (accessAvailable(core, a)) accessLabels[a] ?? a,
  ];
  if (names.isEmpty) return access.isEmpty ? '' : 'Nothing yet: no add-on here';
  return names.take(limit ?? names.length).join(', ') +
      (limit != null && names.length > limit ? '…' : '');
}

class DeviceGroup {
  DeviceGroup({
    required this.id,
    required this.name,
    required this.access,
    required this.hidden,
    required this.builtin,
  });

  factory DeviceGroup.fromJson(Map<dynamic, dynamic> j) => DeviceGroup(
    id: '${j['id']}',
    name: '${j['name']}',
    access: [for (final a in j['access'] as List? ?? const []) '$a'],
    hidden: j['hidden'] == true,
    builtin: j['builtin'] == true,
  );

  final String id, name;
  final List<String> access;
  final bool hidden, builtin;
}

class DeviceGroups {
  const DeviceGroups(this.groups, this.members, this.choices);
  final List<DeviceGroup> groups;

  /// Device id → group id, for paired devices and SSH-only hosts.
  final Map<String, String> members;
  final List<String> choices;

  static Future<DeviceGroups> load(CoreBridge core) async {
    final r = await core.run(['group', 'list']) as Map;
    return DeviceGroups(
      [
        for (final g in r['groups'] as List? ?? const [])
          DeviceGroup.fromJson(g as Map),
      ],
      {
        for (final e in (r['members'] as Map? ?? const {}).entries)
          '${e.key}': '${e.value}',
      },
      [for (final c in r['choices'] as List? ?? const []) '$c'],
    );
  }

  DeviceGroup? byId(String? id) {
    for (final g in groups) {
      if (g.id == id) return g;
    }
    return null;
  }

  DeviceGroup? of(String deviceId) => byId(members[deviceId]);
  bool isHidden(String deviceId) => of(deviceId)?.hidden == true;
}

Future<void> assignGroup(CoreBridge core, String deviceId, String? groupId) =>
    core.run(['group', 'assign', deviceId, groupId ?? 'none']);

/// Asks which group a device belongs in, right after it was added, and applies the answer.
/// Returns the chosen group id, or null when skipped.
Future<String?> askDeviceGroup(
  BuildContext context,
  CoreBridge core, {
  required String deviceId,
  required String deviceName,
  String initial = 'owner',
}) async {
  DeviceGroups groups;
  try {
    groups = await DeviceGroups.load(core);
  } catch (_) {
    return null;
  }
  if (!context.mounted) return null;
  final choice = await showDialog<String>(
    context: context,
    builder: (_) => _GroupPickerDialog(
      core: core,
      groups: groups,
      deviceName: deviceName,
      deviceId: deviceId,
      initial: initial,
    ),
  );
  if (choice == null || choice.isEmpty) return null;
  try {
    await assignGroup(core, deviceId, choice);
  } catch (_) {
    return null;
  }
  return choice;
}

class _GroupPickerDialog extends StatefulWidget {
  const _GroupPickerDialog({
    required this.core,
    required this.groups,
    required this.deviceName,
    required this.deviceId,
    required this.initial,
  });
  final CoreBridge core;
  final DeviceGroups groups;
  final String deviceName, deviceId, initial;

  @override
  State<_GroupPickerDialog> createState() => _GroupPickerDialogState();
}

class _GroupPickerDialogState extends State<_GroupPickerDialog> {
  late DeviceGroups groups = widget.groups;
  late String selected = groups.byId(widget.initial) != null
      ? widget.initial
      : groups.groups.first.id;

  Future<void> _create() async {
    final made = await showGroupEditor(context, widget.core, groups.choices);
    if (made == null || !mounted) return;
    final next = await DeviceGroups.load(widget.core);
    if (!mounted) return;
    setState(() {
      groups = next;
      selected = made;
    });
  }

  String _summary(DeviceGroup g) => g.hidden
      ? 'Kept out of the main list'
      : g.access.isEmpty
      ? 'No access'
      : accessSummary(widget.core, g.access, limit: 4);

  @override
  Widget build(BuildContext context) => AlertDialog(
    key: const ValueKey('device-group-picker'),
    title: Text('Where does ${widget.deviceName} belong?'),
    content: SizedBox(
      width: 380,
      child: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              'The group decides what this device may do on this one. You can change it later in Devices → Groups.\nDevice ID ${widget.deviceId.length >= 8 ? widget.deviceId.substring(0, 8) : widget.deviceId}',
            ),
            const SizedBox(height: 8),
            RadioGroup<String>(
              groupValue: selected,
              onChanged: (v) => setState(() => selected = v ?? selected),
              child: Column(
                children: [
                  for (final g in groups.groups)
                    RadioListTile<String>(
                      key: ValueKey('pick-group-${g.id}'),
                      contentPadding: EdgeInsets.zero,
                      value: g.id,
                      title: Text(g.name),
                      subtitle: Text(_summary(g)),
                    ),
                ],
              ),
            ),
            TextButton.icon(
              key: const ValueKey('pick-group-new'),
              onPressed: _create,
              icon: const Icon(Icons.add),
              label: const Text('New group'),
            ),
          ],
        ),
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Skip'),
      ),
      FilledButton(
        key: const ValueKey('pick-group-apply'),
        onPressed: () => Navigator.pop(context, selected),
        child: const Text('Place device'),
      ),
    ],
  );
}

/// Creates or edits a group. Returns the saved group's id.
Future<String?> showGroupEditor(
  BuildContext context,
  CoreBridge core,
  List<String> choices, {
  DeviceGroup? group,
}) => showDialog<String>(
  context: context,
  builder: (_) => _GroupEditor(core: core, choices: choices, group: group),
);

class _GroupEditor extends StatefulWidget {
  const _GroupEditor({
    required this.core,
    required this.choices,
    required this.group,
  });
  final CoreBridge core;
  final List<String> choices;
  final DeviceGroup? group;

  @override
  State<_GroupEditor> createState() => _GroupEditorState();
}

class _GroupEditorState extends State<_GroupEditor> {
  late final name = TextEditingController(text: widget.group?.name ?? '');
  late final Set<String> access = {...?widget.group?.access};
  String? error;
  bool busy = false;

  @override
  void dispose() {
    name.dispose();
    super.dispose();
  }

  String _slug(String s) {
    final v = s
        .toLowerCase()
        .replaceAll(RegExp(r'[^a-z0-9]+'), '-')
        .replaceAll(RegExp(r'^-+|-+$'), '');
    return v.isEmpty ? 'group' : (v.length > 24 ? v.substring(0, 24) : v);
  }

  Future<void> _save() async {
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final id = widget.group?.id ?? _slug(name.text);
      await widget.core.run(
        ['group', 'save', '-'],
        input: jsonEncode({
          'id': id,
          'name': name.text,
          'access': access.toList(),
        }),
      );
      if (mounted) Navigator.pop(context, id);
    } catch (e) {
      if (mounted) {
        setState(() {
          busy = false;
          error = '$e'.replaceFirst('Exception: ', '');
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text(widget.group == null ? 'New group' : 'Edit group'),
    content: SizedBox(
      width: 380,
      child: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            TextField(
              key: const ValueKey('group-name-field'),
              controller: name,
              maxLength: 48,
              decoration: const InputDecoration(labelText: 'Name'),
            ),
            const SizedBox(height: 4),
            Text(
              widget.group?.hidden == true
                  ? 'Devices in this group are kept out of the main list. What they may do here:'
                  : 'What devices in this group may do on this device. Members get the new choices when you save.',
            ),
            for (final r in widget.choices)
              if (accessAvailable(widget.core, r))
                CheckboxListTile(
                  key: ValueKey('group-access-$r'),
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  value: access.contains(r),
                  title: Text(accessLabels[r] ?? r),
                  onChanged: (v) => setState(() {
                    if (v == true) {
                      access.add(r);
                      if (r == 'files:read') access.add('files:browse');
                      if (r == 'desktop:control') access.add('desktop:view');
                    } else {
                      access.remove(r);
                      if (r == 'files:browse') access.remove('files:read');
                      if (r == 'desktop:view') access.remove('desktop:control');
                    }
                  }),
                ),
            if (error != null)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Text(
                  error!,
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
              ),
          ],
        ),
      ),
    ),
    actions: [
      TextButton(
        onPressed: busy ? null : () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        key: const ValueKey('group-save'),
        onPressed: busy ? null : _save,
        child: const Text('Save'),
      ),
    ],
  );
}

/// Devices → Groups: create, edit and remove device groups.
String _count(int n) => n == 1 ? '1 device' : '$n devices';

class DeviceGroupsScreen extends StatefulWidget {
  const DeviceGroupsScreen({
    super.key,
    required this.core,
    this.embedded = false,
  });
  final CoreBridge core;

  /// Shown as a tab of the Access screen, which has the app bar.
  final bool embedded;

  @override
  State<DeviceGroupsScreen> createState() => _DeviceGroupsScreenState();
}

class _DeviceGroupsScreenState extends State<DeviceGroupsScreen> {
  late DeviceGroups? data = ScreenCache.read(widget.core, 'device-groups');
  String? error;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final d = await DeviceGroups.load(widget.core);
      ScreenCache.write(widget.core, 'device-groups', d);
      if (mounted) setState(() => data = d);
    } catch (e) {
      if (mounted) setState(() => error = plainError(e));
    }
  }

  Future<void> _remove(DeviceGroup g) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (d) => AlertDialog(
        title: Text('Remove ${g.name}?'),
        content: const Text(
          'Its devices stay paired and keep their access; they just have no group.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(d, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(d, true),
            child: const Text('Remove'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await widget.core.run(['group', 'remove', g.id]);
    } catch (e) {
      if (mounted) setState(() => error = plainError(e));
    }
    await _load();
  }

  @override
  Widget build(BuildContext context) {
    final d = data;
    return Scaffold(
      appBar: widget.embedded
          ? null
          : AppBar(title: const Text('Device groups')),
      floatingActionButton: d == null
          ? null
          : FloatingActionButton.extended(
              key: const ValueKey('groups-new'),
              onPressed: () async {
                final id = await showGroupEditor(
                  context,
                  widget.core,
                  d.choices,
                );
                if (id != null) await _load();
              },
              icon: const Icon(Icons.add),
              label: const Text('New group'),
            ),
      body: d == null
          ? Center(child: error == null ? null : Text(error!))
          : ListView(
              padding: const EdgeInsets.fromLTRB(16, 16, 16, 96),
              children: [
                const Text(
                  'A group is where a device is placed when you add it. It sets what that device may do here, and Hidden groups keep devices out of the main list.',
                ),
                const SizedBox(height: 12),
                if (error != null)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 8),
                    child: Text(
                      error!,
                      style: TextStyle(
                        color: Theme.of(context).colorScheme.error,
                      ),
                    ),
                  ),
                for (final g in d.groups)
                  Card(
                    key: ValueKey('group-${g.id}'),
                    child: ListTile(
                      leading: Icon(
                        g.hidden
                            ? Icons.visibility_off_outlined
                            : g.id == 'owner'
                            ? Icons.verified_user_outlined
                            : Icons.group_outlined,
                      ),
                      title: Text(g.name),
                      subtitle: Text(
                        '${_count(d.members.values.where((m) => m == g.id).length)} · ${g.access.isEmpty ? 'no access' : accessSummary(widget.core, g.access)}',
                      ),
                      onTap: () async {
                        final id = await showGroupEditor(
                          context,
                          widget.core,
                          d.choices,
                          group: g,
                        );
                        if (id != null) await _load();
                      },
                      trailing: g.builtin
                          ? null
                          : IconButton(
                              tooltip: 'Remove group',
                              icon: const Icon(Icons.delete_outline),
                              onPressed: () => _remove(g),
                            ),
                    ),
                  ),
              ],
            ),
    );
  }
}

/// Turns what covey-core printed into one sentence: the JSON `message` when there is one
/// (read as JSON, so quotes inside it survive), and a plain hint for a timeout, which on a
/// computer almost always means a firewall is blocking Covey's port on this network.
String friendlyCoreError(String raw) {
  var text = raw;
  final start = raw.indexOf('{"code"');
  if (start >= 0) {
    final end = raw.lastIndexOf('}');
    if (end > start) {
      try {
        final map = jsonDecode(raw.substring(start, end + 1));
        if (map is Map && map['message'] is String) {
          text = map['message'] as String;
        }
      } catch (_) {}
    }
  }
  if (text.contains('ssh_approval_required')) {
    return 'That device has not allowed SSH for this device yet. On it, open Devices → this device → SSH and turn it on.';
  }
  final lower = text.toLowerCase();
  if (lower.contains('i/o timeout') ||
      lower.contains('deadline exceeded') ||
      lower.contains('timed out') ||
      lower.contains('timeout')) {
    return 'Could not reach that device (timed out). If it is a computer, its firewall may block Covey (TCP 8731) on this network.';
  }
  return text;
}
