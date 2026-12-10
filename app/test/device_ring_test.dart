// Tests Find a device: the Home sheet lists paired devices only and runs `covey ring PEER MODE`, and the device page's Find menu offers every mode.
import 'package:covey/core/bridge.dart';
import 'package:covey/features/device_ring.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core implements CoreBridge {
  final calls = <List<String>>[];
  Object? error;

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    calls.add(arguments);
    if (error != null) throw error!;
    return {'status': 'delivered'};
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  testWidgets('Home sheet rings paired devices and shows the result', (
    tester,
  ) async {
    final core = _Core();
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () => showRingDevicesSheet(context, core, [
                {'id': 'aa', 'name': 'POCO', 'status': 'paired'},
                {'id': 'bb', 'name': 'Old', 'status': 'revoked'},
              ]),
              child: const Text('open'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    expect(find.text('POCO'), findsOneWidget);
    expect(find.text('Old'), findsNothing);
    await tester.tap(find.byKey(const ValueKey('ring-device-aa-vibrate')));
    await tester.pumpAndSettle();
    expect(core.calls.last, ['ring', 'aa', 'vibrate']);
    expect(find.text('POCO is vibrating.'), findsOneWidget);
    core.error = Exception(
      '{"code":"command_failed","message":"cannot reach the device"}',
    );
    await tester.tap(find.byKey(const ValueKey('ring-device-aa-ring')));
    await tester.pumpAndSettle();
    expect(core.calls.last, ['ring', 'aa', 'ring']);
    expect(
      find.text('Could not reach POCO: cannot reach the device'),
      findsOneWidget,
    );
  });

  testWidgets('Find menu offers every mode and sends the chosen one', (
    tester,
  ) async {
    final core = _Core();
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Center(
            child: DeviceRingButton(core: core, peerId: 'aa', name: 'POCO'),
          ),
        ),
      ),
    );
    await tester.tap(find.byKey(const ValueKey('device-ring')));
    await tester.pumpAndSettle();
    for (final mode in RingMode.values) {
      expect(find.byKey(ValueKey('device-ring-${mode.arg}')), findsOneWidget);
    }
    await tester.tap(find.byKey(const ValueKey('device-ring-stop')));
    await tester.pumpAndSettle();
    expect(core.calls.single, ['ring', 'aa', 'stop']);
    expect(find.text('POCO stopped ringing.'), findsOneWidget);
  });
}
