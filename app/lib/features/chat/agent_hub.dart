// The Agent Hub (Agents tab): one device's shared agent rules, memories, guides, MCP servers, credential names and temporary sessions, as a section list on phones and rail, list and detail panes on wide screens; Markdown opens in the shared viewer.
import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../markdown_viewer.dart';
import 'hub_mcp.dart';
import 'hub_migrate.dart';
import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_limits_panel.dart' show HostChipStrip;
import 'hub_secrets.dart';
import '../../core/ui_helpers.dart';

enum HubSection { rules, memories, guides, mcp, credentials, sessions }

extension on HubSection {
  String get title => switch (this) {
    HubSection.rules => 'Rules',
    HubSection.memories => 'Memories',
    HubSection.guides => 'Guides',
    HubSection.mcp => 'MCP servers',
    HubSection.credentials => 'Credentials',
    HubSection.sessions => 'Sessions',
  };

  IconData get icon => switch (this) {
    HubSection.rules => Icons.rule_folder_outlined,
    HubSection.memories => Icons.psychology_outlined,
    HubSection.guides => Icons.menu_book_outlined,
    HubSection.mcp => Icons.extension_outlined,
    HubSection.credentials => Icons.key_outlined,
    HubSection.sessions => Icons.history_edu_outlined,
  };
}

/// Opens [host]'s hub (any of [hosts] can be picked inside).
Future<void> openAgentHub(
  BuildContext context, {
  required ChatClient client,
  required List<ChatHost> hosts,
  String? host,
  HubSection initialSection = HubSection.rules,
  String? initialCredential,
  bool promptUnlock = false,
}) => Navigator.of(context).push(
  MaterialPageRoute<void>(
    builder: (_) => AgentHubScreen(
      client: client,
      hosts: hosts,
      host: host,
      initialSection: initialSection,
      initialCredential: initialCredential,
      promptUnlock: promptUnlock,
    ),
  ),
);

class AgentHubScreen extends StatefulWidget {
  const AgentHubScreen({
    super.key,
    required this.client,
    required this.hosts,
    this.host,
    this.initialSection = HubSection.rules,
    this.initialCredential,
    this.promptUnlock = false,
  });

  final ChatClient client;
  final List<ChatHost> hosts;
  final String? host;
  final HubSection initialSection;
  final String? initialCredential;
  final bool promptUnlock;

  @override
  State<AgentHubScreen> createState() => _AgentHubScreenState();
}

class _AgentHubScreenState extends State<AgentHubScreen> {
  late String? _host = widget.host;
  Map<String, dynamic>? _hub;
  Map<String, dynamic>? _secrets; // the encrypted store's entries and leases
  McpState? _mcp; // the MCP registry (null: a device without one)
  final _rev = ValueNotifier<int>(
    0,
  ); // bumps at each load, so open pages refresh
  Object? _error;
  bool _loading = false;
  late HubSection _section = widget.initialSection;
  Object?
  _selected; // the wide layout's detail: a file, session, server or credential
  bool _initialApplied = false;
  String? _autoRevealCredential;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  @override
  void dispose() {
    _rev.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    final host = _host;
    setState(() => _loading = true);
    try {
      final hub = await widget.client.hub(host);
      final st = hub['store'] is Map ? hub['store'] as Map : const {};
      Map<String, dynamic>? secrets;
      if (st['exists'] == true && st['needs_recovery'] != true) {
        secrets = await widget.client.hubSecrets(host);
      }
      Map<String, dynamic>? mcp;
      try {
        mcp = await widget.client.hubMcp(host);
      } catch (_) {
        mcp = null; // an older device, or no grant: the plain list stays
      }
      if (!mounted || host != _host) return;
      setState(() {
        _hub = hub;
        _secrets = secrets;
        _mcp = mcp == null ? null : McpState(mcp);
        _error = null;
        _loading = false;
        _selected = _reselect(_selected);
      });
      _rev.value++;
      _applyInitialTarget();
    } catch (e) {
      if (mounted && host == _host) {
        setState(() {
          _error = e;
          _loading = false;
        });
      }
    }
  }

  /// The same item after a reload (by name), so the wide detail stays on it.
  Object? _reselect(Object? old) {
    if (old is! Map) return old;
    for (final it in _items(_section)) {
      if (it['name'] != null && it['name'] == old['name'] ||
          it['slug'] != null && it['slug'] == old['slug']) {
        return it;
      }
    }
    return null;
  }

  Map get _store => _hub?['store'] is Map ? _hub!['store'] as Map : const {};
  bool get _encrypted =>
      _store['exists'] == true && _store['needs_recovery'] != true;

  List<Map> get _storeEntries => [
    for (final e in (_secrets?['entries'] as List?) ?? const [])
      if (e is Map) {...e, 'store': true},
  ];

  Map? _leaseOf(String name) {
    for (final l in (_secrets?['leases'] as List?) ?? const []) {
      if (l is Map && l['name'] == name) return l;
    }
    return null;
  }

  String get _hostName {
    for (final h in widget.hosts) {
      if (h.id == _host) return h.name;
    }
    return _host ?? 'This device';
  }

  List<Map> _list(String key) => [
    for (final e in (_hub?[key] as List?) ?? const [])
      if (e is Map) e,
  ];

  List<Map> _items(HubSection s) => switch (s) {
    HubSection.rules => _list('rules'),
    HubSection.memories => _list('memories'),
    HubSection.guides => _list('guides'),
    HubSection.mcp => _mcpServers(),
    HubSection.credentials =>
      (_encrypted ? _storeEntries : _list('credentials'))..sort((a, b) {
        final k = _kindRank(a).compareTo(_kindRank(b));
        return k != 0 ? k : '${a['name']}'.compareTo('${b['name']}');
      }),
    HubSection.sessions => _list('sessions'),
  };

