// New thread sheet and folder picker (after T3 Code's `NewTaskDraftScreen.tsx` and
// `NewTaskContextPickerScreens.tsx`): host, agent, folder, model, effort and the first prompt.

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../agents_backend.dart';
import 'agents_style.dart';
import 'provider_mark.dart';

class NewThreadResult {
  const NewThreadResult(this.host, this.threadId);
  final AgentHost host;
  final String threadId;
}

typedef BackendForHost = Future<AgentsBackend> Function(AgentHost host);

Future<NewThreadResult?> showNewThreadSheet(
  BuildContext context, {
  required List<AgentHost> hosts,
  required AgentHost initialHost,
  required BackendForHost backendFor,
  List<AgentProvider> initialProviders = const [],
}) => showModalBottomSheet<NewThreadResult>(
  context: context,
  isScrollControlled: true,
  showDragHandle: true,
  useSafeArea: true,
  builder: (_) => NewThreadSheet(
    hosts: hosts,
    initialHost: initialHost,
    backendFor: backendFor,
    initialProviders: initialProviders,
  ),
);

class NewThreadSheet extends StatefulWidget {
  const NewThreadSheet({
    super.key,
    required this.hosts,
    required this.initialHost,
    required this.backendFor,
    this.initialProviders = const [],
  });

  final List<AgentHost> hosts;
  final AgentHost initialHost;
  final BackendForHost backendFor;

  /// The initial host's agents as the tab last saw them, shown while the
  /// sheet reads them again.
  final List<AgentProvider> initialProviders;

  @override
  State<NewThreadSheet> createState() => _NewThreadSheetState();
}

class _NewThreadSheetState extends State<NewThreadSheet> {
  final _prompt = TextEditingController();
  late AgentHost _host = widget.initialHost;
  AgentsBackend? _backend;
  List<AgentProvider> _providers = const [];
  List<AgentProject> _projects = const [];
  bool _loading = true;
  bool _starting = false;
  String? _error;
  String? _providerId;
  String? _model;
  String? _effort;
  // Agents started from another device ask first unless the user opts out.
  String _permissionMode = 'approval-required';
  String? _cwd;
  int _loadToken = 0;

  @override
  void initState() {
    super.initState();
    _prompt.addListener(() => setState(() {}));
    final known = widget.initialProviders.where((p) => p.enabled).toList();
    if (known.isNotEmpty) {
      _providers = known;
      _selectProvider(known.where((p) => p.ready).firstOrNull?.id);
      _loading = false;
    }
    unawaited(_load(quiet: known.isNotEmpty));
  }

  @override
  void dispose() {
    _prompt.dispose();
    super.dispose();
  }

  AgentProvider? get _provider =>
      _providers.where((p) => p.id == _providerId).firstOrNull;

  AgentModel? get _modelInfo =>
      _provider?.models.where((m) => m.id == _model).firstOrNull;

  List<String> get _efforts {
    final m = _modelInfo;
    if (m != null && m.efforts.isNotEmpty) return m.efforts;
    return _provider?.efforts ?? const [];
  }

  Future<void> _load({bool quiet = false}) async {
    final token = ++_loadToken;
    if (!quiet) {
      setState(() {
        _loading = true;
        _error = null;
      });
    }
    try {
      final backend = await widget.backendFor(_host);
      // Only agents switched on for this host (Manage agents) can start threads.
      final providers = (await backend.providers())
          .where((p) => p.enabled)
          .toList();
      String? home;
      try {
        home = (await backend.listDirectories(null)).path;
      } catch (_) {}
      List<AgentProject> projects = const [];
      try {
        projects = await backend.projects();
      } catch (_) {}
      if (!mounted || token != _loadToken) return;
      setState(() {
        _backend = backend;
        _providers = providers;
        _projects = projects;
        _loading = false;
        final ready = providers.where((p) => p.ready);
        if (_provider == null || !_provider!.ready) {
          _selectProvider(ready.isEmpty ? null : ready.first.id);
        }
        _cwd ??= home;
      });
    } catch (e) {
      if (!mounted || token != _loadToken) return;
      setState(() {
        _loading = false;
        _backend = null;
        _providers = const [];
        _error = agentsErrorText(e);
      });
    }
  }

  void _selectProvider(String? id) {
    _providerId = id;
    final pr = _provider;
    _model =
        pr?.defaultModel ??
        (pr == null || pr.models.isEmpty ? null : pr.models.first.id);
    _effort = null;
  }

  Future<void> _pickFolder() async {
    final backend = _backend;
    if (backend == null) return;
    final path = await Navigator.of(context).push<String>(
      MaterialPageRoute(
        builder: (_) => FolderPickerScreen(
          backend: backend,
          initialPath: _cwd,
          hostName: _host.name,
        ),
      ),
    );
    if (path != null && mounted) setState(() => _cwd = path);
  }

