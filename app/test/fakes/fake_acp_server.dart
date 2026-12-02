// In-process fake of Covey's built-in agent host, API `covey-agents/1` (docs/AGENTS_ACP.md),
// served under `/d/<device>/agents/v1/` like the loopback gateway, gateway header required.

import 'dart:async';
import 'dart:convert';
import 'dart:io';

class FakeAcpRequest {
  FakeAcpRequest(this.method, this.path, this.query, this.body);
  final String method;

  /// Path below `agents/v1/`, for example `sessions/s1/prompt`.
  final String path;
  final Map<String, String> query;
  final Map<String, Object?>? body;
  @override
  String toString() => '$method $path $query ${jsonEncode(body)}';
}

class FakeAcpSession {
  FakeAcpSession(this.summary);
  Map<String, Object?> summary;

  /// Item ID → (seq of its latest version, item), in insertion order.
  final items = <String, ({int seq, Map<String, Object?> item})>{};
  final sockets = <WebSocket>{};
  int seq = 0;
  String get id => summary['id'] as String;
}

class FakeAcpServer {
  FakeAcpServer._(this._server);

  static const token = 'gw-token';
  static const device = 'local';

  final HttpServer _server;
  final requests = <FakeAcpRequest>[];
  final _requestEvents = StreamController<FakeAcpRequest>.broadcast();
  final upgrades = <Uri>[];

  List<Map<String, Object?>> providers = [];

  /// `GET setup` reply; `PUT setup` merges `enabled` and `providers` switches into it.
  Map<String, Object?> setup = {
    'enabled': false,
    'os': 'linux',
    'terminalReady': true,
    'providers': <Map<String, Object?>>[],
  };
  Map<String, List<String>> dirs = {};
  String home = '/home/u';
  final sessions = <String, FakeAcpSession>{};
  final _listSockets = <WebSocket>{};
  int _listSeq = 0;
  int _nextSession = 1;
  int _clock = 0;

  /// When set, every request fails with this status and `{"code","message"}`.
  ({int status, String code, String message})? failWith;

  Uri get baseUri => Uri.parse('http://127.0.0.1:${_server.port}/d/$device/');
  Map<String, String> get headers => {'X-Covey-Gateway': token};
  Stream<FakeAcpRequest> get onRequest => _requestEvents.stream;

  static Future<FakeAcpServer> start() async {
    final server = FakeAcpServer._(
      await HttpServer.bind(InternetAddress.loopbackIPv4, 0),
    );
    server._server.listen(server._handle);
    return server;
  }

  Future<void> close() async {
    await dropSockets();
    await _requestEvents.close();
    await _server.close(force: true);
  }

  String now() => DateTime.utc(2026, 12, 2, 10, 0, _clock++).toIso8601String();

  /// Adds a session directly (as if started earlier).
  FakeAcpSession addSession(Map<String, Object?> summary) {
    final s = FakeAcpSession({
      'providerId': 'qwen',
      'title': '',
      'cwd': home,
      'status': 'idle',
      'model': null,
      'mode': null,
      'updatedAt': now(),
      'preview': '',
      ...summary,
    });
    sessions[s.id] = s;
    _broadcastList();
    return s;
  }

  /// Inserts or replaces an item and sends it to the session's watchers.
  void putItem(String sessionId, Map<String, Object?> item) {
    final s = sessions[sessionId]!;
    final seq = ++s.seq;
    s.items[item['id'] as String] = (seq: seq, item: item);
    _send(s.sockets, {'type': 'item', 'seq': seq, 'item': item});
  }

  /// Sends a raw event to the session's watchers (for unknown types and fields).
  void sendRaw(String sessionId, Map<String, Object?> event) =>
      _send(sessions[sessionId]!.sockets, event);

  void updateSummary(String sessionId, Map<String, Object?> changes) {
    final s = sessions[sessionId]!;
    s.summary = {...s.summary, ...changes, 'updatedAt': now()};
    final seq = ++s.seq;
    _send(s.sockets, {'type': 'summary', 'seq': seq, 'summary': s.summary});
    _broadcastList();
  }

  /// Drops every open event stream, as a restarting host or a network change would.
  Future<void> dropSockets() async {
    final all = [
      ..._listSockets,
      for (final s in sessions.values) ...s.sockets,
    ];
    _listSockets.clear();
    for (final s in sessions.values) {
      s.sockets.clear();
    }
    for (final ws in all) {
      await ws.close(WebSocketStatus.goingAway);
    }
  }

