// T3 Code protocol client implementing [AgentsBackend].
//
// Wire facts (t3 v0.1.13, orchestration protocol 2):
// - `GET .well-known/t3/environment` (no auth) describes the server, including
//   `orchestrationProtocolVersion` (absent means 1).
// - `POST api/auth/websocket-ticket` (authenticated HTTP) mints a short-lived `ticket`; the
//   socket opens at `ws?orchestrationProtocol=2&clientCapabilities=...&wsTicket=<ticket>`.
//   A server on another protocol refuses the upgrade with HTTP 426 and its version.
// - Over the socket, Effect RPC JSON frames (see t3_rpc.dart). The thread list and projects come
//   from the `orchestration.subscribeShell` stream; a thread's timeline from
//   `orchestration.subscribeThread`; changes go through `orchestration.launchThread` and
//   `orchestration.dispatchCommand`.
// Every path is resolved relative to [T3Backend.baseUri] so the Covey gateway prefix
// (`/d/<device>/`) is kept, and [T3Backend.headers] go on every HTTP request and upgrade.

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import '../agents_backend.dart';
import 't3_mapping.dart';
import 't3_rpc.dart';

export 't3_rpc.dart' show T3RpcException, T3UpgradeException, T3FrameLogger;

const t3OrchestrationProtocolVersion = 2;
const _clientCapabilities = 'settingsSecretReferences,httpUsageLimitSources';

class T3Backend implements AgentsBackend, AgentSelectionControl {
  T3Backend({
    required Uri baseUri,
    this.headers = const {},
    this.runtimeMode,
    this.creationSource = 'mobile',
    this.requestTimeout = const Duration(seconds: 60),
    this.pingInterval = const Duration(seconds: 5),
    this.pingTimeout = const Duration(seconds: 15),
    this.maxReconnectDelay = const Duration(seconds: 15),
    this.frameLogger,
  }) : baseUri = baseUri.path.endsWith('/')
           ? baseUri
           : baseUri.replace(path: '${baseUri.path}/');

  /// Base URL of the T3 server (through the Covey gateway: `http://127.0.0.1:P/d/<device>/`).
  final Uri baseUri;

  /// Extra headers on every HTTP and WebSocket request (the gateway token, or a bearer in tests).
  final Map<String, String> headers;

  /// T3 runtime mode for new threads (`approval-required`, `auto-accept-edits`, `auto`,
  /// `full-access`); null uses the host's `defaultRuntimeMode` setting.
  final String? runtimeMode;

  /// `creationSource` T3 records for threads and messages sent from here.
  final String creationSource;
  final Duration requestTimeout;
  final Duration pingInterval;
  final Duration pingTimeout;
  final Duration maxReconnectDelay;

  /// Sees every frame (for recording fixtures). Never logs headers or the ticket.
  final T3FrameLogger? frameLogger;

  final HttpClient _http = HttpClient()
    ..connectionTimeout = const Duration(seconds: 15);
  final _random = Random.secure();

  T3RpcSession? _session;
  Future<T3RpcSession>? _opening;
  bool _closed = false;
  int _attempt = 0;
  Timer? _retryTimer;
  Object? _fatal;

  Map<String, Object?>? descriptor;
  Map<String, Object?>? _config;
  List<Map<String, Object?>>? _rawProviders;

  // Thread list and projects.
  final _shell = T3ShellState();
  bool _shellWanted = false;
  StreamSubscription<Object?>? _shellSub;
  T3RpcSession? _shellSession;
  Completer<void> _shellReady = Completer<void>();
  final _shellListeners = <StreamController<List<AgentThreadSummary>>>{};
  List<AgentThreadSummary>? _lastSummaries;

  // Watched threads.
  final _watches = <String, _ThreadWatch>{};

  /// True while a socket is open.
  bool get connected => _session != null && !_session!.isClosed;

  // -------------------------------------------------------------------------------------------
  // Connection
  // -------------------------------------------------------------------------------------------

  @override
  Future<void> connect() async {
    _closed = false;
    _fatal = null;
    await _ensureSession();
  }

