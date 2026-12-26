/// Direct project credentials, secrets, and .env file sheet opened from a project's menu icons so users can inspect, reveal, copy, or add secrets without navigating into Agent Hub first.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/formatters.dart';
import '../../core/ui_helpers.dart';
import 'agents_style.dart';
import 'chat_client.dart';
import 'hub_secrets.dart';

/// Opens the Project Secrets & Env sheet for [folderPath] on [hostId].
Future<void> showProjectSecretsSheet(
  BuildContext context, {
  required ChatClient client,
  required String? hostId,
  required String hostName,
  required String folderPath,
  VoidCallback? onChanged,
}) => showModalBottomSheet<void>(
  context: context,
  isScrollControlled: true,
  useSafeArea: true,
  builder: (_) => ProjectSecretsSheet(
    client: client,
    hostId: hostId,
    hostName: hostName,
    folderPath: folderPath,
    onChanged: onChanged,
  ),
);

class ProjectSecretsSheet extends StatefulWidget {
  const ProjectSecretsSheet({
    super.key,
    required this.client,
    required this.hostId,
    required this.hostName,
    required this.folderPath,
    this.onChanged,
  });

  final ChatClient client;
  final String? hostId;
  final String hostName;
  final String folderPath;
  final VoidCallback? onChanged;

  @override
  State<ProjectSecretsSheet> createState() => _ProjectSecretsSheetState();
}

class _ProjectSecretsSheetState extends State<ProjectSecretsSheet> {
  Map<String, dynamic>? _info;
  String? _error;
  bool _loading = true;
  bool _busy = false;
  String _filter = '';