  bool get _canStart =>
      !_starting &&
      _backend != null &&
      _provider != null &&
      _provider!.ready &&
      _cwd != null &&
      _cwd!.isNotEmpty &&
      _prompt.text.trim().isNotEmpty;

  Future<void> _start() async {
    if (!_canStart) return;
    setState(() {
      _starting = true;
      _error = null;
    });
    try {
      final project = _projects.where((p) => p.path == _cwd).firstOrNull;
      final id = await _backend!.startThread(
        AgentStartRequest(
          providerId: _providerId!,
          cwd: _cwd!,
          prompt: _prompt.text.trim(),
          model: _model,
          effort: _effort,
          projectId: project?.id,
          permissionMode: _permissionMode,
        ),
      );
      if (mounted) Navigator.pop(context, NewThreadResult(_host, id));
    } catch (e) {
      if (mounted) {
        setState(() {
          _starting = false;
          _error = agentsErrorText(e);
        });
      }
    }
  }

  Widget _label(String text, AgentsPalette p) => Padding(
    padding: const EdgeInsets.only(top: 16, bottom: 8),
    child: Text(
      text,
      style: TextStyle(
        fontSize: 12,
        fontWeight: FontWeight.w600,
        color: p.tertiary,
      ),
    ),
  );

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final available = widget.hosts.where((h) => h.available).toList();
    final pr = _provider;
    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: SingleChildScrollView(
        padding: const EdgeInsets.fromLTRB(
          kAgentsPagePadding,
          0,
          kAgentsPagePadding,
          20,
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(
              'New thread',
              style: TextStyle(
                fontSize: 20,
                fontWeight: FontWeight.w700,
                color: p.foreground,
              ),
            ),
            _label('Host', p),
            DropdownButtonFormField<String>(
              key: const ValueKey('agents-new-host'),
              initialValue: _host.key,
              isExpanded: true,
              decoration: _fieldDecoration(p),
              items: [
                for (final h in available.isEmpty ? [_host] : available)
                  DropdownMenuItem(value: h.key, child: Text(h.name)),
              ],
              onChanged: _starting
                  ? null
                  : (id) {
                      final h = widget.hosts.firstWhere((h) => h.key == id);
                      if (h.key == _host.key) return;
                      setState(() {
                        _host = h;
                        _cwd = null;
                        _providerId = null;
                      });
                      unawaited(_load());
                    },
            ),
            if (_loading)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 24),
                child: Center(child: CircularProgressIndicator()),
              )
            else ...[
              _label('Agent', p),
              if (_providers.isEmpty)
                Text(
                  'No agents on this host.',
                  style: TextStyle(color: p.muted),
                )
              else
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    for (final a in _providers)
                      ChoiceChip(
                        key: ValueKey('agents-new-provider-${a.id}'),
                        avatar: ProviderMark(providerId: a.id, size: 14),
                        label: Text(a.label),
                        selected: a.id == _providerId,
                        tooltip: a.ready
                            ? null
                            : (a.message ??
                                  (a.installed
                                      ? 'Sign in required'
                                      : 'Not installed')),
                        onSelected: a.ready && !_starting
                            ? (_) => setState(() => _selectProvider(a.id))
                            : null,
                        showCheckmark: false,
                        shape: const StadiumBorder(),
                      ),
                  ],
                ),
              if (_providers.isNotEmpty && !_providers.any((a) => a.ready))
                Padding(
                  padding: const EdgeInsets.only(top: 8),
                  child: Text(
                    'No agent is ready on ${_host.name}. Sign in to one on that computer first.',
                    style: TextStyle(fontSize: 13, color: p.warning),
                  ),
                ),
              _label('Folder', p),
              if (_projects.isNotEmpty) ...[
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    for (final proj in _projects.take(8))
                      ChoiceChip(
                        key: ValueKey('agents-new-project-${proj.id}'),
                        label: Text(proj.name),
                        selected: proj.path == _cwd,
                        showCheckmark: false,
                        shape: const StadiumBorder(),
                        onSelected: _starting
                            ? null
                            : (_) => setState(() => _cwd = proj.path),
                      ),
                  ],
                ),
                const SizedBox(height: 8),
              ],
              Material(
                color: p.groupedCard,
                borderRadius: BorderRadius.circular(14),
                child: InkWell(
                  key: const ValueKey('agents-new-folder'),
                  borderRadius: BorderRadius.circular(14),
                  onTap: _backend == null || _starting ? null : _pickFolder,
                  child: Padding(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 14,
                      vertical: 12,
                    ),
                    child: Row(
                      children: [
                        Icon(Icons.folder_outlined, size: 18, color: p.muted),
                        const SizedBox(width: 10),
                        Expanded(
                          child: Text(
                            _cwd ?? 'Choose a folder',
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              fontFamily: _cwd == null ? null : kAgentsMono,
                              fontSize: _cwd == null ? 14 : 12.5,
                              color: _cwd == null ? p.muted : p.foreground,
                            ),
                          ),
                        ),
                        Icon(Icons.chevron_right, size: 18, color: p.muted),
                      ],
                    ),
                  ),
                ),
              ),
              if (pr != null && pr.models.isNotEmpty) ...[
                _label('Model', p),
                KeyedSubtree(
                  key: ValueKey('agents-new-model-for-${pr.id}'),
                  child: DropdownButtonFormField<String>(
                    key: const ValueKey('agents-new-model'),
                    initialValue: pr.models.any((m) => m.id == _model)
                        ? _model
                        : null,
                    isExpanded: true,
                    decoration: _fieldDecoration(p),
                    items: [
                      for (final m in pr.models)
                        DropdownMenuItem(value: m.id, child: Text(m.label)),
                    ],
                    onChanged: _starting
                        ? null
                        : (v) => setState(() {
                            _model = v;
                            if (!_efforts.contains(_effort)) _effort = null;
                          }),
                  ),
                ),
              ],
              if (_efforts.isNotEmpty) ...[
                _label('Effort', p),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    for (final e in [null, ..._efforts])
                      ChoiceChip(
                        key: ValueKey('agents-new-effort-${e ?? 'default'}'),
                        label: Text(e ?? 'Default'),
                        selected: _effort == e,
                        showCheckmark: false,
                        shape: const StadiumBorder(),
                        onSelected: _starting
                            ? null
                            : (_) => setState(() => _effort = e),
                      ),
                  ],
                ),
              ],
              _label('Permissions', p),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  for (final m in kAgentPermissionModes.entries)
                    ChoiceChip(
                      key: ValueKey('agents-new-permission-${m.key}'),
                      label: Text(m.value.label),
                      selected: _permissionMode == m.key,
                      onSelected: _starting
                          ? null
                          : (_) => setState(() => _permissionMode = m.key),
                    ),
                ],
              ),
              Padding(
                padding: const EdgeInsets.only(top: 6, bottom: 4),
                child: Text(
                  kAgentPermissionModes[_permissionMode]!.detail,
                  style: TextStyle(
                    fontSize: 12,
                    color: _permissionMode == 'full-access'
                        ? p.warning
                        : p.muted,
                  ),
                ),
              ),
              _label('Prompt', p),
              TextField(
                key: const ValueKey('agents-new-prompt'),
                controller: _prompt,
                minLines: 3,
                maxLines: 8,
                enabled: !_starting,
                textCapitalization: TextCapitalization.sentences,
                decoration: _fieldDecoration(p)
                    .copyWith(hintText: 'What should the agent do?'),
              ),
            ],
            if (_error != null) ...[
              const SizedBox(height: 12),
              Text(
                _error!,
                key: const ValueKey('agents-new-error'),
                style: TextStyle(fontSize: 13, color: p.danger),
              ),
            ],
            const SizedBox(height: 16),
            FilledButton.icon(
              key: const ValueKey('agents-new-start'),
              onPressed: _canStart ? _start : null,
              style: FilledButton.styleFrom(
                minimumSize: const Size.fromHeight(48),
                shape: const StadiumBorder(),
              ),
              icon: _starting
                  ? const SizedBox.square(
                      dimension: 16,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Icon(Icons.arrow_upward),
              label: Text(_starting ? 'Starting…' : 'Start'),
            ),
          ],
        ),
      ),
    );
  }

  InputDecoration _fieldDecoration(AgentsPalette p) => InputDecoration(
    filled: true,
    fillColor: p.groupedCard,
    isDense: true,
    contentPadding: const EdgeInsets.symmetric(horizontal: 14, vertical: 12),
    border: OutlineInputBorder(
      borderRadius: BorderRadius.circular(14),
      borderSide: BorderSide.none,
    ),
  );
}

