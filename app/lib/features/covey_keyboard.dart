import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'keyboard_decoration.dart';

/// Covey's own keyboard for every text box in the app (Termux keeps its terminal keyboard).
///
/// Flutter lets one [TextInputControl] stand in for the platform keyboard: while it is installed
/// the system keyboard never opens, focusing a text box calls [show], and edits go back to the
/// box with [TextInput.updateEditingValue]. It is installed on Android unless the user turned on
/// "Use device keyboard" in Settings.
class CoveyKeyboardService with TextInputControl {
  CoveyKeyboardService._();
  static final instance = CoveyKeyboardService._();

  /// True while a text box wants the keyboard.
  final visible = ValueNotifier<bool>(false);

  /// Bumps whenever the box's text, selection or configuration changes.
  final changes = ValueNotifier<int>(0);

  TextInputClient? _client;
  TextInputConfiguration? config;
  TextEditingValue editing = TextEditingValue.empty;
  bool _installed = false;
  bool _useSystem = false;
  bool _hardware = false;

  bool get useSystemKeyboard => _useSystem;

  /// True while a physical keyboard is attached; the on-screen keyboard is then not used.
  bool get hardwareKeyboard => _hardware;
  set hardwareKeyboard(bool v) {
    if (_hardware == v) return;
    _hardware = v;
    _sync();
  }

  /// Sets the "Use device keyboard" preference and installs or removes the control to match.
  set useSystemKeyboard(bool v) {
    _useSystem = v;
    _sync();
  }

  bool get _wanted =>
      !kIsWeb && Platform.isAndroid && !_useSystem && !_hardware;

  void _sync() {
    if (_wanted == _installed) return;
    _installed = _wanted;
    if (_installed) {
      TextInput.setInputControl(this);
    } else {
      TextInput.restorePlatformInputControl();
      visible.value = false;
      _client = null;
    }
  }

  void _touch() => changes.value++;

  @override
  void attach(TextInputClient client, TextInputConfiguration configuration) {
    _client = client;
    config = configuration;
    _touch();
  }

  @override
  void detach(TextInputClient client) {
    if (_client != client) return;
    _client = null;
    visible.value = false;
  }

  @override
  void show() => visible.value = _client != null;

  @override
  void hide() => visible.value = false;

  @override
  void updateConfig(TextInputConfiguration configuration) {
    config = configuration;
    _touch();
  }

  @override
  void setEditingState(TextEditingValue value) {
    editing = value;
    _touch();
  }

  void _apply(TextEditingValue v) {
    editing = v;
    TextInput.updateEditingValue(v);
    _touch();
  }

  TextSelection get _selection {
    final s = editing.selection;
    if (s.isValid) return s;
    return TextSelection.collapsed(offset: editing.text.length);
  }

  /// Types [text] at the caret, replacing any selection.
  void insert(String text) {
    final s = _selection;
    final next = editing.text.replaceRange(s.start, s.end, text);
    _apply(
      TextEditingValue(
        text: next,
        selection: TextSelection.collapsed(offset: s.start + text.length),
      ),
    );
  }

  /// Deletes the selection, or the character before the caret.
  void backspace() {
    final s = _selection;
    if (!s.isCollapsed) {
      _apply(
        TextEditingValue(
          text: editing.text.replaceRange(s.start, s.end, ''),
          selection: TextSelection.collapsed(offset: s.start),
        ),
      );
      return;
    }
    if (s.start == 0) return;
    final start = _previous(s.start);
    _apply(
      TextEditingValue(
        text: editing.text.replaceRange(start, s.start, ''),
        selection: TextSelection.collapsed(offset: start),
      ),
    );
  }

  int _previous(int offset) {
    final t = editing.text;
    if (offset >= 2 &&
        t.codeUnitAt(offset - 1) & 0xFC00 == 0xDC00 &&
        t.codeUnitAt(offset - 2) & 0xFC00 == 0xD800) {
      return offset - 2;
    }
    return offset - 1;
  }

  int _next(int offset) {
    final t = editing.text;
    if (offset + 1 < t.length &&
        t.codeUnitAt(offset) & 0xFC00 == 0xD800 &&
        t.codeUnitAt(offset + 1) & 0xFC00 == 0xDC00) {
      return offset + 2;
    }
    return offset + 1;
  }

