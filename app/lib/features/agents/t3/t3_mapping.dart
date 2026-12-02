// Maps T3 Code's wire JSON (contracts at t3 v0.1.13, orchestration protocol 2) onto the
// Agents contract. Decoding is tolerant: unknown fields are ignored, unknown enum values fall
// back to neutral values and unknown item or event types are skipped.

import 'dart:convert';

import '../agents_backend.dart';

Map<String, Object?> asMap(Object? v) =>
    v is Map ? v.cast<String, Object?>() : const <String, Object?>{};
List<Object?> asList(Object? v) => v is List ? v : const [];
String? asString(Object? v) => v is String ? v : null;
bool asBool(Object? v) => v == true;
int? asInt(Object? v) => v is int ? v : (v is num ? v.toInt() : null);
DateTime? asTime(Object? v) =>
    v is String ? DateTime.tryParse(v)?.toUtc() : null;

// ---------------------------------------------------------------------------------------------
// Providers and usage limits
// ---------------------------------------------------------------------------------------------

const _reasoningOptionIds = {
  'reasoningEffort',
  'effort',
  'reasoning',
  'thought_level',
};

/// The select option that controls reasoning effort on a model, if it has one.
Map<String, Object?>? reasoningDescriptor(Map<String, Object?> model) {
  final descriptors = asList(asMap(model['capabilities'])['optionDescriptors']);
  for (final d in descriptors.map(asMap)) {
    if (d['type'] != 'select') continue;
    if (d['role'] == 'reasoning' || _reasoningOptionIds.contains(d['id'])) {
      return d;
    }
  }
  return null;
}

List<String> _efforts(Map<String, Object?> model) {
  final d = reasoningDescriptor(model);
  if (d == null) return const [];
  return [
    for (final o in asList(d['options']).map(asMap))
      if (asString(o['id']) != null) o['id'] as String,
  ];
}

AgentProvider providerFromJson(Map<String, Object?> p) {
  final id = asString(p['instanceId']) ?? asString(p['driver']) ?? 'unknown';
  final status = asString(p['status']);
  final auth = asMap(p['auth']);
  final installed = asBool(p['installed']);
  final enabled = p['enabled'] != false;
  final authStatus = asString(auth['status']);
  final ready =
      installed &&
      enabled &&
      status == 'ready' &&
      authStatus != 'unauthenticated';
  final models = <AgentModel>[];
  String? defaultModel;
  final efforts = <String>[];
  for (final m in asList(p['models']).map(asMap)) {
    final slug = asString(m['slug']);
    if (slug == null) continue;
    final e = _efforts(m);
    models.add(
      AgentModel(id: slug, label: asString(m['name']) ?? slug, efforts: e),
    );
    if (m['isDefault'] == true && defaultModel == null) defaultModel = slug;
    for (final x in e) {
      if (!efforts.contains(x)) efforts.add(x);
    }
  }
  String? message = asString(p['message']) ?? asString(p['unavailableReason']);
  if (message == null &&
      installed &&
      enabled &&
      authStatus == 'unauthenticated') {
    message = 'Sign in required';
  }
  if (message == null && !installed) message = 'Not installed';
  return AgentProvider(
    id: id,
    label: asString(p['displayName']) ?? id,
    installed: installed,
    ready: ready,
    version: asString(p['version']),
    models: models,
    defaultModel: defaultModel ?? (models.isEmpty ? null : models.first.id),
    efforts: efforts,
    usage: usageFromJson(asMap(p['usageLimits'])),
    message: message,
  );
}

List<AgentUsageWindow> usageFromJson(Map<String, Object?> limits) {
  final checked = asString(limits['checkedAt']);
  final out = <AgentUsageWindow>[];
  for (final w in asList(limits['windows']).map(asMap)) {
    final kind = asString(w['kind']);
    final mins = asInt(w['windowDurationMins']);
    final raw = asString(w['label']);
    final label = switch (kind) {
      'session' when mins == 300 || mins == null => '5h',
      'weekly' => 'Weekly',
      'monthly' => 'Monthly',
      _ => raw ?? kind ?? 'Limit',
    };
    final used = w['usedPercent'];
    out.add(
      AgentUsageWindow(
        label: label,
        usedPercent: used is num
            ? used.toDouble().clamp(0, 100).toDouble()
            : null,
        resetsAt: asTime(w['resetsAt']),
        source: checked == null ? null : 'T3 at $checked',
      ),
    );
  }
  return out;
}

