// Debug-only demo data for the Agents tab, so the UI can be exercised on a device without an
// agent server. Only reachable from the tab when `kDebugMode` is true; nothing here touches the
// network or the file system.

import 'dart:async';

import '../agents_backend.dart';

class DemoAgentsDirectory implements AgentsDirectory {
  final _backends = <String, DemoAgentsBackend>{};

  @override
  Future<List<AgentHost>> hosts() async => const [
    AgentHost(
      deviceId: 'local',
      name: 'This device (demo)',
      available: true,
      detail: 'Demo data',
    ),
    AgentHost(
      deviceId: 'demo-laptop',
      name: 'Laptop (demo)',
      available: true,
      detail: 'Demo · LAN',
    ),
    AgentHost(
      deviceId: 'demo-desktop',
      name: 'Desktop (demo)',
      detail: 'No agent server answered',
    ),
  ];

  @override
  AgentsBackend open(AgentHost host) =>
      _backends.putIfAbsent(host.deviceId, DemoAgentsBackend.new);
}

class DemoAgentsBackend implements AgentsBackend {
  DemoAgentsBackend() {
    final now = DateTime.now();
    _add(
      AgentThreadState(
        summary: AgentThreadSummary(
          id: 'demo-1',
          title: 'Fix flaky relay reconnect test',
          providerId: 'claudeAgent',
          status: AgentThreadStatus.idle,
          projectName: 'covey',
          model: 'Opus',
          updatedAt: now.subtract(const Duration(minutes: 42)),
          preview: 'The reconnect test now waits for the relay session.',
        ),
        cwd: '/home/demo/covey',
        items: [
          const AgentUserMessage(
            id: 'u1',
            text: 'The relay reconnect test is flaky. Find out why and fix it.',
          ),
          const AgentReasoning(
            id: 'r1',
            text:
                'The test closes the socket before the session is registered.',
          ),
          const AgentToolCall(
            id: 't1',
            kind: AgentToolKind.shell,
            title: 'go test ./internal/relay -run Reconnect -count=20',
            status: AgentToolStatus.done,
            input: 'go test ./internal/relay -run Reconnect -count=20',
            output: '--- FAIL: TestReconnect (0.31s)\nFAIL\nexit status 1',
          ),
          const AgentToolCall(
            id: 't2',
            kind: AgentToolKind.edit,
            title: 'Edit internal/relay/reconnect_test.go',
            status: AgentToolStatus.done,
            diff:
                'diff --git a/internal/relay/reconnect_test.go b/internal/relay/reconnect_test.go\n'
                '--- a/internal/relay/reconnect_test.go\n'
                '+++ b/internal/relay/reconnect_test.go\n'
                '@@ -41,7 +41,8 @@ func TestReconnect(t *testing.T) {\n'
                ' \tsrv := newTestRelay(t)\n'
                ' \tc := dial(t, srv)\n'
                '-\tc.Close()\n'
                '+\twaitRegistered(t, srv, c.ID())\n'
                '+\tc.Close()\n'
                ' \tc2 := dial(t, srv)\n',
          ),
          const AgentAssistantMessage(
            id: 'a1',
            markdown:
                'The test closed the first connection **before** the relay registered it, '
                'so the second dial sometimes raced the cleanup.\n\n'
                '- Added `waitRegistered` before closing\n'
                '- Ran the test 20 times: all pass\n\n'
                '```sh\ngo test ./internal/relay -run Reconnect -count=20\n```',
          ),
        ],
      ),
    );
    _add(
      AgentThreadState(
        summary: AgentThreadSummary(
          id: 'demo-2',
          title: 'Add XXH64 check to folder sync',
          providerId: 'codex',
          status: AgentThreadStatus.waitingApproval,
          projectName: 'covey',
          model: 'gpt-5-codex',
          updatedAt: now.subtract(const Duration(minutes: 3)),
        ),
        cwd: '/home/demo/covey',
        items: [
          const AgentUserMessage(
            id: 'u1',
            text: 'Verify every synced file with XXH64 on the target.',
          ),
          const AgentPlan(
            id: 'p1',
            steps: [
              (text: 'Find the sync write path', done: true),
              (text: 'Hash on the target after rename', done: false),
              (text: 'Add an interrupted-transfer test', done: false),
            ],
          ),
          const AgentApprovalRequest(
            id: 'ap1',
            requestId: 'req-1',
            summary: 'Run go test ./internal/sync/...',
            detail: 'go test ./internal/sync/... -count=1',
            options: [
              AgentApprovalOption(id: 'accept', label: 'Allow once'),
              AgentApprovalOption(
                id: 'acceptForSession',
                label: 'Allow for this session',
              ),
              AgentApprovalOption(
                id: 'decline',
                label: 'Decline',
                allow: false,
              ),
            ],
          ),
        ],
      ),
    );
  }

  final _states = <String, AgentThreadState>{};
  final _threadEvents = StreamController<List<AgentThreadSummary>>.broadcast();
  final _stateEvents = StreamController<AgentThreadState>.broadcast();
  final _timers = <Timer>[];
  var _counter = 0;

