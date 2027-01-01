/// Client for the Covey agent's chat API on its private socket (STATE/chat.sock): this device's chats directly and a paired device's through `/peer/<id>/`, kept in sync by long polling.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:flutter/widgets.dart';

import '../device_kind.dart' show isServerAgent;

/// Whether the owner is at this device's Covey: its window is in front and was touched or
/// typed in within [idleAfter]. Chat requests carry it as active=1/0, so a chat open here only
/// counts as watched while someone is looking, and the agent tells this device alone (not the
/// owner's other devices) while they are using it. A short ping keeps "here" fresh while no
/// chat is polled.
class ChatPresence {
  ChatPresence._();

  static const idleAfter = Duration(minutes: 2);
  static const _pingEvery = Duration(seconds: 10);

  /// Bumped whenever [active] changes; open long polls restart with the new value.
  static final changes = ValueNotifier<int>(0);
  static DateTime _input = DateTime.now();
  static bool? _last;
  static bool _installed = false;
  static Timer? _ping;
  static ChatClient? _local;

  /// Tests: overrides [active].
  @visibleForTesting
  static bool? debugActive;

  /// The app is on screen (a desktop window out of focus still counts). A chat streams only
  /// then; in the background its news arrives as notifications and questions.
  static bool get shown {
    if (debugShown != null) return debugShown!;
    AppLifecycleState? state;
    try {
      state = WidgetsBinding.instance.lifecycleState;
    } catch (_) {}
    return state == null ||
        state == AppLifecycleState.resumed ||
        state == AppLifecycleState.inactive;
  }

  /// Tests: overrides [shown].
  @visibleForTesting
  static bool? debugShown;

  static bool get active {
    if (debugActive != null) return debugActive!;
    AppLifecycleState? state;
    try {
      state = WidgetsBinding.instance.lifecycleState;
    } catch (_) {}
    if (state != null && state != AppLifecycleState.resumed) return false;
    return DateTime.now().difference(_input) < idleAfter;
  }

  /// Starts watching input and the window, pinging the agent at [socketPath] while active.
  static void install(String socketPath) {
    if (_installed) return;
    _installed = true;
    _last = active;
    _local = ChatClient(socketPath);
    GestureBinding.instance.pointerRouter.addGlobalRoute(_touched);
    HardwareKeyboard.instance.addHandler((_) {
      _touched(null);
      return false;
    });
    AppLifecycleListener(onStateChange: (_) => _check());
    _ping = Timer.periodic(_pingEvery, (_) => _check(ping: true));
  }

  static void _touched(PointerEvent? _) {
    _input = DateTime.now();
    if (_last == false) _check();
  }

  static void _check({bool ping = false}) {
    final now = active;
    final changed = now != _last;
    _last = now;
    if (changed) changes.value++;
    if (now && (ping || changed)) {
      unawaited(
        _local
            ?.request(
              'POST',
              null,
              '/here',
              body: const {},
              query: const {'active': '1'},
            )
            .catchError((Object _) => null),
      );
    }
  }

  @visibleForTesting
  static void debugReset() {
    _ping?.cancel();
    _installed = false;
    debugActive = null;
    debugShown = null;
  }
}

/// The poll was cut short because [ChatPresence.active] changed.
class _Interrupted implements Exception {
  const _Interrupted();
}

/// Opening the Unix socket failed before any request bytes were sent (agent starting/stopped).
class _ConnectFailed implements Exception {
  const _ConnectFailed();
}

/// An error reply from the chat API.
class ChatError implements Exception {
  ChatError(this.code, this.message);
  final String code;
  final String message;

  @override
  String toString() => message.isEmpty ? code : message;
}

/// Whether [error] will not change by asking again soon: the other device refuses this one
/// (no grant) or runs a Covey too old for the request. Anything else (a timeout, a link that
/// is still coming up, the agent restarting) is temporary and worth a quiet retry.
bool isLastingChatError(Object error) =>
    error is ChatError &&
    const {
      'ssh_approval_required',
      'hub_access_required',
      'chat_unavailable',
      'not_found',
      'too_old',
    }.contains(error.code);

/// The owner's requests in a chat's project, and the saved answers to their questions.
/// [rev] is the one in the chat's description when nothing changed since.
typedef RequestLists = ({
  int rev,
  List<Map<String, dynamic>> items,
  List<Map<String, dynamic>> answers,
});

/// Talks to the agent over its Unix socket.
class ChatClient {
  ChatClient(this.socketPath) {
    _http.connectionFactory = (uri, proxyHost, proxyPort) =>
        Socket.startConnect(
          InternetAddress(socketPath, type: InternetAddressType.unix),
          0,
        );
    // Below the agent's idle timeout (2 minutes), so a kept connection is still open.
    _http.idleTimeout = const Duration(seconds: 15);
    ChatPresence.changes.addListener(_interrupt);
  }

  final String socketPath;
  final _http = HttpClient();
  final _polls = <HttpClientRequest>{};

  /// Optional platform hook (Android: MethodChannel `ensureAgent`) called when `chat.sock`
  /// refuses connections so the host can wake/restart the local Covey agent before retrying.
  static Future<void> Function()? onAgentDown;

  /// Tests: overrides the retry delays after a failed socket connect.
  @visibleForTesting
  static List<Duration>? debugConnectRetryDelays;

  static List<Duration> get _connectRetryDelays {
    if (debugConnectRetryDelays != null) return debugConnectRetryDelays!;
    if (onAgentDown != null) {
      return const [
        Duration(milliseconds: 200),
        Duration(milliseconds: 350),
        Duration(milliseconds: 500),
        Duration(milliseconds: 700),
        Duration(milliseconds: 1000),
      ];
    }
    return const [Duration(milliseconds: 200)];
  }

  static Map<String, String> get _active => {
    'active': ChatPresence.active ? '1' : '0',
  };

  /// Connect again immediately when Android switches the route under a long poll.
  static void networkChanged() => ChatPresence.changes.value++;

  /// Ends open long polls so they start again with the owner's new presence.
  void _interrupt() {
    for (final r in _polls.toList()) {
      r.abort(const _Interrupted());
    }
  }

  /// Ends the waiting event polls at once; each chat polls again (focus mode switched).
  void interruptPolls() => _interrupt();

  static String _base(String? host) => host == null ? '' : '/peer/$host';

