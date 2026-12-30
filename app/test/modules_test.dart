// Checks navigation parity, isolated module actions, saved preferences and theme registrations.
import 'package:covey/features/modules.dart';
import 'package:covey/features/theme_plugins.dart';
import 'package:covey/main.dart';
import 'package:covey/features/sync_screen.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'widget_test.dart' show FakeCore;

class _LegacyNoSync extends FakeCore {
  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    if (arguments.first == 'syncthing') {
      throw PlatformException(
        code: 'core_failed',
        message: '{"message":"exec: /data/app/libcovey_sync.so: no such file or directory"}',
      );
    }
    return super.run(arguments, input: input);
  }
}

void main() {
  testWidgets('A missing legacy sync engine keeps one-time copy available', (
    tester,
  ) async {
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(body: SyncScreen(core: _LegacyNoSync())),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.textContaining('libcovey_sync'), findsNothing);
    expect(find.textContaining('Install Syncthing'), findsOneWidget);
    expect(find.text('Full pull…'), findsOneWidget);
  });

  test('Unknown entries cannot hide the core or break an incoming share', () {
    final hidden = WorkspaceModule.hiddenFrom(
      'devices,home,invalid,share,files,agents',
    );
    expect(WorkspaceModule.destinations(hidden, WorkspaceModule.home), [
      WorkspaceModule.home,
      WorkspaceModule.devices,
    ]);
    expect(WorkspaceModule.destinations(hidden, WorkspaceModule.share), [
      WorkspaceModule.home,
      WorkspaceModule.devices,
      WorkspaceModule.share,
    ]);
    expect(WorkspaceModule.hiddenFrom(42), isEmpty);
  });

  test('Theme extensions resolve legacy colors, editors and fallback', () {
    expect(
      ThemePlugin.all.map((p) => p.id).toSet(),
      hasLength(ThemePlugin.all.length),
    );
    expect(ThemePlugin.resolve('amoled-red').id, 'amoled');
    expect(ThemePlugin.resolve('amoled-green').id, 'amoled');
    expect(ThemePlugin.resolve('unknown').mode, ThemeMode.system);
    expect(ThemePlugin.all.where((p) => p.editor != null).map((p) => p.id), [
      'amoled',
      'matte',
      'circuit',
    ]);
  });

  for (final platform in [TargetPlatform.android, TargetPlatform.linux]) {
    final desktop = platform == TargetPlatform.linux;
    testWidgets('Module navigation on ${platform.name}', (tester) async {
      await tester.binding.setSurfaceSize(
        desktop ? const Size(1260, 780) : const Size(360, 740),
      );
      addTearDown(() => tester.binding.setSurfaceSize(null));
      final core = FakeCore();
      await tester.pumpWidget(CoveyApp(core: core));
      await tester.pumpAndSettle();
      final nav = find.byType(desktop ? NavigationRail : NavigationBar);
      expect(nav, findsOneWidget);
      for (final label in ['Home', 'Devices', 'Files', 'Share', 'Agents']) {
        expect(
          find.descendant(of: nav, matching: find.text(label)),
          findsOneWidget,
        );
      }
      expect(
        find.descendant(of: nav, matching: find.text('Projects')),
        findsNothing,
      );
      await tester.tap(find.byKey(const ValueKey('nav-files')));
      await tester.pumpAndSettle();
      expect(find.byTooltip('Vaults'), findsOneWidget);
      expect(find.byTooltip('Synced folders'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('nav-agents')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('project-button')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agent-accounts')));
      await tester.pumpAndSettle();
      expect(find.text('Profiles & Agent Hub'), findsOneWidget);
      await tester.pageBack();
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('top-settings-button')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('settings-navigation')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('pin-agents')));
      await tester.tap(find.text('Save'));
      await tester.pumpAndSettle();
      expect(core.settings['hidden_modules'], 'agents');
      await tester.pageBack();
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('nav-agents')), findsNothing);
      expect(find.byKey(const ValueKey('home-open-terminal')), findsOneWidget);
      await tester.pumpWidget(const SizedBox());
      await tester.pumpAndSettle();
      await tester.pumpWidget(CoveyApp(core: core));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('nav-agents')), findsNothing);
      expect(tester.takeException(), isNull);
    }, variant: TargetPlatformVariant.only(platform));
  }
}
