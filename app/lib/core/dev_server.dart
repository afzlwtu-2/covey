/// Developer Mode's in-app server: on a private Unix socket in Covey's state folder it reports errors and console output and inspects and drives the screens through the semantics tree and synthesized touches, in debug and release builds.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:ui' as ui;

import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/scheduler.dart';
import 'package:flutter/services.dart';
import 'package:flutter/widgets.dart';

import 'debug_trace.dart';

/// The developer server. The Go core owns the switch (`covey dev mode on|off`,
/// stored as `developer-mode.json`); the app follows it and serves `dev.sock`,
/// which the agent and `covey dev` on this device connect to.
class DevServer {
  DevServer._();

  static const flagFile = 'developer-mode.json';
  static const socketFile = 'dev.sock';

  /// Wraps the app so screenshots include dialogs and menus.
  static final GlobalKey boundaryKey = GlobalKey(debugLabel: 'covey-dev-root');

  /// Whether the server is running (Developer Mode on and the socket bound).
  static final ValueNotifier<bool> active = ValueNotifier<bool>(false);

  static const _maxErrors = 200;
  static const _maxConsole = 1000;
  static final List<Map<String, Object?>> _errors = [];
  static final List<String> _console = [];
  static bool _installed = false;
  static String _state = '';
  static ServerSocket? _server;
  static SemanticsHandle? _semantics;
  static StreamSubscription<FileSystemEvent>? _watch;
  static int _pointer = 0x7f000000;

  /// Starts collecting console lines. Errors arrive through [noteError] from
  /// the app's error handlers; both are kept whether or not the server runs.
  static void install() {
    if (_installed) return;
    _installed = true;
    final original = debugPrint;
    debugPrint = (String? message, {int? wrapWidth}) {
      if (message != null) _note(_console, message, _maxConsole);
      original(message, wrapWidth: wrapWidth);
    };
  }

  static void _note<T>(List<T> ring, T item, int max) {
    ring.add(item);
    if (ring.length > max) ring.removeRange(0, ring.length - max);
  }

  /// Records an error the app caught (Flutter, uncaught Dart, a failed core call).
  static void noteError(String source, String message, [Object? stack]) {
    _note(_errors, <String, Object?>{
      'ts': DateTime.now().toUtc().toIso8601String(),
      'source': source,
      'message': message,
      if (stack != null) 'stack': '$stack'.split('\n').take(40).join('\n'),
    }, _maxErrors);
  }

  /// Follows the switch in [stateDir]: starts or stops the server, and keeps
  /// watching the switch so `covey dev mode on` from Termux takes effect too.
  static Future<void> configure(String stateDir) async {
    if (stateDir.isEmpty) return;
    if (_state != stateDir) {
      await _watch?.cancel();
      _state = stateDir;
      try {
        _watch = Directory(stateDir).watch().listen((e) {
          // The core replaces the flag by renaming a temporary file.
          final target = e is FileSystemMoveEvent ? e.destination : e.path;
          if (e.path.endsWith('/$flagFile') ||
              (target?.endsWith('/$flagFile') ?? false)) {
            unawaited(_apply());
          }
        });
      } catch (_) {}
    }
    await _apply();
  }

  /// Switches Developer Mode through the core (the switch's only writer) and
  /// starts or stops the server to match.
  static Future<void> setMode(
    Future<dynamic> Function(List<String> args) run,
    bool on,
  ) async {
    await run(['dev', 'mode', on ? 'on' : 'off']);
    DebugTrace.logFlow('Developer', 'developer mode -> $on');
    await configure(_state);
  }

  static bool _readFlag() {
    try {
      final raw = File('$_state/$flagFile').readAsStringSync();
      return (jsonDecode(raw) as Map)['enabled'] == true;
    } catch (_) {
      return false;
    }
  }

  static Future<void> _apply() async {
    final on = _readFlag();
    if (on && _server == null) {
      await _start();
    } else if (!on && _server != null) {
      await _stop();
    }
  }

