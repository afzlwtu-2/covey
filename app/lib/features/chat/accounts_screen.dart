/// Agents: one device's agent accounts (this one or a paired one; on the Agents tab this device's plus the seat Hub's, each Hub seat one tap from "Own here" unless a chat on its owner uses it), one card per account with its shared 5-hour and weekly windows, warm-up and refill alerts, and its seats (sign-ins) here, owned elsewhere or moving, with each seat's actions (terminal, own here, move, sign in again); Agent settings holds the answer mode, warm-ups, failover order, advanced logins, protocol checks, repeated failures and operator grants.
library;

import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../addons.dart' show Addons;
import '../../core/bridge.dart' show CoreBridge;
import '../../core/debug_trace.dart';
import '../../core/ui_helpers.dart' show showCoveyConfirm, showCoveyNotice;
import 'agent_tiles.dart' show isTargetLentOut;
import 'agents_style.dart';
import 'agents_transfer.dart';
import 'compact_size.dart';
import 'chat_client.dart';
import 'chat_limits_panel.dart'
    show
        ChatProfileActions,
        OtherModelLimitsToggle,
        ProfileGroupSectionHeader,
        ProfileGroupStrip,
        ProfileLimitsWrap,
        groupProfiles,
        hasOtherModelLimits,
        normalizeProfileGroups,
        quotaUsedUp,
        resolveProfileGroup,
        showMoveProfileGroupSheet;
import 'chat_usage_panel.dart' show chatTokens;
import 'folder_chat_tile.dart' show formatLastWorkedAgo;
import 'hub_seats.dart';
import 'provider_mark.dart';
import 'projects_screen.dart';

/// Shows and edits one device's agent accounts and chat settings.
class AccountsScreen extends StatefulWidget {
  const AccountsScreen({
    super.key,
    required this.client,
    required this.host,
    required this.hostName,
    this.peers = const [],
    this.openProject,
    this.settingsOnly = false,
    this.embedded = false,
    this.header = const [],
    this.hub,
    this.core,
  });

  final ChatClient client;
  final String? host;
  final String hostName;

  /// The paired devices this one can borrow sign-ins from (when [host] is this device).
  final List<ChatHost> peers;
  final ValueChanged<String>? openProject;

  /// Agent settings: questions, warm-ups, failover, logins, checks, repeated failures, operator grants.
  final bool settingsOnly;

  /// Shown as a tab under the app's own bar: no app bar of its own, and refresh and the
  /// menu sit beside the filters.
  final bool embedded;

  /// Shown above the accounts (the Agents tab's Hub and device picker).
  final List<Widget> header;

  /// The seat Hub this device borrows from: its seats are listed with this device's own, each
  /// borrowed with one tap (null: this device owns the seats, or there is no Hub).
  final HubRef? hub;

  /// This device's own core, to pick files for Export and Import agents (null: neither shows).
  final CoreBridge? core;

  @override
  State<AccountsScreen> createState() => _AccountsScreenState();
}

class _AccountsScreenState extends State<AccountsScreen> {
  Map<String, dynamic>? data;
  String? error;
  bool loading = false;
  final warming = <String>{};
  String _filter = 'all';
  String _query = '';
  Timer? _poll;

  /// Each device's last accounts for the life of the app, so a screen that opens again shows
  /// them at once while they reload.
  static final _cache = <String?, Map<String, dynamic>>{};

  /// Bumped when the device changes, so a reply from the previous one is dropped.
  int _generation = 0;

  /// The Hub's accounts as last read (from the app's memory until the first answer), what
  /// went wrong the last time, and the retry that follows a failure.
  List<Map> _hubRaw = const [];
  List<String> _hubProfileGroups = const [];
  String? _selectedProfileGroup;
  DateTime? _hubAt;
  String? _hubError;
  bool _hubBusy = false;
  bool _hubReadsHolder = false;
  int _hubFails = 0;
  Timer? _hubRetry;

  /// When the current run of failed Hub reads began. A Hub that fails once while the link
  /// is still coming up (the app just opened) is asked again at once without a notice; the
  /// "did not answer" line appears only when it stays unreachable for [_hubQuietFor].
  DateTime? _hubFailingSince;
  static const _hubQuietFor = Duration(seconds: 20);

  /// Hub seats this device is taking ownership of now (provider/account).
  final _taking = <String>{};
  final _refreshingLimits = <String>{};
  final _limitsSpinner = <String>{};

  @override
  void initState() {
    super.initState();
    data = _cache[widget.host];
    final hub = widget.hub;
    if (hub != null) {
      _hubRaw = HubSeatsCache.of(hub);
      _hubAt = _hubRaw.isEmpty ? null : HubSeatsCache.readAt;
    }
    unawaited(_load());
    // The agent reads every sign-in's limits every two minutes while a device shows them;
    // pick up each new readout without the refresh button.
    _poll = Timer.periodic(const Duration(minutes: 2), (_) {
      if (!loading) unawaited(_load(quiet: true));
    });
  }

  @override
  void didUpdateWidget(AccountsScreen old) {
    super.didUpdateWidget(old);
    if (old.hub?.id != widget.hub?.id) {
      _hubRetry?.cancel();
      _hubRaw = widget.hub == null ? const [] : HubSeatsCache.of(widget.hub!);
      _hubProfileGroups = const [];
      _hubAt = _hubRaw.isEmpty ? null : HubSeatsCache.readAt;
      _hubError = null;
      _hubReadsHolder = false;
      _hubFails = 0;
      _hubFailingSince = null;
      unawaited(_loadHub());
    }
    if (old.host == widget.host) return;
    // Another device: nothing of the previous one's accounts, seats or errors stays.
    _generation++;
    final d = data;
    if (d != null) _cache[old.host] = d;
    data = _cache[widget.host];
    error = null;
    loading = true;
    warming.clear();
    checking.clear();
    _refreshingLimits.clear();
    _limitsSpinner.clear();
    unawaited(_load(quiet: true));
  }

  @override
  void dispose() {
    _poll?.cancel();
    _hubRetry?.cancel();
    super.dispose();
  }

  Future<void> _load({bool refresh = false, bool quiet = false}) async {
    final generation = _generation;
    final host = widget.host;
    if (!quiet) setState(() => loading = true);
    if (widget.hub != null) unawaited(_loadHub());
    try {
      final d = await widget.client.accounts(host, refresh: refresh);
      _cache[host] = d;
      if (mounted && generation == _generation) {
        setState(() {
          data = d;
          error = null;
        });
      }
    } catch (e) {
      if (mounted && generation == _generation) {
        final text = host == null
            ? agentsErrorText(e)
            : hostAgentsErrorText(widget.hostName, e);
        setState(() => error = text);
      }
    } finally {
      if (mounted && generation == _generation) {
        setState(() => loading = false);
      }
    }
  }

  /// Reads the Hub's seats and limits. A reading that fails keeps the last one on screen and
  /// asks again after a short wait (10 s, then longer, at most every two minutes), so a Hub
  /// that answers slowly once is not shown as gone.
  Future<void> _loadHub() async {
    final hub = widget.hub;
    if (hub == null || _hubBusy) return;
    _hubBusy = true;
    _hubRetry?.cancel();
    try {
      final d = await widget.client.accounts(
        hub.id,
        timeout: const Duration(seconds: 30),
      );
      final list = [
        for (final a in (d['accounts'] as List?) ?? const [])
          if (a is Map) a,
      ];
      final hubGroups = [
        for (final g in (d['profile_groups'] as List?) ?? const [])
          if ('$g'.trim().isNotEmpty) '$g'.trim(),
      ];
      HubSeatsCache.put(hub, list);
      if (mounted && widget.hub?.id == hub.id) {
        setState(() {
          _hubRaw = list;
          if (hubGroups.isNotEmpty) _hubProfileGroups = hubGroups;
          _hubReadsHolder = d['read_holder'] == true;
          _hubAt = DateTime.now();
          _hubError = null;
          _hubFails = 0;
          _hubFailingSince = null;
        });
      }
    } catch (e) {
      if (mounted && widget.hub?.id == hub.id) {
        _hubFails++;
        final now = DateTime.now();
        final since = _hubFailingSince ??= now;
        // A Hub that is too old or refuses us does not change by asking again soon.
        final lasting = isLastingChatError(e);
        // Quiet for the first few quick retries only: a Hub that keeps failing is named
        // after three of them or 20 s, whichever comes first.
        final quiet =
            !lasting && _hubFails <= 3 && now.difference(since) < _hubQuietFor;
        DebugTrace.logFlow(
          'Agents',
          'Hub ${hub.name} did not answer (try $_hubFails, '
              '${quiet ? 'retrying quietly' : 'shown to the owner'})',
          detail: e,
        );
        if (!quiet) {
          setState(() => _hubError = hubReadErrorText(hub.name, e));
        }
        final wait = lasting
            ? 120
            : quiet
            ? 3
            : (10 * (1 << (_hubFails - 1).clamp(0, 4))).clamp(10, 120);
        _hubRetry = Timer(Duration(seconds: wait), () {
          if (mounted) unawaited(_loadHub());
        });
      }
    } finally {
      _hubBusy = false;
    }
  }

  Map<String, dynamic> get _settings =>
      Map<String, dynamic>.from(data?['settings'] as Map? ?? const {});

  /// This device's own accounts and seats (the shown device's).
  List<Map> get _localAccounts => [
    for (final a in (data?['accounts'] as List?) ?? const [])
      if (a is Map) a,
  ];

  /// What is listed: this device's accounts, then the Hub's seats it does not hold yet.
  /// Local signed-out default slots for a provider the Hub already serves stay hidden.
  List<Map> get _accounts {
    final hub = widget.hub;
    // A default slot with no sign-in at all is no profile: Add profile signs one in.
    final local = [
      for (final a in _localAccounts)
        if (!isEmptySignin(a)) a,
    ];
    if (hub == null) return local;
    final fromHub = hubOnlySeats(
      hubAccounts: _hubRaw,
      local: local,
      hub: hub,
      signedOut: true,
    );
    final hubNumbers = {
      for (final a in _hubRaw)
        if (a['seat_id'] != null) a['seat_id']: a,
    };
    final hubProviders = {
      for (final a in fromHub) '${a['provider']}',
      for (final a in local)
        if ('${a['peer'] ?? ''}' == hub.id &&
            const [
              'pending',
              'borrowed',
              'returning',
            ].contains('${a['hold_state'] ?? ''}'))
          '${a['provider']}',
    };
    return [
      for (final a in local)
        if (!(a['signed_out'] == true &&
            '${a['account'] ?? ''}'.isEmpty &&
            hubProviders.contains('${a['provider']}')))
          if (hubNumbers[a['seat_id']] case final Map match)
            {
              ...a,
              'seat': match['seat'],
              'seats': match['seats'],
              if ('${match['group'] ?? ''}'.trim().isNotEmpty)
                'group': match['group'],
            }
          else
            a,
      ...fromHub,
    ];
  }