  void moveCaret(int direction) {
    final s = _selection;
    final end = direction < 0 ? s.start : s.end;
    final to = direction < 0
        ? (s.isCollapsed ? (end == 0 ? 0 : _previous(end)) : s.start)
        : (s.isCollapsed
              ? (end >= editing.text.length ? editing.text.length : _next(end))
              : s.end);
    _apply(
      TextEditingValue(
        text: editing.text,
        selection: TextSelection.collapsed(offset: to),
      ),
    );
  }

  Future<void> paste() async {
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    final text = data?.text;
    if (text != null && text.isNotEmpty) insert(text);
  }

  bool get multiline => kind == 'multiline';

  /// The Enter key: a new line in a multiline box, otherwise the box's own action (done, search,
  /// next…), which also moves focus on or closes the keyboard like the system keyboard does.
  void enter() {
    final client = _client;
    final action = config?.inputAction ?? TextInputAction.done;
    if (client == null) return;
    if (action == TextInputAction.newline || multiline) {
      insert('\n');
    } else {
      client.performAction(action);
    }
  }

  TextInputAction get action => config?.inputAction ?? TextInputAction.done;

  String get kind {
    final name = config?.inputType.toJson()['name'] as String? ?? '';
    return name.replaceFirst('TextInputType.', '');
  }

  bool get obscured => config?.obscureText ?? false;
  TextCapitalization get capitalization =>
      config?.textCapitalization ?? TextCapitalization.none;
}

/// Back (the button or the edge swipe) closes an open keyboard before it leaves a screen or
/// the app, like the system keyboard does.
///
/// Flutter offers Back to binding observers in the order they were added, and the app's
/// Navigator adds one when it starts, so [install] must run before the MaterialApp is built
/// (CoveyApp does it in initState) for the keyboard to be asked first.
class KeyboardBackHandler with WidgetsBindingObserver {
  KeyboardBackHandler._();
  static final instance = KeyboardBackHandler._();

  final _closers = <bool Function()>[];
  bool _installed = false;

  void install() {
    if (_installed) return;
    _installed = true;
    WidgetsBinding.instance.addObserver(this);
  }

  void uninstall() {
    if (!_installed) return;
    _installed = false;
    WidgetsBinding.instance.removeObserver(this);
  }

  /// Registers another keyboard (the terminal's) that Back closes first. [close] returns true
  /// when it closed one. Call the returned function to unregister.
  VoidCallback add(bool Function() close) {
    _closers.add(close);
    return () => _closers.remove(close);
  }

  /// True when Back closed a keyboard.
  bool closeKeyboard() {
    final service = CoveyKeyboardService.instance;
    if (service.visible.value) {
      service.hide();
      FocusManager.instance.primaryFocus?.unfocus();
      return true;
    }
    for (final close in _closers.reversed.toList()) {
      if (close()) return true;
    }
    return false;
  }

  @override
  Future<bool> didPopRoute() async => closeKeyboard();
}

/// Wraps the app so the keyboard sits under its content and the content shrinks to make room.
class CoveyKeyboardScope extends StatefulWidget {
  const CoveyKeyboardScope({
    super.key,
    required this.core,
    required this.child,
  });
  final CoreBridge core;
  final Widget child;

  @override
  State<CoveyKeyboardScope> createState() => _CoveyKeyboardScopeState();
}

class _CoveyKeyboardScopeState extends State<CoveyKeyboardScope> {
  final service = CoveyKeyboardService.instance;

  @override
  void initState() {
    super.initState();
    unawaited(KeyboardDecorService.instance.load(widget.core));
    if (!kIsWeb && Platform.isAndroid) {
      service.useSystemKeyboard = false;
      unawaited(_watchHardware());
      unawaited(_load());
      service.visible.addListener(_reveal);
    }
  }

  @override
  void dispose() {
    service.visible.removeListener(_reveal);
    super.dispose();
  }

  static const _channel = MethodChannel('dev.covey/keyboard');

  /// Follows the physical keyboard: attach or remove one and the on-screen keyboard steps
  /// aside or returns, without changing the "Use device keyboard" preference.
  Future<void> _watchHardware() async {
    _channel.setMethodCallHandler((call) async {
      if (call.method == 'hardwareKeyboard') {
        service.hardwareKeyboard = call.arguments == true;
      }
    });
    try {
      service.hardwareKeyboard =
          await _channel.invokeMethod<bool>('hardwareKeyboard') ?? false;
    } catch (_) {}
  }

