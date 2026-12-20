// New Project picks a workspace and an optional subworkspace, adds a workspace root by path and creates the project there; limits lists hide Antigravity's other-model windows until the eye shows them, and seats of one account share one row.
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_limits_panel.dart';
import 'package:covey/features/chat/new_project_sheet.dart';
import 'package:covey/core/formatters.dart' show workspaceKey, workspaceName;
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _ProjectsClient extends ChatClient {
  _ProjectsClient() : super('/nonexistent/chat.sock');
  final calls = <String>[];
  var roots = ['@Projects'];

  List<Map<String, dynamic>> get targets => [
    {'path': '@Projects', 'root': '@Projects'},
    {'path': '@Projects/@Firm', 'root': '@Projects', 'parent': '@Projects'},
    {
      'path': '@Projects/@Firm/@Sub',
      'root': '@Projects',
      'parent': '@Projects/@Firm',
    },
    if (roots.contains('@Teresol')) {'path': '@Teresol', 'root': '@Teresol'},
  ];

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
        return {'roots': roots, 'targets': targets};
      case '/workspace-roots':
        roots = ['@Projects', '@Teresol'];
        return {'roots': roots, 'targets': targets};
      case '/projects/new':
        final b = body as Map;
        return {'path': '/home/u/${b['target']}/${b['name']}'};
    }
    throw StateError('unexpected $path');
  }
}

void main() {
  testWidgets('New Project creates a project in a chosen subworkspace', (
    tester,
  ) async {
    final client = _ProjectsClient();
    ({String? host, String path})? made;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () async =>
                  made = await showNewProjectSheet(context, client: client),
              child: const Text('open'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    expect(find.text('Workspace Home (~/@Projects)'), findsOneWidget);
    // The project is made on this device: no device to pick.
    expect(find.byType(ChoiceChip), findsNothing);
    // No subworkspace picker for a root (its workspaces are in the first list).
    expect(find.text('Subworkspace (optional)'), findsNothing);

    await tester.tap(find.byKey(const ValueKey('new-project-workspace')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Firm').last);
    await tester.pumpAndSettle();
    expect(find.text('Subworkspace (optional)'), findsOneWidget);
    await tester.tap(
      find.byKey(const ValueKey('new-project-sub-@Projects/@Firm')),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.text('Sub').last);
    await tester.pumpAndSettle();

    await tester.enterText(
      find.byKey(const ValueKey('new-project-name')),
      'shop',
    );
    await tester.pump();
    expect(
      find.text('Creates ~/@Projects/@Firm/@Sub/shop with Git.'),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('new-project-create')));
    await tester.pumpAndSettle();
    expect(made?.path, '/home/u/@Projects/@Firm/@Sub/shop');
    expect(made?.host, isNull);
  });

  testWidgets('New Project opens its chat on the chosen paired device', (
    tester,
  ) async {
    final client = _ProjectsClient();
    ({String? host, String path})? made;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () async => made = await showNewProjectSheet(
                context,
                client: client,
                hosts: const [
                  ChatHost(null, 'This device'),
                  ChatHost('laptop', 'Laptop'),
                ],
              ),
              child: const Text('Open'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('Open'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('new-project-device')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Laptop').last);
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('new-project-name')),
      'shop',
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('new-project-create')));
    await tester.pumpAndSettle();
    expect(made?.host, 'laptop');
    expect(made?.path, '/home/u/@Projects/shop');
  });

  testWidgets('a workspace folder added by path becomes the chosen workspace', (
    tester,
  ) async {
    final client = _ProjectsClient();
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(body: NewProjectSheet(client: client)),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('new-project-workspace')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Add a workspace folder…').last);
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('new-project-root-path')),
      '~/@Teresol',
    );
    await tester.tap(find.byKey(const ValueKey('new-project-root-add')));
    await tester.pumpAndSettle();
    expect(
      client.calls.any((c) => c.startsWith('PUT /workspace-roots')),
      isTrue,
    );
    expect(find.text('Teresol'), findsOneWidget);
    // The add entry never stays selected.
    expect(find.text('Add a workspace folder…'), findsNothing);
  });

  test('other-model windows are left out until shown', () {
    final q = {
      'limits': [
        {'window': '5h · Gemini', 'used_percent': 10},
        {'window': '5h · other models', 'used_percent': 50},
        {'window': 'week · other models', 'used_percent': 5},
      ],
    };
    otherModelLimitsShown.value = false;
    expect(sortedProfileLimits(q).map((l) => l['window']), ['5h · Gemini']);
    expect(hasOtherModelLimits([q]), isTrue);
    otherModelLimitsShown.value = true;
    expect(sortedProfileLimits(q).length, 3);
    otherModelLimitsShown.value = false;
  });

  test('seats of one account share one limits row; signed-out ones are not counted', () {
    final rows = mergeSeatQuotas([
      {
        'provider': 'agy',
        'account': 'gymfi',
        'seat_account': 'gymfi',
        'seat': 1,
        'hold_state': 'lent',
        'limits': [],
      },
      {
        'provider': 'agy',
        'account': 'gymfi-2',
        'seat_account': 'gymfi',
        'seat': 2,
        'limits': [
          {'window': '5h · Gemini'},
        ],
      },
      {
        'provider': 'agy',
        'account': 'gymfi-3',
        'seat_account': 'gymfi',
        'seat': 0,
        'signin': true,
      },
      {
        'provider': 'claude',
        'account': '',
        'limits': [
          {'window': '5h'},
        ],
      },
    ]);
    expect(rows.length, 2);
    expect(rows.first['account'], 'gymfi-2');
    expect(rows.first['seat_count'], 2);
    expect(rows.last['provider'], 'claude');
  });

  test('workspaces are named without their @ and compared that way', () {
    expect(workspaceName('@Firm'), 'Firm');
    expect(workspaceName('@Firm/@Abc'), 'Firm/Abc');
    expect(workspaceName('Personal'), 'Personal');
    expect(workspaceKey('@Teresol'), workspaceKey('Teresol'));
  });
}
