/// Displays the Covey development feedback agents recorded on this or a paired device, with done/reopen toggles, deletion, and chat mention references (`feedback #N`).
library;

import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_limits_panel.dart' show HostChipStrip;

/// Formats a feedback reference for a chat message; the agent receives the full report with it.
String feedbackMention(Map report) {
  final id = (report['id'] as num?)?.toInt();
  final title = '${report['title'] ?? ''}'.trim();
  final short = title.length > 60
      ? '${title.substring(0, 59).trimRight()}…'
      : title;
  if (id != null && id > 0) {
    return 'feedback #$id ($short) ';
  }
  return 'feedback ($short) ';
}

class CoveyFeedbackScreen extends StatefulWidget {
  const CoveyFeedbackScreen({
    super.key,
    required this.client,
    required this.hosts,
    required this.cache,
    this.onMention,
  });

  final ChatClient client;
  final List<ChatHost> hosts;
  final Map<String?, List<Map<String, dynamic>>> cache;

  /// Optional callback when mentioning a feedback item into an active chat; defaults to copying.
  final void Function(Map<String, dynamic> report)? onMention;

  /// Shared cache by host so `@` mentions in chats can offer feedback reports immediately.
  static final _sharedCache = <String?, List<Map<String, dynamic>>>{};
  static final _sharedAt = <String?, DateTime>{};
  static List<Map<String, dynamic>> cached(String? host) =>
      _sharedCache[host] ?? const [];

  static Future<List<Map<String, dynamic>>> load(
    ChatClient client,
    String? host,
  ) async {
    final reports = await client.feedback(host);
    remember(host, reports);
    return reports;
  }

  /// Returns cached feedback when fresh (< 5 s), otherwise reloads so MCP updates show up.
  static Future<List<Map<String, dynamic>>> fresh(
    ChatClient client,
    String? host,
  ) async {
    final at = _sharedAt[host];
    if (at != null && DateTime.now().difference(at) < const Duration(seconds: 5)) {
      return cached(host);
    }
    try {
      return await load(client, host);
    } catch (_) {
      return cached(host);
    }
  }

  static void remember(String? host, List<Map<String, dynamic>> reports) {
    _sharedCache[host] = reports;
    _sharedAt[host] = DateTime.now();
  }

  static void clearCache() {
    _sharedCache.clear();
    _sharedAt.clear();
  }

  @override
  State<CoveyFeedbackScreen> createState() => _CoveyFeedbackScreenState();
}

class _CoveyFeedbackScreenState extends State<CoveyFeedbackScreen> {
  String? _host;
  int _read = 0;
  bool _loading = false;
  bool _showProgress = false;
  String? _error;
  Timer? _loadingDelay;
  final _busyIds = <int>{};

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  @override
  void dispose() {
    _loadingDelay?.cancel();
    super.dispose();
  }

  void _store(String? host, List<Map<String, dynamic>> reports) {
    widget.cache[host] = reports;
    CoveyFeedbackScreen.remember(host, reports);
  }

  Future<void> _load() async {
    final host = _host;
    final read = ++_read;
    _loadingDelay?.cancel();
    setState(() {
      _loading = true;
      _showProgress = false;
      _error = null;
    });
    if (!widget.cache.containsKey(host)) {
      _loadingDelay = Timer(const Duration(milliseconds: 300), () {
        if (mounted) setState(() => _showProgress = true);
      });
    }
    try {
      final reports = await widget.client.feedback(host);
      if (!mounted || _read != read) return;
      setState(() => _store(host, reports));
    } catch (e) {
      if (!mounted || _read != read) return;
      setState(() {
        _error = e is ChatError && e.code == 'not_found'
            ? 'Feedback is unavailable on this version of Covey.'
            : agentsErrorText(e);
      });
    } finally {
      if (mounted && _read == read) {
        _loadingDelay?.cancel();
        setState(() {
          _loading = false;
          _showProgress = false;
        });
      }
    }
  }

