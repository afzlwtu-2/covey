/// Pull-based project browser: browse .gitignore projects and @ workspaces on a paired lending device to borrow, or return active loans on this device.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/formatters.dart' show workspaceName;
import 'agents_style.dart';
import 'chat_client.dart';
import 'project_inspect_sheet.dart';

class ProjectsScreen extends StatefulWidget {
  const ProjectsScreen({
    super.key,
    required this.client,
    required this.peers,
    this.initialHost,
    this.borrowMode = false,
  });

  final ChatClient client;
  final List<ChatHost> peers;

  /// Optional paired peer ID to browse immediately (e.g. when opened from Projects → Borrow).
  final String? initialHost;

  /// When true, focuses the screen on borrowing .gitignore projects from a paired lending device.
  final bool borrowMode;

  @override
  State<ProjectsScreen> createState() => _ProjectsScreenState();
}

class _ProjectsScreenState extends State<ProjectsScreen> {
  String? _host;
  List<Map> _projects = [];
  String? _error;
  bool _loading = true;
  bool _transferring = false;
  String _search = '';
  String _workspaceFilter = '';
  bool _gitignoreOnly = true;
  bool _includeSubprojects = false;

  List<ChatHost> get _remotePeers =>
      widget.peers.where((p) => p.id != null && p.id!.isNotEmpty).toList();

  @override
  void initState() {
    super.initState();
    if (widget.initialHost != null && widget.initialHost!.isNotEmpty) {
      _host = widget.initialHost;
    } else if (widget.borrowMode && _remotePeers.isNotEmpty) {
      _host = _remotePeers.first.id;
    }
    unawaited(_load());
  }