  /// MCP servers by name, each with the agents that register it.
  List<Map> _mcpServers() {
    if (_mcp != null) return _mcp!.rows();
    final byName = <String, Map<String, dynamic>>{};
    for (final e in _list('mcp')) {
      final s = byName.putIfAbsent(
        '${e['name']}',
        () => {
          'name': '${e['name']}',
          'kind': e['kind'],
          'target': e['target'],
          'agents': <String>[],
        },
      );
      (s['agents'] as List<String>).add('${e['agent']}');
    }
    return byName.values.toList();
  }

  String _summary(HubSection s) {
    final items = _items(s);
    switch (s) {
      case HubSection.rules:
        return items.isEmpty ? 'No AGENTS.md' : '${items.first['name']}';
      case HubSection.memories:
        return items.isEmpty ? 'None' : 'Updated ${_ago(items.first)}';
      case HubSection.guides:
        return items.isEmpty
            ? 'None'
            : items.map((f) => _stem('${f['name']}')).take(4).join(', ');
      case HubSection.mcp:
        return items.isEmpty
            ? 'None registered'
            : items.map((m) => '${m['name']}').take(4).join(', ');
      case HubSection.credentials:
        final lock = !_encrypted
            ? 'not encrypted'
            : _store['unlocked'] == true
            ? 'open'
            : 'locked';
        if (items.isEmpty) return 'None · $lock';
        final ssh = items.where((c) => c['kind'] == 'ssh').length;
        return '$ssh SSH · ${items.length - ssh} other · $lock';
      case HubSection.sessions:
        if (items.isEmpty) return 'None';
        final next = '${items.first['next'] ?? ''}';
        return next.isEmpty
            ? '${items.first['slug']}'
            : '${items.first['slug']} · next: $next';
    }
  }

  // --- actions ---

  Future<MarkdownText> _readFile(String path) async {
    final f = await widget.client.hubFile(_host, path);
    return (text: '${f['text'] ?? ''}', truncated: f['truncated'] == true);
  }

  void _openFile(Map f) => unawaited(
    openMarkdownViewer(
      context,
      title: '${f['name']}',
      subtitle: '${markdownFolderLabel(_folder('${f['path']}'))} · $_hostName',
      load: () => _readFile('${f['path']}'),
      onOpenPath: (path) => _openPath(path, _folder('${f['path']}')),
      onSave: (text) async {
        await widget.client.hubWrite(_host, '${f['path']}', text);
        unawaited(_load());
      },
    ),
  );

  /// Opens a Markdown path a hub file names: `~/…` from home, others from that file's folder.
  void _openPath(String path, String folder) {
    final home = '${_hub?['home'] ?? ''}';
    final full = path.startsWith('/')
        ? path
        : path.startsWith('~/')
        ? '$home/${path.substring(2)}'
        : '$folder/$path';
    final cut = full.lastIndexOf('/');
    _openFile({'name': full.substring(cut + 1), 'path': full});
  }

  void _openSection(HubSection s) {
    final items = _items(s);
    // One file needs no list: open it.
    if ((s == HubSection.rules || s == HubSection.memories) &&
        items.length == 1) {
      _openFile(items.first);
      return;
    }
    unawaited(
      Navigator.of(context).push(
        MaterialPageRoute<void>(
          builder: (_) => _HubListPage(
            title: s.title,
            subtitle: _hostName,
            section: s,
            items: () => _items(s),
            rev: _rev,
            header: s == HubSection.credentials
                ? _storeStrip
                : s == HubSection.mcp && _mcp != null
                ? (_) => _mcpStrip()
                : null,
            onOpen: (item) => _openItem(s, item),
          ),
        ),
      ),
    );
  }

