import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'appearance.dart';
import 'covey_keyboard_settings.dart';
import 'keyboard_decoration.dart';
import 'local_terminal.dart';
import 'settings_screen.dart';
import 'terminal_voice.dart';

/// Covey's own keyboard for every text box in the app (Termux keeps its terminal keyboard).
///
/// Flutter lets one [TextInputControl] stand in for the platform keyboard: while it is installed
/// the system keyboard never opens, focusing a text box calls [show], and edits go back to the
/// box with [TextInput.updateEditingValue]. It is installed on Android unless the user turned on
/// "Use device keyboard" in Settings.
/// Somewhere other than a Flutter text box that Covey keys type into (a web page field in an
/// agent chat's browser). Keys arrive as text or as named keys (`backspace`, `enter`, `left`,
/// `ctrl-c`…).
abstract class CoveyKeySink {
  void text(String text);
  void key(String key);

  /// The keyboard was closed: the field should let go.
  void dismissed();
}

class CoveyKeyboardService with TextInputControl {
  CoveyKeyboardService._();
  static final instance = CoveyKeyboardService._();

  /// True while a text box wants the keyboard.
  final visible = ValueNotifier<bool>(false);

  /// Bumps whenever the box's text, selection or configuration changes.
  final changes = ValueNotifier<int>(0);

  final keyConfig = ValueNotifier(const TerminalKeyboardConfig());

  void configure(TerminalKeyboardConfig config) {
    keyConfig.value = config;
    useSystemKeyboard = config.useSystemKeyboard;
  }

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

  /// Saves the keyboard choice (set by the scope that owns the app settings).
  Future<void> Function(bool useSystem)? saveChoice;

  /// Switches between Covey's keyboard and the system keyboard in one tap. The open one closes
  /// before the other opens (the focused box moves to the new input control), and the choice is
  /// saved for the terminal and every text box.
  Future<void> switchKeyboard() async {
    final toSystem = !_useSystem;
    if (toSystem) visible.value = false;
    configure(keyConfig.value.copyWith(useSystemKeyboard: toSystem));
    final box = _focusedTextBox();
    if (toSystem) {
      // Flutter's own show reached Android before the box was described with its real type.
      if (box != null && !box.widget.readOnly) box.requestKeyboard();
    } else if (_installed &&
        (_sink != null || (box != null && _client == box))) {
      // Only an app text box: a terminal that typed through the system keyboard lets go of its
      // connection on the next frame and keeps its own keyboard.
      visible.value = true;
    }
    await saveChoice?.call(toSystem);
  }

  /// Sets the "Use device keyboard" preference and installs or removes the control to match.
  set useSystemKeyboard(bool v) {
    _useSystem = v;
    _sync();
  }

  /// Lets tests run the Android behaviour on the host.
  @visibleForTesting
  bool? debugIsAndroid;