  Future<T3RpcSession> _ensureSession() {
    if (_closed) return Future.error(StateError('T3Backend is closed'));
    final s = _session;
    if (s != null && !s.isClosed) return Future.value(s);
    return _opening ??= _open().whenComplete(() => _opening = null);
  }

  Future<T3RpcSession> _open() async {
    final env = await _getJson('.well-known/t3/environment');
    descriptor = env;
    final serverVersion = asInt(env['orchestrationProtocolVersion']) ?? 1;
    if (serverVersion != t3OrchestrationProtocolVersion) {
      throw AgentProtocolMismatch(
        serverVersion,
        t3OrchestrationProtocolVersion,
      );
    }
    final ticket = await _ticket();
    final query = <String, String>{
      'orchestrationProtocol': '$t3OrchestrationProtocolVersion',
      'clientCapabilities': _clientCapabilities,
      'wsTicket': ?ticket,
    };
    final wsUri = baseUri
        .resolve('ws')
        .replace(
          scheme: baseUri.scheme == 'https' ? 'wss' : 'ws',
          queryParameters: query,
        );
    final T3RpcSession session;
    try {
      session = await T3RpcSession.open(
        wsUri,
        headers: headers,
        pingInterval: pingInterval,
        pingTimeout: pingTimeout,
        logger: frameLogger,
      );
    } on T3UpgradeException catch (e) {
      if (e.statusCode == 426) {
        int? v;
        try {
          v = asInt(asMap(jsonDecode(e.body))['orchestrationProtocolVersion']);
        } catch (_) {}
        throw AgentProtocolMismatch(v ?? 0, t3OrchestrationProtocolVersion);
      }
      rethrow;
    }
    if (_closed) {
      await session.close();
      throw StateError('T3Backend is closed');
    }
    _session = session;
    _attempt = 0;
    unawaited(session.done.then((_) => _onDropped(session)));
    _resubscribe(session);
    return session;
  }

  Future<String?> _ticket() async {
    try {
      final body = await _sendJson('POST', 'api/auth/websocket-ticket', null);
      return asString(body['ticket']);
    } on HttpException {
      // A cookie or header the gateway injects on the upgrade may still authenticate it.
      return null;
    }
  }

  void _onDropped(T3RpcSession session) {
    if (_closed || !identical(session, _session)) return;
    _session = null;
    _scheduleReconnect();
  }

  bool get _needsLive => _shellWanted || _watches.isNotEmpty;

  void _scheduleReconnect() {
    if (_closed || !_needsLive || _retryTimer != null) return;
    final ms = min(
      maxReconnectDelay.inMilliseconds,
      250 * (1 << min(_attempt, 10)),
    );
    _attempt++;
    _retryTimer = Timer(Duration(milliseconds: ms), () async {
      _retryTimer = null;
      if (_closed || connected) return;
      try {
        await _ensureSession();
      } on AgentProtocolMismatch catch (e) {
        _fatal = e;
        _broadcastError(e);
      } catch (_) {
        _scheduleReconnect();
      }
    });
  }

  void _broadcastError(Object e) {
    for (final c in _shellListeners) {
      c.addError(e);
    }
    for (final w in _watches.values) {
      for (final c in w.listeners) {
        c.addError(e);
      }
    }
  }

  void _resubscribe(T3RpcSession session) {
    if (_shellWanted) _startShell(session);
    for (final w in _watches.values) {
      _startWatch(session, w);
    }
  }

  Future<Object?> _call(
    String tag,
    Object? payload, {
    Duration? timeout,
  }) async {
    final s = await _ensureSession();
    return s.call(tag, payload).timeout(timeout ?? requestTimeout);
  }

  // -------------------------------------------------------------------------------------------
  // HTTP
  // -------------------------------------------------------------------------------------------

  Future<Map<String, Object?>> _getJson(String path) =>
      _sendJson('GET', path, null);

