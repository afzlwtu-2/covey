/// New Project (Projects tab): picks a workspace (~/@Projects, an @-workspace in it, or a root the owner added such as ~/@Teresol), an optional subworkspace and a name, then creates the folder with Git on this device.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/ui_helpers.dart' show showCoveyPrompt;
import '../../core/formatters.dart' show workspaceName;
import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_new.dart' show ChatDeviceField;

/// Shows New Project and returns the device and folder of the project it created.
Future<({String? host, String path})?> showNewProjectSheet(
  BuildContext context, {
  required ChatClient client,
  String? host,
  List<ChatHost> hosts = const [],
}) => showModalBottomSheet<({String? host, String path})>(
  context: context,
  isScrollControlled: true,
  showDragHandle: true,
  builder: (_) => NewProjectSheet(client: client, host: host, hosts: hosts),
);

class NewProjectSheet extends StatefulWidget {
  const NewProjectSheet({
    super.key,
    required this.client,
    this.host,
    this.hosts = const [],
  });

  final ChatClient client;

  /// The device the project is made on: this one (null) unless a caller names another.
  final String? host;
  final List<ChatHost> hosts;

  @override
  State<NewProjectSheet> createState() => _NewProjectSheetState();
}

class _NewProjectSheetState extends State<NewProjectSheet> {
  static const _addRoot = '\u0000add';
  final _name = TextEditingController();
  String? _host;
  List<String> _roots = const [];
  List<Map<String, dynamic>> _targets = const [];
  bool _loaded = false;
  bool _slow = false;
  bool _busy = false;
  String? _error;
  String? _workspace;
  String? _sub;
  int _wsReset = 0;

