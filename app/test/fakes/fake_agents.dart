// Controllable fakes of the Agents contract for widget tests.

import 'dart:async';

import 'package:covey/features/agents/agents_backend.dart';

class FakeAgentsDirectory implements AgentsDirectory {
  FakeAgentsDirectory({
    List<AgentHost>? hosts,
    this.hostsError,
    Map<String, FakeAgentsBackend>? backends,
  }) : hostList =
           hosts ??
           const [
             AgentHost(deviceId: 'local', name: 'This phone', available: true),
           ],
       backends = backends ?? {};

  List<AgentHost> hostList;
  Object? hostsError;
  final Map<String, FakeAgentsBackend> backends;
  final opened = <String>[];
  int hostCalls = 0;

  @override
  Future<List<AgentHost>> hosts() async {
    hostCalls++;
    if (hostsError != null) throw hostsError!;
    return hostList;
  }

  @override
  AgentsBackend open(AgentHost host) {
    // Keyed like the tab: a device offering both backends has two hosts.
    opened.add(host.key);
    return backends.putIfAbsent(host.key, FakeAgentsBackend.new);
  }
}

class FakeAgentsBackend implements AgentsBackend {
  FakeAgentsBackend({
    this.providerList = const [],
    this.projectList = const [],
    this.threadList = const [],
    Map<String, AgentThreadState>? states,
    Map<String, List<String>>? directories,
    this.connectError,
  }) : states = states ?? {},
       directories = directories ?? {};

  List<AgentProvider> providerList;
  List<AgentProject> projectList;
  List<AgentThreadSummary> threadList;
  final Map<String, AgentThreadState> states;
  final Map<String, List<String>> directories;
  Object? connectError;
  String homePath = '/home/u';
  String nextThreadId = 'new-1';
  AgentStartRequest? lastStart;
  final calls = <List<Object?>>[];
  bool closed = false;

  final _threadListeners = <StreamController<List<AgentThreadSummary>>>{};
  final _stateListeners = <String, Set<StreamController<AgentThreadState>>>{};

  /// Live `threads()` subscriptions.
  int get threadListeners => _threadListeners.length;

  /// Live `watchThread` subscriptions per thread.
  int watchers(String threadId) => _stateListeners[threadId]?.length ?? 0;

  void pushThreads(List<AgentThreadSummary> list) {
    threadList = list;
    for (final c in [..._threadListeners]) {
      c.add(list);
    }
  }

  void pushState(AgentThreadState s) {
    states[s.summary.id] = s;
    for (final c in [...?_stateListeners[s.summary.id]]) {
      c.add(s);
    }
  }

  @override
  Future<void> connect() async {
    calls.add(['connect']);
    if (connectError != null) throw connectError!;
  }

  @override
  Future<List<AgentProvider>> providers({bool refresh = false}) async {
    calls.add(['providers', refresh]);
    return providerList;
  }

  @override
  Future<List<AgentProject>> projects() async => projectList;

  @override
  Future<({String path, List<String> directories})> listDirectories(
    String? path,
  ) async {
    calls.add(['list', path]);
    final p = path ?? homePath;
    return (path: p, directories: directories[p] ?? const <String>[]);
  }

  @override
  Stream<List<AgentThreadSummary>> threads() {
    late final StreamController<List<AgentThreadSummary>> c;
    c = StreamController(
      onListen: () {
        _threadListeners.add(c);
        c.add(threadList);
      },
      onCancel: () => _threadListeners.remove(c),
    );
    return c.stream;
  }

  @override
  Stream<AgentThreadState> watchThread(String threadId) {
    late final StreamController<AgentThreadState> c;
    c = StreamController(
      onListen: () {
        _stateListeners.putIfAbsent(threadId, () => {}).add(c);
        final s = states[threadId];
        if (s != null) c.add(s);
      },
      onCancel: () => _stateListeners[threadId]?.remove(c),
    );
    return c.stream;
  }

  @override
  Future<String> startThread(AgentStartRequest request) async {
    lastStart = request;
    calls.add(['start', request.providerId, request.cwd, request.prompt]);
    return nextThreadId;
  }

  @override
  Future<void> sendMessage(String threadId, String text) async {
    calls.add(['send', threadId, text]);
  }

  @override
  Future<void> respondToApproval(
    String threadId,
    String requestId,
    String optionId,
  ) async {
    calls.add(['respond', threadId, requestId, optionId]);
  }

  @override
  Future<void> answerQuestions(
    String threadId,
    String requestId,
    Map<String, Object> answers,
  ) async {
    calls.add(['answer', threadId, requestId, answers]);
  }

  @override
  Future<void> dismissQuestions(String threadId, String requestId) async {
    calls.add(['dismiss', threadId, requestId]);
  }

  @override
  Future<void> interrupt(String threadId) async {
    calls.add(['interrupt', threadId]);
  }

  @override
  Future<void> setMuted(String threadId, bool muted) async {
    calls.add(['mute', threadId, muted]);
    final s = states[threadId];
    if (s != null) {
      final next = AgentThreadState(
        summary: s.summary.withMuted(muted),
        items: s.items,
        earlierCount: s.earlierCount,
        cwd: s.cwd,
      );
      pushState(next);
    }
  }

  /// Pages of older messages `loadEarlier` adds, oldest page last (tests fill it).
  final earlierPages = <String, List<List<AgentItem>>>{};

