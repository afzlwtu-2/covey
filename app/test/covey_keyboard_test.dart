import 'package:covey/features/appearance.dart';
import 'package:covey/features/covey_keyboard.dart';
import 'package:covey/features/local_terminal.dart';
import 'package:material_ui/material_ui.dart';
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
    kb.erase();
    expect(kb.editing.text, 'ab');
    set('a😀', 3);
    kb.erase();
    expect(kb.editing.text, 'a');
    set('', 0);
    kb.erase();
    expect(kb.editing.text, '');
    kb.setEditingState(
      const TextEditingValue(
        text: 'abcd',
        selection: TextSelection(baseOffset: 1, extentOffset: 3),
      ),
    );
    kb.erase();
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

  // The owner's report: in an agent chat the band switch closed the Covey keyboard but the
  // system keyboard never opened (the box had told Android its type was `none`), and the way
  // back left no Covey keyboard either.
  testWidgets(
    'the switch opens the system keyboard on the focused box, and the Covey one again',
    (tester) async {
      kb.debugIsAndroid = true;
      kb.useSystemKeyboard = false; // installs Covey's control, as on a phone
      addTearDown(() {
        kb.useSystemKeyboard = true;
        kb.debugIsAndroid = null;
        kb.useSystemKeyboard = false;
      });
      final focus = FocusNode();
      addTearDown(focus.dispose);
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: TextField(
              focusNode: focus,
              controller: TextEditingController(text: 'hi'),
              maxLines: 6,
              textInputAction: TextInputAction.newline,
            ),
          ),
        ),
      );
      focus.requestFocus();
      await tester.pump();
      final log = tester.testTextInput.log;
      Map<String, dynamic> lastClientType() =>
          (log.lastWhere((c) => c.method == 'TextInput.setClient').arguments
                  as List)[1]['inputType']
              as Map<String, dynamic>;
      // With Covey's keyboard the platform hears of the box as `none`, so Android stays shut.
      expect(lastClientType()['name'], 'TextInputType.none');
      expect(kb.visible.value, isTrue);

      log.clear();
      await kb.switchKeyboard();
      await tester.pump();
      final toSystem = log.map((c) => c.method).toList();
      expect(kb.visible.value, isFalse);
      expect(kb.useSystemKeyboard, isTrue);
      expect(focus.hasFocus, isTrue);
      // The box reconnects with its real type and then asks for the keyboard; Android ignores a
      // show for a `none` box, and it has no TextInput.updateConfig.
      expect(toSystem, contains('TextInput.setClient'));
      expect(lastClientType()['name'], 'TextInputType.multiline');
      expect(
        toSystem.lastIndexOf('TextInput.show'),
        greaterThan(toSystem.lastIndexOf('TextInput.setClient')),
      );

      log.clear();
      await kb.switchKeyboard();
      await tester.pump();
      final toCovey = log.map((c) => c.method).toList();
      expect(kb.useSystemKeyboard, isFalse);
      expect(focus.hasFocus, isTrue);
      // Covey's keyboard opens on the same box and types into it…
      expect(kb.visible.value, isTrue);
      expect(kb.editing.text, 'hi');
      // …and the platform forgets the box's type again, so a later tap cannot raise both.
      expect(toCovey, contains('TextInput.hide'));
      expect(lastClientType()['name'], 'TextInputType.none');
    },
  );

  testWidgets(
    'switching back over a terminal that typed through the system keyboard shows no text keyboard',
    (tester) async {
      kb.debugIsAndroid = true;
      kb.useSystemKeyboard = true;
      addTearDown(() {
        kb.debugIsAndroid = null;
        kb.useSystemKeyboard = false;
      });
      await tester.pumpWidget(const MaterialApp(home: SizedBox()));
      // The terminal's own input connection, which it drops on the next frame.
      final connection = TextInput.attach(
        _TerminalInput(),
        const TextInputConfiguration(),
      );
      await kb.switchKeyboard();
      expect(kb.useSystemKeyboard, isFalse);
      expect(kb.visible.value, isFalse);
      connection.close();
      await tester.pump();
      expect(kb.visible.value, isFalse);
    },
  );

  testWidgets(
    'UnexpectedTextKeyboard renders Settings gear icon on 123+ key outside terminal',
    (tester) async {
      tester.view.physicalSize = const Size(360, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      String? fired;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Align(
              alignment: Alignment.bottomCenter,
              child: UnexpectedTextKeyboard(
                config: const TerminalKeyboardConfig(),
                appearance: 'dark',
                amoled: AmoledStyleConfig.defaults(),
                layer: UnexpectedKeyboardLayer.qwerty,
                shift: false,
                capsLock: false,
                ctrl: false,
                fn: false,
                onKey: (token, {isRepeat = false}) => fired = token,
                onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // The 123+ key carries the bottom-right Settings gear glyph (\uE004).
      expect(find.text('123+'), findsWidgets);
      expect(find.text('\uE004'), findsOneWidget);

      // Flicking SE on the 123+ key emits the 'config' token.
      final center = tester.getCenter(find.text('123+').last);
      final gesture = await tester.startGesture(center);
      await gesture.moveBy(const Offset(24, 24));
      await gesture.up();
      await tester.pumpAndSettle();
      expect(fired, 'config');
    },
  );
}

/// Stands in for xterm's text edit: a text input client that is not an app text box.
class _TerminalInput implements TextInputClient {
  @override
  dynamic noSuchMethod(Invocation invocation) => null;
}
