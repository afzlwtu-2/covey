// Decoding of `covey-agents/1` JSON (docs/AGENTS_ACP.md) into the Agents contract types.
//
// Decoding is tolerant: unknown fields are ignored, missing optional fields fall back to
// defaults, unknown enum values map to the closest neutral value, and an item of an unknown
// kind becomes a notice when it carries text (otherwise it is skipped).

import 'dart:convert';

import '../agents_backend.dart';

Map<String, Object?> acpMap(Object? v) =>
    v is Map ? v.map((k, v) => MapEntry('$k', v)) : const {};
List<Object?> acpList(Object? v) => v is List ? v : const [];
String? acpString(Object? v) => v is String ? v : null;
int? acpInt(Object? v) => v is int
    ? v
    : (v is num ? v.toInt() : (v is String ? int.tryParse(v) : null));
DateTime? acpTime(Object? v) {
  if (v is String) return DateTime.tryParse(v)?.toUtc();
  if (v is num) {
    // Seconds or milliseconds since the epoch.
    final ms = v > 1e12 ? v.toInt() : (v * 1000).toInt();
    return DateTime.fromMillisecondsSinceEpoch(ms, isUtc: true);
  }
  return null;
}

extension on String? {
  String? get nonEmpty => this?.isNotEmpty == true ? this : null;
}

/// Text for a field that should be a string but may arrive as structured JSON.
String? acpText(Object? v) {
  if (v == null) return null;
  if (v is String) return v;
  try {
    return const JsonEncoder.withIndent('  ').convert(v);
  } catch (_) {
    return '$v';
  }
}

String _basename(String path) {
  final parts = path.split('/').where((s) => s.isNotEmpty).toList();
  return parts.isEmpty ? path : parts.last;
}

AgentProvider acpProvider(Map<String, Object?> p) {
  final id = acpString(p['id']) ?? '';
  List<({String id, String label})> pairs(Object? list) => [
    for (final m in acpList(list).map(acpMap))
      if (acpString(m['id']) != null)
        (
          id: m['id'] as String,
          label: acpString(m['label']) ?? m['id'] as String,
        ),
  ];
  final installed = p['installed'] == true;
  return AgentProvider(
    id: id,
    label: acpString(p['label']) ?? id,
    installed: installed,
    ready: installed && p['ready'] == true,
    version: acpString(p['version']),
    models: [
      for (final m in pairs(p['models'])) AgentModel(id: m.id, label: m.label),
    ],
    modes: [
      for (final m in pairs(p['modes'])) AgentMode(id: m.id, label: m.label),
    ],
    message: acpString(p['message']),
    // Hosts from before Manage agents have no switch: every provider is on.
    enabled: p['enabled'] != false,
  );
}

AgentSetup acpSetup(Map<String, Object?> s) => AgentSetup(
  enabled: s['enabled'] == true,
  os: acpString(s['os']) ?? '',
  terminalReady: s['terminalReady'] != false,
  providers: [
    for (final p in acpList(s['providers']).map(acpMap))
      if (acpString(p['id']) != null)
        AgentProviderSetup(
          id: acpString(p['id'])!,
          label: acpString(p['label']) ?? acpString(p['id'])!,
          enabled: p['enabled'] == true,
          installed: p['installed'] == true,
          installable: p['installable'] == true,
          note: acpString(p['note']),
          launchTool: acpString(p['launchTool']),
          launchCommand: acpString(p['launchCommand']),
          launchSuggestion: acpString(p['launchSuggestion']),
          launchEditable: p['launchEditable'] == true,
          job: p['job'] is Map
              ? (() {
                  final j = acpMap(p['job']);
                  return AgentInstallJob(
                    state: acpString(j['state']) ?? 'failed',
                    step: acpString(j['step']),
                    log: acpString(j['log']),
                    error: acpString(j['error']),
                  );
                })()
              : null,
        ),
  ],
);

AgentThreadStatus acpStatus(Object? status) => switch (status) {
  'running' => AgentThreadStatus.running,
  'waiting' => AgentThreadStatus.waitingApproval,
  'error' => AgentThreadStatus.error,
  // `idle`, `ended` (history kept, process gone) and anything new read as idle.
  _ => AgentThreadStatus.idle,
};