  Future<void> _save(Map<String, dynamic> settings) async {
    try {
      await widget.client.saveSettings(widget.host, settings);
      await _load();
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _warmup(
    Map a, {
    bool viaHub = false,
    String? profileAccount,
  }) async {
    final k = '${a['provider']}/${a['account']}';
    setState(() => warming.add(k));
    try {
      if (viaHub) {
        await widget.client.warmupHubProfile(
          '${a['provider']}',
          hubSeatName(a),
          account: profileAccount,
        );
      } else {
        await widget.client.warmup(
          widget.host,
          '${a['provider']}',
          '${a['account']}',
        );
      }
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          SnackBar(content: Text('${a['name']}: 5-hour window started')),
        );
      }
      await _load(refresh: true);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => warming.remove(k));
    }
  }

  Future<void> _refreshProfileLimits(String key, Map seat) async {
    final generation = _generation;
    final fromHub = seat['hub_seat'] == true;
    final hub = widget.hub;
    setState(() => _refreshingLimits.add(key));
    final spinner = Timer(const Duration(milliseconds: 300), () {
      if (mounted && generation == _generation) {
        setState(() => _limitsSpinner.add(key));
      }
    });
    try {
      if (fromHub && hub != null) {
        final q = await widget.client.refreshSeatLimits(
          '${seat['provider']}',
          hubSeatName(seat),
          hub.id,
          askHolder: _hubReadsHolder,
        );
        if ('${q['error'] ?? ''}'.isNotEmpty) {
          throw ChatError('quota_error', '${q['error']}');
        }
        if (mounted &&
            widget.hub?.id == hub.id &&
            ((q['limits'] as List?)?.isNotEmpty ?? false)) {
          setState(() {
            _hubRaw = [
              for (final a in _hubRaw)
                if (a['provider'] == seat['provider'] &&
                    a['account'] == seat['account'])
                  {...a, 'quota': q}
                else
                  a,
            ];
          });
          await _loadHub();
        }
      } else {
        final host = widget.host;
        final fresh = await widget.client.accounts(host, refresh: true);
        _cache[host] = fresh;
        if (mounted && generation == _generation) {
          setState(() => data = fresh);
        }
      }
    } catch (e) {
      if (mounted && generation == _generation) {
        showCoveyNotice(
          context,
          'Could not refresh limits. ${agentsErrorText(e)}',
        );
      }
    } finally {
      spinner.cancel();
      if (mounted && generation == _generation) {
        setState(() {
          _limitsSpinner.remove(key);
          _refreshingLimits.remove(key);
        });
      }
    }
  }

  Future<void> _setMode(String mode) async {
    try {
      // The mode lives in the settings now (no ~/.agent-mode): just reload them.
      await widget.client.setMode(widget.host, mode);
      await _load();
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  static const _grantScopes = [
    (
      'browser',
      'Browser',
      'Open pages in this device\'s browser and click through them (Covey\'s built-in browser on a phone, a headless one on a laptop)',
    ),
    (
      'accounts',
      'Signed-in browser',
      'On a laptop, let agents use your signed-in browser profiles (Chrome, Edge, Brave, Chromium, Firefox cookies) for pages that need a login',
    ),
    (
      'ports',
      'Ports',
      'Reach this device\'s localhost ports, and serve the chat device\'s dev servers here for apps and Chrome',
    ),
    (
      'dev',
      'Developer Mode',
      'Inspect and tap through Covey on this device (when Developer Mode is on)',
    ),
  ];

  /// When a chat counts as stuck on one failure, and how often each agent and model got stuck.
  List<Widget> _stuck(AgentsPalette p, Map report) {
    final after = (report['after'] as num?)?.toInt() ?? 3;
    final models = [
      for (final m in (report['models'] as List?) ?? const [])
        if (m is Map && ((m['calls'] as num?)?.toInt() ?? 0) > 0) m,
    ];
    return [
      ListTile(
        title: const Text('Mark a chat stuck after'),
        subtitle: const Text(
          'The same tool failing with the same error, attempt after attempt. '
          'The chat offers a stronger model or effort.',
        ),
        trailing: DropdownButton<int>(
          key: const ValueKey('stuck-after'),
          value: after,
          underline: const SizedBox.shrink(),
          items: [
            for (final n in {2, 3, 4, 5, after}.toList()..sort())
              DropdownMenuItem(
                value: n,
                child: Text(n == 0 ? 'Off' : '$n times'),
              ),
            if (after != 0)
              const DropdownMenuItem(value: 0, child: Text('Off')),
          ],
          onChanged: (v) =>
              unawaited(_save(_settings..['stuck_after'] = v ?? 3)),
        ),
      ),
      SwitchListTile(
        key: const ValueKey('stuck-note'),
        value: report['note'] == true,
        onChanged: after == 0
            ? null
            : (v) => unawaited(_save(_settings..['stuck_note'] = v)),
        title: const Text('Also tell the agent'),
        subtitle: const Text(
          'Covey writes to the working agent that it repeats itself and should '
          'find the cause or stop.',
        ),
      ),
      for (final m in models.take(8))
        ListTile(
          key: ValueKey('stuck-${m['provider']}-${m['model']}-${m['effort']}'),
          dense: true,
          leading: ProviderMark(providerId: '${m['provider']}', size: 20),
          title: Text(
            [
              '${m['model']}',
              if ('${m['effort'] ?? ''}'.isNotEmpty) '${m['effort']}',
            ].join(' · '),
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
          ),
          subtitle: Text(
            '${m['stuck'] ?? 0} stuck in ${m['calls']} tool calls · '
            '${m['failed'] ?? 0} failed',
            style: TextStyle(color: p.muted),
          ),
        ),
    ];
  }

  /// What agents in chats this device operates on other devices may use here, through the
  /// short-lived token Covey sends with each message (operator grant).
  List<Widget> _operatorGrants(AgentsPalette p) {
    final set = _settings;
    final scopes = set.containsKey('operator_scopes')
        ? [for (final x in (set['operator_scopes'] as List?) ?? const []) '$x']
        : const ['browser', 'ports'];
    final hours = (set['operator_hours'] as num?)?.toInt() ?? 0;
    return [
      const AgentsSectionHeader(label: 'Chats I operate on other devices'),
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
        child: Text(
          'When this device sends a message to a chat on another device, its agent may use '
          'these here until the grant ends. Nothing else on this device opens to it.',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
      ),
      for (final (id, title, about) in _grantScopes)
        SwitchListTile(
          key: ValueKey('operator-scope-$id'),
          value: scopes.contains(id),
          title: Text(title),
          subtitle: Text(about),
          onChanged: (on) {
            final next = [
              for (final (x, _, _) in _grantScopes)
                if (x == id ? on : scopes.contains(x)) x,
            ];
            unawaited(_save(_settings..['operator_scopes'] = next));
          },
        ),
      ListTile(
        key: const ValueKey('operator-hours'),
        title: const Text('Grant lasts'),
        subtitle: const Text(
          'From the last message the chat got from this device',
        ),
        trailing: DropdownButton<int>(
          value: const [1, 4, 12, 24, 72].contains(hours) ? hours : 12,
          underline: const SizedBox.shrink(),
          items: [
            for (final h in const [1, 4, 12, 24, 72])
              DropdownMenuItem(
                value: h,
                child: Text(h == 1 ? '1 hour' : '$h hours'),
              ),
          ],
          onChanged: (h) {
            if (h != null) unawaited(_save(_settings..['operator_hours'] = h));
          },
        ),
      ),
    ];
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final d = data;
    final now = DateTime.now();
    final failover = [
      for (final t in (_settings['failover'] as List?) ?? const [])
        if (t is Map) t,
    ];
    return Scaffold(
      appBar: widget.embedded
          ? null
          : AppBar(
              title: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(widget.settingsOnly ? 'Agent settings' : 'Agents'),
                  if (widget.host != null)
                    Text(
                      widget.hostName,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12, color: p.muted),
                    ),
                ],
              ),
              actions: [
                if (!widget.settingsOnly &&
                    hasOtherModelLimits(
                      _accounts.map((a) => a['quota'] as Map?),
                    ))
                  const OtherModelLimitsToggle(),
                IconButton(
                  tooltip: 'Read the limits again',
                  icon: loading
                      ? const SizedBox.square(
                          dimension: 18,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Icon(Icons.refresh),
                  onPressed: loading
                      ? null
                      : () => unawaited(_load(refresh: true)),
                ),
                if (!widget.settingsOnly) _overflow(),
              ],
            ),
      body:
          d == null &&
              error == null &&
              (widget.settingsOnly || widget.header.isEmpty)
          ? const Center(child: CircularProgressIndicator(strokeWidth: 2))
          : LayoutBuilder(
              builder: (context, constraints) {
                final maxW = constraints.maxWidth;
                final columns = maxW >= 1400
                    ? 3
                    : maxW >= 700
                    ? 2
                    : 1;
                final contentMax = widget.settingsOnly
                    ? 760.0
                    : columns >= 3
                    ? 1440.0
                    : columns == 2
                    ? 1080.0
                    : double.infinity;
                Widget frame(Widget child) => contentMax.isFinite
                    ? Center(
                        child: ConstrainedBox(
                          constraints: BoxConstraints(maxWidth: contentMax),
                          child: child,
                        ),
                      )
                    : child;
                return ListView(
                  padding: const EdgeInsets.only(bottom: 32),
                  children: [
                    if (!widget.settingsOnly)
                      for (final w in widget.header) frame(w),
                    if (error != null)
                      frame(
                        Padding(
                          key: const ValueKey('agents-error'),
                          padding: EdgeInsets.all(columns > 1 ? 24 : 16),
                          child: Text(
                            error!,
                            style: TextStyle(color: p.danger),
                          ),
                        ),
                      ),
                    if (!widget.settingsOnly)
                      for (final w in _accountsBody(p, now, columns: columns))
                        frame(w),
                    if (widget.settingsOnly) ...[
                      for (final w in [
                        const AgentsSectionHeader(
                          label: 'Questions from agents',
                        ),
                        Padding(
                          padding: const EdgeInsets.symmetric(horizontal: 16),
                          child: SegmentedButton<String>(
                            key: const ValueKey('device-mode'),
                            segments: const [
                              ButtonSegment(
                                value: 'attended',
                                label: Text('Attended'),
                              ),
                              ButtonSegment(
                                value: 'unattended',
                                label: Text('Unattended'),
                              ),
                            ],
                            selected: {'${d?['mode'] ?? 'unattended'}'},
                            showSelectedIcon: false,
                            onSelectionChanged: (v) =>
                                unawaited(_setMode(v.first)),
                          ),
                        ),
                        Padding(
                          padding: const EdgeInsets.fromLTRB(16, 6, 16, 0),
                          child: Text(
                            'Agents read it through Covey (the covey MCP\'s session_status, or `covey mode`). Attended: a question waits '
                            '${(_settings['answer_after'] as num?)?.toInt() ?? 120} s for you, then gets the recommended '
                            'answer. Unattended: answered at once. Permissions wait for you unless YOLO is on; in YOLO, '
                            'the safety prompts an agent still raises are approved for you at once, attended or not, '
                            'except removing /, the home folder or a top-level folder.',
                            style: TextStyle(fontSize: 12, color: p.muted),
                          ),
                        ),
                        const AgentsSectionHeader(
                          label: 'Warm-ups on this device',
                        ),
                        SwitchListTile(
                          key: const ValueKey('warmups-all'),
                          value: d?['warmups_enabled'] == true,
                          onChanged: (v) =>
                              unawaited(_save(_settings..['warmups'] = v)),
                          title: const Text('Warm-up pings'),
                          subtitle: const Text(
                            'Starts a free 5-hour window with one tiny prompt so its reset clock runs, '
                            'once per account. Off stops every ping from this device; each account '
                            'has its own switch too.',
                          ),
                        ),
                        const AgentsSectionHeader(label: 'Failover order'),
                        Padding(
                          padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
                          child: Text(
                            failover.isEmpty
                                ? 'Automatic: the same agent\'s other accounts first, then the other agents. '
                                      'Chats with failover on move here when a 5-hour or weekly limit is reached; '
                                      'the next agent gets "continue" in the same folder.'
                                : 'Chats with failover on move through these in order.',
                            style: TextStyle(fontSize: 12, color: p.muted),
                          ),
                        ),
                        if (failover.isNotEmpty)
                          ReorderableListView(
                            shrinkWrap: true,
                            physics: const NeverScrollableScrollPhysics(),
                            buildDefaultDragHandles: true,
                            onReorderItem: (from, to) {
                              final list = [...failover];
                              final item = list.removeAt(from);
                              list.insert(to, item);
                              unawaited(_save(_settings..['failover'] = list));
                            },
                            children: [
                              for (final (i, t) in failover.indexed)
                                ListTile(
                                  key: ValueKey(
                                    'failover-$i-${t['provider']}-${t['account']}',
                                  ),
                                  leading: ProviderMark(
                                    providerId: '${t['provider']}',
                                    size: 20,
                                  ),
                                  title: Text(
                                    '${t['provider']}${'${t['account'] ?? ''}'.isEmpty ? '' : ' · ${t['account']}'}',
                                  ),
                                  trailing: IconButton(
                                    icon: const Icon(Icons.close),
                                    onPressed: () => unawaited(
                                      _save(
                                        _settings
                                          ..['failover'] = [
                                            ...failover..removeAt(i),
                                          ],
                                      ),
                                    ),
                                  ),
                                ),
                            ],
                          ),
                        Padding(
                          padding: const EdgeInsets.symmetric(horizontal: 12),
                          child: Wrap(
                            spacing: 6,
                            runSpacing: 6,
                            children: [
                              for (final a in _accounts)
                                if (!isTargetLentOut(a) &&
                                    !failover.any(
                                      (t) =>
                                          t['provider'] == a['provider'] &&
                                          '${t['account'] ?? ''}' ==
                                              '${a['account']}',
                                    ))
                                  ActionChip(
                                    avatar: const Icon(Icons.add, size: 16),
                                    label: Text(_seatName(a)),
                                    onPressed: () => unawaited(
                                      _save(
                                        _settings
                                          ..['failover'] = [
                                            ...failover,
                                            {
                                              'provider': a['provider'],
                                              'account': a['account'],
                                            },
                                          ],
                                      ),
                                    ),
                                  ),
                              if (failover.isNotEmpty)
                                ActionChip(
                                  avatar: const Icon(
                                    Icons.restart_alt,
                                    size: 16,
                                  ),
                                  label: const Text('Automatic order'),
                                  onPressed: () => unawaited(
                                    _save(_settings..remove('failover')),
                                  ),
                                ),
                            ],
                          ),
                        ),
                        const AgentsSectionHeader(label: 'Sign-ins'),
                        ..._signins(p),
                        const AgentsSectionHeader(label: 'Protocol checks'),
                        ..._checks(p, now),
                        if (d?['stuck'] is Map) ...[
                          const AgentsSectionHeader(label: 'Repeated failures'),
                          ..._stuck(p, d!['stuck'] as Map),
                        ],
                        ..._operatorGrants(p),
                      ])
                        frame(w),
                    ],
                  ],
                );
              },
            ),
    );
  }

  List<Map> get _loginList => [
    for (final l in (_settings['logins'] as List?) ?? const [])
      if (l is Map) l,
  ];

  List<Widget> _signins(AgentsPalette p) {
    return [
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
        child: Text(
          'Each sign-in keeps only its credentials apart. AGENTS.md and CLAUDE.md, MCP '
          'servers, skills, settings, memories, history, CLI tools and agent credentials '
          'stay shared by every sign-in on this device, and chats on different sign-ins '
          'run at once.',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
      ),
      Theme(
        data: Theme.of(context).copyWith(dividerColor: Colors.transparent),
        child: ExpansionTile(
          key: const ValueKey('advanced-logins'),
          tilePadding: const EdgeInsets.symmetric(horizontal: 16),
          title: Text(
            'Advanced: run through a command or folder',
            style: TextStyle(fontSize: 13, color: p.foreground),
          ),
          subtitle: Text(
            'For setups that cannot sign in here, such as `ch run --`',
            style: TextStyle(fontSize: 11, color: p.muted),
          ),
          children: [
            for (final l in _loginList)
              ListTile(
                key: ValueKey('login-${l['provider']}-${l['name']}'),
                dense: true,
                leading: ProviderMark(providerId: '${l['provider']}', size: 20),
                title: Text('${l['provider']} · ${l['label'] ?? l['name']}'),
                subtitle: Text(
                  [
                    if ((l['command'] as List?)?.isNotEmpty ?? false)
                      'runs ${(l['command'] as List).join(' ')}',
                    if ('${l['config_dir'] ?? ''}'.isNotEmpty)
                      'folder ${l['config_dir']}',
                    if (l['detected'] == true) 'found on this device',
                  ].join(' · '),
                ),
                trailing: l['detected'] == true
                    ? null
                    : IconButton(
                        tooltip: 'Remove this login',
                        icon: const Icon(Icons.close),
                        onPressed: () => unawaited(
                          _save(
                            _settings
                              ..['logins'] = [
                                for (final x in _loginList)
                                  if (x['detected'] != true && !identical(x, l))
                                    x,
                              ],
                          ),
                        ),
                      ),
              ),
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 12),
              child: Align(
                alignment: Alignment.centerLeft,
                child: TextButton.icon(
                  key: const ValueKey('add-login'),
                  onPressed: () => unawaited(_addLogin()),
                  icon: const Icon(Icons.person_add_alt),
                  label: const Text('Add a login'),
                ),
              ),
            ),
          ],
        ),
      ),
    ];
  }

  Future<void> _accountAction(Map a, String action) async {
    final provider = '${a['provider']}';
    final name = '${a['account']}';
    try {
      switch (action) {
        case 'terminal':
          await widget.client.useInTerminal(widget.host, provider, name);
        case 'assign-here':
          final key = '$provider/${hubSeatName(a)}';
          setState(() => _taking.add(key));
          try {
            await widget.client.borrowSignin(
              provider,
              hubSeatName(a),
              '${a['hub_id']}',
              assign: true,
            );
            await _load(quiet: true);
          } catch (e) {
            if (mounted) {
              showCoveyNotice(
                context,
                'This seat stays where it is. ${agentsErrorText(e)}',
              );
            }
          } finally {
            if (mounted) setState(() => _taking.remove(key));
          }
          return;
        case 'return':
          await widget.client.returnSignin(provider, name);
        case 'delete':
          await _deleteSeat(a);
          return;
        case 'again':
          if ('${a['hold_state'] ?? ''}' == 'borrowed') {
            await _replaceSeat(a);
            return;
          }
          await _agyLogin(provider: provider, again: name);
          return;
        case 'move':
          final to = await _pickDevice('Move this seat to');
          if (to == null) return;
          await widget.client.moveSeat(provider, name, to: to.id);
        case 'cancel-move':
          await widget.client.moveSeat(provider, name, cancel: true);
      }
      await _load();
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _agyLogin({String provider = 'agy', String? again}) async {
    final added = await showSigninDialog(
      context,
      client: widget.client,
      host: widget.host,
      provider: provider,
      again: again,
    );
    if (added == null || !mounted) return;
    final hub = widget.hub;
    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
      SnackBar(
        duration: const Duration(seconds: 3),
        content: Text(
          '${agentDisplayName(provider)}${added.isEmpty ? '' : ' · $added'} signed in'
          '${hub != null && again == null ? ' and owned by ${hub.name}' : ''}',
        ),
      ),
    );
    await _load(refresh: true);
  }

  /// Whether [a] is a seat Covey can delete: a sign-in it holds here, one held from the Hub, or
  /// the Hub's own; not an agent's default sign-in, a login command or a seat on the move.
  bool _canDeleteSeat(Map a) {
    final hold = '${a['hold_state'] ?? ''}';
    return const {'claude', 'codex', 'agy', 'qwen'}.contains(a['provider']) &&
        '${a['account'] ?? ''}'.isNotEmpty &&
        hold != 'moving' &&
        (a['hub_seat'] == true
            // A chat elsewhere uses it: the Hub refuses until that chat is done.
            ? a['in_chat'] != true && '${a['seat_id'] ?? ''}'.isNotEmpty
            : a['covey'] == true || hold.isNotEmpty);
  }

  /// Deletes one seat on every device after the owner confirms exactly what goes.
  Future<void> _deleteSeat(Map a) async {
    final hub = widget.hub;
    final title = '${agentDisplayName('${a['provider']}')} · ${_label(a)}';
    final broken =
        a['signed_out'] == true || (a['quota'] as Map?)?['signin'] == true;
    final others = _seatsBeside(a);
    final ok = await showCoveyConfirm(
      context,
      title: broken
          ? 'Delete the signed-out $title seat?'
          : 'Delete $title seat #${a['seat'] ?? 1}?',
      message:
          'This removes the seat from this device'
          '${hub == null ? '' : ', ${hub.name}'} and every other device. Devices '
          'that are offline remove it when they next connect. '
          '${others == 0
              ? 'It is the only seat of this profile.'
              : others == 1
              ? 'The profile\'s other seat stays.'
              : 'The profile\'s $others other seats stay.'}'
          ' Chats on this seat stay; pick another sign-in to continue them.',
      confirmLabel: 'Delete seat',
      destructive: true,
      confirmKey: const ValueKey('seat-delete-confirm'),
    );
    if (ok && mounted) await _sendSeatDelete(a);
  }

  /// How many other seats the profile of [a] has.
  int _seatsBeside(Map a) => _accounts
      .where(
        (b) =>
            b['provider'] == a['provider'] &&
            b['account'] != a['account'] &&
            _label(b).toLowerCase() == _label(a).toLowerCase(),
      )
      .length;

  Future<void> _sendSeatDelete(Map a) async {
    try {
      final r = await widget.client.deleteSeat(
        widget.host,
        '${a['provider']}',
        name: a['hub_seat'] == true ? '' : '${a['account']}',
        seatId: '${a['seat_id'] ?? ''}',
        account: _label(a),
      );
      if (!mounted) return;
      if (r.hubPending) {
        showCoveyNotice(
          context,
          'Deleted here. ${r.hub.isEmpty ? 'The Hub' : r.hub} removes it '
          'everywhere when it can be reached.',
        );
      }
      await Future.wait([_load(refresh: true), _loadHub()]);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  /// Signs a signed-out Hub seat in again: a new seat of the same profile, then the old one goes.
  Future<void> _replaceSeat(Map a) async {
    if (await _addSeat(a) && mounted) await _sendSeatDelete(a);
  }

  Future<void> _addLogin() async {
    final name = TextEditingController();
    final command = TextEditingController();
    final folder = TextEditingController();
    var provider = 'claude';
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => StatefulBuilder(
        builder: (context, setLocal) => AlertDialog(
          title: const Text('Add a login'),
          content: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                SegmentedButton<String>(
                  segments: const [
                    ButtonSegment(value: 'claude', label: Text('Claude Code')),
                    ButtonSegment(value: 'codex', label: Text('Codex')),
                    ButtonSegment(value: 'qwen', label: Text('Qwen')),
                  ],
                  selected: {provider},
                  showSelectedIcon: false,
                  onSelectionChanged: (v) => setLocal(() => provider = v.first),
                ),
                TextField(
                  key: const ValueKey('login-name'),
                  controller: name,
                  decoration: const InputDecoration(labelText: 'Name'),
                ),
                TextField(
                  key: const ValueKey('login-command'),
                  controller: command,
                  decoration: const InputDecoration(
                    labelText: 'Command (optional)',
                    hintText: 'ch run --',
                  ),
                ),
                TextField(
                  key: const ValueKey('login-folder'),
                  controller: folder,
                  decoration: InputDecoration(
                    labelText: 'Configuration folder (optional)',
                    hintText: switch (provider) {
                      'claude' => '~/.claude-work',
                      'qwen' => '~/.qwen-work',
                      _ => '~/.codex-work',
                    },
                  ),
                ),
              ],
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              key: const ValueKey('login-save'),
              onPressed: () => Navigator.pop(context, true),
              child: const Text('Add'),
            ),
          ],
        ),
      ),
    );
    if (ok != true) return;
    final login = <String, dynamic>{
      'provider': provider,
      'name': name.text.trim(),
      if (command.text.trim().isNotEmpty)
        'command': command.text.trim().split(RegExp(r'\s+')),
      if (folder.text.trim().isNotEmpty) 'config_dir': folder.text.trim(),
    };
    await _save(
      _settings
        ..['logins'] = [
          for (final x in _loginList)
            if (x['detected'] != true) x,
          login,
        ],
    );
  }

  final checking = <String>{};

  List<Widget> _checks(AgentsPalette p, DateTime now) {
    final results = [
      for (final r in (data?['smoke'] as List?) ?? const [])
        if (r is Map) r,
    ];
    return [
      SwitchListTile(
        key: const ValueKey('smoke-checks'),
        value: data?['smoke_enabled'] == true,
        onChanged: (v) => unawaited(_save(_settings..['smoke_checks'] = v)),
        title: const Text('Check each agent after it updates'),
        subtitle: const Text(
          'When a CLI\'s version changes, Covey runs a two-turn chat on its cheapest model '
          'and notifies you if the chat protocol broke.',
        ),
      ),
      for (final r in results) _check(p, r, now),
    ];
  }

  Widget _check(AgentsPalette p, Map r, DateTime now) {
    final id = '${r['provider']}';
    final at = (r['at'] as num?)?.toInt() ?? 0;
    final unknown = [for (final u in (r['unknown'] as List?) ?? const []) '$u'];
    final running = r['running'] == true || checking.contains(id);
    final ok = r['ok'] == true;
    // Skipped: no login could run a turn (out of quota, signed out, service down).
    final skipped = r['skipped'] == true;
    return ListTile(
      key: ValueKey('check-$id'),
      leading: ProviderMark(providerId: id, size: 20),
      title: Text(
        '${r['name'] ?? id}${'${r['version'] ?? ''}'.isEmpty ? '' : ' ${r['version']}'}',
      ),
      subtitle: Text(
        [
          if (at == 0)
            'Not checked yet'
          else
            '${ok ? 'Passed' : (skipped ? 'Not checked (no login could run it)' : 'Failed')} ${agentsElapsed(now.difference(DateTime.fromMillisecondsSinceEpoch(at * 1000)))} ago'
                '${'${r['account'] ?? ''}'.isEmpty ? '' : ' with ${r['account']}'}',
          if (!ok && '${r['error'] ?? ''}'.isNotEmpty) '${r['error']}',
          if (unknown.isNotEmpty) 'Not handled yet: ${unknown.join(', ')}',
        ].join('\n'),
        style: TextStyle(
          color: at > 0 && !ok && !skipped ? p.danger : p.muted,
          fontSize: 12,
        ),
      ),
      trailing: running
          ? const SizedBox.square(
              dimension: 18,
              child: CircularProgressIndicator(strokeWidth: 2),
            )
          : TextButton(
              onPressed: () => unawaited(_runCheck(id)),
              child: const Text('Check now'),
            ),
    );
  }

  Future<void> _runCheck(String id) async {
    setState(() => checking.add(id));
    try {
      await widget.client.smoke(widget.host, id);
      // The check takes seconds to minutes; follow it until it ends.
      for (var i = 0; i < 60 && mounted; i++) {
        await Future<void>.delayed(const Duration(seconds: 5));
        await _load();
        final r = ((data?['smoke'] as List?) ?? const [])
            .whereType<Map>()
            .where((r) => r['provider'] == id);
        if (r.isNotEmpty && r.first['running'] != true) break;
      }
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => checking.remove(id));
    }
  }

  /// The agents this device can sign a profile in to: those it lists (installed here).
  List<String> get _signinAgents {
    final installed = {for (final a in _localAccounts) '${a['provider']}'};
    return [
      for (final id in kSigninAgentIds)
        if (installed.contains(id)) id,
    ];
  }

  /// Agents the owner turned on whose program is not on this device.
  List<String> get _agentsNotInstalled {
    final core = widget.core;
    if (core == null || widget.host != null || data == null) return const [];
    final installed = _signinAgents;
    final addons = Addons.of(core);
    return [
      for (final id in kSigninAgentIds)
        if (!installed.contains(id) &&
            addons.catalog.isNotEmpty &&
            addons.has(id))
          id,
    ];
  }

  /// Add profile, at the end of the list: pick an agent and sign a new profile in to it (on a
  /// device that follows a Hub, the Hub then owns it and every device can use it).
  Widget _addProfileButton(double hPad) {
    final agents = _signinAgents;
    final missing = _agentsNotInstalled;
    if (agents.isEmpty) return const SizedBox.shrink();
    return Padding(
      padding: EdgeInsets.fromLTRB(hPad, 4, hPad, 16),
      child: Align(
        alignment: Alignment.centerLeft,
        child: PopupMenuButton<String>(
          key: const ValueKey('agents-add-profile'),
          tooltip: 'Add profile',
          onSelected: (id) => unawaited(_agyLogin(provider: id)),
          itemBuilder: (_) => [
            for (final id in agents)
              PopupMenuItem(
                key: ValueKey(id == 'agy' ? 'agy-login' : 'signin-$id'),
                value: id,
                child: Row(
                  children: [
                    ProviderMark(providerId: id, size: 20),
                    const SizedBox(width: 12),
                    Text(agentDisplayName(id)),
                  ],
                ),
              ),
            for (final id in missing)
              PopupMenuItem(
                key: ValueKey('signin-missing-$id'),
                enabled: false,
                child: Row(
                  children: [
                    Opacity(
                      opacity: 0.4,
                      child: ProviderMark(providerId: id, size: 20),
                    ),
                    const SizedBox(width: 12),
                    Flexible(
                      child: Text(
                        '${agentDisplayName(id)}: the program $id is not installed',
                      ),
                    ),
                  ],
                ),
              ),
          ],
          child: IgnorePointer(
            child: OutlinedButton.icon(
              onPressed: _noop,
              icon: const Icon(Icons.person_add_alt_1_outlined, size: 20),
              label: const Text('Add profile'),
            ),
          ),
        ),
      ),
    );
  }

  static void _noop() {}

  /// The overflow menu: projects and the agent settings.
  Widget _overflow() {
    return PopupMenuButton<String>(
      key: const ValueKey('agents-overflow'),
      tooltip: 'More',
      onSelected: (v) async {
        if (v == 'projects') {
          final directory = await Navigator.of(context).push<String>(
            MaterialPageRoute(
              builder: (_) =>
                  ProjectsScreen(client: widget.client, peers: widget.peers),
            ),
          );
          if (directory != null && mounted) {
            Navigator.pop(context);
            widget.openProject!(directory);
          }
        } else if (v == 'settings') {
          await Navigator.of(context).push<void>(
            MaterialPageRoute(
              builder: (_) => AccountsScreen(
                client: widget.client,
                host: widget.host,
                hostName: widget.hostName,
                peers: widget.peers,
                settingsOnly: true,
              ),
            ),
          );
          if (mounted) await _load();
        } else if (v == 'export') {
          await exportAgents(context, widget.client, widget.core!);
        } else if (v == 'import') {
          final added = await importAgents(
            context,
            widget.client,
            widget.core!,
          );
          if (added && mounted) await _load();
        }
      },
      itemBuilder: (_) => [
        if (widget.openProject != null)
          const PopupMenuItem(
            key: ValueKey('agent-projects'),
            value: 'projects',
            child: Text('Projects'),
          ),
        const PopupMenuItem(
          key: ValueKey('agent-settings'),
          value: 'settings',
          child: Text('Agent settings'),
        ),
        if (widget.core != null && widget.host == null) ...const [
          PopupMenuItem(
            key: ValueKey('agents-export'),
            value: 'export',
            child: Text('Export agents…'),
          ),
          PopupMenuItem(
            key: ValueKey('agents-import'),
            value: 'import',
            child: Text('Import agents…'),
          ),
        ],
      ],
    );
  }

  static String _label(Map a) {
    final l = '${a['seat_account'] ?? ''}';
    return l.isNotEmpty
        ? l
        : ('${a['account']}'.isEmpty ? 'Default' : '${a['account']}');
  }

  /// "Codex · gymfi #2" for a failover chip; the seat number only when there are several.
  static String _seatName(Map a) {
    final seats = (a['seats'] as num?)?.toInt() ?? 1;
    final label = _label(a);
    return '${agentDisplayName('${a['provider']}')}'
        '${label == 'Default' && seats < 2 ? '' : ' · $label'}'
        '${seats > 1 ? ' #${a['seat']}' : ''}';
  }

  /// A card of an account with no quota left shows dimmed, like other unusable rows.
  static Widget _dimIf(bool dim, Widget child) =>
      dim ? Opacity(opacity: 0.58, child: child) : child;

  static Map? _latestLimits(List<Map> seats) {
    Map? best;
    for (final a in seats) {
      final q = a['quota'];
      if (q is! Map || q['limits'] is! List || (q['limits'] as List).isEmpty) {
        continue;
      }
      if (best == null ||
          ((q['updated'] as num?) ?? 0) >
              ((best['quota']['updated'] as num?) ?? 0)) {
        best = a;
      }
    }
    return best;
  }

  /// All seats share the newest reading for this account.
  static bool _usedUp(List<Map> seats) =>
      quotaUsedUp(_latestLimits(seats)?['quota'] as Map?);

  static bool _here(Map a) =>
      a['hub_seat'] != true &&
      const ['', 'borrowed'].contains('${a['hold_state'] ?? ''}');

  List<String> get _profileGroups {
    final local = [
      for (final g in (data?['profile_groups'] as List?) ?? const [])
        if ('$g'.trim().isNotEmpty) '$g'.trim(),
    ];
    return normalizeProfileGroups([..._hubProfileGroups, ...local], _accounts);
  }

  String _profileGroupOf(List<Map> seats) {
    final groups = _profileGroups;
    for (final a in seats) {
      final explicit = '${a['group'] ?? ''}'.trim();
      if (explicit.isNotEmpty &&
          explicit.toLowerCase() != 'borrowed profiles') {
        return resolveProfileGroup(
          a,
          quota: a['quota'] as Map?,
          groups: groups,
        );
      }
    }
    final best =
        _latestLimits(seats) ??
        seats.firstWhere(_here, orElse: () => seats.first);
    return resolveProfileGroup(
      best,
      quota: best['quota'] as Map?,
      groups: groups,
    );
  }

  Future<String?> _addProfileGroup() async {
    final res = await ChatProfileActions.addGroup(
      context,
      client: widget.client,
      host: widget.host,
      currentGroups: _profileGroups,
    );
    if (res == null || !mounted) return null;
    if (widget.hub != null) {
      unawaited(
        widget.client
            .setHubProfile(widget.hub!.id, groups: res.groups)
            .catchError((_) {}),
      );
    }
    setState(() {
      if (data != null) {
        data = {...data!, 'profile_groups': res.groups};
      }
      _hubProfileGroups = res.groups;
      _selectedProfileGroup = res.name;
    });
    return res.name;
  }

  Future<void> _moveProfileGroup(List<Map> seats, String group) async {
    final best = seats.first;
    final provider = '${best['provider']}';
    final label = _label(best);
    try {
      if (widget.hub != null) {
        await widget.client.setHubProfile(
          widget.hub!.id,
          provider: provider,
          account: label,
          group: group,
        );
      }
      for (final a in seats) {
        if (a['hub_seat'] != true) {
          await widget.client.setAccountGroup(
            widget.host,
            provider,
            '${a['account'] ?? ''}',
            group,
          );
        }
      }
      if (!mounted) return;
      final nextGroups = normalizeProfileGroups([..._profileGroups, group]);
      setState(() {
        _hubProfileGroups = nextGroups;
        _hubRaw = [
          for (final a in _hubRaw)
            if ('${a['provider']}' == provider &&
                _label(a).toLowerCase() == label.toLowerCase())
              {...a, 'group': group}
            else
              a,
        ];
        if (data != null) {
          final accts = [
            for (final a in (data!['accounts'] as List?) ?? const [])
              if (a is Map &&
                  '${a['provider']}' == provider &&
                  _label(a).toLowerCase() == label.toLowerCase())
                {...a, 'group': group}
              else
                a,
          ];
          data = {...data!, 'accounts': accts, 'profile_groups': nextGroups};
        }
      });
      await _load(quiet: true);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _pickProfileGroupFor(List<Map> seats, String title) async {
    final chosen = await showMoveProfileGroupSheet(
      context,
      profileName: title,
      currentGroup: _profileGroupOf(seats),
      groups: _profileGroups,
      onAddGroup: _addProfileGroup,
    );
    if (chosen != null && mounted) {
      await _moveProfileGroup(seats, chosen);
    }
  }

  /// The sign-ins grouped by account (seats of one account share its limits).
  List<List<Map>> get _groups {
    final groups = <String, List<Map>>{};
    for (final a in _accounts) {
      (groups['${a['provider']}/${_label(a).toLowerCase()}'] ??= []).add(a);
    }
    final out = groups.values.toList();
    for (final g in out) {
      g.sort(
        (x, y) =>
            ((x['seat'] as num?) ?? 1).compareTo((y['seat'] as num?) ?? 1),
      );
    }
    // Accounts with no quota left go last (stable, so the rest keep their order).
    final usable = [
      for (final g in out)
        if (!_usedUp(g)) g,
    ];
    out
      ..removeWhere((g) => usable.contains(g))
      ..insertAll(0, usable);
    final q = _query.trim().toLowerCase();
    bool matches(List<Map> g) =>
        q.isEmpty ||
        _profileGroupOf(g).toLowerCase().contains(q) ||
        g.any(
          (a) => [
            agentDisplayName('${a['provider']}'),
            '${a['provider']}',
            _label(a),
            '${a['account'] ?? ''}',
            '${a['lent_to'] ?? ''}',
            '${a['borrowed_from'] ?? ''}',
            '${(a['quota'] as Map?)?['plan'] ?? ''}',
          ].any((t) => t.toLowerCase().contains(q)),
        );
    return [
      for (final g in out)
        if (matches(g) &&
            switch (_filter) {
              'here' => g.any(_here),
              'other' => g.any(
                (a) =>
                    '${a['lent_to'] ?? ''}'.isNotEmpty ||
                    '${a['hold_state'] ?? ''}' == 'moving',
              ),
              'hub' => g.any((a) => a['hub_seat'] == true),
              _ => true,
            })
          g,
    ];
  }

  List<Widget> _accountsBody(AgentsPalette p, DateTime now, {int columns = 1}) {
    final groups = _groups;
    final profileGroups = _profileGroups;
    final bucketed = groupProfiles<List<Map>>(
      items: groups,
      groupOf: _profileGroupOf,
      groups: profileGroups,
      selectedGroup: _selectedProfileGroup,
    );
    final wide = columns > 1;
    final hPad = wide ? 24.0 : 16.0;
    final locationChips = SingleChildScrollView(
      scrollDirection: Axis.horizontal,
      padding: wide
          ? EdgeInsets.zero
          : EdgeInsets.fromLTRB(hPad, widget.embedded ? 0 : 8, 8, 4),
      child: Row(
        children: [
          for (final (id, label) in [
            ('all', 'All'),
            ('here', 'Here'),
            ('other', 'Other devices'),
            if (widget.hub != null) ('hub', 'On the Hub'),
          ])
            Padding(
              padding: const EdgeInsets.only(right: 6),
              child: ChoiceChip(
                key: ValueKey('agents-filter-$id'),
                label: Text(label),
                selected: _filter == id,
                showCheckmark: false,
                onSelected: (_) => setState(() => _filter = id),
              ),
            ),
        ],
      ),
    );
    return [
      // Refresh and ⋮ sit on the section line so the filters keep full width.
      if (widget.embedded)
        Padding(
          padding: EdgeInsets.symmetric(horizontal: wide ? 8 : 0),
          child: AgentsSectionHeader(
            label: 'Accounts and seats',
            trailing: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                // One switch for every card: it shows or hides all "other models" windows.
                if (hasOtherModelLimits(
                  _accounts.map((a) => a['quota'] as Map?),
                ))
                  const OtherModelLimitsToggle(),
                IconButton(
                  key: const ValueKey('agents-refresh'),
                  tooltip: 'Read the limits again',
                  icon: loading
                      ? const SizedBox.square(
                          dimension: 18,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Icon(Icons.refresh),
                  onPressed: loading
                      ? null
                      : () => unawaited(_load(refresh: true)),
                ),
                _overflow(),
              ],
            ),
          ),
        ),
      if (wide && _accounts.isNotEmpty)
        Padding(
          padding: EdgeInsets.fromLTRB(hPad, widget.embedded ? 0 : 8, hPad, 6),
          child: Row(
            children: [
              if (_accounts.length > 1) ...[
                SizedBox(
                  width: 280,
                  child: AgentsSearchField(
                    key: const ValueKey('agents-search'),
                    hint: 'Search agents and seats',
                    onChanged: (v) => setState(() => _query = v),
                  ),
                ),
                const SizedBox(width: 12),
              ],
              Expanded(child: locationChips),
            ],
          ),
        )
      else ...[
        if (_accounts.length > 1)
          Padding(
            padding: EdgeInsets.fromLTRB(
              hPad,
              widget.embedded ? 0 : 8,
              hPad,
              6,
            ),
            child: AgentsSearchField(
              key: const ValueKey('agents-search'),
              hint: 'Search agents and seats',
              onChanged: (v) => setState(() => _query = v),
            ),
          ),
        if (_accounts.isNotEmpty)
          Row(children: [Expanded(child: locationChips)]),
      ],
      if (_accounts.isNotEmpty)
        Padding(
          padding: const EdgeInsets.only(bottom: 4),
          child: ProfileGroupStrip(
            groups: profileGroups,
            selected: _selectedProfileGroup,
            onSelect: (g) => setState(() => _selectedProfileGroup = g),
            onAddGroup: () => unawaited(_addProfileGroup()),
            horizontalPadding: hPad,
            keyPrefix: 'agents-profile',
          ),
        ),
      if (widget.hub != null) _hubNote(p, now, horizontalPadding: hPad),
      if (data == null && error == null)
        const Padding(
          padding: EdgeInsets.all(24),
          child: Center(child: _LateSpinner()),
        ),
      for (final bucket in bucketed) ...[
        ProfileGroupSectionHeader(
          group: bucket.group,
          count: bucket.items.length,
          padding: EdgeInsets.fromLTRB(hPad, 10, hPad, 6),
        ),
        if (columns == 1)
          for (final g in bucket.items)
            Padding(
              padding: EdgeInsets.fromLTRB(hPad, 0, hPad, 8),
              child: _accountGroup(p, g, now),
            )
        else
          Padding(
            padding: EdgeInsets.symmetric(horizontal: hPad),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                for (var i = 0; i < bucket.items.length; i += columns)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 12),
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        for (var c = 0; c < columns; c++) ...[
                          if (c > 0) const SizedBox(width: 12),
                          Expanded(
                            child: i + c < bucket.items.length
                                ? _accountGroup(p, bucket.items[i + c], now)
                                : const SizedBox.shrink(),
                          ),
                        ],
                      ],
                    ),
                  ),
              ],
            ),
          ),
      ],
      if (_accounts.isNotEmpty && bucketed.isEmpty)
        Padding(
          padding: EdgeInsets.all(hPad),
          child: Text(
            _selectedProfileGroup != null && groups.isNotEmpty
                ? 'No accounts in $_selectedProfileGroup.'
                : switch (_filter) {
                    _ when _query.trim().isNotEmpty =>
                      'No agent matches "${_query.trim()}".',
                    'other' => 'No seat is on another device.',
                    'hub' => 'No seat is waiting on the Hub.',
                    _ =>
                      'No seat is on ${widget.host == null ? 'this device' : widget.hostName}.',
                  },
            style: TextStyle(color: p.muted),
          ),
        ),
      if (data != null && _accounts.isEmpty)
        Padding(
          padding: EdgeInsets.all(hPad),
          child: Text(
            _signinAgents.isEmpty
                ? _agentsNotInstalled.isEmpty
                      ? 'No agent with usage limits is installed on '
                            '${widget.host == null ? 'this device' : widget.hostName}.'
                      : '${_agentsNotInstalled.map(agentDisplayName).join(', ')} '
                            '${_agentsNotInstalled.length == 1 ? 'is' : 'are'} turned on, but Covey finds no program '
                            'called ${_agentsNotInstalled.join(' or ')} on this device. Install it, '
                            'then refresh.'
                : 'No profile is signed in yet. Tap Add profile to sign one in.',
            style: TextStyle(color: p.muted),
          ),
        ),
      if (data != null && !widget.settingsOnly) _addProfileButton(hPad),
    ];
  }

  /// One calm line on the Hub: it did not answer (the seats shown are as last read, the screen
  /// asks again by itself), or it holds nothing yet.
  Widget _hubNote(
    AgentsPalette p,
    DateTime now, {
    double horizontalPadding = 16,
  }) {
    final hub = widget.hub!;
    final raw = _hubRaw;
    final String? text;
    if (_hubError != null) {
      final at = _hubAt;
      text = at == null
          ? _hubError
          : '$_hubError (last read ${formatLastWorkedAgo(at.millisecondsSinceEpoch, now)})';
    } else if (_hubAt != null && raw.isEmpty) {
      text =
          '${hub.name} holds no seats yet. A seat you sign in on a device moves to it by itself.';
    } else {
      text = null;
    }
    if (text == null) return const SizedBox.shrink();
    return Padding(
      key: const ValueKey('hub-note'),
      padding: EdgeInsets.fromLTRB(horizontalPadding, 4, horizontalPadding, 4),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Icon(
            _hubError == null ? Icons.cloud_outlined : Icons.cloud_off_outlined,
            size: 16,
            color: p.muted,
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Text(text, style: TextStyle(fontSize: 12, color: p.muted)),
          ),
        ],
      ),
    );
  }

  String _expiry(Object? value) {
    if (value is! num || value <= 0) return 'at an unknown time';
    final utc = DateTime.fromMillisecondsSinceEpoch(
      value.toInt() * 1000,
      isUtc: true,
    );
    return '${utc.toIso8601String().substring(0, 16).replaceFirst('T', ' ')}Z';
  }

  /// One account: its shared limits and warm-up, and its seats on and off this device.
  Widget _accountGroup(AgentsPalette p, List<Map> seats, DateTime now) {
    final withLimits = _latestLimits(seats);
    final best =
        withLimits ?? seats.firstWhere(_here, orElse: () => seats.first);
    final provider = '${best['provider']}';
    final label = _label(best);
    final q = best['quota'] is Map ? best['quota'] as Map : const {};
    final limits = [
      for (final l in (q['limits'] as List?) ?? const [])
        if (l is Map) l,
    ];
    final k = '$provider/${best['account']}';
    final warmable = [
      for (final a in seats)
        if (a['can_warmup'] == true) a,
    ];
    final isHubWarmProfile =
        widget.hub != null &&
        const {'claude', 'codex', 'agy'}.contains(provider) &&
        seats.any(
          (a) =>
              (a['hub_seat'] == true || a['assigned'] == true) &&
              a['signed_out'] != true &&
              (a['quota'] as Map?)?['signin'] != true,
        );
    final warmSeat = warmable.firstWhere(
      (a) => (a['quota'] as Map?)?['signin'] != true,
      orElse: () => seats.firstWhere(
        (a) =>
            (a['hub_seat'] == true || a['assigned'] == true) &&
            a['signed_out'] != true &&
            (a['quota'] as Map?)?['signin'] != true,
        orElse: () => best,
      ),
    );
    final warmKey = '${warmSeat['provider']}/${warmSeat['account']}';
    final refreshable = [
      for (final a in seats)
        if (a['seatless'] != true &&
            a['signed_out'] != true &&
            ((a['hub_seat'] == true && (!hubSeatTaken(a) || _hubReadsHolder)) ||
                _here(a)))
          a,
    ];
    final refreshSeat = refreshable.isEmpty
        ? null
        : refreshable.firstWhere(_here, orElse: () => refreshable.first);
    final refreshKey = '$provider/${label.toLowerCase()}';
    // Only an account with a 5-hour window and a signed-in seat can be warmed up.
    final usedUp = _usedUp(seats);
    final has5h = limits.isEmpty
        ? isHubWarmProfile
        : limits.any((l) => '${l['window']}'.startsWith('5h'));
    final canWarm =
        (warmable.any((a) => (a['quota'] as Map?)?['signin'] != true) ||
            isHubWarmProfile) &&
        has5h;
    int most(String key) => seats.fold(
      0,
      (m, a) =>
          ((a[key] as num?)?.toInt() ?? 0) > m ? (a[key] as num).toInt() : m,
    );
    final warmUntil = most('warmup_until');
    final lastWarm = most('last_warmup');
    final warmBy = seats
        .map((a) => '${a['warmup_by'] ?? ''}')
        .firstWhere((e) => e.isNotEmpty, orElse: () => '');
    final warmError = seats
        .map((a) => '${a['warmup_error'] ?? ''}')
        .firstWhere((e) => e.isNotEmpty, orElse: () => '');
    final title =
        '${agentDisplayName(provider)}${label == 'Default' && seats.length == 1 ? '' : ' · $label'}';
    final canAddSeat =
        kSigninAgentIds.contains(provider) &&
        // The owner said this profile gets no more seats (profile options).
        !seats.any((a) => a['no_more_seats'] == true) &&
        !seats.every(
          (a) =>
              a['seatless'] == true ||
              (a['signed_out'] == true && '${a['account'] ?? ''}'.isEmpty),
        );
    return KeyedSubtree(
      key: ValueKey('account-$provider-${label.toLowerCase()}'),
      child: _dimIf(
        usedUp,
        GestureDetector(
          onLongPress: () => unawaited(_pickProfileGroupFor(seats, title)),
          onSecondaryTapUp: (_) =>
              unawaited(_pickProfileGroupFor(seats, title)),
          child: AgentsCard(
            padding: const EdgeInsets.fromLTRB(12, 6, 6, 8),
            child: Material(
              type: MaterialType.transparency,
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Row(
                    children: [
                      ProviderMark(providerId: provider, size: 22),
                      const SizedBox(width: 10),
                      Expanded(
                        child: Text(
                          title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontWeight: FontWeight.w600,
                            color: p.foreground,
                          ),
                        ),
                      ),
                      if ('${q['plan'] ?? ''}'.isNotEmpty)
                        AgentsPill(label: '${q['plan']}', color: p.muted),
                      if (refreshSeat != null)
                        IconButton(
                          key: ValueKey('refresh-limits-$refreshKey'),
                          tooltip: 'Refresh limits',
                          visualDensity: VisualDensity.compact,
                          icon: _limitsSpinner.contains(refreshKey)
                              ? const SizedBox.square(
                                  dimension: 16,
                                  child: CircularProgressIndicator(
                                    strokeWidth: 2,
                                  ),
                                )
                              : const Icon(Icons.refresh, size: 20),
                          onPressed: _refreshingLimits.contains(refreshKey)
                              ? null
                              : () => unawaited(
                                  _refreshProfileLimits(
                                    refreshKey,
                                    refreshSeat,
                                  ),
                                ),
                        ),
                      // No quota left: a ping would only fail until the limit resets.
                      if (canWarm && !usedUp)
                        IconButton(
                          key: ValueKey('warm-now-$k'),
                          tooltip: 'Start the 5-hour window now',
                          visualDensity: VisualDensity.compact,
                          icon: warming.contains(warmKey)
                              ? const SizedBox.square(
                                  dimension: 16,
                                  child: CircularProgressIndicator(
                                    strokeWidth: 2,
                                  ),
                                )
                              : const Icon(
                                  Icons.local_fire_department_outlined,
                                  size: 20,
                                ),
                          onPressed: warming.contains(warmKey)
                              ? null
                              : () => unawaited(
                                  _warmup(
                                    warmSeat,
                                    viaHub: isHubWarmProfile,
                                    profileAccount: label,
                                  ),
                                ),
                        ),
                      IconButton(
                        key: ValueKey('account-options-$k'),
                        tooltip: 'Profile options',
                        visualDensity: VisualDensity.compact,
                        icon: const Icon(Icons.tune, size: 20),
                        onPressed: () => unawaited(
                          _accountOptions(
                            k: k,
                            seats: seats,
                            warmable: warmable,
                            canWarm: canWarm,
                            isHubWarmProfile: isHubWarmProfile,
                            profileAccount: label,
                            provider: provider,
                            title: title,
                            lastWarm: lastWarm,
                            warmUntil: warmUntil,
                            warmBy: warmBy,
                            warmError: warmError,
                          ),
                        ),
                      ),
                    ],
                  ),
                  if (limits.isNotEmpty) ...[
                    const SizedBox(height: 6),
                    ProfileLimitsWrap(
                      quota: q.cast<String, dynamic>(),
                      now: now,
                    ),
                  ],
                  if (best['hub_seat'] == true || q['reported_by_name'] != null)
                    Builder(
                      builder: (_) {
                        final readLine = quotaReadLine(
                          best['quota'] as Map?,
                          now,
                          always: true,
                        );
                        final accessExp =
                            (best['access_expires_at'] as num?)?.toInt() ?? 0;
                        final refreshExp =
                            (best['refresh_expires_at'] as num?)?.toInt() ?? 0;
                        final tokenExp = !seats.any(_here)
                            ? (accessExp > 0
                                  ? 'token expires ${_expiry(accessExp)}'
                                  : refreshExp > 0
                                  ? 'refresh expires ${_expiry(refreshExp)}'
                                  : null)
                            : null;
                        final line = [?readLine, ?tokenExp].join(' · ');
                        return line.isEmpty
                            ? const SizedBox.shrink()
                            : Padding(
                                padding: const EdgeInsets.only(top: 4),
                                child: Text(
                                  key: ValueKey('hub-read-$k'),
                                  line,
                                  maxLines: 2,
                                  overflow: TextOverflow.ellipsis,
                                  style: TextStyle(
                                    fontSize: 11,
                                    color: q['stale'] == true
                                        ? p.warning
                                        : p.muted,
                                  ),
                                ),
                              );
                      },
                    ),
                  if (q['signin'] == true)
                    SigninNeeded(
                      key: ValueKey('account-signin-$k'),
                      detail: '${q['error']}',
                      onSignIn: () => unawaited(
                        _agyLogin(
                          provider: provider,
                          again:
                              widget.hub != null &&
                                  '${best['account'] ?? ''}'.isEmpty
                              ? null
                              : '${best['account'] ?? ''}',
                        ),
                      ),
                    )
                  else if ('${q['error'] ?? ''}'.isNotEmpty && _here(best))
                    Text(
                      '${q['error']}',
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12, color: p.warning),
                    ),
                  if (warmError.isNotEmpty)
                    Text(
                      'Warm-up failed: $warmError',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11, color: p.warning),
                    ),
                  const SizedBox(height: 4),
                  Row(
                    children: [
                      Expanded(
                        child: SingleChildScrollView(
                          scrollDirection: Axis.horizontal,
                          child: Row(
                            children: [
                              for (final a in seats)
                                Padding(
                                  padding: const EdgeInsets.only(right: 6),
                                  child: _seatChip(p, a),
                                ),
                            ],
                          ),
                        ),
                      ),
                      if (canAddSeat)
                        ActionChip(
                          visualDensity: VisualDensity.compact,
                          labelPadding: const EdgeInsets.symmetric(
                            horizontal: 4,
                          ),
                          key: ValueKey(
                            'add-seat-$provider-${label.toLowerCase()}',
                          ),
                          avatar: const Icon(Icons.add, size: 16),
                          label: const Text('Seat'),
                          tooltip: 'Sign in to this account again: another seat with the same limits',
                          onPressed: () => unawaited(_addSeat(best)),
                        ),
                    ],
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }

  /// Where one seat is: here (and the terminal's), owned by or moving to another device.
  String _seatPlace(Map a) {
    final to = '${a['lent_to'] ?? ''}';
    final from = '${a['borrowed_from'] ?? ''}';
    return switch ('${a['hold_state'] ?? ''}') {
      'lent' => '→ $to',
      'moving' => '→ $to…',
      'pending' => 'from $from…',
      'returning' => '→ $from…',
      'borrowed' => a['assigned'] == true ? 'here' : 'from $from',
      _ when to.isNotEmpty => '→ $to',
      _ => 'here',
    };
  }

  /// A Hub seat: one tap makes this device its owner; one a chat uses elsewhere opens its card.
  Widget _hubSeatChip(AgentsPalette p, Map a) {
    final key = '${a['provider']}/${hubSeatName(a)}';
    final taking = _taking.contains(key);
    final free = hubSeatOwnable(a);
    final many = ((a['seats'] as num?)?.toInt() ?? 1) > 1;
    final broken =
        a['signed_out'] == true || (a['quota'] as Map?)?['signin'] == true;
    final owner = '${a['lent_to'] ?? ''}'.isEmpty
        ? 'another device'
        : '${a['lent_to']}';
    final kept = a['in_chat'] == true ? 'in a chat on $owner' : 'on $owner';
    return InputChip(
      key: ValueKey('seat-${a['provider']}-${a['account']}'),
      visualDensity: VisualDensity.compact,
      labelPadding: const EdgeInsets.symmetric(horizontal: 4),
      // One tap owns a free seat, so its card (Delete seat) opens from the chip's own button.
      deleteIcon: Icon(
        Icons.more_vert,
        key: ValueKey('seat-more-${a['provider']}-${a['account']}'),
        size: 16,
      ),
      deleteButtonTooltipMessage: 'Seat options',
      onDeleted: free && !taking ? () => unawaited(_seatSheet(a)) : null,
      avatar: taking
          ? const SizedBox.square(
              dimension: 14,
              child: CircularProgressIndicator(strokeWidth: 2),
            )
          : Icon(
              broken
                  ? Icons.error_outline
                  : free
                  ? Icons.download_outlined
                  : Icons.lock_outline,
              size: 16,
              color: broken ? p.warning : (free ? p.primary : p.muted),
            ),
      label: Text(
        '${many && !broken ? '#${a['seat'] ?? 1} ' : ''}${taking
            ? 'Taking…'
            : broken
            ? 'Signed out'
            : free
            ? 'Own here'
            : kept}',
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
      ),
      tooltip: free ? 'Make this device the seat\'s owner' : 'Stays $kept',
      onPressed: taking
          ? null
          : free
          ? () => unawaited(_accountAction(a, 'assign-here'))
          : () => unawaited(_seatSheet(a)),
    );
  }

  Widget _seatChip(AgentsPalette p, Map a) {
    if (a['hub_seat'] == true) return _hubSeatChip(p, a);
    final q = a['quota'] is Map ? a['quota'] as Map : const {};
    final broken = q['signin'] == true || a['signed_out'] == true;
    if (a['seatless'] == true) {
      // An API key or token plan: no limits to read and nothing that can move.
      return ActionChip(
        key: ValueKey('seat-${a['provider']}-${a['account']}'),
        visualDensity: VisualDensity.compact,
        labelPadding: const EdgeInsets.symmetric(horizontal: 4),
        avatar: Icon(Icons.vpn_key_outlined, size: 16, color: p.muted),
        label: const Text('API key · no seat'),
        tooltip:
            'Covey cannot read limits for an API key or token plan, so it '
            'cannot tell whether the plan is still active',
        onPressed: null,
      );
    }
    return ActionChip(
      key: ValueKey('seat-${a['provider']}-${a['account']}'),
      visualDensity: VisualDensity.compact,
      labelPadding: const EdgeInsets.symmetric(horizontal: 4),
      avatar: Icon(
        broken
            ? Icons.error_outline
            : a['active'] == true
            ? Icons.terminal
            : _here(a)
            ? Icons.check_circle_outline
            : Icons.swap_horiz,
        size: 16,
        color: broken ? p.warning : (_here(a) ? p.primary : p.muted),
      ),
      // A signed-out sign-in is no seat: no number until it signs in again.
      label: Text(
        broken || a['seat'] == 0
            ? 'Signed out'
            : '#${a['seat'] ?? 1} ${_seatPlace(a)}',
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
      ),
      tooltip: a['active'] == true ? 'New terminals use this seat' : null,
      onPressed: () => unawaited(_seatSheet(a)),
    );
  }

  bool get _canMove =>
      widget.host == null && widget.peers.any((h) => h.id != null);

  /// One seat's actions: only the ones that apply to where it is now.
  Future<void> _seatSheet(Map a) async {
    final p = AgentsPalette.of(context);
    final movable = const [
      'claude',
      'codex',
      'qwen',
      'agy',
    ].contains('${a['provider']}');
    final hold = '${a['hold_state'] ?? ''}';
    final lentTo = '${a['lent_to'] ?? ''}';
    final hubSeat = a['hub_seat'] == true;
    final assigned = a['assigned'] == true;
    final assignable = a['assignable'] == true;
    final owner = lentTo.isEmpty ? 'another device' : lentTo;
    // A signed-out seat held from the Hub is signed in as a new seat that takes its place.
    final replaceable =
        widget.host == null &&
        hold == 'borrowed' &&
        a['signed_out'] == true &&
        kSigninAgentIds.contains('${a['provider']}');
    final actions = <(String, IconData, String)>[
      if (hubSeat && hubSeatOwnable(a))
        ('assign-here', Icons.download_outlined, 'Own on this device'),
      if (!hubSeat) ...[
        if (a['can_terminal'] == true &&
            a['active'] != true &&
            a['signed_out'] != true &&
            !isTargetLentOut(a))
          ('terminal', Icons.terminal, 'Use in new terminals'),
        if (_canMove &&
            movable &&
            a['covey'] == true &&
            hold.isEmpty &&
            lentTo.isEmpty)
          ('move', Icons.drive_file_move_outline, 'Move to another device…'),
        // Moves run on the seat's owner: only for this device's seats.
        if (widget.host == null && hold == 'moving')
          ('cancel-move', Icons.undo, 'Cancel move'),
        // A seat an older device still holds the pre-ownership way: hand it back.
        if (!assigned &&
            widget.host == null &&
            ['pending', 'borrowed', 'returning'].contains(hold))
          (
            'return',
            Icons.keyboard_return,
            'Release to ${a['borrowed_from'] ?? 'its owner'}',
          ),
        if (a['covey'] == true && hold != 'lent' && hold != 'moving' ||
            replaceable)
          ('again', Icons.login, 'Sign in again'),
      ],
      if (_canDeleteSeat(a)) ('delete', Icons.delete_outline, 'Delete seat'),
    ];
    final detail = [
      if (hubSeat) ...[
        'On ${a['hub_name']}',
        if (a['in_chat'] == true)
          'A chat on $owner uses it, so it stays there until that chat is done'
        else if (hubSeatTaken(a))
          assignable
              ? 'Owned by $owner; this device can own it while $owner is not using it'
              : 'Owned by $owner',
        ?quotaReadLine(a['quota'] as Map?, DateTime.now(), always: true),
      ],
      if (hold == 'lent') 'Owned by $owner',
      if (hold == 'moving') 'Moving to $owner; not used here meanwhile',
      if (hold == 'borrowed')
        assigned
            ? 'Owned here (updated tokens sync to ${a['borrowed_from'] ?? 'the Hub'})'
            : 'Held from ${a['borrowed_from']}',
      if (hold == 'pending') 'Arriving from ${a['borrowed_from']}',
      if (hold == 'returning') 'Releasing to ${a['borrowed_from']}',
      if (hubSeat || ['borrowed', 'returning', 'lent'].contains(hold)) ...[
        if ((a['access_expires_at'] as num? ?? 0) > 0)
          'Access token expires ${_expiry(a['access_expires_at'])}',
        if ((a['refresh_expires_at'] as num? ?? 0) > 0)
          'Refresh token expires ${_expiry(a['refresh_expires_at'])}',
      ],
      if (!hubSeat && '${a['account']}'.isNotEmpty && hold.isEmpty)
        'Sign-in name: ${a['account']}',
    ];
    final pick = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (context) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          children: [
            ListTile(
              leading: ProviderMark(providerId: '${a['provider']}', size: 22),
              title: Text(
                '${agentDisplayName('${a['provider']}')} · ${_label(a)} · seat #${a['seat'] ?? 1}',
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
              subtitle: detail.isEmpty
                  ? null
                  : Text(
                      detail.join('\n'),
                      style: TextStyle(fontSize: 12, color: p.muted),
                    ),
            ),
            for (final (id, icon, text) in actions)
              ListTile(
                key: ValueKey('seat-action-$id'),
                leading: Icon(
                  icon,
                  color: id == 'delete'
                      ? Theme.of(context).colorScheme.error
                      : null,
                ),
                title: Text(
                  text,
                  style: id == 'delete'
                      ? TextStyle(color: Theme.of(context).colorScheme.error)
                      : null,
                ),
                onTap: () => Navigator.pop(context, id),
              ),
          ],
        ),
      ),
    );
    if (pick != null && mounted) await _accountAction(a, pick);
  }

  /// Chooses one of the paired devices for a seat.
  Future<ChatHost?> _pickDevice(String title, {String? except}) =>
      showDialog<ChatHost>(
        context: context,
        builder: (context) => SimpleDialog(
          title: Text(title),
          children: [
            for (final h in widget.peers)
              if (h.id != null && h.id != except)
                SimpleDialogOption(
                  key: ValueKey('seat-device-${h.id}'),
                  onPressed: () => Navigator.pop(context, h),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(vertical: 6),
                    child: Text(
                      h.name,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                ),
          ],
        ),
      );

  /// Signs in another seat of [a]'s account; answers whether it was signed in.
  Future<bool> _addSeat(Map a) async {
    final provider = '${a['provider']}';
    final label = _label(a);
    final added = await showSigninDialog(
      context,
      client: widget.client,
      host: widget.host,
      provider: provider,
      seatOf: label == 'Default' ? '${a['account'] ?? ''}' : label,
      seatLabel: label,
    );
    if (added == null || !mounted) return false;
    await _load(refresh: true);
    return true;
  }

  Future<void> _setPrefs(List<Map> seats, String key, bool value) async {
    final s = _settings;
    final accts = Map<String, dynamic>.from(s['accounts'] as Map? ?? const {});
    for (final a in seats) {
      final k = '${a['provider']}/${a['account']}';
      final pref = Map<String, dynamic>.from(accts[k] as Map? ?? const {});
      pref[key] = value;
      accts[k] = pref;
    }
    s['accounts'] = accts;
    await _save(s);
  }

  /// An account's warm-up and alert switches, off the card so the card stays one glance.
  Future<void> _accountOptions({
    required String k,
    required List<Map> seats,
    required List<Map> warmable,
    required bool canWarm,
    required bool isHubWarmProfile,
    required String profileAccount,
    required String provider,
    required String title,
    required int lastWarm,
    required int warmUntil,
    required String warmBy,
    required String warmError,
  }) => showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (context) => StatefulBuilder(
      builder: (context, setSheet) {
        final now = DateTime.now();
        final current = {
          for (final a in _accounts) '${a['provider']}/${a['account']}': a,
        };
        Map fresh(Map a) => current['${a['provider']}/${a['account']}'] ?? a;
        Future<void> set(List<Map> list, String key, bool v) async {
          await _setPrefs(list, key, v);
          setSheet(() {});
        }

        Future<void> setHubWarmup(bool v) async {
          try {
            await widget.client.setHubProfile(
              widget.hub?.id,
              provider: provider,
              account: profileAccount,
              warmup: v,
            );
            await Future.wait([_load(), _loadHub()]);
          } catch (e) {
            if (mounted) setState(() => error = agentsErrorText(e));
          }
          setSheet(() {});
        }

        String compactSaid(Map seat) {
          final n = (fresh(seat)['compact_tokens'] as num?)?.toInt() ?? 0;
          return n > 0
              ? '${chatTokens(n)} in this device\'s chats'
              : 'The agent\'s own size';
        }

        final hubWarmOn =
            seats.any((a) => fresh(a)['hub_warmup'] == true) ||
            (!seats.any((a) => fresh(a).containsKey('hub_warmup')) &&
                isHubWarmProfile);

        return SafeArea(
          child: ListView(
            shrinkWrap: true,
            children: [
              ListTile(
                leading: ProviderMark(providerId: provider, size: 22),
                title: Text(
                  title,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
              ),
              ListTile(
                key: ValueKey('profile-group-$k'),
                leading: const Icon(Icons.workspaces_outlined),
                title: const Text('Profile group'),
                subtitle: Text(
                  _profileGroupOf([for (final a in seats) fresh(a)]),
                ),
                trailing: const Icon(Icons.chevron_right),
                onTap: () async {
                  final chosen = await showMoveProfileGroupSheet(
                    context,
                    profileName: title,
                    currentGroup: _profileGroupOf([
                      for (final a in seats) fresh(a),
                    ]),
                    groups: _profileGroups,
                    onAddGroup: _addProfileGroup,
                  );
                  if (chosen != null && mounted) {
                    await _moveProfileGroup(seats, chosen);
                    setSheet(() {});
                  }
                },
              ),
              if (kCompactSizeAgents.contains(provider))
                ListTile(
                  key: ValueKey('compact-size-$k'),
                  leading: const Icon(Icons.compress),
                  title: const Text('Auto-compact size'),
                  subtitle: Text(compactSaid(seats.first)),
                  trailing: const Icon(Icons.chevron_right),
                  onTap: () async {
                    await showCompactSize(
                      context,
                      client: widget.client,
                      host: widget.host,
                      provider: provider,
                      account: '${seats.first['account'] ?? ''}',
                      profile: title,
                    );
                    await _load();
                    setSheet(() {});
                  },
                ),
              if (canWarm)
                SwitchListTile(
                  key: ValueKey('warmup-$k'),
                  value: isHubWarmProfile
                      ? hubWarmOn
                      : warmable.any((a) => fresh(a)['warmup'] == true) &&
                            data?['warmups_enabled'] == true,
                  onChanged: isHubWarmProfile
                      ? (v) => unawaited(setHubWarmup(v))
                      : data?['warmups_enabled'] == true
                      ? (v) => unawaited(set(warmable, 'warmup', v))
                      : null,
                  title: const Text('Start the 5-hour window when it is free'),
                  subtitle: Text(
                    [
                      if (isHubWarmProfile)
                        'Hub picks one online device to send a single ping for this whole profile'
                      else
                        'One tiny prompt for the whole account, from one of your own devices',
                      if (lastWarm > 0)
                        'last ping ${_hm(lastWarm)}${warmBy.isNotEmpty ? ' by $warmBy' : ''}',
                      if (warmUntil * 1000 > now.millisecondsSinceEpoch)
                        'window until ${_hm(warmUntil)}',
                      if (warmError.isNotEmpty) 'failed: $warmError',
                    ].join(' · '),
                  ),
                ),
              if (provider != 'qwen')
                SwitchListTile(
                  key: ValueKey('alerts-$k'),
                  value: seats.any((a) => fresh(a)['alerts'] == true),
                  onChanged: (v) => unawaited(set(seats, 'alerts', v)),
                  title: const Text('Notify when a window is full again'),
                  subtitle: const Text(
                    'Including early or free resets of the 5-hour and weekly limits.',
                  ),
                ),
              if (kSigninAgentIds.contains(provider))
                SwitchListTile(
                  key: ValueKey('more-seats-$k'),
                  value: !seats.any((a) => fresh(a)['no_more_seats'] == true),
                  onChanged: (v) => unawaited(set(seats, 'more_seats', v)),
                  title: const Text('More seats later'),
                  subtitle: const Text(
                    'Off when this profile\'s plan allows no more sign-ins: + Seat is hidden.',
                  ),
                ),
              if (profileAccount != 'Default' &&
                  const {'claude', 'codex', 'agy', 'qwen'}.contains(provider))
                ListTile(
                  key: ValueKey('profile-delete-$k'),
                  leading: Icon(
                    Icons.delete_outline,
                    color: Theme.of(context).colorScheme.error,
                  ),
                  title: Text(
                    'Delete profile everywhere',
                    style: TextStyle(
                      color: Theme.of(context).colorScheme.error,
                    ),
                  ),
                  onTap: () async {
                    Navigator.pop(context);
                    await _deleteProfile(provider, profileAccount, title);
                  },
                ),
            ],
          ),
        );
      },
    ),
  );

  /// Deletes a profile on every device after the owner confirms exactly what goes.
  Future<void> _deleteProfile(
    String provider,
    String account,
    String title,
  ) async {
    final hub = widget.hub;
    final ok = await showCoveyConfirm(
      context,
      title: 'Delete $title?',
      message:
          'This signs $title out and removes all its seats from this device'
          '${hub == null ? '' : ', ${hub.name}'} and every other device. Devices '
          'that are offline remove it when they next connect. Its chats stay. '
          'Signing in again adds it back as a new profile.',
      confirmLabel: 'Delete everywhere',
      destructive: true,
      confirmKey: const ValueKey('profile-delete-confirm'),
    );
    if (!ok || !mounted) return;
    try {
      final r = await widget.client.deleteProfile(
        widget.host,
        provider,
        account,
      );
      if (!mounted) return;
      if (r.hubPending) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          SnackBar(
            duration: const Duration(seconds: 4),
            content: Text(
              'Deleted here. ${r.hub.isEmpty ? 'The Hub' : r.hub} removes it '
              'everywhere when it can be reached.',
            ),
          ),
        );
      }
      await Future.wait([_load(refresh: true), _loadHub()]);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }
}

