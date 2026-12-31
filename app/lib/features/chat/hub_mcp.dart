// The Agent Hub's MCP registry on the Hub screen: the strip with pending changes, a server's detail with one switch per agent config, the add/edit form and the apply sheet.
import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/ui_helpers.dart' show EnterSubmitField;
import 'agents_style.dart';
import 'chat_client.dart';

/// Reads the `/hub/mcp` state.
class McpState {
  McpState(this.raw);
  final Map raw;

  Map get _registry =>
      raw['registry'] is Map ? raw['registry'] as Map : const {};
  Map get _plan => raw['plan'] is Map ? raw['plan'] as Map : const {};

  bool get editable => raw['editable'] == true;
  String get path => '${raw['path'] ?? ''}';

  Map<String, Map> get servers => {
    for (final e in ((_registry['servers'] as Map?) ?? const {}).entries)
      if (e.value is Map) '${e.key}': e.value as Map,
  };

  List<Map> _maps(Object? v) => [
    for (final e in (v as List?) ?? const [])
      if (e is Map) e,
  ];

  List<Map> get targets => _maps(_plan['targets']);
  List<Map> get changes => _maps(_plan['changes']);
  List<Map> get unmanaged => _maps(_plan['unmanaged']);
  Map get errors => (_plan['errors'] as Map?) ?? const {};
  Map get inline => (_plan['inline'] as Map?) ?? const {};

  /// Changes an apply would write (skips are notes, not writes).
  List<Map> get pending => [
    for (final c in changes)
      if (c['op'] != 'skip') c,
  ];

  String label(String target) {
    for (final t in targets) {
      if (t['id'] == target) return '${t['label']}';
    }
    return target;
  }

  List<Map> changesFor(String name) => [
    for (final c in changes)
      if (c['server'] == name) c,
  ];

  /// Where a definition runs: the program's base name or the URL's host.
  static String where(Map def) {
    final url = '${def['url'] ?? ''}';
    if (url.isNotEmpty) return Uri.tryParse(url)?.host ?? url;
    final cmd = '${def['command'] ?? ''}';
    return cmd.split('/').last;
  }

  /// List rows for the Hub's MCP section.
  List<Map> rows() {
    final out = <Map>[];
    final names = servers.keys.toList()..sort();
    for (final n in names) {
      final s = servers[n]!;
      final agents = (s['agents'] as Map?) ?? const {};
      final on = [
        for (final t in targets)
          if (agents['${t['id']}'] == true) '${t['label']}',
      ];
      final waiting = changesFor(n).where((c) => c['op'] != 'skip').length;
      out.add({
        'name': n,
        'kind': '${s['url'] ?? ''}'.isNotEmpty ? 'http' : 'stdio',
        'agents': s['removed'] == true
            ? ['Removed at next apply']
            : (on.isEmpty ? ['Starts when used'] : on),
        'target': [
          if (where(s).isNotEmpty) where(s),
          if (waiting > 0) '$waiting to apply',
        ].join(' · '),
        'registry': true,
      });
    }
    return out;
  }
}

void _snack(BuildContext context, String text) =>
    ScaffoldMessenger.maybeOf(context)
        ?.showSnackBar(SnackBar(content: Text(text)));

String _err(Object e) => e is ChatError ? e.message : '$e';

/// The MCP section's strip: changes waiting to be written, servers agents have that the
/// registry lacks, and Add.
class HubMcpStrip extends StatelessWidget {
  const HubMcpStrip({
    super.key,
    required this.state,
    required this.client,
    required this.host,
    required this.onState,
  });

