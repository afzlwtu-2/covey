// A chat's Loop sheet (message after each turn, how the agent says it is done, how Covey calls you, retries) and its Context sheet (instruction files and MCP servers with their tools).

import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_thread.dart' show McpSheet;

/// The default number of automatic retries after a temporary service error.
const kDefaultRetries = 6;

/// Waits before each retry (the last repeats), as the Covey agent uses them.
const _retryWaits = ['20 s', '1 min', '2 min', '5 min', '10 min', '15 min'];

/// Loop mode and retry settings for one chat. Returns the change for `/config`, or null.
class LoopSheet extends StatefulWidget {
  const LoopSheet({super.key, required this.info, this.android});

  final Map<String, dynamic> info;

  /// Shows "Choose the tone" (Android's channel settings); null follows the platform.
  final bool? android;

  @override
  State<LoopSheet> createState() => _LoopSheetState();
}

class _LoopSheetState extends State<LoopSheet> {
  late bool on = widget.info['loop'] == true;
  late final TextEditingController message = TextEditingController(
    text: '${widget.info['loop_prompt'] ?? ''}',
  );
  late String alert = '${widget.info['loop_alert'] ?? ''}' == 'notify'
      ? 'notify'
      : 'ring';
  late int retries =
      (widget.info['retry_limit'] as num?)?.toInt() ?? kDefaultRetries;
  bool remember = true;

  bool get _android =>
      widget.android ??
      (!kIsWeb && defaultTargetPlatform == TargetPlatform.android);

  @override
  void dispose() {
    message.dispose();
    super.dispose();
  }

  String _retryText() {
    if (retries == 0) {
      return 'No automatic retries: a service error stops the chat and calls you.';
    }
    final waits = [
      for (var i = 0; i < retries; i++)
        _retryWaits[i < _retryWaits.length ? i : _retryWaits.length - 1],
    ];
    return 'Sends "continue" after ${waits.join(', ')}; then stops and calls you. '
        'A message from you, or Stop retrying, ends the retries.';
  }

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

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final mono = TextStyle(
      fontFamily: kAgentsMono,
      fontSize: 12,
      color: p.foreground,
    );
    return SafeArea(
      child: Padding(
        padding: EdgeInsets.only(
          bottom: MediaQuery.viewInsetsOf(context).bottom,
        ),
        child: ConstrainedBox(
          constraints: BoxConstraints(
            maxHeight: MediaQuery.sizeOf(context).height * 0.88,
          ),
          child: ListView(
            shrinkWrap: true,
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
                child: Text(
                  'Loop',
                  style: Theme.of(context).textTheme.titleLarge,
                ),
              ),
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
                child: TextField(
                  key: const ValueKey('loop-message'),
                  controller: message,
                  minLines: 1,
                  maxLines: 4,
                  maxLength: 2000,
                  decoration: const InputDecoration(
                    hintText: 'continue',
                    helperText: 'For example: "continue with the next task in PROGRESS.md"',
                    border: OutlineInputBorder(),
                    isDense: true,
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
                      'Covey tells the agent to signal it, in any of these ways, instead of '
                      'being sent the message again:',
                      style: TextStyle(fontSize: 13, color: p.muted),
                    ),
                    const SizedBox(height: 6),
                    Text('• a reply line  LOOP-DONE: why', style: mono),
                    Text(
                      '• the file  .covey-loop-done  in its folder',
                      style: mono,
                    ),
                    Text(
                      '• the command  covey chat loop-done "why"',
                      style: mono,
                    ),
                    const SizedBox(height: 6),
                    Text(
                      'Errors that outlast the retries and usage limits with nowhere to '
                      'move stop the loop the same way. Then Covey stops the loop and calls you:',
                      style: TextStyle(fontSize: 13, color: p.muted),
                    ),
                  ],
                ),
              ),
              RadioGroup<String>(
                groupValue: alert,
                onChanged: (v) => setState(() => alert = v ?? alert),
                child: const Column(
                  children: [
                    RadioListTile<String>(
                      key: ValueKey('loop-alert-ring'),
                      value: 'ring',
                      title: Text('Ring until I look'),
                      subtitle: Text(
                        'The alert tone repeats until you open or dismiss the notification.',
                      ),
                    ),
                    RadioListTile<String>(
                      key: ValueKey('loop-alert-notify'),
                      value: 'notify',
                      title: Text('Notify once'),
                      subtitle: Text('An ordinary agent alert.'),
                    ),
                  ],
                ),
              ),
              if (_android)
                Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 12),
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: TextButton.icon(
                      key: const ValueKey('loop-tone'),
                      icon: const Icon(Icons.music_note_outlined),
                      label: const Text('Choose the tone'),
                      onPressed: () => unawaited(
                        const MethodChannel('dev.covey/core')
                            .invokeMethod<bool>('openAttentionTone')
                            .catchError((_) => false),
                      ),
                    ),
                  ),
                ),
              _section(p, 'WHEN THE SERVICE FAILS'),
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 20),
                child: Row(
                  children: [
                    const Expanded(child: Text('Retry automatically')),
                    IconButton(
                      key: const ValueKey('retry-less'),
                      tooltip: 'Fewer',
                      onPressed: retries > 0
                          ? () => setState(() => retries--)
                          : null,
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
                      onPressed: retries < 20
                          ? () => setState(() => retries++)
                          : null,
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
              CheckboxListTile(
                key: const ValueKey('loop-remember'),
                value: remember,
                onChanged: (v) => setState(() => remember = v ?? remember),
                title: const Text('Use these settings for new chats'),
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
                      key: const ValueKey('loop-save'),
                      onPressed: () => Navigator.pop(context, {
                        'loop': on,
                        'loop_prompt': message.text.trim(),
                        'loop_alert': alert,
                        'retry_limit': retries,
                        'remember': remember,
                      }),
                      child: const Text('Save'),
                    ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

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

String _size(int n) => n < 1024
    ? '$n B'
    : n < 1 << 20
    ? '${(n / 1024).toStringAsFixed(1)} KB'
    : '${(n / (1 << 20)).toStringAsFixed(1)} MB';

String _shortPath(String path) {
  final parts = path.split('/').where((s) => s.isNotEmpty).toList();
  if (parts.length <= 3) return path;
  return '…/${parts.sublist(parts.length - 3).join('/')}';
}
