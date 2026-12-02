import 'dart:async';
import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'network_card.dart';
import 'traffic_light.dart';

const List<(String, String)> aclResourceChoices = [
  ('*', 'Everything (*)'),
  ('files:browse', 'Files · Browse'),
  ('files:read', 'Files · Download / Read'),
  ('ssh', 'Terminal & commands'),
  ('agents', 'Agents'),
  ('share:text', 'Quick Share · Text'),
  ('share:file', 'Quick Share · Files & Folders'),
  ('sync', 'Folder Sync'),
  ('termux', 'Termux File Management'),
  ('actions', 'Agent Actions'),
  ('link', 'Direct Link Setup'),
  ('notify', 'Alerts'),
  ('desktop', 'Remote Desktop · View & Control'),
  ('desktop:view', 'Remote Desktop · View only'),
  ('desktop:control', 'Remote Desktop · Control (includes view)'),
];

const List<String> commonDeviceTags = [
  'tag:trusted',
  'tag:guest',
  'tag:family',
  'tag:work',
];

String normalizeTagInput(String raw) {
  final cleaned = raw.trim().toLowerCase();
  if (cleaned.isEmpty) return '';
  return cleaned.startsWith('tag:') ? cleaned : 'tag:$cleaned';
}

/// ACL rules and device tags. A tag labels devices; a rule says what a tag may use.
class AclScreen extends StatefulWidget {
  const AclScreen({super.key, required this.core});
  final CoreBridge core;

  @override
  State<AclScreen> createState() => _AclScreenState();
}

class _AclScreenState extends State<AclScreen> {
  bool _loading = true;
  bool _busy = false;
  String? _error;
  Map<String, dynamic> _policy = {'version': 1, 'enabled': false, 'rules': []};
  Map<String, List<String>> _peerTags = {};
  List<Map<String, dynamic>> _evaluations = [];
  List<Map<String, dynamic>> _peers = [];

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  void _applySnapshot(dynamic rawSnap, dynamic rawPeers) {
    if (rawSnap is Map) {
      final p = rawSnap['policy'];
      if (p is Map) {
        _policy = Map<String, dynamic>.from(p);
      }
      final pt = rawSnap['peer_tags'];
      if (pt is Map) {
        _peerTags = {
          for (final e in pt.entries)
            '${e.key}': (e.value as List? ?? const [])
                .map((x) => '$x')
                .toList(),
        };
      }
      final ev = rawSnap['evaluations'];
      if (ev is List) {
        _evaluations = ev
            .whereType<Map>()
            .map((e) => Map<String, dynamic>.from(e))
            .toList();
      }
    }
    if (rawPeers is List) {
      _peers = rawPeers
          .whereType<Map>()
          .where((p) => p['status'] != 'revoked')
          .map((p) => Map<String, dynamic>.from(p))
          .toList();
    }
  }

  Future<void> _load() async {
    try {
      final results = await Future.wait([
        widget.core.run(['acl']),
        widget.core.run(['peers']),
      ]);
      if (!mounted) return;
      setState(() {
        _applySnapshot(results[0], results[1]);
        _loading = false;
        _error = null;
      });
    } catch (e) {
      if (mounted) {
        setState(() {
          _error = '$e';
          _loading = false;
        });
      }
    }
  }

