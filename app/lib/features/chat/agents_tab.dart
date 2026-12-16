/// The Agents tab: Quick chats (chats without a project folder) with New, the Agent Hub (rules, memories, MCP servers, credentials), and the agent accounts of this device or a paired one (picked in a device strip) with their seats, limits and warm-up; project chats live in the Projects tab.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart';
import 'accounts_screen.dart';
import 'agent_hub.dart' show openAgentHub;
import 'chat_client.dart';
import 'chat_limits_panel.dart' show HostChipStrip;
import 'chat_list.dart' show ChatNewRequest, chatNewRequests;
import 'quick_chats.dart';

class AgentsTab extends StatefulWidget {
  const AgentsTab({
    super.key,
    required this.core,
    required this.peers,
    required this.onGoToTab,
    this.selfId,
    this.client,
  });

  final CoreBridge core;
  final List peers;
  final String? selfId;

  /// Shows another tab: chats open full screen from the Projects tab (3), and Back returns
  /// here (4).
  final ValueChanged<int> onGoToTab;

  /// Overrides the socket client (tests).
  final ChatClient? client;

  @override
  State<AgentsTab> createState() => _AgentsTabState();
}

class _AgentsTabState extends State<AgentsTab> {
  ChatClient? _client;
  bool _own = false;

  /// The device whose accounts are shown (null: this one).
  String? _host;

  /// What failed on each device the last time its accounts were read.
  final _errors = <String?, String>{};

  static const _projectsTab = 3;
  static const _agentsTab = 4;

  @override
  void initState() {
    super.initState();
    if (widget.client != null) {
      _client = widget.client;
    } else if (widget.core is LocalCore) {
      _client = ChatClient('${(widget.core as LocalCore).stateDir}/chat.sock');
      _own = true;
    }
  }

  @override
  void dispose() {
    if (_own) _client?.close();
    super.dispose();
  }

  List<ChatHost> get _hosts => [
    for (final p in widget.peers.whereType<Map>())
      if (p['status'] == 'paired' && p['id'] != widget.selfId)
        ChatHost('${p['id']}', '${p['name'] ?? p['id']}'),
  ];

  @override
  Widget build(BuildContext context) {
    final client = _client;
    final hosts = [const ChatHost(null, 'This device'), ..._hosts];
    // A device that was unpaired meanwhile falls back to this one.
    final shown = hosts.firstWhere(
      (h) => h.id == _host,
      orElse: () => hosts.first,
    );
    if (client == null) {
      return const Center(
        child: Padding(
          padding: EdgeInsets.all(24),
          child: Text('Agents need the Covey agent on this device.'),
        ),
      );
    }
    return AccountsScreen(
      key: const ValueKey('agents-tab'),
      client: client,
      host: shown.id,
      hostName: shown.name,
      peers: _hosts,
      embedded: true,
      onHostError: (error) {
        if (!mounted || _errors[shown.id] == error) return;
        setState(() {
          if (error == null) {
            _errors.remove(shown.id);
          } else {
            _errors[shown.id] = error;
          }
        });
      },
      header: [
        Padding(
          padding: const EdgeInsets.fromLTRB(12, 8, 12, 0),
          child: QuickAgentChats(
            key: const ValueKey('agents-quick-chats'),
            core: widget.core,
            peers: widget.peers,
            selfId: widget.selfId,
            client: widget.client,
            quickOnly: true,
            count: 5,
            onOpenAgents: () => widget.onGoToTab(_projectsTab),
            onBackHome: () => widget.onGoToTab(_agentsTab),
            onNewQuick: () {
              chatNewRequests.value = const ChatNewRequest(quick: true);
              widget.onGoToTab(_projectsTab);
            },
          ),
        ),
        ListTile(
          key: const ValueKey('agents-hub'),
          leading: const Icon(Icons.hub_outlined),
          title: const Text('Agent Hub'),
          subtitle: const Text(
            'Rules, memories, MCP and credentials',
            maxLines: 2,
            overflow: TextOverflow.ellipsis,
          ),
          trailing: const Icon(Icons.chevron_right),
          onTap: () =>
              unawaited(openAgentHub(context, client: client, hosts: hosts)),
        ),
        // Whose agents: this device first, then the paired ones.
        HostChipStrip(
          key: const ValueKey('agents-hosts'),
          hosts: hosts,
          selectedHostId: shown.id,
          errors: _errors,
          keyPrefix: 'agents-host',
          horizontalPadding: 16,
          height: 46,
          tooltipFor: (h, err) => err != null
              ? '${h.name}: $err'
              : '${h.name}: agent accounts and seats',
          onSelect: (h) => setState(() => _host = h.id),
        ),
      ],
    );
  }
}