// ---------------------------------------------------------------------------------------------
// Projects and the thread list (`orchestration.subscribeShell`)
// ---------------------------------------------------------------------------------------------

AgentProject projectFromJson(Map<String, Object?> p) => AgentProject(
  id: asString(p['id']) ?? '',
  name: asString(p['title']) ?? '',
  path: asString(p['workspaceRoot']) ?? '',
);

const _liveRunStatuses = {
  'queued',
  'preparing',
  'starting',
  'running',
  'waiting',
};

AgentThreadStatus shellStatus(Map<String, Object?> t) {
  if (t['archivedAt'] != null) return AgentThreadStatus.archived;
  if (t['pendingRuntimeRequest'] != null) {
    return AgentThreadStatus.waitingApproval;
  }
  final status = asString(t['status']);
  if (_liveRunStatuses.contains(status) || t['activityRunStatus'] != null) {
    return AgentThreadStatus.running;
  }
  if (status == 'failed') return AgentThreadStatus.error;
  return AgentThreadStatus.idle;
}

String? modelOf(Object? selection) => asString(asMap(selection)['model']);

AgentThreadSummary shellThreadSummary(
  Map<String, Object?> t,
  Map<String, Map<String, Object?>> projects,
) {
  final latest = asMap(t['latestVisibleMessage']);
  final preview = asString(latest['text']);
  return AgentThreadSummary(
    id: asString(t['id']) ?? '',
    title: asString(t['title']) ?? 'Untitled',
    providerId: asString(t['providerInstanceId']) ?? '',
    status: shellStatus(t),
    projectName: asString(projects[asString(t['projectId'])]?['title']),
    model: modelOf(t['modelSelection']),
    updatedAt: asTime(t['updatedAt']),
    preview: preview == null ? null : _excerpt(preview),
  );
}

String _excerpt(String s) {
  final one = s.replaceAll(RegExp(r'\s+'), ' ').trim();
  return one.length <= 200 ? one : '${one.substring(0, 199)}…';
}

/// The shell state: projects and active threads, kept current from stream items.
class T3ShellState {
  final projects = <String, Map<String, Object?>>{};
  final threads = <String, Map<String, Object?>>{};
  bool hasSnapshot = false;
  int sequence = 0;

  /// Applies one `subscribeShell` item; returns true when the visible state changed.
  bool apply(Object? raw) {
    final item = asMap(raw);
    final seq = asInt(item['sequence']);
    if (seq != null && seq > sequence) sequence = seq;
    switch (item['kind']) {
      case 'snapshot':
        final s = asMap(item['snapshot']);
        projects.clear();
        threads.clear();
        for (final p in asList(s['projects']).map(asMap)) {
          final id = asString(p['id']);
          if (id != null) projects[id] = p;
        }
        for (final t in asList(s['threads']).map(asMap)) {
          final id = asString(t['id']);
          if (id != null && t['deletedAt'] == null) threads[id] = t;
        }
        sequence = asInt(s['snapshotSequence']) ?? sequence;
        hasSnapshot = true;
        return true;
      case 'project.updated':
        final p = asMap(item['project']);
        final id = asString(p['id']);
        if (id == null) return false;
        if (p['deletedAt'] != null || p['archivedAt'] != null) {
          return projects.remove(id) != null;
        }
        projects[id] = p;
        return true;
      case 'project.removed':
        return projects.remove(asString(item['projectId'])) != null;
      case 'thread.updated':
        final t = asMap(item['thread']);
        final id = asString(t['id']);
        if (id == null) return false;
        if (item['location'] == 'archive' || t['deletedAt'] != null) {
          return threads.remove(id) != null;
        }
        threads[id] = t;
        return true;
      case 'thread.removed':
        if (item['location'] == 'archive') return false;
        return threads.remove(asString(item['threadId'])) != null;
      default:
        // `synchronized`, `snapshot-required` and kinds added later.
        return false;
    }
  }