  Future<void> _runOp(Future<void> Function() op) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await op();
    } catch (e) {
      if (mounted) {
        setState(() => _error = '$e');
      }
    } finally {
      if (mounted) {
        setState(() => _busy = false);
      }
    }
  }

  Future<void> _savePolicy(Map<String, dynamic> next) => _runOp(() async {
    final snap = await widget.core.run([
      'acl',
      'set',
      '-',
    ], input: jsonEncode(next));
    final peers = await widget.core.run(['peers']);
    if (mounted) {
      setState(() => _applySnapshot(snap, peers));
    }
  });

  Future<void> _applyPresetTrusted() => _runOp(() async {
    final snap = await widget.core.run(['acl', 'preset', 'trusted']);
    final peers = await widget.core.run(['peers']);
    if (mounted) {
      setState(() => _applySnapshot(snap, peers));
    }
  });

  Future<void> _setPeerTags(String peerId, List<String> tags) =>
      _runOp(() async {
        await widget.core.run([
          'peer-tags',
          peerId,
          tags.isEmpty ? 'none' : tags.join(','),
        ]);
        final results = await Future.wait([
          widget.core.run(['acl']),
          widget.core.run(['peers']),
        ]);
        if (mounted) {
          setState(() => _applySnapshot(results[0], results[1]));
        }
      });

  Future<void> _addTagDialog(Map<String, dynamic> peer) async {
    final peerId = '${peer['id']}';
    final current = List<String>.from(_peerTags[peerId] ?? const []);
    final ctrl = TextEditingController();
    final selected = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('Tag ${peer['name']}'),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Wrap(
              spacing: 8,
              runSpacing: 6,
              children: [
                for (final t in commonDeviceTags)
                  if (!current.contains(t))
                    ActionChip(
                      label: Text(t),
                      onPressed: () => Navigator.pop(ctx, t),
                    ),
              ],
            ),
            const SizedBox(height: 12),
            TextField(
              controller: ctrl,
              decoration: const InputDecoration(
                labelText: 'Custom tag (e.g. trusted, servers)',
              ),
            ),
          ],
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(ctx, ctrl.text),
            child: const Text('Add tag'),
          ),
        ],
      ),
    );
    // Not disposed: the closed dialog's TextFields still use these during its
    // exit animation, and nothing else holds them, so they are collected.
    if (selected == null) return;
    final tag = normalizeTagInput(selected);
    if (tag.isEmpty || current.contains(tag)) return;
    await _setPeerTags(peerId, [...current, tag]);
  }

  Future<void> _addRuleDialog() async {
    final knownTags = <String>{
      ...commonDeviceTags,
      for (final list in _peerTags.values) ...list,
    }.toList()..sort();
    var action = 'accept';
    final srcCtrl = TextEditingController(text: 'tag:trusted');
    final descCtrl = TextEditingController();
    final dst = <String>{'*'};

    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setDlg) => AlertDialog(
          title: const Text('Add ACL rule'),
          content: SizedBox(
            width: 420,
            child: SingleChildScrollView(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  SegmentedButton<String>(
                    segments: const [
                      ButtonSegment(value: 'accept', label: Text('Allow')),
                      ButtonSegment(value: 'deny', label: Text('Deny')),
                    ],
                    selected: {action},
                    onSelectionChanged: (s) => setDlg(() => action = s.single),
                  ),
                  const SizedBox(height: 12),
                  TextField(
                    controller: srcCtrl,
                    decoration: const InputDecoration(
                      labelText: 'Source (tag:trusted, peer:<id>, or *)',
                    ),
                  ),
                  const SizedBox(height: 8),
                  Wrap(
                    spacing: 6,
                    runSpacing: 6,
                    children: [
                      for (final t in knownTags)
                        ActionChip(
                          label: Text(t),
                          onPressed: () => setDlg(() => srcCtrl.text = t),
                        ),
                      ActionChip(
                        label: const Text('* (Any paired)'),
                        onPressed: () => setDlg(() => srcCtrl.text = '*'),
                      ),
                    ],
                  ),
                  const SizedBox(height: 12),
                  const Text('Allowed / blocked access'),
                  for (final choice in aclResourceChoices)
                    CheckboxListTile(
                      dense: true,
                      contentPadding: EdgeInsets.zero,
                      title: Text(choice.$2),
                      value: dst.contains(choice.$1),
                      onChanged: (v) => setDlg(() {
                        if (choice.$1 == '*') {
                          dst.clear();
                          if (v == true) dst.add('*');
                        } else {
                          dst.remove('*');
                          if (v == true) {
                            dst.add(choice.$1);
                          } else {
                            dst.remove(choice.$1);
                          }
                        }
                      }),
                    ),
                  TextField(
                    controller: descCtrl,
                    decoration: const InputDecoration(
                      labelText: 'Description (optional)',
                    ),
                  ),
                ],
              ),
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: const Text('Save rule'),
            ),
          ],
        ),
      ),
    );
    final srcText = srcCtrl.text.trim();
    final descText = descCtrl.text.trim();
    // Not disposed: the closed dialog's TextFields still use these during its
    // exit animation, and nothing else holds them, so they are collected.
    if (ok != true || srcText.isEmpty || dst.isEmpty) return;

    final currentRules = List<Map<String, dynamic>>.from(
      (_policy['rules'] as List? ?? const []).whereType<Map>().map(
        (r) => Map<String, dynamic>.from(r),
      ),
    );
    final newRule = <String, dynamic>{
      'id': 'rule-${DateTime.now().millisecondsSinceEpoch}',
      'action': action,
      'src': srcText
          .split(',')
          .map((s) => s.trim())
          .where((s) => s.isNotEmpty)
          .toList(),
      'dst': dst.toList(),
      if (descText.isNotEmpty) 'description': descText,
    };
    currentRules.add(newRule);
    await _savePolicy({..._policy, 'rules': currentRules});
  }

  String _evalSummary(Map<String, dynamic> ev) {
    final decisions = (ev['decisions'] as List? ?? const [])
        .whereType<Map>()
        .toList();
    final allowed = decisions
        .where((d) => d['allowed'] == true)
        .map((d) => '${d['resource']}')
        .toList();
    final denied = decisions
        .where((d) => d['allowed'] != true)
        .map((d) => '${d['resource']}')
        .toList();
    if (denied.isEmpty && allowed.isNotEmpty) {
      return 'All services allowed';
    }
    if (allowed.isEmpty) {
      return 'Denied all services';
    }
    return 'Allowed: ${allowed.join(', ')}\nDenied: ${denied.join(', ')}';
  }

  List<String> get _tailnetPairTags =>
      (_policy['tailnet_pair_tags'] as List? ?? ['tag:trusted'])
          .map((tag) => '$tag')
          .toList();

  Future<void> _editTailnetPairTags() async {
    final controller = TextEditingController(text: _tailnetPairTags.join(', '));
    final input = await showDialog<String>(
      context: context,
      builder: (dialog) => AlertDialog(
        title: const Text('Tailscale tags accepted at pairing'),
        content: TextField(
          controller: controller,
          decoration: const InputDecoration(
            labelText: 'Allowed tags, comma-separated',
            helperText: 'Leave blank to disable QR-free Tailscale pairing.',
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(dialog),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(dialog, controller.text),
            child: const Text('Save'),
          ),
        ],
      ),
    );
    // Not disposed: the closed dialog's TextFields still use these during its
    // exit animation, and nothing else holds them, so they are collected.
    if (!mounted || input == null) return;
    final tags = input
        .split(',')
        .map(normalizeTagInput)
        .where((tag) => tag.isNotEmpty)
        .toSet()
        .toList();
    await _savePolicy({..._policy, 'tailnet_pair_tags': tags});
  }

  @override
  Widget build(BuildContext context) {
    final enabled = _policy['enabled'] == true;
    final rules = (_policy['rules'] as List? ?? const [])
        .whereType<Map>()
        .toList();
    return Scaffold(
      appBar: AppBar(
        title: const Text('Tags & ACL rules'),
        actions: [
          IconButton(
            tooltip: 'Refresh ACL',
            onPressed: _busy ? null : _load,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : ListView(
              key: const ValueKey('acl-listview'),
              padding: const EdgeInsets.all(16),
              children: [
                if (_busy) const LinearProgressIndicator(),
                if (_error != null)
                  MaterialBanner(
                    content: SelectableText(_error!),
                    actions: [
                      TextButton(
                        onPressed: () => setState(() => _error = null),
                        child: const Text('Dismiss'),
                      ),
                    ],
                  ),
                NetworkCard(
                  icon: Icons.security_outlined,
                  title: 'Rules for tagged devices',
                  status: enabled ? 'Enforced' : 'Off',
                  level: enabled
                      ? TrafficLightLevel.green
                      : TrafficLightLevel.off,
                  detail: enabled
                      ? 'Default-deny is active: a device with no setting of its own can use only what an Allow rule gives its tags. A device whose page has its own access list ignores these rules.'
                      : 'Rules are off. Devices keep their usual access until you turn rules on. To set one device, open it from Devices; use tags and rules to set many at once.',
                  extra: SwitchListTile.adaptive(
                    key: const ValueKey('acl-enforce-switch'),
                    contentPadding: EdgeInsets.zero,
                    title: const Text(
                      'Apply rules to devices without their own setting',
                    ),
                    subtitle: const Text(
                      'Default deny. An explicit Deny rule beats any Allow rule.',
                    ),
                    value: enabled,
                    onChanged: _busy
                        ? null
                        : (v) => _savePolicy({..._policy, 'enabled': v}),
                  ),
                  actions: [
                    FilledButton.tonalIcon(
                      key: const ValueKey('acl-preset-trusted'),
                      onPressed: _busy ? null : _applyPresetTrusted,
                      icon: const Icon(Icons.verified_user_outlined),
                      label: const Text('Apply Trusted / Guest preset'),
                    ),
                  ],
                ),
                ListTile(
                  key: const ValueKey('acl-tailnet-pair-tags'),
                  leading: const Icon(Icons.vpn_lock_outlined),
                  title: const Text('Tailscale pairing tags'),
                  subtitle: Text(
                    _tailnetPairTags.isEmpty
                        ? 'Pairing from your tailnet is off'
                        : '${_tailnetPairTags.join(', ')} — read once, when a device pairs from your tailnet',
                  ),
                  trailing: const Icon(Icons.edit_outlined),
                  onTap: _busy ? null : _editTailnetPairTags,
                ),
                NetworkCard(
                  icon: Icons.label_outline,
                  title: 'Device tags',
                  detail: 'A tag is a label you put on devices, such as tag:family or tag:work, so one rule can cover all of them. Tags are Covey’s own and separate from Tailscale tags.',
                  extra: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      if (_peers.isEmpty)
                        const Padding(
                          padding: EdgeInsets.only(top: 8),
                          child: Text('Pair a device first to assign tags.'),
                        ),
                      for (final p in _peers)
                        ListTile(
                          contentPadding: EdgeInsets.zero,
                          title: Text('${p['name']}'),
                          subtitle: Padding(
                            padding: const EdgeInsets.only(top: 4),
                            child: Wrap(
                              spacing: 6,
                              runSpacing: 4,
                              children: [
                                for (final tag
                                    in (_peerTags['${p['id']}'] ??
                                        const <String>[]))
                                  InputChip(
                                    label: Text(tag),
                                    onDeleted: _busy
                                        ? null
                                        : () {
                                            final next = List<String>.from(
                                              _peerTags['${p['id']}'] ??
                                                  const [],
                                            )..remove(tag);
                                            _setPeerTags('${p['id']}', next);
                                          },
                                  ),
                                ActionChip(
                                  key: ValueKey('acl-add-tag-${p['id']}'),
                                  avatar: const Icon(Icons.add, size: 16),
                                  label: const Text('Tag'),
                                  onPressed: _busy
                                      ? null
                                      : () => _addTagDialog(p),
                                ),
                              ],
                            ),
                          ),
                        ),
                    ],
                  ),
                ),
                NetworkCard(
                  icon: Icons.rule_outlined,
                  title: 'ACL rules',
                  detail: 'Each rule names who (a tag, one device or everyone) and what they may use on this device.',
                  extra: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      if (rules.isEmpty)
                        const Padding(
                          padding: EdgeInsets.only(top: 8),
                          child: Text(
                            'No ACL rules yet. Add a rule or apply the Trusted / Guest preset.',
                          ),
                        ),
                      for (var i = 0; i < rules.length; i++)
                        ListTile(
                          contentPadding: EdgeInsets.zero,
                          leading: Icon(
                            rules[i]['action'] == 'deny'
                                ? Icons.block
                                : Icons.check_circle_outline,
                          ),
                          title: Text(
                            '${rules[i]['action'] == 'deny' ? 'Deny' : 'Allow'} ${(rules[i]['src'] as List? ?? const []).join(', ')} → ${(rules[i]['dst'] as List? ?? const []).join(', ')}',
                          ),
                          subtitle:
                              '${rules[i]['description'] ?? ''}'.isNotEmpty
                              ? Text('${rules[i]['description']}')
                              : null,
                          trailing: IconButton(
                            tooltip: 'Remove rule',
                            icon: const Icon(Icons.delete_outline),
                            onPressed: _busy
                                ? null
                                : () {
                                    final next =
                                        List<Map<String, dynamic>>.from(
                                          rules.map(
                                            (r) => Map<String, dynamic>.from(r),
                                          ),
                                        )..removeAt(i);
                                    _savePolicy({..._policy, 'rules': next});
                                  },
                          ),
                        ),
                    ],
                  ),
                  actions: [
                    FilledButton.tonalIcon(
                      key: const ValueKey('acl-add-rule'),
                      onPressed: _busy ? null : _addRuleDialog,
                      icon: const Icon(Icons.add),
                      label: const Text('Add rule'),
                    ),
                  ],
                ),
                NetworkCard(
                  icon: Icons.fact_check_outlined,
                  title: 'What each device can use now',
                  detail: 'The result for every paired device, whichever of its own setting, rules or tags decides.',
                  extra: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      if (_evaluations.isEmpty)
                        const Padding(
                          padding: EdgeInsets.only(top: 8),
                          child: Text('No paired devices to evaluate.'),
                        ),
                      for (final ev in _evaluations)
                        ListTile(
                          contentPadding: EdgeInsets.zero,
                          title: Text(
                            '${ev['name']}${((ev['tags'] as List?)?.isNotEmpty == true) ? ' (${(ev['tags'] as List).join(', ')})' : ''}',
                          ),
                          subtitle: Text(
                            '${ev['explicit'] == true ? 'Set on its own page · ' : 'Follows tags and rules · '}${_evalSummary(ev)}',
                          ),
                        ),
                    ],
                  ),
                ),
              ],
            ),
    );
  }
}
