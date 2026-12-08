import 'package:covey/core/bridge.dart';
import 'package:covey/features/ssh_names.dart';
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

void main() {
  test('SSH names accept DNS labels only', () {
    expect(SshNames.validate(''), isNull);
    expect(SshNames.validate('termux-vivo'), isNull);
    expect(SshNames.validate('Termux-Vivo'), isNull);
    expect(SshNames.validate('termux vivo'), isNotNull);
    expect(SshNames.validate('-vivo'), isNotNull);
    expect(SshNames.validate('vivo.covey'), isNotNull);
    expect(
      SshNames.describeConflict({
        'name': 'termux',
        'owners': [
          {'name': 'POCO X6 Pro'},
          {'name': 'Vivo V50'},
        ],
      }),
      '“termux” is used by POCO X6 Pro and Vivo V50',
    );
  });

  testWidgets('the browser pane hides, splits and closes around the terminal', (
    tester,
  ) async {
    final calls = <String>[];
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          const MethodChannel('dev.covey/terminal_browser'),
          (call) async {
            calls.add(call.method);
            return call.method == 'cdp' ? {'running': false} : null;
          },
        );
    final controller = TerminalBrowserController();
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
    expect(find.byKey(const ValueKey('terminal-browser-drag')), findsNothing);

    await controller.show(_Core());
    await tester.pumpAndSettle();
    expect(find.text('terminal'), findsOneWidget);
    expect(find.byKey(const ValueKey('terminal-browser-drag')), findsOneWidget);
    expect(controller.fraction, TerminalBrowserController.splitFraction);

    await tester.tap(find.byKey(const ValueKey('terminal-browser-hide')));
    await tester.pump();
    expect(controller.hidden, isTrue);
    expect(controller.open, isTrue, reason: 'hiding keeps the page alive');
    // The terminal sits right under the bar when the page is hidden.
    expect(
      tester.getTopLeft(find.text('terminal')).dy,
      greaterThanOrEqualTo(28),
    );
    expect(tester.getTopLeft(find.text('terminal')).dy, lessThan(40));

    await tester.tap(find.byKey(const ValueKey('terminal-browser-large')));
    await tester.pump();
    expect(controller.fraction, TerminalBrowserController.largeFraction);
    expect(controller.hidden, isFalse);

    await tester.drag(
      find.byKey(const ValueKey('terminal-browser-drag')),
      const Offset(0, -2000),
    );
    await tester.pump();
    expect(controller.hidden, isTrue, reason: 'dragging to the top hides it');

    await tester.tap(find.byKey(const ValueKey('terminal-browser-menu')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Close browser'));
    await tester.pumpAndSettle();
    expect(controller.open, isFalse);
    expect(find.byKey(const ValueKey('terminal-browser-drag')), findsNothing);
    expect(find.text('terminal'), findsOneWidget);
    // Closing the pane ends the page on the Android side too.
    expect(calls, contains('close'));
  });

  testWidgets('the browser pane steps aside on another device\'s tab', (
    tester,
  ) async {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          const MethodChannel('dev.covey/terminal_browser'),
          (call) async => call.method == 'cdp' ? {'running': false} : null,
        );
    final controller = TerminalBrowserController();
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
    final splitTop = tester.getTopLeft(find.text('terminal')).dy;
    expect(splitTop, greaterThan(100));

    // A remote tab: no bar, the terminal takes the whole pane, the page stays.
    controller.setLocalSession(false);
    await tester.pump();
    expect(controller.parked, isTrue);
    expect(controller.open, isTrue, reason: 'the page keeps running');
    expect(find.byKey(const ValueKey('terminal-browser-drag')), findsNothing);
    expect(tester.getTopLeft(find.text('terminal')).dy, 0);

    // Back on a local tab, the pane returns as it was.
    controller.setLocalSession(true);
    await tester.pump();
    expect(controller.parked, isFalse);
    expect(find.byKey(const ValueKey('terminal-browser-drag')), findsOneWidget);
    expect(tester.getTopLeft(find.text('terminal')).dy, splitTop);
  });

  test(
    'a page an agent started with no pane is reported, and closing clears it',
    () async {
      final controller = TerminalBrowserController();
      final messenger =
          TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger;
      Future<void> send(Map<String, Object?> state) =>
          messenger.handlePlatformMessage(
            'dev.covey/terminal_browser',
            const StandardMethodCodec().encodeMethodCall(
              MethodCall('state', state),
            ),
            (_) {},
          );
      await send({
        'url': 'https://example.com/',
        'progress': 100,
        'attached': false,
      });
      expect(controller.backgroundPage, isTrue);
      expect(controller.url, 'https://example.com/');
      await send({'closed': true});
      expect(controller.backgroundPage, isFalse);
    },
  );

  testWidgets(
    'the browser bar auto-hides in the split pane and in fullscreen',
    (tester) async {
      final core = _Core();
      final system = <String>[];
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        ..setMockMethodCallHandler(
          const MethodChannel('dev.covey/terminal_browser'),
          (call) async => call.method == 'cdp' ? {'running': false} : null,
        )
        ..setMockMethodCallHandler(SystemChannels.platform, (call) async {
          system.add(call.method);
          return null;
        });
      final controller = TerminalBrowserController();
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
      await controller.show(core);
      await tester.pumpAndSettle();
      final splitTop = tester.getTopLeft(find.text('terminal')).dy;

      // In the split pane, auto-hide drops the bar and the terminal moves up
      // to the page's edge.
      await tester.tap(find.byKey(const ValueKey('terminal-browser-autohide')));
      await tester.pump();
      expect(core.settings[TerminalBrowserController.autoHideKey], isTrue);
      expect(
        find.byKey(const ValueKey('terminal-browser-drag')),
        findsOneWidget,
      );
      await tester.pump(TerminalBrowserController.barRevealTime);
      expect(find.byKey(const ValueKey('terminal-browser-drag')), findsNothing);
      expect(
        tester.getTopLeft(find.text('terminal')).dy,
        closeTo(splitTop - TerminalBrowserSplit.barHeight, 0.5),
      );
      await tester.tap(
        find.byKey(const ValueKey('terminal-browser-reveal-bar')),
      );
      await tester.pump();
      expect(
        find.byKey(const ValueKey('terminal-browser-drag')),
        findsOneWidget,
      );
      expect(
        tester.getTopLeft(find.text('terminal')).dy,
        closeTo(splitTop - TerminalBrowserSplit.barHeight, 0.5),
        reason: 'the revealed bar floats over the page',
      );
      await tester.pump(TerminalBrowserController.barRevealTime);

      controller.enterFullscreen(const []);
      await tester.pump();
      expect(system, isNot(contains('SystemChrome.setEnabledSystemUIMode')));
      expect(find.byKey(const ValueKey('terminal-browser-drag')), findsNothing);

      await tester.tap(
        find.byKey(const ValueKey('terminal-browser-reveal-bar')),
      );
      await tester.pump();
      expect(
        find.byKey(const ValueKey('terminal-browser-drag')),
        findsOneWidget,
      );
      await tester.pump(TerminalBrowserController.barRevealTime);
      expect(find.byKey(const ValueKey('terminal-browser-drag')), findsNothing);

      // The eye floats where it is dragged and still reveals the bar.
      final eye = find.byKey(const ValueKey('terminal-browser-reveal-bar'));
      final before = tester.getTopLeft(eye);
      await tester.drag(eye, const Offset(-120, -200));
      await tester.pump();
      expect(tester.getTopLeft(eye).dx, lessThan(before.dx - 80));
      expect(tester.getTopLeft(eye).dy, lessThan(before.dy - 150));
      expect(find.byKey(const ValueKey('terminal-browser-drag')), findsNothing);

      controller.leaveFullscreen();
      await tester.pump();
      expect(find.text('terminal'), findsOneWidget);
      await tester.tap(
        find.byKey(const ValueKey('terminal-browser-reveal-bar')),
      );
      await tester.pump();
      await tester.tap(find.byKey(const ValueKey('terminal-browser-autohide')));
      await tester.pump();
      expect(core.settings[TerminalBrowserController.autoHideKey], isFalse);
      await tester.pump(TerminalBrowserController.barRevealTime);
      expect(
        find.byKey(const ValueKey('terminal-browser-drag')),
        findsOneWidget,
      );
      expect(
        tester.getTopLeft(find.text('terminal')).dy,
        closeTo(splitTop, 0.5),
      );
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null);
    },
  );
}
