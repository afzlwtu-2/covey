// A chat's settings sheets: CPU (default or least), Loop (message after each turn, done signal, how Covey calls you), On errors (retries and the alert when they run out), Usage (limit windows and context) and Context (instruction files and MCP servers with their tools).

import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../../core/formatters.dart' show formatBytesHuman, shortPath;
import '../../core/ui_helpers.dart' show EnterSubmitField, showCoveyConfirm;
import 'agent_tiles.dart'
    show
        ModelLists,
        TargetModelChips,
        explicitProfileParts,
        isTargetLentOut,
        ownsKnownModels,
        showTargetModelPicker,
        targetChoiceKey,
        targetLentTo,
        targetModelChoiceLabel,
        targetWithModelPayload;
import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_limits_panel.dart'
    show
        LimitDetailBar,
        OtherModelLimitsToggle,
        hasOtherModelLimits,
        ProfileGroupSectionHeader,
        ProfileGroupStrip,
        ProfileLimitTile,
        findProfileQuota,
        groupProfiles,
        quotaUsedUp,
        usableFirst,
        kDefaultProfileGroups,
        normalizeProfileGroups,
        profileQuotaTooltip,
        resolveProfileGroup,
        showMoveProfileGroupSheet;
import 'chat_thread.dart' show McpSheet;
import 'chat_usage_panel.dart'
    show chatContextLimit, chatContextUsed, chatDuration, chatTokens;
import 'folder_chat_tile.dart' show isQuickChatInfo;

Future<bool> confirmChatRemoval(
  BuildContext context,
  Map<String, dynamic> info,
) {
  final title = '${info['title'] ?? ''}'.trim();
  return showCoveyConfirm(
    context,
    title: 'Remove this chat from Covey?',
    message: [
      if (title.isNotEmpty) title,
      if (isQuickChatInfo(info))
        'The chat, its attachments and its temporary folder will be removed.'
      else
        'The chat and its attachments will be removed. Any running agent will stop. '
            'You can resume the saved agent session from History.',
    ].join('\n\n'),
    confirmLabel: 'Remove',
    destructive: true,
  );
}

/// The default number of automatic retries after a temporary service error.
const kDefaultRetries = 6;

/// Waits before each retry (the last repeats), as the Covey agent uses them.
const _retryWaits = ['20 s', '1 min', '2 min', '5 min', '10 min', '15 min'];

/// How a chat calls the owner: the alert tone repeats until seen, or one ordinary alert.
const kAlertRing = 'ring', kAlertNotify = 'notify';

/// The error alert a chat uses: its own, else ring while it loops (nobody watches it) and
/// notify otherwise. Matches the Covey agent's retryAlert.
String chatRetryAlert(Map info) {
  final own = '${info['retry_alert'] ?? ''}';
  if (own == kAlertRing || own == kAlertNotify) return own;
  return info['loop'] == true ? kAlertRing : kAlertNotify;
}

Widget _sheetTitle(BuildContext context, IconData icon, String title) =>
    Padding(
      padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
      child: Row(
        children: [
          Icon(icon, size: 22),
          const SizedBox(width: 10),
          Expanded(
            child: Text(title, style: Theme.of(context).textTheme.titleLarge),
          ),
        ],
      ),
    );

Widget _section(AgentsPalette p, String title) => Padding(
  padding: const EdgeInsets.fromLTRB(20, 16, 20, 4),
  child: Text(
    title,
    style: TextStyle(
      fontSize: 12,
      fontWeight: FontWeight.w700,
      letterSpacing: 0.4,
      color: p.muted,
    ),
  ),
);

/// Scrolls a settings sheet above the on-screen keyboard.
Widget _sheetBody(BuildContext context, List<Widget> children) => SafeArea(
  child: Padding(
    padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
    child: ConstrainedBox(
      constraints: BoxConstraints(
        maxHeight: MediaQuery.sizeOf(context).height * 0.88,
      ),
      child: ListView(shrinkWrap: true, children: children),
    ),
  ),
);

/// Ring or notify, with Android's tone picker.
class _AlertChoice extends StatelessWidget {
  const _AlertChoice({
    required this.prefix,
    required this.value,
    required this.onChanged,
    required this.android,
  });

  final String prefix;
  final String value;
  final ValueChanged<String> onChanged;
  final bool android;

  @override
  Widget build(BuildContext context) => Column(
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      RadioGroup<String>(
        groupValue: value,
        onChanged: (v) => onChanged(v ?? value),
        child: Column(
          children: [
            RadioListTile<String>(
              key: ValueKey('$prefix-alert-ring'),
              value: kAlertRing,
              secondary: const Icon(Icons.notifications_active_outlined),
              title: const Text('Ring until I look'),
              subtitle: const Text(
                'The alert tone repeats until you open or dismiss the notification.',
              ),
            ),
            RadioListTile<String>(
              key: ValueKey('$prefix-alert-notify'),
              value: kAlertNotify,
              secondary: const Icon(Icons.notifications_none),
              title: const Text('Notify once'),
              subtitle: const Text('An ordinary agent alert.'),
            ),
          ],
        ),
      ),
      if (android)
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 12),
          child: TextButton.icon(
            key: ValueKey('$prefix-tone'),
            icon: const Icon(Icons.music_note_outlined),
            label: const Text('Choose the ringing tone'),
            onPressed: () => unawaited(
              const MethodChannel('dev.covey/core')
                  .invokeMethod<bool>('openAttentionTone')
                  .catchError((_) => false),
            ),
          ),
        ),
    ],
  );
}

