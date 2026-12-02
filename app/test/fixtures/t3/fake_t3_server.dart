// In-process fake of the T3 Code server endpoints T3Backend uses (t3 v0.1.13), for tests.
// Serves under a path prefix like the Covey gateway does, checks a test auth header on HTTP
// requests, mints wsTickets and speaks Effect RPC JSON frames over the WebSocket.

import 'dart:async';
import 'dart:convert';
import 'dart:io';

typedef FakeRpcHandler = void Function(
  FakeT3Conn conn,
  String id,
  String tag,
  Object? payload,
);

/// Reads a JSON fixture from test/fixtures/t3/.
Object? t3Fixture(String name) =>
    jsonDecode(File('test/fixtures/t3/$name').readAsStringSync());

/// Reads a JSON-lines fixture from test/fixtures/t3/.
List<Object?> t3FixtureLines(String name) => [
  for (final l in File('test/fixtures/t3/$name').readAsLinesSync())
    if (l.trim().isNotEmpty) jsonDecode(l),
];

class FakeT3Conn {
  FakeT3Conn(this.socket, this.server);
  final WebSocket socket;
  final FakeT3Server server;

  void send(Object message) => socket.add(jsonEncode(message));
  void exit(String id, Object? value) => send({
    '_tag': 'Exit',
    'requestId': id,
    'exit': {'_tag': 'Success', 'value': value},
  });
  void fail(String id, Map<String, Object?> error) => send({
    '_tag': 'Exit',
    'requestId': id,
    'exit': {
      '_tag': 'Failure',
      'cause': [
        {'_tag': 'Fail', 'error': error},
      ],
    },
  });
  void chunk(String id, List<Object?> values) =>
      send({'_tag': 'Chunk', 'requestId': id, 'values': values});
}

class FakeT3Server {
  FakeT3Server._(this._server, this.handler);

  static const authHeader = 'x-test-auth';
  static const authValue = 'test-secret';
  static const prefix = '/d/test/';

  final HttpServer _server;
  FakeRpcHandler handler;
  int protocolVersion = 2;

  /// Set to make the upgrade itself refuse with 426, as a server on another protocol does.
  int? upgradeProtocolVersion;
  final requests = <({String tag, Object? payload, String id})>[];
  final acks = <String>[];
  final interrupts = <String>[];
  final conns = <FakeT3Conn>[];
  final _tickets = <String>{};
  int upgrades = 0;
  int _ticketCount = 0;
  final _requestController =
      StreamController<({String tag, Object? payload, String id})>.broadcast();

  Stream<({String tag, Object? payload, String id})> get onRequest =>
      _requestController.stream;

  Uri get baseUri => Uri.parse('http://127.0.0.1:${_server.port}$prefix');
  Map<String, String> get headers => const {authHeader: authValue};

  static Future<FakeT3Server> start(FakeRpcHandler handler) async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    final fake = FakeT3Server._(server, handler);
    server.listen(fake._handle);
    return fake;
  }

  Future<void> _handle(HttpRequest req) async {
    final path = req.uri.path;
    if (!path.startsWith(prefix)) return _status(req, 404);
    final rel = path.substring(prefix.length);
    if (rel == '.well-known/t3/environment' && req.method == 'GET') {
      final env = Map<String, Object?>.from(
        t3Fixture('environment.json') as Map,
      );
      env['orchestrationProtocolVersion'] = protocolVersion;
      return _json(req, 200, env);
    }
    if (rel == 'api/auth/websocket-ticket' && req.method == 'POST') {
      if (req.headers.value(authHeader) != authValue) return _status(req, 401);
      final ticket = 'ticket-${_ticketCount++}';
      _tickets.add(ticket);
      return _json(req, 200, {
        'ticket': ticket,
        'expiresAt': '2099-01-01T00:00:00.000Z',
      });
    }
    if (rel == 'ws') {
      final q = req.uri.queryParameters;
      if (upgradeProtocolVersion != null || q['orchestrationProtocol'] != '2') {
        return _json(req, 426, {
          'code': 'orchestration_protocol_incompatible',
          'message': 'Update this client.',
          'orchestrationProtocolVersion': upgradeProtocolVersion ?? 2,
        });
      }
      if (!_tickets.remove(q['wsTicket'])) return _status(req, 401);
      if (req.headers.value(authHeader) != authValue) return _status(req, 401);
      upgrades++;
      final ws = await WebSocketTransformer.upgrade(req);
      final conn = FakeT3Conn(ws, this);
      conns.add(conn);
      ws.listen(
        (data) => _onFrame(conn, data as String),
        onDone: () => conns.remove(conn),
      );
      return;
    }
    return _status(req, 404);
  }

  void _onFrame(FakeT3Conn conn, String data) {
    final m = jsonDecode(data) as Map;
    switch (m['_tag']) {
      case 'Ping':
        conn.send({'_tag': 'Pong'});
      case 'Ack':
        acks.add(m['requestId'].toString());
      case 'Interrupt':
        interrupts.add(m['requestId'].toString());
      case 'Request':
        final r = (
          tag: m['tag'] as String,
          payload: m['payload'],
          id: m['id'].toString(),
        );
        requests.add(r);
        _requestController.add(r);
        handler(conn, r.id, r.tag, r.payload);
    }
  }

  /// Drops every open socket, as a network loss would.
  Future<void> dropAll() async {
    for (final c in conns.toList()) {
      await c.socket.close(1001, 'going away');
    }
  }

  /// Sends a message to every open socket.
  void broadcast(Object message) {
    for (final c in conns) {
      c.send(message);
    }
  }

  Future<void> _status(HttpRequest req, int code) async {
    req.response.statusCode = code;
    await req.response.close();
  }

  Future<void> _json(HttpRequest req, int code, Object body) async {
    req.response
      ..statusCode = code
      ..headers.contentType = ContentType.json
      ..write(jsonEncode(body));
    await req.response.close();
  }

  Future<void> close() async {
    await dropAll();
    await _requestController.close();
    await _server.close(force: true);
  }
}
