// T3Backend against an in-process fake T3 server replaying recorded, scrubbed frames
// (test/fixtures/t3/, recorded from t3 v0.1.13 on 2026-12-02Z).

import 'dart:async';
import 'dart:convert';

import 'package:devicebridge/features/agents/agents_backend.dart';
import 'package:devicebridge/features/agents/t3/t3_backend.dart';
import 'package:flutter_test/flutter_test.dart';

import 'fixtures/t3/fake_t3_server.dart';

const _timeout = Duration(seconds: 10);

/// The recorded thread's ID in the fixtures.
final _threadId =
    (t3FixtureLines('thread_stream.jsonl').first
            as Map)['projection']['thread']['id']
        as String;

/// A shell snapshot holding the recorded project and the thread as it ended.
Map<String, Object?> _finalShellSnapshot() {
  final items = t3FixtureLines('shell_stream.jsonl').cast<Map>();
  final snapshot = Map<String, Object?>.from(
    items.lastWhere((i) => i['kind'] == 'snapshot'),
  );
  snapshot['snapshot'] = {
    ...(snapshot['snapshot'] as Map),
    'threads': [items.last['thread']],
  };
  return snapshot;
}

class _Harness {
  _Harness(this.server, this.backend);
  final FakeT3Server server;
  final T3Backend backend;

  /// Stream request IDs by tag, most recent last.
  final streams = <String, List<String>>{};
  late FakeT3Conn lastConn;

  static Future<_Harness> start({
    void Function(
      _Harness h,
      FakeT3Conn conn,
      String id,
      String tag,
      Object? payload,
    )?
    onRpc,
    String? runtimeMode,
  }) async {
    late _Harness h;
    final server = await FakeT3Server.start((conn, id, tag, payload) {
      h.lastConn = conn;
      if (onRpc != null) {
        onRpc(h, conn, id, tag, payload);
        return;
      }
      h.defaultRpc(conn, id, tag, payload);
    });
    final backend = T3Backend(
      baseUri: server.baseUri,
      headers: server.headers,
      runtimeMode: runtimeMode,
      pingInterval: const Duration(milliseconds: 200),
      pingTimeout: const Duration(seconds: 2),
      maxReconnectDelay: const Duration(milliseconds: 200),
    );
    h = _Harness(server, backend);
    addTearDown(() async {
      await backend.close();
      await server.close();
    });
    return h;
  }

  void defaultRpc(FakeT3Conn conn, String id, String tag, Object? payload) {
    switch (tag) {
      case 'server.getConfig':
        conn.exit(id, t3Fixture('server_config.json'));
      case 'orchestration.subscribeShell':
      case 'orchestration.subscribeThread':
        (streams[tag] ??= []).add(id);
      case 'orchestration.dispatchCommand':
        conn.exit(id, {'sequence': 1000});
      default:
        conn.fail(id, {'_tag': 'UnknownRpc', 'message': 'no handler for $tag'});
    }
  }

