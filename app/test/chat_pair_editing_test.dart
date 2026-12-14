// Tests VS Code-style paired delimiters, selection wrapping, smart backspace, and auto-indentation in chat_pair_editing.dart.
import 'package:covey/features/chat/chat_pair_editing.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

const _fmt = ChatPairEditing();

TextEditingValue _type(TextEditingValue current, String ch) {
  final s = current.selection;
  final nextText = current.text.replaceRange(s.start, s.end, ch);
  return _fmt.formatEditUpdate(
    current,
    TextEditingValue(
      text: nextText,
      selection: TextSelection.collapsed(offset: s.start + ch.length),
    ),
  );
}

TextEditingValue _backspace(TextEditingValue current) {
  final s = current.selection;
  final nextText = current.text.replaceRange(s.start - 1, s.start, '');
  return _fmt.formatEditUpdate(
    current,
    TextEditingValue(
      text: nextText,
      selection: TextSelection.collapsed(offset: s.start - 1),
    ),
  );
}

void main() {
  test('auto-closes pairs and keeps cursor between them', () {
    for (final (open, close) in const [
      ('(', ')'),
      ('[', ']'),
      ('{', '}'),
      ('"', '"'),
      ("'", "'"),
      ('`', '`'),
    ]) {
      final v = _type(
        const TextEditingValue(
          text: '',
          selection: TextSelection.collapsed(offset: 0),
        ),
        open,
      );
      expect(v.text, '$open$close');
      expect(v.selection, const TextSelection.collapsed(offset: 1));
    }
  });

  test('skips closing delimiter and deletes empty pair on backspace', () {
    var v = _type(
      const TextEditingValue(
        text: '',
        selection: TextSelection.collapsed(offset: 0),
      ),
      '(',
    );
    expect(v.text, '()');
    // Typing closing ')' skips over it instead of duplicating.
    final skipped = _type(v, ')');
    expect(skipped.text, '()');
    expect(skipped.selection, const TextSelection.collapsed(offset: 2));

    // Backspace between empty pair deletes both characters.
    final deleted = _backspace(v);
    expect(deleted.text, '');
    expect(deleted.selection, const TextSelection.collapsed(offset: 0));
  });

  test('does not auto-close apostrophe after a word character', () {
    final v = _type(
      const TextEditingValue(
        text: 'don',
        selection: TextSelection.collapsed(offset: 3),
      ),
      "'",
    );
    expect(v.text, "don'");
    expect(v.selection, const TextSelection.collapsed(offset: 4));
  });

  test('surrounds selection with pairs and keeps selection inside', () {
    final v = _type(
      const TextEditingValue(
        text: 'hello world',
        selection: TextSelection(baseOffset: 0, extentOffset: 5),
      ),
      '"',
    );
    expect(v.text, '"hello" world');
    expect(v.selection, const TextSelection(baseOffset: 1, extentOffset: 6));

    final star = _type(
      const TextEditingValue(
        text: 'bold',
        selection: TextSelection(baseOffset: 0, extentOffset: 4),
      ),
      '*',
    );
    expect(star.text, '*bold*');
    expect(star.selection, const TextSelection(baseOffset: 1, extentOffset: 5));
  });

  test('triple backtick auto-closes fence and expands on Enter', () {
    var v = const TextEditingValue(
      text: '',
      selection: TextSelection.collapsed(offset: 0),
    );
    v = _type(v, '`');
    expect(v.text, '``');
    v = _type(v, '`');
    expect(v.text, '``');
    expect(v.selection.baseOffset, 2);
    v = _type(v, '`');
    expect(v.text, '``````');
    expect(v.selection.baseOffset, 3);
    v = _type(v, '\n');
    expect(v.text, '```\n\n```');
    expect(v.selection.baseOffset, 4);
  });

  test('smart Enter expands brackets, indents, and continues lists', () {
    final braced = _type(
      const TextEditingValue(
        text: '  fn() {}',
        selection: TextSelection.collapsed(offset: 8),
      ),
      '\n',
    );
    expect(braced.text, '  fn() {\n    \n  }');
    expect(braced.selection.baseOffset, 13);

    final bullet = _type(
      const TextEditingValue(
        text: '- first',
        selection: TextSelection.collapsed(offset: 7),
      ),
      '\n',
    );
    expect(bullet.text, '- first\n- ');
    expect(bullet.selection.baseOffset, 10);

    final emptyBullet = _type(bullet, '\n');
    expect(emptyBullet.text, '- first\n');

    final numbered = _type(
      const TextEditingValue(
        text: '1. step',
        selection: TextSelection.collapsed(offset: 7),
      ),
      '\n',
    );
    expect(numbered.text, '1. step\n2. ');
  });

  test('leaves multi-character pastes unchanged', () {
    const oldVal = TextEditingValue(
      text: '',
      selection: TextSelection.collapsed(offset: 0),
    );
    const pasted = TextEditingValue(
      text: 'foo(bar)',
      selection: TextSelection.collapsed(offset: 8),
    );
    expect(_fmt.formatEditUpdate(oldVal, pasted), pasted);
  });
}
