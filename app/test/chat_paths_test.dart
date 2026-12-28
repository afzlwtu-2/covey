// Checks which inline code in a chat reads as a path, how chat credential and file links resolve, and where Files opens a path an agent named.
import 'dart:async';
import 'dart:io';

import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_link_target.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/features/chat/markdown.dart';
import 'package:covey/features/chat/port_forward.dart';
import 'package:covey/features/phone_files.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _LinkTestClient extends ChatClient {
  _LinkTestClient({required this.items, required this.cwd})
    : super('/nonexistent/chat.sock');

  final List<Map<String, dynamic>> items;
  final String cwd;
  bool locked = true;
  final calls = <String>[];

  Map<String, dynamic> get info => {
    'id': 'c1',
    'provider': 'claude',
    'provider_name': 'Claude Code',
    'title': 'Link test',
    'cwd': cwd,
    'status': 'idle',
    'interaction': 'attended',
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
    calls.add('$method $path');
    if (path == '/sessions/c1/events') {
      if (query?['after'] == '0') {
        return {'seq': 1, 'reset': true, 'info': info, 'items': items};
      }
      return Completer<dynamic>().future;
    }
    if (path == '/accounts') {
      return {'mode': 'attended', 'accounts': const []};
    }
    if (path == '/sessions/c1/processes') {
      return {'count': 0, 'items': const []};
    }
    if (path == '/hub') {
      return {
        'home': '/home/u',
        'secrets_dir': '/home/u/.config/agent-secrets',
        'rules': const [],
        'memories': const [],
        'guides': const [],
        'sessions': const [],
        'mcp': const [],
        'credentials': const [],
        'warnings': const [],
        'store': {'exists': true, 'unlocked': !locked},
      };
    }
    if (path == '/hub/secrets') {
      return {
        'entries': [
          {
            'name': 'cloudflare/dns-api-token',
            'kind': 'token',
            'updated': 1,
          },
        ],
        'leases': const [],
      };
    }
    if (path == '/hub/secrets/item') {
      if (locked) {
        throw ChatError('hub_locked', 'Locked: enter your PIN');
      }
      return {'entry': const {}, 'value': 'c2VjcmV0LXRva2VuLXZhbHVl'};
    }
    if (path == '/hub/secrets/unlock') {
      locked = false;
      return {'ok': true};
    }
    if (path == '/hub/mcp') {
      throw ChatError('404', 'not found');
    }
    return const {};
  }
}

Future<void> _tapSpanText(WidgetTester tester, String text) async {
  final finder = find.text(text);
  expect(finder, findsOneWidget);
  await tester.tapAt(tester.getTopLeft(finder) + const Offset(12, 8));
}

Future<void> _pumpChat(
  WidgetTester tester,
  _LinkTestClient client, {
  required double width,
}) async {
  tester.view.physicalSize = Size(width, 900);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final thread = ChatThread(client, null, 'c1');
  await tester.pumpWidget(
    MaterialApp(
      home: ChatThreadView(
        thread: thread,
        hostName: (_) => 'This device',
        onClose: () {},
      ),
    ),
  );
  addTearDown(() async {
    await tester.pumpWidget(const SizedBox());
    thread.dispose();
  });
  for (var i = 0; i < 6; i++) {
    await tester.pump(const Duration(milliseconds: 80));
  }
}