  List<AgentThreadSummary> summaries() {
    final list = [
      for (final t in threads.values) shellThreadSummary(t, projects),
    ];
    list.sort((a, b) {
      final ta = a.updatedAt, tb = b.updatedAt;
      if (ta == null || tb == null) {
        return ta == null ? (tb == null ? 0 : 1) : -1;
      }
      return tb.compareTo(ta);
    });
    return list;
  }

  List<AgentProject> projectList() => [
    for (final p in projects.values) projectFromJson(p),
  ];
}

// ---------------------------------------------------------------------------------------------
// One thread (`orchestration.subscribeThread`)
// ---------------------------------------------------------------------------------------------

const _approvalKinds = {
  'command',
  'file-read',
  'file-change',
  'mcp-elicitation',
  'permission',
};

/// Thread projection kept current from `subscribeThread` items.
class T3ThreadState {
  T3ThreadState(this.threadId);

  final String threadId;
  Map<String, Object?> thread = const {};
  final runs = <String, Map<String, Object?>>{};
  final requests = <String, Map<String, Object?>>{};
  final items = <String, Map<String, Object?>>{};
  final providerTurns = <String, Map<String, Object?>>{};
  String? projectName;
  String? cwd;

  /// The working directory the provider session reports, when the project is not known.
  String? sessionCwd;
  bool hasSnapshot = false;
  int sequence = 0;

  /// Applies one stream item; returns true when the state changed.
  bool apply(Object? raw) {
    final item = asMap(raw);
    switch (item['kind']) {
      case 'snapshot':
        _loadProjection(asMap(item['projection']));
        sequence = asInt(item['snapshotSequence']) ?? sequence;
        hasSnapshot = true;
        return true;
      case 'event':
        final seq = asInt(item['sequence']);
        if (seq != null && seq > sequence) sequence = seq;
        return applyEvent(asMap(item['event']));
      default:
        // `synchronized`, `unknown-event` and kinds added later.
        final seq = asInt(item['sequence']);
        if (seq != null && seq > sequence) sequence = seq;
        return false;
    }
  }

  void _loadProjection(Map<String, Object?> p) {
    thread = asMap(p['thread']);
    runs.clear();
    requests.clear();
    items.clear();
    providerTurns.clear();
    for (final r in asList(p['runs']).map(asMap)) {
      _put(runs, r);
    }
    for (final r in asList(p['runtimeRequests']).map(asMap)) {
      _put(requests, r);
    }
    for (final r in asList(p['providerSessions']).map(asMap)) {
      sessionCwd = asString(r['cwd']) ?? sessionCwd;
    }
    for (final r in asList(p['providerTurns']).map(asMap)) {
      _put(providerTurns, r);
    }
    final visible = asList(p['visibleTurnItems']);
    if (visible.isNotEmpty) {
      final rows = visible.map(asMap).toList()
        ..sort(
          (a, b) =>
              (asInt(a['position']) ?? 0).compareTo(asInt(b['position']) ?? 0),
        );
      for (final row in rows) {
        _put(items, asMap(row['item']));
      }
    } else {
      final local = asList(p['turnItems']).map(asMap).toList()
        ..sort(
          (a, b) =>
              (asInt(a['ordinal']) ?? 0).compareTo(asInt(b['ordinal']) ?? 0),
        );
      for (final i in local) {
        _put(items, i);
      }
    }
  }

  static void _put(
    Map<String, Map<String, Object?>> into,
    Map<String, Object?> v,
  ) {
    final id = asString(v['id']);
    if (id != null) into[id] = v;
  }

  bool applyEvent(Map<String, Object?> event) {
    final type = asString(event['type']) ?? '';
    final payload = asMap(event['payload']);
    if (type.startsWith('thread.') && payload['id'] == threadId) {
      thread = payload;
      return true;
    }
    switch (type) {
      case 'run.created':
      case 'run.updated':
        _put(runs, payload);
        return true;
      case 'runtime-request.updated':
        _put(requests, payload);
        return true;
      case 'turn-item.updated':
        // Items of other threads (subagent children) belong to their own streams.
        final owner = asString(payload['threadId']);
        if (owner != null &&
            owner != threadId &&
            !items.containsKey(payload['id'])) {
          return false;
        }
        _put(items, payload);
        return true;
      case 'provider-session.attached':
      case 'provider-session.updated':
        final c = asString(payload['cwd']);
        if (c == null || c == sessionCwd) return false;
        sessionCwd = c;
        return true;
      case 'provider-turn.updated':
        _put(providerTurns, payload);
        return true;
      default:
        return false;
    }
  }

