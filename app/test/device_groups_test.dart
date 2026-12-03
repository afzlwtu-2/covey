import 'dart:convert';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/device_groups.dart';
import 'package:covey/features/device_introduce.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _GroupCore extends LocalCore {
  final calls = <List<String>>[];
  final groups = <Map<String, dynamic>>[
    {
      'id': 'owner',
      'name': 'Normal devices',
      'access': ['files:browse', 'ssh'],
      'builtin': true,
    },
    {
      'id': 'support',
      'name': 'Support',
      'access': ['notify'],
      'builtin': true,
    },
    {
      'id': 'hidden',
      'name': 'Hidden',
      'access': [],
      'hidden': true,
      'builtin': true,
    },
  ];
  final members = <String, String>{};
  var failIntroduce = false;

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    calls.add(arguments);
    switch (arguments.first) {
      case 'group':
        switch (arguments[1]) {
          case 'list':
            return {
              'groups': groups,
              'members': members,
              'choices': ['files:browse', 'ssh', 'notify'],
            };
          case 'assign':
            members[arguments[2]] = arguments[3];
            return {};
          case 'save':
            final g = jsonDecode(input!) as Map<String, dynamic>;
            groups.add({...g, 'builtin': false});
            return {};
          case 'remove':
            groups.removeWhere((g) => g['id'] == arguments[2]);
            return {};
        }
      case 'peers':
        return [
          {'id': 'phone', 'name': 'Phone', 'status': 'paired'},
          {'id': 'tablet', 'name': 'Tablet', 'status': 'paired'},
        ];
      case 'introduce':
        if (failIntroduce) throw Exception('403 introduce_not_allowed');
        return {'status': 'introduced'};
    }
    return super.run(arguments, input: input);
  }
}

void main() {
  testWidgets('the group picker places a new device in the chosen group', (
    tester,
  ) async {
    final core = _GroupCore();
    String? picked;
    await tester.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) => TextButton(
            onPressed: () async => picked = await askDeviceGroup(
              context,
              core,
              deviceId: 'dev1',
              deviceName: 'Vivo',
            ),
            child: const Text('go'),
          ),
        ),
      ),
    );
    await tester.tap(find.text('go'));
    await tester.pumpAndSettle();
    expect(find.text('Where does Vivo belong?'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('pick-group-hidden')));
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('pick-group-apply')));
    await tester.pumpAndSettle();
    expect(picked, 'hidden');
    expect(core.members['dev1'], 'hidden');
  });

  testWidgets('groups screen lists built-ins and creates a custom group', (
    tester,
  ) async {
    final core = _GroupCore();
    await tester.binding.setSurfaceSize(const Size(800, 1400));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    await tester.pumpWidget(MaterialApp(home: DeviceGroupsScreen(core: core)));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('group-owner')), findsOneWidget);
    expect(find.byKey(const ValueKey('group-hidden')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('groups-new')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('group-name-field')),
      'Lab VMs',
    );
    await tester.tap(find.byKey(const ValueKey('group-access-ssh')));
    await tester.tap(find.byKey(const ValueKey('group-save')));
    await tester.pumpAndSettle();
    final save = core.calls.firstWhere(
      (c) => c[0] == 'group' && c[1] == 'save',
    );
    expect(save, isNotEmpty);
    expect(core.groups.last['id'], 'lab-vms');
    expect(core.groups.last['access'], ['ssh']);
    expect(find.byKey(const ValueKey('group-lab-vms')), findsOneWidget);
  });

  testWidgets(
    'introducing tells each device about the other, and rolls back on refusal',
    (tester) async {
      final core = _GroupCore();
      await tester.binding.setSurfaceSize(const Size(800, 1400));
      addTearDown(() => tester.binding.setSurfaceSize(null));
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: DeviceIntroduceCard(
              core: core,
              peer: {'id': 'phone', 'name': 'Phone'},
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('Tablet'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('introduce-tablet')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('introduce-confirm')));
      await tester.pumpAndSettle();
      final intros = core.calls.where((c) => c[0] == 'introduce').toList();
      expect(intros, [
        ['introduce', 'tablet', 'phone', '--group', 'owner'],
        ['introduce', 'phone', 'tablet', '--group', 'owner'],
      ]);
      expect(find.text('Phone and Tablet are paired.'), findsOneWidget);

      core
        ..calls.clear()
        ..failIntroduce = true;
      await tester.tap(find.byKey(const ValueKey('introduce-tablet')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('introduce-confirm')));
      await tester.pumpAndSettle();
      expect(find.textContaining('Introduce my other devices'), findsWidgets);
    },
  );
}
