// Tests the terminal prompt box: paste payload, Send/Insert, and the kept draft.
import 'dart:async';
import 'dart:convert';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/local_terminal.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Core extends LocalCore {
  final frames = StreamController<String>();
  final sent = <String>[];
  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async => const {};
  @override
  Future<LocalTerminalLink> openLocalTerminal(
    Map<String, dynamic> request,
  ) async => LocalTerminalLink(frames.stream, (frame) async {
    final data = frame['data'];
    if (data is String) sent.add(utf8.decode(base64Decode(data)));
  }, () async {});
}

void main() {
  test('prompt payload uses bracketed paste and strips control bytes', () {
    expect(
      promptPastePayload('fix it\r\nthen test\n\n', bracketed: true),
      '\x1b[200~fix it\nthen test\x1b[201~',
    );
    expect(
      promptPastePayload('a\x1b[201~b\x07', bracketed: true),
      '\x1b[200~a[201~b\x1b[201~',
    );
    expect(promptPastePayload('one\ntwo', bracketed: false), 'one\rtwo');
    expect(promptPastePayload(' \n ', bracketed: true), '');
  });

  testWidgets('prompt box sends, inserts and keeps an unsent draft', (
    tester,
  ) async {
    final core = _Core();
    addTearDown(core.frames.close);
    final key = GlobalKey<LocalTerminalScreenState>();
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: LocalTerminalScreen(key: key, core: core),
        ),
      ),
    );
    await tester.pumpAndSettle();
    core.frames.add(jsonEncode({'state': 'ready'}));
    await tester.pump(const Duration(seconds: 2));
    core.sent.clear();

    unawaited(key.currentState!.openPromptBox());
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('prompt-box-sheet')), findsOneWidget);
    await tester.enterText(
      find.byKey(const ValueKey('prompt-box-text')),
      'fix the bug\nand test',
    );
    await tester.pump();
    await tester.tap(find.byKey(const ValueKey('prompt-box-send')));
    await tester.pumpAndSettle(const Duration(milliseconds: 200));
    expect(core.sent, ['fix the bug\rand test', '\r']);

    // A program that enables bracketed paste gets the prompt as one paste.
    core.frames.add(
      jsonEncode({'data': base64Encode(utf8.encode('\x1b[?2004h'))}),
    );
    await tester.pump(const Duration(milliseconds: 50));
    core.sent.clear();
    unawaited(key.currentState!.openPromptBox());
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('prompt-box-text')),
      'draft words',
    );
    await tester.tap(find.text('Close'));
    await tester.pumpAndSettle();
    expect(core.sent, isEmpty);

    unawaited(key.currentState!.openPromptBox());
    await tester.pumpAndSettle();
    expect(find.text('draft words'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('prompt-box-insert')));
    await tester.pumpAndSettle(const Duration(milliseconds: 200));
    expect(core.sent, ['\x1b[200~draft words\x1b[201~']);
  });
}
