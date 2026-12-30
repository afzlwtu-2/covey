// Tests that the folder picker never returns a folder other than the one typed or tapped last, however slowly the device answers.
import 'dart:async';

import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_new.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

/// Answers each request only when the test says so.
class _SlowClient extends ChatClient {
  _SlowClient() : super('/nonexistent/chat.sock');

  final open = <String, Completer<dynamic>>{};

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) {
    final key = '$path ${query?['q'] ?? query?['path'] ?? ''}'.trim();
    return (open[key] = Completer<dynamic>()).future;
  }

  void folder(String path, List<String> dirs) => open['/dirs $path']!.complete({
    'path': path,
    'parent': path.substring(0, path.lastIndexOf('/')),
    'dirs': dirs,
  });

  void found(String q, List<String> paths) => open['/dirs/find $q']!.complete({
    'folders': [
      for (final p in paths) {'path': p, 'git': true},
    ],
  });
}

void main() {
  late _SlowClient client;
  String? picked;

  Future<void> show(WidgetTester tester) async {
    client = _SlowClient();
    picked = null;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () async =>
                  picked = await showModalBottomSheet<String>(
                    context: context,
                    isScrollControlled: true,
                    builder: (_) => FolderPicker(
                      client: client,
                      host: null,
                      start: '/p/city-battle',
                    ),
                  ),
              child: const Text('pick'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('pick'));
    await tester.pump();
    await tester.pump(const Duration(milliseconds: 500));
    client.folder('/p/city-battle', ['maps', 'sound']);
    await tester.pump();
  }

  FilledButton use(WidgetTester tester) =>
      tester.widget(find.byKey(const ValueKey('folder-use')));
  final field = find.byKey(const ValueKey('folder-find'));

  testWidgets('Use waits for what is typed', (tester) async {
    await show(tester);
    expect(use(tester).onPressed, isNotNull);
    await tester.enterText(field, 'waydroid');
    await tester.pump();
    expect(use(tester).onPressed, isNull, reason: 'it would be city-battle');
    await tester.pump(const Duration(milliseconds: 200));
    client.found('waydroid', ['/p/waydroid-manager']);
    await tester.pump();
    expect(find.text('Use waydroid-manager'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('folder-use')));
    await tester.pumpAndSettle();
    expect(picked, '/p/waydroid-manager');
  });

  testWidgets('Enter picks the typed folder, not an earlier result', (
    tester,
  ) async {
    await show(tester);
    await tester.enterText(field, 'c');
    await tester.pump(const Duration(milliseconds: 200));
    client.found('c', ['/p/city-battle']);
    await tester.pump();
    await tester.enterText(field, 'waydroid');
    await tester.testTextInput.receiveAction(TextInputAction.done);
    await tester.pump(const Duration(milliseconds: 1));
    expect(picked, isNull);
    client.found('waydroid', ['/p/waydroid-manager']);
    await tester.pumpAndSettle();
    expect(picked, '/p/waydroid-manager');
  });

  testWidgets('a slow answer to an earlier tap does not come back', (
    tester,
  ) async {
    await show(tester);
    await tester.tap(find.text('maps'));
    await tester.pump();
    expect(use(tester).onPressed, isNull);
    await tester.tap(find.text('sound'));
    await tester.pump();
    client.folder('/p/city-battle/sound', []);
    await tester.pump();
    client.folder('/p/city-battle/maps', []);
    await tester.pump();
    expect(find.text('Use sound'), findsOneWidget);
    expect(use(tester).onPressed, isNotNull);
  });
}
