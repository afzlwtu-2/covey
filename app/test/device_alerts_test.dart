// Tests Alerts from devices: one-tap follow, pause, resume and stop, and a refusal without the terminal grant.
import 'package:covey/core/bridge.dart';
import 'package:covey/features/device_alerts.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  final calls = <String>[];
  String subscription = 'off';
  bool granted = true;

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
  testWidgets('Follow, pause, resume and stop a device', (tester) async {
    final core = await _pump(tester);
    expect(find.byKey(const ValueKey('alerts-peer-phone')), findsNothing);
    expect(find.byKey(const ValueKey('alerts-peer-old')), findsNothing);
    expect(find.text('Only chats started here'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('alerts-subscribe-laptop')));
    await tester.pumpAndSettle();
    expect(core.calls, contains('agents subscribe laptop on'));
    expect(find.text('Alerts on'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('alerts-pause-laptop')));
    await tester.pumpAndSettle();
    expect(find.text('Paused'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('alerts-resume-laptop')));
    await tester.pumpAndSettle();
    expect(find.text('Alerts on'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('alerts-stop-laptop')));
    await tester.pumpAndSettle();
    expect(core.calls.last, 'agents subscribe laptop off');
    expect(find.byKey(const ValueKey('alerts-subscribe-laptop')), findsOneWidget);
  });

  testWidgets('Without Terminal and commands the device says what to turn on', (
    tester,
  ) async {
    await _pump(tester, granted: false);
    await tester.tap(find.byKey(const ValueKey('alerts-subscribe-laptop')));
    await tester.pumpAndSettle();
    expect(
      find.text(
        'Turn on Terminal and commands for this device on the other one first.',
      ),
      findsOneWidget,
    );
    expect(find.byKey(const ValueKey('alerts-subscribe-laptop')), findsOneWidget);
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
