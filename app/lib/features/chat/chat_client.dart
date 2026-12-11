/// Client for the Covey agent's chat API on its private socket (STATE/chat.sock): this device's chats directly and a paired device's through `/peer/<id>/`, kept in sync by long polling.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';

/// An error reply from the chat API.
class ChatError implements Exception {
  ChatError(this.code, this.message);
  final String code;
  final String message;

  @override
  String toString() => message.isEmpty ? code : message;
}

/// Talks to the agent over its Unix socket.
class ChatClient {
  ChatClient(this.socketPath) {
    _http.connectionFactory = (uri, proxyHost, proxyPort) =>
        Socket.startConnect(
          InternetAddress(socketPath, type: InternetAddressType.unix),
          0,
        );
    _http.idleTimeout = const Duration(seconds: 20);
  }

  final String socketPath;
  final _http = HttpClient();

  static String _base(String? host) => host == null ? '' : '/peer/$host';

  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    final uri = Uri(
      scheme: 'http',
      host: 'covey',
      path: '${_base(host)}/v1/chat$path',
      queryParameters: query == null || query.isEmpty ? null : query,
    );
    try {
      final req = await _http.openUrl(method, uri).timeout(timeout);
      if (body != null) {
        req.headers.contentType = ContentType.json;
        req.write(jsonEncode(body));
      }
      final res = await req.close().timeout(timeout);
      final text = await res.transform(utf8.decoder).join().timeout(timeout);
      final decoded = text.isEmpty ? null : jsonDecode(text);
      if (res.statusCode >= 300) {
        final m = decoded is Map ? decoded : const {};
        throw ChatError(
          '${m['code'] ?? res.statusCode}',
          _friendly('${m['code'] ?? ''}', '${m['message'] ?? ''}'),
        );
      }
      return decoded;
    } on HttpException {
      throw ChatError('agent_down', 'Reconnecting to the Covey agent…');
    } on SocketException {
      throw ChatError(
        'agent_down',
        'The Covey agent on this device is not running.',
      );
    } on TimeoutException {
      throw ChatError('timeout', 'The device did not answer in time.');
    }
  }

  static String _friendly(String code, String message) => switch (code) {
    'ssh_approval_required' =>
      'Turn on Terminal and commands for this device on the other one first.',
    'chat_unavailable' || 'not_found' =>
      'Covey on that device is too old for agent chats; update it first.',
    'peer_unreachable' => 'Cannot reach that device right now.',
    _ => message.isEmpty ? code : message,
  };

  Future<Map<String, dynamic>> overview(String? host) async =>
      Map<String, dynamic>.from(await request('GET', host, '') as Map);

  Future<Map<String, dynamic>> create(
    String? host,
    Map<String, dynamic> req,
  ) async => Map<String, dynamic>.from(
    await request('POST', host, '/sessions', body: req) as Map,
  );

  Future<void> prompt(String? host, String id, String text) =>
      request('POST', host, '/sessions/$id/prompt', body: {'text': text});

  Future<void> answer(String? host, String id, Map<String, dynamic> answer) =>
      request('POST', host, '/sessions/$id/answer', body: answer);

  Future<Map<String, dynamic>> configure(
    String? host,
    String id,
    Map<String, dynamic> change,
  ) async => Map<String, dynamic>.from(
    await request('POST', host, '/sessions/$id/config', body: change) as Map,
  );

  Future<void> action(String? host, String id, String name) =>
      request('POST', host, '/sessions/$id/$name', body: const {});

  Future<void> delete(String? host, String id) =>
      request('DELETE', host, '/sessions/$id');

  Future<Map<String, dynamic>> events(
    String? host,
    String id,
    int after, {
    int wait = 25,
  }) async => Map<String, dynamic>.from(
    await request(
      'GET',
      host,
      '/sessions/$id/events',
      query: {'after': '$after', 'wait': '$wait'},
      timeout: Duration(seconds: wait + 20),
    ) as Map,
  );

  Future<Map<String, dynamic>> older(
    String? host,
    String id,
    String before,
  ) async => Map<String, dynamic>.from(
    await request(
      'GET',
      host,
      '/sessions/$id/items',
      query: {'before': before, 'limit': '100'},
    ) as Map,
  );

  Future<Map<String, dynamic>> history(
    String? host, {
    bool refresh = false,
  }) async => Map<String, dynamic>.from(
    await request(
      'GET',
      host,
      '/history',
      query: refresh ? {'refresh': '1'} : null,
      timeout: const Duration(seconds: 60),
    ) as Map,
  );

  Future<List<Map<String, dynamic>>> quota(
    String? host, {
    bool refresh = false,
  }) async {
    final r = await request(
      'GET',
      host,
      '/quota',
      query: refresh ? {'refresh': '1'} : null,
      timeout: const Duration(seconds: 60),
    );
    return [
      for (final q in (r is Map ? r['quotas'] as List? : null) ?? const [])
        if (q is Map) Map<String, dynamic>.from(q),
    ];
  }

  Future<Map<String, dynamic>> dirs(String? host, String? path) async =>
      Map<String, dynamic>.from(
        await request(
          'GET',
          host,
          '/dirs',
          query: path == null ? null : {'path': path},
        ) as Map,
      );

  /// The chat agent's MCP servers: `{servers, can_toggle, note}`.
  Future<Map<String, dynamic>> mcp(String? host, String id) async =>
      Map<String, dynamic>.from(
        await request(
          'GET',
          host,
          '/sessions/$id/mcp',
          timeout: const Duration(seconds: 75),
        ) as Map,
      );

  Future<Map<String, dynamic>> setMcp(
    String? host,
    String id,
    String name,
    bool enabled,
  ) async => Map<String, dynamic>.from(
    await request(
      'POST',
      host,
      '/sessions/$id/mcp',
      body: {'name': name, 'enabled': enabled},
      timeout: const Duration(seconds: 75),
    ) as Map,
  );

  /// Agent accounts with limits and the device's chat settings.
  Future<Map<String, dynamic>> accounts(
    String? host, {
    bool refresh = false,
  }) async => Map<String, dynamic>.from(
    await request(
      'GET',
      host,
      '/accounts',
      query: refresh ? {'refresh': '1'} : null,
      timeout: const Duration(seconds: 100),
    ) as Map,
  );

  Future<void> saveSettings(String? host, Map<String, dynamic> settings) =>
      request('POST', host, '/settings', body: settings);

  /// Sets ~/.agent-mode on that device (terminal agents read it too).
  Future<void> setMode(String? host, String mode) =>
      request('POST', host, '/mode', body: {'mode': mode});

  Future<void> warmup(String? host, String provider, String account) => request(
    'POST',
    host,
    '/accounts/warmup',
    body: {'provider': provider, 'account': account},
    timeout: const Duration(minutes: 7),
  );

  /// Starts signing an Antigravity account in through Covey; returns `{id, account, url}`.
  Future<Map<String, dynamic>> startAgyLogin(
    String? host,
    String account,
  ) async => Map<String, dynamic>.from(
    await request(
      'POST',
      host,
      '/accounts/agy-login',
      body: {'account': account},
      timeout: const Duration(seconds: 50),
    ) as Map,
  );

  /// Sends the code Google showed for a sign-in started with [startAgyLogin].
  Future<void> finishAgyLogin(String? host, String id, String code) => request(
    'POST',
    host,
    '/accounts/agy-login/$id',
    body: {'code': code},
    timeout: const Duration(seconds: 80),
  );

  Future<void> cancelAgyLogin(String? host, String id) =>
      request('DELETE', host, '/accounts/agy-login/$id');

  /// Forgets an Antigravity account signed in through Covey.
  Future<void> removeAgyAccount(String? host, String account) =>
      request('DELETE', host, '/accounts/agy/${Uri.encodeComponent(account)}');

  /// Starts a protocol check of one agent (a two-turn chat on its cheapest model).
  Future<void> smoke(String? host, String provider) =>
      request('POST', host, '/smoke', body: {'provider': provider});

  void close() => _http.close(force: true);
}

