// AcpBackend against an in-process fake `covey-agents/1` host (test/fakes/fake_acp_server.dart),
// and CoveyAgentsDirectory choosing hosts and backends from `covey-core agents hosts`.

import 'dart:async';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/agents/acp/acp_backend.dart';
import 'package:covey/features/agents/agents_backend.dart';
import 'package:covey/features/agents/covey_agents_directory.dart';
import 'package:covey/features/agents/t3/t3_backend.dart';
import 'package:flutter_test/flutter_test.dart';

import 'fakes/fake_acp_server.dart';

const _timeout = Duration(seconds: 10);

class _Harness {
  _Harness(this.server, this.backend);
  final FakeAcpServer server;
  final AcpBackend backend;

  static Future<_Harness> start({String? defaultMode}) async {
    final server = await FakeAcpServer.start();
    final backend = AcpBackend(
      baseUri: server.baseUri,
      headers: server.headers,
      defaultMode: defaultMode,
      pingInterval: const Duration(seconds: 2),
      maxReconnectDelay: const Duration(milliseconds: 100),
    );
    addTearDown(() async {
      await backend.close();
      await server.close();
    });
    return _Harness(server, backend);
  }

  Future<FakeAcpRequest> next(String method, String path) => server.onRequest
      .firstWhere((r) => r.method == method && r.path == path)
      .timeout(_timeout);
}

/// Records a stream's values and errors; [until] waits for a value matching a test.
class _Recorder<T> {
  _Recorder(Stream<T> stream) {
    sub = stream.listen(values.add, onError: errors.add);
    addTearDown(() => sub.cancel());
  }
  late final StreamSubscription<T> sub;
  final values = <T>[];
  final errors = <Object>[];