  void _add(AgentThreadState s) => _states[s.summary.id] = s;

  List<AgentThreadSummary> get _summaries {
    final list = _states.values.map((s) => s.summary).toList();
    list.sort(
      (a, b) =>
          (b.updatedAt ?? DateTime(0)).compareTo(a.updatedAt ?? DateTime(0)),
    );
    return list;
  }

  void _emit(AgentThreadState s) {
    _states[s.summary.id] = s;
    _stateEvents.add(s);
    _threadEvents.add(_summaries);
  }

  AgentThreadState _with(
    AgentThreadState s, {
    List<AgentItem>? items,
    AgentThreadStatus? status,
    String? preview,
    bool? muted,
  }) {
    final sum = s.summary;
    return AgentThreadState(
      summary: AgentThreadSummary(
        id: sum.id,
        title: sum.title,
        providerId: sum.providerId,
        status: status ?? sum.status,
        projectName: sum.projectName,
        model: sum.model,
        updatedAt: DateTime.now(),
        preview: preview ?? sum.preview,
        muted: muted ?? sum.muted,
      ),
      items: items ?? s.items,
      cwd: s.cwd,
      effort: s.effort,
    );
  }

  @override
  Future<void> connect() async {}

  @override
  Future<List<AgentProvider>> providers({bool refresh = false}) async {
    final now = DateTime.now();
    return [
      AgentProvider(
        id: 'claudeAgent',
        label: 'Claude',
        installed: true,
        ready: true,
        version: '2.1.334',
        models: const [
          AgentModel(
            id: 'opus',
            label: 'Opus',
            efforts: ['low', 'medium', 'high'],
          ),
          AgentModel(id: 'sonnet', label: 'Sonnet'),
        ],
        defaultModel: 'opus',
        usage: [
          AgentUsageWindow(
            label: '5h',
            usedPercent: 42,
            resetsAt: now.add(const Duration(hours: 2, minutes: 10)),
            source: 'demo data',
          ),
          AgentUsageWindow(
            label: 'Weekly',
            usedPercent: 76,
            resetsAt: now.add(const Duration(days: 3, hours: 4)),
            source: 'demo data',
          ),
        ],
      ),
      const AgentProvider(
        id: 'codex',
        label: 'Codex',
        installed: true,
        ready: true,
        version: '0.172.0',
        models: [AgentModel(id: 'gpt-5-codex', label: 'gpt-5-codex')],
        efforts: ['minimal', 'low', 'medium', 'high'],
        usage: [
          AgentUsageWindow(label: '5h'),
          AgentUsageWindow(label: 'Weekly', usedPercent: 93),
        ],
      ),
      const AgentProvider(
        id: 'antigravity',
        label: 'Antigravity',
        installed: true,
        ready: false,
        version: '1.5.21',
        message: 'Sign in required',
      ),
      const AgentProvider(
        id: 'qwen',
        label: 'Qwen',
        installed: false,
        ready: false,
        message: 'Not installed',
      ),
    ];
  }

  @override
  Future<List<AgentProject>> projects() async => const [
    AgentProject(id: 'p-covey', name: 'covey', path: '/home/demo/covey'),
    AgentProject(id: 'p-site', name: 'site', path: '/home/demo/site'),
  ];

  @override
  Future<({String path, List<String> directories})> listDirectories(
    String? path,
  ) async {
    final p = path ?? '/home/demo';
    return (
      path: p,
      directories: p == '/home/demo'
          ? const ['covey', 'site', 'notes']
          : p == '/'
          ? const ['home', 'tmp']
          : p == '/home'
          ? const ['demo']
          : const <String>[],
    );
  }

  @override
  Stream<List<AgentThreadSummary>> threads() async* {
    yield _summaries;
    yield* _threadEvents.stream;
  }

  @override
  Stream<AgentThreadState> watchThread(String threadId) async* {
    final s = _states[threadId];
    if (s != null) yield s;
    yield* _stateEvents.stream.where((s) => s.summary.id == threadId);
  }

  @override
  Future<String> startThread(AgentStartRequest request) async {
    final id = 'demo-new-${++_counter}';
    _emit(
      AgentThreadState(
        summary: AgentThreadSummary(
          id: id,
          title: request.prompt.split('\n').first,
          providerId: request.providerId,
          status: AgentThreadStatus.running,
          projectName: request.cwd.split('/').last,
          model: request.model,
          updatedAt: DateTime.now(),
        ),
        cwd: request.cwd,
        effort: request.effort,
        items: [AgentUserMessage(id: 'u0', text: request.prompt)],
      ),
    );
    _simulateTurn(id);
    return id;
  }

