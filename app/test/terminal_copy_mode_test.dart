// Copy-mode detection, the touch-selection guard and held-key repeat on the Covey keyboard.
import 'package:covey/features/appearance.dart';
import 'package:covey/features/local_terminal.dart';
import 'package:covey/features/terminal_copy_mode.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:xterm3/xterm.dart';

Terminal _screen(List<String> rows, {bool alt = true}) {
  final t = Terminal(maxLines: 100);
  t.resize(40, 6);
  if (alt) t.write('\x1b[?1049h');
  for (var i = 0; i < rows.length; i++) {
    t.write('\x1b[${i + 1};1H${rows[i]}');
  }
  return t;
}

void main() {
  test('tmux copy mode is seen from its position indicator', () {
    final pad = ' ' * 26;
    expect(tmuxCopyModeVisible(_screen(['ls -la$pad[0/1234]'])), isTrue);
    // A tmux over SSH inside the local one, below a top status line.
    expect(
      tmuxCopyModeVisible(_screen(['[remote] 0:fish*', 'out$pad  [12/345]'])),
      isTrue,
    );
    expect(tmuxCopyModeVisible(_screen(['ls -la', 'total 8'])), isFalse);
    // Only in the full-screen (alternate) buffer that tmux uses.
    expect(tmuxCopyModeVisible(_screen(['x$pad[0/9]'], alt: false)), isFalse);
    // Text further down the screen is just output.
    expect(
      tmuxCopyModeVisible(_screen(['a', 'b', 'echo "[1/2]"'])),
      isFalse,
    );
  });

  test('the watcher follows the screen and drops touch selections', () async {
    final t = _screen(['prompt']);
    final watch = TerminalCopyModeWatcher(t);
    addTearDown(watch.dispose);
    t.write('\x1b[1;30H[0/42]');
    await Future<void>.delayed(const Duration(milliseconds: 200));
    expect(watch.copyMode.value, isTrue);
    t.write('\x1b[1;30H      ');
    await Future<void>.delayed(const Duration(milliseconds: 200));
    expect(watch.copyMode.value, isFalse);

    final range = BufferRangeLine(
      CellOffset(0, 0),
      CellOffset(4, 0),
    );
    watch.lastPointerKind = PointerDeviceKind.touch;
    watch.controller.setSelection(
      t.buffer.createAnchorFromOffset(range.begin),
      t.buffer.createAnchorFromOffset(range.end),
    );
    expect(watch.controller.selection, isNull);
    watch.lastPointerKind = PointerDeviceKind.mouse;
    watch.controller.setSelection(
      t.buffer.createAnchorFromOffset(range.begin),
      t.buffer.createAnchorFromOffset(range.end),
    );
    expect(watch.controller.selection, isNotNull);
  });

  test('a finger held into a selection scrolls the program instead', () {
    final t = _screen(['x']);
    final sent = <String>[];
    t.onOutput = sent.add;
    t.write('\x1b[?1000h\x1b[?1006h'); // tmux turns on mouse reporting
    final watch = TerminalCopyModeWatcher(t);
    addTearDown(watch.dispose);
    watch.pointerDown(PointerDeviceKind.touch);
    watch.heldTouchMoved(40, 10); // no long press yet: the scroll view handles it
    expect(sent, isEmpty);
    watch.controller.setSelection(
      t.buffer.createAnchorFromOffset(const CellOffset(0, 0)),
      t.buffer.createAnchorFromOffset(const CellOffset(2, 0)),
    );
    expect(watch.heldTouchScrolls, isTrue);
    watch.heldTouchMoved(25, 10); // finger down 2.5 lines: two wheel-up steps
    expect(sent, hasLength(2));
    expect(sent.first, startsWith('\x1b[<64;'));
    watch.heldTouchMoved(-15, 10); // back up past the half line left over
    expect(sent.last, startsWith('\x1b[<65;'));
    watch.pointerDown(PointerDeviceKind.touch);
    expect(watch.heldTouchScrolls, isFalse);
  });

  testWidgets('a held letter repeats and its release sends nothing more', (
    tester,
  ) async {
    final keys = <(String, bool)>[];
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Align(
            alignment: Alignment.bottomCenter,
            child: SizedBox(
              width: 420,
              child: UnexpectedTextKeyboard(
                config: const TerminalKeyboardConfig(
                  rowHeight: 40,
                  showKeyPopup: false,
                ),
                appearance: 'dark',
                amoled: AmoledStyleConfig.defaults(),
                layer: UnexpectedKeyboardLayer.qwerty,
                shift: false,
                capsLock: false,
                ctrl: false,
                fn: false,
                onKey: (token, {isRepeat = false}) =>
                    keys.add((token, isRepeat)),
                onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
              ),
            ),
          ),
        ),
      ),
    );
    final j = find.byKey(const ValueKey('unexpected-key-j'));
    // A tap sends one key on release.
    await tester.tap(j);
    await tester.pump();
    expect(keys, [('j', false)]);
    keys.clear();

    final hold = await tester.startGesture(tester.getCenter(j));
    await tester.pump(const Duration(milliseconds: 200));
    expect(keys, isEmpty);
    for (var i = 0; i < 10; i++) {
      await tester.pump(const Duration(milliseconds: 45));
    }
    await hold.up();
    await tester.pump();
    final repeats = keys.where((k) => k == ('j', true)).length;
    expect(repeats, greaterThanOrEqualTo(5));
    expect(keys.last, (kKeyRepeatEndToken, false));
    expect(keys.where((k) => k == ('j', false)), isEmpty);
  });

  testWidgets('modifiers and Enter do not repeat', (tester) async {
    final keys = <String>[];
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Align(
            alignment: Alignment.bottomCenter,
            child: SizedBox(
              width: 420,
              child: UnexpectedTextKeyboard(
                config: const TerminalKeyboardConfig(
                  rowHeight: 40,
                  showKeyPopup: false,
                ),
                appearance: 'dark',
                amoled: AmoledStyleConfig.defaults(),
                layer: UnexpectedKeyboardLayer.qwerty,
                shift: false,
                capsLock: false,
                ctrl: false,
                fn: false,
                onKey: (token, {isRepeat = false}) => keys.add(token),
                onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
              ),
            ),
          ),
        ),
      ),
    );
    for (final name in ['shift', 'enter']) {
      final key = find.byKey(ValueKey('unexpected-key-$name'));
      expect(key, findsOneWidget);
      keys.clear();
      final hold = await tester.startGesture(tester.getCenter(key));
      await tester.pump(const Duration(milliseconds: 900));
      await hold.up();
      await tester.pump();
      expect(keys, [name], reason: '$name held');
    }
  });
}
