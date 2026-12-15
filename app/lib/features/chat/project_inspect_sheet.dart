/// Project inspector and smart multi-framework borrow sheet opened from Folder Tiles on the Agents tab.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/formatters.dart';
import '../../core/ui_helpers.dart';
import '../markdown_viewer.dart';
import 'agents_style.dart';
import 'chat_client.dart';

/// Opens the project inspector & borrow modal sheet for [folderPath] on [hostId].
/// Set [initialTab] to `0` (Docs & Env), `1` (Dependencies), or `2` (Borrow & Offline).
Future<void> showProjectInspectSheet(
  BuildContext context, {
  required ChatClient client,
  required String? hostId,
  required String hostName,
  required String folderPath,
  required List<ChatHost> peers,
  String? localHostId,
  int initialTab = 0,
  VoidCallback? onChanged,
}) => showModalBottomSheet<void>(
  context: context,
  isScrollControlled: true,
  useSafeArea: true,
  builder: (_) => ProjectInspectSheet(
    client: client,
    hostId: hostId,
    hostName: hostName,
    folderPath: folderPath,
    peers: peers,
    localHostId: localHostId,
    initialTab: initialTab,
    onChanged: onChanged,
  ),
);

class ProjectInspectSheet extends StatefulWidget {
  const ProjectInspectSheet({
    super.key,
    required this.client,
    required this.hostId,
    required this.hostName,
    required this.folderPath,
    required this.peers,
    this.localHostId,
    this.initialTab = 0,
    this.onChanged,
  });

  final ChatClient client;
  final String? hostId;
  final String hostName;
  final String folderPath;
  final List<ChatHost> peers;
  final String? localHostId;
  final int initialTab;
  final VoidCallback? onChanged;

  @override
  State<ProjectInspectSheet> createState() => _ProjectInspectSheetState();
}