  Future<void> _toggleDone(Map<String, dynamic> report) async {
    final id = (report['id'] as num?)?.toInt();
    if (id == null || id <= 0 || _busyIds.contains(id)) return;
    final host = _host;
    final nextDone = report['done'] != true;
    setState(() {
      _busyIds.add(id);
      _error = null;
    });
    try {
      final updated = await widget.client.updateFeedback(
        host,
        id,
        done: nextDone,
      );
      if (!mounted || _host != host) return;
      setState(() => _store(host, updated));
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _busyIds.remove(id));
    }
  }

  Future<void> _delete(Map<String, dynamic> report) async {
    final id = (report['id'] as num?)?.toInt();
    if (id == null || id <= 0 || _busyIds.contains(id)) return;
    final title = '${report['title'] ?? ''}'.trim();
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text('Delete feedback #$id?'),
        content: Text('"$title" will be removed from Covey feedback.'),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(c, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: ValueKey('feedback-delete-confirm-$id'),
            onPressed: () => Navigator.pop(c, true),
            child: const Text('Delete'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    final host = _host;
    setState(() {
      _busyIds.add(id);
      _error = null;
    });
    try {
      final updated = await widget.client.deleteFeedback(host, id);
      if (!mounted || _host != host) return;
      setState(() => _store(host, updated));
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _busyIds.remove(id));
    }
  }

  Future<void> _mention(Map<String, dynamic> report) async {
    final onMention = widget.onMention;
    if (onMention != null) {
      onMention(report);
      return;
    }
    final text = feedbackMention(report).trim();
    await Clipboard.setData(ClipboardData(text: text));
    if (!mounted) return;
    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
      SnackBar(
        duration: const Duration(seconds: 3),
        content: Text('Copied $text — paste or type @ in a Covey chat'),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final rawReports = widget.cache[_host] ?? const <Map<String, dynamic>>[];
    final reports = [
      ...rawReports.where((r) => r['done'] != true),
      ...rawReports.where((r) => r['done'] == true),
    ];
    final error = _error;
    return Scaffold(
      appBar: AppBar(
        title: const Text('Covey feedback'),
        actions: [
          IconButton(
            tooltip: 'Refresh feedback',
            onPressed: _loading ? null : _load,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: Column(
        children: [
          if (widget.hosts.length > 1)
            HostChipStrip(
              hosts: widget.hosts,
              selectedHostId: _host,
              keyPrefix: 'feedback-host',
              horizontalPadding: 12,
              onSelect: (host) {
                if (_host == host.id) return;
                _host = host.id;
                unawaited(_load());
              },
            ),
          if (_showProgress) const LinearProgressIndicator(),
          if (error != null)
            Padding(
              padding: const EdgeInsets.all(16),
              child: Text(error, style: TextStyle(color: p.danger)),
            ),
          if (reports.isEmpty && !_loading && error == null)
            const Padding(
              padding: EdgeInsets.all(24),
              child: Text('No feedback on this device yet.'),
            ),
          Expanded(
            child: ListView.builder(
              key: ValueKey(_host),
              itemCount: reports.length,
              itemBuilder: (context, index) {
                final report = reports[index];
                final id = (report['id'] as num?)?.toInt();
                final done = report['done'] == true;
                final busy = id != null && _busyIds.contains(id);
                final created = (report['created'] as num?)?.toInt();
                final project = report['project'];
                final resolution = '${report['resolution'] ?? ''}'.trim();
                final kind = switch (report['kind']) {
                  'bug' => 'Bug',
                  'workflow' => 'Workflow',
                  _ => 'Improvement',
                };
                final locale = MaterialLocalizations.of(context);
                return ExpansionTile(
                  key: ValueKey(
                    id != null ? (_host, id) : (_host, created, index),
                  ),
                  leading: id != null && id > 0
                      ? IconButton(
                          key: ValueKey('feedback-done-$id'),
                          tooltip: done
                              ? 'Done. Tap to reopen'
                              : 'Mark as done',
                          constraints: const BoxConstraints.tightFor(
                            width: 40,
                            height: 40,
                          ),
                          padding: EdgeInsets.zero,
                          icon: Icon(
                            done
                                ? Icons.check_box
                                : Icons.check_box_outline_blank,
                            size: 20,
                            color: done ? p.success : p.muted,
                          ),
                          onPressed: busy ? null : () => _toggleDone(report),
                        )
                      : null,
                  title: Text(
                    '${report['title']}',
                    style: TextStyle(
                      color: done ? p.muted : p.foreground,
                    ),
                  ),
                  subtitle: Wrap(
                    spacing: 6,
                    runSpacing: 2,
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      if (done)
                        Text(
                          'Done',
                          key: ValueKey('feedback-done-badge-${id ?? index}'),
                          style: TextStyle(
                            fontSize: 12,
                            fontWeight: FontWeight.w600,
                            color: p.success,
                          ),
                        ),
                      Text(
                        [
                          if (id != null && id > 0) '#$id',
                          kind,
                          if (project is String && project.isNotEmpty) project,
                          if (created != null)
                            locale.formatShortDate(
                              DateTime.fromMillisecondsSinceEpoch(created),
                            ),
                        ].join(' · '),
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 12, color: p.muted),
                      ),
                    ],
                  ),
                  expandedCrossAxisAlignment: CrossAxisAlignment.stretch,
                  childrenPadding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
                  children: [
                    SelectableText('${report['detail']}'),
                    if (resolution.isNotEmpty)
                      Padding(
                        padding: const EdgeInsets.only(top: 8),
                        child: Text(
                          'Fixed: $resolution',
                          style: TextStyle(
                            fontSize: 13,
                            color: p.success,
                          ),
                        ),
                      ),
                    const SizedBox(height: 8),
                    Row(
                      children: [
                        Flexible(
                          child: TextButton.icon(
                            key: ValueKey('feedback-mention-${id ?? index}'),
                            style: TextButton.styleFrom(
                              padding: const EdgeInsets.symmetric(
                                horizontal: 8,
                              ),
                            ),
                            icon: const Icon(Icons.alternate_email, size: 16),
                            label: const Text(
                              'Mention in chat',
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                            onPressed: () => unawaited(_mention(report)),
                          ),
                        ),
                        if (id != null && id > 0)
                          TextButton(
                            key: ValueKey('feedback-delete-$id'),
                            style: TextButton.styleFrom(
                              foregroundColor: p.danger,
                            ),
                            onPressed: busy ? null : () => _delete(report),
                            child: const Text('Delete'),
                          ),
                      ],
                    ),
                  ],
                );
              },
            ),
          ),
        ],
      ),
    );
  }
}
