// Export agents and Import agents at phone width: what is asked, what is sent, plain errors and the result.
import 'dart:io';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/accounts_screen.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  _Core(this.home);
  final String home;

  @override
  Future<dynamic> localFiles(String op, Map<String, dynamic> args) async =>
      op == 'roots'
      ? [
          {
            'id': 'home',
            'name': 'Home',
            'available': true,
            'native_path': home,
          },
        ]
      : {
          'entries': [
            {
              'name': 'mine.coveyagents',
              'path': 'mine.coveyagents',
              'kind': 'file',
            },
          ],
        };
}

class _Client extends ChatClient {
  _Client({this.store = true}) : super('/nonexistent/chat.sock');
  final bool store;
  final sent = <String, Map>{};
  int overviews = 0;
  Object Function(String path, Map body)? reply;

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (path == '/hub/store') return {'exists': store};
    if (path.startsWith('/agents/')) {
      expect(host, isNull);
      sent[path] = body! as Map;
      final a = reply!(path, body as Map);
      if (a is ChatError) throw a;
      return a;
    }
    if (path == '/accounts') overviews++;
    return <String, dynamic>{};
  }
}

Future<void> _open(WidgetTester tester, _Client client, String home) async {
  tester.view.physicalSize = const Size(360, 780);
  tester.view.devicePixelRatio = 1.0;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: AccountsScreen(
          client: client,
          host: null,
          hostName: 'This device',
          embedded: true,
          core: _Core(home),
        ),
      ),
    ),
  );
  await tester.pump(const Duration(seconds: 1));
}

Future<void> _tap(WidgetTester tester, String key) async {
  await tester.tap(find.byKey(ValueKey(key)));
  await tester.pump();
  await tester.pump(const Duration(milliseconds: 600));
}

Future<void> _type(WidgetTester tester, String key, String text) =>
    tester.enterText(find.byKey(ValueKey(key)), text);

void main() {
  late Directory home;
  setUp(() {
    home = Directory.systemTemp.createTempSync('covey-transfer-');
    File('${home.path}/mine.coveyagents').writeAsStringSync('x');
  });
  tearDown(() => home.deleteSync(recursive: true));

  testWidgets('export asks for a passphrase and the PIN, then shows the file', (
    tester,
  ) async {
    final client = _Client()
      ..reply = (_, body) => body['pin'] == '1234'
          ? {
              'path': '${home.path}/covey-agents.coveyagents',
              'seats': ['codex/work'],
              'skipped': ['agy/play: it is signed out'],
              'credentials': 3,
            }
          : ChatError('wrong_pin', 'wrong PIN');
    await _open(tester, client, home.path);
    await _tap(tester, 'agents-overflow');
    await _tap(tester, 'agents-export');

    await _type(tester, 'transfer-pass', 'correct horse');
    await _type(tester, 'transfer-again', 'other horse');
    await _tap(tester, 'transfer-go');
    expect(find.text('The passphrases do not match.'), findsOneWidget);
    expect(client.sent, isEmpty);

    await _type(tester, 'transfer-again', 'correct horse');
    await _type(tester, 'transfer-pin', '9999');
    await _tap(tester, 'transfer-go');
    await _tap(tester, 'local-path-picker-confirm');
    expect(find.text('Wrong PIN'), findsOneWidget);

    await _type(tester, 'transfer-pin', '1234');
    await _tap(tester, 'transfer-go');
    await _tap(tester, 'local-path-picker-confirm');
    expect(client.sent['/agents/export'], {
      'folder': home.path,
      'passphrase': 'correct horse',
      'pin': '1234',
      'secrets': true,
    });
    expect(find.text('Agents exported'), findsOneWidget);
    expect(find.text('Codex · work'), findsOneWidget);
    expect(find.text('3 credentials'), findsOneWidget);
    expect(find.textContaining('it is signed out'), findsOneWidget);
    expect(tester.takeException(), isNull);
    await _tap(tester, 'transfer-done');
  });

  testWidgets('without a credential store there is no PIN to ask for', (
    tester,
  ) async {
    final client = _Client(store: false);
    await _open(tester, client, home.path);
    await _tap(tester, 'agents-overflow');
    await _tap(tester, 'agents-export');
    expect(find.byKey(const ValueKey('transfer-pin')), findsNothing);
    expect(find.byKey(const ValueKey('transfer-credentials')), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('import adds a file and says what still needs a PIN', (
    tester,
  ) async {
    final client = _Client()
      ..reply = (_, body) => body['passphrase'] == 'correct horse'
          ? {
              'seats': ['codex/work'],
              'skipped': ['claude/me: it is here already'],
              'credentials': 0,
              'needs_store': true,
            }
          : ChatError(
              'bad_request',
              'wrong passphrase, or the file is damaged',
            );
    await _open(tester, client, home.path);
    final before = client.overviews;
    await _tap(tester, 'agents-overflow');
    await _tap(tester, 'agents-import');
    await tester.tap(find.text('mine.coveyagents'));
    await tester.pump();
    await _tap(tester, 'local-path-picker-confirm');

    await _type(tester, 'transfer-pass', 'nope');
    await _tap(tester, 'transfer-go');
    expect(find.textContaining('wrong passphrase'), findsOneWidget);
    await _type(tester, 'transfer-pass', 'correct horse');
    await _tap(tester, 'transfer-go');
    expect(client.sent['/agents/import'], {
      'path': '${home.path}/mine.coveyagents',
      'passphrase': 'correct horse',
    });
    expect(find.text('Agents imported'), findsOneWidget);
    expect(find.textContaining('has no PIN yet'), findsOneWidget);
    expect(find.text('Claude Code · me: it is here already'), findsOneWidget);
    expect(tester.takeException(), isNull);
    await _tap(tester, 'transfer-done');
    expect(client.overviews, greaterThan(before));
  });
}