class _ProjectInspectSheetState extends State<ProjectInspectSheet>
    with SingleTickerProviderStateMixin {
  late final TabController _tabs;
  Map<String, dynamic>? _info;
  String? _error;
  bool _loading = true;
  bool _busy = false;

  // Borrow option selections initialized from inspection defaults.
  bool _includeGit = true;
  final Set<String> _includePaths = {};
  final Set<String> _includeExternalRefs = {};
  final Set<String> _selectedHubSecrets = {};
  String? _borrowTargetPeerId; // used when inspecting a local folder to push-borrow to a peer

  List<ChatHost> get _remotePeers =>
      widget.peers.where((p) => p.id != null && p.id!.isNotEmpty).toList();

  @override
  void initState() {
    super.initState();
    _tabs = TabController(
      length: 3,
      vsync: this,
      initialIndex: widget.initialTab.clamp(0, 2),
    );
    if (_remotePeers.isNotEmpty) {
      _borrowTargetPeerId = _remotePeers.first.id;
    }
    unawaited(_load());
  }

  @override
  void dispose() {
    _tabs.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final info = await widget.client.inspectProject(
        widget.hostId,
        widget.folderPath,
      );
      if (!mounted) return;
      final opts = _listMaps(info['borrow_options']);
      _includeGit = false;
      _includePaths.clear();
      _includeExternalRefs.clear();
      for (final o in opts) {
        final cat = '${o['category'] ?? ''}';
        final p = '${o['path'] ?? ''}';
        final def = o['default_include'] == true;
        if (cat == 'git') {
          _includeGit = def;
        } else if (cat == 'external_credential') {
          if (def && p.isNotEmpty) _includeExternalRefs.add(p);
        } else if (def && p.isNotEmpty) {
          _includePaths.add(p);
        }
      }
      setState(() {
        _info = info;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = agentsErrorText(e);
        _loading = false;
      });
    }
  }

  List<Map<String, dynamic>> _listMaps(Object? raw) => [
    for (final item in raw as List? ?? const [])
      if (item is Map) Map<String, dynamic>.from(item),
  ];

  Future<void> _openFile(String relative, {String? title}) async {
    await openMarkdownViewer(
      context,
      title: title ?? relative.split('/').last,
      subtitle: '${markdownFolderLabel(widget.folderPath)}/$relative',
      load: () async {
        final res = await widget.client.readProjectFile(
          widget.hostId,
          widget.folderPath,
          relative,
        );
        final text = '${res['content'] ?? ''}';
        final redacted = res['redacted'] == true;
        final body = redacted
            ? '> Secret values are redacted (keys only).\n\n```\n$text\n```'
            : isMarkdownName(relative)
            ? text
            : '```\n$text\n```';
        return (text: body, truncated: res['truncated'] == true);
      },
    );
  }

  Future<void> _borrowFolder() async {
    final info = _info;
    if (info == null || _busy) return;
    final projectsRel = '${info['projects_relative'] ?? ''}';
    final homeRel = '${info['home_relative'] ?? ''}';
    if (projectsRel.isEmpty && homeRel.isEmpty) {
      setState(() => _error = 'This folder cannot be borrowed.');
      return;
    }

    // If inspecting a remote peer's folder: THIS device borrows from widget.hostId.
    // If inspecting a local folder: the selected remote peer borrows from localHostId.
    final String lenderPeerId;
    final String? borrowerHost;
    if (widget.hostId != null) {
      lenderPeerId = widget.hostId!;
      borrowerHost = null;
    } else {
      final target = _borrowTargetPeerId;
      final selfId = widget.localHostId ?? '';
      if (target == null || target.isEmpty || selfId.isEmpty) {
        setState(
          () => _error = 'Choose a paired device to borrow this folder to.',
        );
        return;
      }
      lenderPeerId = selfId;
      borrowerHost = target;
    }

    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await widget.client.checkoutProject(
        lenderPeerId,
        projectsRel,
        _selectedHubSecrets.toList()..sort(),
        homeRelative: projectsRel.isEmpty ? homeRel : null,
        options: {
          'include_git': _includeGit,
          if (_includePaths.isNotEmpty)
            'include_paths': _includePaths.toList()..sort(),
          if (_includeExternalRefs.isNotEmpty)
            'include_external_refs': _includeExternalRefs.toList()..sort(),
        },
        targetHost: borrowerHost,
      );
      widget.onChanged?.call();
      if (!mounted) return;
      await _load();
      if (mounted) {
        showCoveyNotice(context, 'Folder borrowed and locked on source device.');
      }
    } catch (e) {
      if (mounted) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _returnFolder(String loanId) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await widget.client.returnProject(loanId, host: widget.hostId);
      widget.onChanged?.call();
      if (!mounted) return;
      await _load();
      if (mounted) {
        showCoveyNotice(context, 'Changes returned and folder unlocked.');
      }
    } catch (e) {
      if (mounted) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _forceUnlock(String loanId, String peerName) async {
    final ok = await showCoveyConfirm(
      context,
      title: 'Force unlock folder?',
      message:
          'This unlocks ${widget.folderPath.split('/').last} on ${widget.hostName} without waiting for $peerName to return edits. Any unreturned edits on $peerName will not be merged automatically.',
      confirmLabel: 'Unlock',
      destructive: true,
    );
    if (!ok || !mounted) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await widget.client.unlockProject(loanId, host: widget.hostId);
      widget.onChanged?.call();
      if (!mounted) return;
      await _load();
    } catch (e) {
      if (mounted) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final theme = Theme.of(context);
    final info = _info;
    final folderName = '${info?['name'] ?? widget.folderPath.split('/').last}';
    final branch = '${info?['git_branch'] ?? ''}';
    final stacks = _listMaps(info?['stacks']);

    return SizedBox(
      height: MediaQuery.sizeOf(context).height * 0.86,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 12, 8, 4),
            child: Row(
              children: [
                Icon(Icons.inventory_2_outlined, size: 20, color: p.primary),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        folderName,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.titleMedium?.copyWith(
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                      Text(
                        [
                          widget.hostName,
                          if (branch.isNotEmpty) branch,
                          if (stacks.isNotEmpty)
                            stacks.map((s) => '${s['label']}').toSet().join(' · '),
                        ].join(' · '),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 12, color: p.muted),
                      ),
                    ],
                  ),
                ),
                IconButton(
                  tooltip: 'Refresh',
                  onPressed: _loading || _busy ? null : _load,
                  icon: const Icon(Icons.refresh, size: 20),
                ),
                IconButton(
                  tooltip: 'Close',
                  onPressed: () => Navigator.pop(context),
                  icon: const Icon(Icons.close, size: 20),
                ),
              ],
            ),
          ),
          TabBar(
            controller: _tabs,
            tabs: const [
              Tab(key: ValueKey('inspect-tab-docs'), text: 'Docs & Env'),
              Tab(key: ValueKey('inspect-tab-deps'), text: 'Deps'),
              Tab(key: ValueKey('inspect-tab-borrow'), text: 'Borrow'),
            ],
          ),
          if (_loading || _busy) const LinearProgressIndicator(minHeight: 2),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 10, 16, 0),
              child: Text(
                _error!,
                style: TextStyle(color: p.danger, fontSize: 13),
              ),
            ),
          Expanded(
            child: info == null
                ? Center(
                    child: _loading
                        ? const Text('Inspecting project…')
                        : TextButton(
                            onPressed: _load,
                            child: const Text('Retry'),
                          ),
                  )
                : TabBarView(
                    controller: _tabs,
                    children: [
                      _buildDocsAndEnvTab(info, p),
                      _buildDependenciesTab(info, p),
                      _buildBorrowTab(info, p),
                    ],
                  ),
          ),
        ],
      ),
    );
  }

  Widget _buildLoanBanner(Map<String, dynamic> info, AgentsPalette p) {
    final loan = info['loan'] is Map
        ? Map<String, dynamic>.from(info['loan'] as Map)
        : const <String, dynamic>{};
    final status = '${loan['status'] ?? 'none'}';
    if (status == 'none' || status == 'returned') return const SizedBox.shrink();
    final peer = '${loan['peer_name'] ?? loan['peer'] ?? 'paired device'}';
    final loanId = '${loan['id'] ?? ''}';
    final isLent = status == 'lent';
    return Container(
      margin: const EdgeInsets.only(bottom: 12),
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: isLent ? p.warningBg : p.primary.withValues(alpha: 0.1),
        borderRadius: BorderRadius.circular(10),
        border: Border.all(
          color: isLent ? p.warning.withValues(alpha: 0.5) : p.primary,
        ),
      ),
      child: Row(
        children: [
          Icon(
            isLent ? Icons.lock_outline : Icons.folder_copy_outlined,
            size: 18,
            color: isLent ? p.warning : p.primary,
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
              isLent
                  ? 'Locked · Lent to $peer until returned'
                  : status == 'borrowed'
                  ? 'Borrowed from $peer'
                  : 'Borrow pending from $peer',
              style: TextStyle(
                fontSize: 13,
                fontWeight: FontWeight.w600,
                color: isLent ? p.warning : p.foreground,
              ),
            ),
          ),
          if (status == 'borrowed' && loanId.isNotEmpty)
            FilledButton.tonal(
              onPressed: _busy ? null : () => unawaited(_returnFolder(loanId)),
              child: const Text('Return'),
            )
          else if (isLent && loanId.isNotEmpty && widget.hostId == null)
            TextButton(
              onPressed: _busy
                  ? null
                  : () => unawaited(_forceUnlock(loanId, peer)),
              child: const Text('Unlock'),
            ),
        ],
      ),
    );
  }

  Widget _buildDocsAndEnvTab(Map<String, dynamic> info, AgentsPalette p) {
    final docs = _listMaps(info['docs']);
    final envFiles = _listMaps(info['env_files']);
    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        _buildLoanBanner(info, p),
        AgentsSectionHeader(label: 'Project docs (${docs.length})'),
        const SizedBox(height: 6),
        if (docs.isEmpty)
          Text(
            'No AGENTS.md, INDEX.md, PROGRESS.md, HANDOFF.md, or README.md found.',
            style: TextStyle(color: p.muted, fontSize: 13),
          )
        else
          for (final doc in docs)
            Card(
              margin: const EdgeInsets.only(bottom: 6),
              child: ListTile(
                dense: true,
                leading: Icon(Icons.description_outlined, size: 18, color: p.primary),
                title: Text('${doc['name']}'),
                subtitle: Text(
                  formatBytesCompact((doc['size'] as num?) ?? 0),
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
                trailing: const Icon(Icons.chevron_right, size: 18),
                onTap: () => unawaited(
                  _openFile('${doc['relative']}', title: '${doc['name']}'),
                ),
              ),
            ),
        const SizedBox(height: 16),
        AgentsSectionHeader(label: 'Env & credentials (${envFiles.length})'),
        const SizedBox(height: 6),
        if (envFiles.isEmpty)
          Text(
            'No .env, signing, keystore, or SDK config files found in this folder.',
            style: TextStyle(color: p.muted, fontSize: 13),
          )
        else
          for (final ef in envFiles)
            Card(
              margin: const EdgeInsets.only(bottom: 6),
              child: ListTile(
                dense: true,
                leading: Icon(
                  ef['kind'] == 'keystore' || ef['kind'] == 'signing_config'
                      ? Icons.key_outlined
                      : ef['kind'] == 'sdk_config'
                      ? Icons.build_outlined
                      : Icons.tune_outlined,
                  size: 18,
                  color: (ef['warning'] ?? '').toString().isNotEmpty
                      ? p.warning
                      : p.primary,
                ),
                title: Text('${ef['relative']}'),
                subtitle: Text(
                  [
                    '${ef['kind']} · ${formatBytesCompact((ef['size'] as num?) ?? 0)}',
                    if ((ef['warning'] ?? '').toString().isNotEmpty)
                      '${ef['warning']}',
                  ].join('\n'),
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
                trailing: const Icon(Icons.visibility_outlined, size: 18),
                onTap: () => unawaited(
                  _openFile('${ef['relative']}', title: '${ef['relative']}'),
                ),
              ),
            ),
      ],
    );
  }

  Widget _buildDependenciesTab(Map<String, dynamic> info, AgentsPalette p) {
    final stacks = _listMaps(info['stacks']);
    if (stacks.isEmpty) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Text(
            'No language or framework manifests detected in this folder.',
            style: TextStyle(color: p.muted),
          ),
        ),
      );
    }
    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        for (final st in stacks) _buildStackCard(st, p),
      ],
    );
  }

  Widget _buildStackCard(Map<String, dynamic> st, AgentsPalette p) {
    final deps = _listMaps(st['deps']);
    final devDeps = _listMaps(st['dev_deps']);
    final tc = st['toolchain'] is Map
        ? Map<String, dynamic>.from(st['toolchain'] as Map)
        : const <String, dynamic>{};
    final subpath = '${st['subpath'] ?? '.'}';
    final subtitle = [
      if (subpath != '.') subpath,
      '${st['manifest'] ?? ''}',
      '${deps.length} deps',
      if (devDeps.isNotEmpty) '${devDeps.length} dev',
    ].join(' · ');

    return Card(
      margin: const EdgeInsets.only(bottom: 10),
      child: ExpansionTile(
        initiallyExpanded: stacksCountSingle(st),
        title: Text(
          '${st['label']}${st['name'] != null && '${st['name']}'.isNotEmpty ? ' · ${st['name']}' : ''}',
          style: const TextStyle(fontSize: 14, fontWeight: FontWeight.w600),
        ),
        subtitle: Text(subtitle, style: TextStyle(fontSize: 12, color: p.muted)),
        childrenPadding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
        children: [
          if (tc.isNotEmpty) ...[
            Align(
              alignment: Alignment.centerLeft,
              child: Wrap(
                spacing: 6,
                runSpacing: 6,
                children: [
                  for (final e in tc.entries)
                    AgentsPill(label: '${e.key}: ${e.value}', color: p.primary),
                ],
              ),
            ),
            const SizedBox(height: 10),
          ],
          if (deps.isNotEmpty) ...[
            Align(
              alignment: Alignment.centerLeft,
              child: Text(
                'Dependencies (${deps.length})',
                style: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w600,
                  color: p.foreground,
                ),
              ),
            ),
            const SizedBox(height: 4),
            for (final d in deps)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 2),
                child: Row(
                  children: [
                    Expanded(
                      child: Text(
                        '${d['name']}',
                        style: const TextStyle(fontSize: 12.5),
                      ),
                    ),
                    Text(
                      '${d['version'] ?? ''}',
                      style: TextStyle(fontSize: 12, color: p.muted),
                    ),
                  ],
                ),
              ),
          ],
          if (devDeps.isNotEmpty) ...[
            const SizedBox(height: 8),
            Align(
              alignment: Alignment.centerLeft,
              child: Text(
                'Dev / indirect (${devDeps.length})',
                style: TextStyle(
                  fontSize: 12,
                  fontWeight: FontWeight.w600,
                  color: p.muted,
                ),
              ),
            ),
            const SizedBox(height: 4),
            for (final d in devDeps)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 2),
                child: Row(
                  children: [
                    Expanded(
                      child: Text(
                        '${d['name']}',
                        style: TextStyle(fontSize: 12, color: p.muted),
                      ),
                    ),
                    Text(
                      '${d['version'] ?? ''}',
                      style: TextStyle(fontSize: 11.5, color: p.tertiary),
                    ),
                  ],
                ),
              ),
          ],
        ],
      ),
    );
  }

  bool stacksCountSingle(Map<String, dynamic> st) =>
      _listMaps(_info?['stacks']).length == 1;

  Widget _buildBorrowTab(Map<String, dynamic> info, AgentsPalette p) {
    final readiness = _listMaps(info['readiness']);
    final opts = _listMaps(info['borrow_options']);
    final hubSecrets = [
      for (final s in info['hub_secrets'] as List? ?? const []) '$s',
    ];
    final loan = info['loan'] is Map
        ? Map<String, dynamic>.from(info['loan'] as Map)
        : const <String, dynamic>{};
    final loanStatus = '${loan['status'] ?? 'none'}';
    final canBorrow = info['can_borrow'] == true &&
        (loanStatus == 'none' || loanStatus == 'returned');

    final gitOpts = opts.where((o) => o['category'] == 'git').toList();
    final extOpts =
        opts.where((o) => o['category'] == 'external_credential').toList();
    final pkgOpts = opts.where((o) => o['category'] == 'packages').toList();
    final genOpts = opts.where((o) => o['category'] == 'generated').toList();

    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        _buildLoanBanner(info, p),
        const AgentsSectionHeader(label: 'Offline readiness'),
        const SizedBox(height: 6),
        for (final item in readiness)
          Padding(
            padding: const EdgeInsets.only(bottom: 8),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Icon(
                  switch (item['severity']) {
                    'ok' => Icons.check_circle_outline,
                    'action' => Icons.error_outline,
                    _ => Icons.warning_amber_rounded,
                  },
                  size: 18,
                  color: switch (item['severity']) {
                    'ok' => p.working,
                    'action' => p.danger,
                    _ => p.warning,
                  },
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '${item['title']}',
                        style: const TextStyle(
                          fontSize: 13,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                      Text(
                        '${item['detail']}',
                        style: TextStyle(fontSize: 12, color: p.muted),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
        const SizedBox(height: 12),
        if (!canBorrow && loanStatus == 'none')
          Text(
            '${info['borrow_reason'] ?? 'This folder cannot be borrowed.'}',
            style: TextStyle(color: p.muted, fontSize: 13),
          )
        else if (canBorrow) ...[
          const AgentsSectionHeader(label: 'Borrow options'),
          const SizedBox(height: 4),
          Text(
            'Project files and .env configs are always included. Choose optional history, packages, external signing stores, or generated outputs below. The source folder stays locked until returned.',
            style: TextStyle(fontSize: 12, color: p.muted),
          ),
          const SizedBox(height: 8),
          if (widget.hostId == null && _remotePeers.isNotEmpty) ...[
            DropdownButtonFormField<String>(
              initialValue: _borrowTargetPeerId,
              decoration: const InputDecoration(
                labelText: 'Borrow to device',
                isDense: true,
              ),
              items: [
                for (final peer in _remotePeers)
                  DropdownMenuItem(
                    value: peer.id!,
                    child: Text(peer.name, overflow: TextOverflow.ellipsis),
                  ),
              ],
              onChanged: _busy
                  ? null
                  : (v) => setState(() => _borrowTargetPeerId = v),
            ),
            const SizedBox(height: 8),
          ],
          for (final o in gitOpts)
            CheckboxListTile(
              dense: true,
              contentPadding: EdgeInsets.zero,
              value: _includeGit,
              onChanged: _busy
                  ? null
                  : (v) => setState(() => _includeGit = v == true),
              title: Text('${o['label']}'),
              subtitle: Text(
                '${formatBytesCompact((o['bytes'] as num?) ?? 0)} · ${o['files']} files',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ),
          for (final o in extOpts)
            CheckboxListTile(
              dense: true,
              contentPadding: EdgeInsets.zero,
              value: _includeExternalRefs.contains('${o['path']}'),
              onChanged: _busy
                  ? null
                  : (v) => setState(() {
                      final path = '${o['path']}';
                      if (v == true) {
                        _includeExternalRefs.add(path);
                      } else {
                        _includeExternalRefs.remove(path);
                      }
                    }),
              title: Text('${o['label']}'),
              subtitle: Text(
                '${o['warning'] ?? ''} · ${formatBytesCompact((o['bytes'] as num?) ?? 0)}',
                style: TextStyle(fontSize: 12, color: p.warning),
              ),
            ),
          if (pkgOpts.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(
              'Packages & dependencies',
              style: TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w600,
                color: p.foreground,
              ),
            ),
            for (final o in pkgOpts) _buildDirOptionTile(o, p),
          ],
          if (genOpts.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(
              'Generated build outputs (detected · excluded by default)',
              style: TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w600,
                color: p.muted,
              ),
            ),
            for (final o in genOpts) _buildDirOptionTile(o, p),
          ],
          if (hubSecrets.isNotEmpty) ...[
            const SizedBox(height: 8),
            ExpansionTile(
              tilePadding: EdgeInsets.zero,
              title: Text(
                'Agent Hub credentials (${_selectedHubSecrets.length} selected)',
                style: const TextStyle(fontSize: 13),
              ),
              children: [
                for (final name in hubSecrets)
                  CheckboxListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    value: _selectedHubSecrets.contains(name),
                    onChanged: _busy
                        ? null
                        : (v) => setState(() {
                            if (v == true) {
                              _selectedHubSecrets.add(name);
                            } else {
                              _selectedHubSecrets.remove(name);
                            }
                          }),
                    title: Text(name, style: const TextStyle(fontSize: 12.5)),
                  ),
              ],
            ),
          ],
          const SizedBox(height: 14),
          FilledButton.icon(
            key: const ValueKey('project-borrow-submit'),
            onPressed: _busy || (widget.hostId == null && _remotePeers.isEmpty)
                ? null
                : () => unawaited(_borrowFolder()),
            icon: const Icon(Icons.folder_copy_outlined, size: 18),
            label: Text(
              widget.hostId != null
                  ? 'Borrow to this device'
                  : _remotePeers.isEmpty
                  ? 'No paired device available'
                  : 'Borrow to ${_remotePeers.firstWhere((e) => e.id == _borrowTargetPeerId, orElse: () => _remotePeers.first).name}',
            ),
          ),
        ],
      ],
    );
  }

  Widget _buildDirOptionTile(Map<String, dynamic> o, AgentsPalette p) {
    final path = '${o['path']}';
    final warn = '${o['warning'] ?? ''}';
    return CheckboxListTile(
      dense: true,
      contentPadding: EdgeInsets.zero,
      value: _includePaths.contains(path),
      onChanged: _busy
          ? null
          : (v) => setState(() {
              if (v == true) {
                _includePaths.add(path);
              } else {
                _includePaths.remove(path);
              }
            }),
      title: Text('${o['label']}', style: const TextStyle(fontSize: 13)),
      subtitle: Text(
        [
          '${formatBytesCompact((o['bytes'] as num?) ?? 0)} · ${o['files']} files',
          if (warn.isNotEmpty) warn,
        ].join('\n'),
        style: TextStyle(fontSize: 11.5, color: p.muted),
      ),
    );
  }
}