  Future<Map<String, Object?>> _sendJson(
    String method,
    String path,
    Object? body,
  ) async {
    final uri = baseUri.resolve(path);
    final request = await _http
        .openUrl(method, uri)
        .timeout(const Duration(seconds: 15));
    headers.forEach(request.headers.set);
    request.headers.set(HttpHeaders.acceptHeader, 'application/json');
    if (body != null) {
      request.headers.contentType = ContentType.json;
      request.write(jsonEncode(body));
    } else if (method == 'POST') {
      request.contentLength = 0;
    }
    final response = await request.close().timeout(const Duration(seconds: 15));
    final text = await response.transform(utf8.decoder).join();
    if (response.statusCode < 200 || response.statusCode >= 300) {
      throw HttpException(
        'HTTP ${response.statusCode} from ${uri.path}',
        uri: uri,
      );
    }
    final decoded = text.isEmpty ? null : jsonDecode(text);
    return asMap(decoded);
  }

  // -------------------------------------------------------------------------------------------
  // Providers, projects, folders
  // -------------------------------------------------------------------------------------------

  Future<Map<String, Object?>> _serverConfig({bool refresh = false}) async {
    if (!refresh && _config != null) return _config!;
    final config = asMap(
      await _call('server.getConfig', const <String, Object?>{}),
    );
    _config = config;
    _rawProviders = asList(config['providers']).map(asMap).toList();
    return config;
  }

  @override
  Future<List<AgentProvider>> providers({bool refresh = false}) async {
    if (refresh) {
      final result = asMap(
        await _call(
          'server.refreshProviders',
          const <String, Object?>{},
          timeout: const Duration(seconds: 120),
        ),
      );
      final fresh = asList(result['providers']).map(asMap).toList();
      if (fresh.isNotEmpty) {
        _rawProviders = fresh;
      } else {
        await _serverConfig(refresh: true);
      }
    } else if (_rawProviders == null) {
      await _serverConfig();
    }
    return [for (final p in _rawProviders!) providerFromJson(p)];
  }

  @override
  Future<List<AgentProject>> projects() async {
    await _shellSnapshot();
    return _shell.projectList();
  }

  @override
  Future<({String path, List<String> directories})> listDirectories(
    String? path,
  ) async {
    var partial = (path == null || path.trim().isEmpty) ? '~/' : path.trim();
    if (!partial.endsWith('/')) partial = '$partial/';
    final result = asMap(
      await _call('filesystem.browse', {'partialPath': partial}),
    );
    final entries = asList(result['entries']).map(asMap).toList();
    final names = [
      for (final e in entries)
        if (asString(e['name']) != null) e['name'] as String,
    ]..sort((a, b) => a.toLowerCase().compareTo(b.toLowerCase()));
    return (
      path: asString(result['parentPath']) ?? partial,
      directories: names,
    );
  }

  // -------------------------------------------------------------------------------------------
  // Thread list
  // -------------------------------------------------------------------------------------------

  Future<void> _shellSnapshot() async {
    _shellWanted = true;
    final s = await _ensureSession();
    if (_shellSub == null || !identical(_shellSession, s)) _startShell(s);
    if (_shell.hasSnapshot && _shellSub != null) return;
    await _shellReady.future.timeout(requestTimeout);
  }

  void _startShell(T3RpcSession session) {
    _shellSub?.cancel();
    _shellSession = session;
    if (_shellReady.isCompleted) _shellReady = Completer<void>();
    final ready = _shellReady;
    _shellSub = session
        .stream('orchestration.subscribeShell', const <String, Object?>{})
        .listen(
          (item) {
            if (!_shell.apply(item) || !_shell.hasSnapshot) return;
            if (!ready.isCompleted) ready.complete();
            _emitShell();
          },
          onError: (Object e) {
            if (e is T3RpcException && e.disconnected) return;
            if (!ready.isCompleted) ready.completeError(e);
            for (final c in _shellListeners) {
              c.addError(e);
            }
          },
          onDone: () {
            if (!identical(_shellSession, session)) return;
            _shellSub = null;
            // The server ended the stream while the socket stays open: subscribe again.
            if (!_closed && !session.isClosed && _shellWanted) {
              Timer(const Duration(seconds: 1), () {
                if (_shellSub == null && !session.isClosed && !_closed) {
                  _startShell(session);
                }
              });
            }
          },
        );
  }

