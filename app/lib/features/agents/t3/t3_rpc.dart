// Effect RPC over WebSocket, as T3 Code's server speaks it (effect 4.1 `RpcSerialization.json`).
//
// Each WebSocket text frame is one JSON message or a JSON array of messages.
// Client → server: `Request {id, tag, payload, headers}`, `Ack {requestId}` after every stream
// chunk (the server waits for it before sending the next one), `Interrupt {requestId}` to cancel,
// and `Ping` every few seconds. Server → client: `Chunk {requestId, values}` for streams,
// `Exit {requestId, exit}` to end a request, `Defect`, `Pong` and `ClientProtocolError`.

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

/// A request that ended with a failure from the server (a T3 tagged error, a defect or an
/// interrupt), or that could not finish because the socket closed.
class T3RpcException implements Exception {
  const T3RpcException(
    this.tag,
    this.message, {
    this.error,
    this.disconnected = false,
  });

  /// The RPC method, for example `orchestration.dispatchCommand`.
  final String tag;
  final String message;

  /// The server's error object (`{_tag: ..., message: ...}`) when it sent one.
  final Object? error;

  /// True when the socket closed before the request finished.
  final bool disconnected;

  String? get errorTag =>
      error is Map ? (error as Map)['_tag'] as String? : null;

  @override
  String toString() => 'T3 $tag failed: $message';
}

/// The WebSocket upgrade was refused with an HTTP status.
class T3UpgradeException implements Exception {
  const T3UpgradeException(this.statusCode, this.body);
  final int statusCode;
  final String body;
  @override
  String toString() => 'T3 WebSocket upgrade refused: HTTP $statusCode';
}

typedef T3FrameLogger = void Function(bool outbound, String frame);

/// One WebSocket session; never reconnects by itself. [done] completes when it closes.
class T3RpcSession {
  T3RpcSession._(
    this._socket, {
    this.pingInterval = const Duration(seconds: 5),
    this.pingTimeout = const Duration(seconds: 15),
    this.logger,
  }) {
    _lastInbound = DateTime.now();
    _sub = _socket.listen(
      _onFrame,
      onDone: _onClosed,
      onError: (_) => _onClosed(),
    );
    _pinger = Timer.periodic(pingInterval, (_) => _ping());
  }

  final WebSocket _socket;
  final Duration pingInterval;
  final Duration pingTimeout;
  final T3FrameLogger? logger;
  late final StreamSubscription _sub;
  late final Timer _pinger;
  late DateTime _lastInbound;
  int _nextId = 0;
  String _pendingParts = '';
  final _calls = <String, ({String tag, Completer<Object?> completer})>{};
  final _streams =
      <String, ({String tag, StreamController<Object?> controller})>{};
  final _done = Completer<void>();
  bool _closed = false;

  Future<void> get done => _done.future;
  bool get isClosed => _closed;

  /// Opens the upgrade on [uri] (`ws://` or `wss://`) with [headers]; refusals throw
  /// [T3UpgradeException] carrying the HTTP status and body.
  static Future<T3RpcSession> open(
    Uri uri, {
    Map<String, String> headers = const {},
    Duration timeout = const Duration(seconds: 15),
    Duration pingInterval = const Duration(seconds: 5),
    Duration pingTimeout = const Duration(seconds: 15),
    T3FrameLogger? logger,
  }) async {
    final client = HttpClient()..connectionTimeout = timeout;
    try {
      final httpUri = uri.replace(
        scheme: uri.scheme == 'wss' ? 'https' : 'http',
      );
      final request = await client.openUrl('GET', httpUri).timeout(timeout);
      final random = Random.secure();
      final key = base64.encode(
        List<int>.generate(16, (_) => random.nextInt(256)),
      );
      request.headers
        ..set(HttpHeaders.connectionHeader, 'Upgrade')
        ..set(HttpHeaders.upgradeHeader, 'websocket')
        ..set('Sec-WebSocket-Version', '13')
        ..set('Sec-WebSocket-Key', key);
      headers.forEach(request.headers.set);
      request.followRedirects = false;
      final response = await request.close().timeout(timeout);
      if (response.statusCode != HttpStatus.switchingProtocols) {
        final body = await response
            .transform(utf8.decoder)
            .join()
            .timeout(timeout, onTimeout: () => '');
        throw T3UpgradeException(response.statusCode, body);
      }
      final socket = await response.detachSocket();
      final ws = WebSocket.fromUpgradedSocket(socket, serverSide: false);
      return T3RpcSession._(
        ws,
        pingInterval: pingInterval,
        pingTimeout: pingTimeout,
        logger: logger,
      );
    } finally {
      client.close();
    }
  }

  /// Sends a request and completes with its success value.
  Future<Object?> call(String tag, Object? payload) {
    if (_closed) {
      return Future.error(
        T3RpcException(tag, 'not connected', disconnected: true),
      );
    }
    final id = '${_nextId++}';
    final completer = Completer<Object?>();
    _calls[id] = (tag: tag, completer: completer);
    _send({
      '_tag': 'Request',
      'id': id,
      'tag': tag,
      'payload': payload,
      'headers': const [],
    });
    return completer.future;
  }