  AgentThreadStatus get status {
    if (thread['archivedAt'] != null) return AgentThreadStatus.archived;
    if (requests.values.any(
      (r) =>
          r['status'] == 'pending' &&
          (_approvalKinds.contains(r['kind']) || r['kind'] == 'user_input'),
    )) {
      return AgentThreadStatus.waitingApproval;
    }
    Map<String, Object?>? latest;
    for (final r in runs.values) {
      if (latest == null ||
          (asInt(r['ordinal']) ?? 0) >= (asInt(latest['ordinal']) ?? 0)) {
        latest = r;
      }
    }
    final s = asString(latest?['status']);
    if (_liveRunStatuses.contains(s)) return AgentThreadStatus.running;
    if (s == 'failed') return AgentThreadStatus.error;
    return AgentThreadStatus.idle;
  }

  AgentThreadState toState() {
    final timeline = <AgentItem>[];
    String? preview;
    for (final raw in items.values) {
      final item = turnItemToAgentItem(raw, requests);
      if (item == null) continue;
      timeline.add(item);
      if (item is AgentAssistantMessage) preview = item.markdown;
      if (item is AgentUserMessage) preview = item.text;
    }
    ({int input, int cachedInput, int output})? usage;
    var input = 0, cached = 0, output = 0;
    var any = false;
    for (final t in providerTurns.values) {
      final u = asMap(t['tokenUsage']);
      if (u.isEmpty) continue;
      any = true;
      input += asInt(u['inputTokens']) ?? 0;
      cached += asInt(u['cachedInputTokens']) ?? 0;
      output += asInt(u['outputTokens']) ?? 0;
    }
    if (any) usage = (input: input, cachedInput: cached, output: output);
    final selection = asMap(thread['modelSelection']);
    String? effort;
    for (final o in asList(selection['options']).map(asMap)) {
      if (_reasoningOptionIds.contains(o['id'])) effort = asString(o['value']);
    }
    return AgentThreadState(
      summary: AgentThreadSummary(
        id: threadId,
        title: asString(thread['title']) ?? 'Untitled',
        providerId: asString(thread['providerInstanceId']) ?? '',
        status: status,
        projectName: projectName,
        model: asString(selection['model']),
        updatedAt: asTime(thread['updatedAt']),
        preview: preview == null ? null : _excerpt(preview),
      ),
      items: timeline,
      cwd: asString(thread['worktreePath']) ?? cwd ?? sessionCwd,
      effort: effort,
      tokenUsage: usage,
    );
  }
}

AgentToolStatus _toolStatus(Map<String, Object?> item) {
  switch (item['status']) {
    case 'pending':
    case 'running':
    case 'waiting':
      return AgentToolStatus.running;
    case 'failed':
    case 'cancelled':
    case 'interrupted':
      return AgentToolStatus.failed;
    default:
      return AgentToolStatus.done;
  }
}

String? _jsonText(Object? v) {
  if (v == null) return null;
  if (v is String) return v;
  try {
    return const JsonEncoder.withIndent('  ').convert(v);
  } catch (_) {
    return v.toString();
  }
}

const defaultApprovalOptions = [
  AgentApprovalOption(id: 'accept', label: 'Allow once'),
  AgentApprovalOption(id: 'acceptForSession', label: 'Allow session'),
  AgentApprovalOption(id: 'decline', label: 'Decline', allow: false),
];