  @override
  void initState() {
    super.initState();
    unawaited(_load());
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

  Map<String, dynamic> get _store => _info?['store_status'] is Map
      ? Map<String, dynamic>.from(_info!['store_status'] as Map)
      : const <String, dynamic>{};

  Map<String, dynamic>? _leaseFor(String name) {
    for (final l in _listMaps(_info?['secret_leases'])) {
      if ('${l['name'] ?? ''}' == name) return l;
    }
    return null;
  }

  String get _folderName {
    final name = '${_info?['name'] ?? ''}'.trim();
    if (name.isNotEmpty) return name;
    final parts = widget.folderPath.split('/').where((s) => s.isNotEmpty);
    return parts.isEmpty ? widget.folderPath : parts.last;
  }

  Future<void> _unlockStore() async {
    final ok = await unlockHubDevice(
      context,
      client: widget.client,
      host: widget.hostId,
      hostName: widget.hostName,
    );
    if (ok && mounted) {
      widget.onChanged?.call();
      await _load();
    }
  }

  Future<void> _lockStore() async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      await widget.client.hubLock(widget.hostId);
      widget.onChanged?.call();
      if (mounted) await _load();
    } catch (e) {
      if (mounted) setState(() => _error = hubErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _setupStore() async {
    final ok = await openHubSetup(
      context,
      client: widget.client,
      host: widget.hostId,
      hostName: widget.hostName,
    );
    if (ok && mounted) {
      widget.onChanged?.call();
      await _load();
    }
  }

  Future<void> _addSecret() async {
    final slug = _folderName.replaceAll(RegExp(r'[^A-Za-z0-9._@:+-]'), '-');
    final saved = await showCredentialEditor(
      context,
      client: widget.client,
      host: widget.hostId,
      initialName: slug.isEmpty ? '' : '$slug/',
      initialKind: 'token',
      initialTags: slug.isEmpty ? null : [slug],
    );
    if (saved && mounted) {
      widget.onChanged?.call();
      await _load();
    }
  }

  Future<void> _openCredential(Map<String, dynamic> entry) async {
    final name = '${entry['name'] ?? ''}';
    await showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(20, 4, 20, 28),
          child: StoreCredentialDetail(
            client: widget.client,
            host: widget.hostId,
            hostName: widget.hostName,
            entry: entry,
            lease: _leaseFor(name),
            onChanged: () {
              widget.onChanged?.call();
              unawaited(_load());
            },
          ),
        ),
      ),
    );
  }

  Future<void> _openEnvFile(Map<String, dynamic> ef) async {
    final rel = '${ef['relative'] ?? ''}';
    if (rel.isEmpty) return;
    await showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      builder: (_) => _ProjectEnvViewerSheet(
        client: widget.client,
        hostId: widget.hostId,
        folderPath: widget.folderPath,
        relative: rel,
        kind: '${ef['kind'] ?? ''}',
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final theme = Theme.of(context);
    final info = _info;
    final store = _store;
    final storeExists = store['exists'] == true;
    final needsRecovery = store['needs_recovery'] == true;
    final unlocked = store['unlocked'] == true;
    final isLocal = widget.hostId == null;

    final envFiles = _listMaps(info?['env_files']);
    final projectSecrets = _listMaps(info?['project_secrets']);
    final allSecrets = _listMaps(info?['all_secrets']);
    final projectNames = {
      for (final s in projectSecrets) '${s['name'] ?? ''}',
    };
    final q = _filter.trim().toLowerCase();
    final otherSecrets = [
      for (final s in allSecrets)
        if (!projectNames.contains('${s['name'] ?? ''}') &&
            (q.isEmpty ||
                '${s['name'] ?? ''}'.toLowerCase().contains(q) ||
                '${s['note'] ?? ''}'.toLowerCase().contains(q) ||
                '${s['kind'] ?? ''}'.toLowerCase().contains(q)))
          s,
    ];

    return SizedBox(
      height: MediaQuery.sizeOf(context).height * 0.86,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 12, 8, 8),
            child: Row(
              children: [
                Icon(Icons.key_outlined, size: 20, color: p.primary),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        '$_folderName · Secrets & env',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: theme.textTheme.titleMedium?.copyWith(
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                      Text(
                        [
                          widget.hostName,
                          if (storeExists && !needsRecovery)
                            unlocked ? 'Store open' : 'Store locked'
                          else if (needsRecovery)
                            'Needs recovery key'
                          else
                            'Store not set up',
                        ].join(' · '),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 12, color: p.muted),
                      ),
                    ],
                  ),
                ),
                if (storeExists && !needsRecovery)
                  IconButton(
                    key: const ValueKey('project-secrets-lock-toggle'),
                    tooltip: unlocked ? 'Lock store' : 'Unlock store',
                    onPressed: _busy
                        ? null
                        : () => unawaited(
                            unlocked ? _lockStore() : _unlockStore(),
                          ),
                    icon: Icon(
                      unlocked ? Icons.lock_open_outlined : Icons.lock_outlined,
                      size: 20,
                      color: unlocked ? p.success : p.muted,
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
          const Divider(height: 1),
          if (_busy) const LinearProgressIndicator(minHeight: 2),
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
                        ? const LateProgress()
                        : TextButton(
                            onPressed: _load,
                            child: const Text('Retry'),
                          ),
                  )
                : ListView(
                    padding: const EdgeInsets.fromLTRB(16, 14, 16, 28),
                    children: [
                      AgentsSectionHeader(
                        label: 'Env & config files (${envFiles.length})',
                      ),
                      const SizedBox(height: 6),
                      if (envFiles.isEmpty)
                        Text(
                          'No .env, signing, keystore, or SDK config files in this folder.',
                          style: TextStyle(color: p.muted, fontSize: 13),
                        )
                      else
                        for (final ef in envFiles)
                          Card(
                            margin: const EdgeInsets.only(bottom: 6),
                            child: ListTile(
                              key: ValueKey('project-env-${ef['relative']}'),
                              dense: true,
                              leading: Icon(
                                ef['kind'] == 'keystore' ||
                                        ef['kind'] == 'signing_config'
                                    ? Icons.vpn_key_outlined
                                    : ef['kind'] == 'sdk_config'
                                    ? Icons.build_outlined
                                    : Icons.tune_outlined,
                                size: 18,
                                color: (ef['warning'] ?? '').toString().isNotEmpty
                                    ? p.warning
                                    : p.primary,
                              ),
                              title: Text(
                                '${ef['relative']}',
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                              ),
                              subtitle: Text(
                                [
                                  '${ef['kind']} · ${formatBytesCompact((ef['size'] as num?) ?? 0)}',
                                  if ((ef['warning'] ?? '').toString().isNotEmpty)
                                    '${ef['warning']}',
                                ].join('\n'),
                                style: TextStyle(fontSize: 12, color: p.muted),
                              ),
                              trailing: const Icon(
                                Icons.visibility_outlined,
                                size: 18,
                              ),
                              onTap: () => unawaited(_openEnvFile(ef)),
                            ),
                          ),
                      const SizedBox(height: 16),
                      Row(
                        children: [
                          Expanded(
                            child: AgentsSectionHeader(
                              label:
                                  'Project credentials (${projectSecrets.length})',
                            ),
                          ),
                          if (isLocal && storeExists && !needsRecovery)
                            TextButton.icon(
                              key: const ValueKey('project-secrets-add'),
                              onPressed: _busy ? null : _addSecret,
                              icon: const Icon(Icons.add, size: 16),
                              label: const Text('Add'),
                            ),
                        ],
                      ),
                      const SizedBox(height: 6),
                      if (!storeExists)
                        Card(
                          child: ListTile(
                            leading: Icon(Icons.lock_outline, color: p.primary),
                            title: const Text('Encrypted store not set up'),
                            subtitle: Text(
                              isLocal
                                  ? 'Set a PIN once to keep project tokens, SSH logins and .env secrets encrypted.'
                                  : 'Set up the encrypted credential store on ${widget.hostName} first.',
                            ),
                            trailing: isLocal
                                ? FilledButton.tonal(
                                    onPressed: _setupStore,
                                    child: const Text('Set up'),
                                  )
                                : null,
                          ),
                        )
                      else if (needsRecovery)
                        Card(
                          child: ListTile(
                            leading: Icon(Icons.key_outlined, color: p.warning),
                            title: const Text('Unlock synced store once'),
                            subtitle: const Text(
                              'Enter your recovery key once to wrap these synced credentials for this device’s PIN.',
                            ),
                            trailing: isLocal
                                ? FilledButton.tonal(
                                    key: const ValueKey(
                                      'project-secrets-recover',
                                    ),
                                    onPressed: _unlockStore,
                                    child: const Text('Recover'),
                                  )
                                : null,
                          ),
                        )
                      else if (projectSecrets.isEmpty)
                        Text(
                          'No Agent Hub credentials matched "$_folderName" yet. Name one "$_folderName/…" or tag it "$_folderName" so it appears here.',
                          style: TextStyle(color: p.muted, fontSize: 13),
                        )
                      else
                        for (final entry in projectSecrets)
                          _credentialCard(entry, p),
                      if (storeExists &&
                          !needsRecovery &&
                          allSecrets.length > projectSecrets.length) ...[
                        const SizedBox(height: 12),
                        ExpansionTile(
                          key: const ValueKey('project-other-secrets'),
                          tilePadding: EdgeInsets.zero,
                          title: Text(
                            'Other Agent Hub credentials (${allSecrets.length - projectSecrets.length})',
                            style: const TextStyle(
                              fontSize: 13.5,
                              fontWeight: FontWeight.w600,
                            ),
                          ),
                          children: [
                            if (allSecrets.length - projectSecrets.length > 5)
                              Padding(
                                padding: const EdgeInsets.only(bottom: 8),
                                child: TextField(
                                  decoration: const InputDecoration(
                                    hintText: 'Filter credentials',
                                    prefixIcon: Icon(Icons.search, size: 18),
                                    isDense: true,
                                    border: OutlineInputBorder(),
                                  ),
                                  onChanged: (v) =>
                                      setState(() => _filter = v),
                                ),
                              ),
                            for (final entry in otherSecrets)
                              _credentialCard(entry, p),
                          ],
                        ),
                      ],
                    ],
                  ),
          ),
        ],
      ),
    );
  }

  Widget _credentialCard(Map<String, dynamic> entry, AgentsPalette p) {
    final name = '${entry['name'] ?? ''}';
    final kind = '${entry['kind'] ?? 'token'}';
    final note = '${entry['note'] ?? ''}'.trim();
    final size = (entry['size'] as num?)?.toInt() ?? 0;
    return Card(
      margin: const EdgeInsets.only(bottom: 6),
      child: ListTile(
        key: ValueKey('project-secret-$name'),
        dense: true,
        leading: Icon(
          kind == 'ssh'
              ? Icons.terminal
              : kind == 'env'
              ? Icons.tune_outlined
              : kind == 'keystore' || kind == 'file'
              ? Icons.description_outlined
              : Icons.key_outlined,
          size: 18,
          color: p.primary,
        ),
        title: Text(name, maxLines: 1, overflow: TextOverflow.ellipsis),
        subtitle: Text(
          [
            hubKinds[kind] ?? kind,
            if (size > 0) formatBytesCompact(size),
            if (note.isNotEmpty) note,
          ].join(' · '),
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
        trailing: const Icon(Icons.chevron_right, size: 18),
        onTap: () => unawaited(_openCredential(entry)),
      ),
    );
  }
}

