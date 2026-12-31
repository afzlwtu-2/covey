// Tests that what belongs to an add-on is shown only while that add-on is on: permissions of paired devices, network services, chat shortcuts and Local ADB, which needs Terminal.
import 'dart:io';

import 'package:covey/features/addons.dart';
import 'package:covey/features/connections_hub.dart';
import 'package:covey/features/device_access.dart';
import 'package:covey/features/device_groups.dart';
import 'package:covey/features/settings_screen.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'addons_test.dart' show ModuleCore;
import 'widget_test.dart' show FakeCore;

class _AccessCore extends ModuleCore {
  _AccessCore([super.on]);

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    if (arguments.first == 'network-policy') return {'network_agent_ssh': true};
    if (arguments.first != 'access') return super.run(arguments, input: input);
    return {
      'explicit': true,
      'tags': const [],
      'decisions': [
        for (final scope in [...accessAddons.keys, 'link'])
          {'resource': scope, 'allowed': true},
      ],
    };
  }
}

class _SettingsCore extends FakeCore {
  final setups = <String>[];

  @override
  Future<void> openConnectionSetup(String kind) async {
    setups.add(kind);
    if (kind == 'terminal-setup') settings['self_adb_available'] = true;
  }
}

Future<void> _access(
  WidgetTester tester,
  ModuleCore core, {
  double width = 360,
}) async {
  tester.view.physicalSize = Size(width, 2400);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await Addons.of(core).load();
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: SingleChildScrollView(
          child: DeviceAccessCard(
            core: core,
            peerId: 'peer-1',
            deviceName: 'POCO',
          ),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  const rows = {
    'Files': 'files.host',
    'SSH': 'terminal',
    'Folder sync': 'sync',
    'Agent Hub': 'agents.host',
  };

  testWidgets('A bare device offers no permission of an add-on', (
    tester,
  ) async {
    final core = _AccessCore();
    await _access(tester, core);
    for (final row in rows.keys) {
      expect(find.text(row), findsNothing, reason: row);
    }
    // A permission appears with its add-on, also while the page is open.
    await Addons.of(core).change('terminal', true);
    await tester.pumpAndSettle();
    for (final MapEntry(key: row, value: id) in rows.entries) {
      expect(
        find.text(row),
        id == 'terminal' ? findsOneWidget : findsNothing,
        reason: row,
      );
    }
    expect(tester.takeException(), isNull);
  });

  testWidgets('Every permission shows with all add-ons on', (tester) async {
    await _access(
      tester,
      _AccessCore([
        'files',
        'files.host',
        'sync',
        'terminal',
        'agents',
        'agents.host',
      ]),
      width: 600, // the test font is twice as wide as the real one
    );
    for (final row in rows.keys) {
      expect(find.text(row), findsOneWidget, reason: row);
    }
  });

  test('The open app follows add-ons installed elsewhere', () async {
    final folder = Directory.systemTemp.createTempSync('addons-follow');
    addTearDown(() => folder.deleteSync(recursive: true));
    final core = _AccessCore();
    final addons = Addons.of(core)..follow(folder.path);
    await addons.load();
    expect(addons.has('files'), isFalse);
    // `covey install files` in a terminal changes the choices, then touches the folder.
    core.enabled.add('files');
    File('${folder.path}/changed').writeAsStringSync('now');
    for (var i = 0; i < 100 && !addons.has('files'); i++) {
      await Future<void>.delayed(const Duration(milliseconds: 50));
    }
    expect(addons.has('files'), isTrue);
  });

  test('A summary leaves out what no add-on here offers', () async {
    final core = _AccessCore(['files', 'files.host']);
    await Addons.of(core).load();
    expect(accessAvailable(core, 'files:read'), isTrue);
    expect(accessAvailable(core, 'ssh'), isFalse);
    expect(accessAvailable(core, 'link'), isTrue);
    final text = accessSummary(core, ['files:read', 'ssh', 'agents']);
    expect(text.toLowerCase(), contains('files'));
    expect(text.toLowerCase(), isNot(contains('ssh')));
  });

  for (final width in [360.0, 900.0]) {
    testWidgets('Networks lists the services that are installed at $width', (
      tester,
    ) async {
      tester.view.physicalSize = Size(width, 2400);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final core = _AccessCore();
      await Addons.of(core).load();
      await tester.pumpWidget(
        MaterialApp(home: ConnectionsHub(core: core, listenerState: null)),
      );
      await tester.pumpAndSettle();
      final services = find.text('Services');
      if (services.evaluate().isNotEmpty) {
        await tester.tap(services.first);
        await tester.pumpAndSettle();
      }
      expect(find.text('Covey agent'), findsOneWidget);
      expect(find.byKey(const ValueKey('network-ssh-service')), findsNothing);
      expect(
        find.byKey(const ValueKey('network-screen-sharing')),
        findsNothing,
      );
      await tester.pumpWidget(const SizedBox());
    });
  }

  testWidgets('Local ADB cannot be switched on before Terminal is set up', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final core = _SettingsCore();
    core.settings.addAll({
      'android': true,
      'self_adb_available': false,
      'self_adb_enabled': false,
      'self_adb_boot_ready': true,
    });
    await tester.pumpWidget(MaterialApp(home: SettingsScreen(core: core)));
    await tester.pumpAndSettle();
    final first = find.byKey(const ValueKey('local-adb-terminal'));
    await tester.scrollUntilVisible(
      first,
      300,
      scrollable: find.byType(Scrollable).first,
    );
    expect(find.text('Local ADB for flutter run'), findsNothing);
    expect(find.byKey(const ValueKey('local-adb-boot')), findsNothing);
    await tester.ensureVisible(first);
    await tester.pumpAndSettle();
    await tester.tap(first);
    await tester.pumpAndSettle();
    expect(core.setups, ['terminal-setup']);
    expect(first, findsNothing);
    expect(find.text('Local ADB for flutter run'), findsOneWidget);
    expect(find.byKey(const ValueKey('local-adb-boot')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });
}
