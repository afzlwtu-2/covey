// Tests the browser pane's tabs: state from the Android side, the tab count and tab list, split layouts with their divider, and pane changes reported to and asked for by agents.
import 'package:covey/core/bridge.dart';
import 'package:covey/features/terminal_browser.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core implements CoreBridge {
  final settings = <String, dynamic>{};
  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async {
    if (update != null) settings.addAll(update);
    return settings;
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

const _channel = MethodChannel('dev.covey/terminal_browser');

Map<String, Object?> _state({
  String mode = 'single',
  List<String> shown = const ['t1'],
  String active = 't1',
  double ratio = 0.5,
}) => {
  'url': 'https://example.com/',
  'title': 'Example',
  'progress': 100,
  'attached': true,
  'tab': active,
  'tabs': [
    for (final id in const ['t1', 't2'])
      {
        'id': id,
        'url': 'https://$id.example/',
        'title': id == 't1' ? 'First' : '',
        'active': id == active,
        'visible': shown.contains(id),
      },
  ],
  'layout': {'mode': mode, 'tabs': shown, 'ratio': ratio},
  'pane': 'normal',
};

Future<void> _send(String method, Object? args) =>
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .handlePlatformMessage(
          _channel.name,
          const StandardMethodCodec().encodeMethodCall(
            MethodCall(method, args),
          ),
          (_) {},
        );

void main() {
  late List<MethodCall> calls;

  setUp(() {
    calls = [];
    // The Android side's layout, as the mock keeps it.
    var mode = 'single';
    var ratio = 0.5;
    var active = 't1';
    Map<String, Object?> now() => _state(
      mode: mode,
      shown: mode == 'single' ? [active] : const ['t1', 't2'],
      active: active,
      ratio: ratio,
    );
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
      ..setMockMethodCallHandler(_channel, (call) async {
        calls.add(call);
        switch (call.method) {
          case 'cdp':
            return {'running': false};
          case 'layout':
            final args = call.arguments as Map;
            mode = '${args['mode'] ?? mode}';
            ratio = (args['ratio'] as num?)?.toDouble() ?? ratio;
            return now();
          case 'activate':
            active = '${(call.arguments as Map)['id']}';
            return now();
          case 'newTab':
            return 't2';
        }
        return null;
      })
      ..setMockMethodCallHandler(SystemChannels.platform, (call) async => null);
  });

  tearDown(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
      ..setMockMethodCallHandler(_channel, null)
      ..setMockMethodCallHandler(SystemChannels.platform, null);
  });

  Future<TerminalBrowserController> pumpPane(WidgetTester tester) async {
    tester.view.physicalSize = const Size(1080, 2340);
    tester.view.devicePixelRatio = 3;
    addTearDown(tester.view.reset);
    final controller = TerminalBrowserController();
    addTearDown(controller.dispose);
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: TerminalBrowserSplit(
            controller: controller,
            child: const Text('terminal'),
          ),
        ),
      ),
    );
    await controller.show(_Core());
    await tester.pumpAndSettle();
    return controller;
  }

  testWidgets('tabs and a split arrive from the Android side', (tester) async {
    final controller = await pumpPane(tester);
    expect(find.byKey(const ValueKey('terminal-browser-tabs')), findsNothing);

    await _send('state', _state());
    await tester.pump();
    expect(controller.tabs.map((t) => t.id), ['t1', 't2']);
    expect(controller.tabs[1].label, 'https://t2.example/');
    expect(controller.splitView, isFalse);
    expect(find.byKey(const ValueKey('terminal-browser-tabs')), findsOneWidget);
    expect(find.text('2'), findsOneWidget);
    expect(find.byKey(const ValueKey('terminal-browser-slot-1')), findsNothing);

    // An agent split the pane: two slots with a divider between them.
    await _send('state', _state(mode: 'columns', shown: ['t1', 't2']));
    await tester.pump();
    expect(controller.splitView, isTrue);
    expect(
      find.byKey(const ValueKey('terminal-browser-slot-1')),
      findsOneWidget,
    );
    final divider = find.byKey(const ValueKey('terminal-browser-divider'));
    expect(divider, findsOneWidget);
    final left = tester.getRect(
      find.byKey(const ValueKey('terminal-browser-slot-0')),
    );
    final right = tester.getRect(
      find.byKey(const ValueKey('terminal-browser-slot-1')),
    );
    expect(left.right, lessThan(right.left));
    expect(left.top, right.top);

    // Dragging the divider moves it and saves the ratio when let go.
    await tester.drag(divider, const Offset(60, 0));
    await tester.pump();
    expect(controller.splitRatio, greaterThan(0.5));
    final layout = calls.lastWhere((c) => c.method == 'layout');
    expect((layout.arguments as Map)['ratio'], controller.splitRatio);

    // Stacked: the slots sit one above the other.
    await _send('state', _state(mode: 'rows', shown: ['t1', 't2']));
    await tester.pump();
    final top = tester.getRect(
      find.byKey(const ValueKey('terminal-browser-slot-0')),
    );
    final bottom = tester.getRect(
      find.byKey(const ValueKey('terminal-browser-slot-1')),
    );
    expect(top.bottom, lessThan(bottom.top));
    expect(top.left, bottom.left);
  });

  testWidgets('the tab list switches tabs and sets the layout', (tester) async {
    final controller = await pumpPane(tester);
    await _send('state', _state());
    await tester.pump();

    await tester.tap(find.byKey(const ValueKey('terminal-browser-tabs')));
    await tester.pumpAndSettle();
    expect(find.text('First'), findsOneWidget);
    expect(
      find.byKey(const ValueKey('terminal-browser-close-t2')),
      findsOneWidget,
    );
    await tester.tap(find.text('Side by side'));
    await tester.pumpAndSettle();
    expect(
      calls.where((c) => c.method == 'layout').map((c) => c.arguments),
      anyElement(equals({'mode': 'columns'})),
    );
    expect(controller.splitView, isTrue);

    await tester.tap(find.byKey(const ValueKey('terminal-browser-tab-t2')));
    await tester.pumpAndSettle();
    expect(
      calls.where((c) => c.method == 'activate').map((c) => c.arguments),
      anyElement(equals({'id': 't2'})),
    );
    expect(controller.activeTab, 't2');

    // The menu offers the same layouts.
    await tester.tap(find.byKey(const ValueKey('terminal-browser-menu')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('terminal-browser-menu-rows')));
    await tester.pumpAndSettle();
    expect(
      calls.where((c) => c.method == 'layout').map((c) => c.arguments),
      anyElement(equals({'mode': 'rows'})),
    );
  });

  testWidgets('a split with one tab asks for the second tab first', (
    tester,
  ) async {
    await pumpPane(tester);
    await tester.tap(find.byKey(const ValueKey('terminal-browser-menu')));
    await tester.pumpAndSettle();
    await tester.tap(
      find.byKey(const ValueKey('terminal-browser-menu-columns')),
    );
    await tester.pumpAndSettle();
    expect(find.text('Second tab'), findsOneWidget);
    await tester.enterText(
      find.byKey(const ValueKey('terminal-browser-address')),
      'example.org',
    );
    await tester.tap(find.text('Open'));
    await tester.pumpAndSettle();
    final opened = calls.firstWhere((c) => c.method == 'newTab');
    expect(opened.arguments, {'url': 'example.org', 'background': true});
    expect(
      calls.where((c) => c.method == 'layout').map((c) => c.arguments),
      anyElement(equals({'mode': 'columns'})),
    );
  });

  testWidgets('the pane reports its state and follows an agent\'s request', (
    tester,
  ) async {
    final controller = await pumpPane(tester);
    List<Object?> panes() => [
      for (final c in calls)
        if (c.method == 'pane') (c.arguments as Map)['pane'],
    ];
    expect(panes(), ['normal']);

    await _send('pane', {'pane': 'maximized'});
    await tester.pumpAndSettle();
    expect(controller.fullscreen, isTrue);
    expect(controller.paneState, 'maximized');
    expect(panes().last, 'maximized');

    await _send('pane', {'pane': 'hidden'});
    await tester.pumpAndSettle();
    expect(controller.hidden, isTrue);
    expect(panes().last, 'hidden');

    await _send('pane', {'pane': 'normal'});
    await tester.pumpAndSettle();
    expect(controller.hidden, isFalse);
    expect(controller.fullscreen, isFalse);
    expect(panes().last, 'normal');
  });
}