/// One T3 turn item as a timeline entry; null for items with nothing to show.
AgentItem? turnItemToAgentItem(
  Map<String, Object?> item,
  Map<String, Map<String, Object?>> requests,
) {
  final id = asString(item['id']) ?? '';
  final at = asTime(item['startedAt']) ?? asTime(item['updatedAt']);
  final title = asString(item['title']);
  switch (item['type']) {
    case 'user_message':
      return AgentUserMessage(
        id: id,
        at: at,
        text: asString(item['text']) ?? '',
      );
    case 'assistant_message':
      return AgentAssistantMessage(
        id: id,
        at: at,
        markdown: asString(item['text']) ?? '',
        streaming: asBool(item['streaming']),
      );
    case 'reasoning':
      return AgentReasoning(
        id: id,
        at: at,
        text: asString(item['text']) ?? '',
        streaming: asBool(item['streaming']),
      );
    case 'proposed_plan':
      return AgentAssistantMessage(
        id: id,
        at: at,
        markdown: asString(item['markdown']) ?? '',
        streaming: asBool(item['streaming']),
      );
    case 'todo_list':
      return AgentPlan(
        id: id,
        at: at,
        steps: [
          for (final s in asList(item['steps']).map(asMap))
            (text: asString(s['text']) ?? '', done: s['status'] == 'completed'),
        ],
      );
    case 'command_execution':
      var status = _toolStatus(item);
      final exit = asInt(item['exitCode']);
      if (status == AgentToolStatus.done &&
          ((exit != null && exit != 0) ||
              item['outputIndicatesFailure'] == true)) {
        status = AgentToolStatus.failed;
      }
      final input = asString(item['input']);
      return AgentToolCall(
        id: id,
        at: at,
        kind: AgentToolKind.shell,
        title: title ?? input ?? 'Command',
        status: status,
        input: input,
        output: asString(item['output']),
      );
    case 'file_change':
      final file = asString(item['fileName']) ?? '';
      return AgentToolCall(
        id: id,
        at: at,
        kind: AgentToolKind.edit,
        title: title ?? file,
        status: _toolStatus(item),
        input: file,
        // Codex reports adds and deletes without content; list them so the change still shows.
        output: _lines(
          asList(item['changes'])
              .map(asMap)
              .map(
                (c) => [
                  asString(c['operation']),
                  asString(c['oldPath']),
                  asString(c['path']),
                ].whereType<String>().join(' '),
              ),
        ),
        diff: asString(item['diffStr']) ?? _synthDiff(file, item),
      );
    case 'file_search':
      return AgentToolCall(
        id: id,
        at: at,
        kind: AgentToolKind.search,
        title: title ?? asString(item['pattern']) ?? 'Search',
        status: _toolStatus(item),
        input: asString(item['pattern']),
        output: _lines(
          asList(item['results']).map(asMap).map((r) {
            final line = asInt(r['line']);
            final preview = asString(r['preview']);
            return '${r['fileName']}${line == null ? '' : ':$line'}'
                '${preview == null ? '' : '  $preview'}';
          }),
        ),
      );
    case 'web_search':
      return AgentToolCall(
        id: id,
        at: at,
        kind: AgentToolKind.web,
        title: title ?? asList(item['patterns']).whereType<String>().join(', '),
        status: _toolStatus(item),
        input: _lines(asList(item['patterns']).whereType<String>()),
        output: _lines(
          asList(item['results'])
              .map(asMap)
              .map(
                (r) => [r['title'], r['url']].whereType<String>().join(' — '),
              ),
        ),
      );
    case 'dynamic_tool':
      final name = asString(item['toolName']);
      final surface = asString(item['toolSurface']) ?? '';
      final isMcp = surface.contains('mcp') || (name ?? '').startsWith('mcp');
      return AgentToolCall(
        id: id,
        at: at,
        kind: isMcp ? AgentToolKind.mcp : AgentToolKind.other,
        title: title ?? name ?? 'Tool',
        status: _toolStatus(item),
        input: _jsonText(item['input']),
        output: _jsonText(item['output']),
      );
    case 'subagent':
      return AgentToolCall(
        id: id,
        at: at,
        kind: AgentToolKind.other,
        title: title ?? 'Subagent',
        status: _toolStatus(item),
        input: asString(item['prompt']),
        output: asString(item['result']) ?? asString(item['progress']),
      );
    case 'approval_request':
      final requestId = asString(item['requestId']) ?? '';
      final request = requests[requestId];
      final options = [
        for (final o in asList(item['options']).map(asMap))
          if (asString(o['decision']) != null)
            AgentApprovalOption(
              id: o['decision'] as String,
              label: asString(o['label']) ?? o['decision'] as String,
              allow: (o['decision'] as String).startsWith('accept'),
            ),
      ];
      String? resolved;
      if (request != null && request['status'] != 'pending') {
        resolved = asString(request['decision']) ?? asString(request['status']);
      } else if (request == null &&
          const {
            'completed',
            'failed',
            'cancelled',
            'interrupted',
          }.contains(item['status'])) {
        resolved = asString(item['status']);
      }
      final kind = asString(item['requestKind']);
      return AgentApprovalRequest(
        id: id,
        at: at,
        requestId: requestId,
        summary:
            asString(item['prompt']) ??
            title ??
            asString(item['appName']) ??
            'Approve ${kind ?? 'action'}',
        detail: asString(item['reason']),
        options: options.isEmpty ? defaultApprovalOptions : options,
        resolved: resolved,
      );
    case 'user_input_request':
      final requestId = asString(item['requestId']) ?? '';
      final request = requests[requestId];
      final questions = <AgentQuestion>[
        for (final q in asList(item['questions']).map(asMap))
          if (asString(q['id']) != null)
            AgentQuestion(
              id: q['id'] as String,
              question:
                  asString(q['question']) ??
                  asString(q['header']) ??
                  'Question',
              header: asString(q['header']),
              options: [
                for (final o in asList(q['options']).map(asMap))
                  if (asString(o['label']) != null)
                    AgentQuestionOption(
                      label: o['label'] as String,
                      description: asString(o['description']),
                      value: asString(o['value']),
                    ),
              ],
              multiSelect: q['multiSelect'] == true,
              allowCustomAnswer: q['allowCustomAnswer'] != false,
              initialAnswer: asString(q['initialAnswer']),
              required: q['required'] != false,
            ),
      ];
      Map<String, String>? answered;
      final status = asString(request?['status']);
      if (request != null && status != 'pending') {
        final answers = asMap(request['answers']);
        answered = answers.isNotEmpty
            ? {
                for (final e in answers.entries)
                  e.key: e.value is List
                      ? (e.value as List).join(', ')
                      : '${e.value}',
              }
            : {'_status': status ?? 'answered'};
      } else if (request == null &&
          const {
            'completed',
            'failed',
            'cancelled',
            'interrupted',
          }.contains(item['status'])) {
        answered = {'_status': asString(item['status']) ?? 'closed'};
      }
      return AgentUserInputRequest(
        id: id,
        at: at,
        requestId: requestId,
        questions: questions,
        answered: answered,
        answerByMessage: item['responseMode'] == 'message',
      );
    case 'error':
      final failure = asMap(item['failure']);
      return AgentNotice(
        id: id,
        at: at,
        text: asString(failure['message']) ?? title ?? 'Error',
        error: true,
      );
    case 'system_notice':
      return AgentNotice(
        id: id,
        at: at,
        text: asString(item['message']) ?? '',
        error: item['level'] == 'error',
      );
    case 'notification':
      return AgentNotice(
        id: id,
        at: at,
        text: asString(item['summary']) ?? title ?? '',
      );
    case 'run_interrupt_request':
    case 'run_interrupt_result':
      return AgentNotice(
        id: id,
        at: at,
        text: asString(item['message']) ?? 'Interrupted',
      );
    case 'compaction':
      return AgentNotice(
        id: id,
        at: at,
        text: asString(item['summary']) ?? 'Context compacted',
      );
    default:
      // checkpoint, handoff, fork, thread_created, secret/link/feedback requests and types
      // added after protocol 2's v0.1.13.
      return null;
  }
}

String? _lines(Iterable<String> lines) {
  final l = lines.where((s) => s.isNotEmpty).toList();
  return l.isEmpty ? null : l.join('\n');
}

String? _synthDiff(String file, Map<String, Object?> item) {
  final oldStr = asString(item['oldStr']);
  final newStr = asString(item['newStr']);
  if (oldStr == null && newStr == null) return null;
  final b = StringBuffer('--- a/$file\n+++ b/$file\n');
  if (oldStr != null && oldStr.isNotEmpty) {
    for (final l in const LineSplitter().convert(oldStr)) {
      b.writeln('-$l');
    }
  }
  if (newStr != null && newStr.isNotEmpty) {
    for (final l in const LineSplitter().convert(newStr)) {
      b.writeln('+$l');
    }
  }
  return b.toString();
}