/// Save and Cancel, with "Use for new chats".
Widget _sheetActions(
  BuildContext context, {
  required String prefix,
  required bool remember,
  required ValueChanged<bool> onRemember,
  required VoidCallback onSave,
}) => Column(
  children: [
    CheckboxListTile(
      key: ValueKey('$prefix-remember'),
      value: remember,
      onChanged: (v) => onRemember(v ?? remember),
      title: const Text('Use for new chats too'),
      controlAffinity: ListTileControlAffinity.leading,
    ),
    Padding(
      padding: const EdgeInsets.fromLTRB(20, 4, 20, 16),
      child: Row(
        mainAxisAlignment: MainAxisAlignment.end,
        children: [
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Cancel'),
          ),
          const SizedBox(width: 8),
          FilledButton(
            key: ValueKey('$prefix-save'),
            onPressed: onSave,
            child: const Text('Save'),
          ),
        ],
      ),
    ),
  ],
);

bool _isAndroid(bool? android) =>
    android ?? (!kIsWeb && defaultTargetPlatform == TargetPlatform.android);

/// A chat's share of the CPU: like everything else, or only what nothing else needs. Returns
/// the choice, or null.
class CpuSheet extends StatelessWidget {
  const CpuSheet({super.key, required this.current});

  final String current;

  @override
  Widget build(BuildContext context) => _sheetBody(context, [
    _sheetTitle(context, Icons.memory, 'CPU for this chat'),
    for (final (v, title, sub) in const [
      (
        'default',
        'Default',
        'The same share as everything else on the device.',
      ),
      (
        'least',
        'Least',
        'The full CPU while it is free, otherwise only what is left.',
      ),
    ])
      ListTile(
        key: ValueKey('cpu-$v'),
        leading: Icon(
          v == current ? Icons.radio_button_checked : Icons.radio_button_off,
        ),
        title: Text(title),
        subtitle: Text(sub),
        onTap: () => Navigator.pop(context, v),
      ),
    Padding(
      padding: const EdgeInsets.fromLTRB(20, 4, 20, 12),
      child: Text(
        'Counts at once for the agent and everything it started, also jobs '
        'that keep running without Covey.',
        style: TextStyle(fontSize: 13, color: AgentsPalette.of(context).muted),
      ),
    ),
  ]);
}

/// Loop mode for one chat: on or off, the message after each turn, and how Covey calls you when
/// the agent says it has nothing left. Returns the change for `/config`, or null.
class LoopSheet extends StatefulWidget {
  const LoopSheet({super.key, required this.info, this.android});

  final Map<String, dynamic> info;

  /// Shows "Choose the ringing tone" (Android's channel settings); null follows the platform.
  final bool? android;

  @override
  State<LoopSheet> createState() => _LoopSheetState();
}

class _LoopSheetState extends State<LoopSheet> {
  late bool on = widget.info['loop'] == true;
  late final TextEditingController message = TextEditingController(
    text: '${widget.info['loop_prompt'] ?? ''}',
  );
  late String alert = '${widget.info['loop_alert'] ?? ''}' == kAlertNotify
      ? kAlertNotify
      : kAlertRing;
  bool remember = true;

  @override
  void dispose() {
    message.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final mono = TextStyle(
      fontFamily: kAgentsMono,
      fontSize: 12,
      color: p.foreground,
    );
    return _sheetBody(context, [
      _sheetTitle(context, Icons.all_inclusive, 'Loop'),
      SwitchListTile(
        key: const ValueKey('loop-on'),
        value: on,
        onChanged: (v) => setState(() => on = v),
        title: Text(on ? 'Loop is on' : 'Loop is off'),
        subtitle: const Text(
          'Each time the agent finishes a turn and its background work ends, '
          'Covey sends the message below so the work keeps going.',
        ),
      ),
      _section(p, 'MESSAGE AFTER EACH TURN'),
      Padding(
        padding: const EdgeInsets.symmetric(horizontal: 20),
        child: EnterSubmitField(
          controller: message,
          onSubmit: () => Navigator.pop(context, {
            'loop': on,
            'loop_prompt': message.text.trim(),
            'loop_alert': alert,
            'remember': remember,
          }),
          builder: (context, focusNode) => TextField(
            key: const ValueKey('loop-message'),
            controller: message,
            focusNode: focusNode,
            minLines: 1,
            maxLines: 4,
            maxLength: 2000,
            textInputAction: TextInputAction.newline,
            decoration: const InputDecoration(
              hintText: 'continue',
              helperText:
                  'For example: "continue with the next task in PROGRESS.md"',
              border: OutlineInputBorder(),
              isDense: true,
            ),
          ),
        ),
      ),
      _section(p, 'WHEN THE AGENT HAS NOTHING LEFT'),
      Padding(
        padding: const EdgeInsets.fromLTRB(20, 0, 20, 6),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              'Covey asks the agent to signal it in any of these ways, instead of '
              'sending the message again:',
              style: TextStyle(fontSize: 13, color: p.muted),
            ),
            const SizedBox(height: 6),
            Text('• a reply line  LOOP-DONE: why', style: mono),
            Text('• the file  .covey-loop-done  in its folder', style: mono),
            Text('• the command  covey chat loop-done "why"', style: mono),
            const SizedBox(height: 6),
            Text(
              'The loop also stops when a usage limit leaves nowhere to move. '
              'Then Covey calls you:',
              style: TextStyle(fontSize: 13, color: p.muted),
            ),
          ],
        ),
      ),
      _AlertChoice(
        prefix: 'loop',
        value: alert,
        onChanged: (v) => setState(() => alert = v),
        android: _isAndroid(widget.android),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
        child: Text(
          'Errors have their own settings: tap the retry button next to Loop.',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
      ),
      _sheetActions(
        context,
        prefix: 'loop',
        remember: remember,
        onRemember: (v) => setState(() => remember = v),
        onSave: () => Navigator.pop(context, {
          'loop': on,
          'loop_prompt': message.text.trim(),
          'loop_alert': alert,
          'remember': remember,
        }),
      ),
    ]);
  }
}