  final McpState state;
  final ChatClient client;
  final String? host;
  final ValueChanged<Map> onState;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final pending = state.pending.length;
    final fresh = {for (final u in state.unmanaged) '${u['server']}'}.length;
    final status = pending > 0
        ? '$pending ${pending == 1 ? 'change' : 'changes'} to write into agent configs'
        : fresh > 0
        ? '$fresh ${fresh == 1 ? 'server' : 'servers'} in agent configs not in the hub yet'
        : 'Every agent config matches the hub';
    final strip = Container(
      key: const ValueKey('hub-mcp-strip'),
      padding: const EdgeInsets.fromLTRB(14, 8, 6, 8),
      decoration: BoxDecoration(
        border: Border(bottom: BorderSide(color: p.border)),
      ),
      child: Row(
        children: [
          Icon(
            pending > 0 ? Icons.sync_problem_outlined : Icons.hub_outlined,
            size: 18,
            color: pending > 0 ? p.warning : p.muted,
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
              status,
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 12.5, color: p.foreground),
            ),
          ),
          if (state.editable) ...[
            IconButton(
              key: const ValueKey('hub-mcp-add'),
              tooltip: 'Add server',
              icon: const Icon(Icons.add),
              onPressed: () => unawaited(
                HubMcpEditSheet.open(context, state, client, host, onState),
              ),
            ),
            if (pending > 0)
              FilledButton(
                key: const ValueKey('hub-mcp-review'),
                onPressed: () => unawaited(
                  HubMcpApplySheet.open(context, state, client, host, onState),
                ),
                child: const Text('Review'),
              )
            else if (fresh > 0)
              TextButton(
                key: const ValueKey('hub-mcp-import'),
                onPressed: () async {
                  try {
                    final out = await client.hubMcpImport(host);
                    if (out['state'] is Map) onState(out['state'] as Map);
                    if (context.mounted) {
                      final n = (out['added'] as List?)?.length ?? 0;
                      _snack(context, 'Added $n to the hub');
                    }
                  } catch (e) {
                    if (context.mounted) _snack(context, _err(e));
                  }
                },
                child: const Text('Import'),
              ),
          ],
        ],
      ),
    );
    final c = state.servers['covey'];
    if (!state.editable || (c != null && c['removed'] != true)) return strip;
    // Covey's own MCP server is not registered yet: offer it once, above the list.
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        strip,
        Container(
          key: const ValueKey('hub-mcp-covey'),
          padding: const EdgeInsets.fromLTRB(14, 8, 6, 8),
          decoration: BoxDecoration(
            border: Border(bottom: BorderSide(color: p.border)),
          ),
          child: Row(
            children: [
              Icon(
                Icons.extension_outlined,
                size: 18,
                color: Theme.of(context).colorScheme.primary,
              ),
              const SizedBox(width: 10),
              Expanded(
                child: Text(
                  'Covey\'s own tools for every agent: devices, browser, '
                  'questions to you and these hub files',
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12.5, color: p.foreground),
                ),
              ),
              TextButton(
                key: const ValueKey('hub-mcp-covey-add'),
                onPressed: () async {
                  try {
                    onState(await client.hubMcpAddCovey(host));
                    if (context.mounted) {
                      _snack(
                        context,
                        'Added covey: Review writes it into each agent',
                      );
                    }
                  } catch (e) {
                    if (context.mounted) _snack(context, _err(e));
                  }
                },
                child: const Text('Add'),
              ),
            ],
          ),
        ),
      ],
    );
  }
}

/// One registry server: what it runs and a switch per agent config.
class HubMcpDetail extends StatefulWidget {
  const HubMcpDetail({
    super.key,
    required this.name,
    required this.state,
    required this.client,
    required this.host,
    required this.onState,
  });

  final String name;
  final McpState state;
  final ChatClient client;
  final String? host;
  final ValueChanged<Map> onState;

  @override
  State<HubMcpDetail> createState() => _HubMcpDetailState();
}

class _HubMcpDetailState extends State<HubMcpDetail> {
  String? _busy; // the target being switched