  void _simulateTurn(String id) {
    const reply =
        'Looking at the project now.\n\n'
        '## What I found\n\n'
        'The folder has a `go.mod` and a Flutter app under `app/`. '
        'I will run the focused tests first:\n\n'
        '1. `go test ./internal/...`\n'
        '2. `flutter test test/agents_ui_test.dart`\n\n'
        'Everything **passes** on this demo host.';
    final words = reply.split(' ');
    var step = 0;
    final t = Timer.periodic(const Duration(milliseconds: 120), (timer) {
      final s = _states[id];
      if (s == null || s.summary.status != AgentThreadStatus.running) {
        timer.cancel();
        return;
      }
      step++;
      final items = [...s.items];
      if (step == 1) {
        items.add(
          const AgentToolCall(
            id: 'tool-1',
            kind: AgentToolKind.shell,
            title: 'ls -la',
            status: AgentToolStatus.running,
            input: 'ls -la',
          ),
        );
      } else if (step == 4) {
        items[items.indexWhere((i) => i.id == 'tool-1')] = const AgentToolCall(
          id: 'tool-1',
          kind: AgentToolKind.shell,
          title: 'ls -la',
          status: AgentToolStatus.done,
          input: 'ls -la',
          output: 'app\ncmd\ndocs\ngo.mod\ninternal',
        );
      } else if (step > 4) {
        final n = (step - 4).clamp(0, words.length);
        final done = n >= words.length;
        items.removeWhere((i) => i.id == 'reply');
        items.add(
          AgentAssistantMessage(
            id: 'reply',
            markdown: words.take(n).join(' '),
            streaming: !done,
          ),
        );
        if (done) {
          timer.cancel();
          _emit(
            _with(
              s,
              items: items,
              status: AgentThreadStatus.idle,
              preview: 'Everything passes on this demo host.',
            ),
          );
          return;
        }
      }
      _emit(_with(s, items: items));
    });
    _timers.add(t);
  }

  @override
  Future<void> sendMessage(String threadId, String text) async {
    final s = _states[threadId];
    if (s == null) throw StateError('unknown thread');
    _emit(
      _with(
        s,
        items: [
          ...s.items.where((i) => i.id != 'reply'),
          AgentUserMessage(id: 'u${++_counter}', text: text),
        ],
        status: AgentThreadStatus.running,
      ),
    );
    _simulateTurn(threadId);
  }

  @override
  Future<void> respondToApproval(
    String threadId,
    String requestId,
    String optionId,
  ) async {
    final s = _states[threadId];
    if (s == null) return;
    final items = [
      for (final i in s.items)
        if (i is AgentApprovalRequest && i.requestId == requestId)
          AgentApprovalRequest(
            id: i.id,
            requestId: i.requestId,
            summary: i.summary,
            detail: i.detail,
            options: i.options,
            resolved: optionId,
          )
        else
          i,
    ];
    final allowed = optionId != 'decline';
    _emit(
      _with(
        s,
        items: [
          ...items,
          AgentNotice(
            id: 'n${++_counter}',
            text: allowed ? 'Approved' : 'Declined; the agent will stop.',
          ),
        ],
        status: allowed ? AgentThreadStatus.running : AgentThreadStatus.idle,
      ),
    );
    if (allowed) _simulateTurn(threadId);
  }

  Future<void> _resolveQuestion(
    String threadId,
    String requestId,
    Map<String, String> answered,
  ) async {
    final s = _states[threadId];
    if (s == null) return;
    _emit(
      _with(
        s,
        items: [
          for (final i in s.items)
            if (i is AgentUserInputRequest && i.requestId == requestId)
              AgentUserInputRequest(
                id: i.id,
                requestId: i.requestId,
                questions: i.questions,
                answered: answered,
              )
            else
              i,
        ],
        status: AgentThreadStatus.running,
      ),
    );
    _simulateTurn(threadId);
  }

  @override
  Future<void> answerQuestions(
    String threadId,
    String requestId,
    Map<String, Object> answers,
  ) => _resolveQuestion(threadId, requestId, {
    for (final e in answers.entries)
      e.key: e.value is List ? (e.value as List).join(', ') : '${e.value}',
  });

  @override
  Future<void> dismissQuestions(String threadId, String requestId) =>
      _resolveQuestion(threadId, requestId, {'_status': 'dismissed'});

  @override
  Future<void> interrupt(String threadId) async {
    final s = _states[threadId];
    if (s == null) return;
    _emit(
      _with(
        s,
        items: [
          ...s.items.map(
            (i) => i is AgentAssistantMessage && i.streaming
                ? AgentAssistantMessage(id: i.id, markdown: i.markdown)
                : i,
          ),
          AgentNotice(id: 'n${++_counter}', text: 'Interrupted'),
        ],
        status: AgentThreadStatus.idle,
      ),
    );
  }

  @override
  Future<void> setMuted(String threadId, bool muted) async {
    final s = _states[threadId];
    if (s == null) return;
    _emit(_with(s, muted: muted));
  }

  @override
  Future<void> loadEarlier(String threadId) async {}

  @override
  void setActive(bool active) {}

  @override
  Uri webAppUrl() => Uri.parse('http://127.0.0.1/demo/');

  @override
  Future<void> close() async {
    for (final t in _timers) {
      t.cancel();
    }
    _timers.clear();
  }
}