/// What a chat does when the agent's service fails: how many times Covey retries, and how it
/// calls you when the retries run out. Returns the change for `/config` (or `{'stop': true}`
/// for Stop retrying now), or null.
class RetrySheet extends StatefulWidget {
  const RetrySheet({super.key, required this.info, this.android});

  final Map<String, dynamic> info;
  final bool? android;

  @override
  State<RetrySheet> createState() => _RetrySheetState();
}

class _RetrySheetState extends State<RetrySheet> {
  late int retries =
      (widget.info['retry_limit'] as num?)?.toInt() ?? kDefaultRetries;
  late String alert = chatRetryAlert(widget.info);
  bool remember = true;

  String _retryText() {
    if (retries == 0) {
      return 'No automatic retries: a service error stops the turn and calls you.';
    }
    final waits = [
      for (var i = 0; i < retries; i++)
        _retryWaits[i < _retryWaits.length ? i : _retryWaits.length - 1],
    ];
    return 'Sends "continue" after ${waits.join(', ')}. A message from you, or Stop '
        'retrying, ends the retries.';
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final retrying = (widget.info['retrying'] as num?)?.toInt() ?? 0;
    return _sheetBody(context, [
      _sheetTitle(context, Icons.autorenew, 'On errors'),
      Padding(
        padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
        child: Text(
          'When the agent\'s service fails for a while (overloaded, 5xx, a dropped '
          'connection), Covey retries the turn by itself.',
          style: TextStyle(fontSize: 13, color: p.muted),
        ),
      ),
      if (retrying > 0)
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 8, 20, 0),
          child: FilledButton.tonalIcon(
            key: const ValueKey('retry-stop'),
            icon: const Icon(Icons.stop_circle_outlined),
            label: Text('Stop retrying now (retry $retrying is waiting)'),
            onPressed: () => Navigator.pop(context, {'stop': true}),
          ),
        ),
      _section(p, 'RETRIES'),
      Padding(
        padding: const EdgeInsets.symmetric(horizontal: 20),
        child: Row(
          children: [
            const Expanded(child: Text('Retry automatically')),
            IconButton(
              key: const ValueKey('retry-less'),
              tooltip: 'Fewer',
              onPressed: retries > 0 ? () => setState(() => retries--) : null,
              icon: const Icon(Icons.remove_circle_outline),
            ),
            SizedBox(
              width: 56,
              child: Text(
                retries == 0 ? 'off' : '$retries×',
                key: const ValueKey('retry-count'),
                textAlign: TextAlign.center,
                style: const TextStyle(fontWeight: FontWeight.w600),
              ),
            ),
            IconButton(
              key: const ValueKey('retry-more'),
              tooltip: 'More',
              onPressed: retries < 20 ? () => setState(() => retries++) : null,
              icon: const Icon(Icons.add_circle_outline),
            ),
          ],
        ),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
        child: Text(
          _retryText(),
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
      ),
      _section(p, 'WHEN THE RETRIES RUN OUT'),
      Padding(
        padding: const EdgeInsets.fromLTRB(20, 0, 20, 2),
        child: Text(
          'The chat stops (a loop too, or it fails over when that is on) and Covey calls you:',
          style: TextStyle(fontSize: 13, color: p.muted),
        ),
      ),
      _AlertChoice(
        prefix: 'retry',
        value: alert,
        onChanged: (v) => setState(() => alert = v),
        android: _isAndroid(widget.android),
      ),
      _sheetActions(
        context,
        prefix: 'retry',
        remember: remember,
        onRemember: (v) => setState(() => remember = v),
        onSave: () => Navigator.pop(context, {
          'retry_limit': retries,
          'retry_alert': alert,
          'remember': remember,
        }),
      ),
    ]);
  }
}

/// A limit window's full name: "5-hour", "Weekly", "Monthly", with its model group.
String chatWindowTitle(String w) {
  final parts = w.split('·');
  final base = parts.first.trim().toLowerCase();
  final name = base.startsWith('5h') || base.startsWith('5-hour')
      ? '5-hour'
      : base.startsWith('week') || base == '7d'
      ? 'Weekly'
      : base.startsWith('month')
      ? 'Monthly'
      : base.startsWith('day')
      ? 'Daily'
      : parts.first.trim();
  return parts.length < 2 ? name : '$name · ${parts.last.trim()}';
}

/// Colour for how much of a window is left.
Color chatLeftColor(AgentsPalette p, num left) => left <= 10
    ? p.danger
    : left <= 30
    ? p.warning
    : p.success;

/// The chat's usage: each limit window of its sign-in and its context, read only.
class UsageSheet extends StatelessWidget {
  const UsageSheet({
    super.key,
    required this.limits,
    this.usage,
    this.account = '',
    this.provider = '',
    this.footer,
    this.worked,
  });

  final List<Map> limits;
  final Map? usage;

  /// How long the agent has worked in the chat ([chatWorked]).
  final Duration? worked;
  final String account;
  final String provider;

  /// More under the numbers.
  final Widget? footer;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final now = DateTime.now();
    final size = (usage?['context_size'] as num?)?.toDouble() ?? 0;
    final used = (usage?['context_used'] as num?)?.toDouble() ?? 0;
    final limit = chatContextLimit(usage);
    // Limits count what is left; the context counts what is used, as the CLIs do.
    Widget bar(
      String key,
      String title,
      double usedPct,
      String detail, {
      bool showUsed = false,
    }) => LimitDetailBar(
      key: ValueKey(key),
      title: title,
      usedPercent: usedPct,
      detail: detail,
      showUsed: showUsed,
    );