  Future<void> _call(Future<Map<String, dynamic>> Function() f) async {
    try {
      widget.onState(await f());
    } catch (e) {
      if (mounted) _snack(context, _err(e));
    } finally {
      if (mounted) setState(() => _busy = null);
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final st = widget.state;
    final s = st.servers[widget.name];
    if (s == null) {
      return Text('Gone from the hub', style: TextStyle(color: p.muted));
    }
    final agents = (s['agents'] as Map?) ?? const {};
    final url = '${s['url'] ?? ''}';
    final args = [for (final a in (s['args'] as List?) ?? const []) '$a'];
    final env = ((s['env'] as Map?) ?? const {}).keys.map((k) => '$k').toList()
      ..sort();
    final own = ((s['override'] as Map?) ?? const {}).keys
        .map((k) => st.label('$k'))
        .toList();
    final kept = [
      for (final k in (st.inline[widget.name] as List?) ?? const []) '$k',
    ];
    final changes = st.changesFor(widget.name);
    final mono = TextStyle(
      fontFamily: kAgentsMono,
      fontSize: 12.5,
      color: p.foreground,
    );
    Widget note(IconData icon, String text, {Color? color}) => Padding(
      padding: const EdgeInsets.only(top: 8),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(icon, size: 16, color: color ?? p.muted),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              text,
              style: TextStyle(fontSize: 12.5, color: color ?? p.muted),
            ),
          ),
        ],
      ),
    );

    return Column(
      key: const ValueKey('hub-mcp-detail'),
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        Text(
          widget.name,
          style: TextStyle(
            fontSize: 18,
            fontWeight: FontWeight.w700,
            color: p.foreground,
          ),
        ),
        const SizedBox(height: 4),
        Text(
          url.isNotEmpty
              ? 'Remote (${'${s['type'] ?? 'http'}'.toUpperCase()})'
              : 'Local program',
          style: TextStyle(color: p.muted),
        ),
        const SizedBox(height: 10),
        if (url.isNotEmpty || '${s['command'] ?? ''}'.isNotEmpty)
          Container(
            width: double.infinity,
            padding: const EdgeInsets.all(10),
            decoration: BoxDecoration(
              color: p.codeBg,
              border: Border.all(color: p.border),
              borderRadius: BorderRadius.circular(8),
            ),
            child: SelectableText(
              url.isNotEmpty ? url : [s['command'], ...args].join(' '),
              style: mono,
            ),
          ),
        if ('${s['secret_env'] ?? ''}'.isNotEmpty)
          note(
            Icons.lock_outline,
            'Credentials come from the store entry ${s['secret_env']} '
            '(covey secret env), never from the config.',
          ),
        if (env.isNotEmpty)
          note(
            Icons.list_alt,
            'Environment: ${env.join(', ')} (values hidden)',
          ),
        if (kept.isNotEmpty)
          note(
            Icons.key_outlined,
            '${kept.join(', ')} ${kept.length == 1 ? 'stays' : 'stay'} in each agent\'s own '
            'config. Put ${kept.length == 1 ? 'it' : 'them'} in the credential store and name '
            'the entry here to keep ${kept.length == 1 ? 'it' : 'them'} out of every config.',
            color: p.warning,
          ),
        if (own.isNotEmpty)
          note(
            Icons.call_split,
            own.length == 1
                ? '${own.first} keeps its own definition.'
                : '${own.join(', ')} keep their own definitions.',
          ),
        if (s['removed'] == true)
          note(
            Icons.delete_outline,
            'Removed: the next apply takes it out of every agent. Switch an agent on to keep it.',
            color: p.danger,
          ),
        const SizedBox(height: 14),
        if ('${s['about'] ?? ''}'.isNotEmpty)
          Padding(
            padding: const EdgeInsets.only(bottom: 10),
            child: Text('${s['about']}'),
          ),
        Text(
          widget.name == 'covey'
              ? 'Agents'
              : 'Covey starts it when an agent uses it. Load it at every '
                    'start only in:',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
        for (final t in st.targets)
          Builder(
            builder: (context) {
              final id = '${t['id']}';
              final c = changes.where((c) => c['target'] == id).firstOrNull;
              final sub = switch ('${c?['op']}') {
                'add' => 'Added at the next apply',
                'remove' => 'Removed at the next apply',
                'change' => 'Updated at the next apply',
                'skip' => '${c?['note']}',
                _ => '${t['show'] ?? t['path']}',
              };
              return SwitchListTile(
                key: ValueKey('hub-mcp-agent-$id'),
                contentPadding: EdgeInsets.zero,
                dense: true,
                title: Text('${t['label']}'),
                subtitle: Text(
                  sub,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 12,
                    color: c != null && c['op'] != 'skip' ? p.warning : p.muted,
                  ),
                ),
                value: agents[id] == true,
                onChanged: !st.editable || _busy != null
                    ? null
                    : (on) {
                        setState(() => _busy = id);
                        unawaited(
                          _call(
                            () => widget.client.hubMcpAgent(
                              widget.host,
                              widget.name,
                              id,
                              on,
                            ),
                          ),
                        );
                      },
              );
            },
          ),
        if (st.editable) ...[
          const SizedBox(height: 10),
          Row(
            children: [
              OutlinedButton.icon(
                key: const ValueKey('hub-mcp-edit'),
                icon: const Icon(Icons.edit_outlined, size: 18),
                label: const Text('Edit'),
                onPressed: () => unawaited(
                  HubMcpEditSheet.open(
                    context,
                    st,
                    widget.client,
                    widget.host,
                    widget.onState,
                    name: widget.name,
                  ),
                ),
              ),
              const Spacer(),
              if (s['removed'] != true)
                TextButton.icon(
                  key: const ValueKey('hub-mcp-remove'),
                  style: TextButton.styleFrom(foregroundColor: p.danger),
                  icon: const Icon(Icons.delete_outline, size: 18),
                  label: const Text('Remove'),
                  onPressed: () => unawaited(
                    _call(
                      () =>
                          widget.client.hubMcpRemove(widget.host, widget.name),
                    ),
                  ),
                ),
            ],
          ),
        ] else
          note(
            Icons.visibility_outlined,
            'Read only: changing MCP servers needs Agent Hub (manage) on that device.',
          ),
      ],
    );
  }
}