  bool get _wanted =>
      !kIsWeb &&
      (debugIsAndroid ?? Platform.isAndroid) &&
      !_useSystem &&
      !_hardware;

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
    _reconnectFocusedBox();
  }

  /// Connects the focused text box to the keyboard now in charge.
  ///
  /// Flutter describes a box to the controls once, when it connects, and tells the platform its
  /// type is `none` while another control stands in for the system keyboard. Swapping controls
  /// only hides the old one and shows the new one, so the box stays described the old way:
  /// Android will not open its keyboard for a `none` box (and has no `TextInput.updateConfig`),
  /// and Covey's control never learns the box it should type into. Asking the framework to send
  /// the existing input state again, as the engine does after it restarts, describes the box
  /// afresh to every control (nothing happens when no box is connected).
  static void _reconnectFocusedBox() {
    const channel = SystemChannels.textInput;
    ServicesBinding.instance.channelBuffers.push(
      channel.name,
      channel.codec.encodeMethodCall(
        const MethodCall('TextInputClient.requestExistingInputState'),
      ),
      (_) {},
    );
  }

  /// The app text box that has focus, if any.
  static EditableTextState? _focusedTextBox() {
    final box = FocusManager.instance.primaryFocus?.context
        ?.findAncestorStateOfType<EditableTextState>();
    return box != null && box.mounted ? box : null;
  }

  void _touch() => changes.value++;

  CoveyKeySink? _sink;

  /// Where keys go instead of a text box, if anywhere.
  CoveyKeySink? get sink => _sink;

  /// Types into [sink] instead of a text box and shows the keyboard (null lets go).
  void useSink(CoveyKeySink? sink) {
    if (_sink == sink) return;
    _sink = sink;
    if (sink != null) {
      if (_installed) visible.value = true;
    } else if (_client == null) {
      visible.value = false;
    }
    _touch();
  }

  /// A text box of the app took the keyboard back from a sink.
  void _dropSink() {
    final sink = _sink;
    if (sink == null) return;
    _sink = null;
    sink.dismissed();
  }

  @override
  void attach(TextInputClient client, TextInputConfiguration configuration) {
    _dropSink();
    _client = client;
    config = configuration;
    _touch();
  }

  @override
  void detach(TextInputClient client) {
    if (_client != client) return;
    _client = null;
    if (_sink == null) visible.value = false;
  }

  @override
  void show() => visible.value = _client != null || _sink != null;

  @override
  void hide() {
    _dropSink();
    visible.value = false;
  }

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
    if (s.isValid && s.end <= editing.text.length) return s;
    return TextSelection.collapsed(offset: editing.text.length);
  }

  /// Types [text] at the caret, replacing any selection.
  void insert(String text) {
    if (_sink case final sink?) {
      sink.text(text);
      return;
    }
    final s = _selection;
    final next = editing.text.replaceRange(s.start, s.end, text);
    _apply(
      TextEditingValue(
        text: next,
        selection: TextSelection.collapsed(offset: s.start + text.length),
      ),
    );
  }

  /// Deletes the selection, or one character on the requested side of the caret.
  void erase({bool forward = false}) {
    if (_sink case final sink?) {
      sink.key(forward ? 'delete' : 'backspace');
      return;
    }
    final s = _selection;
    if (!s.isCollapsed) {
      insert('');
      return;
    }
    final at = s.start;
    if (forward ? at == editing.text.length : at == 0) return;
    final start = forward ? at : _previous(at);
    final end = forward ? _next(at) : at;
    _apply(
      TextEditingValue(
        text: editing.text.replaceRange(start, end, ''),
        selection: TextSelection.collapsed(offset: start),
      ),
    );
  }

  void selectAll() => _sink != null
      ? _sink!.key('ctrl-a')
      : _apply(
          editing.copyWith(
            selection: TextSelection(
              baseOffset: 0,
              extentOffset: editing.text.length,
            ),
            composing: TextRange.empty,
          ),
        );

  void copy({bool cut = false}) {
    if (_sink case final sink?) {
      sink.key(cut ? 'ctrl-x' : 'ctrl-c');
      return;
    }
    final selection = _selection;
    if (selection.isCollapsed || obscured) return;
    unawaited(
      Clipboard.setData(
        ClipboardData(text: selection.textInside(editing.text)),
      ),
    );
    if (cut) insert('');
  }

  void moveLine(String token) {
    if (_sink case final sink?) {
      if (token == 'up' || token == 'down') sink.key(token);
      return;
    }
    final text = editing.text;
    final at = _selection.extentOffset;
    final start = at == 0 ? 0 : text.lastIndexOf('\n', at - 1) + 1;
    final newline = text.indexOf('\n', at);
    final end = newline < 0 ? text.length : newline;
    final column = at - start;
    final previous = start < 2 ? 0 : text.lastIndexOf('\n', start - 2) + 1;
    final after = end < text.length ? text.indexOf('\n', end + 1) : -1;
    final offset = switch (token) {
      'home' => start,
      'end' => end,
      'page_up' => 0,
      'page_down' => text.length,
      'up' => start == 0 ? 0 : (previous + column).clamp(previous, start - 1),
      _ =>
        end == text.length
            ? end
            : (end + 1 + column).clamp(
                end + 1,
                after < 0 ? text.length : after,
              ),
    };
    _apply(
      editing.copyWith(
        selection: TextSelection.collapsed(offset: offset),
        composing: TextRange.empty,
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
    if (_sink case final sink?) {
      sink.key(direction < 0 ? 'left' : 'right');
      return;
    }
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

  /// Set by a text box that takes pasted files (an agent chat's message box) while it has
  /// focus: Paste offers it the clipboard first and types text only when it took nothing.
  Future<bool> Function()? pasteFiles;

  Future<void> paste() async {
    final client = _client;
    final sink = _sink;
    if (sink == null && pasteFiles != null && await pasteFiles!()) return;
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    final text = data?.text;
    if (sink != null) {
      if (_sink == sink && text != null && text.isNotEmpty) sink.text(text);
      return;
    }
    if (_client == client && text != null && text.isNotEmpty) insert(text);
  }

  bool get multiline => kind == 'multiline';

  /// The Enter key: a new line in a multiline box, otherwise the box's own action (done, search,
  /// next…), which also moves focus on or closes the keyboard like the system keyboard does.
  void enter() {
    if (_sink case final sink?) {
      sink.key('enter');
      return;
    }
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
    required this.appearance,
    required this.amoled,
    required this.child,
  });
  final CoreBridge core;
  final String appearance;
  final AmoledStyleConfig amoled;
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
      service.saveChoice = _saveChoice;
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
      final map = Map<String, dynamic>.from(jsonDecode(raw) as Map);
      if (mounted) service.configure(TerminalKeyboardConfig.fromJson(map));
    } catch (_) {}
  }

  Future<void> _saveChoice(bool useSystem) async {
    try {
      final settings = await widget.core.appSettings();
      final raw =
          (settings['terminal_keyboard_config'] ??
                  settings['termux_keyboard_config'])
              as String?;
      final map = raw == null || raw.isEmpty
          ? service.keyConfig.value.toJson()
          : Map<String, dynamic>.from(jsonDecode(raw) as Map);
      map['use_system_keyboard'] = useSystem;
      await widget.core.appSettings(
        update: {'terminal_keyboard_config': jsonEncode(map)},
      );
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
    Widget body = widget.child;
    if (!kIsWeb && Platform.isAndroid) {
      final media = MediaQuery.of(context);
      body = ValueListenableBuilder<bool>(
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
                child: CoveyKeyboard(
                  core: widget.core,
                  appearance: widget.appearance,
                  amoled: widget.amoled,
                ),
              ),
          ],
        ),
      );
    }
    return KeyboardDecorHost(
      appearance: widget.appearance,
      amoled: widget.amoled,
      child: body,
    );
  }
}