/// One chat kept in sync with its agent: description, timeline and connection state.
class ChatThread extends ChangeNotifier {
  ChatThread(this.client, this.host, this.id);

  final ChatClient client;
  final String? host;
  final String id;

  Map<String, dynamic> info = {};
  final List<Map<String, dynamic>> items = [];
  final Map<String, Map<String, dynamic>> _index = {};
  bool more = false;

  /// The item with [id], if loaded.
  Map<String, dynamic>? byId(String id) => _index[id];
  bool loaded = false;
  String? error;
  int _seq = 0;
  bool _running = false;
  bool _disposed = false;

  String get status => '${info['status'] ?? ''}';

  /// The agent is busy with a turn (not waiting for the owner).
  bool get working => status == 'working' || status == 'starting';

  /// The open request the owner should answer, newest first.
  Map<String, dynamic>? get openRequest {
    for (final it in items.reversed) {
      final r = it['request'];
      if (r is Map && r['state'] == 'open') return it;
    }
    return null;
  }

  void start() {
    if (_running) return;
    _running = true;
    unawaited(_loop());
  }

  Future<void> _loop() async {
    var backoff = 1;
    while (_running && !_disposed) {
      try {
        final ev = await client.events(
          host,
          id,
          _seq,
          wait: _seq == 0 ? 0 : 25,
        );
        if (_disposed) return;
        _apply(ev);
        backoff = 1;
        if (error != null) {
          error = null;
          notifyListeners();
        }
      } catch (e) {
        if (_disposed) return;
        error = e.toString();
        notifyListeners();
        if (e is ChatError && e.code == 'chat_gone') {
          _running = false;
          return;
        }
        await Future<void>.delayed(Duration(seconds: backoff));
        backoff = (backoff * 2).clamp(1, 10);
      }
    }
  }