  /// Selects or opens the credential requested by a chat link, prompting for the PIN when locked.
  void _applyInitialTarget() {
    if (_initialApplied) return;
    _initialApplied = true;
    if (widget.initialSection != HubSection.credentials) return;
    final items = _items(HubSection.credentials);
    final want = widget.initialCredential?.trim();
    Map? matched;
    if (want != null && want.isNotEmpty) {
      for (final item in items) {
        if ('${item['name']}' == want) {
          matched = item;
          break;
        }
      }
      if (matched == null) {
        final lower = want.toLowerCase();
        for (final item in items) {
          if ('${item['name']}'.toLowerCase() == lower) {
            matched = item;
            break;
          }
        }
      }
    }
    final canUnlock = _host == null || _hub?['can_unlock_store'] == true;
    final needsPin =
        widget.promptUnlock &&
        _encrypted &&
        _store['unlocked'] != true &&
        canUnlock;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      final wide = MediaQuery.sizeOf(context).width >= 900;
      if (wide) {
        if (matched != null) {
          setState(() {
            _selected = matched;
            if (needsPin && matched!['store'] == true) {
              _autoRevealCredential = '${matched['name']}';
            }
          });
          return;
        }
        if (needsPin) {
          unawaited(_promptUnlockStore());
        }
        return;
      }
      if (matched != null) {
        _openItem(
          HubSection.credentials,
          matched,
          autoReveal: needsPin && matched['store'] == true,
        );
        return;
      }
      _openSection(HubSection.credentials);
      if (needsPin) {
        WidgetsBinding.instance.addPostFrameCallback((_) {
          if (mounted) unawaited(_promptUnlockStore());
        });
      }
    });
  }

  Future<void> _promptUnlockStore() async {
    final ok = await unlockHubDevice(
      context,
      client: widget.client,
      host: _host,
      hostName: _hostName,
    );
    if (ok && mounted) await _load();
  }

  void _openItem(HubSection s, Map item, {bool autoReveal = false}) {
    switch (s) {
      case HubSection.rules || HubSection.memories || HubSection.guides:
        _openFile(item);
      case HubSection.sessions:
        unawaited(
          Navigator.of(context).push(
            MaterialPageRoute<void>(
              builder: (_) => _HubListPage(
                title: '${item['slug']}',
                subtitle: 'Session · $_hostName',
                section: HubSection.guides,
                items: () => [
                  for (final f in (item['files'] as List?) ?? const [])
                    if (f is Map) f,
                ],
                onOpen: _openFile,
              ),
            ),
          ),
        );
      case HubSection.credentials when item['store'] == true:
        final name = '${item['name']}';
        unawaited(
          Navigator.of(context).push(
            MaterialPageRoute<void>(
              builder: (_) => ValueListenableBuilder<int>(
                valueListenable: _rev,
                builder: (context, _, _) {
                  final now = _storeEntries
                      .where((e) => e['name'] == name)
                      .firstOrNull;
                  return Scaffold(
                    appBar: AppBar(title: const Text('Credential')),
                    body: now == null
                        ? const SizedBox.shrink()
                        : SingleChildScrollView(
                            padding: const EdgeInsets.fromLTRB(20, 8, 20, 24),
                            child: _storeDetail(now, autoReveal: autoReveal),
                          ),
                  );
                },
              ),
            ),
          ),
        );
      case HubSection.mcp || HubSection.credentials:
        unawaited(
          showModalBottomSheet<void>(
            context: context,
            showDragHandle: true,
            isScrollControlled: true,
            builder: (sheet) => SafeArea(
              child: SingleChildScrollView(
                padding: const EdgeInsets.fromLTRB(20, 0, 20, 16),
                child: s == HubSection.mcp
                    ? _mcpDetail(item)
                    : _CredentialDetail(credential: item, host: _hostName),
              ),
            ),
          ),
        );
    }
  }

  // --- layout ---

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final wide = MediaQuery.sizeOf(context).width >= 900;
    return Scaffold(
      appBar: AppBar(
        titleSpacing: 0,
        title: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const Text('Agent Hub', style: TextStyle(fontSize: 17)),
            Text(
              _hostName,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 12, color: p.muted),
            ),
          ],
        ),
        actions: [
          IconButton(
            key: const ValueKey('hub-refresh'),
            tooltip: 'Reload',
            icon: const Icon(Icons.refresh),
            onPressed: _loading ? null : () => unawaited(_load()),
          ),
        ],
      ),
      body: Column(
        children: [
          HostChipStrip(
            hosts: widget.hosts,
            selectedHostId: _host,
            keyPrefix: 'hub-host',
            horizontalPadding: 12,
            height: 46,
            onSelect: (h) {
              setState(() {
                _host = h.id;
                _hub = null;
                _selected = null;
              });
              unawaited(_load());
            },
          ),
          Expanded(child: _body(p, wide)),
        ],
      ),
    );
  }

  Widget _body(AgentsPalette p, bool wide) {
    if (_hub == null) {
      if (_error != null) {
        return Center(
          child: Padding(
            padding: const EdgeInsets.all(24),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(
                  agentsErrorText(_error!).contains('404')
                      ? '$_hostName runs an older Covey without the Agent Hub. Update it first.'
                      : _error is ChatError &&
                            (_error as ChatError).code == 'hub_access_required'
                      ? 'On $_hostName, open Devices, select this device, '
                            'then set Access → Agent Hub to Read. '
                            'Names only lets you see what’s available.'
                      : agentsErrorText(_error!),
                  textAlign: TextAlign.center,
                  style: TextStyle(color: p.muted),
                ),
                const SizedBox(height: 12),
                FilledButton.tonal(
                  onPressed: () => unawaited(_load()),
                  child: const Text('Try again'),
                ),
              ],
            ),
          ),
        );
      }
      return const Center(child: LateProgress());
    }
    return wide ? _wide(p) : _phone(p);
  }

  Map? get _migration =>
      _hub?['migration'] is Map ? _hub!['migration'] as Map : null;

  /// Moving into one folder is this device's own business, so a paired device's hub
  /// shows no card.
  bool get _migrationShows =>
      _host == null && HubMigrationCard.shows(_migration);

  Widget _migrationCard() => HubMigrationCard(
    migration: _migration!,
    client: widget.client,
    host: _host,
    onChanged: () => unawaited(_load()),
  );

  List<String> get _warnings => [
    for (final w in (_hub?['warnings'] as List?) ?? const []) '$w',
  ];

  Widget _warningCard(AgentsPalette p) {
    final warnings = _warnings;
    return AgentsCard(
      key: const ValueKey('hub-warnings'),
      color: p.warningBg,
      padding: const EdgeInsets.fromLTRB(12, 10, 12, 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(Icons.warning_amber_rounded, size: 18, color: p.warning),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  warnings.length == 1
                      ? '1 credential at risk'
                      : '${warnings.length} credentials at risk',
                  style: TextStyle(
                    fontWeight: FontWeight.w600,
                    color: p.warning,
                  ),
                ),
              ),
            ],
          ),
          const SizedBox(height: 4),
          for (final w in warnings.take(4))
            Text(
              w,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 12, color: p.foreground),
            ),
          if (warnings.length > 4)
            Text(
              '+${warnings.length - 4} more',
              style: TextStyle(fontSize: 12, color: p.muted),
            ),
        ],
      ),
    );
  }

  Widget _phone(AgentsPalette p) => RefreshIndicator(
    onRefresh: _load,
    child: ListView(
      key: const ValueKey('hub-sections'),
      padding: const EdgeInsets.fromLTRB(12, 4, 12, 24),
      children: [
        if (_migrationShows) ...[_migrationCard(), const SizedBox(height: 10)],
        if (_warnings.isNotEmpty) ...[
          _warningCard(p),
          const SizedBox(height: 10),
        ],
        AgentsCard(
          padding: EdgeInsets.zero,
          child: Column(
            children: [
              for (final (i, s) in HubSection.values.indexed) ...[
                if (i > 0) Divider(height: 1, color: p.border),
                _sectionRow(p, s, () => _openSection(s)),
              ],
            ],
          ),
        ),
      ],
    ),
  );

  Widget _sectionRow(
    AgentsPalette p,
    HubSection s,
    VoidCallback onTap, {
    bool selected = false,
    bool compact = false,
  }) {
    final count = _items(s).length;
    return InkWell(
      key: ValueKey('hub-section-${s.name}'),
      onTap: onTap,
      child: Container(
        color: selected ? p.primary.withValues(alpha: 0.10) : null,
        padding: EdgeInsets.symmetric(
          horizontal: 14,
          vertical: compact ? 9 : 12,
        ),
        child: Row(
          children: [
            Icon(s.icon, size: 20, color: selected ? p.primary : p.muted),
            const SizedBox(width: 12),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    s.title,
                    style: TextStyle(
                      fontWeight: FontWeight.w600,
                      color: selected ? p.primary : p.foreground,
                    ),
                  ),
                  if (!compact)
                    Text(
                      _summary(s),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12, color: p.muted),
                    ),
                ],
              ),
            ),
            Text(
              '$count',
              style: TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w600,
                color: p.muted,
                fontFeatures: const [FontFeature.tabularFigures()],
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _wide(AgentsPalette p) {
    final items = _items(_section);
    return Row(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        SizedBox(
          width: 220,
          child: ListView(
            padding: const EdgeInsets.symmetric(vertical: 8),
            children: [
              for (final s in HubSection.values)
                _sectionRow(
                  p,
                  s,
                  () => setState(() {
                    _section = s;
                    final list = _items(s);
                    _selected = list.isEmpty ? null : list.first;
                  }),
                  selected: s == _section,
                  compact: true,
                ),
              if (_migrationShows)
                Padding(
                  padding: const EdgeInsets.all(10),
                  child: _migrationCard(),
                ),
              if (_warnings.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.all(10),
                  child: _warningCard(p),
                ),
            ],
          ),
        ),
        VerticalDivider(width: 1, color: p.border),
        SizedBox(
          width: 340,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (_section == HubSection.credentials) _storeStrip(context),
              if (_section == HubSection.mcp && _mcp != null) _mcpStrip(),
              Expanded(
                child: _HubList(
                  section: _section,
                  items: items,
                  selected: _selected,
                  onOpen: (item) => setState(() => _selected = item),
                ),
              ),
            ],
          ),
        ),
        VerticalDivider(width: 1, color: p.border),
        Expanded(
          child: _detail(p, _selected ?? (items.isEmpty ? null : items.first)),
        ),
      ],
    );
  }

  Widget _detail(AgentsPalette p, Object? item) {
    if (item is! Map) {
      return Center(
        child: Text('Nothing here yet', style: TextStyle(color: p.muted)),
      );
    }
    switch (_section) {
      case HubSection.rules || HubSection.memories || HubSection.guides:
        return MarkdownViewerScreen(
          key: ValueKey('hub-md-${item['path']}'),
          embedded: true,
          title: '${item['name']}',
          subtitle: markdownFolderLabel(_folder('${item['path']}')),
          load: () => _readFile('${item['path']}'),
          onOpenPath: (path) => _openPath(path, _folder('${item['path']}')),
        );
      case HubSection.sessions:
        final files = [
          for (final f in (item['files'] as List?) ?? const [])
            if (f is Map) f,
        ];
        final progress = files.where(
          (f) => '${f['name']}'.toLowerCase() == 'progress.md',
        );
        final shown = progress.isNotEmpty
            ? progress.first
            : (files.isEmpty ? null : files.first);
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 10, 16, 6),
              child: Wrap(
                spacing: 6,
                runSpacing: 6,
                children: [
                  for (final f in files)
                    ActionChip(
                      label: Text('${f['name']}'),
                      onPressed: () => _openFile(f),
                    ),
                ],
              ),
            ),
            if (shown != null)
              Expanded(
                child: MarkdownViewerScreen(
                  key: ValueKey('hub-md-${shown['path']}'),
                  embedded: true,
                  title: '${shown['name']}',
                  subtitle: '${item['slug']}',
                  load: () => _readFile('${shown['path']}'),
                ),
              ),
          ],
        );
      case HubSection.mcp:
        return SingleChildScrollView(
          padding: const EdgeInsets.all(20),
          child: _mcpDetail(item),
        );
      case HubSection.credentials:
        return SingleChildScrollView(
          padding: const EdgeInsets.all(20),
          child: item['store'] == true
              ? _storeDetail(item)
              : _CredentialDetail(credential: item, host: _hostName),
        );
    }
  }
}