/// What failed when another device's agents could not be read, and what to do, in plain
/// words (no codes or device IDs).
String hostAgentsErrorText(String hostName, Object error) {
  final code = error is ChatError ? error.code : '';
  return switch (code) {
    'ssh_approval_required' =>
      '$hostName does not share its agents with this device. On $hostName, open Devices, '
          'select this device and turn on Terminal and commands.',
    'peer_unreachable' || 'timeout' =>
      '$hostName cannot be reached right now. Check that it is on and Covey is running '
          'there, then refresh.',
    'chat_unavailable' || 'not_found' =>
      'Covey on $hostName is too old to show its agents. Update Covey there.',
    'agent_down' => error.toString(),
    _ => 'Could not read the agents on $hostName: ${agentsErrorText(error)}',
  };
}

/// A progress ring that appears only when loading takes longer than about 300 ms.
class _LateSpinner extends StatefulWidget {
  const _LateSpinner();

  @override
  State<_LateSpinner> createState() => _LateSpinnerState();
}

class _LateSpinnerState extends State<_LateSpinner> {
  Timer? _timer;
  bool _show = false;

  @override
  void initState() {
    super.initState();
    _timer = Timer(const Duration(milliseconds: 300), () {
      if (mounted) setState(() => _show = true);
    });
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => SizedBox.square(
    dimension: 22,
    child: _show ? const CircularProgressIndicator(strokeWidth: 2) : null,
  );
}

String _hm(int unixSeconds) {
  final t = DateTime.fromMillisecondsSinceEpoch(unixSeconds * 1000).toUtc();
  String two(int n) => n.toString().padLeft(2, '0');
  return '${two(t.hour)}:${two(t.minute)}Z';
}

/// Signs an account in through Covey: a name, then the sign-in page and its code (Antigravity,
/// Claude Code), or the page and a one-time code it asks for or shows (Codex, Qwen Code).
/// A sign-in that stopped working: "Signed out" and a Sign in button instead of the CLI's error
/// (the error stays in the tooltip).
class SigninNeeded extends StatelessWidget {
  const SigninNeeded({
    super.key,
    required this.onSignIn,
    this.detail = '',
    this.dense = false,
  });

