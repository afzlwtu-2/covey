// What a computer gets when Covey is installed on it from here: the choice in the setup form, and the editor for its add-ons, plugins and their settings, which can be saved as a preset under a name.
import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';
import 'addon_store.dart';
import 'addons.dart';

/// The choice a setup form starts with: Covey itself picks what this device can use there.
const presetNeeded = 'needed';
const presetSame = 'same';
const presetCustom = 'custom';

/// What to send along with an installation. [json] is null for the default.
class PresetChoice {
  const PresetChoice(this.id, [this.json]);
  final String id;
  final Map<String, dynamic>? json;
}

/// The menu of presets, with the way to look into one and change it.
class PresetField extends StatefulWidget {
  const PresetField({
    super.key,
    required this.core,
    required this.value,
    required this.onChanged,
    this.enabled = true,
  });
  final CoreBridge core;
  final PresetChoice value;
  final ValueChanged<PresetChoice> onChanged;
  final bool enabled;
  @override
  State<PresetField> createState() => _PresetFieldState();
}

class _PresetFieldState extends State<PresetField> {
  List<String> _saved = const [];
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final reply = await widget.core.run(['preset', 'list']);
      if (!mounted || reply is! Map) return;
      setState(
        () => _saved = (reply['presets'] as List? ?? const []).cast<String>(),
      );
    } catch (_) {
      // The other choices work without saved ones.
    }
  }

  Future<Map<String, dynamic>> _read(String id) async =>
      Map<String, dynamic>.from(
        await widget.core.run(
          id.startsWith('=')
              ? ['preset', 'show', id.substring(1)]
              : ['preset', 'make'],
        ) as Map,
      );

  Future<void> _choose(String? id) async {
    if (id == null) return;
    try {
      final json = switch (id) {
        presetNeeded => null,
        presetCustom => widget.value.json,
        _ => await _read(id),
      };
      if (!mounted) return;
      setState(() => _error = null);
      widget.onChanged(PresetChoice(id, json));
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    }
  }

  Future<void> _edit() async {
    try {
      final json = widget.value.json ?? await _read(presetSame);
      if (!mounted) return;
      final done = await Navigator.push<PresetChoice>(
        context,
        MaterialPageRoute(
          builder: (_) => PresetEditor(
            core: widget.core,
            preset: json,
            name: widget.value.id.startsWith('=')
                ? widget.value.id.substring(1)
                : null,
          ),
        ),
      );
      if (!mounted) return;
      if (done != null) widget.onChanged(done);
      await _load();
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    }
  }

  @override
  Widget build(BuildContext context) {
    final value = widget.value.id;
    return Row(
      children: [
        Expanded(
          child: DropdownButtonFormField<String>(
            key: ValueKey('ssh-preset-$value-${_saved.length}'),
            isExpanded: true,
            initialValue: value,
            decoration: InputDecoration(
              labelText: 'Add-ons and plugins there',
              errorText: _error,
              errorMaxLines: 3,
            ),
            items: [
              for (final (id, label) in [
                (presetNeeded, 'Automatic'),
                (presetSame, 'Same as here'),
                if (value == presetCustom) (presetCustom, 'Chosen here'),
                for (final name in {
                  ..._saved,
                  if (value.startsWith('=')) value.substring(1),
                })
                  ('=$name', name),
              ])
                DropdownMenuItem(
                  value: id,
                  child: Text(label, overflow: TextOverflow.ellipsis),
                ),
            ],
            onChanged: widget.enabled ? _choose : null,
          ),
        ),
        IconButton(
          key: const ValueKey('ssh-preset-edit'),
          tooltip: 'Choose add-ons, plugins and settings',
          icon: const Icon(Icons.tune),
          onPressed: widget.enabled ? _edit : null,
        ),
      ],
    );
  }
}

/// Edits a preset and answers with the [PresetChoice] to use.
class PresetEditor extends StatefulWidget {
  const PresetEditor({
    super.key,
    required this.core,
    required this.preset,
    this.name,
  });
  final CoreBridge core;
  final Map<String, dynamic> preset;
  final String? name;
  @override
  State<PresetEditor> createState() => _PresetEditorState();
}

