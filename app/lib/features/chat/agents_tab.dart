/// The Agents tab is the seat Hub itself: Quick chats (chats without a project folder) with New, the Agent Hub (rules, memories, MCP servers, credentials), this device's tool updates, the seat Hub card, and one list of every seat this device can use, its own and the Hub's (or its backup's while it is down), each with its limits and one tap to use or return it; project chats live in the Projects tab.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart';
import 'accounts_screen.dart';
import 'agent_hub.dart' show openAgentHub;
import 'agents_style.dart';
import 'chat_client.dart';
import 'hub_card.dart';
import 'hub_seats.dart';
import 'quick_chats.dart';
import 'tool_updates.dart';

class AgentsTab extends StatefulWidget {
  const AgentsTab({
    super.key,
    required this.core,
    required this.peers,
    this.selfId,
    this.client,
  });

  final CoreBridge core;
  final List peers;
  final String? selfId;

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
    if (client == null) {
      return const Center(
        child: Padding(
          padding: EdgeInsets.all(24),
          child: Text('Agents need the Covey agent on this device.'),
        ),
      );
    }
    final seatHub = _seatHub;
    // The device that owns the seats now (the Hub, or its backup while it is down) when it is
    // another one: its seats are listed with this device's own. The Hub it was unpaired from
    // meanwhile is no Hub here.
    final owner = seatHub == null ? null : hubRefOf(seatHub);
    final hub = owner != null && _hosts.any((h) => h.id == owner.id)
        ? owner
        : null;
    final hubTile = ListTile(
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
    );
    return AccountsScreen(
      key: const ValueKey('agents-tab'),
      client: client,
      host: null,
      hostName: 'This device',
      peers: _hosts,
      hub: hub,
      embedded: true,
      header: [
        LayoutBuilder(
          builder: (context, constraints) {
            final wide = constraints.maxWidth >= 700;
            final quick = Padding(
              padding: EdgeInsets.fromLTRB(
                wide ? 24 : 12,
                8,
                wide ? 24 : 12,
                0,
              ),
              child: QuickAgentChats(
                key: const ValueKey('agents-quick-chats'),
                core: widget.core,
                peers: widget.peers,
                selfId: widget.selfId,
                client: client,
                quickOnly: true,
                count: 5,
              ),
            );
            if (!wide) {
              return Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  quick,
                  hubTile,
                  ToolUpdatesTile(client: client),
                  if (seatHub != null)
                    HubCard(
                      hub: seatHub,
                      onChange: () => unawaited(
                        showHubSheet(
                          context,
                          client: client,
                          hub: seatHub,
                          onChanged: _loadHub,
                        ),
                      ),
                      onUseOffer: () => unawaited(_useOffer(client)),
                    ),
                ],
              );
            }
            final agentHubCard = AgentsCard(
              padding: const EdgeInsets.symmetric(vertical: 2),
              child: Material(
                type: MaterialType.transparency,
                child: Column(
                  children: [
                    hubTile,
                    ToolUpdatesTile(client: client),
                  ],
                ),
              ),
            );
            return Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                quick,
                Padding(
                  padding: const EdgeInsets.fromLTRB(24, 10, 24, 4),
                  child: Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(child: agentHubCard),
                      if (seatHub != null) ...[
                        const SizedBox(width: 12),
                        Expanded(
                          child: HubCard(
                            hub: seatHub,
                            card: true,
                            onChange: () => unawaited(
                              showHubSheet(
                                context,
                                client: client,
                                hub: seatHub,
                                onChanged: _loadHub,
                              ),
                            ),
                            onUseOffer: () => unawaited(_useOffer(client)),
                          ),
                        ),
                      ],
                    ],
                  ),
                ),
              ],
            );
          },
        ),
      ],
    );
  }
}
