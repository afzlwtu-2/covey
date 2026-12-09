// Tests the Agents tab: one-tap subscription, pause and stop, agent status, answering a choice or with text, and a refusal without the terminal grant.
import 'dart:convert';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/agents_tab.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  final calls = <String>[];
  final inputs = <Map<String, dynamic>>[];
  String subscription = 'off';
  bool granted = true;

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    calls.add(arguments.join(' '));
    if (input != null) {
      inputs.add(Map<String, dynamic>.from(jsonDecode(input) as Map));
    }
    switch (arguments) {
      case ['agents']:
        return {
          'following': [
            if (subscription != 'off')
              {'peer': 'laptop', 'name': 'laptop', 'state': subscription},
          ],
        };
      case ['agents', 'subscribe', _, final to]:
        if (!granted) {
          throw Exception(
            '{"code":"ssh_approval_required","message":"Turn on Terminal and commands for this device on the other one first."}',
          );
        }
        subscription = to;
        return {
          'subscription': to,
          if (to == 'on')
            'hooks': {
              'claude': {'ready': true, 'changed': true},
              'codex': {'ready': false, 'missing': true},
            },
        };
      case ['agents', 'status', _]:
        return {
          'subscription': subscription,
          'agents': [
            {
              'key': 't1-3',
              'source': 'claude',
              'status': 'waiting',
              'cwd': '/home/u/covey',
              'tmux_session': 'work',
              'tmux_window': '1',
              'prompt': 'Do you want to proceed?',
              'options': [
                {'key': '1', 'label': 'Yes'},
                {'key': '2', 'label': 'No'},
              ],
              'at': DateTime.now().millisecondsSinceEpoch,
            },
            {
              'key': 't1-4',
              'source': 'codex',
              'status': 'working',
              'cwd': '/home/u/lib',
              'at': DateTime.now().millisecondsSinceEpoch,
            },
          ],
        };
      case ['agents', 'answer', _, '-']:
        return {'status': 'sent'};
    }
    return {};
  }
}

Future<_Core> _pump(WidgetTester tester, {bool granted = true}) async {
  final core = _Core()..granted = granted;
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: AgentsTab(
          core: core,
          selfId: 'phone',
          pollEvery: const Duration(hours: 1),
          peers: const [
            {'id': 'phone', 'name': 'phone', 'status': 'paired'},
            {'id': 'laptop', 'name': 'laptop', 'status': 'paired'},
            {'id': 'old', 'name': 'old', 'status': 'revoked'},
          ],
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
  return core;
}

void main() {
  testWidgets('One tap subscribes, shows the agents and answers them', (
    tester,
  ) async {
    final core = await _pump(tester);
    expect(find.byKey(const ValueKey('agents-peer-phone')), findsNothing);
    expect(find.byKey(const ValueKey('agents-peer-old')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('agents-subscribe-laptop')));
    await tester.pumpAndSettle();
    expect(core.calls, contains('agents subscribe laptop on'));
    expect(find.text('Alerts on · 1 waiting · 1 working'), findsOneWidget);
    expect(find.text('Claude Code · covey'), findsOneWidget);
    expect(find.text('Do you want to proceed?'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('agents-option-t1-3-1')));
    await tester.pumpAndSettle();
    expect(core.inputs.last, {'agent': 't1-3', 'option': '1'});

    await tester.enterText(
      find.byKey(const ValueKey('agents-reply-t1-3')),
      'use make clean',
    );
    await tester.tap(find.byKey(const ValueKey('agents-send-t1-3')));
    await tester.pumpAndSettle();
    expect(core.inputs.last, {'agent': 't1-3', 'text': 'use make clean'});

    await tester.tap(find.byKey(const ValueKey('agents-escape-t1-3')));
    await tester.pumpAndSettle();
    expect(core.inputs.last, {'agent': 't1-3', 'key': 'escape'});

    // A working agent opens a reply box for the next prompt on tap.
    expect(find.byKey(const ValueKey('agents-reply-t1-4')), findsNothing);
    await tester.tap(find.text('Codex · lib'));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('agents-reply-t1-4')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('agents-pause-laptop')));
    await tester.pumpAndSettle();
    expect(core.calls, contains('agents subscribe laptop paused'));
    expect(find.textContaining('Paused'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('agents-resume-laptop')));
    await tester.pumpAndSettle();
    expect(core.subscription, 'on');

    await tester.tap(find.byKey(const ValueKey('agents-stop-laptop')));
    await tester.pumpAndSettle();
    expect(core.subscription, 'off');
    expect(
      find.byKey(const ValueKey('agents-subscribe-laptop')),
      findsOneWidget,
    );
    expect(find.text('Claude Code · covey'), findsNothing);
  });

  testWidgets('Without Terminal and commands the device says what to turn on', (
    tester,
  ) async {
    await _pump(tester, granted: false);
    await tester.tap(find.byKey(const ValueKey('agents-subscribe-laptop')));
    await tester.pumpAndSettle();
    expect(
      find.text(
        'Turn on Terminal and commands for this device on the other one first.',
      ),
      findsOneWidget,
    );
    expect(
      find.byKey(const ValueKey('agents-subscribe-laptop')),
      findsOneWidget,
    );
  });

  test('Core errors show their message, escaped quotes included', () {
    expect(
      agentErrorText(
        Exception(
          r'{"code":"command_failed","message":"cannot reach the device: Get \"https://covey.peer/v1/agents\": timeout"}',
        ),
      ),
      'cannot reach the device: Get "https://covey.peer/v1/agents": timeout',
    );
  });
}