  static Future<void> _start() async {
    final path = '$_state/$socketFile';
    try {
      File(path).deleteSync();
    } catch (_) {}
    try {
      final server = await ServerSocket.bind(
        InternetAddress(path, type: InternetAddressType.unix),
        0,
      );
      _server = server;
      _semantics ??= SemanticsBinding.instance.ensureSemantics();
      server.listen(_serve, onError: (_) {});
      active.value = true;
      DebugTrace.logFlow('Developer', 'server started');
    } catch (e) {
      noteError('Developer', 'could not start the developer server: $e');
    }
  }

  static Future<void> _stop() async {
    final server = _server;
    _server = null;
    await server?.close();
    try {
      File('$_state/$socketFile').deleteSync();
    } catch (_) {}
    _semantics?.dispose();
    _semantics = null;
    active.value = false;
    DebugTrace.logFlow('Developer', 'server stopped');
  }

  static Future<void> _serve(Socket socket) async {
    Object? reply;
    try {
      final line = await utf8.decoder
          .bind(socket)
          .transform(const LineSplitter())
          .first
          .timeout(const Duration(seconds: 10));
      if (line.length > 1 << 20) {
        throw const FormatException('request too large');
      }
      final req = Map<String, Object?>.from(jsonDecode(line) as Map);
      reply = await handle(req).timeout(const Duration(seconds: 50));
    } catch (e) {
      reply = {'error': '$e'};
    }
    try {
      socket.write('${jsonEncode(reply)}\n');
      await socket.flush();
    } catch (_) {}
    await socket.close();
  }

  /// Runs one request. Public for tests.
  static Future<Map<String, Object?>> handle(Map<String, Object?> req) async {
    final op = req['op'];
    switch (op) {
      case 'ping':
        return _ping();
      case 'errors':
        return {'errors': List.of(_errors.reversed)};
      case 'console':
        return {'lines': _tail(_console, _int(req['lines'], 200))};
      case 'trace':
        return {
          'entries': DebugTrace.instance.entries
              .take(_int(req['lines'], 100))
              .map((e) => e.toJson())
              .toList(),
        };
      case 'tree':
      case 'find':
        await _settle();
        final text = req['text'] as String?;
        final nodes = _nodes(all: req['all'] == true || text != null)
            .where((n) => text == null || _matches(n, text, exact: false))
            .map((n) => n.toJson())
            .toList();
        return {..._screen(), 'nodes': nodes};
      case 'tap':
        return _tap(req, long: req['long'] == true);
      case 'text':
        return _text(req);
      case 'submit':
        return _submit();
      case 'scroll':
        return _scroll(req);
      case 'drag':
        final from = _point(req['from']);
        final to = _point(req['to']);
        if (from == null || to == null) {
          throw ArgumentError('drag wants from and to');
        }
        await _drag(from, to);
        return {'ok': true};
      case 'back':
        return _back();
      case 'screenshot':
        return _screenshot(req);
    }
    throw ArgumentError('unknown op "$op"');
  }

  static List<String> _tail(List<String> list, int n) =>
      list.length <= n ? List.of(list) : list.sublist(list.length - n);

  static int _int(Object? v, int def) =>
      v is num ? v.toInt().clamp(1, 5000) : def;

  static ui.FlutterView? get _view =>
      WidgetsBinding.instance.platformDispatcher.implicitView ??
      WidgetsBinding.instance.platformDispatcher.views.firstOrNull;

  static Map<String, Object?> _screen() {
    final view = _view;
    final screens = DebugTrace.instance.entries.where(
      (e) => e.kind == 'screen',
    );
    return {
      if (view != null) ...{
        'size': [
          view.physicalSize.width / view.devicePixelRatio,
          view.physicalSize.height / view.devicePixelRatio,
        ],
        'device_pixel_ratio': view.devicePixelRatio,
      },
      if (screens.isNotEmpty) 'last_screen': screens.first.message,
      'lifecycle': '${WidgetsBinding.instance.lifecycleState?.name}',
    };
  }

