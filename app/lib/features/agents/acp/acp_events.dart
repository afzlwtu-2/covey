// One `covey-agents/1` event stream (`GET agents/v1/events`, WebSocket) that reconnects by
// itself with backoff. The owner supplies the URL for each attempt, so it can carry the latest
// `since` sequence number and the host replays only what the client missed.

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'acp_mapping.dart';

/// An HTTP error from the agent host: `{"code","message"}` with a 4xx/5xx status.
class AcpApiException implements Exception {
  const AcpApiException(this.statusCode, this.code, this.message, {this.path});
  final int statusCode;
  final String? code;
  final String message;
  final String? path;

  /// Retrying the same request cannot succeed (bad request, not shared, unknown session).
  bool get permanent =>
      statusCode >= 400 &&
      statusCode < 500 &&
      statusCode != 408 &&
      statusCode != 429;

  static AcpApiException fromBody(int status, String body, {String? path}) {
    String? code;
    String? message;
    try {
      final m = acpMap(jsonDecode(body));
      code = acpString(m['code']);
      message = acpString(m['message']);
    } catch (_) {}
    if (message == null || message.isEmpty) {
      message = status == 404 && code == null
          ? 'the agent host on that device does not serve covey-agents/1 (it may need an update)'
          : 'HTTP $status';
    }
    return AcpApiException(status, code, message, path: path);
  }

  @override
  String toString() => message;
}

class AcpEventSocket {
  AcpEventSocket({
    required this.uri,
    required this.headers,
    required this.onEvent,
    required this.onError,
    this.onOpen,
    this.pingInterval = const Duration(seconds: 20),
    this.maxReconnectDelay = const Duration(seconds: 15),
    this.timeout = const Duration(seconds: 15),
  });

  /// URL of the next attempt (`ws://` or `wss://`).
  final Uri Function() uri;
  final Map<String, String> headers;
  final void Function(Map<String, Object?> event) onEvent;

  /// Reported on the first failure of a series and on permanent failures.
  final void Function(Object error) onError;

  /// Called after each successful (re)connect.
  final void Function()? onOpen;

  /// Client WebSocket pings; the connection drops when a pong does not come back in time.
  final Duration pingInterval;
  final Duration maxReconnectDelay;
  final Duration timeout;

  WebSocket? _socket;
  StreamSubscription<dynamic>? _sub;
  Timer? _retry;
  bool _stopped = true;
  bool _connecting = false;
  int _attempt = 0;
  Object? _fatal;

  bool get connected => _socket != null;
  Object? get fatal => _fatal;

  void start() {
    if (!_stopped) return;
    _stopped = false;
    _fatal = null;
    _attempt = 0;
    unawaited(_connect());
  }

  Future<void> stop() async {
    _stopped = true;
    _retry?.cancel();
    _retry = null;
    final s = _socket;
    _socket = null;
    await _sub?.cancel();
    _sub = null;
    await s
        ?.close(WebSocketStatus.normalClosure)
        .timeout(const Duration(seconds: 2), onTimeout: () => null);
  }

  Future<void> _connect() async {
    if (_stopped || _connecting) return;
    _connecting = true;
    try {
      final ws = await _open(uri());
      if (_stopped) {
        unawaited(ws.close(WebSocketStatus.normalClosure));
        return;
      }
      ws.pingInterval = pingInterval;
      _socket = ws;
      _sub = ws.listen(
        (data) {
          if (data is! String) return;
          Object? decoded;
          try {
            decoded = jsonDecode(data);
          } catch (_) {
            return;
          }
          _attempt = 0;
          for (final m in decoded is List ? decoded : [decoded]) {
            if (m is Map) onEvent(acpMap(m));
          }
        },
        onDone: () => _dropped(ws),
        onError: (_) => _dropped(ws),
        cancelOnError: true,
      );
      onOpen?.call();
    } on AcpApiException catch (e) {
      if (e.permanent) {
        _fatal = e;
        _stopped = true;
        onError(e);
        return;
      }
      _failed(e);
    } catch (e) {
      _failed(e);
    } finally {
      _connecting = false;
    }
  }

  void _failed(Object e) {
    if (_attempt == 0) onError(e);
    _schedule();
  }

  void _dropped(WebSocket ws) {
    if (!identical(_socket, ws)) return;
    _socket = null;
    _sub = null;
    _schedule();
  }

  void _schedule() {
    if (_stopped || _retry != null) return;
    final ms = min(
      maxReconnectDelay.inMilliseconds,
      250 * (1 << min(_attempt, 10)),
    );
    _attempt++;
    _retry = Timer(Duration(milliseconds: ms), () {
      _retry = null;
      unawaited(_connect());
    });
  }

  /// Opens the upgrade by hand so a refusal keeps its HTTP status and `{"code","message"}`.
  Future<WebSocket> _open(Uri wsUri) async {
    final client = HttpClient()..connectionTimeout = timeout;
    try {
      final httpUri = wsUri.replace(
        scheme: wsUri.scheme == 'wss' ? 'https' : 'http',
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
        throw AcpApiException.fromBody(
          response.statusCode,
          body,
          path: httpUri.path,
        );
      }
      final socket = await response.detachSocket();
      return WebSocket.fromUpgradedSocket(socket, serverSide: false);
    } finally {
      client.close();
    }
  }
}