class _PresetEditorState extends State<PresetEditor> {
  late final _addons = Addons.of(widget.core);
  late final _store = AddonStore.of(widget.core);
  late Map<String, dynamic> _rest;
  late Set<String> _on;
  late List<Map<String, dynamic>> _plugins;
  late String? _name = widget.name;
  bool _changed = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _take(widget.preset);
    WidgetsBinding.instance.addPostFrameCallback((_) => _store.open());
  }

  void _take(Map preset) {
    _rest = Map<String, dynamic>.from(preset);
    _on = {...(preset['addons'] as List? ?? const []).cast<String>()};
    _plugins = [
      for (final p in (preset['plugins'] as List? ?? const []))
        Map<String, dynamic>.from(p as Map),
    ];
  }

  Map<String, dynamic> get _json => {
    ..._rest,
    'covey_preset': _rest['covey_preset'] ?? 1,
    'repos': _repos(),
    'addons': _on.toList(),
    'plugins': _plugins,
  };

  /// The preset's own repositories, and those of plugins added here.
  List<Map> _repos() {
    final repos = (_rest['repos'] as List? ?? const []).cast<Map>().toList();
    for (final p in _plugins) {
      final key = '${p['key'] ?? ''}';
      if (key.isEmpty || repos.any((r) => r['key'] == key)) continue;
      for (final r in _store.repos.where((r) => r['key'] == key).take(1)) {
        repos.add({'url': r['url'], 'key': key, 'name': r['name']});
      }
    }
    return repos;
  }

  void _toggle(String id, bool on) => setState(() {
    _changed = true;
    final catalog = _addons.catalog;
    if (on) {
      for (
        String? next = id;
        next != null;
        next =
            catalog.where((d) => d['id'] == next).firstOrNull?['parent']
                as String?
      ) {
        _on.add(next);
      }
      return;
    }
    final off = {id};
    for (final d in catalog) {
      if (off.contains(d['parent'])) off.add('${d['id']}');
    }
    _on.removeAll(off);
  });

  int _pluginAt(Map item) => _plugins.indexWhere(
    (p) =>
        p['id'] == item['id'] && '${p['key'] ?? ''}' == '${item['key'] ?? ''}',
  );

  void _togglePlugin(Map item, bool on) => setState(() {
    _changed = true;
    _plugins.removeWhere((p) => p['id'] == item['id']);
    if (on) _plugins.add({'id': item['id'], 'key': item['key'] ?? ''});
  });

  Future<void> _settings(Map item) async {
    final plugin = _plugins[_pluginAt(item)];
    final text = await editSettings(
      context,
      title: '${item['name']}',
      settings: plugin['settings'] ?? const <String, dynamic>{},
      save: (text) async => jsonDecode(text),
    );
    if (text == null || !mounted) return;
    setState(() {
      _changed = true;
      plugin['settings'] = jsonDecode(text);
    });
  }

  Future<void> _asText() async {
    final text = await editSettings(
      context,
      title: 'Preset',
      settings: _json,
      save: (text) async {
        if ((jsonDecode(text) as Map)['covey_preset'] == null) {
          throw const FormatException('This is not a Covey preset.');
        }
      },
    );
    if (text == null || !mounted) return;
    setState(() {
      _changed = true;
      _take(jsonDecode(text) as Map);
    });
  }

  Future<void> _save() async {
    final name = await showCoveyPrompt(
      context,
      title: 'Save as preset',
      hintText: 'Name',
      initialValue: _name ?? '',
      confirmLabel: 'Save',
    );
    if (name == null || name.trim().isEmpty || !mounted) return;
    try {
      await widget.core.run([
        'preset',
        'save',
        name.trim(),
        '-',
      ], input: jsonEncode(_json));
      if (!mounted) return;
      setState(() {
        _name = name.trim();
        _changed = false;
        _error = null;
      });
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    }
  }

  Future<void> _delete() async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('Delete the preset $_name?'),
        content: const Text(
          'Computers that were set up with it stay as they are.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Delete'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    try {
      await widget.core.run(['preset', 'remove', _name!]);
      if (mounted) Navigator.pop(context, const PresetChoice(presetNeeded));
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    }
  }

  void _use() => Navigator.pop(
    context,
    PresetChoice(_name != null && !_changed ? '=$_name' : presetCustom, _json),
  );

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: Listenable.merge([_addons, _store]),
    builder: (context, _) {
      final offered = _store.items.where((i) => i['type'] == 'plugin').toList();
      // A plugin the preset has is listed even when no repository offers it now.
      final plugins = [
        ...offered,
        for (final p in _plugins)
          if (!offered.any(
            (i) =>
                i['id'] == p['id'] &&
                '${i['key'] ?? ''}' == '${p['key'] ?? ''}',
          ))
            {...p, 'name': p['id']},
      ];
      final commands = (_rest['run'] as List? ?? const []).length;
      return Scaffold(
        appBar: AppBar(
          title: Text(_name ?? 'What it gets'),
          actions: [
            PopupMenuButton<void>(
              key: const ValueKey('preset-menu'),
              itemBuilder: (_) => [
                PopupMenuItem(
                  onTap: _save,
                  child: const Text('Save as preset'),
                ),
                PopupMenuItem(
                  onTap: _asText,
                  child: const Text('Edit as text'),
                ),
                if (_name != null)
                  PopupMenuItem(
                    onTap: _delete,
                    child: const Text('Delete preset'),
                  ),
              ],
            ),
          ],
        ),
        bottomNavigationBar: SafeArea(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
            child: FilledButton(
              key: const ValueKey('preset-use'),
              onPressed: _use,
              child: const Text('Use this'),
            ),
          ),
        ),
        body: SafeArea(
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 720),
              child: ListView(
                padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
                children: [
                  if (_error case final error?)
                    Padding(
                      padding: const EdgeInsets.symmetric(vertical: 8),
                      child: Text(
                        error,
                        style: TextStyle(
                          color: Theme.of(context).colorScheme.error,
                        ),
                      ),
                    ),
                  for (final d in _addons.catalog)
                    if (d['parent'] == null || _on.contains(d['parent']))
                      CheckboxListTile(
                        key: ValueKey('preset-${d['id']}'),
                        contentPadding: EdgeInsets.only(
                          left: d['parent'] == null ? 4 : 32 + 28.0 * _depth(d),
                        ),
                        secondary: d['parent'] == null
                            ? Icon(addonIcon('${d['id']}'))
                            : null,
                        title: Text('${d['name']}'),
                        value: _on.contains(d['id']),
                        onChanged: (v) => _toggle('${d['id']}', v == true),
                      ),
                  if (plugins.isNotEmpty) const Divider(),
                  for (final item in plugins)
                    Row(
                      children: [
                        Expanded(
                          child: CheckboxListTile(
                            key: ValueKey('preset-plugin-${item['id']}'),
                            contentPadding: const EdgeInsets.only(left: 4),
                            secondary: Icon(
                              storeIcon({...item, 'type': 'plugin'}),
                            ),
                            title: Text('${item['name']}'),
                            subtitle: '${item['repo_name'] ?? ''}'.isEmpty
                                ? null
                                : Text('${item['repo_name']}'),
                            value: _pluginAt(item) >= 0,
                            onChanged: (v) => _togglePlugin(item, v == true),
                          ),
                        ),
                        if (_pluginAt(item) >= 0)
                          IconButton(
                            key: ValueKey('preset-settings-${item['id']}'),
                            tooltip: 'Settings of ${item['name']} there',
                            icon: const Icon(Icons.tune),
                            onPressed: () => _settings(item),
                          ),
                      ],
                    ),
                  if (commands > 0)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(4, 12, 4, 0),
                      child: Text(
                        commands == 1
                            ? 'Also runs 1 Covey command there.'
                            : 'Also runs $commands Covey commands there.',
                      ),
                    ),
                ],
              ),
            ),
          ),
        ),
      );
    },
  );

  int _depth(Map addon) {
    var depth = 0;
    for (
      var parent = addon['parent'];
      parent != null && depth < 4;
      parent = _addons.catalog
          .where((d) => d['id'] == parent)
          .firstOrNull?['parent']
    ) {
      depth++;
    }
    return depth;
  }
}
