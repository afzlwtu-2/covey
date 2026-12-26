/// Global Settings → Sync screen: chooses which items (Agent Hub docs, MCP servers, zero-knowledge encrypted secrets and unmetered Wi-Fi) auto-sync to the configured Covey Server.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart' show LateProgress, plainError;
import 'chat/chat_client.dart';
import 'settings_section.dart';

class ServerSyncScreen extends StatefulWidget {
  const ServerSyncScreen({super.key, required this.core, this.client});

  final CoreBridge core;

  /// Optional test/injected client; defaults to the local Covey agent socket.
  final ChatClient? client;

  static final _cache = Expando<Map<String, dynamic>>();

  @override
  State<ServerSyncScreen> createState() => _ServerSyncScreenState();
}

class _ServerSyncScreenState extends State<ServerSyncScreen> {
  ChatClient? _client;
  Map<String, dynamic>? _status;
  bool _loading = false;
  bool _busy = false;
  String? _error;

  @override
  void initState() {
    super.initState();
    _status = ServerSyncScreen._cache[widget.core];
    _client = widget.client ?? _localClient();
    unawaited(_load());
  }

  ChatClient? _localClient() {
    final core = widget.core;
    if (core is LocalCore && core.stateDir.isNotEmpty) {
      return ChatClient('${core.stateDir}/chat.sock');
    }
    return null;
  }

