import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:covey/features/phone_files.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'widget_test.dart' show FakeCore;

class _BatchCore extends FakeCore {
  _BatchCore({this.scratch});

  final Directory? scratch;
  final transfers = <List<String>>[];
  final progress = StreamController<Map<String, dynamic>>.broadcast();
  Completer<void>? firstPush;
  final ops = <String, Map<String, dynamic>>{};
  final localOps = <List<Object?>>[];

  @override
  String get downloads => '${scratch!.path}/downloads';

  @override
  Stream<Map<String, dynamic>> get transferProgress => progress.stream;

  @override
  Future<dynamic> localFiles(
    String operation,
    Map<String, dynamic> arguments,
  ) async {
    localOps.add([operation, arguments['path']]);
    if (operation == 'roots') {
      return [
        {
          'id': 'internal',
          'name': 'Internal storage',
          'available': true,
          'native_path': '/storage/emulated/0',
        },
      ];
    }
    if (operation == 'list') {
      return {
        'entries': [
          {'name': 'a.txt', 'path': 'a.txt', 'kind': 'file', 'size': 3},
          {'name': 'b.png', 'path': 'b.png', 'kind': 'file', 'size': 9},
          {
            'name': 'logs.tar.gz',
            'path': 'logs.tar.gz',
            'kind': 'file',
            'size': 99,
          },
        ],
      };
    }
    if (operation == 'upload-source') {
      return {'path': '/storage/emulated/0/${arguments['path']}'};
    }
    return true;
  }

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    switch (arguments.first) {
      case 'peers':
        return [
          {'id': 'source', 'name': 'Source', 'status': 'paired'},
          {'id': 'destination', 'name': 'Destination', 'status': 'paired'},
        ];
      case 'roots':
        return [
          {'id': 'termux_home', 'name': 'Termux Home', 'writable': true},
        ];
      case 'list':
        return {
          'entries': arguments[1] == 'source'
              ? [
                  {'name': 'a.txt', 'path': 'a.txt', 'kind': 'file', 'size': 3},
                  {'name': 'b.png', 'path': 'b.png', 'kind': 'file', 'size': 9},
                ]
              : [
                  {'name': 'Folder', 'path': 'Folder', 'kind': 'directory'},
                ],
        };
      case 'pull':
        transfers.add(arguments);
        return {'source_xxh64': 'receipt'};
      case 'file-push':
        transfers.add(arguments);
        final gate = firstPush;
        firstPush = null;
        await gate?.future;
        return {'files': 1};
    }
    if (arguments.first == 'archive' || arguments.first == 'fs') {
      ops['${arguments[0]} ${arguments[1]}'] = Map<String, dynamic>.from(
        jsonDecode(input!) as Map,
      );
      return {'path': '/storage/emulated/0/out', 'files': 2, 'bytes': 12};
    }
    return super.run(arguments, input: input);
  }
}

