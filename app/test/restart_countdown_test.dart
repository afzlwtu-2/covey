// Tests the pausable restart countdown dialog (timeout slider, pause/resume, cancel, restart now, 360 dp layout) and the restart-pending.json watcher.
import 'dart:convert';
import 'dart:io';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/restart_countdown.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _StubCore implements CoreBridge {
  @override
  dynamic noSuchMethod(Invocation invocation) => null;
}

void main() {
  testWidgets('countdown ticks to zero and calls onRestart', (tester) async {
    var restarted = 0;
    await tester.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) => TextButton(
            onPressed: () => showRestartCountdown(
              context,
              title: 'Covey 0.3.22 is ready',
              initialSeconds: 5,
              onRestart: () async => restarted++,
            ),
            child: const Text('Open'),
          ),
        ),
      ),
    );
    await tester.tap(find.text('Open'));
    await tester.pumpAndSettle();
    expect(find.textContaining('Restarting in 5 s'), findsOneWidget);

    await tester.pump(const Duration(seconds: 3));
    expect(find.textContaining('Restarting in 2 s'), findsOneWidget);
    expect(restarted, 0);

    await tester.pump(const Duration(seconds: 2));
    await tester.pump();
    expect(restarted, 1);
  });

  testWidgets('pause freezes the timer and slider extends timeout at 360 dp', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    var restarted = 0;
    final pausedStates = <bool>[];
    await tester.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) => TextButton(
            onPressed: () => showRestartCountdown(
              context,
              title: 'Covey 0.3.22 is ready',
              detail: 'Save any work before Covey restarts.',
              initialSeconds: 10,
              onPausedChanged: pausedStates.add,
              onRestart: () async => restarted++,
            ),
            child: const Text('Open'),
          ),
        ),
      ),
    );
    await tester.tap(find.text('Open'));
    await tester.pumpAndSettle();

    // Pause freezes the countdown even after 30 seconds pass.
    await tester.tap(find.byKey(const ValueKey('restart-pause')));
    await tester.pump();
    expect(pausedStates, [true]);
    expect(find.textContaining('Restart paused'), findsOneWidget);
    await tester.pump(const Duration(seconds: 30));
    expect(restarted, 0);
    expect(find.byKey(const ValueKey('restart-timeout-label')), findsOneWidget);
    expect(find.text('10 s'), findsOneWidget);

    // Drag slider to extend timeout.
    final slider = tester.widget<Slider>(
      find.byKey(const ValueKey('restart-timeout-slider')),
    );
    slider.onChanged!(60);
    await tester.pump();
    expect(find.text('60 s'), findsOneWidget);

    // Resume and tick down 10 seconds -> still waiting at 50 s.
    await tester.tap(find.byKey(const ValueKey('restart-pause')));
    await tester.pump();
    expect(pausedStates, [true, false]);
    await tester.pump(const Duration(seconds: 10));
    expect(find.text('50 s'), findsOneWidget);
    expect(restarted, 0);

    // Later cancels cleanly.
    await tester.tap(find.byKey(const ValueKey('restart-later')));
    await tester.pumpAndSettle();
    expect(restarted, 0);
    expect(find.byKey(const ValueKey('restart-countdown-dialog')), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('watcher acknowledges, pauses and cancels restart-pending.json', (
    tester,
  ) async {
    final dir = Directory.systemTemp.createTempSync('covey_restart_watch_');
    addTearDown(() => dir.deleteSync(recursive: true));
    final signal = File('${dir.path}/restart-pending.json');
    signal.writeAsStringSync(
      jsonEncode({
        'version': '0.3.22',
        'reason': 'Covey 0.3.22 is installed.',
        'executable': '/opt/covey/covey',
        'seconds': 15,
        'state': 'pending',
        'created_ms': DateTime.now().millisecondsSinceEpoch,
      }),
    );

    String? launched;
    await tester.pumpWidget(
      MaterialApp(
        home: RestartCountdownWatcher(
          core: _StubCore(),
          stateDirOverride: dir.path,
          pollInterval: const Duration(milliseconds: 50),
          onRelaunch: (exe) async => launched = exe,
          child: const Scaffold(body: Text('Home')),
        ),
      ),
    );
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 100));

    expect(find.text('Covey 0.3.22 is ready'), findsOneWidget);
    expect(
      (jsonDecode(signal.readAsStringSync()) as Map)['state'],
      'acknowledged',
    );

    await tester.tap(find.byKey(const ValueKey('restart-pause')));
    await tester.pump();
    expect((jsonDecode(signal.readAsStringSync()) as Map)['state'], 'paused');

    await tester.tap(find.byKey(const ValueKey('restart-now')));
    await tester.pumpAndSettle();
    expect(launched, '/opt/covey/covey');
    expect(signal.existsSync(), isFalse);
  });
}
