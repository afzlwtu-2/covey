// Tests that a picked profile gets the models its own sign-in offers: never another profile's, also when they arrive late, and in New chat as well as in a running chat's sign-ins.
import 'dart:async';

import 'package:covey/features/chat/agent_tiles.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_controls.dart';
import 'package:covey/features/chat/chat_new.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

const _free = {
  'models': [
    {
      'id': 'luna',
      'name': 'Luna',
      'efforts': ['low', 'high'],
    },
  ],
  'model': 'luna',
};
const _plus = {
  'models': [
    {
      'id': 'astra',
      'name': 'Astra',
      'efforts': ['high', 'max'],
    },
    {
      'id': 'luna',
      'name': 'Luna',
      'efforts': ['low', 'high'],
    },
  ],
  'model': 'astra',
};

const _codex = {'provider': 'codex', 'account': '', 'name': 'Codex'};
const _hrm = {'provider': 'codex', 'account': 'hrm', 'name': 'Codex · hrm'};

class _Client extends ChatClient {
  _Client() : super('/nonexistent/chat.sock');
  final plus = Completer<Map<String, dynamic>>();
  final asked = <String>[];
  Map? created;

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    switch ('$method $path') {
      case 'GET ':
        return {
          'home': '/home/u',
          'providers': [
            {'id': 'codex', 'name': 'Codex', 'available': true},
          ],
          'accounts': [_codex, _hrm],
          'known_models': {'codex': _free},
          'last_choices': {
            'codex': {'model': 'luna', 'effort': 'low'},
          },
          'last_profile': {'provider': 'codex', 'account': 'hrm'},
          'modes': <String, dynamic>{},
          'recent': <String>[],
        };
      case 'GET /models':
        asked.add('${query!['provider']}/${query['account']}');
        return query['account'] == 'hrm'
            ? plus.future
            : Map<String, dynamic>.from(_free);
      case 'POST /sessions':
        created = body as Map;
        return {'id': 'c1'};
    }
    return <String, dynamic>{};
  }
}

void main() {
  test('a model of another profile is not taken over', () {
    ({String model, String effort}) pick(Map known, Map last, [Map t = _hrm]) =>
        resolveExplicitModelAndEffort(t, knownModels: known, lastChoices: last);
    const last = {
      'codex': {'model': 'gone', 'effort': 'low'},
    };
    final both = {'codex': _free, 'codex/hrm': _plus};
    expect(pick(both, last), (model: 'astra', effort: 'high'));
    // Its own last choice counts while it is offered.
    expect(
      pick(both, {
        'codex/hrm': {'model': 'luna', 'effort': 'low'},
      }),
      (model: 'luna', effort: 'low'),
    );
    expect(
      pick(both, {
        'codex/hrm': {'model': 'gone'},
      }).model,
      'astra',
    );
    // Claude Code takes full model names that its list leaves out.
    expect(
      pick(
        {'claude/a': _plus},
        {
          'claude/a': {'model': 'claude-opus-4-8'},
        },
        {'provider': 'claude', 'account': 'a'},
      ).model,
      'claude-opus-4-8',
    );
  });

  test('a list that arrives late replaces only what was not chosen', () async {
    final answer = Completer<Map<String, dynamic>>();
    var changes = 0;
    final lists = ModelLists(
      known: {'codex': _free},
      lastChoices: const {},
      choices: {},
      onChanged: () => changes++,
      read: (_, account) =>
          account == 'hrm' ? answer.future : Future.error('older Covey'),
    )..want([_codex, _hrm]);
    expect(lists.choices.keys, ['codex']);
    expect(lists.loading(_hrm), isTrue);
    expect(knownModelsForTarget(lists.lists, _hrm)['models'], isNull);
    answer.complete(Map<String, dynamic>.from(_plus));
    await lists.ready(_hrm);
    await lists.ready(_codex);
    expect(lists.choices['codex/hrm']!['model'], 'astra');
    expect(lists.choices['codex']!['model'], 'luna');
    expect(changes, 2);

    // The owner's own choice stays.
    final late_ = Completer<Map<String, dynamic>>();
    final mine = ModelLists(
      known: {'codex/hrm': _free},
      lastChoices: const {},
      choices: {},
      onChanged: () {},
      read: (_, _) => late_.future,
    )..want([_hrm]);
    expect(mine.choices['codex/hrm']!['model'], 'luna');
    mine.pick(_hrm, {'model': 'custom', 'effort': ''});
    late_.complete(Map<String, dynamic>.from(_plus));
    await mine.ready(_hrm);
    expect(mine.choices['codex/hrm']!['model'], 'custom');
  });

  Future<void> phone(WidgetTester tester, Widget child) async {
    tester.view.physicalSize = const Size(360, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(home: Scaffold(body: child)));
    for (var i = 0; i < 5; i++) {
      await tester.pump(const Duration(milliseconds: 60));
    }
  }

  testWidgets('New chat shows the paid profile its own models', (tester) async {
    final client = _Client();
    await phone(
      tester,
      NewChatSheet(
        cwd: '/home/afzl/covey',
        client: client,
        host: const ChatHost(null, 'This device'),
        hosts: const [ChatHost(null, 'This device')],
        quick: true,
      ),
    );
    expect(client.asked, ['codex/hrm']);
    expect(find.textContaining('Loading models'), findsOneWidget);
    expect(find.textContaining('Luna'), findsNothing);
    client.plus.complete(Map<String, dynamic>.from(_plus));
    await tester.pumpAndSettle();
    expect(find.textContaining('Astra · high'), findsOneWidget);
    final chip = find.byKey(const ValueKey('new-chat-model-codex-hrm'));
    await tester.ensureVisible(chip);
    await tester.tap(chip);
    await tester.pumpAndSettle();
    expect(find.text('Astra'), findsWidgets);
    expect(find.text('Luna'), findsWidgets);
    expect(tester.takeException(), isNull);
  });

  testWidgets('Switch waits for the models of the other profile', (
    tester,
  ) async {
    final plus = Completer<Map<String, dynamic>>();
    Map? result;
    await phone(
      tester,
      Builder(
        builder: (context) => TextButton(
          onPressed: () async => result = await showModalBottomSheet<Map>(
            context: context,
            isScrollControlled: true,
            builder: (_) => SigninsSheet(
              info: const {
                'provider': 'codex',
                'account': '',
                'model': 'luna',
                'effort': 'low',
              },
              targets: const [_codex, _hrm],
              knownModels: const {'codex': _free},
              readModels: (_, account) async => account == 'hrm'
                  ? await plus.future
                  : Map<String, dynamic>.from(_free),
            ),
          ),
          child: const Text('open'),
        ),
      ),
    );
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Switch').last);
    await tester.pump(const Duration(milliseconds: 100));
    expect(find.textContaining('Loading models'), findsOneWidget);
    expect(result, isNull);
    plus.complete(Map<String, dynamic>.from(_plus));
    await tester.pumpAndSettle();
    expect(result!['switch'], {
      'provider': 'codex',
      'account': 'hrm',
      'model': 'astra',
      'effort': 'high',
    });
    expect(tester.takeException(), isNull);
  });
}