void main() {
  testWidgets('copies a selection to a paired device and shows real bytes', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 800);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final gate = Completer<void>();
    final core = _BatchCore()..firstPush = gate;
    addTearDown(core.progress.close);
    await tester.pumpWidget(
      MaterialApp(
        home: FileManager(
          core: core,
          remotePeer: const {'id': 'destination', 'name': 'Destination'},
          remoteRoot: 'termux_home',
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('file-pane-1-select')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('a.txt'));
    await tester.tap(find.text('b.png'));
    await tester.pumpAndSettle();
    expect(find.text('2 selected'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('file-pane-1-copy-selected')));
    await tester.pump();
    expect(core.transfers, hasLength(1));
    core.progress.add({'sent_bytes': 1, 'total_bytes': 3});
    await tester.pump(const Duration(milliseconds: 350));

    final progress = find.descendant(
      of: find.byKey(const ValueKey('file-copy-progress')),
      matching: find.byType(LinearProgressIndicator),
    );
    expect(tester.widget<LinearProgressIndicator>(progress).value, 1 / 3);
    expect(find.text('Copying 1 of 2 · a.txt'), findsOneWidget);
    expect(find.textContaining('Sending to Destination'), findsOneWidget);
    gate.complete();
    await tester.pumpAndSettle();
    expect(core.transfers, [
      [
        'file-push',
        'destination',
        'termux_home',
        '.',
        '/storage/emulated/0/a.txt',
        'copy',
      ],
      [
        'file-push',
        'destination',
        'termux_home',
        '.',
        '/storage/emulated/0/b.png',
        'copy',
      ],
    ]);
    expect(progress, findsNothing);
  });

  testWidgets('drags selected grid items into a folder on another peer', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(1400, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final scratch = Directory.systemTemp.createTempSync(
      'covey-file-manager-test-',
    );
    addTearDown(() => scratch.deleteSync(recursive: true));
    final core = _BatchCore(scratch: scratch);
    addTearDown(core.progress.close);
    await tester.pumpWidget(
      MaterialApp(
        home: FileManager(
          core: core,
          remotePeer: const {'id': 'source', 'name': 'Source'},
          remoteRoot: 'termux_home',
        ),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('file-pane-1-device')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Destination').last);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('file-pane-0-view')));
    await tester.tap(find.byKey(const ValueKey('file-pane-0-select')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('file-pane-0-select-all')));
    await tester.pumpAndSettle();
    final start = tester.getCenter(
      find.byKey(const ValueKey('file-grid-0-a.txt')),
    );
    final end = tester.getCenter(find.text('Folder'));
    await tester.runAsync(() async {
      await tester.dragFrom(start, end - start);
      // Real filesystem staging and removal run asynchronously during this test.
      await tester.pump();
      final deadline = DateTime.now().add(const Duration(seconds: 5));
      while ((core.transfers.length < 4 || scratch.listSync().isNotEmpty) &&
          DateTime.now().isBefore(deadline)) {
        await Future<void>.delayed(const Duration(milliseconds: 10));
      }
    });
    await tester.pumpAndSettle();
    expect(core.transfers, hasLength(4));
    for (final (index, name) in ['a.txt', 'b.png'].indexed) {
      final pull = core.transfers[index * 2];
      expect(pull.take(4), ['pull', 'source', 'termux_home', name]);
      expect(pull[4], endsWith('/$name'));
      expect(core.transfers[index * 2 + 1], [
        'file-push',
        'destination',
        'termux_home',
        'Folder',
        pull[4],
        'copy',
      ]);
    }
    expect(scratch.listSync(), isEmpty);
  });

  testWidgets('select all, compress, rename and extract local items', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(1400, 1000);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final core = _BatchCore();
    await tester.pumpWidget(MaterialApp(home: FileManager(core: core)));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const ValueKey('file-pane-0-select')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('file-pane-0-selection-bar')), findsOne);
    await tester.tap(find.text('a.txt').first);
    await tester.pumpAndSettle();
    expect(find.text('1 selected'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('file-pane-0-select-all')));
    await tester.pumpAndSettle();
    expect(find.text('3 selected'), findsOneWidget);

    await tester.tap(
      find.byKey(const ValueKey('file-pane-0-selection-actions')),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.text('Compress…').last);
    await tester.pumpAndSettle();
    await tester.tap(find.text('TAR.GZ'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('compress-create')));
    await tester.pumpAndSettle();
    expect(core.ops['archive create'], {
      'sources': [
        '/storage/emulated/0/a.txt',
        '/storage/emulated/0/b.png',
        '/storage/emulated/0/logs.tar.gz',
      ],
      'target_dir': '/storage/emulated/0',
      'name': 'Archive',
      'format': 'tar.gz',
    });
    expect(
      find.byKey(const ValueKey('file-pane-0-selection-bar')),
      findsNothing,
    );

    // Item menu: rename and extract.
    final menus = find.byTooltip('File actions');
    await tester.tap(menus.at(2));
    await tester.pumpAndSettle();
    expect(find.text('Extract here'), findsOneWidget);
    await tester.tap(find.text('Extract here'));
    await tester.pumpAndSettle();
    expect(core.ops['archive extract'], {
      'archive': '/storage/emulated/0/logs.tar.gz',
      'target_dir': '/storage/emulated/0',
    });

    await tester.tap(menus.at(0));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Rename'));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('file-name-field')),
      'c.txt',
    );
    await tester.tap(find.byKey(const ValueKey('file-name-ok')));
    await tester.pumpAndSettle();
    expect(core.ops['fs rename'], {
      'path': '/storage/emulated/0/a.txt',
      'name': 'c.txt',
    });

    // Batch recycle uses one confirmation for every selected item.
    await tester.tap(find.byKey(const ValueKey('file-pane-0-select')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('file-pane-0-select-all')));
    await tester.pumpAndSettle();
    await tester.tap(
      find.byKey(const ValueKey('file-pane-0-selection-actions')),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.text('Move to Recycle Bin').last);
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('file-batch-confirm')));
    await tester.pumpAndSettle();
    expect(core.localOps.where((o) => o[0] == 'trash').map((o) => o[1]), [
      'a.txt',
      'b.png',
      'logs.tar.gz',
    ]);
    expect(find.textContaining('Moved to Recycle Bin 3 of 3'), findsOneWidget);
  });
}