extension on _AgentHubScreenState {
  void _setMcp(Map state) {
    if (!mounted) return;
    // ignore: invalid_use_of_protected_member
    setState(() {
      _mcp = McpState(state);
      _selected = _reselect(_selected);
    });
    _rev.value++;
  }

  Widget _mcpStrip() => HubMcpStrip(
    state: _mcp!,
    client: widget.client,
    host: _host,
    onState: _setMcp,
  );

  /// A registry server's detail; it follows reloads while its sheet is open.
  Widget _mcpDetail(Map item) {
    if (item['registry'] != true || _mcp == null) {
      return _McpDetail(server: item);
    }
    return ValueListenableBuilder<int>(
      valueListenable: _rev,
      builder: (context, _, _) => HubMcpDetail(
        key: ValueKey('hub-mcp-${item['name']}'),
        name: '${item['name']}',
        state: _mcp!,
        client: widget.client,
        host: _host,
        onState: _setMcp,
      ),
    );
  }

  Widget _storeDetail(Map item, {bool autoReveal = false}) {
    final name = '${item['name']}';
    final shouldReveal = autoReveal || _autoRevealCredential == name;
    return StoreCredentialDetail(
      key: ValueKey('hub-store-$name'),
      client: widget.client,
      host: _host,
      hostName: _hostName,
      entry: item,
      lease: _leaseOf(name),
      autoReveal: shouldReveal,
      onChanged: () {
        if (_autoRevealCredential == name) _autoRevealCredential = null;
        unawaited(_load());
      },
    );
  }

