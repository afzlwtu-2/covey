// Tests Chats from devices: chats and alerts, chats only, started here and hidden (kept in the state folder), and a refusal without the terminal grant.
import 'dart:io';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/device_alerts.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  final calls = <String>[];
  String subscription = 'off';
  bool granted = true;
  final dir = Directory.systemTemp.createTempSync('covey-hidden-');

  @override
  String get stateDir => dir.path;

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    calls.add(arguments.join(' '));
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
        return {'subscription': to};
    }
    return {};
  }
}

Future<_Core> _pump(WidgetTester tester, {bool granted = true}) async {
  final core = _Core()..granted = granted;
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: DeviceAlertsScreen(
          core: core,
          selfId: 'phone',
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
  testWidgets('Chats and alerts, chats only, started here, hidden', (
    tester,
  ) async {
    final core = await _pump(tester);
    Finder chip(String c) => find.byKey(ValueKey('device-chats-laptop-$c'));
    bool selected(String c) => tester.widget<ChoiceChip>(chip(c)).selected;
    expect(find.byKey(const ValueKey('alerts-peer-phone')), findsNothing);
    expect(find.byKey(const ValueKey('alerts-peer-old')), findsNothing);
    expect(selected('started'), isTrue);
    await tester.tap(chip('alerts'));
    await tester.pumpAndSettle();
    expect(core.calls.last, 'agents subscribe laptop on');
    expect(selected('alerts'), isTrue);
    await tester.tap(chip('chats'));
    await tester.pumpAndSettle();
    expect(core.calls.last, 'agents subscribe laptop paused');
    expect(find.text('Every chat shows here, with no alerts'), findsOneWidget);
    // Hidden: no subscription, and the device is on the local hide list.
    await tester.tap(chip('hidden'));
    await tester.pumpAndSettle();
    expect(core.calls.last, 'agents subscribe laptop off');
    expect(selected('hidden'), isTrue);
    await tester.tap(chip('started'));
    await tester.pumpAndSettle();
    expect(selected('started'), isTrue);
    expect(core.calls.where((c) => c.contains('subscribe')), hasLength(3));
  });

  test('the hide list is kept in the state folder', () async {
    final core = _Core();
    expect(await readHiddenDevices(core), isEmpty);
    await writeHiddenDevices(core, {'vivo', 'laptop'});
    expect(await readHiddenDevices(core), {'laptop', 'vivo'});
    await writeHiddenDevices(core, {});
    expect(await readHiddenDevices(core), isEmpty);
  });

  testWidgets('Without Terminal and commands the device says what to turn on', (
    tester,
  ) async {
    await _pump(tester, granted: false);
    await tester.tap(find.byKey(const ValueKey('device-chats-laptop-alerts')));
    await tester.pumpAndSettle();
    expect(
      find.text(
        'Turn on Terminal and commands for this device on the other one first.',
      ),
      findsOneWidget,
    );
    expect(
      tester
          .widget<ChoiceChip>(
            find.byKey(const ValueKey('device-chats-laptop-started')),
          )
          .selected,
      isTrue,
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
