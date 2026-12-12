// Checks which inline code in a chat reads as a path and where Files opens a path an agent named.
import 'package:covey/features/chat/markdown.dart';
import 'package:covey/features/chat/port_forward.dart';
import 'package:covey/features/phone_files.dart';
import 'package:flutter_test/flutter_test.dart';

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
}
