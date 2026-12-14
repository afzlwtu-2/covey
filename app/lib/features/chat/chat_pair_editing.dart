// Adds VS Code-style paired delimiters, selection wrapping, smart backspace, and auto-indentation while typing.
import 'package:flutter/services.dart';

class ChatPairEditing extends TextInputFormatter {
  const ChatPairEditing();

  static const _pairs = {
    '(': ')',
    '[': ']',
    '{': '}',
    '"': '"',
    "'": "'",
    '`': '`',
  };
  static const _surroundOnly = {'*': '*', '~': '~'};
  static const _openBrackets = {'(', '[', '{'};
  static final _word = RegExp(r'[\p{L}\p{N}_]', unicode: true);
  static final _indent = RegExp(r'^[ \t]*');
  static final _bulletLine = RegExp(r'^([ \t]*)([-*+])(\s+\[[ xX]\])?(\s+)(.*)$');
  static final _numberedLine = RegExp(r'^([ \t]*)(\d+)([.)])(\s+)(.*)$');

  @override
  TextEditingValue formatEditUpdate(
    TextEditingValue oldValue,
    TextEditingValue newValue,
  ) {
    final selection = oldValue.selection;
    final text = oldValue.text;
    if (!selection.isValid ||
        selection.end > text.length ||
        !newValue.selection.isCollapsed ||
        !newValue.composing.isCollapsed) {
      return newValue;
    }
    final start = selection.start;
    final end = selection.end;
    final before = text.substring(0, start);
    final after = text.substring(end);
    final at = newValue.selection.end;
    final previous = before.isEmpty ? '' : before[before.length - 1];
    final next = after.isEmpty ? '' : after[0];

    // Smart backspace: deleting the opening delimiter of an empty pair removes both.
    if (selection.isCollapsed &&
        start > 0 &&
        _pairs[previous] == next &&
        at == start - 1 &&
        newValue.text == text.replaceRange(start - 1, start, '')) {
      return newValue.copyWith(
        text: text.replaceRange(start - 1, start + 1, ''),
      );
    }

    // Only intercept single-character typed insertions (never pastes or programmatic edits).
    if (at != start + 1 ||
        newValue.text.length != before.length + after.length + 1 ||
        !newValue.text.startsWith(before) ||
        !newValue.text.endsWith(after)) {
      return newValue;
    }

    final typed = newValue.text[start];

    // Auto-overtype: typing the closing delimiter already right after the cursor skips over it.
    if (selection.isCollapsed && typed == next && _pairs.containsValue(typed)) {
      return newValue.copyWith(text: text);
    }

    // Triple-backtick fenced code block: typing the 3rd ` after `` auto-closes with ```.
    if (selection.isCollapsed &&
        typed == '`' &&
        before.endsWith('``') &&
        !before.endsWith('```') &&
        !after.startsWith('`')) {
      return TextEditingValue(
        text: '$before````$after',
        selection: TextSelection.collapsed(offset: at),
      );
    }

    // Smart Enter: bracket/fence expansion, list continuation, and auto-indentation.
    if (typed == '\n' && selection.isCollapsed) {
      return _handleEnter(before, after, at, previous, next, newValue);
    }

    // Surround a non-empty selection with paired delimiters (including * and ~).
    if (!selection.isCollapsed) {
      final close = _pairs[typed] ?? _surroundOnly[typed];
      if (close == null) return newValue;
      final selected = text.substring(start, end);
      return TextEditingValue(
        text: '$before$typed$selected$close$after',
        selection: TextSelection(
          baseOffset: at,
          extentOffset: at + selected.length,
        ),
      );
    }

    // Auto-close paired delimiters at a collapsed cursor, avoiding apostrophes and mid-word quotes.
    final close = _pairs[typed];
    if (close == null ||
        _word.hasMatch(next) ||
        (typed == close && (_word.hasMatch(previous) || previous == r'\'))) {
      return newValue;
    }
    return TextEditingValue(
      text: '$before$typed$close$after',
      selection: TextSelection.collapsed(offset: at),
    );
  }

  TextEditingValue _handleEnter(
    String before,
    String after,
    int at,
    String previous,
    String next,
    TextEditingValue fallback,
  ) {
    final lineStart = before.lastIndexOf('\n') + 1;
    final line = before.substring(lineStart);
    final indent = _indent.stringMatch(line)!;

    // Expand between matching brackets: {|} -> {\n  |\n}
    if (previous != next && _pairs[previous] == next) {
      return TextEditingValue(
        text: '$before\n$indent  \n$indent$after',
        selection: TextSelection.collapsed(offset: at + indent.length + 2),
      );
    }

    // Expand inside a fenced code block: ```lang|``` -> ```lang\n|\n```
    if (line.trimLeft().startsWith('```') && after.startsWith('```')) {
      return TextEditingValue(
        text: '$before\n$indent\n$indent$after',
        selection: TextSelection.collapsed(offset: at + indent.length),
      );
    }

    // Increase indentation right after an opening bracket at end of line.
    final trimmed = line.trimRight();
    if (trimmed.isNotEmpty &&
        _openBrackets.contains(trimmed[trimmed.length - 1])) {
      return TextEditingValue(
        text: '$before\n$indent  $after',
        selection: TextSelection.collapsed(offset: at + indent.length + 2),
      );
    }

    // Continue or exit Markdown bullet / task lists.
    final bullet = _bulletLine.firstMatch(line);
    if (bullet != null && (after.isEmpty || after.startsWith('\n'))) {
      final lead = bullet.group(1)!;
      final marker = bullet.group(2)!;
      final task = bullet.group(3);
      final gap = bullet.group(4)!;
      final body = bullet.group(5)!;
      if (body.trim().isEmpty) {
        final cleared = before.substring(0, lineStart) + lead;
        return TextEditingValue(
          text: '$cleared$after',
          selection: TextSelection.collapsed(offset: cleared.length),
        );
      }
      final nextPrefix = '$lead$marker${task != null ? ' [ ]' : ''}$gap';
      return TextEditingValue(
        text: '$before\n$nextPrefix$after',
        selection: TextSelection.collapsed(offset: at + nextPrefix.length),
      );
    }

    // Continue or exit Markdown numbered lists.
    final numbered = _numberedLine.firstMatch(line);
    if (numbered != null && (after.isEmpty || after.startsWith('\n'))) {
      final lead = numbered.group(1)!;
      final numVal = int.tryParse(numbered.group(2)!);
      final punct = numbered.group(3)!;
      final gap = numbered.group(4)!;
      final body = numbered.group(5)!;
      if (numVal != null) {
        if (body.trim().isEmpty) {
          final cleared = before.substring(0, lineStart) + lead;
          return TextEditingValue(
            text: '$cleared$after',
            selection: TextSelection.collapsed(offset: cleared.length),
          );
        }
        final nextPrefix = '$lead${numVal + 1}$punct$gap';
        return TextEditingValue(
          text: '$before\n$nextPrefix$after',
          selection: TextSelection.collapsed(offset: at + nextPrefix.length),
        );
      }
    }

    // Preserve current line's indentation on plain Enter.
    if (indent.isNotEmpty) {
      return TextEditingValue(
        text: '$before\n$indent$after',
        selection: TextSelection.collapsed(offset: at + indent.length),
      );
    }
    return fallback;
  }
}