    return _sheetBody(context, [
      _sheetTitle(context, Icons.speed, 'Usage'),
      if (provider.isNotEmpty || account.isNotEmpty)
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
          child: Text(
            [provider, account].where((s) => s.isNotEmpty).join(' · '),
            style: TextStyle(fontSize: 13, color: p.muted),
          ),
        ),
      if (limits.isEmpty)
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 8, 20, 8),
          child: Text(
            'This sign-in reports no usage limits.',
            style: TextStyle(color: p.muted),
          ),
        ),
      for (final l in limits)
        bar(
          'usage-${l['window']}',
          chatWindowTitle('${l['window'] ?? ''}'),
          ((l['used_percent'] as num?)?.toDouble() ?? 0),
          ((l['resets_at'] as num?) ?? 0) <= 0
              ? ''
              : agentsResetLabel(
                  DateTime.fromMillisecondsSinceEpoch(
                    (l['resets_at'] as num).toInt() * 1000,
                  ),
                  now,
                ),
        ),
      if (size > 0)
        bar(
          'usage-context',
          'Context',
          chatContextUsed(usage),
          limit < size
              ? '${_tokens(used)} of ${_tokens(limit)} tokens; the agent compacts by itself at ${_tokens(limit)} (${_tokens(size)} window)'
              : '${_tokens(used)} of ${_tokens(size)} tokens',
          showUsed: true,
        ),
      ..._tokenRows(p),
      ?footer,
      const SizedBox(height: 16),
    ]);
  }

  /// The chat's tokens so far: input split into new, read from the cache and written to it,
  /// output, and the cost the agent reports.
  List<Widget> _tokenRows(AgentsPalette p) {
    double n(String key) => (usage?[key] as num?)?.toDouble() ?? 0;
    final input = n('input_tokens');
    final output = n('output_tokens');
    final read = n('cache_read_tokens');
    final write = n('cache_write_tokens');
    final cost = n('cost_usd');
    final reasoning = n('reasoning_tokens');
    final worked = this.worked;
    final hasWorked = worked != null && worked.inSeconds >= 1;
    if (input <= 0 && output <= 0 && cost <= 0 && !hasWorked) return const [];
    final fresh = (input - read - write).clamp(0, double.infinity).toDouble();
    Widget row(String key, String label, String value, {String? note}) =>
        Padding(
          key: ValueKey(key),
          padding: const EdgeInsets.fromLTRB(20, 3, 20, 3),
          child: Row(
            children: [
              Expanded(child: Text(label)),
              if (note != null)
                Padding(
                  padding: const EdgeInsets.only(right: 10),
                  child: Text(
                    note,
                    style: TextStyle(fontSize: 12, color: p.muted),
                  ),
                ),
              Text(
                value,
                style: const TextStyle(
                  fontWeight: FontWeight.w600,
                  fontFeatures: [FontFeature.tabularFigures()],
                ),
              ),
            ],
          ),
        );
    final dollars = cost < 1
        ? cost.toStringAsFixed(3)
        : cost.toStringAsFixed(2);
    return [
      Padding(
        padding: const EdgeInsets.fromLTRB(20, 14, 20, 4),
        child: Text(
          input > 0 || output > 0 ? 'Tokens in this chat' : 'This chat',
          style: TextStyle(
            fontSize: 12,
            fontWeight: FontWeight.w600,
            color: p.muted,
          ),
        ),
      ),
      if (input > 0) row('usage-input', 'Input', _tokens(input)),
      if (read > 0 || write > 0) ...[
        row(
          'usage-cache-read',
          '    Read from cache',
          _tokens(read),
          note: input > 0 ? '${(read * 100 / input).round()}%' : null,
        ),
        if (write > 0)
          row('usage-cache-write', '    Written to cache', _tokens(write)),
        row('usage-input-new', '    New', _tokens(fresh)),
      ],
      if (output > 0) row('usage-output', 'Output', _tokens(output)),
      if (reasoning > 0)
        row('usage-reasoning', '    Reasoning', _tokens(reasoning)),
      if (hasWorked) row('usage-worked', 'Agent worked', chatDuration(worked)),
      if (cost > 0)
        row('usage-cost', 'Cost', 'US\$$dollars', note: 'at API prices'),
    ];
  }
}

String _tokens(double n) => chatTokens(n);

/// What the chat's agent works with: its instruction files and its MCP servers and tools.
class ChatContextSheet extends StatelessWidget {
  const ChatContextSheet({
    super.key,
    required this.client,
    required this.host,
    required this.id,
    this.initialTab = 0,
  });

  final ChatClient client;
  final String? host;
  final String id;
  final int initialTab;

  @override
  Widget build(BuildContext context) => DefaultTabController(
    length: 2,
    initialIndex: initialTab,
    child: SafeArea(
      child: SizedBox(
        height: MediaQuery.sizeOf(context).height * 0.82,
        child: Column(
          children: [
            const TabBar(
              tabs: [
                Tab(
                  key: ValueKey('context-instructions'),
                  text: 'Instructions',
                ),
                Tab(key: ValueKey('context-mcp'), text: 'MCP & tools'),
              ],
            ),
            Expanded(
              child: TabBarView(
                children: [
                  InstructionsView(client: client, host: host, id: id),
                  McpSheet(client: client, host: host, id: id, embedded: true),
                ],
              ),
            ),
          ],
        ),
      ),
    ),
  );
}

/// The instruction files the chat's agent reads, each with its text.
class InstructionsView extends StatefulWidget {
  const InstructionsView({
    super.key,
    required this.client,
    required this.host,
    required this.id,
  });

  final ChatClient client;
  final String? host;
  final String id;

  @override
  State<InstructionsView> createState() => _InstructionsViewState();
}