// ---------------------------------------------------------------------------------------------
// Folder picker

String _joinPath(String base, String name) {
  if (name.startsWith('/')) return name;
  if (base.endsWith('/')) return '$base$name';
  return '$base/$name';
}

String? _parentPath(String path) {
  if (path == '/' || path.isEmpty) return null;
  final trimmed = path.endsWith('/')
      ? path.substring(0, path.length - 1)
      : path;
  final i = trimmed.lastIndexOf('/');
  if (i < 0) return null;
  return i == 0 ? '/' : trimmed.substring(0, i);
}

class FolderPickerScreen extends StatefulWidget {
  const FolderPickerScreen({
    super.key,
    required this.backend,
    this.initialPath,
    this.hostName,
  });

  final AgentsBackend backend;
  final String? initialPath;
  final String? hostName;

  @override
  State<FolderPickerScreen> createState() => _FolderPickerScreenState();
}

class _FolderPickerScreenState extends State<FolderPickerScreen> {
  String? _path;
  String? _requestedPath;
  List<String> _dirs = const [];
  bool _loading = true;
  String? _error;
  int _token = 0;

  @override
  void initState() {
    super.initState();
    unawaited(_open(widget.initialPath));
  }

  Future<void> _open(String? path) async {
    final token = ++_token;
    _requestedPath = path;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final res = await widget.backend.listDirectories(path);
      if (!mounted || token != _token) return;
      final dirs = [...res.directories]
        ..sort((a, b) => a.toLowerCase().compareTo(b.toLowerCase()));
      setState(() {
        _path = res.path;
        _dirs = dirs;
        _loading = false;
      });
    } catch (e) {
      if (!mounted || token != _token) return;
      setState(() {
        _loading = false;
        _error = agentsErrorText(e);
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final path = _path;
    final segments = path == null
        ? const <String>[]
        : path.split('/').where((s) => s.isNotEmpty).toList();
    final parent = path == null ? null : _parentPath(path);
    return Scaffold(
      appBar: AppBar(
        title: Text(
          widget.hostName == null
              ? 'Choose folder'
              : 'Folder on ${widget.hostName}',
        ),
      ),
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          SizedBox(
            height: 44,
            child: ListView(
              key: const ValueKey('agents-folder-breadcrumbs'),
              scrollDirection: Axis.horizontal,
              padding: const EdgeInsets.symmetric(horizontal: 12),
              children: [
                IconButton(
                  key: const ValueKey('agents-folder-home'),
                  tooltip: 'Home folder',
                  onPressed: _loading ? null : () => _open(null),
                  icon: const Icon(Icons.home_outlined, size: 20),
                ),
                TextButton(
                  key: const ValueKey('agents-folder-crumb-root'),
                  onPressed: _loading ? null : () => _open('/'),
                  child: const Text('/'),
                ),
                for (var i = 0; i < segments.length; i++) ...[
                  Icon(Icons.chevron_right, size: 16, color: p.muted),
                  TextButton(
                    key: ValueKey('agents-folder-crumb-$i'),
                    onPressed: _loading
                        ? null
                        : () => _open('/${segments.take(i + 1).join('/')}'),
                    child: Text(segments[i]),
                  ),
                ],
              ],
            ),
          ),
          Divider(height: 1, color: p.border),
          Expanded(
            child: _loading
                ? const Center(child: CircularProgressIndicator())
                : _error != null
                ? Center(
                    child: Padding(
                      padding: const EdgeInsets.all(24),
                      child: Column(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(
                            _error!,
                            textAlign: TextAlign.center,
                            style: TextStyle(color: p.danger),
                          ),
                          const SizedBox(height: 12),
                          OutlinedButton(
                            onPressed: () => _open(_requestedPath),
                            child: const Text('Retry'),
                          ),
                        ],
                      ),
                    ),
                  )
                : ListView(
                    children: [
                      if (parent != null)
                        ListTile(
                          key: const ValueKey('agents-folder-up'),
                          leading: Icon(Icons.arrow_upward, color: p.muted),
                          title: const Text('Up'),
                          onTap: () => _open(parent),
                        ),
                      if (_dirs.isEmpty)
                        Padding(
                          padding: const EdgeInsets.all(20),
                          child: Text(
                            'No subfolders',
                            style: TextStyle(color: p.muted),
                          ),
                        ),
                      for (final d in _dirs)
                        ListTile(
                          key: ValueKey('agents-folder-entry-$d'),
                          leading: Icon(Icons.folder_outlined, color: p.muted),
                          title: Text(d.split('/').last),
                          onTap: () => _open(_joinPath(path ?? '', d)),
                        ),
                    ],
                  ),
          ),
          SafeArea(
            top: false,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
              child: FilledButton(
                key: const ValueKey('agents-folder-select'),
                onPressed: path == null || _loading || _error != null
                    ? null
                    : () => Navigator.pop(context, path),
                style: FilledButton.styleFrom(
                  minimumSize: const Size.fromHeight(48),
                  shape: const StadiumBorder(),
                ),
                child: Text(
                  path == null
                      ? 'Use this folder'
                      : 'Use ${segments.isEmpty ? '/' : segments.last}',
                ),
              ),
            ),
          ),
        ],
      ),
    );
  }
}
