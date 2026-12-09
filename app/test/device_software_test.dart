// Tests the Software card's upgrade, desktop app and ghost-mode actions for a paired Linux agent over Covey.
import 'dart:convert';
import 'dart:io';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/device_software.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  _Core(this.dir);

  final Directory dir;
  final requests = <Map<String, dynamic>>[];
  final argv = <List<String>>[];

  @override
  String get downloads => '${dir.path}/downloads';

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    if (arguments.contains('version')) {
      return {
        'software': {'core': '0.1.7', 'os': 'linux', 'arch': 'amd64'},
      };
    }
    if (arguments.contains('peer-maintain')) {
      argv.add(arguments);
      final request = Map<String, dynamic>.from(jsonDecode(input!) as Map);
      requests.add(request);
      return {
        'route': 'relay',
        'result': {
          'restarting': request['core'] == true,
          'ghost': request['ghost'] == true,
          'access_set': request['access'] != null,
        },
        if (request['core'] == true) 'restarted': true,
      };
    }
    return {};
  }
}

Future<_Core> _pump(WidgetTester tester) async {
  LocalSoftware.reset();
  final core = _Core(Directory.systemTemp.createTempSync('covey-software'));
  addTearDown(() => core.dir.deleteSync(recursive: true));
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: SingleChildScrollView(
          child: DeviceSoftwareCard(
            core: core,
            peer: const {'id': 'peer-1', 'name': 'server'},
            software: const {'core': '0.1.6', 'os': 'linux', 'arch': 'amd64'},
            routeArgs: ({bool bulk = false}) => const ['--transport', 'relay'],
            sshHosts: const [],
          ),
        ),
      ),
    ),
  );
  await _settle(tester);
  return core;
}

/// Lets real file work (bundled binaries) finish, then draws the result.
Future<void> _settle(WidgetTester tester, [bool Function()? until]) async {
  for (var i = 0; i < (until == null ? 10 : 400); i++) {
    if (until != null && until()) break;
    await tester.runAsync(
      () => Future<void>.delayed(const Duration(milliseconds: 50)),
    );
    await tester.pump(const Duration(milliseconds: 50));
  }
}

void main() {
  testWidgets('An older Linux agent upgrades over Covey without an SSH login', (
    tester,
  ) async {
    final core = await _pump(tester);
    expect(find.textContaining('Save an SSH login'), findsNothing);
    await tester.tap(find.byKey(const ValueKey('software-upgrade-covey')));
    await _settle(tester, () => core.argv.isNotEmpty);
    await _settle(tester);
    expect(core.argv.single, [
      '--transport',
      'relay',
      'peer-maintain',
      'peer-1',
      '-',
    ]);
    expect(core.requests.single['core'], true);
    expect(find.text('server now runs 0.1.7.'), findsOneWidget);
  });

  testWidgets('Ghost mode asks first, then removes the app and grants access', (
    tester,
  ) async {
    final core = await _pump(tester);
    await tester.tap(find.byKey(const ValueKey('software-linux-more')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Ghost mode (agent only)'));
    await tester.pumpAndSettle();
    expect(find.text('Ghost mode on server?'), findsOneWidget);
    await tester.tap(find.text('Switch'));
    await _settle(tester, () => core.requests.isNotEmpty);
    await _settle(tester);
    expect(core.requests.single['ghost'], true);
    expect(core.requests.single['access'], ['all']);
    expect(find.text('server now runs only the agent.'), findsOneWidget);
  });
}
