// The Workspaces sheet lists homes, folder workspaces and names with what they hold, offers removal only for empty ones (and unlinking for homes), asks before deleting a folder and adds a workspace home.
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/workspaces_sheet.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Client extends ChatClient {
  _Client() : super('/nonexistent/chat.sock');
  final calls = <String>[];
  Map<String, dynamic> overviewNow = {
    'workspaces': ['Personal', 'Teresol', 'Gymfi', 'Faisal'],
    'workspace_roots': ['@Projects', '@Teresol'],
    'project_workspaces': ['@Firm', '@Firm/@Sub', '@Teresol', 'gymfi/@BE'],
    'projects': [
      {'relative': '@Firm', 'is_workspace': true},
      {'relative': '@Firm/@Sub', 'is_workspace': true},
      {'relative': '@Teresol/uc'},
    ],
  };

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    calls.add('$method $path ${body ?? ''}');
    switch (path) {
      case '/projects/targets':
        return {
          'roots': ['@Projects', '@Teresol'],
          'targets': const [],
        };
      case '/workspace-roots':
        if ('$body'.contains('Missing')) {
          throw ChatError('bad_request', '~/@Missing is not a folder');
        }
        return {'roots': const [], 'targets': const []};
      case '/workspaces/remove':
        final gone = '${(body as Map)['workspace']}';
        overviewNow = {
          for (final e in overviewNow.entries)
            e.key: e.value is List
                ? [
                    for (final x in e.value as List)
                      if (x != gone && !(x is Map && x['relative'] == gone)) x,
                  ]
                : e.value,
        };
        return const {};
    }
    throw StateError('unexpected $path');
  }
}

Finder _remove(String w) => find.byKey(ValueKey('workspace-remove-null|$w'));

Future<_Client> _open(WidgetTester tester) async {
  tester.view.physicalSize = const Size(360, 780);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final client = _Client();
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: WorkspacesSheet(
          client: client,
          hosts: const [ChatHost(null, 'This device')],
          overviews: () => {null: client.overviewNow},
          chatCounts: () => const {'personal': 4, 'gymfi': 1},
          onNew: () async => null,
          onChanged: () async {},
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
  return client;
}

void main() {
  testWidgets('only empty workspaces and added homes can be removed', (
    tester,
  ) async {
    final client = await _open(tester);
    expect(find.text('~/@Teresol · 1 project'), findsOneWidget);
    expect(find.text('~/@Projects/@Firm · 1 subworkspace'), findsOneWidget);
    // One row for the home and the saved name; a deeper @ folder is not a workspace.
    expect(find.text('Teresol'), findsOneWidget);
    expect(find.text('gymfi/BE'), findsNothing);
    for (final kept in ['Personal', 'Gymfi', '@Firm']) {
      expect(_remove(kept), findsNothing, reason: kept);
    }
    // A name goes at once; a folder is named and confirmed first.
    await tester.tap(_remove('Faisal'));
    await tester.pumpAndSettle();
    expect(find.text('Faisal'), findsNothing);
    await tester.tap(_remove('@Firm/@Sub'));
    await tester.pumpAndSettle();
    expect(find.textContaining('~/@Projects/@Firm/@Sub on'), findsOneWidget);
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    expect(client.calls.length, 1);
    await tester.tap(_remove('@Firm/@Sub'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('workspace-delete-confirm')));
    await tester.pumpAndSettle();
    expect(client.calls.last, contains('@Firm/@Sub'));
    expect(find.text('Firm/Sub'), findsNothing);
    // Its workspace is empty now, so it can go too. Unlinking a home does not ask.
    expect(_remove('@Firm'), findsOneWidget);
    await tester.tap(_remove('@Teresol'));
    await tester.pumpAndSettle();
    expect(client.calls.last, contains('@Teresol'));
    expect(tester.takeException(), isNull);
  });

  testWidgets('a new home is added beside the others, a refusal is explained', (
    tester,
  ) async {
    final client = await _open(tester);
    await tester.ensureVisible(
      find.byKey(const ValueKey('workspace-add-home')),
    );
    await tester.tap(find.byKey(const ValueKey('workspace-add-home')));
    await tester.pumpAndSettle();
    final field = find.byKey(const ValueKey('workspace-home-path'));
    await tester.enterText(field, '~/@Missing');
    await tester.tap(find.byKey(const ValueKey('workspace-home-add')));
    await tester.pumpAndSettle();
    expect(find.textContaining('is not a folder'), findsOneWidget);
    await tester.enterText(field, '~/@Work');
    await tester.tap(find.byKey(const ValueKey('workspace-home-add')));
    await tester.pumpAndSettle();
    expect(field, findsNothing);
    expect(client.calls.last, contains('[~/@Teresol, ~/@Work]'));
  });
}