  @override
  void initState() {
    super.initState();
    _host = widget.host;
    unawaited(_load());
  }

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    final host = _host;
    setState(() {
      _loaded = false;
      _roots = const [];
      _targets = const [];
      _slow = false;
      _error = null;
    });
    // A spinner only when the device takes a moment to answer.
    unawaited(
      Future<void>.delayed(const Duration(milliseconds: 300), () {
        if (mounted && !_loaded && _host == host) setState(() => _slow = true);
      }),
    );
    try {
      final r = await widget.client.projectTargets(host);
      if (!mounted || _host != host) return;
      _apply(r.roots, r.targets);
    } catch (e) {
      if (!mounted || _host != host) return;
      setState(() {
        _loaded = true;
        _targets = const [];
        _error =
            'Could not read the workspaces on this device: ${agentsErrorText(e)}';
      });
    }
  }

  void _apply(List<String> roots, List<Map<String, dynamic>> targets) {
    setState(() {
      _loaded = true;
      _roots = roots;
      _targets = targets;
      final top = _topLevel;
      if (_workspace == null || !top.contains(_workspace)) {
        _workspace = top.isEmpty ? null : top.first;
      }
      if (_sub != null && !_subs.contains(_sub)) _sub = null;
    });
  }

  /// Roots and the workspaces directly in them: the first picker.
  List<String> get _topLevel => [
    for (final t in _targets)
      if ('${t['parent'] ?? ''}'.isEmpty || '${t['parent']}' == '${t['root']}')
        '${t['path']}',
  ];

  /// Subworkspaces of the chosen workspace (not of a root, whose workspaces are above).
  List<String> get _subs => [
    if (_workspace != null && !_roots.contains(_workspace))
      for (final t in _targets)
        if ('${t['parent'] ?? ''}' == _workspace) '${t['path']}',
  ];

  String get _target => _sub ?? _workspace ?? '';

  /// A picker entry as people say it: ~/@Projects is the Workspace Home, other entries are
  /// named without their @ (`@Projects/@Firm` → Firm, `@Teresol` → Teresol).
  String _short(String path) => path == '@Projects'
      ? 'Workspace Home (~/@Projects)'
      : workspaceName(
          path.startsWith('@Projects/') ? path.substring(10) : path,
        );

  Future<void> _addWorkspaceRoot() async {
    final path = await showCoveyPrompt(
      context,
      title: 'Add a workspace folder',
      hintText: '~/@Teresol',
      helperText:
          'A folder in your home that holds projects, like ~/@Projects. '
          '@-folders inside it become its workspaces.',
      inputKey: const ValueKey('new-project-root-path'),
      confirmKey: const ValueKey('new-project-root-add'),
    );
    if (path == null || path.trim().isEmpty || !mounted) return;
    final host = _host;
    setState(() => _busy = true);
    try {
      final extra = [
        for (final r in _roots)
          if (r != '@Projects') '~/$r',
      ];
      final r = await widget.client.saveWorkspaceRoots(host, [
        ...extra,
        path.trim(),
      ]);
      if (!mounted || _host != host) return;
      final added = r.roots.where((x) => !_roots.contains(x)).firstOrNull;
      _apply(r.roots, r.targets);
      if (added != null) setState(() => _workspace = added);
    } catch (e) {
      if (mounted) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _create() async {
    final name = _name.text.trim();
    if (name.isEmpty || _target.isEmpty) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final path = await widget.client.createProject(_host, _target, name);
      if (mounted) Navigator.pop(context, (host: _host, path: path));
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
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final top = _topLevel;
    final subs = _subs;
    final name = _name.text.trim();
    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                'New project',
                style: TextStyle(
                  fontSize: 18,
                  fontWeight: FontWeight.w700,
                  color: p.foreground,
                ),
              ),
              const SizedBox(height: 8),
              if (widget.hosts.length > 1) ...[
                ChatDeviceField(
                  key: const ValueKey('new-project-device'),
                  devices: widget.hosts,
                  selected: _host,
                  onChanged: _busy
                      ? null
                      : (host) {
                          if (host == null || host.id == _host) return;
                          setState(() {
                            _host = host.id;
                            _workspace = null;
                            _sub = null;
                          });
                          unawaited(_load());
                        },
                ),
                const SizedBox(height: 8),
              ],
              if (!_loaded && _slow)
                const Padding(
                  padding: EdgeInsets.all(16),
                  child: Center(
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                ),
              if (_loaded && top.isEmpty && _error == null)
                Text(
                  'This device has no workspace folder yet. Update Covey on it, '
                  'then try again.',
                  style: TextStyle(color: p.muted),
                ),
              if (_loaded && top.isNotEmpty) ...[
                // Rebuilt from the current choice, so "Add a workspace folder…" never
                // stays selected.
                KeyedSubtree(
                  key: ValueKey('ws-$_workspace-${_roots.length}-$_wsReset'),
                  child: DropdownButtonFormField<String>(
                    key: const ValueKey('new-project-workspace'),
                    initialValue: _workspace,
                    isExpanded: true,
                    decoration: const InputDecoration(labelText: 'Workspace'),
                    items: [
                      for (final t in top)
                        DropdownMenuItem(
                          value: t,
                          child: Text(
                            _short(t),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                        ),
                      const DropdownMenuItem(
                        value: _addRoot,
                        child: Text('Add a workspace folder…'),
                      ),
                    ],
                    onChanged: _busy
                        ? null
                        : (v) {
                            if (v == _addRoot) {
                              setState(
                                () => _wsReset++,
                              ); // back to the current workspace
                              unawaited(_addWorkspaceRoot());
                              return;
                            }
                            setState(() {
                              _workspace = v;
                              _sub = null;
                            });
                          },
                  ),
                ),
                if (subs.isNotEmpty) ...[
                  const SizedBox(height: 8),
                  DropdownButtonFormField<String?>(
                    key: ValueKey('new-project-sub-$_workspace'),
                    initialValue: _sub,
                    isExpanded: true,
                    decoration: const InputDecoration(
                      labelText: 'Subworkspace (optional)',
                    ),
                    items: [
                      const DropdownMenuItem<String?>(child: Text('None')),
                      for (final s in subs)
                        DropdownMenuItem<String?>(
                          value: s,
                          child: Text(
                            workspaceName(s.split('/').last),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                        ),
                    ],
                    onChanged: _busy ? null : (v) => setState(() => _sub = v),
                  ),
                ],
                const SizedBox(height: 8),
                TextField(
                  key: const ValueKey('new-project-name'),
                  controller: _name,
                  enabled: !_busy,
                  autofocus: true,
                  textInputAction: TextInputAction.done,
                  onChanged: (_) => setState(() {}),
                  onSubmitted: (_) => unawaited(_create()),
                  decoration: const InputDecoration(
                    labelText: 'Project name',
                    hintText: 'my-app',
                  ),
                ),
                const SizedBox(height: 6),
                Text(
                  name.isEmpty
                      ? 'Creates a folder with a Git repository, then a new chat in it.'
                      : 'Creates ~/$_target/$name with Git.',
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
              ],
              if (_error != null)
                Padding(
                  padding: const EdgeInsets.only(top: 8),
                  child: Text(_error!, style: TextStyle(color: p.warning)),
                ),
              const SizedBox(height: 12),
              Row(
                mainAxisAlignment: MainAxisAlignment.end,
                children: [
                  TextButton(
                    onPressed: () => Navigator.pop(context),
                    child: const Text('Cancel'),
                  ),
                  const SizedBox(width: 8),
                  FilledButton(
                    key: const ValueKey('new-project-create'),
                    onPressed: _busy || name.isEmpty || _target.isEmpty
                        ? null
                        : () => unawaited(_create()),
                    child: const Text('Create'),
                  ),
                ],
              ),
            ],
          ),
        ),
      ),
    );
  }
}
