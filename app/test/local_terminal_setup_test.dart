import 'dart:async';
import 'dart:convert';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/local_terminal.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _TestTerminalCore extends LocalCore {
  StreamController<String> frames = StreamController<String>();
  int opened = 0;

  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async => const {};

  @override
  Future<LocalTerminalLink> openLocalTerminal(
    Map<String, dynamic> request,
  ) async {
    opened++;
    if (frames.isClosed) frames = StreamController<String>();
    final current = frames;
    return LocalTerminalLink(current.stream, (_) async {}, () async {
      if (!current.isClosed) await current.close();
    });
  }
}

void main() {
  testWidgets(
    'Linux Termux opens with hardware input and can show Covey keys',
    (tester) async {
      final core = _TestTerminalCore();
      addTearDown(() => core.frames.close());
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: LocalTerminalScreen(core: core)),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Ctrl'), findsNothing);
      await tester.tap(find.byTooltip('Show Unexpected Keyboard'));
      await tester.pumpAndSettle();
      expect(find.text('Ctrl'), findsOneWidget);
    },
    variant: const TargetPlatformVariant({TargetPlatform.linux}),
  );

  testWidgets(
    'LocalTerminalScreen shows live setup progress banner and clears it when shell is ready',
    (tester) async {
      final core = _TestTerminalCore();
      addTearDown(() async {
        if (!core.frames.isClosed) await core.frames.close();
      });

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: LocalTerminalScreen(core: core)),
        ),
      );
      await tester.pumpAndSettle();

      core.frames.add(
        jsonEncode({
          'state': 'setup',
          'phase': 'download',
          'message': 'Downloading bootstrap-aarch64.zip (12.0 / 24.0 MiB)',
          'bytes': 12 * 1024 * 1024,
          'total': 24 * 1024 * 1024,
        }),
      );
      await tester.pump();
      await tester.pump();

      final banner = find.byKey(const ValueKey('termux-setup-progress'));
      expect(banner, findsOneWidget);
      expect(
        find.text('Downloading bootstrap-aarch64.zip (12.0 / 24.0 MiB)'),
        findsOneWidget,
      );
      expect(find.text('12.0 MiB / 24.0 MiB · 50%'), findsOneWidget);
      final bar = find.descendant(
        of: banner,
        matching: find.byType(LinearProgressIndicator),
      );
      expect(
        tester.widget<LinearProgressIndicator>(bar).value,
        closeTo(0.5, 0.01),
      );

      core.frames.add(jsonEncode({'state': 'ready'}));
      await tester.pump();

      expect(find.byKey(const ValueKey('termux-setup-progress')), findsNothing);
    },
  );

  testWidgets('a ready terminal that never prints offers a restart', (
    tester,
  ) async {
    final core = _TestTerminalCore();
    addTearDown(() async {
      if (!core.frames.isClosed) await core.frames.close();
    });
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(body: LocalTerminalScreen(core: core)),
      ),
    );
    await tester.pumpAndSettle();
    core.frames.add(jsonEncode({'state': 'ready'}));
    await tester.pump();
    await tester.pump(const Duration(seconds: 9));
    expect(find.byKey(const ValueKey('terminal-stalled-banner')), findsNothing);
    await tester.pump(const Duration(seconds: 2));
    expect(
      find.byKey(const ValueKey('terminal-stalled-banner')),
      findsOneWidget,
    );
    final before = core.opened;
    await tester.tap(find.byKey(const ValueKey('terminal-stalled-restart')));
    for (var i = 0; i < 10; i++) {
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 20)),
      );
      await tester.pump(const Duration(milliseconds: 50));
    }
    expect(core.opened, before + 1);
    expect(find.byKey(const ValueKey('terminal-stalled-banner')), findsNothing);
    core.frames.add(jsonEncode({'state': 'ready'}));
    core.frames.add(jsonEncode({'data': base64Encode(utf8.encode('> '))}));
    await tester.pump();
    await tester.pump(const Duration(seconds: 12));
    expect(find.byKey(const ValueKey('terminal-stalled-banner')), findsNothing);
  });
}