  static Map<String, Object?> _ping() => {
    'app': 'covey',
    'platform': Platform.operatingSystem,
    'release': kReleaseMode,
    'semantics': _semantics != null,
    'errors': _errors.length,
    ..._screen(),
  };

  /// Waits for pending frames so the semantics tree is current. A paused app
  /// draws no frames, so this gives up after a moment and uses the last tree.
  static const _native = MethodChannel('dev.covey/core');

  static Future<void> _settle() async {
    SchedulerBinding.instance.scheduleFrame();
    await SchedulerBinding.instance.endOfFrame.timeout(
      const Duration(milliseconds: 600),
      onTimeout: () {},
    );
  }

  static Iterable<SemanticsOwner> get _owners sync* {
    for (final view in RendererBinding.instance.renderViews) {
      final owner = view.owner?.semanticsOwner;
      if (owner != null) yield owner;
    }
  }

  static List<_Node> _nodes({bool all = false}) {
    final out = <_Node>[];
    final dpr = _view?.devicePixelRatio ?? 1;
    for (final owner in _owners) {
      final root = owner.rootSemanticsNode;
      if (root == null) continue;
      void visit(SemanticsNode node) {
        if (!node.isInvisible && !node.isMergedIntoParent) {
          final n = _Node(owner, node, dpr);
          if (all || n.interesting) out.add(n);
        }
        // Children of a node that merges its descendants are already in its data.
        if (!node.mergeAllDescendantsIntoThisNode) {
          node.visitChildren((child) {
            visit(child);
            return true;
          });
        }
      }

      visit(root);
    }
    return out;
  }

  static bool _matches(_Node n, String text, {required bool exact}) {
    final d = n.data;
    final fields = [d.label, d.value, d.hint, d.tooltip];
    if (exact) return fields.contains(text);
    final t = text.toLowerCase();
    return fields.any((f) => f.toLowerCase().contains(t));
  }

  /// The node a request names by "id" or "text" (exact match first), preferring
  /// one that supports [action]; null when the request names a point instead.
  /// [_targetNow], retried for up to two seconds while a page animates in or out.
  static Future<_Node?> _target(
    Map<String, Object?> req, [
    SemanticsAction? action,
  ]) async {
    final deadline = DateTime.now().add(const Duration(seconds: 2));
    while (true) {
      try {
        return _targetNow(req, action);
      } on ArgumentError {
        if (DateTime.now().isAfter(deadline)) rethrow;
        await Future<void>.delayed(const Duration(milliseconds: 200));
        await _settle();
      }
    }
  }

  static _Node? _targetNow(
    Map<String, Object?> req, [
    SemanticsAction? action,
  ]) {
    final nodes = _nodes(all: true);
    final id = req['id'];
    if (id is num) {
      return nodes.firstWhere(
        (n) => n.node.id == id.toInt(),
        orElse: () =>
            throw ArgumentError('no node #$id on screen; run tree again'),
      );
    }
    final text = req['text'];
    if (text is! String) return null;
    for (final exact in [true, false]) {
      final found = nodes
          .where((n) => _matches(n, text, exact: exact))
          .toList();
      if (found.isEmpty) continue;
      if (action != null) {
        final capable = found.where((n) => n.data.hasAction(action));
        if (capable.isNotEmpty) return capable.first;
      }
      return found.first;
    }
    throw ArgumentError('nothing on screen matches "$text"');
  }

  static Offset? _point(Object? v) {
    if (v is List && v.length == 2 && v[0] is num && v[1] is num) {
      return Offset((v[0] as num).toDouble(), (v[1] as num).toDouble());
    }
    return null;
  }