class _InstructionsViewState extends State<InstructionsView> {
  Map<String, dynamic>? data;
  String? error;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final d = await widget.client.instructions(widget.host, widget.id);
      if (mounted) setState(() => data = d);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final d = data;
    if (error != null) {
      return Padding(
        padding: const EdgeInsets.all(20),
        child: Text(error!, style: TextStyle(color: p.danger)),
      );
    }
    if (d == null) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2));
    }
    final files = [
      for (final f in (d['files'] as List?) ?? const [])
        if (f is Map) f,
    ];
    return ListView(
      padding: const EdgeInsets.only(bottom: 16),
      children: [
        if ('${d['note'] ?? ''}'.isNotEmpty)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 12, 20, 8),
            child: Text(
              '${d['note']}',
              style: TextStyle(fontSize: 12, color: p.muted),
            ),
          ),
        if (files.isEmpty)
          Padding(
            padding: const EdgeInsets.all(20),
            child: Text(
              'No instruction files apply to this folder.',
              style: TextStyle(color: p.muted),
            ),
          ),
        for (final f in files)
          ExpansionTile(
            key: ValueKey('instruction-${f['path']}'),
            leading: Icon(switch ('${f['scope']}') {
              'user' => Icons.person_outline,
              'import' => Icons.subdirectory_arrow_right,
              _ => Icons.folder_outlined,
            }, size: 20),
            title: Text(
              _shortPath('${f['path']}'),
              style: const TextStyle(fontSize: 14),
            ),
            subtitle: Text(
              [
                switch ('${f['scope']}') {
                  'user' => 'your file for every folder',
                  'import' => 'pulled in by @path',
                  _ => 'this project',
                },
                _size((f['size'] as num?)?.toInt() ?? 0),
                if (f['truncated'] == true) 'first 64 KB shown',
              ].join(' · '),
              style: TextStyle(fontSize: 12, color: p.muted),
            ),
            childrenPadding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
            children: [
              Container(
                width: double.infinity,
                padding: const EdgeInsets.all(12),
                decoration: BoxDecoration(
                  color: p.codeBg,
                  borderRadius: BorderRadius.circular(10),
                  border: Border.all(color: p.border),
                ),
                child: SelectableText(
                  '${f['text'] ?? ''}',
                  style: TextStyle(
                    fontFamily: kAgentsMono,
                    fontSize: 12,
                    height: 1.4,
                    color: p.foreground,
                  ),
                ),
              ),
              Align(
                alignment: Alignment.centerRight,
                child: TextButton.icon(
                  icon: const Icon(Icons.copy, size: 16),
                  label: const Text('Copy path'),
                  onPressed: () =>
                      Clipboard.setData(ClipboardData(text: '${f['path']}')),
                ),
              ),
            ],
          ),
      ],
    );
  }
}

String _size(int n) => formatBytesHuman(n, binary: false);

String _shortPath(String path) => shortPath(path);

/// Which sign-ins a chat runs on: Switch moves it to another one now (another sign-in of the
/// same agent continues this session; another agent continues in a new chat of the same
/// group), and ticked sign-ins take turns, in the order ticked, when one stops at its usage
/// limit, with loop mode keeping the work going. Reuses the shared ProfileLimitTile and
/// ProfileGroupStrip widgets so every profile's limits and profile workspace show here too.
/// Returns the change for `/config`, or null.
class SigninsSheet extends StatefulWidget {
  const SigninsSheet({
    super.key,
    required this.info,
    required this.targets,
    this.quotas = const [],
    this.knownModels = const {},
    this.lastChoices = const {},
    this.profileGroups = kDefaultProfileGroups,
    this.onSignIn,
    this.onAddGroup,
    this.onMoveGroup,
    this.readModels,
  });

  /// Asks a sign-in for the models it offers ([ModelLists.read]).
  final Future<Map<String, dynamic>> Function(String provider, String account)?
  readModels;

  final Map<String, dynamic> info;

  /// Every sign-in on the chat's device ([signinTargets]).
  final List<Map<String, dynamic>> targets;

  /// Usage limits per sign-in on the chat's device (`GET /quota?accounts=1`).
  final List<Map<String, dynamic>> quotas;

  /// Known models per sign-in (`overview['known_models']`), used by [TargetModelChips].
  final Map knownModels;

  /// Remembered last used model and effort per sign-in (`overview['last_choices']`).
  final Map lastChoices;

  /// Named profile workspaces (Paid Profiles, Free Profiles, Borrowed Profiles, custom).
  final List<String> profileGroups;

  /// Signs a signed-out account in again and returns refreshed quotas (or null).
  final Future<List<Map<String, dynamic>>?> Function(
    Map<String, dynamic> quota,
  )?
  onSignIn;

  /// Adds a new profile workspace and returns its name (or null).
  final Future<String?> Function()? onAddGroup;

  /// Moves a profile target into [group], returning updated profile groups (or null).
  final Future<List<String>?> Function(
    Map<String, dynamic> target,
    String group,
  )?
  onMoveGroup;

  @override
  State<SigninsSheet> createState() => _SigninsSheetState();
}

String _targetKey(Map t) => '${t['provider']}/${t['account'] ?? ''}';

class _SigninsSheetState extends State<SigninsSheet> {
  late final Map<String, dynamic>? fallback =
      (widget.info['plan'] as Map?)?['fallback'] is Map
      ? Map<String, dynamic>.from(
          (widget.info['plan'] as Map)['fallback'] as Map,
        )
      : null;
  late List<Map<String, dynamic>> _targets = [
    for (final t in widget.targets) Map<String, dynamic>.from(t),
  ];
  late List<Map<String, dynamic>> _quotas = [
    for (final q in widget.quotas) Map<String, dynamic>.from(q),
  ];
  late List<String> _profileGroups = [...widget.profileGroups];
  String? _selectedGroup;