  void _emitShell() {
    final list = _shell.summaries();
    _lastSummaries = list;
    for (final c in _shellListeners) {
      c.add(list);
    }
    for (final w in _watches.values) {
      if (w.state.projectName == null && w.state.hasSnapshot) {
        _fillProject(w.state);
        w.emit();
      }
    }
  }

  @override
  Stream<List<AgentThreadSummary>> threads() {
    late final StreamController<List<AgentThreadSummary>> controller;
    controller = StreamController<List<AgentThreadSummary>>(
      onListen: () {
        _shellListeners.add(controller);
        if (_fatal != null) controller.addError(_fatal!);
        final last = _lastSummaries;
        if (last != null) controller.add(last);
        _shellSnapshot().catchError((Object e) {
          if (_shellListeners.contains(controller)) controller.addError(e);
          _scheduleReconnect();
        });
      },
      onCancel: () => _shellListeners.remove(controller),
    );
    return controller.stream;
  }

  // -------------------------------------------------------------------------------------------
  // One thread
  // -------------------------------------------------------------------------------------------

  void _fillProject(T3ThreadState state) {
    final project = _shell.projects[asString(state.thread['projectId'])];
    if (project == null) return;
    state.projectName = asString(project['title']);
    state.cwd = asString(project['workspaceRoot']);
  }

  @override
  Stream<AgentThreadState> watchThread(String threadId) {
    late final StreamController<AgentThreadState> controller;
    controller = StreamController<AgentThreadState>(
      onListen: () {
        final w = _watches.putIfAbsent(
          threadId,
          () => _ThreadWatch(T3ThreadState(threadId)),
        );
        unawaited(_track(threadId));
        w.listeners.add(controller);
        if (w.state.hasSnapshot) controller.add(w.state.toState());
        _ensureSession()
            .then((s) {
              if (w.sub == null || !identical(w.session, s)) _startWatch(s, w);
              if (!_shellWanted) _shellSnapshot().ignore();
            })
            .catchError((Object e) {
              controller.addError(e);
              _scheduleReconnect();
            });
      },
      onCancel: () {
        final w = _watches[threadId];
        if (w == null) return;
        w.listeners.remove(controller);
        if (w.listeners.isEmpty) {
          w.sub?.cancel();
          _watches.remove(threadId);
        }
      },
    );
    return controller.stream;
  }

  void _startWatch(T3RpcSession session, _ThreadWatch w) {
    w.sub?.cancel();
    w.session = session;
    final threadId = w.state.threadId;
    w.sub = session
        .stream('orchestration.subscribeThread', {'threadId': threadId})
        .listen(
          (item) {
            final wasSnapshot = w.state.hasSnapshot;
            if (!w.state.apply(item) || !w.state.hasSnapshot) return;
            if (!wasSnapshot || w.state.projectName == null) {
              _fillProject(w.state);
            }
            w.emit();
          },
          onError: (Object e) {
            if (e is T3RpcException && e.disconnected) return;
            for (final c in w.listeners) {
              c.addError(e);
            }
          },
          onDone: () {
            if (!identical(w.session, session)) return;
            w.sub = null;
            if (!_closed && !session.isClosed && _watches[threadId] == w) {
              Timer(const Duration(seconds: 1), () {
                if (w.sub == null &&
                    !session.isClosed &&
                    _watches[threadId] == w) {
                  _startWatch(session, w);
                }
              });
            }
          },
        );
  }

  // -------------------------------------------------------------------------------------------
  // Commands
  // -------------------------------------------------------------------------------------------

  String _uuid() {
    final b = List<int>.generate(16, (_) => _random.nextInt(256));
    b[6] = (b[6] & 0x0f) | 0x40;
    b[8] = (b[8] & 0x3f) | 0x80;
    final h = b.map((x) => x.toRadixString(16).padLeft(2, '0')).join();
    return '${h.substring(0, 8)}-${h.substring(8, 12)}-${h.substring(12, 16)}-'
        '${h.substring(16, 20)}-${h.substring(20)}';
  }

  Future<Object?> _dispatch(Map<String, Object?> command) => _call(
    'orchestration.dispatchCommand',
    {'commandId': _uuid(), ...command},
  );