  static Future<Map<String, Object?>> _after(String how, [_Node? node]) async {
    await Future<void>.delayed(const Duration(milliseconds: 120));
    await _settle();
    return {
      'ok': true,
      'via': how,
      if (node != null) 'node': node.toJson(),
      ..._screen(),
    };
  }

  static Future<Map<String, Object?>> _tap(
    Map<String, Object?> req, {
    bool long = false,
  }) async {
    await _settle();
    final action = long ? SemanticsAction.longPress : SemanticsAction.tap;
    final node = await _target(req, action);
    if (node == null) {
      final x = req['x'], y = req['y'];
      if (x is! num || y is! num) {
        throw ArgumentError('tap wants text, id or x,y');
      }
      await _press(Offset(x.toDouble(), y.toDouble()), long: long);
      return _after('pointer');
    }
    if (node.data.hasAction(action)) {
      node.owner.performAction(node.node.id, action);
      return _after('semantics', node);
    }
    await _press(node.rect.center, long: long);
    return _after('pointer', node);
  }

  static int get _viewId => _view?.viewId ?? 0;

  static Future<void> _press(Offset at, {bool long = false}) async {
    final id = ++_pointer;
    final binding = GestureBinding.instance;
    binding.handlePointerEvent(
      PointerDownEvent(
        viewId: _viewId,
        pointer: id,
        position: at,
        kind: PointerDeviceKind.touch,
      ),
    );
    await Future<void>.delayed(Duration(milliseconds: long ? 800 : 40));
    binding.handlePointerEvent(
      PointerUpEvent(
        viewId: _viewId,
        pointer: id,
        position: at,
        kind: PointerDeviceKind.touch,
      ),
    );
  }

  static Future<void> _drag(Offset from, Offset to) async {
    final id = ++_pointer;
    final binding = GestureBinding.instance;
    binding.handlePointerEvent(
      PointerDownEvent(
        viewId: _viewId,
        pointer: id,
        position: from,
        kind: PointerDeviceKind.touch,
      ),
    );
    const steps = 12;
    var last = from;
    for (var i = 1; i <= steps; i++) {
      await Future<void>.delayed(const Duration(milliseconds: 16));
      final next = Offset.lerp(from, to, i / steps)!;
      binding.handlePointerEvent(
        PointerMoveEvent(
          viewId: _viewId,
          pointer: id,
          position: next,
          delta: next - last,
          kind: PointerDeviceKind.touch,
        ),
      );
      last = next;
    }
    binding.handlePointerEvent(
      PointerUpEvent(
        viewId: _viewId,
        pointer: id,
        position: to,
        kind: PointerDeviceKind.touch,
      ),
    );
  }

  static EditableTextState? get _focusedEditable {
    final context = FocusManager.instance.primaryFocus?.context;
    if (context == null) return null;
    if (context is StatefulElement && context.state is EditableTextState) {
      return context.state as EditableTextState;
    }
    return context.findAncestorStateOfType<EditableTextState>();
  }

  static Future<Map<String, Object?>> _text(Map<String, Object?> req) async {
    final value = req['value'];
    if (value is! String) throw ArgumentError('text wants a value');
    await _settle();
    var node = await _target(req, SemanticsAction.tap);
    if (node != null && !node.data.hasAction(SemanticsAction.setText)) {
      // Fields accept text once focused.
      if (node.data.hasAction(SemanticsAction.tap)) {
        node.owner.performAction(node.node.id, SemanticsAction.tap);
      } else {
        await _press(node.rect.center);
      }
      await _settle();
      final id = node.node.id;
      node =
          _nodes(all: true).where((n) => n.node.id == id).firstOrNull ?? node;
    }
    final editable = _focusedEditable;
    if (editable != null) {
      editable.userUpdateTextEditingValue(
        TextEditingValue(
          text: value,
          selection: TextSelection.collapsed(offset: value.length),
        ),
        SelectionChangedCause.keyboard,
      );
      return _after('editable', node);
    }
    if (node != null && node.data.hasAction(SemanticsAction.setText)) {
      node.owner.performAction(node.node.id, SemanticsAction.setText, value);
      return _after('semantics', node);
    }
    throw StateError('no focused text field; name one with text or #id');
  }

