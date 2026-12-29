// Tests the chat tile overflow menu's "Open in terminal" and "Open in Files" actions for local and paired-device chats at 360 dp portrait, plus directory-safe folderInRoots matching.
import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_list.dart';
import 'package:covey/features/local_terminal.dart';
import 'package:covey/features/phone_files.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _MenuFakeCore extends LocalCore {
  @override
  String get stateDir => '';

  @override
  Future<Map<String, dynamic>> appSettings({
    Map<String, dynamic>? update,
  }) async => {};

  @override
  Future<dynamic> localFiles(String op, Map<String, dynamic> args) async {
    if (op == 'roots') {
      return [
        {
          'id': 'home',
          'name': 'Home',
          'available': true,
          'native_path': '/home/u',
        },
      ];
    }
    return <Object>[];
  }

  @override
  Future<dynamic> run(List<String> args, {String? input}) async {
    if (args.isNotEmpty && args.first == 'syncthing') {
      return <String, dynamic>{};
    }
    if (args.length == 1 && args.first == 'agents') {
      return {
        'following': [
          {'peer': 'poco', 'name': 'POCO', 'state': 'on'},
        ],
      };
    }
    return <Object>[];
  }
}

class _MenuFakeClient extends ChatClient {
  _MenuFakeClient(this.sessionsByHost) : super('/nonexistent/chat.sock');

  final Map<String?, List<Map<String, dynamic>>> sessionsByHost;

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (method == 'GET' && path == '') {
      return {
        'sessions': sessionsByHost[host] ?? const <Map<String, dynamic>>[],
        'providers': const [
          {'id': 'claude', 'name': 'Claude Code', 'installed': true},
        ],
      };
    }
    if (method == 'GET' && path == '/quota') {
      return {'quotas': const <Object>[]};
    }
    return {'status': 'ok'};
  }
}

Future<void> _settle(WidgetTester tester) async {
  for (var i = 0; i < 6; i++) {
    await tester.pump(const Duration(milliseconds: 80));
  }
}

void main() {
  test('folderInRoots keeps dotted directory names when isDirectory is true', () {
    final roots = [
      {'id': 'home', 'native_path': '/home/u'},
    ];
    expect(
      folderInRoots('/home/u/@Projects/covey.covey', roots, isDirectory: true),
      (root: 'home', path: '@Projects/covey.covey'),
    );
    expect(
      folderInRoots('/home/u/@Projects/covey.covey/README.md', roots),
      (root: 'home', path: '@Projects/covey.covey'),
    );
  });

  testWidgets('local chat tile menu opens terminal and Covey Files at 360 dp', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    final openedTerminalPaths = <String>[];
    final core = _MenuFakeCore();
    final client = _MenuFakeClient({
      null: [
        {
          'id': 'c1',
          'title': 'Fix chat actions',
          'provider': 'claude',
          'provider_name': 'Claude Code',
          'cwd': '/home/u/@Projects/covey.covey',
          'status': 'idle',
          'updated': DateTime.now().millisecondsSinceEpoch,
        },
      ],
    });

    await tester.pumpWidget(
      TerminalWorkspaceScope(
        openRemote: (_) {},
        openLocalPath: (path) async => openedTerminalPaths.add(path),
        child: MaterialApp(
          home: Scaffold(
            body: AgentChatsTab(core: core, peers: const [], client: client),
          ),
        ),
      ),
    );
    addTearDown(() async {
      await tester.pumpWidget(const SizedBox());
    });
    await _settle(tester);

    // Drill into the project folder so the chat tile and its vertical dot menu appear.
    await tester.tap(find.byTooltip('Show chats in covey.covey'));
    await _settle(tester);
    expect(find.byKey(const ValueKey('chat-actions-c1')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('chat-actions-c1')));
    await _settle(tester);
    expect(find.byKey(const ValueKey('chat-row-terminal')), findsOneWidget);
    expect(find.byKey(const ValueKey('chat-row-files')), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('chat-row-terminal')));
    await _settle(tester);
    expect(openedTerminalPaths, ['/home/u/@Projects/covey.covey']);

    // Reopen menu and tap "Open in Files" to push FileManager for this directory.
    await tester.tap(find.byKey(const ValueKey('chat-actions-c1')));
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('chat-row-files')));
    await _settle(tester);
    final fm = tester.widget<FileManager>(find.byType(FileManager));
    expect(fm.remotePeer, isNull);
    expect(fm.openPath, '/home/u/@Projects/covey.covey');
    expect(fm.openPathIsDirectory, isTrue);
    expect(tester.takeException(), isNull);
  });

  testWidgets('paired device chat tile menu routes terminal and Files to peer', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);

    final openedRemote = <(Map<String, dynamic>, String)>[];
    final openedFiles = <(Map<String, dynamic>?, String)>[];
    final core = _MenuFakeCore();
    final client = _MenuFakeClient({
      null: const [],
      'poco': [
        {
          'id': 'c2',
          'title': 'Phone build',
          'provider': 'claude',
          'provider_name': 'Claude Code',
          'cwd': '/data/data/com.termux/files/home/proj',
          'status': 'idle',
          'updated': DateTime.now().millisecondsSinceEpoch,
        },
      ],
    });

    await tester.pumpWidget(
      TerminalWorkspaceScope(
        openRemote: (_) {},
        openRemotePath: (peer, path) async => openedRemote.add((peer, path)),
        child: MaterialApp(
          home: Scaffold(
            body: AgentChatsTab(
              core: core,
              peers: const [
                {'id': 'poco', 'name': 'POCO', 'status': 'paired'},
              ],
              client: client,
              onOpenFiles: (peer, path) => openedFiles.add((peer, path)),
            ),
          ),
        ),
      ),
    );
    addTearDown(() async {
      await tester.pumpWidget(const SizedBox());
    });
    await tester.pumpAndSettle();

    await tester.tap(find.byTooltip('Show chats in proj'));
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('chat-actions-c2')));
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('chat-row-terminal')));
    await _settle(tester);
    expect(openedRemote, hasLength(1));
    expect(openedRemote.single.$1, {'id': 'poco', 'name': 'POCO'});
    expect(openedRemote.single.$2, '/data/data/com.termux/files/home/proj');

    await tester.tap(find.byKey(const ValueKey('chat-actions-c2')));
    await _settle(tester);
    await tester.tap(find.byKey(const ValueKey('chat-row-files')));
    await _settle(tester);
    expect(openedFiles, hasLength(1));
    expect(openedFiles.single.$1, {'id': 'poco', 'name': 'POCO'});
    expect(openedFiles.single.$2, '/data/data/com.termux/files/home/proj');
    expect(tester.takeException(), isNull);
  });
}