  Future<void> _load() async {
    try {
      final settings = await widget.core.appSettings();
      final raw =
          (settings['terminal_keyboard_config'] ??
                  settings['termux_keyboard_config'])
              as String?;
      if (raw == null || raw.isEmpty) return;
      final map = jsonDecode(raw) as Map;
      service.useSystemKeyboard = map['use_system_keyboard'] == true;
    } catch (_) {}
  }

  /// Keeps the text box in view once the content has shrunk for the keyboard.
  void _reveal() {
    if (!service.visible.value) return;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      final context = FocusManager.instance.primaryFocus?.context;
      if (context == null || !context.mounted) return;
      final field = context.findAncestorStateOfType<EditableTextState>();
      if (field != null && field.mounted) {
        unawaited(
          Scrollable.ensureVisible(
            field.context,
            alignment: 0.4,
            duration: const Duration(milliseconds: 150),
          ),
        );
      }
    });
  }

  @override
  Widget build(BuildContext context) {
    if (kIsWeb || !Platform.isAndroid) return widget.child;
    final media = MediaQuery.of(context);
    return ValueListenableBuilder<bool>(
      valueListenable: service.visible,
      builder: (context, open, _) => Column(
        children: [
          Expanded(
            child: MediaQuery(
              data: open
                  ? media.copyWith(
                      padding: media.padding.copyWith(bottom: 0),
                      viewPadding: media.viewPadding.copyWith(bottom: 0),
                    )
                  : media,
              child: widget.child,
            ),
          ),
          if (open)
            MediaQuery(
              data: media.copyWith(viewInsets: EdgeInsets.zero),
              child: const CoveyKeyboard(),
            ),
        ],
      ),
    );
  }
}

enum _Layer { letters, symbols, moreSymbols, numbers }

enum _Shift { off, once, caps }

class CoveyKeyboard extends StatefulWidget {
  const CoveyKeyboard({super.key});

  @override
  State<CoveyKeyboard> createState() => _CoveyKeyboardState();
}

class _CoveyKeyboardState extends State<CoveyKeyboard> {
  final service = CoveyKeyboardService.instance;
  _Layer layer = _Layer.letters;
  _Shift shift = _Shift.off;
  Timer? _repeat;
  String? _lastKind;

  @override
  void initState() {
    super.initState();
    service.changes.addListener(_changed);
    _adopt();
  }

  @override
  void dispose() {
    _repeat?.cancel();
    service.changes.removeListener(_changed);
    super.dispose();
  }

  /// A new text box picks its own starting layer: digits for number and phone boxes.
  void _adopt() {
    final kind = service.kind;
    if (kind == _lastKind) return;
    _lastKind = kind;
    layer = switch (kind) {
      'number' || 'phone' => _Layer.numbers,
      _ => _Layer.letters,
    };
    _autoShift();
  }

  void _changed() {
    if (!mounted) return;
    setState(() {
      _adopt();
      _autoShift();
    });
  }

  /// Capitalises like the system keyboard: the first letter of a sentence or word, per the box.
  void _autoShift() {
    if (shift == _Shift.caps || layer != _Layer.letters) return;
    final cap = service.capitalization;
    if (cap == TextCapitalization.none || service.obscured) {
      shift = _Shift.off;
      return;
    }
    final text = service.editing.text;
    final at = service.editing.selection.isValid
        ? service.editing.selection.start
        : text.length;
    final before = at <= text.length ? text.substring(0, at) : text;
    bool on;
    switch (cap) {
      case TextCapitalization.characters:
        on = true;
      case TextCapitalization.words:
        on = before.isEmpty || RegExp(r'\s$').hasMatch(before);
      case TextCapitalization.sentences:
        on = before.trim().isEmpty || RegExp(r'[.!?]\s+$').hasMatch(before);
      case TextCapitalization.none:
        on = false;
    }
    shift = on ? _Shift.once : _Shift.off;
  }

  void _type(String ch) {
    HapticFeedback.selectionClick();
    final letter =
        layer == _Layer.letters && ch.toLowerCase() != ch.toUpperCase();
    service.insert(letter && shift != _Shift.off ? ch.toUpperCase() : ch);
    if (shift == _Shift.once) shift = _Shift.off;
  }