  int get openSockets =>
      _listSockets.length +
      sessions.values.fold(0, (n, s) => n + s.sockets.length);

  List<Map<String, Object?>> _sortedSummaries() {
    final list = [for (final s in sessions.values) s.summary];
    list.sort(
      (a, b) => (b['updatedAt'] as String).compareTo(a['updatedAt'] as String),
    );
    return list;
  }

  void _broadcastList() => _send(_listSockets, {
    'type': 'sessions',
    'seq': ++_listSeq,
    'sessions': _sortedSummaries(),
  });

  void _send(Iterable<WebSocket> sockets, Map<String, Object?> event) {
    final text = jsonEncode(event);
    for (final ws in sockets) {
      ws.add(text);
    }
  }

  Future<void> _handle(HttpRequest req) async {
    final res = req.response;
    Future<void> reply(int status, Object? body) async {
      res.statusCode = status;
      res.headers.contentType = ContentType.json;
      res.write(jsonEncode(body));
      await res.close();
    }

    Future<void> error(int status, String code, String message) =>
        reply(status, {'code': code, 'message': message});

    const prefix = '/d/$device/agents/v1/';
    if (req.headers.value('X-Covey-Gateway') != token) {
      return error(401, 'unauthorized', 'gateway token required');
    }
    if (!req.uri.path.startsWith(prefix)) {
      return error(404, 'not_found', 'no route ${req.uri.path}');
    }
    final path = req.uri.path.substring(prefix.length);
    final text = await utf8.decoder.bind(req).join();
    Map<String, Object?>? body;
    if (text.isNotEmpty) {
      try {
        body = Map<String, Object?>.from(jsonDecode(text) as Map);
      } catch (_) {
        return error(400, 'bad_request', 'body is not a JSON object');
      }
    }
    final r = FakeAcpRequest(req.method, path, req.uri.queryParameters, body);
    if (path != 'events') {
      requests.add(r);
      _requestEvents.add(r);
    }
    final fail = failWith;
    if (fail != null) return error(fail.status, fail.code, fail.message);

    // Route on decoded segments: a session ID may contain escaped characters.
    final parts = req.uri.pathSegments.skip(4).toList();
    switch ((req.method, parts)) {
      case ('GET', ['providers']):
        return reply(200, {'providers': providers});
      case ('GET', ['setup']):
        return reply(200, setup);
      case ('PUT', ['setup']):
        if (body?['enabled'] is bool) setup['enabled'] = body!['enabled'];
        final sw = body?['providers'];
        if (sw is Map) {
          for (final p in (setup['providers'] as List).cast<Map>()) {
            if (sw[p['id']] is bool) {
              p['enabled'] = sw[p['id']];
              if (sw[p['id']] == true && p['installed'] != true) {
                p['job'] = {'state': 'running', 'step': 'Install ${p['id']}'};
              }
            }
          }
        }
        return reply(200, setup);
      case ('POST', ['setup', 'providers', final id, 'install']):
        for (final p in (setup['providers'] as List).cast<Map>()) {
          if (p['id'] == id) {
            p['job'] = {'state': 'running', 'step': 'Install $id'};
          }
        }
        return reply(200, setup);
      case ('GET', ['dirs']):
        final p = req.uri.queryParameters['path'] ?? home;
        final children = dirs[p];
        if (children == null) {
          return error(404, 'not_found', 'no such directory: $p');
        }
        return reply(200, {'path': p, 'directories': children});
      case ('GET', ['sessions']):
        return reply(200, {'sessions': _sortedSummaries()});
      case ('POST', ['sessions']):
        final b = body ?? const {};
        for (final k in ['providerId', 'cwd', 'prompt']) {
          if (b[k] is! String || (b[k] as String).isEmpty) {
            return error(400, 'bad_request', '$k is required');
          }
        }
        final mode = b['mode'];
        if (mode != null &&
            !const [
              'approval-required',
              'auto-accept-edits',
              'auto',
              'full-access',
            ].contains(mode)) {
          return error(400, 'bad_request', 'unknown mode $mode');
        }
        final id = 's${_nextSession++}';
        addSession({
          'id': id,
          'providerId': b['providerId'],
          'cwd': b['cwd'],
          'title': (b['prompt'] as String).split('\n').first,
          'status': 'running',
          'model': b['model'],
          'mode': mode,
          'preview': b['prompt'],
        });
        putItem(id, {
          'id': 'u1',
          'kind': 'user',
          'text': b['prompt'],
          'at': now(),
        });
        return reply(200, {'id': id});
      case ('POST', ['sessions', final id, final action]):
        final s = sessions[id];
        if (s == null) return error(404, 'not_found', 'no session $id');
        switch (action) {
          case 'prompt':
            final t = body?['text'];
            if (t is! String || t.isEmpty) {
              return error(400, 'bad_request', 'text is required');
            }
            putItem(id, {
              'id': 'u${s.seq + 1}',
              'kind': 'user',
              'text': t,
              'at': now(),
            });
            updateSummary(id, {'status': 'running', 'preview': t});
          case 'permission':
            final rid = body?['requestId'];
            final opt = body?['optionId'];
            final entry = s.items.values
                .where(
                  (e) =>
                      e.item['kind'] == 'permission' &&
                      e.item['requestId'] == rid,
                )
                .firstOrNull;
            if (entry == null) {
              return error(404, 'not_found', 'no permission request $rid');
            }
            final options = (entry.item['options'] as List).cast<Map>();
            if (!options.any((o) => o['id'] == opt)) {
              return error(400, 'bad_request', 'unknown option $opt');
            }
            putItem(id, {...entry.item, 'resolved': opt});
            updateSummary(id, {'status': 'running'});
          case 'cancel':
            updateSummary(id, {'status': 'idle'});
          case 'mode':
            updateSummary(id, {'mode': body?['mode']});
          case 'mute':
            updateSummary(id, {'muted': body?['muted'] == true});
          default:
            return error(404, 'not_found', 'no route $path');
        }
        return reply(200, <String, Object?>{});
      case ('GET', ['sessions', final id, 'items']):
        final s = sessions[id];
        if (s == null) return error(404, 'not_found', 'no session $id');
        final all = [for (final e in s.items.values) e.item];
        final before =
            (int.tryParse(req.uri.queryParameters['before'] ?? '') ??
                    all.length)
                .clamp(0, all.length);
        final limit =
            int.tryParse(req.uri.queryParameters['limit'] ?? '') ?? 50;
        final offset = (before - limit).clamp(0, before);
        return reply(200, {
          'items': all.sublist(offset, before),
          'offset': offset,
          'total': all.length,
        });
      case ('DELETE', ['sessions', final id]):
        if (sessions[id] == null) {
          return error(404, 'not_found', 'no session $id');
        }
        updateSummary(id, {'status': 'ended'});
        return reply(200, <String, Object?>{});
      case ('GET', ['events']):
        return _events(req);
      default:
        return error(404, 'not_found', 'no route ${req.method} $path');
    }
  }

