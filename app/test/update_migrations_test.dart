// Tests that an update's migrations run on screen before the app opens.
import 'dart:async';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/update_migrations.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core implements CoreBridge {
  _Core(this.pending, {this.failed = const {}});
  List<Map<String, dynamic>> pending;
  Map<String, String> failed;
  final calls = <List<String>>[];
  final migrated = Completer<void>();

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    calls.add(arguments);
    if (arguments.length == 2) {
      return {'version': '0.1.5', 'pending': pending};
    }
    await migrated.future;
    final report = {
      'ran': [
        for (final s in pending)
          if (!failed.containsKey(s['id'])) s['id'],
      ],
      'failed': failed,
    };
    pending = [
      for (final s in pending)
        if (failed.containsKey(s['id'])) s,
    ];
    return report;
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

const _home = Text('home', key: ValueKey('home'));

void main() {
  testWidgets('nothing pending opens the app directly', (tester) async {
    final core = _Core([]);
    await tester.pumpWidget(
      MaterialApp(
        home: UpdateGate(core: core, child: _home),
      ),
    );
    await tester.pump();
    expect(find.byKey(const ValueKey('home')), findsOneWidget);
    expect(core.calls, [
      ['migrate', '--pending'],
    ]);
  });

  testWidgets(
    'pending steps and the terminal run on screen, then the app opens',
    (tester) async {
      final core = _Core([
        {'id': 'remove-agents-tab-state', 'info': 'the Agents tab was removed'},
      ]);
      final terminal = StreamController<Map<String, dynamic>>();
      await tester.pumpWidget(
        MaterialApp(
          home: UpdateGate(
            core: core,
            terminalRefreshNeeded: () async => true,
            terminalRefresh: () => terminal.stream,
            child: _home,
          ),
        ),
      );
      await tester.pump();
      expect(find.byKey(const ValueKey('update-gate')), findsOneWidget);
      expect(find.text('The Agents tab was removed'), findsOneWidget);
      expect(find.byKey(const ValueKey('home')), findsNothing);
      expect(core.calls.last, ['migrate']);

      core.migrated.complete();
      await tester.pump();
      terminal.add({'message': 'Configuring Terminal...'});
      await tester.pump();
      expect(find.text('Configuring Terminal...'), findsOneWidget);
      expect(find.byKey(const ValueKey('home')), findsNothing);

      terminal.add({'done': true});
      await terminal.close();
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 600));
      expect(find.byKey(const ValueKey('home')), findsOneWidget);
    },
  );

  testWidgets('a fresh install migrates before opening without a screen', (
    tester,
  ) async {
    final core = _FreshCore();
    await tester.pumpWidget(
      MaterialApp(
        home: UpdateGate(core: core, child: _home),
      ),
    );
    await tester.pump();
    await tester.pump();
    expect(find.byKey(const ValueKey('update-gate')), findsNothing);
    expect(find.byKey(const ValueKey('home')), findsOneWidget);
    expect(core.calls, [
      ['migrate', '--pending'],
      ['migrate'],
    ]);
  });

  testWidgets('a failed step offers retry and continue', (tester) async {
    final core = _Core(
      [
        {'id': 'a', 'info': 'first'},
        {'id': 'b', 'info': 'second'},
      ],
      failed: {'b': 'busy'},
    );
    core.migrated.complete();
    await tester.pumpWidget(
      MaterialApp(
        home: UpdateGate(core: core, child: _home),
      ),
    );
    await tester.pump();
    await tester.pump();
    expect(find.text('busy'), findsOneWidget);
    expect(find.byKey(const ValueKey('home')), findsNothing);

    core.failed = {};
    await tester.tap(find.byKey(const ValueKey('update-retry')));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 600));
    expect(find.byKey(const ValueKey('home')), findsOneWidget);
    expect(core.calls.where((c) => c.length == 1), hasLength(2));
  });
}

class _FreshCore extends _Core {
  _FreshCore()
    : super([
        {'id': 'a', 'info': 'first'},
      ]);
  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    calls.add(arguments);
    if (arguments.length == 2) {
      return {'version': '0.1.5', 'fresh': true, 'pending': pending};
    }
    return {
      'ran': ['a'],
      'fresh': true,
    };
  }
}
