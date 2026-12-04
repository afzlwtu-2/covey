// Client of Covey's built-in agent host, API `covey-agents/1` (docs/AGENTS_ACP.md), implementing
// [AgentsBackend].
//
// Every path is relative to [AcpBackend.baseUri] (`<gateway>/d/<device>/`) plus `agents/v1/`, and
// [AcpBackend.headers] (the gateway token) go on every request and WebSocket upgrade.
// - Plain requests are JSON over HTTP; errors carry `{"code","message"}`.
// - The thread list follows `events` without a session (`{"type":"sessions",...}` frames), seeded
//   with `GET sessions` after every (re)connect.
// - A thread follows `events?session=<id>`: a snapshot first, then items and summaries. After a
//   drop it reconnects with `since=<last seq>` and merges the partial snapshot it gets back.

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import '../agents_backend.dart';
import 'acp_events.dart';
import 'acp_mapping.dart';

export 'acp_events.dart' show AcpApiException;

/// API version this client speaks (the `v1` in `agents/v1/`).
const acpApiVersion = 'covey-agents/1';

class AcpBackend
    implements
        AgentsBackend,
        AgentSetupApi,
        AgentSessionControl,
        AgentSelectionControl,
        AgentExternalSessions {
  AcpBackend({
    required Uri baseUri,
    this.headers = const {},
    this.defaultMode,
    this.requestTimeout = const Duration(seconds: 30),
    this.pingInterval = const Duration(seconds: 20),
    this.maxReconnectDelay = const Duration(seconds: 15),
  }) : baseUri = baseUri.path.endsWith('/')
           ? baseUri
           : baseUri.replace(path: '${baseUri.path}/');

  /// The device root through the Covey gateway: `http://127.0.0.1:P/d/<device>/`.
  final Uri baseUri;

  /// Extra headers on every HTTP request and WebSocket upgrade (`X-Covey-Gateway`).
  final Map<String, String> headers;

  /// Permission mode for new sessions when the request names none; null leaves it to the host.
  final String? defaultMode;
  final Duration requestTimeout;
  final Duration pingInterval;
  final Duration maxReconnectDelay;

  final HttpClient _http = HttpClient()
    ..connectionTimeout = const Duration(seconds: 15);
  bool _closed = false;
  bool _active = true;
  List<AgentProvider>? _providers;

  Uri get apiUri => baseUri.resolve('agents/v1/');

  // Thread list.
  AcpEventSocket? _listSocket;
  final _listListeners = <StreamController<List<AgentThreadSummary>>>{};
  List<AgentThreadSummary>? _lastSummaries;
  int? _listSeq;
  int _listGen = 0;

  // Watched threads.
  final _watches = <String, _Watch>{};

  // -------------------------------------------------------------------------------------------
  // HTTP
  // -------------------------------------------------------------------------------------------

  Future<Map<String, Object?>> _send(
    String method,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration? timeout,
  }) async {
    if (_closed) throw StateError('AcpBackend is closed');
    var uri = apiUri.resolve(path);
    if (query != null && query.isNotEmpty) {
      uri = uri.replace(queryParameters: query);
    }
    final t = timeout ?? requestTimeout;
    final request = await _http.openUrl(method, uri).timeout(t);
    headers.forEach(request.headers.set);
    request.headers.set(HttpHeaders.acceptHeader, 'application/json');
    if (body != null) {
      request.headers.contentType = ContentType.json;
      request.write(jsonEncode(body));
    } else if (method != 'GET') {
      request.contentLength = 0;
    }
    final response = await request.close().timeout(t);
    final text = await response.transform(utf8.decoder).join().timeout(t);
    if (response.statusCode < 200 || response.statusCode >= 300) {
      throw AcpApiException.fromBody(response.statusCode, text, path: uri.path);
    }
    if (text.trim().isEmpty) return const {};
    try {
      return acpMap(jsonDecode(text));
    } on FormatException {
      throw AcpApiException(
        response.statusCode,
        'bad_reply',
        'the agent host gave an unexpected reply from ${uri.path}',
        path: uri.path,
      );
    }
  }

  static String _id(String id) => Uri.encodeComponent(id);

  Uri _eventsUri(Map<String, String> query) {
    final u = apiUri.resolve('events');
    return u.replace(
      scheme: u.scheme == 'https' ? 'wss' : 'ws',
      queryParameters: query.isEmpty ? null : query,
    );
  }

  // -------------------------------------------------------------------------------------------
  // Connection, providers, folders
  // -------------------------------------------------------------------------------------------

  @override
  Future<void> connect() async {
    await providers(refresh: true);
  }

  @override
  Future<List<AgentProvider>> providers({bool refresh = false}) async {
    if (!refresh && _providers != null) return _providers!;
    final res = await _send('GET', 'providers');
    return _providers = [
      for (final p in acpList(res['providers']).map(acpMap))
        if (acpString(p['id']) != null) acpProvider(p),
    ];
  }

  @override
  Future<AgentSetup> setup() async => acpSetup(await _send('GET', 'setup'));

  @override
  Future<AgentSetup> updateSetup({
    bool? enabled,
    Map<String, bool>? providers,
    Map<String, String>? launch,
  }) async {
    _providers = null;
    return acpSetup(
      await _send(
        'PUT',
        'setup',
        body: {'enabled': ?enabled, 'providers': ?providers, 'launch': ?launch},
      ),
    );
  }

  @override
  Future<List<AgentExternalSession>?> externalSessions(
    String providerId,
  ) async {
    final res = await _send(
      'GET',
      'providers/${Uri.encodeComponent(providerId)}/external',
      // The host starts the agent briefly to ask it.
      timeout: const Duration(seconds: 60),
    );
    if (res['supported'] != true) return null;
    return acpExternalSessions(res['sessions']);
  }

  @override
  Future<String> continueExternal(AgentExternalSession session) async {
    final mode = defaultMode;
    final res = await _send(
      'POST',
      'sessions',
      body: {
        'providerId': session.providerId,
        'cwd': session.cwd,
        'resume': session.sessionId,
        'title': ?session.title,
        if (mode != null && kAgentPermissionModes.containsKey(mode))
          'mode': mode,
      },
      timeout: const Duration(seconds: 120),
    );
    final id = acpString(res['id']);
    if (id == null || id.isEmpty) {
      throw const AcpApiException(
        200,
        'bad_reply',
        'the agent host did not return the thread',
      );
    }
    return id;
  }

  @override
  Future<AgentSetup> install(String providerId) async {
    _providers = null;
    return acpSetup(
      await _send(
        'POST',
        'setup/providers/${Uri.encodeComponent(providerId)}/install',
      ),
    );
  }

  @override
  Future<List<AgentProject>> projects() async =>
      acpProjects((await _send('GET', 'sessions'))['sessions']);

  @override
  Future<({String path, List<String> directories})> listDirectories(
    String? path,
  ) async {
    final p = path?.trim();
    final res = await _send(
      'GET',
      'dirs',
      query: p == null || p.isEmpty ? null : {'path': p},
    );
    final names = <String>[
      for (final d in acpList(res['directories']))
        if (acpString(d) case final s? when s.isNotEmpty)
          // Names are expected; tolerate full paths by keeping the last segment.
          s.endsWith('/') && s.length > 1
              ? s.substring(0, s.length - 1).split('/').last
              : s.split('/').last,
    ]..sort((a, b) => a.toLowerCase().compareTo(b.toLowerCase()));
    return (path: acpString(res['path']) ?? p ?? '~', directories: names);
  }

  // -------------------------------------------------------------------------------------------
  // Thread list
  // -------------------------------------------------------------------------------------------

  @override
  Stream<List<AgentThreadSummary>> threads() {
    late final StreamController<List<AgentThreadSummary>> controller;
    controller = StreamController<List<AgentThreadSummary>>(
      onListen: () {
        _listListeners.add(controller);
        final last = _lastSummaries;
        if (last != null) controller.add(last);
        final fatal = _listSocket?.fatal;
        if (fatal != null) controller.addError(fatal);
        _startList();
      },
      onCancel: () {
        _listListeners.remove(controller);
        if (_listListeners.isEmpty) {
          final s = _listSocket;
          _listSocket = null;
          unawaited(s?.stop());
        }
      },
    );
    return controller.stream;
  }

  void _startList() {
    if (_closed || !_active) return;
    final existing = _listSocket;
    if (existing != null && existing.fatal == null) return;
    final socket = _listSocket = AcpEventSocket(
      uri: () => _eventsUri({if (_listSeq != null) 'since': '$_listSeq'}),
      headers: headers,
      pingInterval: pingInterval,
      maxReconnectDelay: maxReconnectDelay,
      onEvent: (e) {
        if (e['type'] != 'sessions') return;
        _listGen++;
        final seq = acpInt(e['seq']);
        if (seq != null) _listSeq = seq;
        _emitList(acpSummaries(e['sessions']));
      },
      onError: _listError,
      onOpen: _seedList,
    );
    socket.start();
  }

  /// The event stream reports changes; the current list comes over HTTP after each connect.
  Future<void> _seedList() async {
    final gen = _listGen;
    try {
      final res = await _send('GET', 'sessions');
      // A fresher list arrived over the stream meanwhile.
      if (gen != _listGen || _closed) return;
      _emitList(acpSummaries(res['sessions']));
    } catch (e) {
      _listError(e);
    }
  }

  void _listError(Object e) {
    for (final c in _listListeners) {
      c.addError(e);
    }
  }

  void _emitList(List<AgentThreadSummary> list) {
    _lastSummaries = list;
    for (final c in _listListeners) {
      c.add(list);
    }
  }

  // -------------------------------------------------------------------------------------------
  // One thread
  // -------------------------------------------------------------------------------------------

  @override
  Stream<AgentThreadState> watchThread(String threadId) {
    late final StreamController<AgentThreadState> controller;
    controller = StreamController<AgentThreadState>(
      onListen: () {
        final w = _watches.putIfAbsent(
          threadId,
          () => _Watch(AcpSessionState(threadId)),
        );
        w.listeners.add(controller);
        if (w.state.hasSnapshot) controller.add(w.state.toState());
        final fatal = w.socket?.fatal;
        if (fatal != null) controller.addError(fatal);
        _startWatch(w);
      },
      onCancel: () {
        final w = _watches[threadId];
        if (w == null) return;
        w.listeners.remove(controller);
        if (w.listeners.isEmpty) {
          _watches.remove(threadId);
          unawaited(w.socket?.stop());
        }
      },
    );
    return controller.stream;
  }

  void _startWatch(_Watch w) {
    if (_closed || !_active) return;
    final existing = w.socket;
    if (existing != null && existing.fatal == null) return;
    final socket = w.socket = AcpEventSocket(
      uri: () => _eventsUri({
        'session': w.state.id,
        // A new connection gets only the latest messages; older ones load on request.
        'tail': '$kAcpOpenTail',
        if (w.state.seq != null) 'since': '${w.state.seq}',
      }),
      headers: headers,
      pingInterval: pingInterval,
      maxReconnectDelay: maxReconnectDelay,
      onEvent: (e) {
        if (w.state.apply(e) && w.state.hasSnapshot) w.emit();
      },
      onError: (e) {
        for (final c in w.listeners) {
          c.addError(e);
        }
      },
    );
    socket.start();
  }

  /// Streams stop while the app is out of sight and resume with `since`, so an agent's log is
  /// never sent to a device that is not showing it.
  @override
  void setActive(bool active) {
    if (_closed || _active == active) return;
    _active = active;
    if (active) {
      if (_listListeners.isNotEmpty) _startList();
      for (final w in _watches.values) {
        if (w.listeners.isNotEmpty) _startWatch(w);
      }
      return;
    }
    final list = _listSocket;
    _listSocket = null;
    unawaited(list?.stop());
    for (final w in _watches.values) {
      final socket = w.socket;
      w.socket = null;
      unawaited(socket?.stop());
    }
  }

  @override
  Future<void> loadEarlier(String threadId) async {
    final w = _watches[threadId];
    if (w == null || w.state.offset <= 0 || w.loadingEarlier) return;
    w.loadingEarlier = true;
    try {
      final res = await _send(
        'GET',
        'sessions/${_id(threadId)}/items',
        query: {'before': '${w.state.offset}', 'limit': '$kAcpPageSize'},
      );
      w.state.prepend(acpList(res['items']), acpInt(res['offset']) ?? 0);
      w.emit();
    } finally {
      w.loadingEarlier = false;
    }
  }

  @override
  Future<void> setMuted(String threadId, bool muted) async {
    await _send(
      'POST',
      'sessions/${_id(threadId)}/mute',
      body: {'muted': muted},
    );
  }

  // -------------------------------------------------------------------------------------------
  // Commands
  // -------------------------------------------------------------------------------------------

  @override
  Future<String> startThread(AgentStartRequest request) async {
    final mode = request.permissionMode ?? defaultMode;
    final res = await _send(
      'POST',
      'sessions',
      body: {
        'providerId': request.providerId,
        'cwd': request.cwd,
        'prompt': request.prompt,
        if (request.model != null) 'model': request.model,
        if (request.effort != null) 'effort': request.effort,
        if (mode != null && kAgentPermissionModes.containsKey(mode))
          'mode': mode,
      },
      timeout: const Duration(seconds: 120),
    );
    final id = acpString(res['id']);
    if (id == null || id.isEmpty) {
      throw const AcpApiException(
        200,
        'bad_reply',
        'the agent host did not return the new session',
      );
    }
    return id;
  }

  @override
  Future<void> sendMessage(String threadId, String text) =>
      _send('POST', 'sessions/${_id(threadId)}/prompt', body: {'text': text});

  @override
  Future<void> respondToApproval(
    String threadId,
    String requestId,
    String optionId,
  ) => _send(
    'POST',
    'sessions/${_id(threadId)}/permission',
    body: {'requestId': requestId, 'optionId': optionId},
  );

  static const _noQuestions =
      'Agents on Covey\'s built-in host (ACP) do not ask structured questions; '
      'reply with a message instead.';

  @override
  Future<void> answerQuestions(
    String threadId,
    String requestId,
    Map<String, Object> answers,
  ) => Future.error(UnsupportedError(_noQuestions));

  @override
  Future<void> dismissQuestions(String threadId, String requestId) =>
      Future.error(UnsupportedError(_noQuestions));

  @override
  Future<void> interrupt(String threadId) =>
      _send('POST', 'sessions/${_id(threadId)}/cancel');

  /// Changes a running session's permission mode ([kAgentPermissionModes] key).
  @override
  Future<void> setMode(String threadId, String mode) =>
      _send('POST', 'sessions/${_id(threadId)}/mode', body: {'mode': mode});

  @override
  Future<void> setSelection(
    String threadId,
    AgentSelection kind,
    String value,
  ) => _send(
    'POST',
    'sessions/${_id(threadId)}/selection',
    body: {'kind': kind.name, 'value': value},
  );

  @override
  Future<void> resumeSession(String threadId) =>
      _send('POST', 'sessions/${_id(threadId)}/resume');

  /// Ends the session's agent process; its history is kept.
  @override
  Future<void> endSession(String threadId) =>
      _send('DELETE', 'sessions/${_id(threadId)}');

  @override
  Future<void> close() async {
    _closed = true;
    final sockets = [?_listSocket, for (final w in _watches.values) ?w.socket];
    _listSocket = null;
    final controllers = [
      ..._listListeners,
      for (final w in _watches.values) ...w.listeners,
    ];
    _listListeners.clear();
    _watches.clear();
    for (final s in sockets) {
      await s.stop();
    }
    for (final c in controllers) {
      unawaited(c.close());
    }
    _http.close(force: true);
  }
}

/// Messages a conversation opens with, and how many older ones each request adds.
const kAcpOpenTail = 60;
const kAcpPageSize = 50;

class _Watch {
  _Watch(this.state);
  bool loadingEarlier = false;
  final AcpSessionState state;
  final listeners = <StreamController<AgentThreadState>>{};
  AcpEventSocket? socket;

  void emit() {
    final s = state.toState();
    for (final c in listeners) {
      c.add(s);
    }
  }
}