AgentThreadSummary acpSummary(Map<String, Object?> s) {
  final cwd = acpString(s['cwd']);
  final title = acpString(s['title'])?.trim();
  final preview = acpString(s['preview']);
  return AgentThreadSummary(
    id: acpString(s['id']) ?? '',
    title: (title == null || title.isEmpty)
        ? ((preview == null || preview.trim().isEmpty)
              ? 'New thread'
              : preview.trim().split('\n').first)
        : title,
    providerId: acpString(s['providerId']) ?? '',
    status: acpStatus(s['status']),
    projectName: cwd == null || cwd.isEmpty ? null : _basename(cwd),
    model: acpString(s['model']).nonEmpty,
    updatedAt: acpTime(s['updatedAt']),
    preview: preview,
    muted: s['muted'] == true,
    mode: acpString(s['mode']),
    ended: s['status'] == 'ended',
  );
}

List<AgentThreadSummary> acpSummaries(Object? list) => [
  for (final s in acpList(list).map(acpMap))
    if (acpString(s['id']) != null) acpSummary(s),
];

/// Recent working folders, newest first, as projects (ACP has no project concept).
List<AgentProject> acpProjects(Object? sessions) {
  final seen = <String>{};
  return [
    for (final s in acpList(sessions).map(acpMap))
      if (acpString(s['cwd']) case final cwd?
          when cwd.isNotEmpty && seen.add(cwd))
        AgentProject(id: cwd, name: _basename(cwd), path: cwd),
  ];
}

AgentToolKind _toolKind(Object? v) => switch (v) {
  'shell' => AgentToolKind.shell,
  'edit' => AgentToolKind.edit,
  'read' => AgentToolKind.read,
  'search' => AgentToolKind.search,
  'web' => AgentToolKind.web,
  'mcp' => AgentToolKind.mcp,
  _ => AgentToolKind.other,
};

AgentToolStatus _toolStatus(Object? v) => switch (v) {
  'done' || 'completed' => AgentToolStatus.done,
  'failed' || 'error' => AgentToolStatus.failed,
  _ => AgentToolStatus.running,
};

/// One `Item`, or null when it cannot be shown.
AgentItem? acpItem(Object? raw) {
  final i = acpMap(raw);
  final id = acpString(i['id']);
  if (id == null || id.isEmpty) return null;
  final at = acpTime(i['at']);
  switch (i['kind']) {
    case 'user':
      return AgentUserMessage(id: id, at: at, text: acpText(i['text']) ?? '');
    case 'assistant':
      return AgentAssistantMessage(
        id: id,
        at: at,
        markdown: acpText(i['markdown'] ?? i['text']) ?? '',
        streaming: i['streaming'] == true,
      );
    case 'reasoning':
      return AgentReasoning(
        id: id,
        at: at,
        text: acpText(i['text']) ?? '',
        streaming: i['streaming'] == true,
      );
    case 'tool':
      final diff = acpText(i['diff']);
      return AgentToolCall(
        id: id,
        at: at,
        kind: _toolKind(i['toolKind']),
        title: acpString(i['title']) ?? 'Tool call',
        status: _toolStatus(i['status']),
        input: acpText(i['input']),
        output: acpText(i['output']),
        diff: diff == null || diff.isEmpty ? null : diff,
      );
    case 'permission':
      return AgentApprovalRequest(
        id: id,
        at: at,
        requestId: acpString(i['requestId']) ?? id,
        summary: acpString(i['summary']) ?? 'Permission requested',
        detail: acpText(i['detail']),
        options: [
          for (final o in acpList(i['options']).map(acpMap))
            if (acpString(o['id']) != null)
              AgentApprovalOption(
                id: o['id'] as String,
                label: acpString(o['label']) ?? o['id'] as String,
                allow: o['allow'] != false,
              ),
        ],
        resolved: acpString(i['resolved']),
      );
    case 'plan':
      return AgentPlan(
        id: id,
        at: at,
        steps: [
          for (final s in acpList(i['steps']))
            if (s is String)
              (text: s, done: false)
            else if (acpString(acpMap(s)['text']) != null)
              (
                text: acpMap(s)['text'] as String,
                done: acpMap(s)['done'] == true,
              ),
        ],
      );
    case 'notice':
      return AgentNotice(
        id: id,
        at: at,
        text: acpText(i['text']) ?? '',
        error: i['error'] == true,
      );
    default:
      // A kind from a newer host: show its text, if any, rather than dropping it silently.
      final text = acpString(i['text']) ?? acpString(i['markdown']);
      if (text == null || text.isEmpty) return null;
      return AgentNotice(id: id, at: at, text: text, error: i['error'] == true);
  }
}

