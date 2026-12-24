/// Auto-compact size: the context size at which a chat is summarized, for one chat or for every chat on a profile (the chat's usage card and the profile's options).
library;

import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_usage_panel.dart' show chatTokens;

/// The agents Covey can set it for.
const kCompactSizeAgents = {'claude', 'codex', 'agy', 'qwen'};

/// The agent refuses less than this (tokens).
const kCompactSizeMin = 70000;

const _presets = [100000, 200000, 300000, 500000, 700000];

/// "Compacts at 300k" for a chat, from its own setting, its profile's or the agent's.
String compactSizeLabel(Map info) {
  final own = (info['compact_tokens'] as num?)?.toInt() ?? 0;
  final limit = (info['compact_limit'] as num?)?.toInt() ?? 0;
  if (own > 0) return '${chatTokens(own)} · this chat';
  if (own < 0) return 'Agent\'s own · this chat';
  return limit > 0 ? '${chatTokens(limit)} · profile' : 'Agent\'s own';
}

/// Lets the owner pick the size. With [info] for that chat or its whole profile, otherwise
/// for the profile only.
Future<void> showCompactSize(
  BuildContext context, {
  required ChatClient client,
  required String? host,
  required String provider,
  required String account,
  required String profile,
  Map? info,
  Future<void> Function(int tokens)? onChat,
}) => showModalBottomSheet<void>(
  context: context,
  showDragHandle: true,
  isScrollControlled: true,
  builder: (_) => CompactSizeSheet(
    client: client,
    host: host,
    provider: provider,
    account: account,
    profile: profile,
    info: info,
    onChat: onChat,
  ),
);

class CompactSizeSheet extends StatefulWidget {
  const CompactSizeSheet({
    super.key,
    required this.client,
    required this.host,
    required this.provider,
    required this.account,
    required this.profile,
    this.info,
    this.onChat,
  });

  final ChatClient client;
  final String? host;
  final String provider;
  final String account;

  /// The profile's name as the owner knows it.
  final String profile;
  final Map? info;
  final Future<void> Function(int tokens)? onChat;

  @override
  State<CompactSizeSheet> createState() => _CompactSizeSheetState();
}

class _CompactSizeSheetState extends State<CompactSizeSheet> {
  late bool _chat = widget.onChat != null;
  int? _profileTokens;
  bool _busy = false;
  String? _error;
  final _other = TextEditingController();

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  @override
  void dispose() {
    _other.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final n = await widget.client.profileCompact(
        widget.host,
        widget.provider,
        widget.account,
      );
      if (mounted) setState(() => _profileTokens = n);
    } catch (e) {
      if (mounted) setState(() => _error = _said(e));
    }
  }

  static String _said(Object e) =>
      e is ChatError && (e.code == 'not_found' || e.code == '404')
      ? 'Covey on that device is too old for this. Update it first.'
      : agentsErrorText(e);

  Future<void> _set(int tokens) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      if (_chat) {
        await widget.onChat!(tokens);
      } else {
        await widget.client.setProfileCompact(
          widget.host,
          widget.provider,
          widget.account,
          tokens,
        );
      }
      if (mounted) Navigator.pop(context);
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = _said(e);
        });
      }
    }
  }

  void _setOther() {
    final k = int.tryParse(_other.text.trim()) ?? 0;
    if (k * 1000 < kCompactSizeMin) {
      setState(
        () => _error = 'The smallest size is ${kCompactSizeMin ~/ 1000}k.',
      );
      return;
    }
    unawaited(_set(k * 1000));
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final usage = widget.info?['usage'];
    final size = usage is Map
        ? (usage['context_size'] as num?)?.toInt() ?? 0
        : 0;
    final own = (widget.info?['compact_tokens'] as num?)?.toInt() ?? 0;
    // null while the profile's is still being read: nothing is marked as chosen yet.
    final int? current = _chat ? own : _profileTokens;
    final sizes = [
      for (final n in _presets)
        if (size <= 0 || n < size) n,
      if (current != null && current > 0 && !_presets.contains(current))
        current,
    ]..sort();
    Widget choice(int value, String title, [String? sub]) => ListTile(
      key: ValueKey('compact-$value'),
      dense: true,
      visualDensity: VisualDensity.compact,
      enabled: !_busy,
      leading: Icon(
        value == current ? Icons.radio_button_checked : Icons.radio_button_off,
        size: 20,
        color: value == current ? p.primary : p.muted,
      ),
      title: Text(title, style: const TextStyle(fontSize: 14)),
      subtitle: sub == null ? null : Text(sub),
      onTap: () => unawaited(_set(value)),
    );
    final profileNow = _profileTokens;
    return SafeArea(
      child: Padding(
        padding: EdgeInsets.only(
          bottom: MediaQuery.viewInsetsOf(context).bottom,
        ),
        child: ListView(
          key: const ValueKey('compact-size'),
          shrinkWrap: true,
          padding: const EdgeInsets.only(bottom: 12),
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 20, 10),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    'Auto-compact size',
                    style: TextStyle(
                      fontSize: 17,
                      fontWeight: FontWeight.w700,
                      color: p.foreground,
                    ),
                  ),
                  const SizedBox(height: 4),
                  Text(
                    'The conversation is summarized when its context reaches '
                    'this size. Smaller saves usage, larger remembers more.',
                    style: TextStyle(fontSize: 13, color: p.muted),
                  ),
                ],
              ),
            ),
            if (widget.onChat != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
                child: SegmentedButton<bool>(
                  key: const ValueKey('compact-scope'),
                  showSelectedIcon: false,
                  segments: [
                    const ButtonSegment(value: true, label: Text('This chat')),
                    ButtonSegment(
                      value: false,
                      label: Text(
                        'All on ${widget.profile}',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                    ),
                  ],
                  selected: {_chat},
                  onSelectionChanged: (s) => setState(() => _chat = s.first),
                ),
              ),
            if (_error != null)
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 4, 20, 4),
                child: Text(
                  _error!,
                  style: TextStyle(fontSize: 13, color: p.danger),
                ),
              ),
            if (_chat)
              choice(
                0,
                'Same as ${widget.profile}',
                profileNow == null
                    ? null
                    : profileNow > 0
                    ? '${chatTokens(profileNow)} now'
                    : 'The agent\'s own size now',
              ),
            choice(
              _chat ? -1 : 0,
              'The agent\'s own size',
              size > 0
                  ? 'Near the model\'s limit of ${chatTokens(size)}'
                  : null,
            ),
            for (final n in sizes) choice(n, chatTokens(n)),
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 6, 20, 4),
              child: TextField(
                key: const ValueKey('compact-other'),
                controller: _other,
                enabled: !_busy,
                keyboardType: TextInputType.number,
                inputFormatters: [
                  FilteringTextInputFormatter.digitsOnly,
                  LengthLimitingTextInputFormatter(4),
                ],
                decoration: InputDecoration(
                  isDense: true,
                  labelText: 'Other size',
                  suffixText: 'k tokens',
                  border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(14),
                  ),
                  suffixIcon: IconButton(
                    tooltip: 'Use this size',
                    icon: const Icon(Icons.check),
                    onPressed: _setOther,
                  ),
                ),
                onSubmitted: (_) => _setOther(),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