/// Add or edit a server.
class HubMcpEditSheet extends StatefulWidget {
  const HubMcpEditSheet({
    super.key,
    required this.state,
    required this.client,
    required this.host,
    required this.onState,
    this.name,
  });

  final McpState state;
  final ChatClient client;
  final String? host;
  final ValueChanged<Map> onState;
  final String? name; // editing this server; null adds one

  static Future<void> open(
    BuildContext context,
    McpState state,
    ChatClient client,
    String? host,
    ValueChanged<Map> onState, {
    String? name,
  }) => showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (_) => HubMcpEditSheet(
      state: state,
      client: client,
      host: host,
      onState: onState,
      name: name,
    ),
  );

  @override
  State<HubMcpEditSheet> createState() => _HubMcpEditSheetState();
}

class _HubMcpEditSheetState extends State<HubMcpEditSheet> {
  late final Map _old = widget.state.servers[widget.name] ?? const {};
  late final _name = TextEditingController(text: widget.name ?? '');
  late final _command = TextEditingController(text: '${_old['command'] ?? ''}');
  late final _args = TextEditingController(
    text: [for (final a in (_old['args'] as List?) ?? const []) '$a']
        .join('\n'),
  );
  late final _url = TextEditingController(text: '${_old['url'] ?? ''}');
  late final _about = TextEditingController(text: '${_old['about'] ?? ''}');
  late final _secret = TextEditingController(
    text: '${_old['secret_env'] ?? ''}',
  );
  late bool _remote = '${_old['url'] ?? ''}'.isNotEmpty;
  late final Map<String, bool> _agents = {
    for (final t in widget.state.targets)
      '${t['id']}':
          ((_old['agents'] as Map?) ?? const {})['${t['id']}'] == true,
  };
  bool _shared = false;
  bool _saving = false;
  String? _error;

  @override
  void dispose() {
    for (final c in [_name, _command, _args, _url, _secret, _about]) {
      c.dispose();
    }
    super.dispose();
  }