  final VoidCallback onSignIn;
  final String detail;

  /// One small line for the limits lists.
  final bool dense;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final button = dense
        ? TextButton(
            style: TextButton.styleFrom(
              visualDensity: VisualDensity.compact,
              padding: const EdgeInsets.symmetric(horizontal: 8),
              minimumSize: const Size(0, 26),
              tapTargetSize: MaterialTapTargetSize.shrinkWrap,
              textStyle: const TextStyle(
                fontSize: 12,
                fontWeight: FontWeight.w600,
              ),
            ),
            onPressed: onSignIn,
            child: const Text('Sign in'),
          )
        : FilledButton.tonalIcon(
            style: FilledButton.styleFrom(visualDensity: VisualDensity.compact),
            onPressed: onSignIn,
            icon: const Icon(Icons.login, size: 16),
            label: const Text('Sign in'),
          );
    final note = Tooltip(
      message: detail.isEmpty ? 'The sign-in expired or was revoked' : detail,
      triggerMode: TooltipTriggerMode.tap,
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(
            Icons.lock_clock_outlined,
            size: dense ? 13 : 15,
            color: p.warning,
          ),
          const SizedBox(width: 4),
          Text(
            'Signed out',
            style: TextStyle(fontSize: dense ? 11 : 12, color: p.warning),
          ),
        ],
      ),
    );
    if (dense) {
      return Row(mainAxisSize: MainAxisSize.min, children: [note, button]);
    }
    return Row(children: [note, const Spacer(), button]);
  }
}