  Future<void> _load() async {
    final client = _client;
    if (client == null) {
      if (mounted) {
        setState(() => _error = 'Covey agent is not running on this device.');
      }
      return;
    }
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final st = await client.serverSyncStatus();
      ServerSyncScreen._cache[widget.core] = st;
      if (!mounted) return;
      setState(() {
        _status = st;
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = plainError(e);
      });
    }
  }

  Future<void> _toggle(String key, bool value) async {
    final client = _client;
    if (client == null || _busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final st = await client.updateServerSync({key: value});
      ServerSyncScreen._cache[widget.core] = st;
      if (!mounted) return;
      setState(() {
        _status = st;
        _busy = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = plainError(e);
      });
    }
  }

  Future<void> _syncNow() async {
    final client = _client;
    if (client == null || _busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final st = await client.triggerServerSync();
      ServerSyncScreen._cache[widget.core] = st;
      if (!mounted) return;
      setState(() {
        _status = st;
        _busy = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = plainError(e);
      });
    }
  }

  String _relativeTime(int ms) {
    if (ms <= 0) return 'Not synced yet';
    final diff = DateTime.now().difference(
      DateTime.fromMillisecondsSinceEpoch(ms),
    );
    if (diff.inSeconds < 60) return 'Synced just now';
    if (diff.inMinutes < 60) return 'Synced ${diff.inMinutes}m ago';
    if (diff.inHours < 24) return 'Synced ${diff.inHours}h ago';
    return 'Synced ${diff.inDays}d ago';
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final st = _status;
    final cfg = st?['config'] is Map
        ? Map<String, dynamic>.from(st!['config'] as Map)
        : const <String, dynamic>{};
    final counts = st?['counts'] is Map
        ? Map<String, dynamic>.from(st!['counts'] as Map)
        : const <String, dynamic>{};
    final server = st?['server'] is Map
        ? Map<String, dynamic>.from(st!['server'] as Map)
        : null;
    final serverName = '${server?['name'] ?? ''}'.trim();
    final online = st?['server_online'] == true;
    final isSelf = st?['is_self'] == true;
    final lastSyncMs = (st?['last_sync_ms'] as num?)?.toInt() ?? 0;
    final lastError = '${st?['last_error'] ?? ''}'.trim();
    final needsRecovery = st?['secrets_needs_recovery'] == true;
    final conflict = st?['secrets_conflict'] == true;
    final hubCount = (counts['agent_hub_files'] as num?)?.toInt() ?? 0;
    final mcpCount = (counts['mcp_files'] as num?)?.toInt() ?? 0;
    final secretCount = (counts['secret_blobs'] as num?)?.toInt() ?? 0;
    final wifiCount = (counts['unmetered_wifi'] as num?)?.toInt() ?? 0;

    return Scaffold(
      appBar: AppBar(
        title: const Text('Covey server sync'),
        actions: [
          IconButton(
            tooltip: 'Refresh',
            onPressed: _loading || _busy ? null : _load,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: SafeArea(
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 760),
            child: st == null && _loading
                ? const Center(child: LateProgress())
                : ListView(
                    padding: const EdgeInsets.fromLTRB(20, 12, 20, 32),
                    children: [
                      if (_busy) const LinearProgressIndicator(minHeight: 2),
                      if (_error != null)
                        Padding(
                          padding: const EdgeInsets.only(bottom: 14),
                          child: Text(
                            _error!,
                            key: const ValueKey('server-sync-error'),
                            style: TextStyle(color: cs.error),
                          ),
                        ),
                      SettingsSection(
                        title: 'Covey server',
                        icon: Icons.cloud_outlined,
                        children: [
                          ListTile(
                            key: const ValueKey('server-sync-target'),
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: 20,
                              vertical: 6,
                            ),
                            leading: Icon(
                              server == null
                                  ? Icons.cloud_off_outlined
                                  : online
                                  ? Icons.cloud_done_outlined
                                  : Icons.cloud_queue_outlined,
                              color: server == null
                                  ? cs.outline
                                  : online
                                  ? cs.primary
                                  : cs.error,
                            ),
                            title: Text(
                              serverName.isEmpty
                                  ? 'No Covey server configured'
                                  : serverName,
                            ),
                            subtitle: Text(
                              server == null
                                  ? 'Set up a Covey server in Agents → Hub to auto-sync across devices'
                                  : isSelf
                                  ? 'This device is the Covey server storing synced copies'
                                  : [
                                      online ? 'Reachable' : 'Offline',
                                      _relativeTime(lastSyncMs),
                                    ].join(' · '),
                            ),
                            trailing: server != null && !isSelf
                                ? FilledButton.tonalIcon(
                                    key: const ValueKey('server-sync-now'),
                                    onPressed: _busy ? null : _syncNow,
                                    icon: const Icon(Icons.sync, size: 18),
                                    label: const Text('Sync now'),
                                  )
                                : null,
                          ),
                          if (lastError.isNotEmpty)
                            Padding(
                              padding: const EdgeInsets.fromLTRB(20, 0, 20, 12),
                              child: Text(
                                lastError,
                                key: const ValueKey('server-sync-last-error'),
                                style: TextStyle(
                                  fontSize: 12.5,
                                  color: cs.error,
                                ),
                              ),
                            ),
                          if (needsRecovery)
                            Padding(
                              padding: const EdgeInsets.fromLTRB(20, 0, 20, 12),
                              child: Text(
                                'Encrypted credentials synced from the server are waiting here. '
                                'Open Agent Hub → Credentials and enter your recovery key once to unlock them with a local PIN.',
                                key: const ValueKey('server-sync-needs-recovery'),
                                style: TextStyle(
                                  fontSize: 12.5,
                                  color: cs.primary,
                                ),
                              ),
                            ),
                          if (conflict)
                            Padding(
                              padding: const EdgeInsets.fromLTRB(20, 0, 20, 12),
                              child: Text(
                                'This device has a different credential store than the server. '
                                'Back up or clear the local store before syncing credentials.',
                                key: const ValueKey('server-sync-conflict'),
                                style: TextStyle(
                                  fontSize: 12.5,
                                  color: cs.error,
                                ),
                              ),
                            ),
                        ],
                      ),
                      SettingsSection(
                        title: 'Auto-sync to server',
                        icon: Icons.cloud_sync_outlined,
                        caption:
                            'Choose what syncs automatically so other devices keep access even when one device is offline.',
                        children: [
                          SwitchListTile.adaptive(
                            key: const ValueKey('sync-toggle-agent-hub'),
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: 20,
                              vertical: 6,
                            ),
                            secondary: const Icon(Icons.rule_folder_outlined),
                            title: const Text('Agent Hub docs'),
                            subtitle: Text(
                              hubCount > 0
                                  ? 'AGENTS.md, memories and guides · $hubCount files'
                                  : 'AGENTS.md, memories and guides',
                            ),
                            value: cfg['agent_hub'] != false,
                            onChanged: _busy || st == null
                                ? null
                                : (v) => _toggle('agent_hub', v),
                          ),
                          const Divider(height: 1),
                          SwitchListTile.adaptive(
                            key: const ValueKey('sync-toggle-mcp'),
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: 20,
                              vertical: 6,
                            ),
                            secondary: const Icon(Icons.extension_outlined),
                            title: const Text('MCP servers'),
                            subtitle: Text(
                              mcpCount > 0
                                  ? 'Shared MCP server registry · synced'
                                  : 'Shared MCP server registry',
                            ),
                            value: cfg['mcp'] != false,
                            onChanged: _busy || st == null
                                ? null
                                : (v) => _toggle('mcp', v),
                          ),
                          const Divider(height: 1),
                          SwitchListTile.adaptive(
                            key: const ValueKey('sync-toggle-secrets'),
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: 20,
                              vertical: 6,
                            ),
                            secondary: const Icon(Icons.key_outlined),
                            title: const Text('Encrypted secrets'),
                            subtitle: Text(
                              secretCount > 0
                                  ? '$secretCount encrypted credentials · end-to-end encrypted; PIN and recovery key never leave your devices'
                                  : 'End-to-end encrypted; your PIN and recovery key never leave your devices',
                            ),
                            value: cfg['secrets'] != false,
                            onChanged: _busy || st == null
                                ? null
                                : (v) => _toggle('secrets', v),
                          ),
                          const Divider(height: 1),
                          SwitchListTile.adaptive(
                            key: const ValueKey('sync-toggle-unmetered-wifi'),
                            contentPadding: const EdgeInsets.symmetric(
                              horizontal: 20,
                              vertical: 6,
                            ),
                            secondary: const Icon(Icons.wifi_outlined),
                            title: const Text('Unmetered Wi-Fi'),
                            subtitle: Text(
                              wifiCount > 0
                                  ? '$wifiCount Wi-Fi ${wifiCount == 1 ? 'network' : 'networks'} marked unmetered across devices'
                                  : 'Wi-Fi networks marked unmetered across devices',
                            ),
                            value: cfg['unmetered_wifi'] != false,
                            onChanged: _busy || st == null
                                ? null
                                : (v) => _toggle('unmetered_wifi', v),
                          ),
                        ],
                      ),
                    ],
                  ),
          ),
        ),
      ),
    );
  }
}