  int get _plainCount => _list('credentials').length;

  Future<void> _setUp() async {
    final ok = await openHubSetup(
      context,
      client: widget.client,
      host: _host,
      hostName: _hostName,
      importFrom: '${_hub?['secrets_dir'] ?? ''}'.isEmpty
          ? null
          : '${_hub?['secrets_dir']}',
      importCount: _plainCount,
    );
    if (ok || mounted) await _load();
  }

  Future<void> _storeMenu(String v) async {
    switch (v) {
      case 'import':
        try {
          final r = await widget.client.hubImport(_host);
          final added = (r['added'] as List?)?.length ?? 0;
          if (mounted) {
            ScaffoldMessenger.maybeOf(context)?.showSnackBar(
              SnackBar(
                content: Text(
                  added == 0
                      ? 'Nothing new to import'
                      : '$added imported and encrypted; the originals are unchanged',
                ),
              ),
            );
          }
        } catch (e) {
          _snack(hubErrorText(e));
        }
        await _load();
      case 'pin':
        String? old;
        final gotOld = await showHubPinSheet(
          context,
          title: 'Current PIN',
          action: 'Next',
          submit: (pin, _) async => old = pin,
        );
        if (!gotOld || !mounted) return;
        final changed = await showHubPinSheet(
          context,
          title: 'New PIN',
          subtitle: 'At least 4 digits.',
          action: 'Change PIN',
          submit: (pin, _) async {
            await widget.client.hubChangePin(_host, old!, pin);
            if (_host == null) await hubForgetFingerprint();
          },
        );
        if (changed) _snack('PIN changed');
      case 'remove':
        final ok = await showDialog<bool>(
          context: context,
          builder: (c) => AlertDialog(
            title: const Text('Delete the plain copies?'),
            content: const Text(
              'Each plain file is imported first, then deleted only when the store holds the '
              'same bytes. Files in symlinked project folders, changed files and backups stay; '
              'tools that read a deleted path should use covey secret instead.',
            ),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(c, false),
                child: const Text('Cancel'),
              ),
              FilledButton(
                key: const ValueKey('hub-store-remove-plain-confirm'),
                onPressed: () => Navigator.pop(c, true),
                child: const Text('Delete'),
              ),
            ],
          ),
        );
        if (ok != true || !mounted) return;
        try {
          final r = await widget.client.hubImport(_host, remove: true);
          final removed = (r['removed'] as List?)?.length ?? 0;
          final kept = (r['kept'] as List?)?.length ?? 0;
          final files = removed == 1 ? 'file' : 'files';
          _snack(
            kept == 0
                ? '$removed plain $files deleted; the store holds them'
                : '$removed plain $files deleted; $kept kept (other tools read them or they differ)',
          );
        } catch (e) {
          _snack(hubErrorText(e));
        }
        await _load();
      case 'activity':
        await Navigator.of(context).push(
          MaterialPageRoute<void>(
            builder: (_) => HubActivityPage(
              client: widget.client,
              host: _host,
              hostName: _hostName,
            ),
          ),
        );
    }
  }

  void _snack(String text) =>
      ScaffoldMessenger.maybeOf(context)
          ?.showSnackBar(SnackBar(content: Text(text)));

  /// The store's state and actions above the credential list.
  Widget _storeStrip(BuildContext context) {
    final p = AgentsPalette.of(context);
    final local = _host == null;
    final st = _store;
    Widget strip({
      required IconData icon,
      required Color color,
      required String title,
      String? line,
      List<Widget> actions = const [],
    }) => Container(
      key: const ValueKey('hub-store-strip'),
      margin: const EdgeInsets.fromLTRB(12, 10, 12, 2),
      padding: const EdgeInsets.fromLTRB(12, 8, 4, 8),
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.08),
        borderRadius: BorderRadius.circular(12),
        border: Border.all(color: color.withValues(alpha: 0.25)),
      ),
      child: Row(
        children: [
          Icon(icon, size: 20, color: color),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  title,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontWeight: FontWeight.w600,
                    color: p.foreground,
                  ),
                ),
                if (line != null)
                  Text(
                    line,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: p.muted),
                  ),
              ],
            ),
          ),
          ...actions,
        ],
      ),
    );
    if (st['exists'] != true) {
      return strip(
        icon: Icons.lock_open,
        color: p.warning,
        title: _plainCount > 0
            ? 'Stored as plain files'
            : 'Keep credentials encrypted',
        line: local
            ? _plainCount > 0
                  ? 'Encrypt them with a PIN; agents ask for it in their chat.'
                  : 'Set a PIN; agents ask for it in their chat.'
            : 'Set up encryption in Covey on $_hostName.',
        actions: [
          if (local)
            TextButton(
              key: const ValueKey('hub-setup'),
              onPressed: () => unawaited(_setUp()),
              child: Text(_plainCount > 0 ? 'Encrypt' : 'Set up'),
            ),
        ],
      );
    }
    if (st['needs_recovery'] == true) {
      return strip(
        icon: Icons.key_off_outlined,
        color: p.danger,
        title: 'This device cannot open the store',
        line: 'Its device key is missing. Use the recovery key.',
        actions: [
          if (local)
            TextButton(
              key: const ValueKey('hub-recover'),
              onPressed: () async {
                await showHubPinSheet(
                  context,
                  title: 'Recover the store',
                  subtitle:
                      'Enter the recovery key and a new PIN for this device.',
                  submit: (_, _) async =>
                      throw ChatError('', 'Use the recovery key below'),
                  recover: (rec, pin, m) => widget.client.hubUnlock(
                    _host,
                    recovery: rec,
                    newPin: pin,
                    minutes: 5,
                  ),
                );
                await _load();
              },
              child: const Text('Recover'),
            ),
        ],
      );
    }
    final open = st['unlocked'] == true;
    final until = (st['until'] as num?)?.toInt() ?? 0;
    final chatCount = (st['chats'] as num?)?.toInt() ?? 0;
    final terms = (st['terminals'] as num?)?.toInt() ?? 0;
    // Chats and terminals (covey secret shell) unlocked one by one; Lock now ends them too.
    final chats = chatCount + terms;
    final plainLeft = _plainCount > 0;
    return strip(
      icon: open ? Icons.lock_open : Icons.lock_outline,
      color: open ? p.warning : p.success,
      title: open
          ? until > 0
                ? 'Open until ${_hhmm(until)}'
                : 'Open until you lock'
          : 'Encrypted · locked',
      line: [
        if (open) 'Agents read without asking',
        if (!open && chatCount > 0)
          '$chatCount ${chatCount == 1 ? 'chat' : 'chats'} unlocked',
        if (!open && terms > 0)
          '$terms ${terms == 1 ? 'terminal' : 'terminals'} unlocked',
        if (!open && chats == 0) 'Agents ask for your PIN',
        if (plainLeft && local)
          '$_plainCount plain ${_plainCount == 1 ? 'file' : 'files'} still in ${markdownFolderLabel('${_hub?['secrets_dir'] ?? ''}')}',
      ].join(' · '),
      actions: [
        if (local || _hub?['can_unlock_store'] == true)
          IconButton(
            key: const ValueKey('hub-lock-toggle'),
            tooltip: open || chats > 0 ? 'Lock now' : 'Unlock',
            icon: Icon(
              open || chats > 0 ? Icons.lock_outline : Icons.lock_open,
            ),
            onPressed: () async {
              try {
                if (open || chats > 0) {
                  await widget.client.hubLock(_host);
                } else {
                  await unlockHubDevice(
                    context,
                    client: widget.client,
                    host: _host,
                    hostName: _hostName,
                    initialMinutes: 60,
                  );
                }
                if (mounted) await _load();
              } catch (e) {
                if (mounted) _snack(hubErrorText(e));
              }
            },
          ),
        if (local)
          IconButton(
            key: const ValueKey('hub-add'),
            tooltip: 'Add a credential',
            icon: const Icon(Icons.add),
            onPressed: () async {
              if (await showCredentialEditor(
                context,
                client: widget.client,
                host: _host,
              )) {
                await _load();
              }
            },
          ),
        PopupMenuButton<String>(
          key: const ValueKey('hub-store-menu'),
          tooltip: 'More',
          onSelected: (v) => unawaited(_storeMenu(v)),
          itemBuilder: (_) => [
            // Delete plain copies imports first, so Import is offered only while locked.
            if (local && plainLeft && !open)
              PopupMenuItem(
                value: 'import',
                child: Text(
                  'Import $_plainCount plain ${_plainCount == 1 ? 'file' : 'files'}',
                ),
              ),
            if (local && plainLeft && open)
              const PopupMenuItem(
                key: ValueKey('hub-store-remove-plain'),
                value: 'remove',
                child: Text('Delete plain copies'),
              ),
            if (local)
              const PopupMenuItem(value: 'pin', child: Text('Change PIN')),
            const PopupMenuItem(value: 'activity', child: Text('Activity')),
          ],
        ),
      ],
    );
  }
}