  static String _normalizePath(String p) =>
      p.length > 1 && p.endsWith('/') ? p.substring(0, p.length - 1) : p;

  Future<String> _projectFor(String cwd) async {
    await _shellSnapshot();
    final want = _normalizePath(cwd);
    for (final p in _shell.projects.values) {
      if (_normalizePath(asString(p['workspaceRoot']) ?? '') == want) {
        return p['id'] as String;
      }
    }
    final segments = want.split('/').where((s) => s.isNotEmpty);
    final project = asMap(
      await _call('projects.mutate', {
        'type': 'project.create',
        'commandId': _uuid(),
        'projectId': _uuid(),
        'title': segments.isEmpty ? want : segments.last,
        'workspaceRoot': want,
        'createWorkspaceRootIfMissing': false,
        'defaultModelSelection': null,
      }),
    );
    final id = asString(project['id']);
    if (id == null) throw StateError('T3 did not return the new project');
    _shell.projects[id] = project;
    return id;
  }

  Future<Map<String, Object?>> _modelSelection(
    String providerId, {
    String? model,
    String? effort,
    List<Object?> currentOptions = const [],
  }) async {
    if (_rawProviders == null) await _serverConfig();
    final provider = _rawProviders!.firstWhere(
      (p) => p['instanceId'] == providerId,
      orElse: () => const <String, Object?>{},
    );
    final models = asList(provider['models']).map(asMap).toList();
    if (model == null) {
      final def = models.firstWhere(
        (m) => m['isDefault'] == true,
        orElse: () => models.isEmpty ? const <String, Object?>{} : models.first,
      );
      model = asString(def['slug']);
    }
    if (model == null) {
      throw ArgumentError('No model for provider $providerId');
    }
    final options = currentOptions.map(asMap).toList();
    if (effort != null) {
      final m = models.firstWhere(
        (m) => m['slug'] == model,
        orElse: () => const {},
      );
      final d = reasoningDescriptor(m);
      final optionId =
          asString(d?['id']) ??
          (asString(provider['driver']) == 'codex'
              ? 'reasoningEffort'
              : 'effort');
      options.removeWhere((o) => o['id'] == optionId);
      options.add({'id': optionId, 'value': effort});
    }
    return {
      'instanceId': providerId,
      'model': model,
      if (options.isNotEmpty) 'options': options,
    };
  }

  @override
  Future<void> setSelection(
    String threadId,
    AgentSelection kind,
    String value,
  ) async {
    final thread = _watches[threadId]?.state.thread;
    final old = asMap(thread?['modelSelection']);
    final provider = asString(
      old['instanceId'] ?? thread?['providerInstanceId'],
    );
    final previousModel = asString(old['model']);
    if (provider == null || previousModel == null) {
      throw StateError(
        'Wait for the thread to load before changing its settings',
      );
    }
    final changesModel = kind == AgentSelection.model && value != previousModel;
    final selection = await _modelSelection(
      provider,
      model: changesModel ? value : previousModel,
      effort: kind == AgentSelection.effort ? value : null,
      currentOptions: changesModel ? const [] : asList(old['options']),
    );
    await _dispatch({
      'type': 'thread.model-selection.set',
      'threadId': threadId,
      'modelSelection': selection,
    });
  }

  @override
  Future<String> startThread(AgentStartRequest request) async {
    final projectId = request.projectId ?? await _projectFor(request.cwd);
    final selection = await _modelSelection(
      request.providerId,
      model: request.model,
      effort: request.effort,
    );
    final mode =
        request.permissionMode ??
        runtimeMode ??
        asString(
          asMap((await _serverConfig())['settings'])['defaultRuntimeMode'],
        ) ??
        'full-access';
    final firstLine = request.prompt.trim().split('\n').first.trim();
    final title = firstLine.isEmpty
        ? 'New thread'
        : (firstLine.length > 60
              ? '${firstLine.substring(0, 59)}…'
              : firstLine);
    final threadId = _uuid();
    final result = asMap(
      await _call('orchestration.launchThread', {
        'commandId': _uuid(),
        'creationSource': creationSource,
        'threadId': threadId,
        'projectId': projectId,
        'title': title,
        'generateTitle': true,
        'modelSelection': selection,
        'runtimeMode': mode,
        'interactionMode': 'default',
        'workspaceStrategy': {'type': 'root'},
        'initialMessage': {
          'messageId': _uuid(),
          'text': request.prompt,
          'attachments': const <Object?>[],
        },
      }, timeout: const Duration(seconds: 120)),
    );
    final started = asString(result['threadId']) ?? threadId;
    unawaited(_track(started));
    return started;
  }