/// Signs an account in (or, with [again], an existing sign-in anew; an empty [again] is the
/// device's own Claude Code, Codex or Qwen Code sign-in). Returns the account's name once it is signed in.
Future<String?> showSigninDialog(
  BuildContext context, {
  required ChatClient client,
  required String? host,
  required String provider,
  String? again,
  String? seatOf,
  String? seatLabel,
}) => showDialog<String>(
  context: context,
  barrierDismissible: false,
  builder: (context) => SigninDialog(
    client: client,
    host: host,
    provider: provider,
    agentName: agentDisplayName(provider),
    again: again,
    seatOf: seatOf,
    seatLabel: seatLabel,
  ),
);

/// The sign-in steps: a name, the page to open, and the code it shows.
class SigninDialog extends StatefulWidget {
  const SigninDialog({
    super.key,
    required this.client,
    required this.host,
    this.provider = 'agy',
    this.agentName = 'Antigravity',
    this.again,
    this.seatOf,
    this.seatLabel,
  });

  final ChatClient client;
  final String? host;
  final String provider;
  final String agentName;

  /// Signs in another seat of the account this sign-in belongs to (no name to type).
  final String? seatOf;
  final String? seatLabel;

  /// An existing sign-in to sign in anew (its token expired or was revoked).
  final String? again;