  void _apply(Map<String, dynamic> ev) {
    final seq = (ev['seq'] as num?)?.toInt() ?? _seq;
    var changed = false;
    if (ev['reset'] == true) {
      items.clear();
      _index.clear();
      more = ev['more'] == true;
      changed = true;
    }
    if (ev['info'] is Map) {
      info = Map<String, dynamic>.from(ev['info'] as Map);
      changed = true;
    }
    for (final raw in (ev['items'] as List?) ?? const []) {
      if (raw is! Map) continue;
      final it = Map<String, dynamic>.from(raw);
      final id = '${it['id']}';
      final old = _index[id];
      if (old != null) {
        old
          ..clear()
          ..addAll(it);
      } else {
        items.add(it);
        _index[id] = it;
      }
      changed = true;
    }
    for (final d in (ev['deltas'] as List?) ?? const []) {
      if (d is! Map) continue;
      final it = _index['${d['id']}'];
      if (it == null) {
        _seq = 0; // out of step: fetch everything again
        return;
      }
      it['text'] = '${it['text'] ?? ''}${d['text']}';
      it['streaming'] = true;
      changed = true;
    }
    _seq = seq;
    if (!loaded) {
      loaded = true;
      changed = true;
    }
    if (changed) notifyListeners();
  }

  Future<void> loadOlder() async {
    if (!more || items.isEmpty) return;
    final r = await client.older(host, id, '${items.first['id']}');
    final older = [
      for (final it in (r['items'] as List?) ?? const [])
        if (it is Map) Map<String, dynamic>.from(it),
    ];
    for (final it in older.reversed) {
      if (_index.containsKey('${it['id']}')) continue;
      items.insert(0, it);
      _index['${it['id']}'] = it;
    }
    more = r['more'] == true;
    notifyListeners();
  }

  /// Re-reads everything (after the agent restarted or the link came back).
  void resync() => _seq = 0;

  @override
  void dispose() {
    _disposed = true;
    _running = false;
    super.dispose();
  }
}

/// A device whose chats are shown: this one ([id] null) or a paired device.
class ChatHost {
  const ChatHost(this.id, this.name);
  final String? id;
  final String name;

  @override
  bool operator ==(Object other) => other is ChatHost && other.id == id;

  @override
  int get hashCode => id.hashCode;
}
