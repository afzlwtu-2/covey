/// Connecting coding agents to Covey's MCP server: the entry for an agent that starts programs (VS Code, Cursor, any CLI), and keys for one that needs an address instead.
library;

import 'dart:convert';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';

/// Shown on the add-on's page while it is on.
class McpConnect extends StatefulWidget {
  const McpConnect({super.key, required this.core});
  final CoreBridge core;
  @override
  State<McpConnect> createState() => _McpConnectState();
}

class _McpConnectState extends State<McpConnect> {
  Map? _config;
  List<Map> _keys = const [];
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final config = await widget.core.run(['mcp', 'config']);
      final keys = await widget.core.run(['mcp', 'key', 'list']);
      if (!mounted) return;
      setState(() {
        _config = config as Map;
        _keys = ((keys as Map)['keys'] as List).cast<Map>();
        _error = null;
      });
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    }
  }

  Future<void> _newKey() async {
    final made = await showDialog<Map>(
      context: context,
      builder: (_) => _NewKey(core: widget.core),
    );
    if (made == null || !mounted) return;
    await showMcpEntry(
      context,
      'Key for ${made['name']}',
      made,
      note:
          'Copy it now: Covey does not keep the key and cannot show it again. '
          'It works only from this device.',
    );
    await _load();
  }

  Future<void> _remove(String name) async {
    final yes = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('Remove the key of $name?'),
        content: Text('$name can no longer use Covey.'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Remove'),
          ),
        ],
      ),
    );
    if (yes != true) return;
    try {
      await widget.core.run(['mcp', 'key', 'remove', name]);
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
      return;
    }
    await _load();
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final config = _config;
    return Column(
      key: const ValueKey('mcp-connect'),
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(0, 20, 0, 4),
          child: Text('Connect agents', style: theme.textTheme.titleSmall),
        ),
        const Text(
          'Claude Code, Codex, Qwen Code, Gemini CLI and Antigravity on this '
          'device are connected by themselves.',
        ),
        if (_error case final error?)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text(
              error,
              style: TextStyle(color: theme.colorScheme.error),
            ),
          ),
        if (config != null)
          ListTile(
            key: const ValueKey('mcp-other-agent'),
            contentPadding: EdgeInsets.zero,
            leading: const Icon(Icons.code),
            title: const Text('VS Code, Cursor or another agent'),
            subtitle: const Text('Copy the entry for its MCP settings'),
            trailing: const Icon(Icons.chevron_right),
            onTap: () => showMcpEntry(context, 'Another agent', config),
          ),
        if (config != null)
          ListTile(
            key: const ValueKey('mcp-new-key'),
            contentPadding: EdgeInsets.zero,
            leading: const Icon(Icons.key_outlined),
            title: const Text('Connect with a key'),
            subtitle: const Text(
              'For an agent that asks for an address, such as one in a container',
            ),
            trailing: const Icon(Icons.add),
            onTap: _newKey,
          ),
        for (final k in _keys)
          ListTile(
            key: ValueKey('mcp-key-${k['name']}'),
            contentPadding: const EdgeInsets.only(left: 40),
            title: Text('${k['name']}'),
            subtitle: Text(_used(k)),
            trailing: IconButton(
              tooltip: 'Remove',
              icon: const Icon(Icons.delete_outline),
              onPressed: () => _remove('${k['name']}'),
            ),
          ),
      ],
    );
  }

  static String _used(Map k) {
    final at = (k['used'] as num?)?.toInt() ?? 0;
    if (at == 0) return 'Not used yet';
    final d = DateTime.fromMillisecondsSinceEpoch(at * 1000);
    String two(int n) => '$n'.padLeft(2, '0');
    return 'Last used ${d.year}-${two(d.month)}-${two(d.day)} ${two(d.hour)}:${two(d.minute)}';
  }
}

class _NewKey extends StatefulWidget {
  const _NewKey({required this.core});
  final CoreBridge core;
  @override
  State<_NewKey> createState() => _NewKeyState();
}

class _NewKeyState extends State<_NewKey> {
  final _name = TextEditingController();
  String? _error;
  bool _busy = false;

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  Future<void> _make() async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      final made = await widget.core.run([
        'mcp',
        'key',
        'add',
        _name.text.trim(),
      ]);
      if (mounted) Navigator.pop(context, made as Map);
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = plainError(e);
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('New key'),
    content: TextField(
      key: const ValueKey('mcp-key-name'),
      controller: _name,
      autofocus: true,
      onSubmitted: (_) => _make(),
      decoration: InputDecoration(
        labelText: 'Which agent is it for?',
        hintText: 'VS Code in a container',
        errorText: _error,
        errorMaxLines: 3,
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        onPressed: _busy ? null : _make,
        child: const Text('Create'),
      ),
    ],
  );
}

/// The entry an agent's settings take, in the form that agent reads.
Future<void> showMcpEntry(
  BuildContext context,
  String title,
  Map entry, {
  String? note,
}) => showDialog<void>(
  context: context,
  builder: (_) => _EntryDialog(title: title, entry: entry, note: note),
);

class _EntryDialog extends StatefulWidget {
  const _EntryDialog({required this.title, required this.entry, this.note});
  final String title;
  final Map entry;
  final String? note;
  @override
  State<_EntryDialog> createState() => _EntryDialogState();
}

class _EntryDialogState extends State<_EntryDialog> {
  late final Map<String, String> _forms = {
    if (widget.entry['vscode'] != null)
      'VS Code': _json(widget.entry['vscode']),
    if (widget.entry['json'] != null)
      'Cursor, others': _json(widget.entry['json']),
    if (widget.entry['toml'] != null) 'TOML': '${widget.entry['toml']}'.trim(),
    if (widget.entry['key'] != null) 'Key': '${widget.entry['key']}',
  };
  late String _form = _forms.keys.first;
  bool _copied = false;

  static String _json(Object? v) =>
      const JsonEncoder.withIndent('  ').convert(v);

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return AlertDialog(
      title: Text(widget.title),
      content: SizedBox(
        width: 520,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Wrap(
                spacing: 8,
                children: [
                  for (final f in _forms.keys)
                    ChoiceChip(
                      key: ValueKey('mcp-form-$f'),
                      label: Text(f),
                      selected: _form == f,
                      onSelected: (_) => setState(() {
                        _form = f;
                        _copied = false;
                      }),
                    ),
                ],
              ),
              const SizedBox(height: 8),
              if (_form == 'VS Code')
                Text(
                  'Run "MCP: Open User Configuration" in VS Code and add:',
                  style: theme.textTheme.bodySmall,
                ),
              const SizedBox(height: 4),
              Container(
                width: double.infinity,
                padding: const EdgeInsets.all(12),
                decoration: BoxDecoration(
                  color: theme.colorScheme.surfaceContainerHighest,
                  borderRadius: BorderRadius.circular(8),
                ),
                child: SelectableText(
                  _forms[_form]!,
                  key: const ValueKey('mcp-entry'),
                  style: const TextStyle(fontFamily: 'monospace', fontSize: 12),
                ),
              ),
              if (widget.note case final note?)
                Padding(
                  padding: const EdgeInsets.only(top: 10),
                  child: Text(note),
                ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('Close'),
        ),
        FilledButton.icon(
          key: const ValueKey('mcp-copy'),
          icon: Icon(_copied ? Icons.check : Icons.copy, size: 18),
          label: Text(_copied ? 'Copied' : 'Copy'),
          onPressed: () async {
            await Clipboard.setData(ClipboardData(text: _forms[_form]!));
            if (mounted) setState(() => _copied = true);
          },
        ),
      ],
    );
  }
}
