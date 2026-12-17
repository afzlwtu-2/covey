/// The Agents tab: Quick chats (chats without a project folder) with New, the Agent Hub (rules, memories, MCP servers, credentials), the seat Hub card, and the accounts of the device that owns the seats (the Hub, or its backup while it is down; this device when there is no Hub) with their seats, limits and warm-up; project chats live in the Projects tab.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart';
import 'accounts_screen.dart';
import 'agent_hub.dart' show openAgentHub;
import 'chat_client.dart';
import 'chat_list.dart' show ChatNewRequest, chatNewRequests;
import 'hub_card.dart';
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

  /// The Hub as this device last read it; the accounts shown are the serving device's.
  SeatHub? _seatHub;
  Timer? _hubPoll;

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
    unawaited(_loadHub());
    _hubPoll = Timer.periodic(
      const Duration(seconds: 30),
      (_) => unawaited(_loadHub()),
    );
  }

  Future<void> _loadHub() async {
    try {
      final h = SeatHub(await _client!.seatHub());
      if (mounted) setState(() => _seatHub = h);
    } catch (_) {
      // An older agent has no Hub: the tab shows this device's accounts.
    }
  }

  @override
  void dispose() {
    _hubPoll?.cancel();
    if (_own) _client?.close();
    super.dispose();
  }

  List<ChatHost> get _hosts => [
    for (final p in widget.peers.whereType<Map>())
      if (p['status'] == 'paired' && p['id'] != widget.selfId) ChatHost.peer(p),
  ];

  /// Makes the offered Server Agent the Hub, with no backup, in one tap.
  Future<void> _useOffer(ChatClient client) async {
    final offer = _seatHub?.offer;
    if (offer == null) return;
    try {
      await client.setSeatHub('${offer['id']}', '');
    } catch (_) {}
    await _loadHub();
  }

  @override
  Widget build(BuildContext context) {
    final client = _client;
    final hosts = [const ChatHost(null, 'This device'), ..._hosts];
    // The device that owns the seats now; this one when there is no Hub, or when the Hub was
    // unpaired meanwhile.
    final hubHost = _seatHub?.shownHost;
    final shown = hosts.firstWhere(
      (h) => h.id == hubHost,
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
        if (_seatHub != null)
          HubCard(
            hub: _seatHub!,
            onChange: () => unawaited(
              showHubSheet(
                context,
                client: client,
                hub: _seatHub!,
                onChanged: _loadHub,
              ),
            ),
            onUseOffer: () => unawaited(_useOffer(client)),
          ),
      ],
    );
  }
}
