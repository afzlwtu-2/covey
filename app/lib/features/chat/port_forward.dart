// Opens a paired device's loopback web address (http://localhost:8080 that an agent started there) on this device through `covey-core port-forward PEER PORT`, one forward per device and port kept while the app runs.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import '../../core/bridge.dart';

/// True for an address on the machine itself: localhost, 127.x, ::1, 0.0.0.0.
bool isLoopbackUri(Uri uri) {
  final h = uri.host.toLowerCase();
  return h == 'localhost' ||
      h.startsWith('127.') ||
      h == '0.0.0.0' ||
      h == '::1' ||
      h == '[::1]';
}

class PortForwards {
  PortForwards._();

  static final _running = <String, Future<({int port, Process process})>>{};

  /// [uri] (a loopback address on [peer]) rewritten to a local port that forwards to it.
  static Future<Uri> localUri(CoreBridge core, String peer, Uri uri) async {
    final remote = uri.hasPort ? uri.port : (uri.scheme == 'https' ? 443 : 80);
    final local = await _forward(core, peer, remote);
    return uri.replace(host: '127.0.0.1', port: local);
  }

  static Future<int> _forward(CoreBridge core, String peer, int remote) async {
    final key = '$peer:$remote';
    final running = _running[key];
    if (running != null) {
      try {
        final r = await running;
        return r.port;
      } catch (_) {
        _running.remove(key);
      }
    }
    final started = _start(core, peer, remote);
    _running[key] = started;
    try {
      final r = await started;
      unawaited(
        r.process.exitCode.then((_) {
          if (identical(_running[key], started)) _running.remove(key);
        }),
      );
      return r.port;
    } catch (e) {
      _running.remove(key);
      rethrow;
    }
  }

  static Future<({int port, Process process})> _start(
    CoreBridge core,
    String peer,
    int remote,
  ) async {
    final process = await core.startCliProcess([
      'port-forward',
      peer,
      '$remote',
    ]);
    final errors = StringBuffer();
    process.stderr
        .transform(utf8.decoder)
        .listen(errors.write, onError: (_) {});
    final first = Completer<String>();
    process.stdout
        .transform(utf8.decoder)
        .transform(const LineSplitter())
        .listen(
          (line) {
            if (!first.isCompleted) first.complete(line);
          },
          onDone: () {
            if (!first.isCompleted) first.completeError(StateError('exited'));
          },
          onError: (_) {},
        );
    try {
      final line = await first.future.timeout(const Duration(seconds: 50));
      final port = (jsonDecode(line) as Map)['port'];
      if (port is! int) throw StateError(line);
      return (port: port, process: process);
    } catch (_) {
      process.kill();
      final detail = errors.toString().trim();
      throw StateError(
        detail.isEmpty
            ? 'The device did not answer the forward request.'
            : detail.split('\n').last,
      );
    }
  }
}
