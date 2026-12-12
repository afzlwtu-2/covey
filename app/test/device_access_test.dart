import 'package:covey/core/bridge.dart';
import 'package:covey/features/device_access.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

/// Answers the `access` op the way covey-core does, over a tiny in-memory grant.
class _AccessCore extends LocalCore {
  _AccessCore({this.explicit = false, Set<String>? granted})
    : granted = granted ?? {..._everything};

  static const _all = [
    'files:browse',
    'files:read',
    'ssh',
    'desktop:view',
    'desktop:control',
    'agents',
    'share:text',
    'share:file',
    'sync',
    'termux',
    'actions',
    'link',
    'notify',
  ];
  static final _everything = {..._all}
    ..remove('desktop:view')
    ..remove('desktop:control');

  bool explicit;
  bool agentSsh = true;
  Set<String> granted;
  final calls = <List<String>>[];

  Map<String, dynamic> _state() => {
    'explicit': explicit,
    'tags': ['tag:family'],
    'decisions': [
      for (final r in _all) {'resource': r, 'allowed': granted.contains(r)},
    ],
  };

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    if (arguments.first == 'network-policy') {
      return {'network_agent_ssh': agentSsh};
    }
    if (arguments.first != 'access') return super.run(arguments, input: input);
    calls.add(arguments);
    if (arguments.length >= 3) {
      switch (arguments[2]) {
        case 'start':
          explicit = true;
        case 'set':
          explicit = true;
          granted = arguments[3] == 'none'
              ? {}
              : arguments[3].split(',').toSet();
          if (granted.contains('files:read')) granted.add('files:browse');
          if (granted.contains('desktop:control')) granted.add('desktop:view');
        case 'reset':
          explicit = false;
          granted = {..._everything};
      }
    }
    return _state();
  }
}

Widget _host(_AccessCore core) => MaterialApp(
  home: Scaffold(
    body: SingleChildScrollView(
      child: DeviceAccessCard(core: core, peerId: 'peer-1', deviceName: 'POCO'),
    ),
  ),
);

void main() {
  testWidgets('a device that follows rules says so and shows what it may use', (
    tester,
  ) async {
    final core = _AccessCore();
    await tester.pumpWidget(_host(core));
    await tester.pumpAndSettle();
    expect(find.text('What POCO can use on this device'), findsOneWidget);
    expect(find.textContaining('Following tags and ACL rules'), findsOneWidget);
    expect(
      tester
          .widget<SwitchListTile>(find.byKey(const ValueKey('access-ssh')))
          .value,
      isTrue,
    );
    expect(
      tester
          .widget<DropdownButton<String>>(
            find.byKey(const ValueKey('access-desktop-level')),
          )
          .value,
      'off',
      reason: 'remote desktop is never on by default',
    );
    expect(find.byKey(const ValueKey('access-reset')), findsNothing);
  });

  testWidgets('the first change becomes a grant for this device alone', (
    tester,
  ) async {
    final core = _AccessCore();
    await tester.pumpWidget(_host(core));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('access-ssh')));
    await tester.pumpAndSettle();
    // The grant starts from what was allowed, then drops only the terminal.
    expect(core.calls[1], ['access', 'peer-1', 'start']);
    expect(core.calls[2][2], 'set');
    final set = core.calls[2][3].split(',').toSet();
    expect(set.contains('ssh'), isFalse);
    expect(set.containsAll({'files:read', 'agents', 'share:text'}), isTrue);
    expect(find.textContaining('Set for this device'), findsOneWidget);
    expect(find.byKey(const ValueKey('access-reset')), findsOneWidget);
  });

  testWidgets('file and desktop levels set the right scopes', (tester) async {
    final core = _AccessCore(explicit: true, granted: {'share:text'});
    await tester.pumpWidget(_host(core));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('access-desktop-level')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Control').last);
    await tester.pumpAndSettle();
    expect(core.granted, containsAll(['desktop:view', 'desktop:control']));
    expect(
      core.granted,
      contains('share:text'),
      reason: 'other rows stay as they were',
    );
    await tester.tap(find.byKey(const ValueKey('access-files-level')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Browse & download').last);
    await tester.pumpAndSettle();
    expect(core.granted, containsAll(['files:browse', 'files:read']));
    expect(core.calls.where((c) => c.length > 2 && c[2] == 'start'), isEmpty);
    // Agent Hub: Read includes the names; Off removes every hub scope.
    await tester.ensureVisible(find.byKey(const ValueKey('access-hub-level')));
    await tester.tap(find.byKey(const ValueKey('access-hub-level')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Read').last);
    await tester.pumpAndSettle();
    expect(core.granted, containsAll(['hub:names', 'hub:read']));
    expect(core.granted, isNot(contains('hub:manage')));
    await tester.tap(find.byKey(const ValueKey('access-hub-level')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Off').last);
    await tester.pumpAndSettle();
    expect(core.granted.where((r) => r.startsWith('hub:')), isEmpty);
  });

  testWidgets('going back to tags and rules resets the grant', (tester) async {
    final core = _AccessCore(explicit: true, granted: {'share:text'});
    await tester.pumpWidget(_host(core));
    await tester.pumpAndSettle();
    await tester.ensureVisible(find.byKey(const ValueKey('access-reset')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('access-reset')));
    await tester.pumpAndSettle();
    expect(core.explicit, isFalse);
    expect(find.textContaining('Following tags and ACL rules'), findsOneWidget);
  });

  testWidgets('the terminal row says when Agent SSH is off on this device', (
    tester,
  ) async {
    final core = _AccessCore()..agentSsh = false;
    await tester.pumpWidget(_host(core));
    await tester.pumpAndSettle();
    expect(
      find.textContaining('Agent SSH is off on this device'),
      findsOneWidget,
    );
  });
}