String _hhmm(int ms) {
  final t = DateTime.fromMillisecondsSinceEpoch(ms);
  return '${t.hour.toString().padLeft(2, '0')}:${t.minute.toString().padLeft(2, '0')}';
}

String _folder(String path) {
  final i = path.lastIndexOf('/');
  return i > 0 ? path.substring(0, i) : path;
}

String _stem(String name) =>
    name.replaceFirst(RegExp(r'\.(md|markdown)$', caseSensitive: false), '');

String _ago(Map f) {
  final ms = (f['updated'] as num?)?.toInt() ?? 0;
  if (ms <= 0) return '';
  final d = DateTime.now().difference(DateTime.fromMillisecondsSinceEpoch(ms));
  if (d.inMinutes < 1) return 'just now';
  if (d.inHours < 1) return '${d.inMinutes}m ago';
  if (d.inDays < 1) return '${d.inHours}h ago';
  return '${d.inDays}d ago';
}

/// What a credential row says under its name.
String credentialLine(Map c) {
  final kind = '${c['kind'] ?? 'file'}';
  if (kind == 'ssh') {
    final user = '${c['user'] ?? ''}';
    final port = '${c['port'] ?? ''}';
    return '${user.isEmpty ? '' : '$user@'}${c['host'] ?? ''}${port.isEmpty ? '' : ':$port'}';
  }
  return switch (kind) {
    'token' => 'API token',
    'password' => 'Password',
    'key' => 'Key',
    'env' => 'Env file',
    'keystore' => 'Keystore or signing file',
    _ => 'File',
  };
}

