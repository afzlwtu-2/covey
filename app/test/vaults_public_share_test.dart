import 'dart:convert';

import 'package:devicebridge/features/public_shares.dart';
import 'package:devicebridge/features/vaults.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'widget_test.dart' show FakeCore;

class _VaultCore extends FakeCore {
  final requests = <String, Map<String, dynamic>>{};
  final mediaCommands = <Map<String, dynamic>>[];

  @override
  Future<String?> mediaBaseUrl() async => 'http://127.0.0.1:9/token';

  @override
  Future<void> mediaCommand(Map<String, dynamic> command) async =>
      mediaCommands.add(command);

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    if (arguments.first == 'vault') {
      final op = arguments[1];
      final body = input == null
          ? <String, dynamic>{}
          : Map<String, dynamic>.from(jsonDecode(input) as Map);
      requests[op] = body;
      switch (op) {
        case 'list':
          return [
            {
              'id': 'v1',
              'name': 'Personal',
              'path': '/storage/emulated/0/Vaults/Personal',
              'available': true,
            },
          ];
        case 'unlock':
          if (body['passphrase'] != 'correct horse') {
            throw StateError('wrong vault passphrase');
          }
          return {'key': 'a2V5'};
        case 'ls':
          return {
            'entries': [
              {
                'name': 'Taxes',
                'path': '/Taxes',
                'kind': 'directory',
                'size': 0,
              },
              {
                'name': 'beach.jpg',
                'path': '/beach.jpg',
                'kind': 'file',
                'size': 4096,
              },
              {
                'name': 'passport.pdf',
                'path': '/passport.pdf',
                'kind': 'file',
                'size': 2048,
              },
            ],
          };
      }
    }
    if (arguments.first == 'public-share' && arguments[1] == 'create') {
      final body = jsonDecode(input!) as Map;
      requests['share-create'] = Map<String, dynamic>.from(body);
      return {
        'id': 's1',
        'name': body['name'],
        'kind': 'directory',
        'user': 'photos',
        'password': 'Zx9kPq2mWe',
        'http': true,
        'ftp': true,
        'expires_at': 0,
        'http_urls': ['http://192.168.1.23:8780/s/token123/'],
        'ftp_urls': ['ftp://photos@192.168.1.23:2121/'],
      };
    }
    return super.run(arguments, input: input);
  }
}

void main() {
  tearDown(VaultSession.lockAll);

  testWidgets('unlocks a vault, lists it and locks it again', (tester) async {
    final core = _VaultCore();
    await tester.pumpWidget(MaterialApp(home: VaultsScreen(core: core)));
    await tester.pumpAndSettle();
    expect(find.text('Personal'), findsOneWidget);

    await tester.tap(find.text('Personal'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('vault-passphrase')),
      'wrong one',
    );
    await tester.tap(find.byKey(const ValueKey('vault-passphrase-submit')));
    await tester.pumpAndSettle();
    expect(find.textContaining('wrong vault passphrase'), findsOneWidget);
    expect(VaultSession.isUnlocked('v1'), isFalse);

    await tester.enterText(
      find.byKey(const ValueKey('vault-passphrase')),
      'correct horse',
    );
    await tester.tap(find.byKey(const ValueKey('vault-passphrase-submit')));
    await tester.pumpAndSettle();
    expect(VaultSession.isUnlocked('v1'), isTrue);
    expect(find.text('passport.pdf'), findsOneWidget);
    expect(find.text('Taxes'), findsOneWidget);
    expect(core.requests['ls'], {'path': '/', 'id': 'v1', 'key': 'a2V5'});

    await tester.tap(find.byKey(const ValueKey('vault-view-toggle')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('vault-grid')), findsOneWidget);
    await tester.tap(find.text('beach.jpg'));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('photo-viewer-pages')), findsOneWidget);
    expect(core.mediaCommands.last, {
      'op': 'unlock',
      'id': 'v1',
      'key': 'a2V5',
    });
    await tester.pageBack();
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('vault-view-toggle')));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const ValueKey('vault-lock')));
    await tester.pumpAndSettle();
    expect(VaultSession.isUnlocked('v1'), isFalse);
    expect(find.byIcon(Icons.lock_outline), findsWidgets);
    expect(find.text('passport.pdf'), findsNothing);
  });

  testWidgets('creates an HTTP/FTP share and shows its links', (tester) async {
    final core = _VaultCore();
    await tester.pumpWidget(
      MaterialApp(
        home: Builder(
          builder: (context) => Scaffold(
            body: TextButton(
              onPressed: () => sharePublicly(
                context,
                core,
                nativePath: '/storage/emulated/0/DCIM/Photos',
                name: 'Photos',
                isDirectory: true,
              ),
              child: const Text('share'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('share'));
    await tester.pumpAndSettle();
    expect(
      find.byKey(const ValueKey('public-share-create-dialog')),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('public-share-create')));
    await tester.pumpAndSettle();
    expect(core.requests['share-create'], {
      'path': '/storage/emulated/0/DCIM/Photos',
      'name': 'Photos',
      'http': true,
      'ftp': true,
      'expires_in_hours': 0,
      'generate_password': true,
    });
    expect(
      find.byKey(const ValueKey('public-share-links-dialog')),
      findsOneWidget,
    );
    expect(find.text('http://192.168.1.23:8780/s/token123/'), findsOneWidget);
    expect(find.text('Zx9kPq2mWe'), findsOneWidget);
    expect(find.byKey(const ValueKey('public-share-qr')), findsOneWidget);
  });
}
