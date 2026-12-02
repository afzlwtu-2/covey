// T3Backend against a live T3 server. Skipped unless configured:
// - direct:  T3_TEST_URL=http://127.0.0.1:47731  T3_TEST_TOKEN_FILE=<bearer token file>
// - gateway: T3_GATEWAY_URL=http://127.0.0.1:PORT/  T3_GATEWAY_TOKEN_FILE=<gateway token file>
//   (uses <url>d/local/ with X-Covey-Gateway; the gateway adds the bearer itself)
// Read-only: no thread is started and nothing is written on the host.

import 'dart:io';

import 'package:devicebridge/features/agents/agents_backend.dart';
import 'package:devicebridge/features/agents/t3/t3_backend.dart';
import 'package:flutter_test/flutter_test.dart';

String? _env(String k) {
  final v = Platform.environment[k];
  return v == null || v.isEmpty ? null : v;
}

String _readToken(String path) => File(path).readAsStringSync().trim();

void main() {
  final modes = <String, T3Backend Function()>{};
  final directUrl = _env('T3_TEST_URL');
  final directToken = _env('T3_TEST_TOKEN_FILE');
  if (directUrl != null && directToken != null) {
    modes['direct'] = () => T3Backend(
      baseUri: Uri.parse(directUrl),
      headers: {'Authorization': 'Bearer ${_readToken(directToken)}'},
    );
  }
  final gatewayUrl = _env('T3_GATEWAY_URL');
  final gatewayToken = _env('T3_GATEWAY_TOKEN_FILE');
  if (gatewayUrl != null && gatewayToken != null) {
    final base = Uri.parse(
      gatewayUrl.endsWith('/') ? gatewayUrl : '$gatewayUrl/',
    );
    modes['gateway'] = () => T3Backend(
      baseUri: base.resolve('d/local/'),
      headers: {'X-Covey-Gateway': _readToken(gatewayToken)},
    );
  }

  if (modes.isEmpty) {
    test(
      'live T3 server',
      () {},
      skip: 'set T3_TEST_URL + T3_TEST_TOKEN_FILE or T3_GATEWAY_URL + T3_GATEWAY_TOKEN_FILE',
    );
    return;
  }

  for (final entry in modes.entries) {
    test(
      'live T3 (${entry.key}): connect, providers, projects, listDirectories, threads',
      () async {
        final backend = entry.value();
        addTearDown(backend.close);
        await backend.connect();
        expect(
          backend.descriptor?['orchestrationProtocolVersion'],
          t3OrchestrationProtocolVersion,
        );

        final providers = await backend.providers();
        expect(providers, isNotEmpty);
        for (final p in providers) {
          expect(p.id, isNotEmpty);
          if (p.ready) expect(p.models, isNotEmpty);
        }

        final projects = await backend.projects();
        for (final p in projects) {
          expect(p.path, startsWith('/'));
        }

        final home = await backend.listDirectories(null);
        expect(home.path, startsWith('/'));
        final tmp = await backend.listDirectories('/tmp');
        expect(tmp.path, '/tmp');

        final threads = await backend.threads().first.timeout(
          const Duration(seconds: 20),
        );
        for (final t in threads) {
          expect(t.id, isNotEmpty);
        }
        if (threads.isNotEmpty) {
          final state = await backend
              .watchThread(threads.first.id)
              .first
              .timeout(const Duration(seconds: 20));
          expect(state.summary.id, threads.first.id);
          expect(state.items, isA<List<AgentItem>>());
        }
      },
      timeout: const Timeout(Duration(seconds: 90)),
    );
  }
}