  static Future<Map<String, Object?>> _submit() async {
    final editable = _focusedEditable;
    if (editable == null) throw StateError('no focused text field');
    editable.performAction(
      editable.widget.textInputAction ?? TextInputAction.done,
    );
    return _after('editable');
  }

  static Future<Map<String, Object?>> _scroll(Map<String, Object?> req) async {
    // "down" shows content further down, as a finger swiping up would.
    final action = switch (req['direction']) {
      'down' => SemanticsAction.scrollUp,
      'up' => SemanticsAction.scrollDown,
      'right' => SemanticsAction.scrollLeft,
      'left' => SemanticsAction.scrollRight,
      _ => throw ArgumentError('direction is up, down, left or right'),
    };
    await _settle();
    SemanticsNode? scrollable;
    SemanticsOwner? owner;
    final named = await _target(req);
    if (named != null) {
      for (SemanticsNode? n = named.node; n != null; n = n.parent) {
        if (n.getSemanticsData().hasAction(action)) {
          scrollable = n;
          owner = named.owner;
          break;
        }
      }
    } else {
      final first = _nodes(all: true)
          .where((n) => n.data.hasAction(action))
          .firstOrNull;
      scrollable = first?.node;
      owner = first?.owner;
    }
    if (scrollable == null || owner == null) {
      throw StateError('nothing on screen scrolls ${req['direction']}');
    }
    owner.performAction(scrollable.id, action);
    return _after('semantics');
  }

  /// The app's root navigator, below the screenshot boundary.
  static NavigatorState? get _rootNavigator {
    NavigatorState? found;
    void visit(Element e) {
      if (found != null) return;
      if (e is StatefulElement && e.state is NavigatorState) {
        found = e.state as NavigatorState;
        return;
      }
      e.visitChildElements(visit);
    }

    final root = boundaryKey.currentContext;
    if (root is Element) visit(root);
    return found;
  }

  /// Back, as the system button does, except that it never closes the app:
  /// on the first screen it reports that instead.
  static Future<Map<String, Object?>> _back() async {
    final navigator = _rootNavigator;
    if (navigator != null) {
      final handled = await navigator.maybePop();
      if (!handled) {
        return {
          'ok': true,
          'popped': false,
          'note': 'already on the first screen; Back there would close the app',
          ..._screen(),
        };
      }
      return _after('back');
    }
    final call = SystemChannels.navigation.codec.encodeMethodCall(
      const MethodCall('popRoute'),
    );
    final done = Completer<void>();
    ServicesBinding.instance.channelBuffers.push(
      SystemChannels.navigation.name,
      call,
      (_) => done.complete(),
    );
    await done.future.timeout(const Duration(seconds: 5), onTimeout: () {});
    return _after('back');
  }