  @override
  State<SigninDialog> createState() => _SigninDialogState();
}

class _SigninDialogState extends State<SigninDialog> {
  late final name = TextEditingController(text: widget.again ?? '');
  final code = TextEditingController();
  Map<String, dynamic>? login;
  String? error;
  bool busy = false;

  @override
  void dispose() {
    name.dispose();
    code.dispose();
    super.dispose();
  }

  Future<void> _start() async {
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final l = await widget.client.startAgyLogin(
        widget.host,
        name.text.trim(),
        provider: widget.provider,
        again: widget.again != null,
        seatOf: widget.seatOf,
      );
      if (mounted) setState(() => login = l);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  Future<void> _finish() async {
    final l = login!;
    setState(() {
      busy = true;
      error = null;
    });
    try {
      await widget.client.finishAgyLogin(
        widget.host,
        '${l['id']}',
        code.text.trim(),
      );
      if (mounted) Navigator.pop(context, '${l['account']}');
    } catch (e) {
      // The CLI exits after a wrong code: start again from the name.
      if (mounted) {
        setState(() {
          error = agentsErrorText(e);
          login = null;
          code.clear();
        });
      }
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  void _cancel() {
    final l = login;
    if (l != null) {
      unawaited(
        widget.client
            .cancelAgyLogin(widget.host, '${l['id']}')
            .catchError((_) {}),
      );
    }
    Navigator.pop(context);
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final l = login;
    final url = '${l?['url'] ?? ''}';
    final deviceCode = '${l?['code'] ?? ''}';
    final needsCode = l?['needs_code'] != false;
    return AlertDialog(
      title: Text(
        widget.seatOf != null
            ? 'New seat: ${widget.agentName} · ${widget.seatLabel ?? widget.seatOf}'
            : widget.again == null
            ? 'Sign in to ${widget.agentName}'
            : widget.again!.isEmpty
            ? 'Sign in again: ${widget.agentName}'
            : 'Sign in again: ${widget.agentName} · ${widget.again}',
      ),
      content: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (l == null && widget.seatOf != null) ...[
              Text(
                'Sign in to the same ${widget.agentName} account again. The new seat has its '
                'own sign-in but shares this account\'s limits, so another device can own one '
                'seat while you keep using another here.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ] else if (l == null && widget.again == '') ...[
              Text(
                'This device\'s own ${widget.agentName} sign-in, the one terminals use. '
                'Its old sign-in has expired or was revoked.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ] else if (l == null) ...[
              Text(
                widget.provider == 'agy'
                    ? 'Covey keeps this sign-in in the account\'s own keyring, so it runs beside '
                          'your other Antigravity accounts.'
                    : 'Covey keeps only this account\'s credentials apart; it shares this '
                          'device\'s instructions, MCP servers, skills and memories.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
              TextField(
                key: const ValueKey('agy-login-name'),
                controller: name,
                autofocus: true,
                enabled: !busy && widget.again == null,
                decoration: const InputDecoration(
                  labelText: 'Name',
                  hintText: 'work',
                ),
                onSubmitted: (_) => busy ? null : unawaited(_start()),
              ),
            ] else ...[
              Text(
                widget.provider == 'agy'
                    ? '1. Open this page in a browser and sign in with the Google account:'
                    : '1. Open this page in a browser and sign in:',
                style: TextStyle(fontSize: 13, color: p.foreground),
              ),
              const SizedBox(height: 6),
              SelectableText(
                url,
                key: const ValueKey('agy-login-url'),
                maxLines: 3,
                style: TextStyle(fontSize: 12, color: p.primary),
              ),
              Align(
                alignment: Alignment.centerLeft,
                child: TextButton.icon(
                  onPressed: () {
                    unawaited(Clipboard.setData(ClipboardData(text: url)));
                    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
                      const SnackBar(content: Text('Sign-in page copied')),
                    );
                  },
                  icon: const Icon(Icons.copy, size: 16),
                  label: const Text('Copy'),
                ),
              ),
              if (needsCode) ...[
                Text(
                  '2. Paste the code the page shows (or the whole address it ends on):',
                  style: TextStyle(fontSize: 13, color: p.foreground),
                ),
                TextField(
                  key: const ValueKey('agy-login-code'),
                  controller: code,
                  autofocus: true,
                  enabled: !busy,
                  decoration: const InputDecoration(labelText: 'Code'),
                  onSubmitted: (_) => busy ? null : unawaited(_finish()),
                ),
              ] else ...[
                Text(
                  widget.provider == 'qwen'
                      ? '2. Allow the sign-in there if the page shows this code, then come back:'
                      : '2. Enter this one-time code there, then come back:',
                  style: TextStyle(fontSize: 13, color: p.foreground),
                ),
                const SizedBox(height: 6),
                SelectableText(
                  deviceCode,
                  key: const ValueKey('signin-device-code'),
                  style: TextStyle(
                    fontSize: 22,
                    fontWeight: FontWeight.w600,
                    letterSpacing: 2,
                    color: p.foreground,
                  ),
                ),
              ],
            ],
            if (error != null)
              Padding(
                padding: const EdgeInsets.only(top: 10),
                child: Text(error!, style: TextStyle(color: p.danger)),
              ),
          ],
        ),
      ),
      actions: [
        TextButton(onPressed: _cancel, child: const Text('Cancel')),
        FilledButton(
          key: const ValueKey('agy-login-next'),
          onPressed: busy
              ? null
              : () => unawaited(l == null ? _start() : _finish()),
          child: busy
              ? const SizedBox.square(
                  dimension: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : Text(
                  l == null
                      ? 'Next'
                      : needsCode
                      ? 'Sign in'
                      : 'I have signed in',
                ),
        ),
      ],
    );
  }
}