  /// Sends a streaming request. Cancelling the subscription interrupts it on the server.
  Stream<Object?> stream(String tag, Object? payload) {
    late final StreamController<Object?> controller;
    String? id;
    controller = StreamController<Object?>(
      onListen: () {
        if (_closed) {
          controller.addError(
            T3RpcException(tag, 'not connected', disconnected: true),
          );
          controller.close();
          return;
        }
        id = '${_nextId++}';
        _streams[id!] = (tag: tag, controller: controller);
        _send({
          '_tag': 'Request',
          'id': id,
          'tag': tag,
          'payload': payload,
          'headers': const [],
        });
      },
      onCancel: () {
        final rid = id;
        if (rid != null && _streams.remove(rid) != null && !_closed) {
          _send({'_tag': 'Interrupt', 'requestId': rid});
        }
      },
    );
    return controller.stream;
  }

  Future<void> close() async {
    if (_closed) return;
    try {
      _send({'_tag': 'Eof'});
    } catch (_) {}
    await _socket
        .close(WebSocketStatus.normalClosure)
        .timeout(const Duration(seconds: 2), onTimeout: () => null);
    _onClosed();
  }

  void _send(Map<String, Object?> message) {
    if (_closed) return;
    final text = jsonEncode(message);
    logger?.call(true, text);
    _socket.add(text);
  }

  void _ping() {
    if (_closed) return;
    if (DateTime.now().difference(_lastInbound) > pingTimeout) {
      // The host went quiet: drop the socket so the owner reconnects.
      _socket.close(4000, 'ping timeout');
      _onClosed();
      return;
    }
    _send({'_tag': 'Ping'});
  }

  void _onFrame(dynamic data) {
    _lastInbound = DateTime.now();
    if (data is! String) return;
    // Servers asked for `frameParts` split large frames; joining them costs nothing.
    if (data.startsWith('\u001e')) {
      _pendingParts += data.substring(1);
      return;
    }
    final text = _pendingParts.isEmpty ? data : _pendingParts + data;
    _pendingParts = '';
    logger?.call(false, text);
    Object? decoded;
    try {
      decoded = jsonDecode(text);
    } catch (_) {
      return;
    }
    final messages = decoded is List ? decoded : [decoded];
    for (final m in messages) {
      if (m is Map) _onMessage(m);
    }
  }

  void _onMessage(Map message) {
    final requestId = message['requestId']?.toString();
    switch (message['_tag']) {
      case 'Chunk':
        final entry = _streams[requestId];
        if (entry == null) return;
        final values = message['values'];
        if (values is List) {
          for (final v in values) {
            entry.controller.add(v);
          }
        }
        _send({'_tag': 'Ack', 'requestId': requestId});
      case 'Exit':
        final exit = message['exit'];
        final call = _calls.remove(requestId);
        final stream = _streams.remove(requestId);
        final tag = call?.tag ?? stream?.tag ?? '?';
        if (exit is Map && exit['_tag'] == 'Success') {
          call?.completer.complete(exit['value']);
          stream?.controller.close();
        } else {
          final error = _exitError(tag, exit);
          call?.completer.completeError(error);
          stream?.controller
            ?..addError(error)
            ..close();
        }
      case 'Defect':
        _failAll(
          T3RpcException('?', 'server defect: ${_describe(message['defect'])}'),
        );
      case 'ClientProtocolError':
        final ids = message['requestIds'];
        final error = T3RpcException(
          '?',
          'protocol error: ${_describe(message['error'])}',
        );
        if (ids is List) {
          for (final id in ids) {
            _calls.remove(id.toString())?.completer.completeError(error);
            _streams.remove(id.toString())?.controller
              ?..addError(error)
              ..close();
          }
        } else {
          _failAll(error);
        }
      default:
      // Pong, heartbeats and unknown messages only count as liveness.
    }
  }

  static T3RpcException _exitError(String tag, Object? exit) {
    final cause = exit is Map ? exit['cause'] : null;
    if (cause is List) {
      for (final c in cause) {
        if (c is Map && c['_tag'] == 'Fail') {
          final err = c['error'];
          return T3RpcException(tag, _describe(err), error: err);
        }
      }
      for (final c in cause) {
        if (c is Map && c['_tag'] == 'Die') {
          return T3RpcException(
            tag,
            'defect: ${_describe(c['defect'])}',
            error: c['defect'],
          );
        }
      }
      if (cause.any((c) => c is Map && c['_tag'] == 'Interrupt')) {
        return T3RpcException(tag, 'interrupted');
      }
    }
    return T3RpcException(tag, 'failed');
  }

  static String _describe(Object? error) {
    if (error is Map) {
      final message = error['message'];
      if (message is String && message.isNotEmpty) return message;
      final tag = error['_tag'];
      if (tag is String) return tag;
    }
    if (error is String) return error;
    return jsonEncode(error);
  }

  void _failAll(T3RpcException error) {
    final calls = _calls.values.toList();
    final streams = _streams.values.toList();
    _calls.clear();
    _streams.clear();
    for (final c in calls) {
      c.completer.completeError(error);
    }
    for (final s in streams) {
      s.controller
        ..addError(error)
        ..close();
    }
  }

  void _onClosed() {
    if (_closed) return;
    _closed = true;
    _pinger.cancel();
    _sub.cancel();
    _failAll(
      const T3RpcException('?', 'connection closed', disconnected: true),
    );
    if (!_done.isCompleted) _done.complete();
  }
}
