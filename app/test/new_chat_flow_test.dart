// Tests that a new chat never guesses its folder: the project comes first, by name, and Start says where the agent will work.
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_new.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Client extends ChatClient {
  _Client({this.recent = const []}) : super('/nonexistent.sock');

  final List<String> recent;
  Map? created;

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Map<String, String>? query,
    Object? body,
    Duration timeout = const Duration(seconds: 30),
  }) async => switch (path) {
    '' => {
      'home': '/home/me',
      'recent': recent,
      'providers': [
        {'id': 'codex', 'name': 'Codex', 'available': true},
      ],
      'accounts': [
        {'provider': 'codex', 'account': '', 'name': 'Codex', 'active': true},
      ],
      'known_models': {
        'codex': [
          {'id': 'gpt', 'name': 'GPT'},
        ],
      },
      'last_models': {'codex': 'gpt'},
    },
    _ => const <String, dynamic>{},
  };
}

Future<void> _show(
  WidgetTester tester,
  _Client client, {
  String? cwd,
  bool quick = false,
}) async {
  tester.view.physicalSize = const Size(360, 1600);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: NewChatSheet(
          client: client,
          host: const ChatHost(null, 'This device'),
          cwd: cwd,
          quick: quick,
          onOpen: (_) {},
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

String _start(WidgetTester tester) => tester
    .widget<Text>(
      find.descendant(
        of: find.byKey(const ValueKey('new-chat-start')),
        matching: find.byType(Text),
      ),
    )
    .data!;

bool _enabled(WidgetTester tester) =>
    tester
        .widget<ButtonStyleButton>(find.byKey(const ValueKey('new-chat-start')))
        .onPressed !=
    null;

void main() {
  const last = '/home/me/@Firm/uc/@Usecase-designer/lead-closure-revamp'; // the longest path is cut in front
  const covey = '/home/me/@Projects/mine/covey';

  testWidgets('The last used folder is offered, never chosen', (tester) async {
    await _show(tester, _Client(recent: [last, covey]));
    expect(find.text('New chat'), findsOneWidget);
    expect(find.text('New project'), findsOneWidget); // only as a choice
    expect(find.text('lead-closure-revamp'), findsOneWidget);
    expect(find.text('covey'), findsOneWidget);
    expect(find.text('~/@Projects/mine/covey'), findsOneWidget);
    expect(_start(tester), 'Choose a project first');
    expect(_enabled(tester), isFalse);
    // The project stands above the agent: it decides what the agent touches.
    expect(
      tester.getTopLeft(find.text('Project')).dy,
      lessThan(tester.getTopLeft(find.text('Agent')).dy),
    );

    await tester.tap(find.text('covey'));
    await tester.pumpAndSettle();
    expect(_start(tester), 'Start in covey');
    expect(find.text('lead-closure-revamp'), findsNothing);

    // Change brings the choice back, with the current one marked.
    await tester.tap(find.byKey(const ValueKey('new-chat-change')));
    await tester.pumpAndSettle();
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('new-chat-recent-$covey')),
        matching: find.byIcon(Icons.check),
      ),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('new-chat-quick')));
    await tester.pumpAndSettle();
    expect(_start(tester), 'Start Quick Chat');
    expect(tester.takeException(), isNull);
  });

  testWidgets('A chat opened from a project starts there', (tester) async {
    await _show(tester, _Client(recent: [last]), cwd: covey);
    expect(_start(tester), 'Start in covey');
    expect(find.text('lead-closure-revamp'), findsNothing);
  });

  testWidgets('Without any project a Quick Chat is ready', (tester) async {
    await _show(tester, _Client());
    expect(_start(tester), 'Start Quick Chat');
  });

  testWidgets('Opening another project keeps what was typed', (tester) async {
    final client = _Client(recent: [last]);
    await _show(tester, client, cwd: last);
    final field = find.byKey(const ValueKey('new-chat-prompt'));
    await tester.enterText(field, 'fix the bug');
    await _show(tester, client, cwd: covey);
    expect(_start(tester), 'Start in covey');
    expect(find.text('fix the bug'), findsOneWidget);
    await _show(tester, client);
    expect(_start(tester), 'Choose a project first');
    expect(find.text('fix the bug'), findsOneWidget);
  });
}