  void _startRepeat() {
    service.backspace();
    HapticFeedback.selectionClick();
    _repeat?.cancel();
    _repeat = Timer(const Duration(milliseconds: 380), () {
      _repeat = Timer.periodic(
        const Duration(milliseconds: 55),
        (_) => service.backspace(),
      );
    });
  }

  void _stopRepeat() {
    _repeat?.cancel();
    _repeat = null;
  }

  /// Reading-order position of the next key, for the RGB key backlight.
  int _keyIndex = 0;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final bottom = MediaQuery.paddingOf(context).bottom;
    _keyIndex = 0;
    return TextFieldTapRegion(
      child: ExcludeFocus(
        child: KeyboardDecorFrame(
          child: Material(
            key: const ValueKey('covey-keyboard'),
            color: cs.surfaceContainerHigh,
            elevation: 6,
            child: Padding(
              padding: EdgeInsets.fromLTRB(4, 4, 4, 4 + bottom),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [_toolbar(cs), ..._rows(cs)],
              ),
            ),
          ),
        ),
      ),
    );
  }

  Widget _toolbar(ColorScheme cs) => SizedBox(
    height: 40,
    child: Row(
      children: [
        _tool(
          Icons.keyboard_arrow_left,
          'Move left',
          () => service.moveCaret(-1),
        ),
        _tool(
          Icons.keyboard_arrow_right,
          'Move right',
          () => service.moveCaret(1),
        ),
        _tool(Icons.content_paste, 'Paste', () => unawaited(service.paste())),
        const Spacer(),
        Text(
          'Covey keyboard',
          style: TextStyle(color: cs.onSurfaceVariant, fontSize: 12),
        ),
        const Spacer(),
        _tool(Icons.keyboard_hide_outlined, 'Hide keyboard', () {
          service.hide();
          FocusManager.instance.primaryFocus?.unfocus();
        }),
      ],
    ),
  );

  // No tooltip: the keyboard sits above the Navigator, so there is no Overlay for it.
  Widget _tool(IconData icon, String label, VoidCallback onTap) => Semantics(
    button: true,
    label: label,
    child: InkResponse(
      onTap: onTap,
      radius: 22,
      child: SizedBox(width: 44, height: 40, child: Icon(icon, size: 20)),
    ),
  );

  List<Widget> _rows(ColorScheme cs) {
    switch (layer) {
      case _Layer.numbers:
        return [
          _row([_k('1'), _k('2'), _k('3'), _backspace(cs, flex: 10)]),
          _row([_k('4'), _k('5'), _k('6'), _k('.')]),
          _row([_k('7'), _k('8'), _k('9'), _k('-')]),
          _row([_k('+'), _k('0'), _k(','), _enter(cs, flex: 10)]),
        ];
      case _Layer.symbols:
        return [
          _row([for (final c in '1234567890'.split('')) _k(c)]),
          _row([for (final c in '@#\$%&-+()'.split('')) _k(c)]),
          _row([
            _fn('=\\<', () => setState(() => layer = _Layer.moreSymbols)),
            for (final c in '*"\':;!?'.split('')) _k(c),
            _backspace(cs),
          ]),
          _bottom(cs, 'ABC', () => setState(() => layer = _Layer.letters)),
        ];
      case _Layer.moreSymbols:
        return [
          _row([for (final c in '1234567890'.split('')) _k(c)]),
          _row([for (final c in '~`|^_={}[]'.split('')) _k(c)]),
          _row([
            _fn('?!#', () => setState(() => layer = _Layer.symbols)),
            for (final c in '\\/<>€£¥'.split('')) _k(c),
            _backspace(cs),
          ]),
          _bottom(cs, 'ABC', () => setState(() => layer = _Layer.letters)),
        ];
      case _Layer.letters:
        return [
          _row([for (final c in 'qwertyuiop'.split('')) _k(c)]),
          _row([for (final c in 'asdfghjkl'.split('')) _k(c)], inset: 0.5),
          _row([
            _shiftKey(cs),
            for (final c in 'zxcvbnm'.split('')) _k(c),
            _backspace(cs),
          ]),
          _bottom(cs, '?123', () => setState(() => layer = _Layer.symbols)),
        ];
    }
  }

  Widget _row(List<Widget> keys, {double inset = 0}) => SizedBox(
    height: 46,
    child: Row(
      children: [
        if (inset > 0) Spacer(flex: (inset * 10).round()),
        ...keys,
        if (inset > 0) Spacer(flex: (inset * 10).round()),
      ],
    ),
  );

  Widget _bottom(ColorScheme cs, String switchLabel, VoidCallback onSwitch) {
    final kind = service.kind;
    return _row([
      _fn(switchLabel, onSwitch, flex: 15),
      if (kind == 'emailAddress') _k('@') else _k(','),
      Expanded(
        flex: 40,
        child: _keyBox(
          cs: cs,
          onTap: () {
            HapticFeedback.selectionClick();
            service.insert(' ');
          },
          child: const Icon(Icons.space_bar),
        ),
      ),
      if (kind == 'url') _k('/') else _k('.'),
      _enter(cs),
    ]);
  }

  Widget _k(String ch) => Expanded(
    flex: 10,
    child: _keyBox(
      cs: Theme.of(context).colorScheme,
      onTap: () => setState(() => _type(ch)),
      child: Text(
        layer == _Layer.letters && shift != _Shift.off ? ch.toUpperCase() : ch,
        style: const TextStyle(fontSize: 20),
      ),
    ),
  );

  Widget _fn(String label, VoidCallback onTap, {int flex = 15}) => Expanded(
    flex: flex,
    child: _keyBox(
      cs: Theme.of(context).colorScheme,
      onTap: onTap,
      dim: true,
      child: Text(label, style: const TextStyle(fontSize: 14)),
    ),
  );

  Widget _shiftKey(ColorScheme cs) => Expanded(
    flex: 15,
    child: _keyBox(
      cs: cs,
      dim: shift == _Shift.off,
      active: shift != _Shift.off,
      onTap: () => setState(
        () => shift = switch (shift) {
          _Shift.off => _Shift.once,
          _Shift.once => _Shift.caps,
          _Shift.caps => _Shift.off,
        },
      ),
      child: Icon(
        shift == _Shift.caps ? Icons.keyboard_capslock : Icons.arrow_upward,
        size: 22,
      ),
    ),
  );

  Widget _backspace(ColorScheme cs, {int flex = 15}) => Expanded(
    flex: flex,
    child: Listener(
      onPointerDown: (_) => _startRepeat(),
      onPointerUp: (_) => _stopRepeat(),
      onPointerCancel: (_) => _stopRepeat(),
      child: _keyBox(
        cs: cs,
        dim: true,
        onTap: null,
        child: const Icon(Icons.backspace_outlined, size: 22),
      ),
    ),
  );

  Widget _enter(ColorScheme cs, {int flex = 15}) {
    final icon = switch (service.action) {
      TextInputAction.search => Icons.search,
      TextInputAction.next => Icons.arrow_forward,
      TextInputAction.send => Icons.send,
      TextInputAction.go => Icons.arrow_forward,
      TextInputAction.newline => Icons.keyboard_return,
      _ => service.multiline ? Icons.keyboard_return : Icons.check,
    };
    return Expanded(
      flex: flex,
      child: _keyBox(
        cs: cs,
        active: true,
        onTap: () {
          HapticFeedback.selectionClick();
          service.enter();
        },
        child: Icon(icon, size: 22),
      ),
    );
  }

  Widget _keyBox({
    required ColorScheme cs,
    required Widget child,
    required VoidCallback? onTap,
    bool dim = false,
    bool active = false,
  }) {
    final fill = active
        ? cs.primaryContainer
        : dim
        ? cs.surfaceContainerHighest
        : cs.surface;
    final ink = active ? cs.onPrimaryContainer : cs.onSurface;
    return Padding(
      padding: const EdgeInsets.all(2.5),
      child: KeyBacklight(
        index: _keyIndex++,
        radius: 10,
        child: Material(
          color: fill,
          borderRadius: BorderRadius.circular(10),
          child: InkWell(
            borderRadius: BorderRadius.circular(10),
            onTap: onTap,
            child: Center(
              child: IconTheme(
                data: IconThemeData(color: ink),
                child: DefaultTextStyle.merge(
                  style: TextStyle(color: ink),
                  child: child,
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