  static Future<Map<String, Object?>> _screenshot(
    Map<String, Object?> req,
  ) async {
    // A paused app draws no frames, so scheduleFrame alone would capture stale layers (seen as
    // a scrambled image on the POCO); force one and say what state the app was in.
    final state = SchedulerBinding.instance.lifecycleState;
    SchedulerBinding.instance.scheduleForcedFrame();
    await _settle();
    final boundary = boundaryKey.currentContext?.findRenderObject();
    if (boundary is! RenderRepaintBoundary) {
      throw StateError('nothing to capture yet');
    }
    final scale = req['scale'] is num ? (req['scale'] as num).toDouble() : 1.0;
    // Android: what the window shows, through PixelCopy. toImage scrambles tiles on some GPUs
    // (the POCO's Mali); it stays the fallback and the path on Linux.
    final view = _view;
    if (Platform.isAndroid && view != null) {
      final logical = view.physicalSize / view.devicePixelRatio;
      try {
        final shot = await _native.invokeMapMethod<String, Object?>(
          'devScreenshot',
          {
            'width': (logical.width * scale.clamp(0.1, 4.0)).round(),
            'height': (logical.height * scale.clamp(0.1, 4.0)).round(),
          },
        );
        final png = shot?['png'];
        if (png is Uint8List && png.isNotEmpty) {
          return {
            'png': base64Encode(png),
            'width': shot!['width'],
            'height': shot['height'],
            'scale': scale,
            'app_state': state?.name ?? 'unknown',
            'source': 'pixel_copy',
          };
        }
      } on PlatformException catch (e) {
        debugPrint('dev screenshot: PixelCopy failed (${e.message}), using toImage');
      } on MissingPluginException {
        // An older Android side: fall through.
      }
    }
    final image = await boundary.toImage(pixelRatio: scale.clamp(0.1, 4.0));
    try {
      final bytes = await image.toByteData(format: ui.ImageByteFormat.png);
      if (bytes == null) throw StateError('could not encode the screenshot');
      return {
        'png': base64Encode(bytes.buffer.asUint8List()),
        'width': image.width,
        'height': image.height,
        'scale': scale,
        'app_state': state?.name ?? 'unknown',
        'source': 'to_image',
      };
    } finally {
      image.dispose();
    }
  }
}

class _Node {
  _Node(this.owner, this.node, double dpr) : data = node.getSemanticsData() {
    var r = node.rect;
    for (SemanticsNode? n = node; n != null; n = n.parent) {
      final t = n.transform;
      if (t != null) r = MatrixUtils.transformRect(t, r);
    }
    // The root transform scales to physical pixels; report logical ones, the
    // unit taps and drags use.
    rect = Rect.fromLTRB(
      r.left / dpr,
      r.top / dpr,
      r.right / dpr,
      r.bottom / dpr,
    );
  }

  final SemanticsOwner owner;
  final SemanticsNode node;
  final SemanticsData data;
  late final Rect rect;

  List<String> get actions => [
    for (final a in SemanticsAction.values)
      if (data.hasAction(a)) a.name,
  ];

  List<String> get flags {
    final f = data.flagsCollection;
    return [
      if (f.isButton) 'button',
      if (f.isTextField) 'textField',
      if (f.isLink) 'link',
      if (f.isHeader) 'header',
      if (f.isImage) 'image',
      if (f.isSlider) 'slider',
      if (f.isObscured) 'obscured',
      if (f.isReadOnly) 'readOnly',
      if (f.isFocused == ui.Tristate.isTrue) 'focused',
      if (f.isEnabled == ui.Tristate.isFalse) 'disabled',
      if (f.isSelected == ui.Tristate.isTrue) 'selected',
      if (f.isToggled == ui.Tristate.isTrue) 'on',
      if (f.isToggled == ui.Tristate.isFalse) 'off',
      if (f.isChecked == ui.CheckedState.isTrue) 'checked',
      if (f.isChecked == ui.CheckedState.isFalse) 'unchecked',
      if (f.isExpanded == ui.Tristate.isTrue) 'expanded',
    ];
  }

  bool get interesting =>
      data.label.isNotEmpty ||
      data.value.isNotEmpty ||
      data.tooltip.isNotEmpty ||
      data.hint.isNotEmpty ||
      actions.any((a) => a != 'showOnScreen');

  Map<String, Object?> toJson() => {
    'id': node.id,
    if (data.label.isNotEmpty) 'label': data.label,
    if (data.value.isNotEmpty) 'value': data.value,
    if (data.hint.isNotEmpty) 'hint': data.hint,
    if (data.tooltip.isNotEmpty) 'tooltip': data.tooltip,
    if (flags.isNotEmpty) 'flags': flags,
    if (actions.isNotEmpty) 'actions': actions,
    'rect': [
      for (final v in [rect.left, rect.top, rect.width, rect.height])
        double.parse(v.toStringAsFixed(1)),
    ],
  };
}