enum _Shift { off, once, caps }

class CoveyKeyboard extends StatefulWidget {
  const CoveyKeyboard({
    super.key,
    this.core,
    this.appearance = 'system',
    this.amoled,
  });

  final CoreBridge? core;
  final String appearance;
  final AmoledStyleConfig? amoled;

  @override
  State<CoveyKeyboard> createState() => _CoveyKeyboardState();
}

class _CoveyKeyboardState extends State<CoveyKeyboard> {
  final service = CoveyKeyboardService.instance;
  var _layer = UnexpectedKeyboardLayer.qwerty;
  var _shift = _Shift.off;
  bool _ctrl = false;
  bool _fn = false;
  String? _lastKind;
  TextInputClient? _lastClient;
  DateTime? _lastShiftTap;

  @override
  void initState() {
    super.initState();
    service.changes.addListener(_changed);
    _adopt();
  }

  @override
  void dispose() {
    service.changes.removeListener(_changed);
    super.dispose();
  }

  void _adopt() {
    final kind = service.kind;
    if (kind != _lastKind || service._client != _lastClient) {
      _lastKind = kind;
      _lastClient = service._client;
      _layer = switch (kind) {
        'number' || 'phone' => UnexpectedKeyboardLayer.numeric,
        _ => UnexpectedKeyboardLayer.qwerty,
      };
      _shift = _Shift.off;
      _ctrl = _fn = false;
    }
    _autoShift();
  }