/// One session's state, rebuilt from its event stream.
class AcpSessionState {
  AcpSessionState(this.id);

  final String id;
  Map<String, Object?>? summary;
  Map<String, Object?> _settings = const {};
  final _items = <String, AgentItem>{};

  /// Highest sequence number applied; sent as `since` when reconnecting.
  int? seq;

  /// Position of the first loaded item in the whole conversation: older ones are not loaded.
  int offset = 0;
  bool get hasSnapshot => summary != null;

  /// Applies one event; returns true when the state changed.
  bool apply(Map<String, Object?> event) {
    final eventSeq = acpInt(event['seq']);
    switch (event['type']) {
      case 'snapshot':
        if (event['partial'] != true) {
          _items.clear();
          offset = acpInt(event['offset']) ?? 0;
        }
        for (final raw in acpList(event['items'])) {
          _put(raw);
        }
        final s = event['summary'];
        if (s is Map) summary = acpMap(s);
        summary ??= {'id': id};
        _settings = acpMap(event['settings']);
        if (eventSeq != null) seq = eventSeq;
        return true;
      case 'item':
        if (_stale(eventSeq)) return false;
        _put(event['item']);
        if (eventSeq != null) seq = eventSeq;
        return hasSnapshot;
      case 'summary':
        if (_stale(eventSeq)) return false;
        final s = event['summary'];
        if (s is! Map) return false;
        summary = acpMap(s);
        _settings = acpMap(event['settings']);
        if (eventSeq != null) seq = eventSeq;
        return true;
      default:
        return false;
    }
  }

  // Replayed events the client already has.
  bool _stale(int? eventSeq) =>
      eventSeq != null && seq != null && eventSeq <= seq!;

  void _put(Object? raw) {
    final item = acpItem(raw);
    if (item == null) return;
    // Insert or replace by ID; a replacement keeps its place in the timeline.
    _items[item.id] = item;
  }

  /// Adds older items (oldest first) in front of the loaded ones; [newOffset] is the position
  /// of the first of them.
  void prepend(List<Object?> raw, int newOffset) {
    final older = <String, AgentItem>{};
    for (final r in raw) {
      final item = acpItem(r);
      if (item != null && !_items.containsKey(item.id)) older[item.id] = item;
    }
    final current = Map<String, AgentItem>.of(_items);
    _items
      ..clear()
      ..addAll(older)
      ..addAll(current);
    offset = newOffset < offset ? newOffset : offset;
  }

  AgentThreadState toState() {
    final s = summary ?? {'id': id};
    final command = switch ((s['providerId'], _settings['usageCommand'])) {
      ('claude', '/usage') => '/usage',
      ('codex', '/status') => '/status',
      _ => null,
    };
    return AgentThreadState(
      summary: acpSummary({'id': id, ...s}),
      items: List.unmodifiable(_items.values),
      earlierCount: offset,
      cwd: acpString(s['cwd']),
      effort: acpString(_settings['effort']).nonEmpty,
      usageCommand: command,
      canConfigure: _settings['live'] == true,
      canResume: _settings['canResume'] == true,
      models: [
        for (final m in acpList(_settings['models']).map(acpMap))
          if (acpString(m['id']) case final id? when id.isNotEmpty)
            AgentModel(id: id, label: acpString(m['label']).nonEmpty ?? id),
      ],
      effortChoices: {
        for (final e in acpList(_settings['efforts']).map(acpMap))
          if (acpString(e['id']) case final id? when id.isNotEmpty)
            id: acpString(e['label']).nonEmpty ?? id,
      },
    );
  }
}

List<AgentExternalSession> acpExternalSessions(Object? list) => [
  for (final e in acpList(list).map(acpMap))
    if (acpString(e['providerId']) != null &&
        acpString(e['sessionId']) != null &&
        acpString(e['cwd']) != null)
      AgentExternalSession(
        providerId: acpString(e['providerId'])!,
        sessionId: acpString(e['sessionId'])!,
        cwd: acpString(e['cwd'])!,
        title: acpString(e['title']),
        updatedAt: DateTime.tryParse(acpString(e['updatedAt']) ?? '')
            ?.toLocal(),
        active: e['active'] == true,
      ),
];