/// The `ssh` command for a stored login.
String sshCommand(Map c) {
  final port = '${c['port'] ?? ''}';
  final user = '${c['user'] ?? ''}';
  return 'ssh ${port.isEmpty || port == '22' ? '' : '-p $port '}${user.isEmpty ? '' : '$user@'}${c['host']}';
}

/// One section's items as a list (phone page or the wide middle pane).
class _HubList extends StatefulWidget {
  const _HubList({
    required this.section,
    required this.items,
    required this.onOpen,
    this.selected,
  });

  final HubSection section;
  final List<Map> items;
  final ValueChanged<Map> onOpen;
  final Object? selected;

  @override
  State<_HubList> createState() => _HubListState();
}

class _HubListState extends State<_HubList> {
  final _query = TextEditingController();
  String _kind = '';

  @override
  void dispose() {
    _query.dispose();
    super.dispose();
  }

  @override
  void didUpdateWidget(_HubList old) {
    super.didUpdateWidget(old);
    if (old.section != widget.section) {
      _query.clear();
      _kind = '';
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final creds = widget.section == HubSection.credentials;
    final q = _query.text.trim().toLowerCase();
    final kinds = <String>{
      if (creds)
        for (final c in widget.items) '${c['kind']}',
    }.toList()..sort();
    final shown = [
      for (final it in widget.items)
        if ((q.isEmpty ||
                '${it['name'] ?? it['slug']} ${it['host'] ?? ''} ${it['user'] ?? ''}'
                    .toLowerCase()
                    .contains(q)) &&
            (_kind.isEmpty || '${it['kind']}' == _kind))
          it,
    ];
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (creds) ...[
          Padding(
            padding: const EdgeInsets.fromLTRB(12, 10, 12, 4),
            child: TextField(
              key: const ValueKey('hub-search'),
              controller: _query,
              onChanged: (_) => setState(() {}),
              decoration: const InputDecoration(
                isDense: true,
                prefixIcon: Icon(Icons.search, size: 20),
                hintText: 'Search names, hosts, users',
                border: OutlineInputBorder(),
              ),
            ),
          ),
          SizedBox(
            height: 42,
            child: ListView(
              scrollDirection: Axis.horizontal,
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 4),
              children: [
                for (final k in ['', ...kinds])
                  Padding(
                    padding: const EdgeInsets.only(right: 6),
                    child: ChoiceChip(
                      key: ValueKey('hub-kind-${k.isEmpty ? 'all' : k}'),
                      visualDensity: VisualDensity.compact,
                      label: Text(
                        k.isEmpty
                            ? 'All ${widget.items.length}'
                            : '${_kindName(k)} ${widget.items.where((c) => c['kind'] == k).length}',
                      ),
                      selected: _kind == k,
                      onSelected: (_) => setState(() => _kind = k),
                    ),
                  ),
              ],
            ),
          ),
        ],
        Expanded(
          child: shown.isEmpty
              ? Center(
                  child: Text(
                    widget.items.isEmpty ? 'Nothing here yet' : 'No match',
                    style: TextStyle(color: p.muted),
                  ),
                )
              : ListView.separated(
                  key: ValueKey('hub-list-${widget.section.name}'),
                  padding: const EdgeInsets.symmetric(vertical: 4),
                  itemCount: shown.length,
                  separatorBuilder: (_, _) =>
                      Divider(height: 1, indent: 56, color: p.border),
                  itemBuilder: (context, i) => _row(p, shown[i]),
                ),
        ),
      ],
    );
  }

  Widget _row(AgentsPalette p, Map it) {
    final (IconData icon, String title, String line) = switch (widget.section) {
      HubSection.credentials => (
        switch ('${it['kind']}') {
          'ssh' => Icons.terminal,
          'env' => Icons.list_alt,
          'keystore' => Icons.verified_user_outlined,
          'password' => Icons.password,
          _ => Icons.key_outlined,
        },
        // An SSH login reads as user@host:port; its file name adds nothing.
        it['kind'] == 'ssh' ? credentialLine(it) : '${it['name']}',
        it['kind'] == 'ssh' ? 'SSH login' : credentialLine(it),
      ),
      HubSection.mcp => (
        Icons.extension_outlined,
        '${it['name']}',
        [
          (it['agents'] as List).join(', '),
          if ('${it['target'] ?? ''}'.isNotEmpty) '${it['target']}',
        ].join(' · '),
      ),
      HubSection.sessions => (
        Icons.history_edu_outlined,
        '${it['slug']}',
        [
          if ('${it['next'] ?? ''}'.isNotEmpty) 'Next: ${it['next']}',
          _ago(it),
        ].where((s) => s.isNotEmpty).join(' · '),
      ),
      _ => (
        Icons.description_outlined,
        '${it['name']}',
        [
          _ago(it),
          '${((it['size'] as num?) ?? 0) ~/ 1024 + 1} KB',
        ].where((s) => s.isNotEmpty).join(' · '),
      ),
    };
    final selected = identical(it, widget.selected);
    return InkWell(
      key: ValueKey('hub-item-$title'),
      onTap: () => widget.onOpen(it),
      child: Container(
        color: selected ? p.primary.withValues(alpha: 0.08) : null,
        padding: const EdgeInsets.fromLTRB(16, 10, 12, 10),
        child: Row(
          children: [
            Icon(icon, size: 20, color: p.muted),
            const SizedBox(width: 20),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    title,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontWeight: FontWeight.w600,
                      color: p.foreground,
                    ),
                  ),
                  if (line.isNotEmpty)
                    Text(
                      line,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12, color: p.muted),
                    ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}

int _kindRank(Map c) => switch ('${c['kind']}') {
  'ssh' => 0,
  'token' => 1,
  'key' => 2,
  'password' => 3,
  'env' => 4,
  'keystore' => 5,
  _ => 6,
};

String _kindName(String k) => switch (k) {
  'ssh' => 'SSH',
  'token' => 'Tokens',
  'password' => 'Passwords',
  'key' => 'Keys',
  'env' => 'Env files',
  'keystore' => 'Keystores',
  _ => 'Files',
};

class _HubListPage extends StatelessWidget {
  const _HubListPage({
    required this.title,
    required this.subtitle,
    required this.section,
    required this.items,
    required this.onOpen,
    this.rev,
    this.header,
  });

  final String title;
  final String subtitle;
  final HubSection section;
  final List<Map> Function() items;
  final ValueChanged<Map> onOpen;
  final ValueListenable<int>? rev; // the hub reloaded: read items again
  final Widget Function(BuildContext)? header;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Scaffold(
      appBar: AppBar(
        titleSpacing: 0,
        title: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(title, maxLines: 1, overflow: TextOverflow.ellipsis),
            Text(
              subtitle,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 12, color: p.muted),
            ),
          ],
        ),
      ),
      body: ValueListenableBuilder<int>(
        valueListenable: rev ?? ValueNotifier(0),
        builder: (context, _, _) => Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (header != null) header!(context),
            Expanded(
              child: _HubList(section: section, items: items(), onOpen: onOpen),
            ),
          ],
        ),
      ),
    );
  }
}