  /// Per-sign-in model and effort overrides (keyed by [targetChoiceKey]), seeded from the
  /// chat's existing plan targets, the running chat's active model/effort, and last used choices.
  late final Map<String, Map<String, String>> _choices = () {
    final map = <String, Map<String, String>>{};
    void seed(Map t) {
      final m = '${t['model'] ?? ''}'.trim();
      final e = '${t['effort'] ?? ''}'.trim();
      if ((m.isNotEmpty && m.toLowerCase() != 'default') || e.isNotEmpty) {
        map[targetChoiceKey(t)] = {
          'model': m.toLowerCase() == 'default' ? '' : m,
          'effort': e.toLowerCase() == 'default' ? '' : e,
        };
      }
    }

    for (final t
        in ((widget.info['plan'] as Map?)?['targets'] as List?) ?? const []) {
      if (t is Map) seed(t);
    }
    if (fallback != null) seed(fallback!);
    final curModel = '${widget.info['model'] ?? ''}'.trim();
    final curEffort = '${widget.info['effort'] ?? ''}'.trim();
    if ((curModel.isNotEmpty && curModel.toLowerCase() != 'default') ||
        curEffort.isNotEmpty) {
      map.putIfAbsent(
        targetChoiceKey(widget.info),
        () => {
          'model': curModel.toLowerCase() == 'default' ? '' : curModel,
          'effort': curEffort.toLowerCase() == 'default' ? '' : curEffort,
        },
      );
    }
    return map;
  }();
  late final _lists = ModelLists(
    known: widget.knownModels,
    lastChoices: widget.lastChoices,
    choices: _choices,
    read: widget.readModels,
    onChanged: () {
      if (mounted) setState(() {});
    },
  );

  /// The ticked sign-ins and the fallback are asked for their models; the others when picked.
  void _wantModels() => _lists.want([
    for (final t in _targets)
      if (order.contains(_targetKey(t))) t,
    ?fallback,
  ]);

  @override
  void initState() {
    super.initState();
    for (final t in _targets) {
      if (ownsKnownModels(widget.knownModels, t)) _lists.seed(t);
    }
    _wantModels();
  }

  late final List<String> order = () {
    final existing = [
      for (final t
          in ((widget.info['plan'] as Map?)?['targets'] as List?) ?? const [])
        if (t is Map) _targetKey(t),
    ];
    if (existing.isNotEmpty) return existing;
    if (widget.targets.any((t) => _targetKey(t) == _current)) {
      return [_current];
    }
    return <String>[];
  }();
  late bool failover =
      widget.info['failover'] == true || order.length > 1 || fallback != null;

  late bool waitQuota = widget.info['wait_quota'] == true;

  bool get _needsContinue =>
      widget.info['status'] == 'error' ||
      ((widget.info['quota_wait'] as num?)?.toInt() ?? 0) > 0;

  String get _current =>
      '${widget.info['provider']}/${widget.info['account'] ?? ''}';

  Map<String, dynamic> _targetPayload(Map t, {bool includeContinue = false}) =>
      targetWithModelPayload(
        t,
        knownModels: _lists.lists,
        lastChoices: widget.lastChoices,
        choices: _choices,
        defaultHigh: true,
        includeContinue: includeContinue,
      );

  Map<String, dynamic> _plan() {
    final byKey = {for (final t in _targets) _targetKey(t): t};
    return {
      'targets': [
        for (final k in order)
          if (byKey[k] != null) _targetPayload(byKey[k]!),
      ],
      if (fallback != null) 'fallback': _targetPayload(fallback!),
    };
  }

  /// Moves the chat to [t], on a model that sign-in offers.
  Future<void> _switch(Map<String, dynamic> t) async {
    if (_switching) return;
    _switching = true;
    if (!ownsKnownModels(_lists.lists, t)) {
      _lists.want([t]);
      setState(() {}); // its line says that the models are loading
      await _lists.ready(t);
    }
    if (!mounted) return;
    Navigator.pop(context, {
      'switch': _targetPayload(t, includeContinue: _needsContinue),
    });
  }

  bool _switching = false;

  Future<void> _pickModel(Map<String, dynamic> t) async {
    await _lists.ready(t);
    if (!mounted) return;
    final r = await showTargetModelPicker(
      context,
      t: t,
      knownModels: _lists.lists,
      lastChoices: widget.lastChoices,
      choices: _choices,
      defaultHigh: true,
      requireModel: true,
    );
    if (r == null || !mounted) return;
    setState(
      () => _lists.pick(t, {
        'model': r['model'] ?? '',
        'effort': r['effort'] ?? '',
      }),
    );
  }

  Map<String, dynamic> _saveResult() {
    final out = <String, dynamic>{
      'plan': _plan(),
      'failover': failover,
      if (waitQuota != (widget.info['wait_quota'] == true))
        'wait_quota': waitQuota,
    };
    // If the user changed the running sign-in's model or effort while keeping it in the plan,
    // apply that change to the live chat as well.
    if (order.contains(_current)) {
      final curChoice = _choices[targetChoiceKey(widget.info)];
      if (curChoice != null) {
        final nextModel = curChoice['model'] ?? '';
        final nextEffort = curChoice['effort'] ?? '';
        if (nextModel != '${widget.info['model'] ?? ''}') {
          out['model'] = nextModel;
        }
        if (nextEffort != '${widget.info['effort'] ?? ''}') {
          out['effort'] = nextEffort;
        }
      }
    }
    return out;
  }

  void _toggle(String k) {
    setState(() {
      if (order.contains(k)) {
        order.remove(k);
      } else {
        order.add(k);
        if (order.length > 1) failover = true;
        _wantModels();
      }
    });
  }

