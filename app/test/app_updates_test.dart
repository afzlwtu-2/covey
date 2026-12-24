import 'dart:async';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/app_updates.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  testWidgets('GitHub APK download requires confirmation and reports failure', (
    tester,
  ) async {
    final messenger = tester.binding.defaultBinaryMessenger;
    final requestedVersions = <String>[];
    messenger.setMockMethodCallHandler(LocalCore.channel, (call) async {
      switch (call.method) {
        case 'checkAppUpdate':
          return {'version': '1.10.0', 'bytes': 70 * 1024 * 1024};
        case 'downloadAppUpdate':
          requestedVersions.add(call.arguments['version'] as String);
          throw PlatformException(
            code: 'update_install_failed',
            message: 'The downloaded APK failed XXH64 verification.',
          );
        default:
          return null;
      }
    });
    addTearDown(
      () => messenger.setMockMethodCallHandler(LocalCore.channel, null),
    );

    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () => AppUpdates.check(context, manual: true),
              child: const Text('Check'),
            ),
          ),
        ),
      ),
    );

    await tester.tap(find.text('Check'));
    await tester.pumpAndSettle();
    expect(find.text('Covey 1.10.0 is available'), findsOneWidget);
    expect(requestedVersions, isEmpty);
    await tester.tap(find.text('Later'));
    await tester.pumpAndSettle();
    expect(requestedVersions, isEmpty);

    await tester.tap(find.text('Check'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Download and install'));
    await tester.pumpAndSettle();
    expect(requestedVersions, ['1.10.0']);
    expect(
      find.text('The downloaded APK failed XXH64 verification.'),
      findsOneWidget,
    );
    await tester.tap(find.text('Close'));
    await tester.pumpAndSettle();
  });

  test('when coming back to Covey checks again', () {
    final now = DateTime(2026, 12, 24, 12);
    DateTime ago(Duration d) => now.subtract(d);
    const h = Duration(hours: 1), m = Duration(minutes: 1);
    expect(AppUpdates.due(now, answered: ago(h * 5), asked: ago(h * 5)), false);
    expect(AppUpdates.due(now, answered: ago(h * 6), asked: ago(h * 6)), true);
    // Offline at the start: asked, never answered.
    expect(AppUpdates.due(now, asked: ago(m * 9)), false);
    expect(AppUpdates.due(now, asked: ago(m * 10)), true);
    expect(AppUpdates.due(now), false, reason: 'the launch check comes first');
  });

  testWidgets('a release is offered hours after the start, and once', (
    tester,
  ) async {
    AppUpdates.reset();
    var latest = '';
    var asked = 0;
    final messenger = tester.binding.defaultBinaryMessenger;
    messenger.setMockMethodCallHandler(LocalCore.channel, (call) async {
      if (call.method != 'checkAppUpdate') return null;
      asked++;
      return latest.isEmpty ? null : {'version': latest, 'bytes': 1024};
    });
    addTearDown(
      () => messenger.setMockMethodCallHandler(LocalCore.channel, null),
    );
    late BuildContext context;
    await tester.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (c) {
            context = c;
            return const SizedBox();
          },
        ),
      ),
    );
    Future<void> resume() async {
      unawaited(AppUpdates.checkOnResume(context, null));
      await tester.pumpAndSettle();
    }

    await AppUpdates.check(context);
    latest = '1.10.0';
    await resume();
    expect(asked, 1);
    AppUpdates.age(const Duration(hours: 7));
    await resume();
    expect(find.text('Covey 1.10.0 is available'), findsOneWidget);
    await tester.tap(find.text('Later'));
    await tester.pumpAndSettle();
    AppUpdates.age(const Duration(hours: 7));
    await resume();
    expect(asked, 3);
    expect(find.byType(AlertDialog), findsNothing);
    latest = '1.11.0';
    AppUpdates.age(const Duration(hours: 7));
    await resume();
    expect(find.text('Covey 1.11.0 is available'), findsOneWidget);
    await tester.tap(find.text('Later'));
    await tester.pumpAndSettle();
  });
}