class _McpDetail extends StatelessWidget {
  const _McpDetail({required this.server});
  final Map server;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final agents = [
      for (final a in (server['agents'] as List?) ?? const []) '$a',
    ];
    return Column(
      key: const ValueKey('hub-mcp-detail'),
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        Text(
          '${server['name']}',
          style: TextStyle(
            fontSize: 18,
            fontWeight: FontWeight.w700,
            color: p.foreground,
          ),
        ),
        const SizedBox(height: 4),
        Text(
          [
            server['kind'] == 'http' ? 'Remote (HTTP)' : 'Local program',
            if ('${server['target'] ?? ''}'.isNotEmpty) '${server['target']}',
          ].join(' · '),
          style: TextStyle(color: p.muted),
        ),
        const SizedBox(height: 14),
        Text('Registered with', style: TextStyle(fontSize: 12, color: p.muted)),
        const SizedBox(height: 6),
        Wrap(
          spacing: 6,
          runSpacing: 6,
          children: [
            for (final a in agents) AgentsPill(label: a, color: p.primary),
          ],
        ),
        const SizedBox(height: 14),
        Text(
          'Arguments and environment values are not shown: they often hold keys.',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
      ],
    );
  }
}

class _CredentialDetail extends StatelessWidget {
  const _CredentialDetail({required this.credential, required this.host});
  final Map credential;
  final String host;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final ssh = credential['kind'] == 'ssh';
    Future<void> copy(String text, String what) async {
      await Clipboard.setData(ClipboardData(text: text));
      if (context.mounted) {
        ScaffoldMessenger.maybeOf(context)
            ?.showSnackBar(SnackBar(content: Text('$what copied')));
      }
    }

    Widget field(String label, String value) => Padding(
      padding: const EdgeInsets.symmetric(vertical: 6),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          SizedBox(
            width: 72,
            child: Text(label, style: TextStyle(fontSize: 12, color: p.muted)),
          ),
          Expanded(
            child: SelectableText(
              value,
              style: TextStyle(fontFamily: kAgentsMono, color: p.foreground),
            ),
          ),
        ],
      ),
    );

    return Column(
      key: const ValueKey('hub-credential-detail'),
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        Text(
          ssh ? credentialLine(credential) : '${credential['name']}',
          style: TextStyle(
            fontSize: 18,
            fontWeight: FontWeight.w700,
            color: p.foreground,
          ),
        ),
        const SizedBox(height: 2),
        Text(
          '${ssh ? 'SSH login' : credentialLine(credential)} · on $host',
          style: TextStyle(color: p.muted),
        ),
        const SizedBox(height: 10),
        if (ssh) ...[
          field('Host', '${credential['host'] ?? ''}'),
          field(
            'Port',
            '${(credential['port'] ?? '').toString().isEmpty ? '22' : credential['port']}',
          ),
          field('User', '${credential['user'] ?? ''}'),
        ],
        field(ssh ? 'Password' : 'Value', '•••••••• hidden'),
        field('Stored as', '${credential['name']}'),
        const SizedBox(height: 10),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            if (ssh)
              FilledButton.tonalIcon(
                key: const ValueKey('hub-copy-ssh'),
                onPressed: () =>
                    unawaited(copy(sshCommand(credential), 'ssh command')),
                icon: const Icon(Icons.terminal, size: 18),
                label: const Text('Copy ssh command'),
              ),
            OutlinedButton(
              onPressed: () => unawaited(copy('${credential['name']}', 'Name')),
              child: const Text('Copy name'),
            ),
          ],
        ),
        const SizedBox(height: 12),
        Text(
          'Values open with your PIN once credentials move into the encrypted store '
          '(next release).',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
      ],
    );
  }
}