class _ProjectEnvViewerSheet extends StatefulWidget {
  const _ProjectEnvViewerSheet({
    required this.client,
    required this.hostId,
    required this.folderPath,
    required this.relative,
    required this.kind,
  });

  final ChatClient client;
  final String? hostId;
  final String folderPath;
  final String relative;
  final String kind;

  @override
  State<_ProjectEnvViewerSheet> createState() => _ProjectEnvViewerSheetState();
}

class _ProjectEnvViewerSheetState extends State<_ProjectEnvViewerSheet> {
  String? _content;
  bool _redacted = true;
  bool _truncated = false;
  bool _loading = true;
  bool _revealed = false;
  String? _error;

  bool get _isKeystore => widget.kind == 'keystore';

  @override
  void initState() {
    super.initState();
    unawaited(_load(reveal: false));
  }

  Future<void> _load({required bool reveal}) async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final res = await widget.client.readProjectFile(
        widget.hostId,
        widget.folderPath,
        widget.relative,
        reveal: reveal,
      );
      if (!mounted) return;
      setState(() {
        _content = '${res['content'] ?? ''}';
        _redacted = res['redacted'] == true;
        _truncated = res['truncated'] == true;
        _revealed = reveal && !_redacted;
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

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return SizedBox(
      height: MediaQuery.sizeOf(context).height * 0.82,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 12, 8, 8),
            child: Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        widget.relative,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: Theme.of(context).textTheme.titleMedium
                            ?.copyWith(fontWeight: FontWeight.w600),
                      ),
                      Text(
                        _redacted
                            ? 'Values hidden (keys only)'
                            : _truncated
                            ? 'Showing first 256 KiB'
                            : 'Values revealed',
                        style: TextStyle(fontSize: 12, color: p.muted),
                      ),
                    ],
                  ),
                ),
                if (!_isKeystore && _content != null)
                  IconButton(
                    key: const ValueKey('project-env-reveal'),
                    tooltip: _revealed ? 'Hide values' : 'Reveal values',
                    onPressed: _loading
                        ? null
                        : () => unawaited(_load(reveal: !_revealed)),
                    icon: Icon(
                      _revealed
                          ? Icons.visibility_off_outlined
                          : Icons.visibility_outlined,
                      size: 20,
                    ),
                  ),
                if (_content != null && _content!.isNotEmpty)
                  IconButton(
                    key: const ValueKey('project-env-copy'),
                    tooltip: 'Copy',
                    onPressed: () => unawaited(
                      copySecret(context, _content!, widget.relative),
                    ),
                    icon: const Icon(Icons.copy, size: 20),
                  ),
                IconButton(
                  tooltip: 'Close',
                  onPressed: () => Navigator.pop(context),
                  icon: const Icon(Icons.close, size: 20),
                ),
              ],
            ),
          ),
          const Divider(height: 1),
          if (_loading && _content != null)
            const LinearProgressIndicator(minHeight: 2),
          Expanded(
            child: _error != null
                ? Center(
                    child: Padding(
                      padding: const EdgeInsets.all(20),
                      child: Text(_error!, style: TextStyle(color: p.danger)),
                    ),
                  )
                : _content == null
                ? const Center(child: LateProgress())
                : SingleChildScrollView(
                    padding: const EdgeInsets.all(16),
                    child: SelectableText(
                      _content!,
                      key: const ValueKey('project-env-content'),
                      style: TextStyle(
                        fontFamily: kAgentsMono,
                        fontSize: 12.5,
                        height: 1.45,
                        color: p.foreground,
                      ),
                    ),
                  ),
          ),
        ],
      ),
    );
  }
}
