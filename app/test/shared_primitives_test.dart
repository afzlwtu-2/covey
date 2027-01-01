/// Unit and widget tests for Covey's shared formatters, UI dialog/notice helpers, file browser primitives, and shared chat workspace/host/limit widgets.
library;

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'package:covey/core/formatters.dart';
import 'package:covey/core/ui_helpers.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_limits_panel.dart';
import 'package:covey/features/chat/provider_mark.dart';
import 'package:covey/features/file_browser_widgets.dart';

void main() {
  group('core/formatters', () {
    test('formatBytesCompact formats 3-significant-digit binary units', () {
      expect(formatBytesCompact(0), '0 B');
      expect(formatBytesCompact(980), '980 B');
      expect(formatBytesCompact(2048), '2.0 KiB');
      expect(formatBytesCompact(761 * 1024 * 1024), '761 MiB');
      expect(formatBytesCompact(1024 * 1024 * 1024), '1.00 GiB');
    });

    test('formatRateCompact formats speeds cleanly', () {
      expect(formatRateCompact(0.5), '0 B/s');
      expect(formatRateCompact(512), '512 B/s');
      expect(formatRateCompact(1536), '1.5 KiB/s');
      expect(formatRateCompact(2.5 * 1024 * 1024), '2.50 MiB/s');
    });

    test('formatBytesHuman supports binary/decimal and zeroEmpty', () {
      expect(formatBytesHuman(0), '0 B');
      expect(formatBytesHuman(0, zeroEmpty: true), '');
      expect(formatBytesHuman(512), '512 B');
      expect(formatBytesHuman(1536, binary: true), '1.5 KiB');
      expect(formatBytesHuman(1536, binary: false, kbDecimals: 0), '2 KB');
    });

    test('path helpers keep trailing segments readable', () {
      expect(tailPath('/home/afzl/@Projects/mine/covey', 14), '…ts/mine/covey');
      expect(shortPath('/home/afzl/@Projects/mine/covey', segments: 2), '…/mine/covey');
      expect(shortPath('/home/afzl', segments: 3), '/home/afzl');
      expect(pathLeaf('/home/afzl/@Projects/mine/covey'), 'covey');
    });
  });

  group('core/ui_helpers', () {
    testWidgets('showCoveyNotice clamps duration to <= 4s and shows no action', (
      tester,
    ) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Builder(
              builder: (context) => TextButton(
                onPressed: () => showCoveyNotice(
                  context,
                  'Saved changes',
                  duration: const Duration(seconds: 30),
                ),
                child: const Text('Go'),
              ),
            ),
          ),
        ),
      );
      await tester.tap(find.text('Go'));
      await tester.pump();
      expect(find.text('Saved changes'), findsOneWidget);
      final snack = tester.widget<SnackBar>(find.byType(SnackBar));
      expect(snack.action, isNull);
      expect(snack.duration <= const Duration(seconds: 4), isTrue);
    });

    testWidgets('showCoveyConfirm and showCoveyPrompt return user choice', (
      tester,
    ) async {
      bool? confirmed;
      String? prompted;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Builder(
              builder: (context) => Column(
                children: [
                  TextButton(
                    onPressed: () async {
                      confirmed = await showCoveyConfirm(
                        context,
                        title: 'Remove item',
                        message: 'Really remove?',
                        confirmLabel: 'Remove',
                        destructive: true,
                      );
                    },
                    child: const Text('Confirm'),
                  ),
                  TextButton(
                    onPressed: () async {
                      prompted = await showCoveyPrompt(
                        context,
                        title: 'New group',
                        hintText: 'Name',
                        confirmLabel: 'Create',
                      );
                    },
                    child: const Text('Prompt'),
                  ),
                ],
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.text('Confirm'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Remove'));
      await tester.pumpAndSettle();
      expect(confirmed, isTrue);

      await tester.tap(find.text('Prompt'));
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), '  Team Work  ');
      await tester.tap(find.text('Create'));
      await tester.pumpAndSettle();
      expect(prompted, 'Team Work');
    });

    testWidgets(
      'EnterSubmitField submits on hardware Enter and inserts newline on Shift+Enter',
      (tester) async {
        final ctl = TextEditingController();
        addTearDown(ctl.dispose);
        var submits = 0;
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: EnterSubmitField(
                controller: ctl,
                onSubmit: () => submits++,
                builder: (context, focusNode) => TextField(
                  controller: ctl,
                  focusNode: focusNode,
                  minLines: 2,
                  maxLines: 6,
                ),
              ),
            ),
          ),
        );
        await tester.tap(find.byType(TextField));
        await tester.pump();
        await tester.enterText(find.byType(TextField), 'line one');
        await tester.pump();

        // Shift+Enter inserts a newline and does NOT submit.
        await tester.sendKeyDownEvent(LogicalKeyboardKey.shiftLeft);
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await tester.sendKeyUpEvent(LogicalKeyboardKey.shiftLeft);
        await tester.pump();
        expect(submits, 0);
        expect(ctl.text, 'line one\n');

        // Plain Enter submits without adding a newline.
        await tester.sendKeyEvent(LogicalKeyboardKey.enter);
        await tester.pump();
        expect(submits, 1);
        expect(ctl.text, 'line one\n');
      },
    );
  });

  group('file_browser_widgets', () {
    test('sortFileEntries orders folders first, then case-insensitive names', () {
      final sorted = sortFileEntries([
        {'name': 'zeta.txt', 'kind': 'file'},
        {'name': 'Beta', 'kind': 'directory'},
        {'name': 'alpha.txt', 'kind': 'file'},
        {'name': 'alpha-dir', 'kind': 'directory'},
      ]);
      expect(
        sorted.map((e) => e['name']).toList(),
        ['alpha-dir', 'Beta', 'alpha.txt', 'zeta.txt'],
      );
    });

    testWidgets('toggles, breadcrumbs, grid, and empty view render and fire callbacks', (
      tester,
    ) async {
      var grid = false;
      var selecting = false;
      int? tappedDepth;

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Column(
              children: [
                Row(
                  children: [
                    FileViewToggleButton(
                      grid: grid,
                      onToggle: () => grid = !grid,
                    ),
                    FileSelectionToggleButton(
                      selecting: selecting,
                      onToggle: () => selecting = !selecting,
                    ),
                  ],
                ),
                FileBreadcrumbBar(
                  parts: const ['Docs', '2026'],
                  onSelectDepth: (d) => tappedDepth = d,
                ),
                const FileEmptyView(message: 'Empty folder'),
                Expanded(
                  child: FileMediaGridView(
                    itemCount: 2,
                    itemBuilder: (_, i) => Text('Item $i'),
                  ),
                ),
              ],
            ),
          ),
        ),
      );

      await tester.tap(find.byTooltip('Grid view'));
      await tester.tap(find.byTooltip('Select'));
      await tester.tap(find.text('Docs'));
      expect(grid, isTrue);
      expect(selecting, isTrue);
      expect(tappedDepth, 0);
      expect(find.text('Empty folder'), findsOneWidget);
      expect(find.text('Item 0'), findsOneWidget);
      expect(find.text('Item 1'), findsOneWidget);
    });
  });

  group('shared chat UI primitives', () {
    test('agentDisplayName maps canonical agent ids', () {
      expect(agentDisplayName('claude'), 'Claude Code');
      expect(agentDisplayName('codex'), 'Codex');
      expect(agentDisplayName('antigravity'), 'Antigravity');
      expect(agentDisplayName('qwen'), 'Qwen Code');
      expect(kSigninAgentIds, containsAll(['claude', 'codex', 'agy', 'qwen']));
    });

    testWidgets('WorkspaceChipStrip, HostChipStrip, and LimitDetailBar render cleanly', (
      tester,
    ) async {
      String? pickedGroup;
      ChatHost? pickedHost;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                WorkspaceChipStrip(
                  items: const ['Paid', 'Free'],
                  selected: 'Paid',
                  onSelect: (v) => pickedGroup = v,
                ),
                HostChipStrip(
                  hosts: const [
                    ChatHost(null, 'This device'),
                    ChatHost('peer-1', 'POCO X6 Pro'),
                  ],
                  selectedHostId: null,
                  onSelect: (v) => pickedHost = v,
                ),
                const LimitDetailBar(
                  title: '5h',
                  usedPercent: 40,
                  trailingDetail: 'resets in 2h 10m',
                ),
              ],
            ),
          ),
        ),
      );

      await tester.tap(find.text('Free'));
      await tester.tap(find.text('POCO X6 Pro'));
      expect(pickedGroup, 'Free');
      expect(pickedHost?.id, 'peer-1');
      expect(find.textContaining('60% left'), findsOneWidget);
      expect(find.textContaining('resets in 2h 10m'), findsOneWidget);
    });
  });
}