  Future<void> _moveGroup(
    BuildContext context,
    Map<String, dynamic> t,
    List<String> groups,
  ) async {
    final onMove = widget.onMoveGroup;
    if (onMove == null) return;
    final q = findProfileQuota(_quotas, t);
    final current = resolveProfileGroup(t, quota: q, groups: groups);
    final chosen = await showMoveProfileGroupSheet(
      context,
      profileName: '${t['name'] ?? t['provider']}',
      currentGroup: current,
      groups: groups,
      onAddGroup: widget.onAddGroup,
    );
    if (chosen == null || !mounted) return;
    final updated = await onMove(t, chosen);
    if (!mounted) return;
    final providerId = '${t['provider'] ?? ''}';
    final acct = '${t['account'] ?? ''}';
    setState(() {
      if (updated != null && updated.isNotEmpty) {
        _profileGroups = updated;
      } else if (!_profileGroups.any(
        (g) => g.toLowerCase() == chosen.toLowerCase(),
      )) {
        _profileGroups = [..._profileGroups, chosen];
      }
      _targets = [
        for (final x in _targets)
          if ('${x['provider'] ?? ''}' == providerId &&
              '${x['account'] ?? ''}' == acct)
            {...x, 'group': chosen}
          else
            x,
      ];
      _quotas = [
        for (final x in _quotas)
          if ('${x['provider'] ?? ''}' == providerId &&
              '${x['account'] ?? ''}' == acct)
            {...x, 'group': chosen}
          else
            x,
      ];
    });
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final nowTime = DateTime.now();
    final moved = '${widget.info['next'] ?? ''}'.isNotEmpty;
    final groups = normalizeProfileGroups(_profileGroups, [
      ..._targets,
      ..._quotas,
    ]);
    final grouped = groupProfiles<Map<String, dynamic>>(
      items: usableFirst(_targets, (t) => findProfileQuota(_quotas, t)),
      groupOf: (t) => resolveProfileGroup(
        t,
        quota: findProfileQuota(_quotas, t),
        groups: groups,
      ),
      groups: groups,
      selectedGroup: _selectedGroup,
    );
    final showHeaders =
        _selectedGroup == null &&
        (grouped.length > 1 ||
            (grouped.length == 1 && widget.onMoveGroup != null));
    return _sheetBody(context, [
      _sheetTitle(context, Icons.manage_accounts_outlined, 'Sign-ins'),
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
        child: Text(
          'Tick the sign-ins that take turns when one reaches its usage limit; '
          'unticking the one running now moves the chat on Save. '
          '${_needsContinue ? 'Continue resumes the work on another sign-in now.' : 'Switch moves the chat now.'}',
          style: TextStyle(fontSize: 13, color: p.muted),
        ),
      ),
      if (_targets.isNotEmpty)
        Padding(
          padding: const EdgeInsets.only(bottom: 4, right: 8),
          child: Row(
            children: [
              Expanded(
                child: ProfileGroupStrip(
                  groups: groups,
                  selected: _selectedGroup,
                  onSelect: (g) => setState(() => _selectedGroup = g),
                  onAddGroup: widget.onAddGroup == null
                      ? null
                      : () async {
                          final added = await widget.onAddGroup!();
                          if (added != null && mounted) {
                            setState(() {
                              if (!_profileGroups.any(
                                (g) => g.toLowerCase() == added.toLowerCase(),
                              )) {
                                _profileGroups = [..._profileGroups, added];
                              }
                              _selectedGroup = added;
                            });
                          }
                        },
                  horizontalPadding: 16,
                  keyPrefix: 'signins-profile',
                ),
              ),
              if (hasOtherModelLimits(_quotas)) const OtherModelLimitsToggle(),
            ],
          ),
        ),
      if (grouped.isEmpty && _selectedGroup != null)
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 10, 16, 10),
          child: Text(
            'No profiles in $_selectedGroup.',
            style: TextStyle(fontSize: 12, color: p.tertiary),
          ),
        ),
      for (final bucket in grouped) ...[
        if (showHeaders)
          ProfileGroupSectionHeader(
            group: bucket.group,
            count: bucket.items.length,
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
          ),
        for (final t in bucket.items)
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
            child: Builder(
              builder: (context) {
                final k = _targetKey(t);
                final i = order.indexOf(k);
                final isCurrent = k == _current;
                final quota = findProfileQuota(_quotas, t);
                final id = '${t['provider']}';
                final acct = '${t['account'] ?? ''}';
                final parts = explicitProfileParts(t);
                final title = parts.title;
                final providerLabel = parts.providerLabel;
                final lentOut = isTargetLentOut(t, quota);
                final lentTo = targetLentTo(t, quota);
                final statusParts = [
                  if (providerLabel.isNotEmpty) providerLabel,
                  if (lentOut)
                    (lentTo.isNotEmpty ? 'On $lentTo' : 'On another device'),
                  if (!lentOut && i >= 0) 'turn ${i + 1}',
                  if (isCurrent) 'running now',
                  // Ticked profiles already show their model & effort chip in MODEL & EFFORT below;
                  // unticked profiles customized via ⋮ show their chosen model here without clipping.
                  if (!lentOut &&
                      i < 0 &&
                      (_lists.loading(t) ||
                          (_choices[targetChoiceKey(t)]?['model'] ?? '')
                              .isNotEmpty))
                    targetModelChoiceLabel(
                      t,
                      knownModels: _lists.lists,
                      lastChoices: widget.lastChoices,
                      choices: _choices,
                      defaultHigh: true,
                    ),
                ];
                return ProfileLimitTile(
                  card: true,
                  selected: !lentOut && (i >= 0 || isCurrent),
                  disabled: lentOut || quotaUsedUp(quota, now: nowTime),
                  inkWellKey: ValueKey('signin-$k'),
                  provider: id,
                  account: acct,
                  title: title,
                  subtitle: statusParts.join(' · '),
                  subtitleColor: lentOut
                      ? p.warning
                      : (isCurrent ? p.primary : p.muted),
                  plan: '${quota?['plan'] ?? t['plan'] ?? ''}',
                  active:
                      !lentOut &&
                      (t['active'] == true || quota?['active'] == true),
                  borrowedFrom:
                      '${t['borrowed_from'] ?? quota?['borrowed_from'] ?? ''}',
                  lentTo: lentTo,
                  holdState: '${t['hold_state'] ?? quota?['hold_state'] ?? ''}',
                  quota: quota,
                  now: nowTime,
                  onSignIn: lentOut || widget.onSignIn == null
                      ? null
                      : (q) => unawaited(() async {
                          final fresh = await widget.onSignIn!(q);
                          if (fresh != null && mounted) {
                            setState(() => _quotas = fresh);
                          }
                        }()),
                  signinButtonKey: ValueKey('signin-reauth-$id-$acct'),
                  tooltipMessage: lentOut
                      ? (lentTo.isNotEmpty
                            ? 'Currently on $lentTo'
                            : 'Currently on another device')
                      : profileQuotaTooltip(t, quota, nowTime),
                  onTap: lentOut ? null : () => _toggle(k),
                  onLongPress: lentOut || widget.onMoveGroup == null
                      ? null
                      : () => unawaited(_moveGroup(context, t, groups)),
                  onSecondaryTapUp: lentOut || widget.onMoveGroup == null
                      ? null
                      : (_) => unawaited(_moveGroup(context, t, groups)),
                  leading: SizedBox.square(
                    dimension: 22,
                    child: Checkbox(
                      value: !lentOut && i >= 0,
                      visualDensity: VisualDensity.compact,
                      materialTapTargetSize: MaterialTapTargetSize.shrinkWrap,
                      onChanged: lentOut ? null : (_) => _toggle(k),
                    ),
                  ),
                  trailing: lentOut
                      ? null
                      : Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            if (!isCurrent && !moved)
                              TextButton(
                                key: ValueKey('signin-switch-$k'),
                                style: TextButton.styleFrom(
                                  visualDensity: VisualDensity.compact,
                                  padding: const EdgeInsets.symmetric(
                                    horizontal: 10,
                                  ),
                                  minimumSize: const Size(0, 32),
                                  tapTargetSize:
                                      MaterialTapTargetSize.shrinkWrap,
                                ),
                                onPressed: () => unawaited(_switch(t)),
                                child: Text(
                                  _needsContinue ? 'Continue' : 'Switch',
                                ),
                              ),
                            SizedBox.square(
                              dimension: 28,
                              child: PopupMenuButton<String>(
                                key: ValueKey('signin-menu-$k'),
                                padding: EdgeInsets.zero,
                                iconSize: 16,
                                tooltip: 'Model, effort & group…',
                                icon: Icon(Icons.more_vert, color: p.muted),
                                onSelected: (action) {
                                  if (action == 'model') {
                                    unawaited(_pickModel(t));
                                  } else if (action == 'group') {
                                    unawaited(_moveGroup(context, t, groups));
                                  }
                                },
                                itemBuilder: (_) => [
                                  const PopupMenuItem(
                                    value: 'model',
                                    child: ListTile(
                                      dense: true,
                                      leading: Icon(Icons.tune),
                                      title: Text('Model & effort…'),
                                    ),
                                  ),
                                  if (widget.onMoveGroup != null)
                                    const PopupMenuItem(
                                      value: 'group',
                                      child: ListTile(
                                        dense: true,
                                        leading: Icon(
                                          Icons.workspaces_outlined,
                                        ),
                                        title: Text('Move to group…'),
                                      ),
                                    ),
                                ],
                              ),
                            ),
                          ],
                        ),
                );
              },
            ),
          ),
      ],
      if (order.isNotEmpty || fallback != null) ...[
        _section(p, 'MODEL & EFFORT'),
        TargetModelChips(
          order: [
            for (final k in order)
              for (final t in _targets)
                if (_targetKey(t) == k) t,
          ],
          fallback: fallback,
          knownModels: _lists.lists,
          choices: _choices,
          keyPrefix: 'signin-model-',
          defaultHigh: true,
          requireModel: true,
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
          onPick: (t) => unawaited(_pickModel(t)),
        ),
      ],
      SwitchListTile(
        key: const ValueKey('signins-failover'),
        value: failover,
        onChanged: (v) => setState(() => failover = v),
        title: const Text('Auto-switch at usage limits'),
        subtitle: const Text(
          'Moves to the next ticked sign-in, or waits for a refresh when none has room',
        ),
      ),
      SwitchListTile(
        key: const ValueKey('signins-wait-quota'),
        value: failover || waitQuota,
        onChanged: failover ? null : (v) => setState(() => waitQuota = v),
        title: const Text('Continue when the limit refreshes'),
        subtitle: Text(
          failover ? 'Included in auto-switch' : 'Stays on this sign-in and goes on with the work by itself, also overnight',
        ),
      ),
      Padding(
        padding: const EdgeInsets.fromLTRB(20, 4, 20, 16),
        child: Row(
          mainAxisAlignment: MainAxisAlignment.end,
          children: [
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: const Text('Cancel'),
            ),
            const SizedBox(width: 8),
            FilledButton(
              key: const ValueKey('signins-save'),
              onPressed: () => Navigator.pop(context, _saveResult()),
              child: const Text('Save'),
            ),
          ],
        ),
      ),
    ]);
  }
}