  Future<void> _events(HttpRequest req) async {
    final q = req.uri.queryParameters;
    final sessionId = q['session'];
    final since = int.tryParse(q['since'] ?? '');
    final session = sessionId == null ? null : sessions[sessionId];
    if (sessionId != null && session == null) {
      req.response.statusCode = 404;
      req.response.headers.contentType = ContentType.json;
      req.response.write(
        jsonEncode({'code': 'not_found', 'message': 'no session $sessionId'}),
      );
      await req.response.close();
      return;
    }
    if (!WebSocketTransformer.isUpgradeRequest(req)) {
      req.response.statusCode = 400;
      await req.response.close();
      return;
    }
    upgrades.add(req.uri);
    final ws = await WebSocketTransformer.upgrade(req);
    if (session == null) {
      _listSockets.add(ws);
      ws.listen((_) {}, onDone: () => _listSockets.remove(ws));
      return;
    }
    session.sockets.add(ws);
    ws.listen((_) {}, onDone: () => session.sockets.remove(ws));
    final partial = since != null && since <= session.seq;
    final tail = int.tryParse(q['tail'] ?? '') ?? 0;
    final offset = !partial && tail > 0 && session.items.length > tail
        ? session.items.length - tail
        : 0;
    ws.add(
      jsonEncode({
        'type': 'snapshot',
        'seq': session.seq,
        'summary': session.summary,
        'total': session.items.length,
        'offset': offset,
        'items': [
          for (final e in session.items.values.skip(offset))
            if (!partial || e.seq > since) e.item,
        ],
        'partial': ?(partial ? true : null),
      }),
    );
  }
}