  Future<void> _save() async {
    final def = <String, dynamic>{
      if (_remote) ...{
        'type': '${_old['type'] ?? ''}'.isNotEmpty && _old['url'] != null
            ? _old['type']
            : 'http',
        'url': _url.text.trim(),
        if (_old['headers'] is Map) 'headers': _old['headers'],
      } else ...{
        'command': _command.text.trim(),
        'args': [
          for (final l in _args.text.split('\n'))
            if (l.trim().isNotEmpty) l.trim(),
        ],
        if (_old['env'] is Map) 'env': _old['env'],
        if (_secret.text.trim().isNotEmpty) 'secret_env': _secret.text.trim(),
      },
    };
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      final st = await widget.client.hubMcpPut(widget.host, {
        'name': _name.text.trim(),
        'def': def,
        'agents': _agents,
        'about': _about.text.trim(),
        'shared': _shared,
      });
      widget.onState(st);
      if (mounted) Navigator.of(context).pop();
    } catch (e) {
      if (mounted) {
        setState(() {
          _saving = false;
          _error = _err(e);
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final editing = widget.name != null;
    final own = ((_old['override'] as Map?) ?? const {}).isNotEmpty;
    InputDecoration deco(String label, {String? hint}) => InputDecoration(
      labelText: label,
      hintText: hint,
      isDense: true,
      border: const OutlineInputBorder(),
    );
    return SafeArea(
      child: Padding(
        padding: EdgeInsets.only(
          bottom: MediaQuery.viewInsetsOf(context).bottom,
        ),
        child: SingleChildScrollView(
          key: const ValueKey('hub-mcp-edit-sheet'),
          padding: const EdgeInsets.fromLTRB(20, 0, 20, 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                editing ? 'Edit ${widget.name}' : 'Add MCP server',
                style: TextStyle(
                  fontSize: 17,
                  fontWeight: FontWeight.w700,
                  color: p.foreground,
                ),
              ),
              const SizedBox(height: 12),
              if (!editing) ...[
                TextField(
                  key: const ValueKey('hub-mcp-name'),
                  controller: _name,
                  decoration: deco('Name', hint: 'letters, digits, - _ .'),
                ),
                const SizedBox(height: 10),
              ],
              TextField(
                key: const ValueKey('hub-mcp-about'),
                controller: _about,
                decoration: deco(
                  'What it is for',
                  hint: 'One line; agents choose by it',
                ),
              ),
              const SizedBox(height: 10),
              SegmentedButton<bool>(
                segments: const [
                  ButtonSegment(value: false, label: Text('Program')),
                  ButtonSegment(value: true, label: Text('Remote URL')),
                ],
                selected: {_remote},
                onSelectionChanged: (v) => setState(() => _remote = v.first),
              ),
              const SizedBox(height: 10),
              if (_remote)
                TextField(
                  key: const ValueKey('hub-mcp-url'),
                  controller: _url,
                  keyboardType: TextInputType.url,
                  decoration: deco('URL', hint: 'https://…/mcp'),
                )
              else ...[
                TextField(
                  key: const ValueKey('hub-mcp-command'),
                  controller: _command,
                  decoration: deco('Command', hint: '/usr/bin/tool or npx'),
                ),
                const SizedBox(height: 10),
                EnterSubmitField(
                  controller: _args,
                  onSubmit: () {
                    if (!_saving) unawaited(_save());
                  },
                  builder: (context, focusNode) => TextField(
                    key: const ValueKey('hub-mcp-args'),
                    controller: _args,
                    focusNode: focusNode,
                    minLines: 1,
                    maxLines: 5,
                    textInputAction: TextInputAction.newline,
                    decoration: deco('Arguments', hint: 'one per line'),
                  ),
                ),
                const SizedBox(height: 10),
                TextField(
                  key: const ValueKey('hub-mcp-secret'),
                  controller: _secret,
                  decoration: deco(
                    'Credentials from the store (optional)',
                    hint: 'store entry of KEY=value lines',
                  ),
                ),
              ],
              const SizedBox(height: 12),
              Text(
                'Load at every start in',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
              const SizedBox(height: 6),
              Wrap(
                spacing: 6,
                runSpacing: 6,
                children: [
                  for (final t in widget.state.targets)
                    FilterChip(
                      key: ValueKey('hub-mcp-pick-${t['id']}'),
                      label: Text('${t['label']}'),
                      selected: _agents['${t['id']}'] == true,
                      onSelected: (v) =>
                          setState(() => _agents['${t['id']}'] = v),
                    ),
                ],
              ),
              if (own)
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  dense: true,
                  value: _shared,
                  onChanged: (v) => setState(() => _shared = v ?? false),
                  title: const Text('Use this definition for every agent'),
                  subtitle: Text(
                    'Some agents keep their own version now.',
                    style: TextStyle(fontSize: 12, color: p.muted),
                  ),
                ),
              if (_error != null) ...[
                const SizedBox(height: 8),
                Text(_error!, style: TextStyle(color: p.danger)),
              ],
              const SizedBox(height: 14),
              FilledButton(
                key: const ValueKey('hub-mcp-save'),
                onPressed: _saving ? null : () => unawaited(_save()),
                child: Text(_saving ? 'Saving…' : 'Save'),
              ),
              const SizedBox(height: 6),
              Text(
                'Saved in the hub. Agent configs change only when you apply.',
                textAlign: TextAlign.center,
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// What an apply writes, per agent config, and the apply itself.
class HubMcpApplySheet extends StatefulWidget {
  const HubMcpApplySheet({
    super.key,
    required this.state,
    required this.client,
    required this.host,
    required this.onState,
  });

  final McpState state;
  final ChatClient client;
  final String? host;
  final ValueChanged<Map> onState;

  static Future<void> open(
    BuildContext context,
    McpState state,
    ChatClient client,
    String? host,
    ValueChanged<Map> onState,
  ) => showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (_) => HubMcpApplySheet(
      state: state,
      client: client,
      host: host,
      onState: onState,
    ),
  );

  @override
  State<HubMcpApplySheet> createState() => _HubMcpApplySheetState();
}

class _HubMcpApplySheetState extends State<HubMcpApplySheet> {
  bool _busy = false;
  String? _error;

  Future<void> _apply() async {
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final res = await widget.client.hubMcpApply(widget.host);
      final written = [
        for (final t in (res['written'] as List?) ?? const [])
          widget.state.label('$t'),
      ];
      final errors = (res['errors'] as Map?) ?? const {};
      widget.onState(await widget.client.hubMcp(widget.host));
      if (!mounted) return;
      if (errors.isNotEmpty) {
        setState(() {
          _busy = false;
          _error = [
            for (final e in errors.entries)
              '${widget.state.label('${e.key}')}: ${e.value}',
          ].join('\n');
        });
        return;
      }
      Navigator.of(context).pop();
      _snack(
        context,
        written.isEmpty ? 'Nothing to write' : 'Updated ${written.join(', ')}',
      );
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = _err(e);
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final st = widget.state;
    final byTarget = <String, List<Map>>{};
    for (final c in st.changes) {
      byTarget.putIfAbsent('${c['target']}', () => []).add(c);
    }
    final n = st.pending.length;
    return SafeArea(
      child: Column(
        key: const ValueKey('hub-mcp-apply-sheet'),
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  'Write into agent configs',
                  style: TextStyle(
                    fontSize: 17,
                    fontWeight: FontWeight.w700,
                    color: p.foreground,
                  ),
                ),
                const SizedBox(height: 4),
                Text(
                  'Only the MCP servers in each file change. The old files stay '
                  'for 7 days in ~/.afzl-covey/.rollback. Agents pick the change up '
                  'in their next session.',
                  style: TextStyle(fontSize: 12.5, color: p.muted),
                ),
              ],
            ),
          ),
          Flexible(
            child: ListView(
              shrinkWrap: true,
              padding: const EdgeInsets.symmetric(horizontal: 20),
              children: [
                for (final e in byTarget.entries) ...[
                  Padding(
                    padding: const EdgeInsets.only(top: 10, bottom: 2),
                    child: Text(
                      st.label(e.key),
                      style: TextStyle(
                        fontWeight: FontWeight.w600,
                        color: p.foreground,
                      ),
                    ),
                  ),
                  for (final c in e.value)
                    Padding(
                      padding: const EdgeInsets.symmetric(vertical: 3),
                      child: Row(
                        children: [
                          Icon(
                            switch ('${c['op']}') {
                              'add' => Icons.add_circle_outline,
                              'remove' => Icons.remove_circle_outline,
                              'change' => Icons.edit_outlined,
                              _ => Icons.info_outline,
                            },
                            size: 18,
                            color: switch ('${c['op']}') {
                              'add' => p.success,
                              'remove' => p.danger,
                              'change' => p.warning,
                              _ => p.muted,
                            },
                          ),
                          const SizedBox(width: 8),
                          Expanded(
                            child: Text(
                              c['op'] == 'skip'
                                  ? '${c['server']}: ${c['note']}'
                                  : '${c['server']}',
                              maxLines: 2,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(color: p.foreground),
                            ),
                          ),
                        ],
                      ),
                    ),
                ],
                for (final e in st.errors.entries)
                  Padding(
                    padding: const EdgeInsets.only(top: 10),
                    child: Text(
                      '${st.label('${e.key}')}: cannot read its config (${e.value})',
                      style: TextStyle(fontSize: 12.5, color: p.danger),
                    ),
                  ),
              ],
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 12, 20, 12),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                if (_error != null) ...[
                  Text(_error!, style: TextStyle(color: p.danger)),
                  const SizedBox(height: 8),
                ],
                FilledButton(
                  key: const ValueKey('hub-mcp-apply'),
                  onPressed: _busy || n == 0 ? null : () => unawaited(_apply()),
                  child: Text(
                    _busy
                        ? 'Writing…'
                        : 'Apply $n ${n == 1 ? 'change' : 'changes'}',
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