  Future<HttpClientRequest> _openWithRetry(
    String method,
    Uri uri,
    Duration timeout,
  ) async {
    final deadline = DateTime.now().add(timeout);
    var woken = false;
    final delays = _connectRetryDelays;
    for (var attempt = 0; ; attempt++) {
      final remaining = deadline.difference(DateTime.now());
      if (remaining <= Duration.zero) {
        throw ChatError('timeout', 'The device did not answer in time.');
      }
      try {
        return await _http.openUrl(method, uri).timeout(remaining);
      } on SocketException {
        if (attempt >= delays.length) throw const _ConnectFailed();
        if (!woken) {
          woken = true;
          final wake = onAgentDown;
          if (wake != null) {
            try {
              await wake();
            } catch (_) {}
          }
        }
        final wait = delays[attempt];
        final left = deadline.difference(DateTime.now());
        if (left <= Duration.zero) throw const _ConnectFailed();
        await Future<void>.delayed(wait < left ? wait : left);
      }
    }
  }

  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    try {
      return await _request(method, host, path, body, query, timeout);
    } on _ConnectFailed {
      throw ChatError(
        'agent_down',
        'The Covey agent on this device is not running.',
      );
    } on ChatError catch (e) {
      // A read that met a connection the agent had just closed (the agent restarting, or a
      // relay link it dropped for a better route) is asked again once before the owner sees it.
      if ((e.code != 'agent_down' && e.code != 'peer_link') ||
          method != 'GET') {
        rethrow;
      }
      await Future<void>.delayed(const Duration(milliseconds: 300));
      try {
        return await _request(method, host, path, body, query, timeout);
      } on _ConnectFailed {
        throw ChatError(
          'agent_down',
          'The Covey agent on this device is not running.',
        );
      }
    }
  }

  Future<dynamic> _request(
    String method,
    String? host,
    String path,
    Object? body,
    Map<String, String>? query,
    Duration timeout,
  ) async {
    final uri = Uri(
      scheme: 'http',
      host: 'covey',
      path: '${_base(host)}/v1/chat$path',
      queryParameters: query == null || query.isEmpty ? null : query,
    );
    HttpClientRequest? pending;
    try {
      final req = await _openWithRetry(method, uri, timeout);
      pending = req;
      if ((query?['wait'] ?? '0') != '0') _polls.add(req);
      if (body != null) {
        req.headers.contentType = ContentType.json;
        req.write(jsonEncode(body));
      }
      final res = await req.close().timeout(timeout);
      final text = await res.transform(utf8.decoder).join().timeout(timeout);
      Object? decoded;
      try {
        decoded = text.isEmpty ? null : jsonDecode(text);
      } on FormatException {
        // A route an older Covey does not have answers Go's plain "404 page not found".
        if (res.statusCode == HttpStatus.notFound) {
          throw ChatError('too_old', _friendly('too_old', ''));
        }
        if (res.statusCode < 300) rethrow;
        decoded = null;
      }
      if (res.statusCode >= 300) {
        final m = decoded is Map ? decoded : const {};
        throw ChatError(
          '${m['code'] ?? res.statusCode}',
          _friendly('${m['code'] ?? ''}', '${m['message'] ?? ''}'),
        );
      }
      return decoded;
    } on _Interrupted {
      throw ChatError('interrupted', '');
    } on _ConnectFailed {
      throw ChatError(
        'agent_down',
        'The Covey agent on this device is not running.',
      );
    } on HttpException {
      if (host != null) throw _linkDropped();
      throw ChatError('agent_down', 'Reconnecting to the Covey agent…');
    } on SocketException {
      // The socket to this device's agent was open, so a reset here is the agent cutting a
      // link to the other device (network change, relay replaced by a direct route).
      if (host != null) throw _linkDropped();
      throw ChatError(
        'agent_down',
        'The Covey agent on this device is not running.',
      );
    } on TimeoutException {
      pending?.abort();
      throw ChatError('timeout', 'The device did not answer in time.');
    } finally {
      if (pending != null) _polls.remove(pending);
    }
  }

  static ChatError _linkDropped() => ChatError(
    'peer_link',
    'The connection to that device dropped; trying again.',
  );

  static String _friendly(String code, String message) => switch (code) {
    'ssh_approval_required' =>
      'Turn on Terminal and commands for this device on the other one first.',
    'chat_unavailable' || 'not_found' =>
      'Covey on that device is too old for agent chats; update it first.',
    'peer_unreachable' => 'Cannot reach that device right now.',
    'too_old' => 'Covey on that device is too old for this; update it first.',
    'chat_gone' => 'This chat is no longer on its device.',
    _ => message.isEmpty ? code : message,
  };

  /// What the agent last read from each device (overviews, limits, updates) and which
  /// devices' chats this one lists, answered at once from the agent's memory so the app
  /// shows them the moment it opens. Null from an older Covey.
  ///
  /// While the agent is not answering (it starts again after Android or the owner stopped
  /// the app), the copy it last wrote to disk is read instead, so the app never opens empty.
  Future<ChatSnapshot?> snapshot() async {
    try {
      final r = await request(
        'GET',
        null,
        '/snapshot',
        timeout: const Duration(seconds: 5),
      );
      if (r is Map) return ChatSnapshot(Map<String, dynamic>.from(r));
    } catch (_) {}
    return snapshotFromDisk();
  }

  /// The snapshot as the agent last saved it (`STATE/cache/chat-snapshot.json`, with the
  /// devices this one follows and started chats on), or null when there is none. Devices
  /// that are no longer paired are left to the caller, which knows the paired list.
  Future<ChatSnapshot?> snapshotFromDisk() async {
    final state = File(socketPath).parent.path;
    Future<Object?> read(String path) async {
      try {
        return jsonDecode(await File('$state/$path').readAsString());
      } catch (_) {
        return null;
      }
    }

    final entries = await read('cache/chat-snapshot.json');
    if (entries is! Map) return null;
    final following = await read('alerts/following.json');
    final started = await read('alerts/started.json');
    final now = DateTime.now().millisecondsSinceEpoch;
    return ChatSnapshot({
      'entries': entries,
      'following': [
        if (following is Map)
          for (final e in following.entries)
            if (e.value is Map)
              {'peer': '${e.key}', 'state': '${e.value['state']}'},
      ],
      'started': [
        if (started is Map)
          for (final e in started.entries)
            // As the agent: a chat started elsewhere counts for 30 days.
            if (e.value is num && now - (e.value as num) < 30 * 86400000)
              {'peer': '${e.key}', 'at': e.value},
      ],
      'disk': true,
    });
  }

  Future<Map<String, dynamic>> overview(String? host) async =>
      Map<String, dynamic>.from(
        await request('GET', host, '', query: _active) as Map,
      );

  Future<Map<String, dynamic>> create(
    String? host,
    Map<String, dynamic> req,
  ) async => Map<String, dynamic>.from(
    await request('POST', host, '/sessions', body: req) as Map,
  );

  /// Pins or unpins a project folder path on [host] and returns the updated pinned list.
  Future<List<String>> togglePinFolder(
    String? host,
    String path,
    bool pinned,
  ) async {
    final res = await request(
      'POST',
      host,
      '/folders/pin',
      body: {'path': path, 'pinned': pinned},
    );
    return [
      for (final p
          in (res is Map ? res['pinned_folders'] as List? : null) ?? const [])
        if ('$p'.trim().isNotEmpty) '$p',
    ];
  }

  /// Sends a message; [files] are paths [upload] returned. While the agent works the message
  /// waits for it (queued); [now] stops the current step so the agent reads it next.
  Future<void> prompt(
    String? host,
    String id,
    String text, {
    List<String> files = const [],
    bool now = false,
  }) => request(
    'POST',
    host,
    '/sessions/$id/prompt',
    body: {
      'text': text,
      if (files.isNotEmpty) 'files': files,
      if (now) 'now': true,
    },
  );

  /// Changes a queued message the agent has not read: new [text], [remove] it, or send it
  /// [now] (stopping the current step).
  Future<void> editQueued(
    String? host,
    String id,
    String item, {
    String? text,
    bool remove = false,
    bool now = false,
  }) => request(
    'POST',
    host,
    '/sessions/$id/queued/$item',
    body: {'text': ?text, if (remove) 'remove': true, if (now) 'now': true},
  );

  /// Copies a file to the chat's device for the next message: `{name, path, size, mime, image}`.
  /// [progress] gets the bytes sent so far.
  Future<Map<String, dynamic>> upload(
    String? host,
    String id,
    File file,
    String name, {
    void Function(int sent, int total)? progress,
  }) async {
    final uri = Uri(
      scheme: 'http',
      host: 'covey',
      path: '${_base(host)}/v1/chat/sessions/$id/attachments',
      queryParameters: {'name': name},
    );
    try {
      final total = await file.length();
      final req = await _openWithRetry(
        'POST',
        uri,
        const Duration(seconds: 40),
      );
      req.headers.contentType = ContentType.binary;
      req.contentLength = total;
      var sent = 0;
      await req.addStream(
        file.openRead().map((chunk) {
          sent += chunk.length;
          progress?.call(sent, total);
          return chunk;
        }),
      );
      final res = await req.close().timeout(const Duration(minutes: 2));
      final text = await res.transform(utf8.decoder).join();
      final decoded = text.isEmpty ? null : jsonDecode(text);
      if (res.statusCode >= 300) {
        final m = decoded is Map ? decoded : const {};
        throw ChatError(
          '${m['code'] ?? res.statusCode}',
          _friendly(
            '${m['code'] ?? ''}',
            res.statusCode == 413
                ? 'The device takes files up to 64 MiB.'
                : '${m['message'] ?? ''}',
          ),
        );
      }
      return Map<String, dynamic>.from(decoded as Map);
    } on _ConnectFailed {
      throw ChatError(
        'agent_down',
        'The Covey agent on this device is not running.',
      );
    } on HttpException {
      if (host != null) throw _linkDropped();
      throw ChatError('agent_down', 'Reconnecting to the Covey agent…');
    } on SocketException {
      // The socket to this device's agent was open, so a reset here is the agent cutting a
      // link to the other device (network change, relay replaced by a direct route).
      if (host != null) throw _linkDropped();
      throw ChatError(
        'agent_down',
        'The Covey agent on this device is not running.',
      );
    } on TimeoutException {
      throw ChatError('timeout', 'The device did not answer in time.');
    }
  }

  /// An attached file's bytes (sent images in the timeline).
  Future<Uint8List> attachment(String? host, String id, String path) async {
    final uri = Uri(
      scheme: 'http',
      host: 'covey',
      path: '${_base(host)}/v1/chat/sessions/$id/attachments',
      queryParameters: {'path': path},
    );
    final req = await _http
        .openUrl('GET', uri)
        .timeout(const Duration(seconds: 40));
    final res = await req.close().timeout(const Duration(seconds: 40));
    final builder = BytesBuilder(copy: false);
    await for (final chunk in res.timeout(const Duration(seconds: 60))) {
      builder.add(chunk);
    }
    if (res.statusCode >= 300) {
      throw ChatError('${res.statusCode}', 'The attached file is gone.');
    }
    return builder.takeBytes();
  }

  /// Files and folders in the chat's folder matching [query], for an @ mention:
  /// `[{path, dir}]`, folders ending in "/".
  Future<List<Map<String, dynamic>>> files(
    String? host,
    String id,
    String query,
  ) async {
    final r = await request(
      'GET',
      host,
      '/sessions/$id/files',
      query: {'q': query},
      timeout: const Duration(seconds: 10),
    );
    return [
      for (final f in (r is Map ? r['files'] as List? : null) ?? const [])
        if (f is Map) Map<String, dynamic>.from(f),
    ];
  }

  /// Turns a recorded voice message into text (Roman Urdu, or English with [language] en)
  /// with Gemini, on the device that has the owner's key: [host] (the chat's device) first,
  /// then this one, then the other devices whose chats are shown.
  Future<String> transcribe(
    String? host,
    Uint8List audio, {
    String mime = 'audio/aac',
    String language = 'roman',
  }) async {
    final body = {
      'audio': base64Encode(audio),
      'mime': mime,
      'language': language,
    };
    final tried = <String?>{};
    Object? failure;
    Future<String?> on(String? h) async {
      if (!tried.add(h)) return null;
      try {
        final r = await request(
          'POST',
          h,
          '/transcribe',
          body: body,
          timeout: const Duration(seconds: 90),
        );
        return '${(r is Map ? r['text'] : null) ?? ''}';
      } on ChatError catch (e) {
        // No key there (or an older Covey without transcription): try the next device.
        if (e.code != 'no_transcribe_key') failure ??= e;
        return null;
      } catch (e) {
        failure ??= e;
        return null;
      }
    }

    for (final h in [host, null]) {
      if (await on(h) case final text?) return text;
    }
    final snap = await snapshot();
    for (final h in snap?.overviews.keys ?? const <String?>[]) {
      if (await on(h) case final text?) return text;
    }
    if (failure != null) throw failure!;
    throw ChatError(
      'no_transcribe_key',
      'Roman Urdu needs a Gemini API key or a signed-in agy on one of your devices: store '
          'the key as gemini/api-key in the Agent Hub and unlock it, or sign in to agy there.',
    );
  }

  /// Tells the chat's agent that the owner is typing (composer or question card), so an
  /// attended question is not answered for them mid-sentence. Older Covey answers 404.
  Future<void> typing(String? host, String id) => request(
    'POST',
    host,
    '/sessions/$id/typing',
    timeout: const Duration(seconds: 10),
  );

  Future<void> answer(String? host, String id, Map<String, dynamic> answer) =>
      request('POST', host, '/sessions/$id/answer', body: answer);

  Future<Map<String, dynamic>> configure(
    String? host,
    String id,
    Map<String, dynamic> change,
  ) async => Map<String, dynamic>.from(
    await request('POST', host, '/sessions/$id/config', body: change) as Map,
  );

  /// Makes [cwd] the chat's folder; its agent goes on there. Older Covey answers 404.
  Future<Map<String, dynamic>> move(
    String? host,
    String id,
    String cwd,
  ) async => Map<String, dynamic>.from(
    await request('POST', host, '/sessions/$id/move', body: {'cwd': cwd})
        as Map,
  );

  static RequestLists _requestLists(Object? r) {
    List<Map<String, dynamic>> of(String key) => [
      for (final i in ((r as Map)[key] as List?) ?? const [])
        if (i is Map) Map<String, dynamic>.from(i),
    ];
    return (
      rev: ((r as Map)['rev'] as num?)?.toInt() ?? 0,
      items: of('items'),
      answers: of('answers'),
    );
  }

  /// One saved answer in full; the list only carries how each begins.
  Future<Map<String, dynamic>> savedAnswer(
    String? host,
    String id,
    int answer,
  ) async => Map<String, dynamic>.from(
    await request('GET', host, '/sessions/$id/answers/$answer') as Map,
  );

  /// Removes a saved answer; returns both lists.
  Future<RequestLists> removeAnswer(
    String? host,
    String id,
    int answer,
  ) async => _requestLists(
    await request(
      'POST',
      host,
      '/sessions/$id/answers',
      body: {'id': answer, 'remove': true},
    ),
  );

  /// The owner's requests in the chat's project (chat_requests.dart), read for the panel. While
  /// the app is on screen the agent is told the panel has them (`owner_panel` of its tool).
  Future<RequestLists> requests(String? host, String id) async => _requestLists(
    await request(
      'GET',
      host,
      '/sessions/$id/requests',
      query: {if (ChatPresence.shown) 'panel': '1'},
    ),
  );

  /// Changes one request (`id`, `status`, `remove`…); returns the whole list.
  Future<RequestLists> changeRequest(
    String? host,
    String id,
    Map<String, dynamic> change,
  ) async => _requestLists(
    await request(
      'POST',
      host,
      '/sessions/$id/requests',
      body: {
        'items': [change],
      },
    ),
  );

  /// The auto-compact size of every chat on a sign-in's profile, in tokens (0: the agent's).
  Future<int> profileCompact(
    String? host,
    String provider,
    String account,
  ) async =>
      ((await request(
                'GET',
                host,
                '/compact-limit',
                query: {'provider': provider, 'account': account},
              ) as Map)['tokens']
              as num?)
          ?.toInt() ??
      0;

  Future<void> setProfileCompact(
    String? host,
    String provider,
    String account,
    int tokens,
  ) => request(
    'POST',
    host,
    '/compact-limit',
    body: {'provider': provider, 'account': account, 'tokens': tokens},
  );

  /// What chat [id] started that still runs, with CPU and memory use (chat_processes.dart).
  Future<Map<String, dynamic>> processes(String? host, String id) async =>
      Map<String, dynamic>.from(
        await request(
          'GET',
          host,
          '/sessions/$id/processes',
          timeout: const Duration(seconds: 20),
        ) as Map,
      );

  /// Stops one of chat [id]'s processes and what it started; returns the list afterwards.
  Future<Map<String, dynamic>> stopProcess(
    String? host,
    String id,
    int pid,
    int startTicks,
  ) async => Map<String, dynamic>.from(
    await request(
      'POST',
      host,
      '/sessions/$id/processes/stop',
      body: {'pid': pid, 'start_ticks': startTicks},
      timeout: const Duration(seconds: 20),
    ) as Map,
  );

  Future<void> action(String? host, String id, String name) =>
      request('POST', host, '/sessions/$id/$name', body: const {});

  /// The chats the agent of chat [id] started in the background, oldest first.
  Future<List<Map<String, dynamic>>> backgroundChats(
    String? host,
    String id,
  ) async => [
    for (final c
        in (await request('GET', host, '/sessions/$id/children') as List?) ??
            const [])
      if (c is Map) Map<String, dynamic>.from(c),
  ];

  Future<void> delete(String? host, String id) async {
    try {
      await request('DELETE', host, '/sessions/$id');
    } on ChatError catch (e) {
      if (e.code != 'chat_gone') rethrow;
    }
  }

  /// How many items a chat on another device loads at once.
  static const kRemoteChatPage = 30;
  static const _mobileRecentItems = 48;
  static const _mobilePreviousMessages = 16;

  Future<Map<String, dynamic>> events(
    String? host,
    String id,
    int after, {
    int wait = 25,
    bool focus = false,
    bool mobileHistory = false,
    bool shown = true,
  }) async => Map<String, dynamic>.from(
    await request(
      'GET',
      host,
      '/sessions/$id/events',
      query: {
        'after': '$after',
        'wait': '$wait',
        // Watched only while the chat's screen is in front (not under another screen or
        // a dialog) and the owner is active: a watched chat gets no notification.
        'active': shown && ChatPresence.active ? '1' : '0',
        if (focus) 'focus': '1',
        // Another device's chat opens with its recent part only (saves its data); the
        // rest loads with "Load earlier messages".
        if (host != null)
          'keep': '${mobileHistory ? _mobileRecentItems : kRemoteChatPage}',
      },
      timeout: Duration(seconds: wait + 20),
    ) as Map,
  );

  Future<Map<String, dynamic>> older(
    String? host,
    String id,
    String before, {
    bool focus = false,
    bool mobileHistory = false,
  }) async => Map<String, dynamic>.from(
    await request(
      'GET',
      host,
      '/sessions/$id/items',
      query: {
        'before': before,
        'limit': host == null
            ? '100'
            : (mobileHistory ? '96' : '$kRemoteChatPage'),
        if (host != null && mobileHistory)
          'messages': '$_mobilePreviousMessages',
        if (focus) 'focus': '1',
      },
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
  }) async => (await quotaRead(host, refresh: refresh)).quotas;

  /// The limits [host] keeps for its agents, with the number of that readout ([seq]; null
  /// from an older Covey) and the device's configured profile workspaces. With [since], the
  /// device answers once it has a readout newer than [since] or [wait] passes, so a shown
  /// device's limits update as soon as it reads them again.
  Future<
    ({List<Map<String, dynamic>> quotas, int? seq, List<String> profileGroups})
  >
  quotaRead(
    String? host, {
    bool refresh = false,
    int? since,
    int wait = 60,
  }) async {
    final r = await request(
      'GET',
      host,
      '/quota',
      // One entry per sign-in (each account); older agents answer per agent.
      query: {
        'accounts': '1',
        if (refresh) 'refresh': '1',
        if (since != null) ...{'since': '$since', 'wait': '$wait'},
      },
      timeout: Duration(seconds: 100 + (since == null ? 0 : wait)),
    );
    return (
      quotas: [
        for (final q in (r is Map ? r['quotas'] as List? : null) ?? const [])
          if (q is Map) Map<String, dynamic>.from(q),
      ],
      seq: r is Map ? (r['seq'] as num?)?.toInt() : null,
      profileGroups: [
        for (final g
            in (r is Map ? r['profile_groups'] as List? : null) ?? const [])
          if ('$g'.trim().isNotEmpty) '$g'.trim(),
      ],
    );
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

  /// Creates [name] (one or more folders) in [path] and lists the new folder, like [dirs].
  Future<Map<String, dynamic>> makeDir(
    String? host,
    String path,
    String name,
  ) async => Map<String, dynamic>.from(
    await request('POST', host, '/dirs', body: {'path': path, 'name': name})
        as Map,
  );

  /// Folders whose path matches [query] as zoxide matches it (words in order, the last in the
  /// folder's name), the most used first: `[{path, source, git}]`.
  Future<List<Map<String, dynamic>>> findDirs(
    String? host,
    String query,
  ) async {
    final r = await request('GET', host, '/dirs/find', query: {'q': query});
    return [
      for (final f in ((r as Map?)?['folders'] as List?) ?? const [])
        if (f is Map) Map<String, dynamic>.from(f),
    ];
  }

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

  /// Covey-specific development reports stored on [host].
  Future<List<Map<String, dynamic>>> feedback(String? host) async {
    final response = await request('GET', host, '/feedback') as Map;
    return [
      for (final report in response['reports'] as List)
        Map<String, dynamic>.from(report as Map),
    ];
  }

  /// Marks a Covey feedback item done/reopened (with optional resolution note) on [host].
  Future<List<Map<String, dynamic>>> updateFeedback(
    String? host,
    int id, {
    bool? done,
    String? resolution,
  }) async {
    final response = await request(
      'POST',
      host,
      '/feedback/$id',
      body: {'done': ?done, 'resolution': ?resolution},
    ) as Map;
    return [
      for (final report in response['reports'] as List)
        Map<String, dynamic>.from(report as Map),
    ];
  }

  /// Deletes a Covey feedback item on [host].
  Future<List<Map<String, dynamic>>> deleteFeedback(
    String? host,
    int id,
  ) async {
    final response = await request('DELETE', host, '/feedback/$id') as Map;
    return [
      for (final report in response['reports'] as List)
        Map<String, dynamic>.from(report as Map),
    ];
  }

  /// [host]'s Agent Hub: rules, memories, guides, sessions, MCP servers and credential names.
  Future<Map<String, dynamic>> hub(String? host) async =>
      Map<String, dynamic>.from(
        await request('GET', host, '/hub', timeout: const Duration(seconds: 30))
            as Map,
      );

  /// What moving into the hub would do: `{moves, files, bytes, links, conflicts, plaintext}`.
  Future<Map<String, dynamic>> hubMigrateScan(String? host) async =>
      Map<String, dynamic>.from(
        await request(
          'GET',
          host,
          '/hub/migrate',
          timeout: const Duration(seconds: 60),
        ) as Map,
      );

  /// Moves rules, memories, guides and sessions into the hub: `{scan, rollback}`.
  Future<Map<String, dynamic>> hubMigrate(String? host) async =>
      Map<String, dynamic>.from(
        await request(
          'POST',
          host,
          '/hub/migrate',
          timeout: const Duration(seconds: 120),
        ) as Map,
      );

  /// The hub's MCP registry: `{registry, plan, path, editable}`.
  Future<Map<String, dynamic>> hubMcp(String? host) async =>
      Map<String, dynamic>.from(await request('GET', host, '/hub/mcp') as Map);

  Future<Map<String, dynamic>> _mcpCall(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
  }) async => Map<String, dynamic>.from(
    await request(
      method,
      host,
      path,
      body: body,
      query: query,
      timeout: const Duration(seconds: 60),
    ) as Map,
  );

  /// Adds or changes a registry server: `{name, def, agents, shared}`.
  Future<Map<String, dynamic>> hubMcpPut(String? host, Map body) =>
      _mcpCall('POST', host, '/hub/mcp/servers', body: body);

  /// Marks a server for removal from every agent at the next apply.
  Future<Map<String, dynamic>> hubMcpRemove(String? host, String name) =>
      _mcpCall('DELETE', host, '/hub/mcp/servers', query: {'name': name});

  /// Turns a server on or off for one agent config.
  Future<Map<String, dynamic>> hubMcpAgent(
    String? host,
    String name,
    String target,
    bool on,
  ) => _mcpCall(
    'POST',
    host,
    '/hub/mcp/agent',
    body: {'name': name, 'target': target, 'on': on},
  );

  /// Registers Covey's own MCP server (`covey mcp`) for every agent config; apply writes it.
  Future<Map<String, dynamic>> hubMcpAddCovey(String? host) =>
      _mcpCall('POST', host, '/hub/mcp/covey');

  /// Takes in servers agents have that the registry lacks: `{state, added}`.
  Future<Map<String, dynamic>> hubMcpImport(String? host) =>
      _mcpCall('POST', host, '/hub/mcp/import');

  /// Writes the registry into every agent config: `{written, backup, changes, errors…}`.
  Future<Map<String, dynamic>> hubMcpApply(String? host) =>
      _mcpCall('POST', host, '/hub/mcp/apply');

  /// Points every agent's rules file at the hub's AGENTS.md: `{links}`.
  Future<Map<String, dynamic>> hubRepairLinks(String? host) async =>
      Map<String, dynamic>.from(
        await request('POST', host, '/hub/links/repair') as Map,
      );

  /// A Markdown file the hub lists: `{text, truncated, path, updated}`.
  Future<Map<String, dynamic>> hubFile(String? host, String path) async =>
      Map<String, dynamic>.from(
        await request('GET', host, '/hub/file', query: {'path': path}) as Map,
      );

  /// Replaces (or appends to) a hub Markdown file; Covey keeps the old text in `.rollback`.
  Future<void> hubWrite(
    String? host,
    String path,
    String text, {
    bool append = false,
  }) => request(
    'POST',
    host,
    '/hub/file',
    body: {'path': path, 'content': text, 'append': append},
  );

  /// [host]'s encrypted credential store: `{status, inbox, files, import_from, chat_unlocked}`.
  Future<Map<String, dynamic>> hubStore(String? host, {String? chat}) async =>
      Map<String, dynamic>.from(
        await request('GET', host, '/hub/store', query: {'chat': ?chat}) as Map,
      );

  /// Sets the store up with a PIN: `{recovery_key, status}` (the key is shown once).
  Future<Map<String, dynamic>> hubSetup(String? host, String pin) async =>
      Map<String, dynamic>.from(
        await request(
          'POST',
          host,
          '/hub/store/setup',
          body: {'pin': pin},
          timeout: const Duration(seconds: 60),
        ) as Map,
      );

  /// Unlocks the store: the device for [minutes] (0: until Lock), one [chat], a [ticket]
  /// for the chat New chat starts, or [device]'s store for this device's [chat].
  /// With [recovery] and [newPin] it resets the PIN. `{status, ticket}`.
  Future<Map<String, dynamic>> hubUnlock(
    String? host, {
    String? pin,
    String? recovery,
    String? newPin,
    String? chat,
    String? device,
    int minutes = 0,
    bool ticket = false,
  }) async => Map<String, dynamic>.from(
    await request(
      'POST',
      host,
      '/hub/store/unlock',
      body: {
        'pin': ?pin,
        'recovery': ?recovery,
        'new_pin': ?newPin,
        'chat': ?chat,
        'device': ?device,
        if (minutes > 0) 'minutes': minutes,
        if (ticket) 'ticket': true,
      },
      timeout: const Duration(seconds: 60),
    ) as Map,
  );

  /// Locks one [chat] or (without it) the whole store.
  Future<void> hubLock(String? host, {String? chat}) async =>
      request('POST', host, '/hub/store/lock', body: {'chat': ?chat});

  Future<Map<String, dynamic>> newChatCredentialStatus(String? host) async {
    try {
      return Map<String, dynamic>.from(
        await request('GET', host, '/sessions/credentials') as Map,
      );
    } on ChatError catch (e) {
      if (e.code == 'not_found') return hubStore(host);
      rethrow;
    }
  }

  Future<Map<String, dynamic>> chatCredentialStatus(
    String? host,
    String chat,
  ) async => Map<String, dynamic>.from(
    await request('GET', host, '/sessions/$chat/credentials') as Map,
  );

  Future<void> unlockChatCredentials(
    String? host,
    String chat, {
    String? pin,
    String? device,
    String? recovery,
    String? newPin,
  }) => request(
    'POST',
    host,
    '/sessions/$chat/credentials',
    body: {
      'pin': ?pin,
      'device': ?device,
      'recovery': ?recovery,
      'new_pin': ?newPin,
    },
    timeout: const Duration(seconds: 60),
  );

  Future<void> lockChatCredentials(String? host, String chat) =>
      request('DELETE', host, '/sessions/$chat/credentials');

  Future<void> hubChangePin(String? host, String pin, String newPin) async =>
      request(
        'POST',
        host,
        '/hub/store/pin',
        body: {'pin': pin, 'new_pin': newPin},
        timeout: const Duration(seconds: 60),
      );

  /// The store's entries (names, kinds, logins; no values) and use leases.
  Future<Map<String, dynamic>> hubSecrets(String? host) async =>
      Map<String, dynamic>.from(
        await request('GET', host, '/hub/secrets') as Map,
      );

  /// One credential with its value (bytes); fails with `hub_locked` while locked.
  Future<({Map<String, dynamic> entry, List<int> value})> hubSecret(
    String? host,
    String name,
  ) async {
    final r = Map<String, dynamic>.from(
      await request('GET', host, '/hub/secrets/item', query: {'name': name})
          as Map,
    );
    return (
      entry: Map<String, dynamic>.from(r['entry'] as Map? ?? const {}),
      value: base64Decode('${r['value'] ?? ''}'),
    );
  }

  /// Adds or replaces a credential; [value] null keeps the stored value.
  Future<Map<String, dynamic>> hubPutSecret(
    String? host,
    Map<String, dynamic> entry,
    List<int>? value,
  ) async => Map<String, dynamic>.from(
    await request(
      'POST',
      host,
      '/hub/secrets/item',
      body: {'entry': entry, if (value != null) 'value': base64Encode(value)},
    ) as Map,
  );

  Future<void> hubDeleteSecret(String? host, String name) async =>
      request('DELETE', host, '/hub/secrets/item', query: {'name': name});

  /// Ends a rotating token's use lease (the owner may end another device's).
  Future<void> hubReleaseLease(String? host, String name) async => request(
    'DELETE',
    host,
    '/hub/secrets/lease',
    query: {'name': name, 'force': '1'},
  );

  /// Copies the plaintext secrets folder into the store: `{added, skipped}`. With
  /// [remove] (store unlocked) each plain file whose stored value reads back identical is
  /// then deleted: `{removed, kept}` too.
  Future<Map<String, dynamic>> hubImport(
    String? host, {
    bool remove = false,
  }) async => Map<String, dynamic>.from(
    await request(
      'POST',
      host,
      '/hub/secrets/import',
      body: remove ? {'remove': true} : null,
      timeout: const Duration(seconds: 90),
    ) as Map,
  );

  /// The store's log: reads, writes, unlocks, wrong PINs (newest first).
  Future<List<Map<String, dynamic>>> hubActivity(String? host) async {
    final r = await request('GET', host, '/hub/activity');
    return [
      for (final a in ((r as Map?)?['activity'] as List?) ?? const [])
        if (a is Map) Map<String, dynamic>.from(a),
    ];
  }

  /// A Markdown file a chat names, relative to its folder: `{text, truncated, path}`.
  Future<Map<String, dynamic>> chatMarkdown(
    String? host,
    String id,
    String path,
  ) async => Map<String, dynamic>.from(
    await request('GET', host, '/sessions/$id/markdown', query: {'path': path})
        as Map,
  );

  /// The instruction files the chat's agent reads for its folder (AGENTS.md, CLAUDE.md, …).
  Future<Map<String, dynamic>> instructions(String? host, String id) async =>
      Map<String, dynamic>.from(
        await request('GET', host, '/sessions/$id/instructions') as Map,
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

  /// The models one profile offers, asked from its agent when the device has no current list.
  Future<Map<String, dynamic>> profileModels(
    String? host,
    String provider,
    String account,
  ) async => Map<String, dynamic>.from(
    await request(
      'GET',
      host,
      '/models',
      query: {'provider': provider, 'account': account},
      timeout: const Duration(seconds: 60),
    ) as Map,
  );

  /// The other MCP servers this chat's project can use through Covey: `{folder, servers, connectors}`.
  Future<Map<String, dynamic>> projectMcp(String? host, String id) async =>
      Map<String, dynamic>.from(
        await request('GET', host, '/sessions/$id/mcp/project') as Map,
      );

  Future<Map<String, dynamic>> setProjectMcp(
    String? host,
    String id,
    String name,
    bool on,
  ) async => Map<String, dynamic>.from(
    await request(
      'POST',
      host,
      '/sessions/$id/mcp/project',
      body: {'name': name, 'on': on},
    ) as Map,
  );

  /// The devices told about this chat's questions and finished turns.
  Future<List<Map<String, dynamic>>> chatAlerts(
    String? host,
    String id,
  ) async => [
    for (final e in await request('GET', host, '/sessions/$id/alerts') as List)
      Map<String, dynamic>.from(e as Map),
  ];

  /// Subscribes [device] (null: the device asking) to the chat's alerts or removes it.
  Future<List<Map<String, dynamic>>> setChatAlert(
    String? host,
    String id, {
    String? device,
    required bool on,
  }) async => [
    for (final e in await request(
      'POST',
      host,
      '/sessions/$id/alerts',
      body: {'device': device ?? '', 'on': on},
    ) as List)
      Map<String, dynamic>.from(e as Map),
  ];

  /// Agent accounts with limits and the device's chat settings.
  Future<Map<String, dynamic>> accounts(
    String? host, {
    bool refresh = false,
    Duration timeout = const Duration(seconds: 100),
  }) async => Map<String, dynamic>.from(
    await request(
      'GET',
      host,
      '/accounts',
      query: refresh ? {'refresh': '1'} : null,
      timeout: timeout,
    ) as Map,
  );

  /// The seat Hub as this device sees it: `{hub, backup, serving, down, is_hub, offer, devices}`.
  Future<Map<String, dynamic>> seatHub() async =>
      Map<String, dynamic>.from(await request('GET', null, '/seat-hub') as Map);

  Future<Map<String, dynamic>> refreshSeatLimits(
    String provider,
    String name,
    String hub, {
    required bool askHolder,
  }) async => Map<String, dynamic>.from(
    await request(
      'POST',
      null,
      '/seat-hub/quota',
      body: {
        'provider': provider,
        'name': name,
        'peer': hub,
        if (askHolder) 'ask_holder': true,
      },
      timeout: const Duration(seconds: 100),
    ) as Map,
  );

  /// Names the Hub (a device ID, `self`, or empty for none) and its backup; this device tells
  /// the other paired devices.
  Future<Map<String, dynamic>> setSeatHub(String hub, String backup) async =>
      Map<String, dynamic>.from(
        await request(
          'POST',
          null,
          '/seat-hub',
          body: {'hub': hub, 'backup': backup},
        ) as Map,
      );

  /// Agent CLI and Termux updates on that device: `{tools, plan, free, why, settings, …}`.
  Future<Map<String, dynamic>> updates(String? host) async =>
      Map<String, dynamic>.from(await request('GET', host, '/updates') as Map);

  /// Asks the registries again (npm, the agy changelog, apt) and applies the holds.
  Future<Map<String, dynamic>> checkUpdates(String? host) async =>
      Map<String, dynamic>.from(
        await request(
          'POST',
          host,
          '/updates/check',
          timeout: const Duration(seconds: 150),
        ) as Map,
      );

  /// Marks the updates activity as seen (its alerts stop showing in red).
  Future<Map<String, dynamic>> seeUpdateEvents(String? host) async =>
      Map<String, dynamic>.from(
        await request('POST', host, '/updates/events/seen') as Map,
      );

  /// Starts one tool's update now; the status shows how it goes.
  Future<void> updateTool(String? host, String id) =>
      request('POST', host, '/updates/tools/${Uri.encodeComponent(id)}');

  Future<Map<String, dynamic>> saveUpdateSettings(
    String? host,
    Map<String, dynamic> settings,
  ) async => Map<String, dynamic>.from(
    await request('PUT', host, '/updates/settings', body: settings) as Map,
  );

  Future<void> saveSettings(String? host, Map<String, dynamic> settings) =>
      request('POST', host, '/settings', body: settings);

  /// Where New Project can create a project on [host]: its workspace roots (home-relative,
  /// `@Projects` first) and every root, workspace and subworkspace (`path`, `root`, `parent`).
  Future<({List<String> roots, List<Map<String, dynamic>> targets})>
  projectTargets(String? host) async =>
      _targets(await request('GET', host, '/projects/targets'));

  /// Saves the workspace roots the owner added on [host] (`~/@Teresol`…); @Projects stays.
  Future<({List<String> roots, List<Map<String, dynamic>> targets})>
  saveWorkspaceRoots(String? host, List<String> roots) async => _targets(
    await request('PUT', host, '/workspace-roots', body: {'roots': roots}),
  );

  /// Adds [path] (`~/@Teresol`) to the workspace homes on [host], keeping the others.
  Future<({List<String> roots, List<Map<String, dynamic>> targets})>
  addWorkspaceRoot(String? host, String path) async {
    final now = await projectTargets(host);
    return saveWorkspaceRoots(host, [
      for (final r in now.roots)
        if (r != '@Projects') '~/$r',
      path,
    ]);
  }

  /// Removes a workspace on [host]: an added home is unlinked (its files stay), an empty
  /// @-folder is deleted and a name without chats is dropped; anything else is refused.
  Future<void> removeWorkspace(String? host, String workspace) => request(
    'POST',
    host,
    '/workspaces/remove',
    body: {'workspace': workspace},
  );

  ({List<String> roots, List<Map<String, dynamic>> targets}) _targets(
    Object? res,
  ) {
    final m = res is Map ? res : const {};
    return (
      roots: [for (final r in (m['roots'] as List?) ?? const []) '$r'],
      targets: [
        for (final t in (m['targets'] as List?) ?? const [])
          if (t is Map) Map<String, dynamic>.from(t),
      ],
    );
  }

  /// Creates project folder [name] in [target] (a home-relative root or workspace) on [host],
  /// with a Git repository, and returns its absolute path.
  Future<String> createProject(String? host, String target, String name) async {
    final res = await request(
      'POST',
      host,
      '/projects/new',
      body: {'target': target, 'name': name},
    );
    return '${(res as Map)['path']}';
  }

  /// Saves the owner's named chat workspaces on [host].
  Future<List<String>> saveWorkspaces(
    String? host,
    List<String> workspaces,
  ) async {
    final res = await request(
      'PUT',
      host,
      '/workspaces',
      body: {'workspaces': workspaces},
    );
    return [
      for (final w
          in (res is Map ? res['workspaces'] as List? : null) ?? workspaces)
        '$w',
    ];
  }

  /// Saves the owner's named profile workspaces on [host].
  Future<List<String>> saveProfileGroups(
    String? host,
    List<String> groups,
  ) async {
    final res = await request(
      'PUT',
      host,
      '/profile-groups',
      body: {'groups': groups},
    );
    return [
      for (final g
          in (res is Map ? res['profile_groups'] as List? : null) ?? groups)
        '$g',
    ];
  }

  /// Moves one sign-in (`provider`/`account`) into a profile workspace on [host], returning
  /// the resolved group and the device's updated list of profile workspaces.
  Future<({String group, List<String> profileGroups})> setAccountGroup(
    String? host,
    String provider,
    String account,
    String group,
  ) async {
    final res = await request(
      'POST',
      host,
      '/accounts/group',
      body: {'provider': provider, 'account': account, 'group': group},
    );
    return (
      group: res is Map ? '${res['group'] ?? group}' : group,
      profileGroups: [
        for (final g
            in (res is Map ? res['profile_groups'] as List? : null) ?? const [])
          if ('$g'.trim().isNotEmpty) '$g'.trim(),
      ],
    );
  }

  /// Sets the device's interaction mode (agents read it through `covey mcp` or `covey mode`).
  Future<void> setMode(String? host, String mode) =>
      request('POST', host, '/mode', body: {'mode': mode});

  /// Wakes a sleeping chat's agent so the next message does not wait for a cold start.
  Future<void> startChat(String? host, String id) =>
      request('POST', host, '/sessions/$id/start');

  Future<void> warmup(String? host, String provider, String account) => request(
    'POST',
    host,
    '/accounts/warmup',
    body: {'provider': provider, 'account': account},
    timeout: const Duration(minutes: 7),
  );

  /// Asks the seat Hub to pick an owning device and start this profile's 5-hour window.
  Future<void> warmupHubProfile(
    String provider,
    String name, {
    String? account,
  }) => request(
    'POST',
    null,
    '/seat-hub/warmup-profile',
    body: {
      'provider': provider,
      'name': name,
      if (account != null && account.isNotEmpty) 'account': account,
    },
    timeout: const Duration(minutes: 7),
  );

  /// Updates a profile's shared settings (group or warm-up toggle) on the seat Hub.
  Future<void> setHubProfile(
    String? hubHost, {
    String? provider,
    String? account,
    String? group,
    bool? warmup,
    List<String>? groups,
  }) => request(
    'POST',
    hubHost,
    '/seat-hub/profile',
    body: {
      if (provider != null && provider.isNotEmpty) 'provider': provider,
      if (account != null && account.isNotEmpty) 'account': account,
      'group': ?group,
      'warmup': ?warmup,
      'groups': ?groups,
    },
  );

  /// Starts signing an account in through Covey (provider `agy`, `claude` or `codex`);
  /// returns `{id, provider, account, url, code?, needs_code}`.
  Future<Map<String, dynamic>> startAgyLogin(
    String? host,
    String account, {
    String provider = 'agy',
    bool again = false,
    String? seatOf,
  }) async => Map<String, dynamic>.from(
    await request(
      'POST',
      host,
      '/accounts/agy-login',
      body: {
        'provider': provider,
        'account': account,
        if (again) 'again': true,
        'seat_of': ?seatOf,
      },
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

  /// Deletes a profile (every seat of [provider]/[account]) on this device, the Hub and every
  /// other device; devices that are offline remove it when they next reach the Hub. Answers
  /// whether the Hub still has to be told (it did not answer).
  Future<({int removed, bool hubPending, String hub})> deleteProfile(
    String? host,
    String provider,
    String account,
  ) async {
    final r = await request(
      'POST',
      host,
      '/profiles/delete',
      body: {'provider': provider, 'account': account},
    );
    final m = r is Map ? r : const {};
    return (
      removed: (m['removed'] as num?)?.toInt() ?? 0,
      hubPending: m['hub_pending'] == true,
      hub: '${m['hub'] ?? ''}',
    );
  }

  /// Deletes one seat on every device (the profile's other seats stay): here and on the Hub
  /// now, on the others when they next reach the Hub. Answers like [deleteProfile].
  Future<({bool hubPending, String hub})> deleteSeat(
    String? host,
    String provider, {
    String name = '',
    String seatId = '',
    String account = '',
  }) async {
    final r = await request(
      'POST',
      host,
      '/seats/delete',
      body: {
        'provider': provider,
        if (name.isNotEmpty) 'name': name,
        if (seatId.isNotEmpty) 'seat_id': seatId,
        if (account.isNotEmpty) 'account': account,
      },
    );
    final m = r is Map ? r : const {};
    return (hubPending: m['hub_pending'] == true, hub: '${m['hub'] ?? ''}');
  }

  /// Makes [name] the sign-in new terminals use for [provider] (empty: the default).
  Future<void> useInTerminal(String? host, String provider, String name) =>
      request(
        'POST',
        host,
        '/signins/use',
        body: {'provider': provider, 'name': name},
      );

  /// The sign-ins a device lends: `[{provider, name, lent_to?}]`.
  Future<List<Map>> lendable(String? host) async {
    final r = await request('GET', host, '/signins/lendable');
    return [
      for (final l in ((r as Map?)?['lendable'] as List?) ?? const [])
        if (l is Map) l,
    ];
  }

  Future<List<Map>> projects(String? host) async {
    final result = await request('GET', host, '/projects');
    return [
      for (final project in (result as Map?)?['projects'] as List? ?? const [])
        if (project is Map) project,
    ];
  }

  Future<Map<String, dynamic>> inspectProject(String? host, String path) async {
    final result = await request(
      'GET',
      host,
      '/project-inspect',
      query: {'path': path},
      timeout: const Duration(seconds: 30),
    );
    return Map<String, dynamic>.from(result as Map);
  }

  Future<Map<String, dynamic>> readProjectFile(
    String? host,
    String path,
    String file, {
    bool reveal = false,
  }) async {
    final result = await request(
      'GET',
      host,
      '/project-file',
      query: {'path': path, 'file': file, if (reveal) 'reveal': '1'},
      timeout: const Duration(seconds: 20),
    );
    return Map<String, dynamic>.from(result as Map);
  }

  Future<Map<String, dynamic>> serverSyncStatus() async {
    final result = await request(
      'GET',
      null,
      '/server-sync',
      timeout: const Duration(seconds: 15),
    );
    return Map<String, dynamic>.from(result as Map);
  }

  Future<Map<String, dynamic>> updateServerSync(
    Map<String, dynamic> patch,
  ) async {
    final result = await request(
      'PUT',
      null,
      '/server-sync',
      body: patch,
      timeout: const Duration(seconds: 15),
    );
    return Map<String, dynamic>.from(result as Map);
  }

  Future<Map<String, dynamic>> triggerServerSync() async {
    final result = await request(
      'POST',
      null,
      '/server-sync/now',
      body: const {},
      timeout: const Duration(seconds: 60),
    );
    return Map<String, dynamic>.from(result as Map);
  }

  Future<Map<String, dynamic>> checkoutProject(
    String peer,
    String relative,
    List<String> secrets, {
    String? homeRelative,
    Map<String, dynamic>? options,
    String? targetHost,
  }) async {
    final res = await request(
      'POST',
      targetHost,
      '/projects/checkout',
      body: {
        'peer': peer,
        'relative': relative,
        if (homeRelative != null && homeRelative.isNotEmpty)
          'home_relative': homeRelative,
        'secret_files': secrets,
        if (options != null && options.isNotEmpty) 'options': options,
      },
      timeout: const Duration(minutes: 15),
    );
    return res is Map ? Map<String, dynamic>.from(res) : <String, dynamic>{};
  }

  Future<void> returnProject(String id, {String? host}) => request(
    'POST',
    host,
    '/projects/return/${Uri.encodeComponent(id)}',
    timeout: const Duration(minutes: 15),
  );

  Future<void> unlockProject(String id, {String? host}) =>
      request('POST', host, '/projects/unlock/${Uri.encodeComponent(id)}');

  /// Takes a sign-in for this device until it is explicitly returned.
  /// When [force] is true, the lender stops active chats and terminal agents using it first.
  /// Answers the borrowed copy's account name on this device (`local`), empty from an older
  /// agent.
  Future<String> borrowSignin(
    String provider,
    String name,
    String peer, {
    bool force = false,
    bool assign = false,
  }) async {
    final r = await request(
      'POST',
      null,
      '/borrow/signin',
      body: {
        'provider': provider,
        'name': name,
        'peer': peer,
        if (force) 'force': true,
        if (assign) 'assign': true,
      },
    );
    return r is Map ? '${r['local'] ?? ''}' : '';
  }

  Future<void> returnSignin(String provider, String name) => request(
    'DELETE',
    null,
    '/borrow/signin/$provider/${Uri.encodeComponent(name)}',
  );

  /// Moves a seat (one sign-in of an account) on this device: to another device that becomes
  /// its home, or for a borrowed seat, back to [to] ([borrowed]) or kept here ([keep]);
  /// [cancel] ends a move that is still waiting for its receiver.
  Future<Map<String, dynamic>> moveSeat(
    String provider,
    String name, {
    String? to,
    bool borrowed = false,
    bool keep = false,
    bool cancel = false,
  }) async => Map<String, dynamic>.from(
    await request(
      'POST',
      null,
      '/seats/move',
      body: {
        'provider': provider,
        'name': name,
        'to': ?to,
        if (borrowed) 'borrowed': true,
        if (keep) 'keep': true,
        if (cancel) 'cancel': true,
      },
      timeout: const Duration(seconds: 70),
    ) as Map,
  );

  /// Ends another device's lease on one of this device's sign-ins.
  Future<void> takeBack(String? host, String provider, String name) => request(
    'DELETE',
    host,
    '/signins/$provider/${Uri.encodeComponent(name)}/lease',
  );

  /// Starts a protocol check of one agent (a two-turn chat on its cheapest model).
  Future<void> smoke(String? host, String provider) =>
      request('POST', host, '/smoke', body: {'provider': provider});

  void close() {
    ChatPresence.changes.removeListener(_interrupt);
    _http.close(force: true);
  }
}

/// One chat kept in sync with its agent: description, timeline and connection state.
class ChatThread extends ChangeNotifier {
  ChatThread(this.client, this.host, this.id, {bool? mobileHistory})
    : mobileHistory = mobileHistory ?? (Platform.isAndroid || Platform.isIOS);

  final ChatClient client;
  final String? host;
  final String id;
  final bool mobileHistory;
  bool get mobileRemote => host != null && mobileHistory;

  /// Older pages load by themselves as the owner scrolls up, with no "Show earlier messages"
  /// button: always for this device's own chats (nothing to save), and for another device's
  /// chats on a phone.
  bool get autoOlder => host == null || mobileRemote;

  /// Pages of older items this device's own chat loads right after it opens, so a few turns
  /// of history are there before the owner scrolls.
  static const _localPrefetchPages = 2;

  Map<String, dynamic> info = {};

  /// A successor first reported after this chat's initial snapshot.
  String? liveSuccessor;
  final List<Map<String, dynamic>> items = [];
  final Map<String, Map<String, dynamic>> _index = {};
  bool more = false;
  bool loadingOlder = false;
  bool showOlderLoading = false;
  int _timelineGeneration = 0;

  /// The item with [id], if loaded.
  Map<String, dynamic>? byId(String id) => _index[id];

  /// Pages the agent opened (`covey operator open`) since the chat was shown, for the screen
  /// to open on the device they are for; [takeOpens] hands them over once.
  final List<Map<String, dynamic>> _opens = [];
  List<Map<String, dynamic>> takeOpens() {
    final out = List<Map<String, dynamic>>.from(_opens);
    _opens.clear();
    return out;
  }

  bool loaded = false;
  String? error;
  bool gone = false;
  int _seq = 0;
  bool _focus = false;

  int _composerFocusRequest = 0;
  int get composerFocusRequest => _composerFocusRequest;

  /// Focusing an open chat should leave its draft and history in place.
  void requestComposerFocus() {
    _composerFocusRequest++;
    notifyListeners();
  }

  /// The views showing this chat, and whether each is on the screen in front. The chat
  /// counts as watched only while one is, so a chat left under the New chat screen, a
  /// dialog or another page still alerts the owner (2026-12-19: a question in a chat under
  /// New chat went unannounced).
  final Map<Object, bool> _views = {};
  bool get shownInFront => _views.values.any((v) => v);

  /// [view] shows this chat; [inFront] says its screen is the one in front.
  void setView(Object view, bool inFront) {
    final was = shownInFront;
    _views[view] = inFront;
    if (was != shownInFront) client.interruptPolls();
  }

  /// [view] no longer shows this chat.
  void removeView(Object view) {
    final was = shownInFront;
    _views.remove(view);
    if (was != shownInFront) client.interruptPolls();
  }

  /// Focus mode: only the conversation (no tool runs, commands or thoughts). The agent leaves
  /// the rest out of what it sends, so a remote chat also uses less data.
  bool get focus => _focus;
  set focus(bool on) {
    if (on == _focus) return;
    _focus = on;
    _timelineGeneration++;
    _seq = 0;
    client.interruptPolls();
    notifyListeners();
  }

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
      if (!ChatPresence.shown) {
        // Not on screen: no stream. Once shown again, one read catches up from _seq.
        await Future<void>.delayed(const Duration(seconds: 2));
        continue;
      }
      // An idle remote chat left open in a desktop split pane pauses its long poll once
      // the owner steps away or unfocuses the window, so it never pins a phone awake.
      if (host != null &&
          loaded &&
          !working &&
          status != 'waiting' &&
          !ChatPresence.active) {
        await Future<void>.delayed(const Duration(seconds: 2));
        continue;
      }
      final generation = _timelineGeneration;
      try {
        final ev = await client.events(
          host,
          id,
          _seq,
          wait: _seq == 0 ? 0 : 25,
          focus: _focus,
          mobileHistory: mobileRemote,
          shown: shownInFront,
        );
        if (_disposed) return;
        if (generation != _timelineGeneration) continue;
        gone = false;
        _apply(ev);
        backoff = 1;
        if (error != null) {
          error = null;
          notifyListeners();
        }
      } catch (e) {
        if (_disposed) return;
        if (generation != _timelineGeneration) continue;
        // The owner came or went: poll again at once, saying so.
        if (e is ChatError && e.code == 'interrupted') continue;
        gone = e is ChatError && e.code == 'chat_gone';
        error = gone ? 'This chat is no longer on its device.' : e.toString();
        if (gone) {
          _running = false;
          notifyListeners();
          return;
        }
        notifyListeners();
        await Future<void>.delayed(Duration(seconds: backoff));
        backoff = (backoff * 2).clamp(1, 10);
      }
    }
  }

  void _apply(Map<String, dynamic> ev) {
    final seq = (ev['seq'] as num?)?.toInt() ?? _seq;
    var changed = false;
    if (ev['reset'] == true) {
      _timelineGeneration++;
      items.clear();
      _index.clear();
      more = ev['more'] == true;
      changed = true;
      if (host == null && more) {
        final generation = _timelineGeneration;
        scheduleMicrotask(() => _prefetchOlder(generation));
      }
    }
    if (ev['info'] is Map) {
      final previous = info['commands'];
      final hadInfo = info.isNotEmpty;
      final previousNext = info['next'];
      info = Map<String, dynamic>.from(ev['info'] as Map);
      final next = info['next'];
      if (next != previousNext) {
        liveSuccessor = hadInfo && next is String && next.isNotEmpty
            ? next
            : null;
      }
      // The agent sends the slash commands only when they change (or on a reset).
      if (ev['reset'] != true &&
          !info.containsKey('commands') &&
          previous != null) {
        info['commands'] = previous;
      }
      changed = true;
    }
    for (final raw in (ev['items'] as List?) ?? const []) {
      if (raw is! Map) continue;
      final it = Map<String, dynamic>.from(raw);
      final id = '${it['id']}';
      final old = _index[id];
      if (old != null) {
        // A queued message the agent read moves to where it read it.
        final read = old['queued'] == true && it['queued'] != true;
        old
          ..clear()
          ..addAll(it);
        if (read && items.remove(old)) items.add(old);
      } else {
        items.add(it);
        _index[id] = it;
        final at = (it['time'] as num?)?.toInt() ?? 0;
        if (it['kind'] == 'open' &&
            it['opened'] == null && // the agent opened it on its own desktop
            loaded &&
            ev['reset'] != true &&
            DateTime.now().millisecondsSinceEpoch - at < 120000) {
          _opens.add(it);
        }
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
    if (_disposed || loadingOlder || !more || items.isEmpty) return;
    final generation = _timelineGeneration;
    loadingOlder = true;
    notifyListeners();
    final spinner = Timer(const Duration(milliseconds: 300), () {
      if (_disposed || generation != _timelineGeneration) return;
      showOlderLoading = true;
      notifyListeners();
    });
    try {
      final r = await client.older(
        host,
        id,
        '${items.first['id']}',
        focus: _focus,
        mobileHistory: mobileRemote,
      );
      if (_disposed || generation != _timelineGeneration) return;
      final older = [
        for (final it in (r['items'] as List?) ?? const [])
          if (it is Map) Map<String, dynamic>.from(it),
      ];
      final unseen = <Map<String, dynamic>>[];
      for (final it in older) {
        final id = '${it['id']}';
        if (_index.containsKey(id)) continue;
        _index[id] = it;
        unseen.add(it);
      }
      items.insertAll(0, unseen);
      more = r['more'] == true;
    } finally {
      spinner.cancel();
      loadingOlder = false;
      showOlderLoading = false;
      if (!_disposed) notifyListeners();
    }
  }

  Future<void> _prefetchOlder(int generation) async {
    for (var i = 0; i < _localPrefetchPages; i++) {
      if (_disposed || generation != _timelineGeneration || !more) return;
      try {
        await loadOlder();
      } catch (_) {
        return; // scrolling up tries again
      }
    }
  }

  /// Re-reads the timeline immediately, keeping the current messages until it answers.
  void resync() {
    _seq = 0;
    _timelineGeneration++;
    client.interruptPolls();
    start();
  }

  @override
  void dispose() {
    _disposed = true;
    _running = false;
    super.dispose();
  }
}

/// A device whose chats are shown: this one ([id] null) or a paired device.
class ChatHost {
  const ChatHost(this.id, this.name, {this.serverAgent = false});

  /// A paired device from its `peers` entry.
  factory ChatHost.peer(Map p) => ChatHost(
    '${p['id']}',
    '${p['name'] ?? p['id']}',
    serverAgent: isServerAgent(p),
  );

  final String? id;
  final String name;

  /// The device is a Server Agent (no UI, may relay); pickers label it so.
  final bool serverAgent;

  @override
  bool operator ==(Object other) => other is ChatHost && other.id == id;

  @override
  int get hashCode => id.hashCode;
}

/// The agent's remembered replies, by device (null: this one).
class ChatSnapshot {
  ChatSnapshot(this.raw);

  final Map<String, dynamic> raw;

  Map get _entries => raw['entries'] is Map ? raw['entries'] as Map : const {};

  Map<String, dynamic>? _body(String? host, String path) {
    final e = _entries['${host ?? ''}|$path'];
    final b = e is Map ? e['body'] : null;
    return b is Map ? Map<String, dynamic>.from(b) : null;
  }

  /// When [host]'s overview was read, if it was.
  DateTime? overviewAt(String? host) {
    final e = _entries['${host ?? ''}|'];
    final at = e is Map ? (e['at'] as num?)?.toInt() : null;
    return at == null ? null : DateTime.fromMillisecondsSinceEpoch(at);
  }

  /// Every device with a remembered overview, with it.
  Map<String?, Map<String, dynamic>> get overviews {
    final out = <String?, Map<String, dynamic>>{};
    for (final k in _entries.keys.map((k) => '$k')) {
      if (!k.endsWith('|')) continue;
      final id = k.substring(0, k.length - 1);
      final host = id.isEmpty ? null : id;
      if (_body(host, '') case final b?) out[host] = b;
    }
    return out;
  }

  Map<String, dynamic>? quota(String? host) => _body(host, '/quota?accounts=1');

  Map<String, dynamic>? updates(String? host) => _body(host, '/updates');

  /// True when this came from the agent's file because the agent was not answering.
  bool get fromDisk => raw['disk'] == true;

  Map<String, String> get following => {
    for (final f in (raw['following'] as List? ?? const []).whereType<Map>())
      '${f['peer']}': '${f['state']}',
  };

  Set<String> get started => {
    for (final f in (raw['started'] as List? ?? const []).whereType<Map>())
      '${f['peer']}',
  };
}
