// Tests the Settings Service & app restart options (restart covey-agent, restart Covey, and restart both) on Linux and Android layouts at 360 dp portrait.

import 'package:covey/features/settings_screen.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'widget_test.dart' show FakeCore;

Future<void> _pumpSettings(
  WidgetTester tester,
  FakeCore core, {
  double width = 360,
}) async {
  tester.view.physicalSize = Size(width, 800);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(home: SettingsScreen(core: core)),
  );
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('Linux settings exposes restart agent, app, and both with confirmation', (
    tester,
  ) async {
    final core = FakeCore()..settings['android'] = false;
    await _pumpSettings(tester, core, width: 360);

    final agentTile = find.byKey(const ValueKey('settings-restart-agent'));
    await tester.scrollUntilVisible(agentTile, 300, scrollable: find.byType(Scrollable).first);
    await tester.ensureVisible(agentTile);
    await tester.pumpAndSettle();
    expect(agentTile, findsOneWidget);
    expect(find.byKey(const ValueKey('settings-restart-app')), findsOneWidget);
    expect(find.byKey(const ValueKey('settings-restart-both')), findsOneWidget);

    // Cancel does nothing.
    await tester.tap(agentTile);
    await tester.pumpAndSettle();
    expect(find.text('Restart covey-agent?'), findsOneWidget);
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    expect(core.restartAgentCalls, 0);

    // Confirm restarts covey-agent.
    await tester.tap(agentTile);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('confirm-restart-agent')));
    await tester.pumpAndSettle();
    expect(core.restartAgentCalls, 1);
    expect(core.restartAppCalls, 0);

    // Confirm restarts Covey window only.
    final appTile = find.byKey(const ValueKey('settings-restart-app'));
    await tester.ensureVisible(appTile);
    await tester.pumpAndSettle();
    await tester.tap(appTile);
    await tester.pumpAndSettle();
    expect(find.text('Restart Covey?'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('confirm-restart-app')));
    await tester.pumpAndSettle();
    expect(core.restartAgentCalls, 1);
    expect(core.restartAppCalls, 1);

    // Confirm restarts both covey-agent and Covey window.
    final bothTile = find.byKey(const ValueKey('settings-restart-both'));
    await tester.ensureVisible(bothTile);
    await tester.pumpAndSettle();
    await tester.tap(bothTile);
    await tester.pumpAndSettle();
    expect(find.text('Restart Covey & covey-agent?'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('confirm-restart-both')));
    await tester.pumpAndSettle();
    expect(core.restartAgentCalls, 2);
    expect(core.restartAppCalls, 2);

    expect(tester.takeException(), isNull);
  });

  testWidgets('Android settings exposes restart agent and restart Covey at 360 dp', (
    tester,
  ) async {
    final core = FakeCore()..settings['android'] = true;
    await _pumpSettings(tester, core, width: 360);

    final agentTile = find.byKey(const ValueKey('settings-restart-agent'));
    await tester.scrollUntilVisible(agentTile, 300, scrollable: find.byType(Scrollable).first);
    await tester.ensureVisible(agentTile);
    await tester.pumpAndSettle();
    expect(agentTile, findsOneWidget);
    final appTile = find.byKey(const ValueKey('settings-restart-app'));
    await tester.ensureVisible(appTile);
    await tester.pumpAndSettle();
    expect(appTile, findsOneWidget);
    expect(find.byKey(const ValueKey('settings-restart-both')), findsNothing);

    await tester.tap(appTile);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('confirm-restart-app')));
    await tester.pumpAndSettle();
    expect(core.restartAppCalls, 1);
    expect(tester.takeException(), isNull);
  });
}