  /// Waits for the client to open a stream with [tag] and returns its request ID.
  Future<String> streamId(String tag, {int index = 0}) async {
    final deadline = DateTime.now().add(_timeout);
    while ((streams[tag]?.length ?? 0) <= index) {
      if (DateTime.now().isAfter(deadline)) {
        throw TimeoutException('no $tag #$index');
      }
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
    return streams[tag]![index];
  }

  Future<({String tag, Object? payload, String id})> nextRequest(String tag) =>
      server.onRequest.firstWhere((r) => r.tag == tag).timeout(_timeout);
}

Future<T> _firstWhere<T>(Stream<T> s, bool Function(T) test) =>
    s.firstWhere(test).timeout(_timeout);

void main() {
  test('handshake: descriptor, ticket and upgrade under the base path with headers', () async {
    final h = await _Harness.start();
    await h.backend.connect();
    expect(h.server.upgrades, 1);
    expect(h.backend.descriptor?['orchestrationProtocolVersion'], 2);
    expect(h.backend.connected, isTrue);
    expect(h.backend.webAppUrl(), h.server.baseUri);
  });

  test(
    'a server on another protocol version throws AgentProtocolMismatch',
    () async {
      final h = await _Harness.start();
      h.server.protocolVersion = 3;
      await expectLater(
        h.backend.connect(),
        throwsA(
          isA<AgentProtocolMismatch>()
              .having((e) => e.serverVersion, 'server', 3)
              .having((e) => e.supportedVersion, 'supported', 2),
        ),
      );
      expect(h.server.upgrades, 0);
    },
  );

  test('an upgrade refused with 426 throws AgentProtocolMismatch', () async {
    final h = await _Harness.start();
    h.server.upgradeProtocolVersion = 3;
    await expectLater(
      h.backend.connect(),
      throwsA(
        isA<AgentProtocolMismatch>().having(
          (e) => e.serverVersion,
          'server',
          3,
        ),
      ),
    );
  });

  test(
    'providers, models, efforts and usage windows map from server.getConfig',
    () async {
      final h = await _Harness.start();
      final providers = await h.backend.providers();
      expect(providers.map((p) => p.id), ['codex', 'claudeAgent', 'cursor']);
      final codex = providers[0];
      expect(codex.installed, isTrue);
      expect(codex.ready, isTrue);
      expect(codex.version, '0.172.0');
      expect(codex.models, isNotEmpty);
      expect(codex.defaultModel, isNotNull);
      expect(codex.efforts, containsAll(['low', 'medium', 'high']));
      expect(codex.models.first.efforts, contains('low'));
      expect(codex.usage.single.label, 'Monthly');
      expect(codex.usage.single.usedPercent, 3);
      expect(
        codex.usage.single.resetsAt,
        DateTime.utc(2026, 12, 19, 15, 55, 28),
      );
      final claude = providers[1];
      expect(claude.label, 'Claude');
      expect(claude.efforts, contains('ultrathink'));
      expect(claude.usage.map((u) => u.label), ['5h', 'Weekly', 'Quarter']);
      expect(claude.usage.first.usedPercent, 42.5);
      final cursor = providers[2];
      expect(cursor.installed, isFalse);
      expect(cursor.ready, isFalse);
      expect(cursor.message, contains('disabled'));
      // Cached until refresh is asked for.
      await h.backend.providers();
      expect(
        h.server.requests.where((r) => r.tag == 'server.getConfig'),
        hasLength(1),
      );
    },
  );

  test('listDirectories browses the host with a trailing slash', () async {
    final h = await _Harness.start(
      onRpc: (h, conn, id, tag, payload) {
        if (tag == 'filesystem.browse') {
          final partial = (payload as Map)['partialPath'];
          if (partial == '/missing/') {
            conn.fail(id, {
              '_tag': 'FilesystemBrowseError',
              'failure': 'read_directory_failed',
              'pathMissing': true,
              'message': "Failed to browse filesystem path '/missing/'.",
            });
            return;
          }
          conn.exit(id, {
            'parentPath': partial == '~/' ? '/home/user' : '/srv',
            'entries': [
              {'name': 'zeta', 'fullPath': '/srv/zeta'},
              {'name': 'Alpha', 'fullPath': '/srv/Alpha', 'newField': 1},
            ],
          });
        } else {
          h.defaultRpc(conn, id, tag, payload);
        }
      },
    );
    final home = await h.backend.listDirectories(null);
    expect(home.path, '/home/user');
    final srv = await h.backend.listDirectories('/srv');
    expect(srv.path, '/srv');
    expect(srv.directories, ['Alpha', 'zeta']);
    expect(
      h.server.requests
          .where((r) => r.tag == 'filesystem.browse')
          .map((r) => r.payload),
      [
        {'partialPath': '~/'},
        {'partialPath': '/srv/'},
      ],
    );
    await expectLater(
      h.backend.listDirectories('/missing'),
      throwsA(
        isA<T3RpcException>().having(
          (e) => e.errorTag,
          'tag',
          'FilesystemBrowseError',
        ),
      ),
    );
  });

  test('thread list follows the shell snapshot and its updates; projects come from it', () async {
    final h = await _Harness.start();
    final lists = <List<AgentThreadSummary>>[];
    final sub = h.backend.threads().listen(lists.add);
    addTearDown(sub.cancel);
    final sid = await h.streamId('orchestration.subscribeShell');
    final items = t3FixtureLines('shell_stream.jsonl');
    // Recorded live: an empty snapshot, the new project, a second snapshot, then the thread.
    for (final item in items) {
      h.lastConn.chunk(sid, [item]);
    }
    await _firstWhere(
      Stream.periodic(const Duration(milliseconds: 5)),
      (_) => h.server.acks.where((a) => a == sid).length == items.length,
    );
    await Future<void>.delayed(const Duration(milliseconds: 50));
    expect(lists.first, isEmpty);
    expect(lists.last.single.id, _threadId);
    expect(lists.last.single.providerId, 'codex');
    expect(lists.last.single.projectName, 't3-fixture');
    expect(lists.last.single.model, isNotNull);
    final statuses = lists
        .where((l) => l.isNotEmpty)
        .map((l) => l.single.status)
        .toList();
    expect(statuses, contains(AgentThreadStatus.running));
    expect(statuses, contains(AgentThreadStatus.waitingApproval));
    expect(lists.last.single.status, AgentThreadStatus.idle);
    final projects = await h.backend.projects();
    expect(projects.single.path, '/tmp/t3-fixture');
    expect(projects.single.name, 't3-fixture');
    // Every chunk was acknowledged so the server keeps sending.
    expect(h.server.acks.where((a) => a == sid), hasLength(items.length));
    // A removal and an archive both drop the thread from the active list.
    h.lastConn.chunk(sid, [
      {
        'kind': 'thread.removed',
        'sequence': 999,
        'location': 'active',
        'threadId': _threadId,
      },
    ]);
    await _firstWhere(
      Stream.periodic(const Duration(milliseconds: 5)),
      (_) => lists.last.isEmpty,
    );
  });

  test('watchThread replays the recorded turns: text, tool calls, approvals, file change', () async {
    final h = await _Harness.start();
    final states = <AgentThreadState>[];
    final sub = h.backend.watchThread(_threadId).listen(states.add);
    addTearDown(sub.cancel);
    final tid = await h.streamId('orchestration.subscribeThread');
    expect(
      h.server.requests
          .firstWhere((r) => r.tag == 'orchestration.subscribeThread')
          .payload,
      {'threadId': _threadId},
    );
    for (final item in t3FixtureLines('thread_stream.jsonl')) {
      h.lastConn.chunk(tid, [item]);
    }
    await Future<void>.delayed(const Duration(milliseconds: 300));
    final last = states.last;
    final users = last.items
        .whereType<AgentUserMessage>()
        .map((m) => m.text)
        .toList();
    expect(users.first, 'Reply with the single word: ok');
    expect(users, hasLength(2));
    final assistant = last.items.whereType<AgentAssistantMessage>().toList();
    expect(assistant.first.markdown, 'ok');
    expect(assistant.every((m) => !m.streaming), isTrue);
    final tools = last.items.whereType<AgentToolCall>().toList();
    expect(tools.where((t) => t.kind == AgentToolKind.shell), isNotEmpty);
    final edit = tools.firstWhere((t) => t.kind == AgentToolKind.edit);
    expect(edit.status, AgentToolStatus.done);
    expect(edit.input, '/tmp/t3-fixture/hello.txt');
    expect(edit.output, 'add /tmp/t3-fixture/hello.txt');
    final approvals = last.items.whereType<AgentApprovalRequest>().toList();
    expect(approvals.length, greaterThanOrEqualTo(2));
    expect(approvals.first.resolved, 'accept');
    expect(
      approvals.firstWhere((a) => a.summary.startsWith('add ')).resolved,
      'accept',
    );
    expect(approvals.first.options.map((o) => o.id), [
      'accept',
      'acceptForSession',
      'decline',
    ]);
    expect(last.hasPendingApproval, isFalse);
    expect(last.summary.status, AgentThreadStatus.idle);
    expect(last.summary.model, isNotNull);
    expect(last.effort, 'low');
    expect(last.cwd, '/tmp/t3-fixture');
    // Somewhere along the way the thread was running and waiting for approval.
    expect(
      states.map((s) => s.summary.status),
      contains(AgentThreadStatus.running),
    );
    expect(states.any((s) => s.hasPendingApproval), isTrue);
  });

  test(
    'streaming assistant text and a tool call with a diff update in place',
    () async {
      final h = await _Harness.start();
      final states = <AgentThreadState>[];
      final sub = h.backend.watchThread(_threadId).listen(states.add);
      addTearDown(sub.cancel);
      final tid = await h.streamId('orchestration.subscribeThread');
      final recorded = t3FixtureLines('thread_stream.jsonl');
      h.lastConn.chunk(tid, [recorded.first]);
      await _firstWhere(
        Stream.periodic(const Duration(milliseconds: 5)),
        (_) => states.isNotEmpty,
      );
      final base = states.length;
      for (final item in t3FixtureLines('thread_streaming.jsonl')) {
        h.lastConn.chunk(tid, [item]);
      }
      await _firstWhere(
        Stream.periodic(const Duration(milliseconds: 5)),
        (_) => states.length >= base + 6,
      );
      final texts = [
        for (final s in states)
          for (final m in s.items.whereType<AgentAssistantMessage>())
            if (m.id == 'turn-item:synthetic:stream-1')
              (m.markdown, m.streaming),
      ];
      expect(texts, [
        ('Hello', true),
        ('Hello, wor', true),
        ('Hello, world.', false),
        ('Hello, world.', false),
        ('Hello, world.', false),
        ('Hello, world.', false),
      ]);
      // Updates replace the item in place instead of appending.
      expect(
        states.last.items.where((i) => i.id == 'turn-item:synthetic:stream-1'),
        hasLength(1),
      );
      final edit = states.last.items.whereType<AgentToolCall>().firstWhere(
        (t) => t.id == 'turn-item:synthetic:edit-1',
      );
      expect(edit.status, AgentToolStatus.done);
      expect(edit.diff, contains('+hello'));
      final shell = states[states.length - 2].items
          .whereType<AgentToolCall>()
          .firstWhere((t) => t.id == 'turn-item:synthetic:cmd-1');
      expect(shell.status, AgentToolStatus.running);
      final failed = states.last.items.whereType<AgentToolCall>().firstWhere(
        (t) => t.id == 'turn-item:synthetic:cmd-1',
      );
      expect(failed.status, AgentToolStatus.failed);
      expect(failed.output, 'boom');
    },
  );

  test('approval request → response dispatches runtime-request.respond; resolution shows', () async {
    final h = await _Harness.start();
    final states = <AgentThreadState>[];
    final sub = h.backend.watchThread(_threadId).listen(states.add);
    addTearDown(sub.cancel);
    final tid = await h.streamId('orchestration.subscribeThread');
    final recorded = t3FixtureLines('thread_stream.jsonl');
    // Replay up to the first pending approval.
    var i = 0;
    for (; i < recorded.length; i++) {
      h.lastConn.chunk(tid, [recorded[i]]);
      final e = (recorded[i] as Map)['event'];
      if (e is Map &&
          e['type'] == 'runtime-request.updated' &&
          e['payload']['status'] == 'pending') {
        break;
      }
    }
    final pending = await _firstWhere(
      Stream.periodic(
        const Duration(milliseconds: 5),
        (_) => states.isEmpty ? null : states.last,
      ),
      (s) => s?.hasPendingApproval ?? false,
    );
    expect(pending!.summary.status, AgentThreadStatus.waitingApproval);
    final approval = pending.items.whereType<AgentApprovalRequest>().firstWhere(
      (a) => a.resolved == null,
    );
    expect(approval.summary, contains('rg --files'));
    final sent = h.nextRequest('orchestration.dispatchCommand');
    await h.backend.respondToApproval(
      _threadId,
      approval.requestId,
      'acceptForSession',
    );
    final payload = (await sent).payload as Map;
    expect(payload['type'], 'runtime-request.respond');
    expect(payload['threadId'], _threadId);
    expect(payload['requestId'], approval.requestId);
    expect(payload['decision'], 'acceptForSession');
    expect(payload['commandId'], isNotEmpty);
    // The server's resolution event marks it answered.
    h.lastConn.chunk(tid, [recorded[i + 1]]);
    final answered = await _firstWhere(
      Stream.periodic(const Duration(milliseconds: 5), (_) => states.last),
      (s) => !s.hasPendingApproval,
    );
    expect(
      answered.items
          .whereType<AgentApprovalRequest>()
          .firstWhere((a) => a.requestId == approval.requestId)
          .resolved,
      'accept',
    );
  });

  test('an agent question maps to a question card; answers go back as runtime-request.respond', () async {
    final h = await _Harness.start();
    final states = <AgentThreadState>[];
    final sub = h.backend.watchThread(_threadId).listen(states.add);
    addTearDown(sub.cancel);
    final tid = await h.streamId('orchestration.subscribeThread');
    final recorded = t3FixtureLines('thread_stream.jsonl');
    // Replay up to the first approval item, then turn that item and its request into a
    // question (same envelope and IDs, T3's user_input_request shape).
    var i = 0;
    for (; i < recorded.length; i++) {
      final e = (recorded[i] as Map)['event'];
      if (e is Map &&
          e['type'] == 'turn-item.updated' &&
          e['payload']['type'] == 'approval_request') {
        break;
      }
      h.lastConn.chunk(tid, [recorded[i]]);
    }
    Map<String, Object?> clone(Object? v) =>
        jsonDecode(jsonEncode(v)) as Map<String, Object?>;
    final itemLine = clone(recorded[i]);
    final item = (itemLine['event'] as Map)['payload'] as Map;
    item
      ..['type'] = 'user_input_request'
      ..remove('requestKind')
      ..remove('prompt')
      ..['questions'] = [
        {
          'id': 'color',
          'header': 'Colour',
          'question': 'Which colour should the button be?',
          'options': [
            {'label': 'Red', 'description': 'Warm', 'value': 'red'},
            {'label': 'Blue', 'description': 'Calm'},
          ],
        },
        {
          'id': 'notes',
          'header': 'Notes',
          'question': 'Anything else?',
          'options': [],
          'required': false,
        },
      ];
    final requestLine = clone(recorded[i + 1]);
    final request = (requestLine['event'] as Map)['payload'] as Map;
    request['kind'] = 'user_input';
    h.lastConn.chunk(tid, [itemLine, requestLine]);
    final pending = await _firstWhere(
      Stream.periodic(
        const Duration(milliseconds: 5),
        (_) => states.isEmpty ? null : states.last,
      ),
      (s) => s?.hasPendingQuestion ?? false,
    );
    expect(pending!.summary.status, AgentThreadStatus.waitingApproval);
    final q = pending.items.whereType<AgentUserInputRequest>().single;
    expect(q.answered, isNull);
    expect(q.questions.map((x) => x.id), ['color', 'notes']);
    expect(q.questions.first.options.map((o) => o.answer), ['red', 'Blue']);
    expect(q.questions.last.required, isFalse);

    final sent = h.nextRequest('orchestration.dispatchCommand');
    await h.backend.answerQuestions(_threadId, q.requestId, {'color': 'red'});
    final payload = (await sent).payload as Map;
    expect(payload['type'], 'runtime-request.respond');
    expect(payload['requestId'], q.requestId);
    expect(payload['answers'], {'color': 'red'});
    expect(payload.containsKey('decision'), isFalse);

    final dismissed = h.nextRequest('orchestration.dispatchCommand');
    await h.backend.dismissQuestions(_threadId, q.requestId);
    expect(
      (await dismissed).payload,
      containsPair('type', 'thread.user-input.dismiss'),
    );

    // The server's resolution carries the answers.
    final resolved = clone(requestLine);
    ((resolved['event'] as Map)['payload'] as Map)
      ..['status'] = 'resolved'
      ..['answers'] = {'color': 'red'};
    resolved['sequence'] = (resolved['sequence'] as int) + 1;
    h.lastConn.chunk(tid, [resolved]);
    final answered = await _firstWhere(
      Stream.periodic(const Duration(milliseconds: 5), (_) => states.last),
      (s) => !s.hasPendingQuestion,
    );
    expect(answered.items.whereType<AgentUserInputRequest>().single.answered, {
      'color': 'red',
    });
  });

  test(
    'reconnects after the server drops the socket and replays current state',
    () async {
      final h = await _Harness.start();
      final lists = <List<AgentThreadSummary>>[];
      final states = <AgentThreadState>[];
      final errors = <Object>[];
      final s1 = h.backend.threads().listen(lists.add, onError: errors.add);
      final s2 = h.backend
          .watchThread(_threadId)
          .listen(states.add, onError: errors.add);
      addTearDown(() async {
        await s1.cancel();
        await s2.cancel();
      });
      final threadItems = t3FixtureLines('thread_stream.jsonl');
      final sid = await h.streamId('orchestration.subscribeShell');
      final tid = await h.streamId('orchestration.subscribeThread');
      h.lastConn.chunk(sid, [_finalShellSnapshot()]);
      h.lastConn.chunk(tid, [threadItems.first]);
      await _firstWhere(
        Stream.periodic(const Duration(milliseconds: 5)),
        (_) => lists.isNotEmpty && states.isNotEmpty,
      );
      final upgrades = h.server.upgrades;

      await h.server.dropAll();
      // The client reconnects with a fresh ticket and subscribes again.
      final sid2 = await h.streamId('orchestration.subscribeShell', index: 1);
      final tid2 = await h.streamId('orchestration.subscribeThread', index: 1);
      expect(h.server.upgrades, upgrades + 1);
      final listCount = lists.length;
      final stateCount = states.length;
      // The server replays its current state: the last shell and thread snapshots.
      final lastShell = _finalShellSnapshot();
      h.lastConn.chunk(sid2, [lastShell]);
      h.lastConn.chunk(tid2, [
        threadItems.firstWhere((i) => (i as Map)['kind'] == 'snapshot'),
      ]);
      await _firstWhere(
        Stream.periodic(const Duration(milliseconds: 5)),
        (_) => lists.length > listCount && states.length > stateCount,
      );
      expect(lists.last.single.status, AgentThreadStatus.idle);
      expect(states.last.items.whereType<AgentUserMessage>(), isNotEmpty);
      expect(errors, isEmpty);
      // Requests after the drop also go through the new socket.
      final providers = await h.backend.providers(refresh: false);
      expect(providers, isNotEmpty);
    },
  );

  test(
    'unknown fields, item types, event types and stream kinds are tolerated',
    () async {
      final h = await _Harness.start();
      final states = <AgentThreadState>[];
      final errors = <Object>[];
      final sub = h.backend
          .watchThread(_threadId)
          .listen(states.add, onError: errors.add);
      addTearDown(sub.cancel);
      final tid = await h.streamId('orchestration.subscribeThread');
      h.lastConn.chunk(tid, [t3FixtureLines('thread_stream.jsonl').first]);
      await _firstWhere(
        Stream.periodic(const Duration(milliseconds: 5)),
        (_) => states.isNotEmpty,
      );
      final before = states.last.items.length;
      h.lastConn.chunk(tid, [
        {'kind': 'brand-new-kind', 'whatever': true},
        {
          'kind': 'event',
          'sequence': 5000,
          'event': {
            'type': 'galaxy.exploded',
            'threadId': _threadId,
            'payload': {'x': 1},
          },
        },
        {
          'kind': 'event',
          'sequence': 5001,
          'event': {
            'type': 'turn-item.updated',
            'threadId': _threadId,
            'payload': {
              'id': 'turn-item:future',
              'threadId': _threadId,
              'type': 'hologram',
              'status': 'teleporting',
              'updatedAt': '2026-12-02T08:20:00.000Z',
            },
          },
        },
        {
          'kind': 'event',
          'sequence': 5002,
          'event': {
            'type': 'turn-item.updated',
            'threadId': _threadId,
            'newTopLevel': [1, 2],
            'payload': {
              'id': 'turn-item:notice',
              'threadId': _threadId,
              'type': 'system_notice',
              'status': 'some-new-status',
              'level': 'catastrophic',
              'message': 'Heads up',
              'extra': {'nested': true},
              'updatedAt': '2026-12-02T08:20:00.000Z',
            },
          },
        },
      ]);
      // Non-JSON and unknown RPC messages on the socket are ignored too.
      h.lastConn.socket.add('not json');
      h.lastConn.send({'_tag': 'SomethingNew', 'requestId': 'x'});
      await _firstWhere(
        Stream.periodic(const Duration(milliseconds: 5)),
        (_) => states.last.items.any((i) => i.id == 'turn-item:notice'),
      );
      final notice = states.last.items.whereType<AgentNotice>().last;
      expect(notice.text, 'Heads up');
      expect(notice.error, isFalse);
      expect(states.last.items.length, before + 1);
      expect(errors, isEmpty);
    },
  );

  test('startThread creates a project for a new folder, then launches with model and effort', () async {
    final h = await _Harness.start(
      runtimeMode: 'approval-required',
      onRpc: (h, conn, id, tag, payload) {
        switch (tag) {
          case 'projects.mutate':
            final p = payload as Map;
            conn.exit(id, {
              'id': p['projectId'],
              'title': p['title'],
              'workspaceRoot': p['workspaceRoot'],
              'defaultModelSelection': null,
              'scripts': const [],
              'createdAt': '2026-12-02T08:00:00.000Z',
              'updatedAt': '2026-12-02T08:00:00.000Z',
              'deletedAt': null,
            });
          case 'orchestration.launchThread':
            conn.exit(id, {
              'threadId': (payload as Map)['threadId'],
              'resumed': false,
            });
          case 'orchestration.subscribeShell':
            conn.chunk(id, [_finalShellSnapshot()]);
          default:
            h.defaultRpc(conn, id, tag, payload);
        }
      },
    );
    final id = await h.backend.startThread(
      const AgentStartRequest(
        providerId: 'claudeAgent',
        cwd: '/home/user/code/new-app/',
        prompt: 'Fix the build\nand run tests',
        effort: 'high',
      ),
    );
    final create =
        h.server.requests.firstWhere((r) => r.tag == 'projects.mutate').payload
            as Map;
    expect(create['type'], 'project.create');
    expect(create['workspaceRoot'], '/home/user/code/new-app');
    expect(create['title'], 'new-app');
    final launch =
        h.server.requests
                .firstWhere((r) => r.tag == 'orchestration.launchThread')
                .payload
            as Map;
    expect(launch['threadId'], id);
    expect(launch['projectId'], create['projectId']);
    expect(launch['title'], 'Fix the build');
    expect(launch['runtimeMode'], 'approval-required');
    expect(launch['interactionMode'], 'default');
    expect(launch['workspaceStrategy'], {'type': 'root'});
    expect(launch['modelSelection'], {
      'instanceId': 'claudeAgent',
      'model': 'claude-opus-5-5',
      'options': [
        {'id': 'effort', 'value': 'high'},
      ],
    });
    expect(
      (launch['initialMessage'] as Map)['text'],
      'Fix the build\nand run tests',
    );

    // An existing project's folder is reused, not created again.
    await h.backend.startThread(
      const AgentStartRequest(
        providerId: 'codex',
        cwd: '/tmp/t3-fixture',
        prompt: 'hi',
        model: 'gpt-6-luna',
        effort: 'low',
      ),
    );
    expect(
      h.server.requests.where((r) => r.tag == 'projects.mutate'),
      hasLength(1),
    );
    final launch2 =
        h.server.requests
                .lastWhere((r) => r.tag == 'orchestration.launchThread')
                .payload
            as Map;
    expect(launch2['modelSelection'], {
      'instanceId': 'codex',
      'model': 'gpt-6-luna',
      'options': [
        {'id': 'reasoningEffort', 'value': 'low'},
      ],
    });
  });

  test('sendMessage and interrupt dispatch T3 commands', () async {
    final h = await _Harness.start();
    await h.backend.sendMessage('thread-1', 'and then?');
    await h.backend.interrupt('thread-1');
    final commands = h.server.requests
        .where((r) => r.tag == 'orchestration.dispatchCommand')
        .map((r) => r.payload as Map)
        .toList();
    expect(commands[0]['type'], 'message.dispatch');
    expect(commands[0]['threadId'], 'thread-1');
    expect(commands[0]['text'], 'and then?');
    expect(commands[0]['createdBy'], 'user');
    expect(commands[0]['dispatchMode'], {'type': 'start_immediately'});
    expect(commands[0]['attachments'], isEmpty);
    expect(commands[0]['messageId'], isNotEmpty);
    expect(commands[1], {
      'type': 'thread.stop',
      'threadId': 'thread-1',
      'commandId': commands[1]['commandId'],
    });
  });

  test('a failed command surfaces the T3 error', () async {
    final h = await _Harness.start(
      onRpc: (h, conn, id, tag, payload) {
        if (tag == 'orchestration.dispatchCommand') {
          conn.fail(id, {
            '_tag': 'OrchestrationV2DispatchCommandError',
            'message': 'Thread not found',
          });
        } else {
          h.defaultRpc(conn, id, tag, payload);
        }
      },
    );
    await expectLater(
      h.backend.sendMessage('nope', 'x'),
      throwsA(
        isA<T3RpcException>()
            .having((e) => e.message, 'message', 'Thread not found')
            .having(
              (e) => e.errorTag,
              'tag',
              'OrchestrationV2DispatchCommandError',
            ),
      ),
    );
  });

  test('cancelling a watch interrupts its stream on the server', () async {
    final h = await _Harness.start();
    final sub = h.backend.watchThread(_threadId).listen((_) {});
    final tid = await h.streamId('orchestration.subscribeThread');
    await sub.cancel();
    await _firstWhere(
      Stream.periodic(const Duration(milliseconds: 5)),
      (_) => h.server.interrupts.contains(tid),
    );
  });
}