void main() {
  test('paths in inline code are recognised, commands and URLs are not', () {
    for (final p in [
      '/etc/hosts',
      '~/notes',
      './run.sh',
      '../x/y',
      'lib/main.dart',
      'lib/main.dart:42',
      'app/lib/',
      'cloudflare/dns-api-token',
    ]) {
      expect(looksLikePath(p), isTrue, reason: p);
    }
    for (final p in [
      'git status',
      'https://example.com/a',
      'main.dart',
      'foo',
      '/',
      '~',
      r'$HOME/x',
      'a|b/c',
    ]) {
      expect(looksLikePath(p), isFalse, reason: p);
    }
  });

  test('credential links and paths are classified accurately', () {
    expect(credentialRefFromLink('credential:cloudflare/dns-api-token'), (
      isCredential: true,
      name: 'cloudflare/dns-api-token',
    ));
    expect(credentialRefFromLink('secret:ssh-creds/dubai'), (
      isCredential: true,
      name: 'ssh-creds/dubai',
    ));
    expect(
      credentialRefFromLink('~/.config/agent-secrets/cloudflare/dns-api-token'),
      (isCredential: true, name: 'cloudflare/dns-api-token'),
    );
    expect(
      credentialRefFromLink(
        'file:///home/afzl/.afzl-covey/secrets/github/token',
      ),
      (isCredential: true, name: 'github/token'),
    );
    expect(credentialRefFromLink('~/.afzl-covey/secrets.enc'), (
      isCredential: true,
      name: null,
    ));
    expect(credentialRefFromLink('/tmp/photo.png'), (
      isCredential: false,
      name: null,
    ));
  });

  test('hub credential name matching handles direct and prefixed forms', () {
    const known = ['cloudflare/dns-api-token', 'ssh-creds/ubuntu@dubai'];
    expect(
      matchHubCredentialName('cloudflare/dns-api-token', known),
      'cloudflare/dns-api-token',
    );
    expect(
      matchHubCredentialName('credentials/cloudflare/dns-api-token', known),
      'cloudflare/dns-api-token',
    );
    expect(
      matchHubCredentialName(
        '/home/u/.config/agent-secrets/ssh-creds/ubuntu@dubai',
        known,
        secretsDir: '/home/u/.config/agent-secrets',
      ),
      'ssh-creds/ubuntu@dubai',
    );
    expect(matchHubCredentialName('lib/main.dart', known), isNull);
  });

  test('cleanChatPath and fileInRoots preserve file names', () {
    expect(
      cleanChatPath('file:///tmp/my%20photo.png#L1'),
      '/tmp/my photo.png',
    );
    final laptop = [
      {'id': 'home', 'path': '/home/me'},
      {'id': 'filesystem', 'path': '/'},
    ];
    expect(fileInRoots('/home/me/Pictures/shot.png', laptop), (
      root: 'home',
      path: 'Pictures/shot.png',
    ));
    expect(fileInRoots('~/Pictures/shot.png', laptop), (
      root: 'home',
      path: 'Pictures/shot.png',
    ));
  });

  test('loopback links are recognised', () {
    expect(isLoopbackUri(Uri.parse('http://localhost:8080/x')), isTrue);
    expect(isLoopbackUri(Uri.parse('http://127.0.0.1:3000')), isTrue);
    expect(isLoopbackUri(Uri.parse('http://[::1]:3000')), isTrue);
    expect(isLoopbackUri(Uri.parse('https://example.com')), isFalse);
  });

  group('folderInRoots', () {
    final laptop = [
      {'id': 'home', 'path': '/home/me'},
      {'id': 'filesystem', 'path': '/'},
    ];
    final phone = [
      {'id': 'internal', 'native_path': '/storage/emulated/0'},
      {'id': 'termux_home', 'native_path': '/data/data/com.termux/files/home'},
    ];
    test('the longest matching root wins and a file opens its folder', () {
      expect(folderInRoots('/home/me/src/app/main.go', laptop), (
        root: 'home',
        path: 'src/app',
      ));
      expect(folderInRoots('/etc/nginx/', laptop), (
        root: 'filesystem',
        path: 'etc/nginx',
      ));
      expect(folderInRoots('/home/me', laptop), (root: 'home', path: ''));
    });
    test('home and sdcard spellings map to their roots', () {
      expect(folderInRoots('~/notes/a.txt', laptop), (
        root: 'home',
        path: 'notes',
      ));
      expect(folderInRoots('~/x', phone), (root: 'termux_home', path: 'x'));
      expect(folderInRoots('/sdcard/Download', phone), (
        root: 'internal',
        path: 'Download',
      ));
    });
    test('paths outside every root or escaping one give null', () {
      expect(folderInRoots('/etc/hosts', phone), isNull);
      expect(folderInRoots('/home/me/../../etc', [laptop.first]), isNull);
      expect(folderInRoots('~/x', [laptop.last]), isNull);
    });
  });

  testWidgets(
    'tapping a credential link in chat opens Agent Hub Credentials and asks for PIN (phone)',
    (tester) async {
      final client = _LinkTestClient(
        cwd: '/tmp',
        items: const [
          {
            'id': 'm1',
            'kind': 'text',
            'text': '`cloudflare/dns-api-token`',
          },
        ],
      );
      await _pumpChat(tester, client, width: 390);
      await _tapSpanText(tester, 'cloudflare/dns-api-token');
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 250));
      await tester.pump(const Duration(milliseconds: 250));
      await tester.pump(const Duration(milliseconds: 250));
      expect(find.text('Unlock credentials'), findsOneWidget);
      expect(find.byType(FileManager), findsNothing);
    },
  );

  testWidgets(
    'tapping a credential path in chat opens Agent Hub Credentials and asks for PIN (desktop)',
    (tester) async {
      final client = _LinkTestClient(
        cwd: '/tmp',
        items: const [
          {
            'id': 'm1',
            'kind': 'text',
            'text': '`~/.config/agent-secrets/cloudflare/dns-api-token`',
          },
        ],
      );
      await _pumpChat(tester, client, width: 1200);
      await _tapSpanText(
        tester,
        '~/.config/agent-secrets/cloudflare/dns-api-token',
      );
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 250));
      await tester.pump(const Duration(milliseconds: 250));
      await tester.pump(const Duration(milliseconds: 250));
      expect(find.text('Agent Hub'), findsOneWidget);
      expect(find.text('Unlock credentials'), findsOneWidget);
      expect(find.byType(FileManager), findsNothing);
    },
  );

  testWidgets(
    'tapping a local photo file in chat opens its viewer instead of File Manager',
    (tester) async {
      final dir = Directory.systemTemp.createTempSync('covey_link_test_');
      addTearDown(() => dir.deleteSync(recursive: true));
      final photo = File('${dir.path}/shot.png')..writeAsBytesSync([0, 1, 2]);
      final opened = <String>[];
      chatOpenLocalFileOverride = (p) async => opened.add(p);
      addTearDown(() => chatOpenLocalFileOverride = null);

      final client = _LinkTestClient(
        cwd: dir.path,
        items: [
          {'id': 'm1', 'kind': 'text', 'text': '`${photo.path}`'},
        ],
      );
      await _pumpChat(tester, client, width: 1200);
      await _tapSpanText(tester, photo.path);
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 100));
      expect(opened, [photo.path]);
      expect(find.byType(FileManager), findsNothing);
    },
  );
}