  void _changed() => setState(_adopt);

  void _autoShift() {
    if (_shift == _Shift.caps ||
        _layer != UnexpectedKeyboardLayer.qwerty ||
        service.obscured) {
      return;
    }
    final text = service.editing.text;
    final before = text.substring(0, service._selection.start);
    final capitalize = switch (service.capitalization) {
      TextCapitalization.characters => true,
      TextCapitalization.words =>
        before.isEmpty || RegExp(r'\s$').hasMatch(before),
      TextCapitalization.sentences =>
        before.trim().isEmpty || RegExp(r'[.!?]\s+$').hasMatch(before),
      TextCapitalization.none => false,
    };
    _shift = capitalize ? _Shift.once : _Shift.off;
  }

  /// Opens what [action] names: App settings for `app_settings`, nothing for `none`, and the
  /// keyboard settings otherwise (a text box has no terminal sheet to open).
  Future<void> _openKeyboardSettings(String action) async {
    final core = widget.core;
    final ctx = FocusManager.instance.primaryFocus?.context ?? context;
    if (core == null || !ctx.mounted) return;
    final nav =
        Navigator.maybeOf(ctx) ??
        Navigator.maybeOf(context, rootNavigator: true);
    if (nav == null) return;
    service.hide();
    FocusManager.instance.primaryFocus?.unfocus();
    if (action == 'none') return;
    if (action == 'app_settings') {
      await nav.push(
        MaterialPageRoute<void>(
          builder: (_) => SettingsScreen(
            core: core,
            appearance: widget.appearance,
            amoledConfig: widget.amoled,
          ),
        ),
      );
      return;
    }
    await nav.push(
      MaterialPageRoute<void>(
        builder: (_) => CoveyKeyboardSettingsScreen(
          core: core,
          appearance: widget.appearance,
          amoled: widget.amoled,
        ),
      ),
    );
  }

