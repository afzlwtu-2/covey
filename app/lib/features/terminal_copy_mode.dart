/// Notices when tmux (local, or another tmux running over SSH inside it) is in copy mode and
/// shows how to move, select, copy and paste; also keeps touch from starting the terminal
/// widget's own text selection, which tmux cannot copy.
library;

import 'dart:async';

import 'package:flutter/gestures.dart' show PointerDeviceKind;
import 'package:material_ui/material_ui.dart';
import 'package:xterm3/xterm.dart';

import 'terminal_font.dart';

final _positionIndicator = RegExp(r'\[\d+/\d+\]\s*$');

/// Whether the screen shows tmux's copy-mode position indicator (`[12/3456]` at the right
/// end of a pane's first row). Reading the screen, rather than asking tmux, also catches a
/// tmux that runs over SSH inside the local one, whose state the local tmux cannot see.
bool tmuxCopyModeVisible(Terminal terminal) {
  if (!terminal.isUsingAltBuffer) return false;
  final lines = terminal.buffer.lines;
  final top = (lines.length - terminal.viewHeight).clamp(0, lines.length);
  // The first row of the screen, and the next one when a status line or a pane border sits on top.
  for (var i = top; i < lines.length && i < top + 2; i++) {
    if (_positionIndicator.hasMatch(lines[i].toString().trimRight())) {
      return true;
    }
  }
  return false;
}

/// Watches one terminal for copy mode and drops text selections that touch started.
class TerminalCopyModeWatcher {
  TerminalCopyModeWatcher(this.terminal) {
    terminal.addListener(_schedule);
    controller.addListener(_dropTouchSelection);
  }

  final Terminal terminal;
  final TerminalController controller = TerminalController();
  final ValueNotifier<bool> copyMode = ValueNotifier(false);

  /// The kind of the pointer that last went down on the terminal.
  PointerDeviceKind? lastPointerKind;

  /// Set when a held finger asked for a selection: its movement scrolls instead.
  bool heldTouchScrolls = false;
  double _heldScrollRemainder = 0;
  Timer? _check;
  bool _disposed = false;

  void _schedule() {
    if (_disposed) return;
    _check ??= Timer(const Duration(milliseconds: 120), () {
      _check = null;
      if (!_disposed) copyMode.value = tmuxCopyModeVisible(terminal);
    });
  }

  // A finger drag or long press would select text in the widget, which looks like tmux's
  // selection but is not: tmux's y cannot copy it. Touch scrolls instead; a mouse still selects.
  void _dropTouchSelection() {
    if (controller.selection == null) return;
    final kind = lastPointerKind;
    if (kind == PointerDeviceKind.touch || kind == PointerDeviceKind.stylus) {
      controller.clearSelection();
      heldTouchScrolls = true;
    }
  }

  /// A new finger on the terminal.
  void pointerDown(PointerDeviceKind kind) {
    lastPointerKind = kind;
    heldTouchScrolls = false;
    _heldScrollRemainder = 0;
  }

  /// After a long press the long-press recognizer owns the finger, so the terminal would not
  /// scroll; send the drag to the program as wheel steps, as a plain drag does.
  void heldTouchMoved(
    double dy,
    double lineHeight, {
    CellOffset at = const CellOffset(0, 0),
  }) {
    if (!heldTouchScrolls || lineHeight <= 0) return;
    _heldScrollRemainder += dy;
    while (_heldScrollRemainder.abs() >= lineHeight) {
      final fingerDown = _heldScrollRemainder > 0;
      _heldScrollRemainder -= fingerDown ? lineHeight : -lineHeight;
      // Moving the finger down shows older lines, like a wheel turned up.
      final button = fingerDown
          ? TerminalMouseButton.wheelUp
          : TerminalMouseButton.wheelDown;
      if (!terminal.mouseInput(button, TerminalMouseButtonState.down, at)) {
        // No mouse reporting (a plain shell): there is nothing to scroll in the program.
        _heldScrollRemainder = 0;
        return;
      }
    }
  }

  void dispose() {
    _disposed = true;
    _check?.cancel();
    terminal.removeListener(_schedule);
    controller.removeListener(_dropTouchSelection);
    controller.dispose();
    copyMode.dispose();
  }
}

/// The strip shown over the bottom of the terminal while tmux is in copy mode.
class TmuxCopyModeHint extends StatelessWidget {
  const TmuxCopyModeHint({
    super.key,
    required this.background,
    required this.foreground,
    required this.accent,
  });

  final Color background;
  final Color foreground;
  final Color accent;

  @override
  Widget build(BuildContext context) {
    TextSpan key(String k) => TextSpan(
      text: k,
      style: TextStyle(color: accent, fontWeight: FontWeight.w700),
    );
    const sep = TextSpan(text: '  ·  ');
    return Semantics(
      label: 'tmux copy mode',
      child: Container(
        key: const ValueKey('tmux-copy-mode-hint'),
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 6),
        decoration: BoxDecoration(
          color: background,
          borderRadius: BorderRadius.circular(8),
          border: Border.all(color: accent.withValues(alpha: 0.6), width: 0.8),
        ),
        child: Text.rich(
          TextSpan(
            style: TextStyle(
              fontFamily: kTerminalFontFamily,
              fontSize: 11.5,
              height: 1.35,
              color: foreground,
            ),
            children: [
              key('COPY MODE'),
              sep,
              key('h j k l'),
              const TextSpan(text: ' move (hold to repeat)'),
              sep,
              key('v'),
              const TextSpan(text: ' or '),
              key('Space'),
              const TextSpan(text: ' select'),
              sep,
              key('y'),
              const TextSpan(text: ' copy to phone'),
              sep,
              key('q'),
              const TextSpan(text: ' quit'),
              const TextSpan(text: '\n'),
              const TextSpan(text: 'Paste: '),
              key('Ctrl ↗ clipboard'),
              const TextSpan(text: ' or '),
              key('^B ]'),
              const TextSpan(text: ' (tmux buffer; '),
              key('^B ^B ]'),
              const TextSpan(text: ' in tmux over SSH)'),
            ],
          ),
        ),
      ),
    );
  }
}
