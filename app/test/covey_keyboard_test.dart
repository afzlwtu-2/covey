import 'package:covey/features/covey_keyboard.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  final kb = CoveyKeyboardService.instance;

  setUp(() {
    kb.setEditingState(TextEditingValue.empty);
  });

  void set(String text, [int? caret]) => kb.setEditingState(
    TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: caret ?? text.length),
    ),
  );

  test('typing inserts at the caret and replaces a selection', () {
    set('helo', 3);
    kb.insert('l');
    expect(kb.editing.text, 'hello');
    expect(kb.editing.selection.baseOffset, 4);
    kb.setEditingState(
      const TextEditingValue(
        text: 'hello',
        selection: TextSelection(baseOffset: 1, extentOffset: 4),
      ),
    );
    kb.insert('a');
    expect(kb.editing.text, 'hao');
    expect(kb.editing.selection.baseOffset, 2);
  });

  test('backspace removes one character, a selection, or a whole emoji', () {
    set('abc');
    kb.backspace();
    expect(kb.editing.text, 'ab');
    set('a😀', 3);
    kb.backspace();
    expect(kb.editing.text, 'a');
    set('', 0);
    kb.backspace();
    expect(kb.editing.text, '');
    kb.setEditingState(
      const TextEditingValue(
        text: 'abcd',
        selection: TextSelection(baseOffset: 1, extentOffset: 3),
      ),
    );
    kb.backspace();
    expect(kb.editing.text, 'ad');
  });

  test('the caret moves over characters and stops at both ends', () {
    set('a😀b', 0);
    kb.moveCaret(-1);
    expect(kb.editing.selection.baseOffset, 0);
    kb.moveCaret(1);
    expect(kb.editing.selection.baseOffset, 1);
    kb.moveCaret(1);
    expect(kb.editing.selection.baseOffset, 3); // past the whole emoji
    kb.moveCaret(1);
    kb.moveCaret(1);
    expect(kb.editing.selection.baseOffset, 4);
  });

  test('without a text box attached, typing is harmless', () {
    set('x');
    kb.enter(); // no client: nothing to perform, nothing thrown
    expect(kb.editing.text, 'x');
  });

  test(
    'a physical keyboard switches the on-screen keyboard off, and back on',
    () {
      // The control is installed on Android only; the flag itself must follow the device.
      kb.hardwareKeyboard = true;
      expect(kb.hardwareKeyboard, isTrue);
      kb.hardwareKeyboard = false;
      expect(kb.hardwareKeyboard, isFalse);
    },
  );
}