  @override
  Future<void> sendMessage(String threadId, String text) async {
    await _dispatch({
      'type': 'message.dispatch',
      'createdBy': 'user',
      'creationSource': creationSource,
      'threadId': threadId,
      'messageId': _uuid(),
      'text': text,
      'attachments': const <Object?>[],
      'deliveryIntent': 'auto',
      'dispatchMode': {'type': 'start_immediately'},
    });
  }

  @override
  Future<void> respondToApproval(
    String threadId,
    String requestId,
    String optionId,
  ) async {
    await _dispatch({
      'type': 'runtime-request.respond',
      'threadId': threadId,
      'requestId': requestId,
      'decision': optionId,
    });
  }

  @override
  Future<void> answerQuestions(
    String threadId,
    String requestId,
    Map<String, Object> answers,
  ) async {
    await _dispatch({
      'type': 'runtime-request.respond',
      'threadId': threadId,
      'requestId': requestId,
      'answers': answers,
    });
  }

  @override
  Future<void> dismissQuestions(String threadId, String requestId) async {
    await _dispatch({
      'type': 'thread.user-input.dismiss',
      'threadId': threadId,
      'requestId': requestId,
    });
  }

  // The Agents tab starts and opens threads here, so alerts may come from them; the host keeps
  // the list (agents/v1/tracked) and the mute flags.
  final _mutedThreads = <String>{};

  Future<void> _track(String threadId, {bool? muted}) async {
    try {
      final request = await _http
          .postUrl(baseUri.resolve('agents/v1/tracked'))
          .timeout(requestTimeout);
      headers.forEach(request.headers.set);
      request.headers.contentType = ContentType.json;
      request.write(jsonEncode({'key': 't3:$threadId', 'muted': ?muted}));
      final response = await request.close().timeout(requestTimeout);
      await response.drain<void>();
    } catch (_) {
      // Alerts are best effort; the thread still opens.
    }
  }

  @override
  Future<void> setMuted(String threadId, bool muted) async {
    await _track(threadId, muted: muted);
    if (muted) {
      _mutedThreads.add(threadId);
    } else {
      _mutedThreads.remove(threadId);
    }
  }

  @override
  Future<void> loadEarlier(String threadId) async {}

  @override
  void setActive(bool active) {}

  @override
  Future<void> interrupt(String threadId) async {
    final caps = asMap(descriptor?['capabilities']);
    if (caps['threadStop'] != false) {
      await _dispatch({'type': 'thread.stop', 'threadId': threadId});
      return;
    }
    final runId = asString(_shell.threads[threadId]?['activeRunId']);
    if (runId == null) return;
    await _dispatch({
      'type': 'run.interrupt',
      'threadId': threadId,
      'runId': runId,
    });
  }

  @override
  Future<void> close() async {
    _closed = true;
    _retryTimer?.cancel();
    _retryTimer = null;
    await _shellSub?.cancel();
    _shellSub = null;
    final watches = _watches.values.toList();
    _watches.clear();
    for (final w in watches) {
      await w.sub?.cancel();
      for (final c in w.listeners.toList()) {
        unawaited(c.close());
      }
    }
    final listeners = _shellListeners.toList();
    _shellListeners.clear();
    for (final c in listeners) {
      unawaited(c.close());
    }
    await _session?.close();
    _session = null;
    _http.close(force: true);
  }
}

class _ThreadWatch {
  _ThreadWatch(this.state);
  final T3ThreadState state;
  final listeners = <StreamController<AgentThreadState>>{};
  StreamSubscription<Object?>? sub;
  T3RpcSession? session;

  void emit() {
    final s = state.toState();
    for (final c in listeners) {
      c.add(s);
    }
  }
}