  @override
  Future<void> loadEarlier(String threadId) async {
    calls.add(['earlier', threadId]);
    final s = states[threadId];
    final pages = earlierPages[threadId];
    if (s == null || pages == null || pages.isEmpty) return;
    final page = pages.removeAt(0);
    final next = AgentThreadState(
      summary: s.summary,
      items: [...page, ...s.items],
      earlierCount: (s.earlierCount - page.length).clamp(0, 1 << 30),
      cwd: s.cwd,
    );
    pushState(next);
  }

  final activeCalls = <bool>[];

  @override
  void setActive(bool active) => activeCalls.add(active);

  @override
  Future<void> close() async {
    closed = true;
  }
}

/// A built-in (ACP) host that can be managed: switching a provider on "installs" it, and the
/// next [setup] poll reports it installed.
class FakeSetupBackend extends FakeAgentsBackend implements AgentSetupApi {
  FakeSetupBackend({required this.state});

  AgentSetup state;
  final setupCalls = <List<Object?>>[];

  AgentSetup _copy({bool? enabled, List<AgentProviderSetup>? providers}) =>
      AgentSetup(
        enabled: enabled ?? state.enabled,
        os: state.os,
        terminalReady: state.terminalReady,
        providers: providers ?? state.providers,
      );

  @override
  Future<AgentSetup> setup() async {
    setupCalls.add(['setup']);
    // An install finishes by the next poll.
    state = _copy(
      providers: [
        for (final p in state.providers)
          if (p.job?.active ?? false)
            AgentProviderSetup(
              id: p.id,
              label: p.label,
              enabled: true,
              installed: true,
              installable: true,
              job: const AgentInstallJob(state: 'done', step: 'Installed'),
            )
          else
            p,
      ],
    );
    providerList = [
      for (final p in state.providers)
        if (p.installed)
          AgentProvider(
            id: p.id,
            label: p.label,
            installed: true,
            ready: true,
            enabled: state.enabled && p.enabled,
          ),
    ];
    return state;
  }

  @override
  Future<AgentSetup> updateSetup({
    bool? enabled,
    Map<String, bool>? providers,
    Map<String, String>? launch,
  }) async {
    setupCalls.add(['update', enabled, providers, ?launch]);
    state = _copy(
      enabled: enabled,
      providers: [
        for (final p in state.providers)
          if (providers != null && providers.containsKey(p.id))
            AgentProviderSetup(
              id: p.id,
              label: p.label,
              enabled: providers[p.id]!,
              installed: p.installed,
              installable: p.installable,
              note: p.note,
              job: providers[p.id]! && !p.installed
                  ? const AgentInstallJob(
                      state: 'running',
                      step: 'Install @qwen-code/qwen-code',
                    )
                  : p.job,
            )
          else
            p,
      ],
    );
    return state;
  }

  @override
  Future<AgentSetup> install(String providerId) =>
      updateSetup(providers: {providerId: true});
}

class FakePreparingDirectory extends FakeAgentsDirectory
    implements AgentsTerminalPreparer, AgentsSharing {
  FakePreparingDirectory({super.hosts, super.backends});

  int prepared = 0;
  bool shared = false;
  final sharingCalls = <bool>[];

  @override
  Future<bool> sharing() async => shared;

  @override
  Future<void> setSharing(bool on) async {
    sharingCalls.add(on);
    shared = on;
  }

  @override
  bool isLocal(AgentHost host) => host.deviceId == 'local';

  @override
  Future<void> prepareLocalTerminal() async => prepared++;
}

/// A backend that can end a session and change its permission mode.
class FakeSessionBackend extends FakeAgentsBackend
    implements AgentSessionControl, AgentSelectionControl {
  FakeSessionBackend({super.states});

  @override
  Future<void> setMode(String threadId, String mode) async {
    calls.add(['mode', threadId, mode]);
  }

  @override
  Future<void> setSelection(
    String threadId,
    AgentSelection kind,
    String value,
  ) async {
    calls.add(['selection', threadId, kind, value]);
  }

  @override
  Future<void> resumeSession(String threadId) async {
    calls.add(['resume', threadId]);
  }

  @override
  Future<void> endSession(String threadId) async {
    calls.add(['end', threadId]);
  }
}

/// A directory whose gateway can change underneath the tab (the agent restarted).
class FakeEpochDirectory extends FakeAgentsDirectory
    implements AgentsDirectoryEpoch {
  FakeEpochDirectory({super.backends});

  @override
  int epoch = 0;
}

class FakeExternalBackend extends FakeAgentsBackend
    implements AgentExternalSessions {
  FakeExternalBackend({
    super.providerList,
    super.threadList,
    super.states,
    this.external = const [],
  });

  List<AgentExternalSession> external;
  final continued = <String>[];

  @override
  Future<List<AgentExternalSession>?> externalSessions(
    String providerId,
  ) async => [
    for (final e in external)
      if (e.providerId == providerId) e,
  ];

  @override
  Future<String> continueExternal(AgentExternalSession session) async {
    continued.add(session.sessionId);
    final id = 'cont-${session.sessionId}';
    states[id] = AgentThreadState(
      summary: AgentThreadSummary(
        id: id,
        title: session.title ?? '',
        providerId: session.providerId,
        status: AgentThreadStatus.idle,
        updatedAt: DateTime(2026),
      ),
      items: const [],
      cwd: session.cwd,
    );
    return id;
  }
}
