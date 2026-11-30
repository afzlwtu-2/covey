import 'dart:convert';

import 'package:devicebridge/features/phone_files.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'widget_test.dart' show FakeCore;

class _BatchCore extends FakeCore {
  final ops = <String, Map<String, dynamic>>{};
  final localOps = <List<Object?>>[];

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
    return true;
  }

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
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