  Future<void> _load() async {
    final host = _host;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final items = await widget.client.projects(host);
      if (mounted && host == _host) {
        setState(() {
          _projects = items;
          _workspaceFilter = '';
        });
      }
    } catch (e) {
      if (mounted && host == _host) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted && host == _host) setState(() => _loading = false);
    }
  }

  String _hostName(String? id) {
    if (id == null) return 'This device';
    for (final p in widget.peers) {
      if (p.id == id) return p.name;
    }
    return id;
  }

  bool get _catalogHasGitignoreMetadata =>
      _projects.any((p) => p.containsKey('has_gitignore'));

  List<String> get _workspaces {
    final out = <String>[];
    final seen = <String>{};
    for (final p in _projects) {
      final ws = '${p['workspace'] ?? ''}'.trim();
      if (ws.isNotEmpty && seen.add(ws)) out.add(ws);
    }
    out.sort((a, b) {
      final aAt = a.startsWith('@') || a.contains('/@');
      final bAt = b.startsWith('@') || b.contains('/@');
      if (aAt != bAt) return aAt ? -1 : 1;
      return a.toLowerCase().compareTo(b.toLowerCase());
    });
    return out;
  }

  List<Map> get _visibleProjects {
    final q = _search.trim().toLowerCase();
    final hasMeta = _catalogHasGitignoreMetadata;
    final list = <Map>[];
    for (final item in _projects) {
      if (item['is_workspace'] == true && item['has_gitignore'] != true) {
        continue;
      }
      final status = '${item['status'] ?? ''}';
      if (_host != null && hasMeta) {
        if (_gitignoreOnly && item['has_gitignore'] != true) continue;
        if (!_includeSubprojects && item['is_subproject'] == true) continue;
      } else if (_host == null && widget.borrowMode) {
        if (status != 'borrowed' && status != 'pending' && status != 'returned') {
          continue;
        }
      }
      if (_workspaceFilter.isNotEmpty) {
        final ws = '${item['workspace'] ?? ''}';
        if (ws != _workspaceFilter) continue;
      }
      if (q.isNotEmpty) {
        final rel = '${item['relative'] ?? ''}'.toLowerCase();
        final name = '${item['name'] ?? ''}'.toLowerCase();
        final ws = '${item['workspace'] ?? ''}'.toLowerCase();
        if (!rel.contains(q) && !name.contains(q) && !ws.contains(q)) continue;
      }
      list.add(item);
    }
    return list;
  }

  Future<void> _checkout(Map item) async {
    var relative = '${item['relative'] ?? ''}';
    final owner = _host ?? '${item['peer'] ?? ''}';
    final remotePath = '${item['path'] ?? ''}';

    // When browsing a lending device's project with a real path, open the full
    // multi-framework ProjectInspectSheet (Borrow tab) so the borrower sees docs,
    // deps, env/keystore warnings, .git/package/.gitignore toggles, and offline readiness.
    if (_host != null && remotePath.isNotEmpty) {
      await showProjectInspectSheet(
        context,
        client: widget.client,
        hostId: _host,
        hostName: _hostName(_host),
        folderPath: remotePath,
        peers: widget.peers,
        initialTab: 2,
        onChanged: () {
          if (mounted) unawaited(_load());
        },
      );
      return;
    }

    List<String>? secrets;
    if (_host != null) {
      var credentialPaths = '';
      var enteredPath = relative;
      secrets = await showDialog<List<String>>(
        context: context,
        builder: (context) => AlertDialog(
          title: const Text('Borrow project'),
          content: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                if (relative.isEmpty)
                  TextField(
                    onChanged: (value) => enteredPath = value,
                    decoration: const InputDecoration(
                      labelText: 'Path inside ~/@Projects',
                    ),
                  )
                else
                  Text(relative),
                const SizedBox(height: 12),
                const Text(
                  'The LAN copy includes project files such as .env and skips .gitignore generated output.',
                ),
                const SizedBox(height: 12),
                TextField(
                  onChanged: (value) => credentialPaths = value,
                  minLines: 1,
                  maxLines: 4,
                  decoration: const InputDecoration(
                    labelText: 'Additional credentials (optional)',
                    helperText:
                        'Agent Hub credential names (unlocked on the lending device), one per line',
                    helperMaxLines: 2,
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
              onPressed: () => Navigator.pop(context, [
                for (final line in credentialPaths.split('\n'))
                  if (line.trim().isNotEmpty) line.trim(),
              ]),
              child: const Text('Borrow'),
            ),
          ],
        ),
      );
      relative = enteredPath.trim();
      if (secrets == null || !mounted || relative.isEmpty) return;
    }
    await _transfer(
      () => widget.client.checkoutProject(owner, relative, secrets ?? const []),
      returnToLocal: true,
    );
  }

  Future<void> _transfer(
    Future<void> Function() send, {
    bool returnToLocal = false,
  }) async {
    setState(() {
      _transferring = true;
      _error = null;
    });
    try {
      await send();
      if (!mounted) return;
      if (returnToLocal) setState(() => _host = null);
      await _load();
    } catch (e) {
      if (!mounted) return;
      if (returnToLocal) {
        setState(() => _host = null);
        await _load();
      }
      if (mounted) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _transferring = false);
    }
  }

  Widget _project(Map item) {
    final p = AgentsPalette.of(context);
    final relative = '${item['relative'] ?? ''}';
    final name = '${item['name'] ?? ''}'.isNotEmpty
        ? '${item['name']}'
        : relative.split('/').last;
    final status = '${item['status'] ?? ''}';
    final owner = '${item['peer_name'] ?? ''}';
    final lentTo = '${item['lent_to'] ?? ''}';
    final local = '${item['path'] ?? ''}';
    final ws = '${item['workspace'] ?? ''}';
    final isLent = status == 'lent';
    final isSub = item['is_subproject'] == true;

    return Opacity(
      opacity: isLent ? 0.65 : 1.0,
      child: ListTile(
        leading: Icon(
          isLent
              ? Icons.lock_outline
              : status == 'borrowed'
              ? Icons.folder_copy_outlined
              : Icons.folder_outlined,
          color: isLent ? p.warning : null,
        ),
        title: Text(name, maxLines: 1, overflow: TextOverflow.ellipsis),
        subtitle: Text(
          [
            if (relative != name) relative,
            if (ws.isNotEmpty && !relative.startsWith('$ws/')) ws,
            if (isSub && '${item['parent_relative'] ?? ''}'.isNotEmpty)
              'Sub-project of ${item['parent_relative']}',
            if (isLent) 'Locked · Lent to ${lentTo.isNotEmpty ? lentTo : 'another device'}',
            if (status == 'pending') 'Checkout pending from $owner',
            if (status == 'borrowed') 'Borrowed from $owner',
            if (status == 'returned') 'Returned to $owner · local copy kept',
          ].join('\n'),
          maxLines: 3,
          overflow: TextOverflow.ellipsis,
        ),
        onTap: _transferring || status == 'pending' || isLent
            ? null
            : _host != null
            ? () => unawaited(_checkout(item))
            : local.isEmpty
            ? null
            : () => Navigator.pop(context, local),
        trailing: switch (status) {
          'lent' => Text(
            'Lent',
            style: TextStyle(
              fontSize: 12,
              fontWeight: FontWeight.w600,
              color: p.warning,
            ),
          ),
          'pending' => TextButton(
            onPressed: _transferring ? null : () => unawaited(_checkout(item)),
            child: const Text('Retry'),
          ),
          'borrowed' => TextButton(
            onPressed: _transferring
                ? null
                : () => unawaited(
                    _transfer(() => widget.client.returnProject('${item['id']}')),
                  ),
            child: const Text('Return'),
          ),
          _ => _host != null
              ? (widget.borrowMode
                    ? FilledButton.tonal(
                        onPressed: _transferring
                            ? null
                            : () => unawaited(_checkout(item)),
                        child: const Text('Borrow'),
                      )
                    : const Icon(Icons.download_outlined))
              : const Icon(Icons.chevron_right),
        },
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final palette = AgentsPalette.of(context);
    final workspaces = _workspaces;
    final visible = _visibleProjects;

    return Scaffold(
      appBar: AppBar(
        title: Text(widget.borrowMode ? 'Borrow project' : 'Projects'),
        actions: [
          IconButton(
            tooltip: 'Refresh projects',
            onPressed: _transferring || _loading ? null : _load,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
            child: DropdownButton<String>(
              key: const ValueKey('borrow-device-picker'),
              isExpanded: true,
              value: _host ?? '',
              items: [
                DropdownMenuItem(
                  value: '',
                  child: Text(widget.borrowMode ? 'Borrowed on this device' : 'This device'),
                ),
                for (final peer in _remotePeers)
                  DropdownMenuItem(
                    value: peer.id!,
                    child: Text(peer.name, overflow: TextOverflow.ellipsis),
                  ),
              ],
              onChanged: _transferring
                  ? null
                  : (value) {
                      setState(() {
                        _host = value == '' ? null : value;
                        _projects = [];
                        _workspaceFilter = '';
                      });
                      unawaited(_load());
                    },
            ),
          ),
          if (_host != null) ...[
            if (widget.borrowMode || _projects.length > 6)
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
                child: TextField(
                  key: const ValueKey('borrow-search'),
                  onChanged: (v) => setState(() => _search = v),
                  decoration: const InputDecoration(
                    hintText: 'Search .gitignore projects or workspaces…',
                    prefixIcon: Icon(Icons.search, size: 18),
                    isDense: true,
                  ),
                ),
              ),
            if (_catalogHasGitignoreMetadata)
              SingleChildScrollView(
                scrollDirection: Axis.horizontal,
                padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
                child: Row(
                  children: [
                    FilterChip(
                      label: const Text('.gitignore projects'),
                      selected: _gitignoreOnly,
                      onSelected: (v) => setState(() => _gitignoreOnly = v),
                    ),
                    const SizedBox(width: 8),
                    FilterChip(
                      label: const Text('Sub-projects'),
                      selected: _includeSubprojects,
                      onSelected: (v) => setState(() => _includeSubprojects = v),
                    ),
                    for (final ws in workspaces) ...[
                      const SizedBox(width: 8),
                      ChoiceChip(
                        label: Text(workspaceName(ws)),
                        selected: _workspaceFilter == ws,
                        onSelected: (sel) => setState(
                          () => _workspaceFilter = sel ? ws : '',
                        ),
                      ),
                    ],
                  ],
                ),
              ),
            Align(
              alignment: Alignment.centerLeft,
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 8),
                child: TextButton.icon(
                  onPressed: _transferring
                      ? null
                      : () => unawaited(_checkout({'relative': ''})),
                  icon: const Icon(Icons.folder_open_outlined, size: 18),
                  label: const Text('Borrow by path'),
                ),
              ),
            ),
          ],
          if (_loading || _transferring) const LinearProgressIndicator(),
          if (_transferring)
            const Padding(
              padding: EdgeInsets.all(16),
              child: Text('Transferring and verifying project files…'),
            ),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.all(16),
              child: Text(_error!, style: TextStyle(color: palette.danger)),
            ),
          if (!_loading && _error == null && visible.isEmpty)
            Padding(
              padding: const EdgeInsets.all(16),
              child: Text(
                _host != null
                    ? _gitignoreOnly && _catalogHasGitignoreMetadata
                        ? 'No .gitignore projects match on ${_hostName(_host)}.'
                        : 'No projects found under ~/@Projects on ${_hostName(_host)}.'
                    : widget.borrowMode
                    ? 'No borrowed projects on this device yet. Pick a paired device above to borrow one.'
                    : 'No projects found under ~/@Projects.',
              ),
            ),
          Expanded(
            child: ListView.builder(
              itemCount: visible.length,
              itemBuilder: (context, i) => _project(visible[i]),
            ),
          ),
        ],
      ),
    );
  }
}
