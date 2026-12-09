/// Tests that Developer Mode's in-app server lists, taps, types, scrolls, goes back and captures the screen without the Flutter driver extension.
library;

import 'dart:convert';

import 'package:covey/core/dev_server.dart';
import 'package:material_ui/material_ui.dart';
import 'package:flutter_test/flutter_test.dart';

class _Home extends StatelessWidget {
  const _Home({required this.name});
  final TextEditingController name;

  @override
  Widget build(BuildContext context) => Scaffold(
    body: Column(
      children: [
        ElevatedButton(
          onPressed: () => Navigator.push(
            context,
            MaterialPageRoute<void>(
              builder: (_) => const Scaffold(body: Text('Second page')),
            ),
          ),
          child: const Text('Open'),
        ),
        TextField(
          controller: name,
          decoration: const InputDecoration(labelText: 'Name'),
        ),
        Expanded(
          child: ListView(
            children: [
              for (var i = 0; i < 60; i++)
                SizedBox(height: 48, child: Text('Row $i')),
            ],
          ),
        ),
      ],
    ),
  );
}

void main() {
  Future<Map<String, Object?>> call(
    WidgetTester tester,
    Map<String, Object?> req,
  ) async {
    final out = await tester.runAsync(() => DevServer.handle(req));
    await tester.pumpAndSettle();
    return out!;
  }

  testWidgets('drives the app through semantics and touches', (tester) async {
    final semantics = tester.ensureSemantics();
    final name = TextEditingController();
    await tester.pumpWidget(
      MaterialApp(
        builder: (context, child) =>
            RepaintBoundary(key: DevServer.boundaryKey, child: child),
        home: _Home(name: name),
      ),
    );
    await tester.pumpAndSettle();

    final ping = await call(tester, {'op': 'ping'});
    expect(ping['app'], 'covey');
    expect((ping['size'] as List).first, 800);

    final tree = await call(tester, {'op': 'tree'});
    final nodes = (tree['nodes'] as List).cast<Map<String, Object?>>();
    final open = nodes.firstWhere((n) => n['label'] == 'Open');
    expect(open['actions'], contains('tap'));
    expect(open['flags'], contains('button'));
    final rect = (open['rect'] as List).cast<num>();
    expect(rect[2], greaterThan(0));

    final found = await call(tester, {'op': 'find', 'text': 'row 1'});
    expect((found['nodes'] as List), isNotEmpty);

    await call(tester, {'op': 'text', 'text': 'Name', 'value': 'hello'});
    expect(name.text, 'hello');

    await call(tester, {'op': 'scroll', 'direction': 'down'});
    expect(find.text('Row 0'), findsNothing);

    final tapped = await call(tester, {'op': 'tap', 'text': 'Open'});
    expect(tapped['via'], 'semantics');
    expect(find.text('Second page'), findsOneWidget);

    await call(tester, {'op': 'back'});
    expect(find.text('Second page'), findsNothing);

    // A touch at the button's centre works without semantics actions too.
    final center = [rect[0] + rect[2] / 2, rect[1] + rect[3] / 2];
    await call(tester, {'op': 'tap', 'x': center[0], 'y': center[1]});
    expect(find.text('Second page'), findsOneWidget);

    final shot = await call(tester, {'op': 'screenshot', 'scale': 0.5});
    expect(shot['width'], 400);
    final png = base64Decode(shot['png']! as String);
    expect(png.sublist(1, 4), utf8.encode('PNG'));

    DevServer.noteError('Test', 'boom', StackTrace.current);
    final errors = await call(tester, {'op': 'errors'});
    expect((errors['errors'] as List).first, containsPair('message', 'boom'));

    Future<Object?> failure(Map<String, Object?> req) =>
        tester.runAsync<Object?>(() async {
          try {
            await DevServer.handle(req);
            return null;
          } catch (e) {
            return e;
          }
        });
    expect(await failure({'op': 'tap', 'text': 'Nowhere'}), isArgumentError);
    expect(await failure({'op': 'nope'}), isArgumentError);
    semantics.dispose();
  });
}
