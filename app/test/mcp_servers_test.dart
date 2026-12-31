// Tests the MCP screens: which servers a project has ready, and connecting other agents to Covey with an entry or a key.
import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/features/mcp_connect.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Client extends ChatClient {
  _Client({this.old = false}) : super('/nonexistent/chat.sock');
  final bool old;
  final sent = <Object?>[];
  final on = <String>{'waydroid'};

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (path == '/sessions/c1/mcp') {
      return {
        'can_toggle': true,
        'servers': [
          {
            'name': 'covey',
            'status': 'connected',
            'enabled': true,
            'tools': ['mcp'],
          },
        ],
      };
    }
    if (old) throw StateError('404');
    if (method == 'POST') {
      sent.add(body);
      final b = body as Map;
      b['on'] == true ? on.add('${b['name']}') : on.remove('${b['name']}');
    }
    return {
      'folder': '/p',
      'connectors': on.contains('claude.ai'),
      'servers': [
        {
          'name': 'firebase',
          'about': 'Firebase projects, rules and messages, with a long text that has to wrap',
          'on': on.contains('firebase'),
          'tools': 29,
        },
        {'name': 'waydroid', 'on': on.contains('waydroid')},
        {'name': 'own', 'on': false, 'loaded': true},
      ],
    };
  }
}

class _Core implements CoreBridge {
  final asked = <List<String>>[];
  final keys = <Map>[];

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    asked.add(arguments);
    switch (arguments.skip(1).join(' ')) {
      case 'config':
        return {
          'vscode': {'servers': {}},
          'json': {'mcpServers': {}},
          'toml': '[mcp_servers.covey]',
        };
      case 'key list':
        return {'keys': keys};
      case 'key add ':
        throw StateError('name the agent the key is for');
      case 'key add Container':
        keys.add({'name': 'Container', 'used': 0});
        return {
          'name': 'Container',
          'key': 'covey_abc',
          'json': {'url': 'http://127.0.0.1:8733/mcp'},
        };
      case 'key remove Container':
        keys.clear();
        return {};
    }
    throw StateError('$arguments');
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => null;
}

void main() {
  Future<void> phone(WidgetTester tester, Widget child) async {
    tester.view.physicalSize = const Size(360, 740);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(MaterialApp(home: Scaffold(body: child)));
    await tester.pumpAndSettle();
  }

  testWidgets('a project chooses the servers it always needs', (tester) async {
    final client = _Client();
    await phone(
      tester,
      McpSheet(client: client, host: null, id: 'c1', embedded: true),
    );
    Switch at(String name) => tester.widget<Switch>(
      find.descendant(
        of: find.byKey(ValueKey('project-mcp-$name')),
        matching: find.byType(Switch),
      ),
    );
    expect(at('waydroid').value, isTrue);
    expect(at('firebase').value, isFalse);
    expect(find.byKey(const ValueKey('project-mcp-own')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('project-mcp-firebase')));
    await tester.pumpAndSettle();
    expect(client.sent, [
      {'name': 'firebase', 'on': true},
    ]);
    expect(at('firebase').value, isTrue);
    await tester.tap(find.byKey(const ValueKey('project-mcp-claude.ai')));
    await tester.pumpAndSettle();
    expect(at('claude.ai').value, isTrue);
    expect(find.byKey(const ValueKey('mcp-covey')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('an older Covey shows only the agent\'s servers', (tester) async {
    await phone(
      tester,
      McpSheet(client: _Client(old: true), host: null, id: 'c1'),
    );
    expect(find.text('Always ready in this project'), findsNothing);
    expect(find.byKey(const ValueKey('mcp-covey')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('another agent gets an entry or a key', (tester) async {
    String? copied;
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async {
        if (call.method == 'Clipboard.setData') {
          copied = '${(call.arguments as Map)['text']}';
        }
        return null;
      },
    );
    final core = _Core();
    await phone(tester, SingleChildScrollView(child: McpConnect(core: core)));
    await tester.tap(find.byKey(const ValueKey('mcp-other-agent')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('mcp-form-TOML')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('mcp-copy')));
    await tester.pumpAndSettle();
    expect(copied, '[mcp_servers.covey]');
    await tester.tap(find.text('Close'));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const ValueKey('mcp-new-key')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Create'));
    await tester.pumpAndSettle();
    expect(find.textContaining('name the agent'), findsOneWidget);
    await tester.enterText(
      find.byKey(const ValueKey('mcp-key-name')),
      'Container',
    );
    await tester.tap(find.text('Create'));
    await tester.pumpAndSettle();
    expect(find.textContaining('cannot show it again'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('mcp-form-Key')));
    await tester.pumpAndSettle();
    expect(find.text('covey_abc'), findsOneWidget);
    await tester.tap(find.text('Close'));
    await tester.pumpAndSettle();
    expect(find.text('Not used yet'), findsOneWidget);
    await tester.tap(find.byTooltip('Remove'));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, 'Remove'));
    await tester.pumpAndSettle();
    expect(find.text('Not used yet'), findsNothing);
    expect(tester.takeException(), isNull);
  });
}