  Future<void> _dictate(TerminalKeyboardConfig config) async {
    final core = widget.core;
    final field = FocusManager.instance.primaryFocus;
    final ctx = field?.context;
    final client = service._client;
    if (core == null || ctx == null || client == null) return;
    service.hide();
    final result = await showCoveyVoiceTyping(ctx, core, config);
    if (result == null || !ctx.mounted) return;
    field!.requestFocus();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (service._client == client && field.hasFocus) {
        service.insert(result.text);
        if (result.run) service.enter();
      }
    });
  }

  void _handleKey(String token, {bool isRepeat = false}) {
    final config = service.keyConfig.value;
    if (token == kKeyRepeatEndToken) {
      setState(() {
        if (_shift == _Shift.once) _shift = _Shift.off;
        _ctrl = false;
        _fn = false;
      });
      return;
    }
    if (isRepeat) {
      triggerCoveyKeyFeedback(widget.core, config, token, isRepeat: true);
    }
    if (token == 'shift') {
      final now = DateTime.now();
      final doubleTap =
          _lastShiftTap != null &&
          now.difference(_lastShiftTap!) < const Duration(milliseconds: 350);
      _lastShiftTap = now;
      setState(
        () => _shift = doubleTap
            ? _Shift.caps
            : (_shift == _Shift.off ? _Shift.once : _Shift.off),
      );
      return;
    }
    final effective = _ctrl
        ? switch (token) {
            'a' => 'select_all',
            'c' => 'copy',
            'x' => 'cut',
            'v' => 'paste',
            _ => token,
          }
        : (_fn ? LocalTerminalScreenState.fnKeymap[token] ?? token : token);
    final upper = _shift != _Shift.off;
    // A held key keeps its latched modifiers until it is released (repeat_end).
    if (!isRepeat) {
      setState(() {
        if (_shift == _Shift.once) _shift = _Shift.off;
        if (effective != 'ctrl') _ctrl = false;
        if (effective != 'fn') _fn = false;
      });
    }
    switch (effective) {
      case 'capslock':
        setState(() => _shift = upper ? _Shift.off : _Shift.caps);
      case 'ctrl':
        setState(() => _ctrl = !_ctrl);
      case 'fn':
        setState(() => _fn = !_fn);
      case 'switch_text':
        setState(() => _layer = UnexpectedKeyboardLayer.qwerty);
      case 'switch_numeric':
        setState(() => _layer = UnexpectedKeyboardLayer.numeric);
      case 'switch_greekmath':
        setState(() => _layer = UnexpectedKeyboardLayer.greekMath);
      case 'esc' || 'change_method':
        service.hide();
        FocusManager.instance.primaryFocus?.unfocus();
      case 'cursor_left' || 'left':
        service.moveCaret(-1);
      case 'cursor_right' || 'right':
        service.moveCaret(1);
      case 'up' || 'down' || 'home' || 'end' || 'page_up' || 'page_down':
        service.moveLine(effective);
      case 'backspace' || 'delete':
        service.erase(forward: effective == 'delete');
      case 'select_all':
        service.selectAll();
      case 'copy':
        service.copy();
      case 'cut':
        service.copy(cut: true);
      case 'paste':
        unawaited(service.paste());
      case 'config':
        unawaited(_openKeyboardSettings(config.configKeyAction));
      case 'tool:app.command_palette:󱎱':
        switch (config.spaceNorthAction) {
          case 'voice_typing':
            if (!service.obscured) unawaited(_dictate(config));
          case 'switch_backward':
            setState(
              () => _layer = _layer == UnexpectedKeyboardLayer.qwerty
                  ? UnexpectedKeyboardLayer.numeric
                  : UnexpectedKeyboardLayer.qwerty,
            );
          case 'keyboard_settings' || 'terminal_settings' || 'app_settings':
            unawaited(_openKeyboardSettings(config.spaceNorthAction));
          case 'paste':
            unawaited(service.paste());
          case 'hide_keyboard':
            service.hide();
            FocusManager.instance.primaryFocus?.unfocus();
        }
      case 'tool:voice.dictate:':
        if (!service.obscured) unawaited(_dictate(config));
      case 'space':
        service.insert(' ');
      case 'tab':
        if (service._sink case final sink?) {
          sink.key('tab');
        } else if (service.multiline) {
          service.insert('\t');
        } else {
          FocusManager.instance.primaryFocus?.nextFocus();
        }
      case 'enter' || 'action':
        service.enter();
      default:
        if (effective.runes.length == 1) {
          service.insert(upper ? effective.toUpperCase() : effective);
        }
    }
  }

  @override
  Widget build(BuildContext context) => TextFieldTapRegion(
    child: ExcludeFocus(
      child: ValueListenableBuilder<TerminalKeyboardConfig>(
        valueListenable: service.keyConfig,
        builder: (context, config, _) => UnexpectedTextKeyboard(
          key: const ValueKey('covey-keyboard'),
          config: config,
          appearance: widget.appearance,
          amoled:
              widget.amoled ??
              AmoledStyleConfig.defaults(
                red: widget.appearance == 'amoled-red',
              ),
          layer: _layer,
          shift: _shift == _Shift.once,
          capsLock: _shift == _Shift.caps,
          ctrl: _ctrl,
          fn: _fn,
          onKey: _handleKey,
          core: widget.core,
          onFeedback: (token, {isSwipeSlot = false, isRepeat = false}) =>
              triggerCoveyKeyFeedback(
                widget.core,
                config,
                token,
                isSwipeSlot: isSwipeSlot,
                isRepeat: isRepeat,
              ),
        ),
      ),
    ),
  );
}