  Future<T> until(bool Function(T) test) async {
    final deadline = DateTime.now().add(_timeout);
    while (true) {
      for (final v in values.reversed) {
        if (test(v)) return v;
      }
      if (DateTime.now().isAfter(deadline)) {
        throw TimeoutException(
          'no matching value; got ${values.length} values, errors $errors',
        );
      }
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
  }

  Future<Object> error() async {
    final deadline = DateTime.now().add(_timeout);
    while (errors.isEmpty) {
      if (DateTime.now().isAfter(deadline)) throw TimeoutException('no error');
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
    return errors.first;
  }
}

Future<void> _waitFor(bool Function() test) async {
  final deadline = DateTime.now().add(_timeout);
  while (!test()) {
    if (DateTime.now().isAfter(deadline)) throw TimeoutException('condition');
    await Future<void>.delayed(const Duration(milliseconds: 10));
  }
}

T _item<T extends AgentItem>(AgentThreadState s, String id) =>
    s.items.firstWhere((i) => i.id == id) as T;

void main() {
  group('AcpBackend', () {
    test(
      'providers map modes, models, readiness and messages; no usage',
      () async {
        final h = await _Harness.start();
        h.server.providers = [
          {
            'id': 'qwen',
            'label': 'Qwen Code',
            'installed': true,
            'ready': true,
            'version': '0.4.1',
            'protocolVersion': 1,
            'modes': [
              {'id': 'default', 'label': 'Default'},
              {'id': 'yolo', 'label': 'YOLO'},
            ],
            'models': [
              {'id': 'qwen3-coder-plus', 'label': 'Qwen3 Coder Plus'},
              {'id': 'qwen3-coder-flash'},
            ],
            'futureField': {'ignored': true},
          },
          {
            'id': 'claude',
            'label': 'Claude',
            'installed': false,
            'ready': true, // not installed wins
            'modes': [],
            'models': [],
            'message': 'claude-agent-acp is not on PATH',
          },
          {'label': 'no id: skipped'},
        ];
        await h.backend.connect();
        final providers = await h.backend.providers();
        expect(providers.map((p) => p.id), ['qwen', 'claude']);
        final qwen = providers.first;
        expect(qwen.label, 'Qwen Code');
        expect(qwen.installed && qwen.ready, isTrue);
        expect(qwen.version, '0.4.1');
        expect(qwen.modes.map((m) => '${m.id}:${m.label}'), [
          'default:Default',
          'yolo:YOLO',
        ]);
        expect(qwen.models.map((m) => '${m.id}:${m.label}'), [
          'qwen3-coder-plus:Qwen3 Coder Plus',
          'qwen3-coder-flash:qwen3-coder-flash',
        ]);
        expect(qwen.usage, isEmpty);
        expect(qwen.efforts, isEmpty);
        final claude = providers[1];
        expect(claude.installed, isFalse);
        expect(claude.ready, isFalse);
        expect(claude.message, 'claude-agent-acp is not on PATH');

        // Cached until a refresh.
        final before = h.server.requests.length;
        await h.backend.providers();
        expect(h.server.requests.length, before);
        await h.backend.providers(refresh: true);
        expect(h.server.requests.length, before + 1);
        expect(h.backend.webAppUrl(), h.server.baseUri);
      },
    );

    test(
      'requests carry the gateway header; errors surface code and message',
      () async {
        final h = await _Harness.start();
        final bad = AcpBackend(baseUri: h.server.baseUri);
        addTearDown(bad.close);
        await expectLater(
          bad.connect(),
          throwsA(
            isA<AcpApiException>()
                .having((e) => e.statusCode, 'status', 401)
                .having((e) => e.code, 'code', 'unauthorized')
                .having((e) => '$e', 'text', 'gateway token required'),
          ),
        );
        h.server.failWith = (
          status: 403,
          code: 'agents_not_shared',
          message: 'agents not shared by that device',
        );
        await expectLater(
          h.backend.connect(),
          throwsA(
            isA<AcpApiException>().having(
              (e) => e.code,
              'code',
              'agents_not_shared',
            ),
          ),
        );
      },
    );

    test(
      'listDirectories: default home, explicit path, sorted names',
      () async {
        final h = await _Harness.start();
        h.server.dirs = {
          '/home/u': ['src', 'Documents', '.config'],
          '/home/u/src': ['covey', '/home/u/src/alpha/'],
        };
        final home = await h.backend.listDirectories(null);
        expect(home.path, '/home/u');
        expect(home.directories, ['.config', 'Documents', 'src']);
        expect(h.server.requests.last.query, isEmpty);
        final src = await h.backend.listDirectories('/home/u/src');
        expect(h.server.requests.last.query, {'path': '/home/u/src'});
        expect(src.path, '/home/u/src');
        expect(src.directories, ['alpha', 'covey']);
        await expectLater(
          h.backend.listDirectories('/nope'),
          throwsA(isA<AcpApiException>().having((e) => e.statusCode, '', 404)),
        );
      },
    );

    test(
      'threads(): seeded over HTTP, then follows session-list events',
      () async {
        final h = await _Harness.start();
        h.server.addSession({
          'id': 'a',
          'title': 'Fix the build',
          'cwd': '/home/u/covey',
          'status': 'waiting',
          'model': 'qwen3-coder-plus',
          'preview': 'Allow edit?',
        });
        final rec = _Recorder(h.backend.threads());
        final first = await rec.until((l) => l.isNotEmpty);
        expect(first.single.id, 'a');
        expect(first.single.title, 'Fix the build');
        expect(first.single.status, AgentThreadStatus.waitingApproval);
        expect(first.single.projectName, 'covey');
        expect(first.single.model, 'qwen3-coder-plus');
        expect(first.single.providerId, 'qwen');
        expect(first.single.preview, 'Allow edit?');
        expect(first.single.updatedAt?.isUtc, isTrue);
        await _waitFor(() => h.server.openSockets == 1);

        h.server.addSession({'id': 'b', 'status': 'running', 'preview': 'hi'});
        final second = await rec.until((l) => l.length == 2);
        expect(second.map((t) => t.id), ['b', 'a']); // newest first
        expect(second.first.title, 'hi'); // untitled: preview
        for (final (status, want) in [
          ('idle', AgentThreadStatus.idle),
          ('error', AgentThreadStatus.error),
          ('ended', AgentThreadStatus.idle),
          ('somethingNew', AgentThreadStatus.idle),
          ('running', AgentThreadStatus.running),
        ]) {
          h.server.updateSummary('b', {'status': status});
          await rec.until((l) => l.any((t) => t.id == 'b' && t.status == want));
        }

        final projects = await h.backend.projects();
        expect(projects.map((p) => p.path), ['/home/u', '/home/u/covey']);
        expect(projects.last.name, 'covey');
      },
    );

    test(
      'startThread posts providerId, cwd, prompt, model and the mode',
      () async {
        final h = await _Harness.start(defaultMode: 'auto');
        final id = await h.backend.startThread(
          const AgentStartRequest(
            providerId: 'qwen',
            cwd: '/home/u/covey',
            prompt: 'Add tests',
            model: 'qwen3-coder-plus',
            effort: 'high', // no ACP field: dropped
            projectId: 'p1', // no ACP field: dropped
            permissionMode: 'auto-accept-edits',
          ),
        );
        expect(id, 's1');
        expect(h.server.requests.last.method, 'POST');
        expect(h.server.requests.last.path, 'sessions');
        expect(h.server.requests.last.body, {
          'providerId': 'qwen',
          'cwd': '/home/u/covey',
          'prompt': 'Add tests',
          'model': 'qwen3-coder-plus',
          'mode': 'auto-accept-edits',
        });

        // No permission mode: the backend default; no model: omitted.
        await h.backend.startThread(
          const AgentStartRequest(providerId: 'qwen', cwd: '/w', prompt: 'x'),
        );
        expect(h.server.requests.last.body, {
          'providerId': 'qwen',
          'cwd': '/w',
          'prompt': 'x',
          'mode': 'auto',
        });

        // An unknown mode is not sent (the host would reject it).
        final plain = AcpBackend(
          baseUri: h.server.baseUri,
          headers: h.server.headers,
        );
        addTearDown(plain.close);
        await plain.startThread(
          const AgentStartRequest(
            providerId: 'qwen',
            cwd: '/w',
            prompt: 'y',
            permissionMode: 'yolo',
          ),
        );
        expect(h.server.requests.last.body!.containsKey('mode'), isFalse);

        await expectLater(
          h.backend.startThread(
            const AgentStartRequest(providerId: 'qwen', cwd: '', prompt: 'z'),
          ),
          throwsA(
            isA<AcpApiException>().having(
              (e) => e.message,
              'm',
              'cwd is required',
            ),
          ),
        );
      },
    );

    test(
      'watchThread: snapshot, streaming assistant replaced in place, summary',
      () async {
        final h = await _Harness.start();
        final id = await h.backend.startThread(
          const AgentStartRequest(providerId: 'qwen', cwd: '/w', prompt: 'Hi'),
        );
        final rec = _Recorder(h.backend.watchThread(id));
        final snap = await rec.until((s) => s.items.isNotEmpty);
        expect(snap.summary.id, id);
        expect(snap.summary.status, AgentThreadStatus.running);
        expect(snap.cwd, '/w');
        expect((snap.items.single as AgentUserMessage).text, 'Hi');

        h.server.putItem(id, {
          'id': 'r1',
          'kind': 'reasoning',
          'text': 'Thinking',
          'streaming': true,
          'at': h.server.now(),
        });
        h.server.putItem(id, {
          'id': 'a1',
          'kind': 'assistant',
          'markdown': 'Hel',
          'streaming': true,
          'at': h.server.now(),
        });
        var s = await rec.until((s) => s.items.length == 3);
        expect(_item<AgentAssistantMessage>(s, 'a1').streaming, isTrue);
        expect(_item<AgentReasoning>(s, 'r1').text, 'Thinking');

        h.server.putItem(id, {
          'id': 'a1',
          'kind': 'assistant',
          'markdown': 'Hello **there**',
          'streaming': false,
          'at': h.server.now(),
        });
        s = await rec.until(
          (s) => s.items.any((i) => i is AgentAssistantMessage && !i.streaming),
        );
        expect(s.items.map((i) => i.id), ['u1', 'r1', 'a1']);
        expect(
          _item<AgentAssistantMessage>(s, 'a1').markdown,
          'Hello **there**',
        );

        h.server.updateSummary(id, {'status': 'idle', 'title': 'Greeting'});
        s = await rec.until((s) => s.summary.status == AgentThreadStatus.idle);
        expect(s.summary.title, 'Greeting');
        expect(rec.errors, isEmpty);
      },
    );

    test('tool calls map kind, status, input, output and diff; plans and notices', () async {
      final h = await _Harness.start();
      h.server.addSession({'id': 't', 'status': 'running'});
      final rec = _Recorder(h.backend.watchThread('t'));
      await rec.until((s) => s.summary.id == 't');
      const diff =
          '--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-package x\n+package main\n';
      h.server.putItem('t', {
        'id': 'tool1',
        'kind': 'tool',
        'toolKind': 'edit',
        'title': 'Edit main.go',
        'status': 'running',
        'input': {'path': 'main.go'},
        'at': h.server.now(),
      });
      var s = await rec.until((s) => s.items.length == 1);
      var tool = _item<AgentToolCall>(s, 'tool1');
      expect(tool.kind, AgentToolKind.edit);
      expect(tool.status, AgentToolStatus.running);
      expect(tool.input, contains('"path": "main.go"'));
      expect(tool.diff, isNull);

      h.server.putItem('t', {
        'id': 'tool1',
        'kind': 'tool',
        'toolKind': 'edit',
        'title': 'Edit main.go',
        'status': 'done',
        'input': 'main.go',
        'output': 'ok',
        'diff': diff,
        'at': h.server.now(),
      });
      h.server.putItem('t', {
        'id': 'tool2',
        'kind': 'tool',
        'toolKind': 'teleport',
        'title': 'Weird',
        'status': 'failed',
        'at': h.server.now(),
      });
      h.server.putItem('t', {
        'id': 'p1',
        'kind': 'plan',
        'steps': [
          {'text': 'Read', 'done': true},
          {'text': 'Write', 'done': false},
        ],
        'at': h.server.now(),
      });
      h.server.putItem('t', {
        'id': 'n1',
        'kind': 'notice',
        'text': 'Agent exited',
        'error': true,
        'at': h.server.now(),
      });
      s = await rec.until((s) => s.items.length == 4);
      tool = _item<AgentToolCall>(s, 'tool1');
      expect(tool.status, AgentToolStatus.done);
      expect(tool.input, 'main.go');
      expect(tool.output, 'ok');
      expect(tool.diff, diff);
      final weird = _item<AgentToolCall>(s, 'tool2');
      expect(weird.kind, AgentToolKind.other);
      expect(weird.status, AgentToolStatus.failed);
      expect(_item<AgentPlan>(s, 'p1').steps, [
        (text: 'Read', done: true),
        (text: 'Write', done: false),
      ]);
      final notice = _item<AgentNotice>(s, 'n1');
      expect(notice.text, 'Agent exited');
      expect(notice.error, isTrue);
    });

    test('permission request → respondToApproval posts the choice; resolution shows', () async {
      final h = await _Harness.start();
      h.server.addSession({'id': 's', 'status': 'waiting'});
      h.server.putItem('s', {
        'id': 'perm1',
        'kind': 'permission',
        'requestId': 'req-7',
        'summary': 'Run `go test ./...`',
        'detail': 'shell in /w',
        'options': [
          {'id': 'allow_once', 'label': 'Allow once', 'allow': true},
          {'id': 'allow_always', 'label': 'Always allow', 'allow': true},
          {'id': 'reject_once', 'label': 'Reject', 'allow': false},
        ],
        'at': h.server.now(),
      });
      final rec = _Recorder(h.backend.watchThread('s'));
      var s = await rec.until((s) => s.items.isNotEmpty);
      expect(s.hasPendingApproval, isTrue);
      expect(s.summary.status, AgentThreadStatus.waitingApproval);
      var perm = _item<AgentApprovalRequest>(s, 'perm1');
      expect(perm.requestId, 'req-7');
      expect(perm.summary, 'Run `go test ./...`');
      expect(perm.detail, 'shell in /w');
      expect(perm.options.map((o) => '${o.id}/${o.label}/${o.allow}'), [
        'allow_once/Allow once/true',
        'allow_always/Always allow/true',
        'reject_once/Reject/false',
      ]);
      expect(perm.resolved, isNull);

      final posted = h.next('POST', 'sessions/s/permission');
      await h.backend.respondToApproval('s', 'req-7', 'allow_once');
      expect((await posted).body, {
        'requestId': 'req-7',
        'optionId': 'allow_once',
      });
      s = await rec.until((s) => !s.hasPendingApproval);
      perm = _item<AgentApprovalRequest>(s, 'perm1');
      expect(perm.resolved, 'allow_once');
      s = await rec.until((s) => s.summary.status == AgentThreadStatus.running);

      await expectLater(
        h.backend.respondToApproval('s', 'req-7', 'bogus'),
        throwsA(isA<AcpApiException>()),
      );
    });

    test('sendMessage, interrupt (cancel), setMode and endSession', () async {
      final h = await _Harness.start();
      h.server.addSession({'id': 'x/1', 'status': 'running'});
      await h.backend.sendMessage('x/1', 'and also docs');
      expect(h.server.requests.last.path, 'sessions/x%2F1/prompt');
      expect(h.server.requests.last.body, {'text': 'and also docs'});

      h.server.addSession({'id': 's', 'status': 'running'});
      final rec = _Recorder(h.backend.watchThread('s'));
      await rec.until((s) => s.summary.status == AgentThreadStatus.running);
      await h.backend.interrupt('s');
      expect(h.server.requests.last.method, 'POST');
      expect(h.server.requests.last.path, 'sessions/s/cancel');
      expect(h.server.requests.last.body, isNull);
      await rec.until((s) => s.summary.status == AgentThreadStatus.idle);

      await h.backend.setMode('s', 'full-access');
      expect(h.server.requests.last.body, {'mode': 'full-access'});
      await h.backend.endSession('s');
      expect(h.server.requests.last.method, 'DELETE');
      expect(h.server.requests.last.path, 'sessions/s');
    });

    test('reconnects after a drop and replays from since', () async {
      final h = await _Harness.start();
      h.server.addSession({'id': 's', 'status': 'running'});
      h.server.putItem('s', {
        'id': 'u1',
        'kind': 'user',
        'text': 'go',
        'at': h.server.now(),
      });
      h.server.putItem('s', {
        'id': 'a1',
        'kind': 'assistant',
        'markdown': 'Work',
        'streaming': true,
        'at': h.server.now(),
      });
      final list = _Recorder(h.backend.threads());
      final rec = _Recorder(h.backend.watchThread('s'));
      await rec.until((s) => s.items.length == 2);
      await list.until((l) => l.length == 1);
      await _waitFor(() => h.server.openSockets == 2);
      final seqBefore = h.server.sessions['s']!.seq;
      final upgradesBefore = h.server.upgrades.length;

      await h.server.dropSockets();
      // Changes while the client is away.
      h.server.putItem('s', {
        'id': 'a1',
        'kind': 'assistant',
        'markdown': 'Work done',
        'streaming': false,
        'at': h.server.now(),
      });
      h.server.putItem('s', {
        'id': 'n1',
        'kind': 'notice',
        'text': 'Turn complete',
        'error': false,
        'at': h.server.now(),
      });
      h.server.addSession({'id': 't', 'status': 'idle'});

      final s = await rec.until((s) => s.items.length == 3);
      expect(s.items.map((i) => i.id), ['u1', 'a1', 'n1']);
      expect(_item<AgentAssistantMessage>(s, 'a1').markdown, 'Work done');
      // The list reseeds over HTTP after reconnecting.
      await list.until((l) => l.length == 2);

      final again = h.server.upgrades.sublist(upgradesBefore);
      final threadUpgrade = again.firstWhere(
        (u) => u.queryParameters['session'] == 's',
      );
      expect(threadUpgrade.queryParameters['since'], '$seqBefore');
      expect(rec.errors, isEmpty);
      expect(list.errors, isEmpty);

      // Live events still flow on the new socket.
      h.server.putItem('s', {
        'id': 'u2',
        'kind': 'user',
        'text': 'next',
        'at': h.server.now(),
      });
      await rec.until((s) => s.items.length == 4);
    });

    test(
      'a long thread opens with its latest messages and pages back',
      () async {
        final h = await _Harness.start();
        h.server.addSession({'id': 's', 'status': 'idle'});
        for (var i = 1; i <= 130; i++) {
          h.server.putItem('s', {
            'id': 'm$i',
            'kind': 'user',
            'text': 'message $i',
            'at': h.server.now(),
          });
        }
        final rec = _Recorder(h.backend.watchThread('s'));
        final first = await rec.until((s) => s.items.isNotEmpty);
        expect(first.items.length, kAcpOpenTail);
        expect(first.items.first.id, 'm71');
        expect(first.earlierCount, 70);
        expect(h.server.upgrades.last.queryParameters['tail'], '$kAcpOpenTail');

        await h.backend.loadEarlier('s');
        final second = await rec.until((s) => s.items.length > kAcpOpenTail);
        expect(second.items.length, kAcpOpenTail + kAcpPageSize);
        expect(second.items.first.id, 'm21');
        expect(second.items.last.id, 'm130');
        expect(second.earlierCount, 20);

        await h.backend.loadEarlier('s');
        final third = await rec.until((s) => s.earlierCount == 0);
        expect(third.items.length, 130);
        expect(third.items.map((i) => i.id).toList(), [
          for (var i = 1; i <= 130; i++) 'm$i',
        ]);
        // Nothing older is left, so no further request goes out.
        final before = h.server.requests.length;
        await h.backend.loadEarlier('s');
        expect(h.server.requests.length, before);
      },
    );

    test('muting a thread tells the host and shows in its summary', () async {
      final h = await _Harness.start();
      h.server.addSession({'id': 's', 'status': 'idle'});
      final rec = _Recorder(h.backend.watchThread('s'));
      final list = _Recorder(h.backend.threads());
      await rec.until((s) => !s.summary.muted);
      await h.backend.setMuted('s', true);
      final mutes = h.server.requests.where((r) => r.path == 'sessions/s/mute');
      expect(mutes.single.body, {'muted': true});
      await rec.until((s) => s.summary.muted);
      await list.until((l) => l.any((t) => t.muted));
      await h.backend.setMuted('s', false);
      await _waitFor(() => !rec.values.last.summary.muted);
    });

    test(
      'streams stop while the app is out of sight and resume from since',
      () async {
        final h = await _Harness.start();
        h.server.addSession({'id': 's', 'status': 'idle'});
        h.server.putItem('s', {
          'id': 'u1',
          'kind': 'user',
          'text': 'go',
          'at': h.server.now(),
        });
        final list = _Recorder(h.backend.threads());
        final rec = _Recorder(h.backend.watchThread('s'));
        await rec.until((s) => s.items.length == 1);
        await list.until((l) => l.length == 1);
        await _waitFor(() => h.server.openSockets == 2);
        final seq = h.server.sessions['s']!.seq;

        h.backend.setActive(false);
        await _waitFor(() => h.server.openSockets == 0);
        // Nothing is sent to a device that is not looking; the host keeps working.
        h.server.putItem('s', {
          'id': 'a1',
          'kind': 'assistant',
          'markdown': 'Done',
          'streaming': false,
          'at': h.server.now(),
        });
        await Future<void>.delayed(const Duration(milliseconds: 300));
        expect(h.server.openSockets, 0);
        expect(rec.values.last.items.length, 1);

        final upgrades = h.server.upgrades.length;
        h.backend.setActive(true);
        final caught = await rec.until((s) => s.items.length == 2);
        expect(caught.items.last.id, 'a1');
        expect(
          h.server.upgrades
              .sublist(upgrades)
              .firstWhere((u) => u.queryParameters['session'] == 's')
              .queryParameters['since'],
          '$seq',
        );
        expect(rec.errors, isEmpty);
      },
    );

    test('unknown kinds, types and fields are tolerated', () async {
      final h = await _Harness.start();
      h.server.addSession({
        'id': 's',
        'status': 'idle',
        'brandNew': [1, 2],
      });
      final rec = _Recorder(h.backend.watchThread('s'));
      await rec.until((s) => s.summary.id == 's');
      h.server.putItem('s', {
        'id': 'h1',
        'kind': 'hologram',
        'text': 'A newer item kind',
        'at': h.server.now(),
      });
      h.server.putItem('s', {'id': 'h2', 'kind': 'hologram', 'blob': 42});
      h.server.sendRaw('s', {
        'type': 'item',
        'item': {'kind': 'user', 'text': 'no id'},
      });
      h.server.sendRaw('s', {'type': 'telemetry', 'seq': 999, 'x': 1});
      h.server.sendRaw('s', {'type': 'ping'});
      h.server.putItem('s', {
        'id': 'u1',
        'kind': 'user',
        'text': 'still works',
        'at': 'not a time',
        'extra': {'nested': true},
      });
      final s = await rec.until((s) => s.items.any((i) => i.id == 'u1'));
      expect(s.items.map((i) => i.id), ['h1', 'u1']);
      expect(_item<AgentNotice>(s, 'h1').text, 'A newer item kind');
      expect(_item<AgentUserMessage>(s, 'u1').at, isNull);
      expect(rec.errors, isEmpty);
    });

    test('watching an unknown session reports the host error once', () async {
      final h = await _Harness.start();
      final rec = _Recorder(h.backend.watchThread('missing'));
      final e = await rec.error();
      expect(e, isA<AcpApiException>().having((e) => e.statusCode, 's', 404));
      await Future<void>.delayed(const Duration(milliseconds: 400));
      expect(rec.errors, hasLength(1)); // permanent: no retry loop
    });

    test(
      'answerQuestions and dismissQuestions are unsupported over ACP',
      () async {
        final h = await _Harness.start();
        await expectLater(
          h.backend.answerQuestions('s', 'r', const {'q': 'a'}),
          throwsA(
            isA<UnsupportedError>().having(
              (e) => e.message,
              'message',
              contains('do not ask structured questions'),
            ),
          ),
        );
        await expectLater(
          h.backend.dismissQuestions('s', 'r'),
          throwsA(isA<UnsupportedError>()),
        );
        expect(h.server.requests, isEmpty);
      },
    );

    test('close ends streams and sockets', () async {
      final h = await _Harness.start();
      h.server.addSession({'id': 's'});
      final done = Completer<void>();
      h.backend.watchThread('s').listen((_) {}, onDone: done.complete);
      await _waitFor(() => h.server.openSockets == 1);
      await h.backend.close();
      await done.future.timeout(_timeout);
      await _waitFor(() => h.server.openSockets == 0);
      await expectLater(h.backend.providers(), throwsA(isA<StateError>()));
    });
  });

  group('AcpBackend setup', () {
    test(
      'reads setup, switches agents and providers, retries installs',
      () async {
        final h = await _Harness.start();
        h.server.setup = {
          'enabled': false,
          'os': 'android',
          'terminalReady': false,
          'providers': [
            {
              'id': 'qwen',
              'label': 'Qwen Code',
              'enabled': false,
              'installed': false,
              'installable': true,
              'note': 'Covey sets up its terminal first',
            },
            {
              'id': 'claude',
              'label': 'Claude',
              'enabled': false,
              'installed': false,
              'installable': false,
              'note': 'Claude Code has no Android build yet',
            },
            {
              'id': 'codex',
              'label': 'Codex',
              'installed': false,
              'installable': true,
              'job': {'state': 'failed', 'error': 'npm failed', 'log': 'boom'},
            },
          ],
        };
        final s = await h.backend.setup();
        expect(s.enabled, isFalse);
        expect(s.os, 'android');
        expect(s.terminalReady, isFalse);
        expect(s.providers.map((p) => p.id), ['qwen', 'claude', 'codex']);
        expect(s.providers[1].installable, isFalse);
        expect(s.providers[1].note, contains('no Android build'));
        expect(s.providers[2].job!.failed, isTrue);
        expect(s.providers[2].job!.log, 'boom');
        expect(s.installing, isFalse);

        final on = await h.backend.updateSetup(
          enabled: true,
          providers: {'qwen': true},
        );
        final put = h.server.requests.lastWhere((r) => r.method == 'PUT');
        expect(put.path, 'setup');
        expect(put.body, {
          'enabled': true,
          'providers': {'qwen': true},
        });
        expect(on.enabled, isTrue);
        expect(on.installing, isTrue);
        expect(on.providers.first.job!.step, 'Install qwen');

        await h.backend.updateSetup(enabled: false);
        expect(h.server.requests.lastWhere((r) => r.method == 'PUT').body, {
          'enabled': false,
        });

        final retry = await h.backend.install('codex');
        expect(h.server.requests.last.path, 'setup/providers/codex/install');
        expect(retry.providers.last.job!.active, isTrue);
      },
    );

    test(
      'providers carry their switch; hosts without one read as on',
      () async {
        final h = await _Harness.start();
        h.server.providers = [
          {
            'id': 'qwen',
            'label': 'Qwen',
            'installed': true,
            'ready': true,
            'enabled': false,
          },
          {'id': 'codex', 'label': 'Codex', 'installed': true, 'ready': true},
        ];
        final ps = await h.backend.providers(refresh: true);
        expect(ps.map((p) => p.enabled), [false, true]);
      },
    );
  });

  group('CoveyAgentsDirectory', () {
    test(
      'lists hosts from `agents hosts`, local ACP first, T3 twins labelled',
      () async {
        final core = _HostsCore({
          'hosts': [
            {
              'device': 'laptop',
              'name': 'Laptop',
              'backend': 't3',
              'available': true,
              'detail': 'T3 0.1.13',
            },
            {
              'device': 'laptop',
              'name': 'Laptop',
              'backend': 'acp',
              'available': true,
            },
            {'device': 'desk', 'name': 'Desk', 'backend': 't3'},
            {
              'device': 'local',
              'name': 'This device',
              'backend': 'acp',
              'available': true,
              'futureField': 1,
            },
          ],
        });
        final dir = CoveyAgentsDirectory(core);
        final hosts = await dir.hosts();
        expect(core.calls, [
          ['t3', 'gateway'],
          ['agents', 'hosts'],
        ]);
        expect(hosts.map((h) => '${h.key}|${h.name}|${h.backend}'), [
          'local|This device|acp',
          'laptop@t3|Laptop · T3|t3',
          'laptop|Laptop|acp',
          'desk@t3|Desk|t3',
        ]);
        expect(hosts[1].detail, 'T3 0.1.13');
        expect(hosts.last.available, isFalse);

        final acp = dir.open(hosts.first);
        final t3 = dir.open(hosts[1]);
        addTearDown(acp.close);
        addTearDown(t3.close);
        expect(acp, isA<AcpBackend>());
        expect(
          (acp as AcpBackend).apiUri.toString(),
          'http://127.0.0.1:4100/d/local/agents/v1/',
        );
        expect(acp.headers, {'X-Covey-Gateway': 'tok'});
        expect(t3, isA<T3Backend>());
        expect((t3 as T3Backend).baseUri.path, '/d/laptop/');
      },
    );

    test('falls back to `t3 hosts` on an older core', () async {
      final core = _HostsCore(
        null,
        t3: {
          'hosts': [
            {
              'device': 'local',
              'name': 'Phone (this device)',
              'available': true,
            },
            {'device': 'pc', 'name': 'PC'},
          ],
        },
      );
      final dir = CoveyAgentsDirectory(core);
      final hosts = await dir.hosts();
      expect(core.calls.last, ['t3', 'hosts']);
      expect(hosts.map((h) => '${h.key}|${h.name}|${h.backend}'), [
        'local@t3|Phone (this device)|t3',
        'pc@t3|PC|t3',
      ]);
      final b = dir.open(hosts.first);
      addTearDown(b.close);
      expect(b, isA<T3Backend>());
    });
  });
}

class _HostsCore implements CoreBridge {
  _HostsCore(this.agents, {this.t3});
  final Map<String, Object?>? agents;
  final Map<String, Object?>? t3;
  final calls = <List<String>>[];

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    calls.add(arguments);
    switch (arguments.join(' ')) {
      case 't3 gateway':
        return {'url': 'http://127.0.0.1:4100', 'token': 'tok'};
      case 'agents hosts':
        if (agents == null) throw Exception('unknown command "agents"');
        return agents;
      case 't3 hosts':
        return t3 ?? {'hosts': []};
    }
    throw Exception('unexpected ${arguments.join(' ')}');
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}
