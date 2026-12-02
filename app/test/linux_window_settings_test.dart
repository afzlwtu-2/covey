import 'dart:io';

import 'package:covey/core/bridge.dart';
import 'package:covey/core/linux_shell.dart';
import 'package:covey/features/linux_tray_settings.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  _Core(this.dir);
  final String dir;
  @override
  String get stateDir => dir;
}

void main() {
  testWidgets('the title bar switch saves a choice the next start reads', (
    tester,
  ) async {
    final dir = Directory.systemTemp.createTempSync('covey-window-');
    addTearDown(() => dir.deleteSync(recursive: true));
    final core = _Core(dir.path);
    final calls = <String>[];
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(
          const MethodChannel('dev.covey/linux_shell'),
          (call) async {
            calls.add('${call.method}:${call.arguments}');
            return call.method == 'decorated' ? true : null;
          },
        );
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(body: LinuxWindowSettings(core: core)),
      ),
    );
    await tester.pumpAndSettle();
    expect(LinuxShell.windowDecorationsSetting(core), isNull);
    expect(find.textContaining('Shown.'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('settings-linux-titlebar')));
    await tester.pumpAndSettle();
    expect(LinuxShell.windowDecorationsSetting(core), 'off');
    expect(File('${dir.path}/window-decorations').readAsStringSync(), 'off');
    expect(find.textContaining('Hidden.'), findsOneWidget);
    expect(calls, contains('setDecorated:false'));

    await tester.tap(
      find.byKey(const ValueKey('settings-linux-titlebar-auto')),
    );
    await tester.pumpAndSettle();
    expect(LinuxShell.windowDecorationsSetting(core), isNull);
    expect(File('${dir.path}/window-decorations').existsSync(), isFalse);
  });
}
