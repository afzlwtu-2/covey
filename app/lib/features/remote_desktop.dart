import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math' as math;
import 'dart:ui' as ui;

import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'circuit_theme.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';

/// Feature advertised by hosts that can share their screen.
const remoteDesktopFeature = 'remote-desktop-v1';

/// A phone that can share its screen once its owner turns sharing on.
const remoteDesktopOffFeature = 'remote-desktop-off-v1';

/// Viewer settings chosen before connecting.
class DesktopViewSettings {
  const DesktopViewSettings({
    this.height = 0,
    this.fps = 60,
    this.maxKbps = 20000,
    this.mode = 'touch',
    this.audioKbps = 32,
  });

  /// Encoded height; 0 keeps the host's screen size.
  final int height;
  final int fps;
  final int maxKbps;

  /// touch: direct touch; mouse: trackpad with a cursor; view: no input.
  final String mode;

  /// Opus sound from the host; 0 is off. Silence costs nothing.
  final int audioKbps;

  DesktopViewSettings copyWith({
    int? height,
    int? fps,
    int? maxKbps,
    String? mode,
    int? audioKbps,
  }) => DesktopViewSettings(
    height: height ?? this.height,
    fps: fps ?? this.fps,
    maxKbps: maxKbps ?? this.maxKbps,
    mode: mode ?? this.mode,
    audioKbps: audioKbps ?? this.audioKbps,
  );

  /// Remembered for the rest of the app session.
  static DesktopViewSettings last = const DesktopViewSettings();
}

const _resolutions = <int, String>{
  0: 'Screen size',
  1080: '1080p',
  720: '720p (saves data)',
  540: '540p (slow networks)',
};

const _bitrates = <int, String>{
  20000: 'Up to 20 Mbps',
  10000: 'Up to 10 Mbps',
  5000: 'Up to 5 Mbps',
  2000: 'Up to 2 Mbps (mobile data)',
};

/// Opens the settings sheet, then the viewer for [peerId].
Future<void> openRemoteDesktop(
  BuildContext context,
  CoreBridge core, {
  required String peerId,
  required String name,
}) async {
  final settings = await showModalBottomSheet<DesktopViewSettings>(
    context: context,
    isScrollControlled: true,
    builder: (_) => _DesktopSettingsSheet(initial: DesktopViewSettings.last),
  );
  if (settings == null || !context.mounted) return;
  DesktopViewSettings.last = settings;
  await Navigator.of(context).push(
    MaterialPageRoute<void>(
      fullscreenDialog: true,
      builder: (_) => RemoteDesktopScreen(
        core: core,
        peerId: peerId,
        name: name,
        settings: settings,
      ),
    ),
  );
}

class _DesktopSettingsSheet extends StatefulWidget {
  const _DesktopSettingsSheet({required this.initial});
  final DesktopViewSettings initial;
  @override
  State<_DesktopSettingsSheet> createState() => _DesktopSettingsSheetState();
}

class _DesktopSettingsSheetState extends State<_DesktopSettingsSheet> {
  late DesktopViewSettings s = widget.initial;

  Widget _choices<T>(
    String title,
    Map<T, String> options,
    T value,
    void Function(T) onChanged,
  ) => Padding(
    padding: const EdgeInsets.only(bottom: 12),
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(title, style: Theme.of(context).textTheme.labelLarge),
        const SizedBox(height: 6),
        Wrap(
          spacing: 8,
          runSpacing: 6,
          children: [
            for (final e in options.entries)
              ChoiceChip(
                label: Text(e.value),
                selected: e.key == value,
                onSelected: (_) => setState(() => onChanged(e.key)),
              ),
          ],
        ),
      ],
    ),
  );

  @override
  Widget build(BuildContext context) => SafeArea(
    child: Padding(
      padding: const EdgeInsets.fromLTRB(20, 8, 20, 16),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text('Remote desktop', style: Theme.of(context).textTheme.titleLarge),
          const SizedBox(height: 12),
          _choices<String>(
            'Control',
            const {
              'touch': 'Touch',
              'mouse': 'Mouse (trackpad)',
              'view': 'View only',
            },
            s.mode,
            (v) => s = s.copyWith(mode: v),
          ),
          _choices<int>(
            'Resolution',
            _resolutions,
            s.height,
            (v) => s = s.copyWith(height: v),
          ),
          _choices<int>(
            'Frame rate',
            const {30: '30 fps', 60: '60 fps'},
            s.fps,
            (v) => s = s.copyWith(fps: v),
          ),
          _choices<int>(
            'Quality',
            _bitrates,
            s.maxKbps,
            (v) => s = s.copyWith(maxKbps: v),
          ),
          _choices<int>(
            'Sound',
            const {0: 'Off', 32: 'On (32 kbps)', 64: 'High quality (64 kbps)'},
            s.audioKbps,
            (v) => s = s.copyWith(audioKbps: v),
          ),
          Text(
            'Only screen changes are sent, quality adapts to the network, and '
            'silence sends no sound data. '
            'The first connection may need approval on the other device.',
            style: Theme.of(context).textTheme.bodySmall,
          ),
          const SizedBox(height: 12),
          FilledButton.icon(
            key: const ValueKey('remote-desktop-connect'),
            onPressed: () => Navigator.pop(context, s),
            icon: const Icon(Icons.cast_connected),
            label: const Text('Connect'),
          ),
        ],
      ),
    ),
  );
}

/// Full-screen viewer backed by a native low-latency decoder texture.
class RemoteDesktopScreen extends StatefulWidget {
  const RemoteDesktopScreen({
    super.key,
    required this.core,
    required this.peerId,
    required this.name,
    required this.settings,
  });
  final CoreBridge core;
  final String peerId;
  final String name;
  final DesktopViewSettings settings;
  @override
  State<RemoteDesktopScreen> createState() => _RemoteDesktopScreenState();
}

class _RemoteDesktopScreenState extends State<RemoteDesktopScreen>
    with WidgetsBindingObserver {
  final _link = _DesktopLink.create();

  /// The screen is not in front (another app, the home screen, screen off):
  /// the host stops sending picture, sound and pointer until it is back.
  bool _away = false;
  StreamSubscription<Map<String, dynamic>>? _sub;
  int? _texture;
  String? _error;
  String _phase = 'Connecting…';
  Map<String, dynamic> _hello = {};
  Map<String, dynamic> _status = {};
  Size _video = const Size(16, 9);
  late String _mode = widget.settings.mode;
  bool _chrome = true;
  bool _keyboard = false;
  final Set<int> _latched = {};
  final _text = TextEditingController(text: _sentinel);
  final _textFocus = FocusNode();
  final _keyFocus = FocusNode();
  static const _sentinel = '  ';

  // Trackpad state.
  Offset _cursor = const Offset(0.5, 0.5);

  /// Last pointer position sent, for hosts whose video has no pointer.
  final _pointer = ValueNotifier<Offset?>(null);

  /// The host's own cursor (shape and position), when it reports one.
  final _hostCursor = ValueNotifier<_HostCursor?>(null);
  ui.Image? _cursorImage;
  int _cursorSerial = 0;

  Future<void> _onCursor(Map<String, dynamic> e) async {
    final sw = (e['sw'] as num?)?.toDouble() ?? 0;
    final sh = (e['sh'] as num?)?.toDouble() ?? 0;
    if (sw <= 0 || sh <= 0) return;
    final serial = (e['serial'] as num?)?.toInt() ?? 0;
    final png = e['png'];
    if (png is String && png.isNotEmpty && serial != _cursorSerial) {
      try {
        final codec = await ui.instantiateImageCodec(base64Decode(png));
        final frame = await codec.getNextFrame();
        if (!mounted) {
          frame.image.dispose();
          return;
        }
        _cursorImage?.dispose();
        _cursorImage = frame.image;
        _cursorSerial = serial;
      } catch (_) {
        return;
      }
    }
    final img = _cursorImage;
    if (img == null) return;
    _hostCursor.value = _HostCursor(
      image: img,
      visible: e['visible'] == true,
      x: ((e['x'] as num?)?.toDouble() ?? 0) / sw,
      y: ((e['y'] as num?)?.toDouble() ?? 0) / sh,
      w: img.width / sw,
      h: img.height / sh,
    );
  }

  final Map<int, _Touch> _touches = {};
  bool _dragging = false;
  Timer? _holdTimer;

  bool get _control => _hello['control'] == true && _mode != 'view';
  bool get _hostTouch =>
      (_hello['inputs'] as List? ?? const []).contains('touch');
  bool get _androidHost => _hello['os'] == 'android';

  bool get _clipboard => _hello['clipboard'] == true && _control;

  /// Last clipboard text exchanged with the host, so neither side echoes.
  String? _clipText;
  Timer? _clipPoll;

  /// Sends this device's clipboard text to the host when it changed.
  Future<void> _sendClipboard({bool force = false}) async {
    if (!_clipboard) return;
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    final text = data?.text;
    if (text == null || text.isEmpty || text.length > (1 << 20)) return;
    if (!force && text == _clipText) return;
    _clipText = text;
    _link.send({'t': 'clip', 'text': text});
  }

  @override
  void initState() {
    super.initState();
    if (Platform.isAndroid) {
      SystemChrome.setEnabledSystemUIMode(SystemUiMode.immersiveSticky);
    }
    WidgetsBinding.instance.addObserver(this);
    _sub = _link.events.listen(_onEvent);
    unawaited(_start());
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    // `inactive` is still on screen (split screen, a dialog over the app).
    final away =
        state == AppLifecycleState.hidden ||
        state == AppLifecycleState.paused ||
        state == AppLifecycleState.detached;
    if (away == _away) return;
    _away = away;
    _link.send({'t': away ? 'pause' : 'resume'});
  }

  Future<void> _start() async {
    final core = widget.core;
    if (core is! LocalCore) {
      setState(() => _error = 'Remote desktop needs the local core.');
      return;
    }
    try {
      final s = widget.settings;
      final id = await _link.start(core, [
        'desktop',
        'attach',
        widget.peerId,
        if (s.height > 0) ...['--height', '${s.height}', '--width', '0'],
        '--fps',
        '${s.fps}',
        '--kbps',
        '${s.maxKbps}',
        '--mode',
        s.mode,
        // Linux plays the sound in the CLI; Android decodes it natively.
        '--audio',
        s.audioKbps <= 0 ? 'off' : (Platform.isAndroid ? 'relay' : 'play'),
        '--audio-kbps',
        '${s.audioKbps}',
      ]);
      if (_away) _link.send({'t': 'pause'});
      if (mounted) setState(() => _texture = id);
    } on PlatformException catch (e) {
      if (mounted) setState(() => _error = e.message ?? e.code);
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    }
  }

  void _onEvent(Map<String, dynamic> e) {
    if (!mounted) return;
    setState(() {
      switch (e['type']) {
        case 'hello':
          _hello = e;
          _phase = '';
          final w = (e['screen_width'] as num?)?.toDouble() ?? 16;
          final h = (e['screen_height'] as num?)?.toDouble() ?? 9;
          if (w > 0 && h > 0) _video = Size(w, h);
          // Desktop viewers follow the local clipboard; Android warns on
          // every background read, so it sends on request instead.
          if (_clipboard && !Platform.isAndroid) {
            _clipPoll ??= Timer.periodic(const Duration(seconds: 1), (_) {
              if (!_away) unawaited(_sendClipboard());
            });
          }
        case 'size':
          final w = (e['width'] as num?)?.toDouble() ?? 0;
          final h = (e['height'] as num?)?.toDouble() ?? 0;
          if (w > 0 && h > 0) _video = Size(w, h);
        case 'status':
          _status = e;
        case 'cursor':
          unawaited(_onCursor(e));
        case 'clip':
          final text = '${e['text'] ?? ''}';
          if (text.isNotEmpty && text != _clipText) {
            _clipText = text;
            unawaited(Clipboard.setData(ClipboardData(text: text)));
          }
        case 'closed':
          _error = '${e['reason'] ?? 'The session ended.'}';
        case 'log':
          final text = '${e['text'] ?? ''}'.trim();
          if (_hello.isEmpty && text.isNotEmpty) {
            _error = _friendlyError(text);
          }
      }
    });
  }

  String _friendlyError(String log) {
    if (log.contains('desktop_access_required')) {
      return 'This device is not allowed to view that screen. On the other '
          'device, open Devices → this device → Remote desktop access.';
    }
    if (log.contains('desktop_busy')) {
      return 'Someone else is viewing that screen right now.';
    }
    if (log.contains('desktop_unavailable')) {
      final m = RegExp(r'"message":"([^"]+)"').firstMatch(log);
      return m?.group(1) ?? 'Screen sharing is not available there.';
    }
    final lines = log.split('\n').where((l) => l.trim().isNotEmpty);
    return lines.isEmpty ? 'Could not connect.' : lines.last;
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    if (Platform.isAndroid) {
      SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
    }
    _holdTimer?.cancel();
    _clipPoll?.cancel();
    unawaited(_sub?.cancel());
    unawaited(_link.stop());
    _text.dispose();
    _textFocus.dispose();
    _pointer.dispose();
    _hostCursor.dispose();
    _cursorImage?.dispose();
    _keyFocus.dispose();
    super.dispose();
  }

  void _send(Map<String, Object?> input) {
    if (_texture == null || !_control) return;
    _link.send({'t': 'input', ...input});
  }

  int _n(double v) => (v.clamp(0.0, 1.0) * 65535).round();

  void _move(Offset p) {
    _pointer.value = p;
    _send({'kind': 'move', 'x': _n(p.dx), 'y': _n(p.dy)});
  }

  void _button(int button, bool down, Offset p) {
    _pointer.value = p;
    _send({
      'kind': 'button',
      'button': button,
      'down': down,
      'x': _n(p.dx),
      'y': _n(p.dy),
    });
  }

  void _click(int button, Offset p) {
    _button(button, true, p);
    _button(button, false, p);
  }

  void _key(int code, bool down) =>
      _send({'kind': 'key', 'code': code, 'down': down});

  /// Presses [code] with any latched modifiers (Ctrl, Alt, Super, Shift).
  void _tapKey(int code) {
    final mods = _latched.toList();
    for (final m in mods) {
      _key(m, true);
    }
    _key(code, true);
    _key(code, false);
    for (final m in mods.reversed) {
      _key(m, false);
    }
    if (mods.isNotEmpty) setState(_latched.clear);
  }

  // --- Pointer handling ---------------------------------------------------

  Offset _norm(Offset local, Size box) =>
      Offset(local.dx / box.width, local.dy / box.height);

  void _down(PointerDownEvent e, Size box) {
    if (!_control) return;
    final p = _norm(e.localPosition, box);
    if (e.kind == PointerDeviceKind.mouse) {
      _move(p);
      _button(_mouseButton(e.buttons), true, p);
      return;
    }
    final slot = _freeSlot();
    _touches[e.pointer] = _Touch(slot, e.localPosition, DateTime.now());
    if (_mode == 'touch') {
      if (_hostTouch) {
        _send({
          'kind': 'touch',
          'id': slot,
          'action': 0,
          'x': _n(p.dx),
          'y': _n(p.dy),
        });
      } else if (_touches.length == 1) {
        _move(p);
        _button(1, true, p);
      }
      return;
    }
    // Trackpad: holding still then moving starts a drag.
    if (_touches.length == 1) {
      _holdTimer?.cancel();
      _holdTimer = Timer(const Duration(milliseconds: 450), () {
        final t = _touches[e.pointer];
        if (t != null && t.moved < 8 && !_dragging) {
          _dragging = true;
          HapticFeedback.selectionClick();
          _button(1, true, _cursor);
        }
      });
    }
  }

  void _moveEvent(PointerMoveEvent e, Size box) {
    if (!_control) return;
    final p = _norm(e.localPosition, box);
    if (e.kind == PointerDeviceKind.mouse) {
      _move(p);
      return;
    }
    final t = _touches[e.pointer];
    if (t == null) return;
    t.moved += e.delta.distance;
    if (_mode == 'touch') {
      if (_hostTouch) {
        _send({
          'kind': 'touch',
          'id': t.slot,
          'action': 1,
          'x': _n(p.dx),
          'y': _n(p.dy),
        });
      } else if (_touches.length == 1) {
        _move(p);
      }
      return;
    }
    if (_touches.length >= 2) {
      // Two fingers scroll; natural direction like a touchpad.
      t.scroll += e.delta.dy;
      if (t.scroll.abs() >= 12) {
        _send({'kind': 'wheel', 'dx': 0, 'dy': (-t.scroll * 4).round()});
        t.scroll = 0;
      }
      return;
    }
    if (t.moved > 8) _holdTimer?.cancel();
    final speed = 1.4 + math.min(2.0, e.delta.distance / 12);
    _cursor = Offset(
      (_cursor.dx + e.delta.dx * speed / box.width).clamp(0.0, 1.0),
      (_cursor.dy + e.delta.dy * speed / box.height).clamp(0.0, 1.0),
    );
    _move(_cursor);
  }

  void _up(PointerEvent e, Size box) {
    if (!_control) return;
    final p = _norm(e.localPosition, box);
    if (e.kind == PointerDeviceKind.mouse) {
      _button(_lastMouseButton, false, p);
      return;
    }
    final t = _touches.remove(e.pointer);
    if (t == null) return;
    if (_mode == 'touch') {
      if (_hostTouch) {
        _send({
          'kind': 'touch',
          'id': t.slot,
          'action': e is PointerCancelEvent ? 3 : 2,
          'x': _n(p.dx),
          'y': _n(p.dy),
        });
      } else if (_touches.isEmpty) {
        _button(1, false, p);
      }
      return;
    }
    _holdTimer?.cancel();
    final quick = DateTime.now().difference(t.at).inMilliseconds < 250;
    if (_dragging && _touches.isEmpty) {
      _dragging = false;
      _button(1, false, _cursor);
    } else if (!t.consumed && quick && t.moved < 10) {
      if (_touches.isNotEmpty) {
        // Two-finger tap: right click once, ignoring the other finger.
        _click(3, _cursor);
        for (final other in _touches.values) {
          other.consumed = true;
        }
      } else {
        _click(1, _cursor);
      }
    }
  }

  int _lastMouseButton = 1;
  int _mouseButton(int buttons) {
    _lastMouseButton = switch (buttons) {
      kSecondaryMouseButton => 3,
      kMiddleMouseButton => 2,
      kBackMouseButton => 4,
      kForwardMouseButton => 5,
      _ => 1,
    };
    return _lastMouseButton;
  }

  int _freeSlot() {
    final used = _touches.values.map((t) => t.slot).toSet();
    for (var i = 0; i < 10; i++) {
      if (!used.contains(i)) return i;
    }
    return 9;
  }

  // --- Keyboard -------------------------------------------------------------

  KeyEventResult _onKey(FocusNode node, KeyEvent e) {
    if (!_control || e is KeyRepeatEvent) return KeyEventResult.ignored;
    final code = hidToEvdev[e.physicalKey.usbHidUsage & 0xffff];
    if (code == null) return KeyEventResult.ignored;
    _key(code, e is KeyDownEvent);
    return KeyEventResult.handled;
  }

  void _onTextChanged(String value) {
    if (value.length < _sentinel.length) {
      _tapKey(14); // Backspace
    } else if (value.length > _sentinel.length) {
      final typed = value.substring(_sentinel.length);
      if (_latched.isNotEmpty && typed.length == 1) {
        final code = _asciiEvdev(typed);
        if (code != null) _tapKey(code);
      } else {
        _send({'kind': 'text', 'text': typed});
      }
    }
    _text.value = const TextEditingValue(
      text: _sentinel,
      selection: TextSelection.collapsed(offset: _sentinel.length),
    );
  }

  int? _asciiEvdev(String ch) {
    final c = ch.toLowerCase().codeUnitAt(0);
    if (c >= 0x61 && c <= 0x7a) return hidToEvdev[0x04 + c - 0x61];
    if (c >= 0x31 && c <= 0x39) return 2 + c - 0x31;
    if (c == 0x30) return 11;
    return null;
  }

  void _toggleKeyboard() {
    setState(() => _keyboard = !_keyboard);
    if (_keyboard) {
      _textFocus.requestFocus();
      SystemChannels.textInput.invokeMethod('TextInput.show');
    } else {
      _textFocus.unfocus();
      _keyFocus.requestFocus();
    }
  }

  // --- UI ------------------------------------------------------------------

  @override
  Widget build(BuildContext context) =>
      // Has its own key and touch feedback settings.
      CircuitHapticsOptOut(child: _buildScreen(context));

  Widget _buildScreen(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final texture = _texture;
    return Scaffold(
      backgroundColor: Colors.black,
      body: Focus(
        focusNode: _keyFocus,
        autofocus: true,
        onKeyEvent: _onKey,
        child: Stack(
          children: [
            Center(
              child: AspectRatio(
                aspectRatio: _video.width / _video.height,
                child: LayoutBuilder(
                  builder: (context, box) {
                    final size = Size(box.maxWidth, box.maxHeight);
                    return Listener(
                      behavior: HitTestBehavior.opaque,
                      onPointerDown: (e) => _down(e, size),
                      onPointerMove: (e) => _moveEvent(e, size),
                      onPointerHover: (e) {
                        if (_control && e.kind == PointerDeviceKind.mouse) {
                          _move(_norm(e.localPosition, size));
                        }
                      },
                      onPointerUp: (e) => _up(e, size),
                      onPointerCancel: (e) => _up(e, size),
                      onPointerSignal: (e) {
                        if (_control && e is PointerScrollEvent) {
                          _send({
                            'kind': 'wheel',
                            'dx': 0,
                            'dy': -(e.scrollDelta.dy.sign * 120).round(),
                          });
                        }
                      },
                      child: texture == null
                          ? const SizedBox.expand()
                          : Stack(
                              fit: StackFit.expand,
                              children: [
                                Texture(textureId: texture),
                                if (_hello['local_cursor'] == true)
                                  _LocalPointer(
                                    pointer: _control ? _pointer : null,
                                    host: _hostCursor,
                                    size: size,
                                  ),
                              ],
                            ),
                    );
                  },
                ),
              ),
            ),
            if (_error != null || _phase.isNotEmpty)
              Center(
                child: Card(
                  child: Padding(
                    padding: const EdgeInsets.all(20),
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        if (_error == null) const CircularProgressIndicator(),
                        if (_error != null)
                          Icon(Icons.desktop_access_disabled, color: cs.error),
                        const SizedBox(height: 12),
                        ConstrainedBox(
                          constraints: const BoxConstraints(maxWidth: 360),
                          child: Text(
                            _error ??
                                '$_phase\nApprove screen sharing on '
                                    '${widget.name} if it asks.',
                            textAlign: TextAlign.center,
                          ),
                        ),
                        if (_error != null) ...[
                          const SizedBox(height: 12),
                          FilledButton(
                            onPressed: () => Navigator.pop(context),
                            child: const Text('Close'),
                          ),
                        ],
                      ],
                    ),
                  ),
                ),
              ),
            // Hidden field that receives soft-keyboard text.
            Positioned(
              left: 0,
              bottom: 0,
              width: 1,
              height: 1,
              child: Opacity(
                opacity: 0,
                child: TextField(
                  key: const ValueKey('remote-desktop-text'),
                  controller: _text,
                  focusNode: _textFocus,
                  autocorrect: false,
                  enableSuggestions: false,
                  keyboardType: TextInputType.visiblePassword,
                  onChanged: _onTextChanged,
                  onSubmitted: (_) {
                    _tapKey(28);
                    _textFocus.requestFocus();
                  },
                ),
              ),
            ),
            if (_chrome) _toolbar(cs),
            if (!_chrome)
              Positioned(
                top: 8,
                right: 8,
                child: IconButton.filledTonal(
                  tooltip: 'Show controls',
                  onPressed: () => setState(() => _chrome = true),
                  icon: const Icon(Icons.expand_more),
                ),
              ),
          ],
        ),
      ),
    );
  }

  Widget _toolbar(ColorScheme cs) {
    final kbps = _status['kbps'];
    final fps = (_status['fps'] as num?)?.round();
    final rtt = _status['rtt_ms'];
    return Positioned(
      top: 0,
      left: 0,
      right: 0,
      child: SafeArea(
        child: Material(
          color: Colors.black.withValues(alpha: 0.6),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  IconButton(
                    tooltip: 'Disconnect',
                    color: Colors.white,
                    onPressed: () => Navigator.pop(context),
                    icon: const Icon(Icons.close),
                  ),
                  Expanded(
                    child: Text(
                      [
                        widget.name,
                        if (fps != null) '$fps fps',
                        if (kbps != null) '${kbps}kbps',
                        if (rtt != null && rtt != 0) '${rtt}ms',
                        if (_hello.isNotEmpty && !_control) 'view only',
                      ].join(' · '),
                      style: const TextStyle(color: Colors.white),
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                  if (_hello['control'] == true)
                    PopupMenuButton<String>(
                      tooltip: 'Input mode',
                      icon: Icon(
                        _mode == 'mouse'
                            ? Icons.mouse_outlined
                            : _mode == 'touch'
                            ? Icons.touch_app_outlined
                            : Icons.visibility_outlined,
                        color: Colors.white,
                      ),
                      onSelected: (v) => setState(() => _mode = v),
                      itemBuilder: (_) => const [
                        PopupMenuItem(value: 'touch', child: Text('Touch')),
                        PopupMenuItem(
                          value: 'mouse',
                          child: Text('Mouse (trackpad)'),
                        ),
                        PopupMenuItem(value: 'view', child: Text('View only')),
                      ],
                    ),
                  if (_clipboard && Platform.isAndroid)
                    IconButton(
                      tooltip: 'Send clipboard',
                      color: Colors.white,
                      onPressed: () => unawaited(_sendClipboard(force: true)),
                      icon: const Icon(Icons.content_paste_go),
                    ),
                  if (_control)
                    IconButton(
                      tooltip: 'Keyboard',
                      color: Colors.white,
                      isSelected: _keyboard,
                      onPressed: _toggleKeyboard,
                      icon: const Icon(Icons.keyboard_outlined),
                    ),
                  IconButton(
                    tooltip: 'Hide controls',
                    color: Colors.white,
                    onPressed: () => setState(() => _chrome = false),
                    icon: const Icon(Icons.expand_less),
                  ),
                ],
              ),
              if (_control) _keysRow(),
            ],
          ),
        ),
      ),
    );
  }

  Widget _keysRow() {
    Widget key(String label, int code, {bool latch = false}) {
      final on = _latched.contains(code);
      return Padding(
        padding: const EdgeInsets.symmetric(horizontal: 3),
        child: ActionChip(
          label: Text(label),
          backgroundColor: on ? Colors.white : null,
          onPressed: () {
            if (latch) {
              setState(() => on ? _latched.remove(code) : _latched.add(code));
            } else {
              _tapKey(code);
            }
          },
        ),
      );
    }

    Widget action(IconData icon, String tip, int code) => IconButton(
      tooltip: tip,
      color: Colors.white,
      onPressed: () => _send({'kind': 'action', 'code': code}),
      icon: Icon(icon),
    );

    return SizedBox(
      height: 48,
      child: ListView(
        scrollDirection: Axis.horizontal,
        padding: const EdgeInsets.symmetric(horizontal: 8),
        children: [
          if (_androidHost) ...[
            action(Icons.arrow_back, 'Back', 1),
            action(Icons.circle_outlined, 'Home', 2),
            action(Icons.crop_square, 'Recents', 3),
            action(Icons.notifications_outlined, 'Notifications', 7),
          ],
          key('Esc', 1),
          key('Tab', 15),
          key('Ctrl', 29, latch: true),
          key('Alt', 56, latch: true),
          key('Shift', 42, latch: true),
          key('Super', 125, latch: true),
          key('←', 105),
          key('↑', 103),
          key('↓', 108),
          key('→', 106),
          key('Enter', 28),
          key('⌫', 14),
          key('Del', 111),
          key('Home', 102),
          key('End', 107),
          key('PgUp', 104),
          key('PgDn', 109),
          for (var i = 1; i <= 12; i++) key('F$i', i <= 10 ? 58 + i : 76 + i),
        ],
      ),
    );
  }
}

class _Touch {
  _Touch(this.slot, this.start, this.at);
  final int slot;
  final Offset start;
  final DateTime at;
  double moved = 0;
  double scroll = 0;
  bool consumed = false;
}

/// USB HID keyboard usages (page 7, low 16 bits) to Linux evdev key codes.
const Map<int, int> hidToEvdev = {
  0x04: 30, 0x05: 48, 0x06: 46, 0x07: 32, 0x08: 18, 0x09: 33, 0x0a: 34, //
  0x0b: 35, 0x0c: 23, 0x0d: 36, 0x0e: 37, 0x0f: 38, 0x10: 50, 0x11: 49,
  0x12: 24, 0x13: 25, 0x14: 16, 0x15: 19, 0x16: 31, 0x17: 20, 0x18: 22,
  0x19: 47, 0x1a: 17, 0x1b: 45, 0x1c: 21, 0x1d: 44,
  0x1e: 2, 0x1f: 3, 0x20: 4, 0x21: 5, 0x22: 6, 0x23: 7, 0x24: 8, 0x25: 9,
  0x26: 10, 0x27: 11,
  0x28: 28, 0x29: 1, 0x2a: 14, 0x2b: 15, 0x2c: 57, 0x2d: 12, 0x2e: 13,
  0x2f: 26, 0x30: 27, 0x31: 43, 0x33: 39, 0x34: 40, 0x35: 41, 0x36: 51,
  0x37: 52, 0x38: 53, 0x39: 58,
  0x3a: 59, 0x3b: 60, 0x3c: 61, 0x3d: 62, 0x3e: 63, 0x3f: 64, 0x40: 65,
  0x41: 66, 0x42: 67, 0x43: 68, 0x44: 87, 0x45: 88,
  0x46: 99, 0x47: 70, 0x48: 119, 0x49: 110, 0x4a: 102, 0x4b: 104,
  0x4c: 111, 0x4d: 107, 0x4e: 109, 0x4f: 106, 0x50: 105, 0x51: 108,
  0x52: 103,
  0xe0: 29, 0xe1: 42, 0xe2: 56, 0xe3: 125, 0xe4: 97, 0xe5: 54, 0xe6: 100,
  0xe7: 126,
};

/// One viewer session: a native decoder texture plus the attach process.
abstract class _DesktopLink {
  /// Starts `desktop attach` with [args] and returns the texture to show.
  Future<int> start(LocalCore core, List<String> args);
  void send(Map<String, Object?> line);
  Stream<Map<String, dynamic>> get events;
  Future<void> stop();

  static _DesktopLink create() =>
      Platform.isLinux ? _LinuxDesktopLink() : _AndroidDesktopLink();
}

/// Android: Kotlin runs the CLI and decodes with MediaCodec.
class _AndroidDesktopLink implements _DesktopLink {
  static const _channel = EventChannel('dev.covey/desktop');
  final _events = StreamController<Map<String, dynamic>>.broadcast();
  StreamSubscription<dynamic>? _sub;
  int? _id;

  @override
  Stream<Map<String, dynamic>> get events => _events.stream;

  @override
  Future<int> start(LocalCore core, List<String> args) async {
    _sub = _channel.receiveBroadcastStream().listen((raw) {
      if (raw is Map && raw['session'] == _id) {
        _events.add(Map<String, dynamic>.from(raw));
      }
    });
    final full = await core.cliArguments(args);
    final id = await LocalCore.channel.invokeMethod<int>('desktopStart', {
      'args': full,
    });
    _id = id;
    return id!;
  }

  @override
  void send(Map<String, Object?> line) {
    final id = _id;
    if (id == null) return;
    unawaited(
      LocalCore.channel.invokeMethod('desktopSend', {
        'id': id,
        'line': jsonEncode(line),
      }),
    );
  }

  @override
  Future<void> stop() async {
    final id = _id;
    _id = null;
    await _sub?.cancel();
    await _events.close();
    if (id != null) {
      await LocalCore.channel.invokeMethod('desktopStop', {'id': id});
    }
  }
}

/// Linux: the CLI decodes into shared memory that the runner's texture
/// maps; Dart only relays small frame notifications and input lines.
class _LinuxDesktopLink implements _DesktopLink {
  static const _channel = MethodChannel('dev.covey/linux_desktop');
  static int _next = 0;
  final _events = StreamController<Map<String, dynamic>>.broadcast();
  Process? _process;
  int? _texture;
  String? _path;
  final _stderr = StringBuffer();
  int _w = 0, _h = 0;
  bool _stopping = false;

  @override
  Stream<Map<String, dynamic>> get events => _events.stream;

  @override
  Future<int> start(LocalCore core, List<String> args) async {
    final dir =
        Platform.environment['XDG_RUNTIME_DIR'] ?? Directory.systemTemp.path;
    _path = '$dir/covey-desktop-$pid-${_next++}.shm';
    final texture = await _channel.invokeMethod<int>('open', {'path': _path});
    _texture = texture;
    final p = await core.startCliProcess([...args, '--render', 'shm:$_path']);
    _process = p;
    p.stderr
        .transform(utf8.decoder)
        .listen((t) => _stderr.write(t), onError: (_) {});
    _read(p.stdout);
    unawaited(
      p.exitCode.then((_) {
        if (_stopping || _events.isClosed) return;
        final log = _stderr.toString().trim();
        if (log.isNotEmpty) _events.add({'type': 'log', 'text': log});
        _events.add({'type': 'closed', 'reason': 'The session ended.'});
      }),
    );
    return texture!;
  }

  void _read(Stream<List<int>> out) {
    // Only small messages arrive here (video stays in shared memory).
    final pending = <int>[];
    out.listen((chunk) {
      pending.addAll(chunk);
      var at = 0;
      while (pending.length - at >= 5) {
        final len =
            (pending[at + 1] << 24) |
            (pending[at + 2] << 16) |
            (pending[at + 3] << 8) |
            pending[at + 4];
        if (pending.length - at < 5 + len) break;
        _message(pending[at], pending.sublist(at + 5, at + 5 + len));
        at += 5 + len;
      }
      pending.removeRange(0, at);
    });
  }

  void _message(int kind, List<int> payload) {
    if (_events.isClosed) return;
    Map<String, dynamic> json() =>
        Map<String, dynamic>.from(jsonDecode(utf8.decode(payload)) as Map);
    switch (kind) {
      case 1:
        _events.add({'type': 'hello', ...json()});
      case 2:
        _events.add({'type': 'config', ...json()});
      case 64:
        _events.add({'type': 'status', ...json()});
      case 7:
        _events.add({'type': 'clip', 'text': utf8.decode(payload)});
      case 11:
        _events.add({'type': 'cursor', ...json()});
      case 65:
        final f = json();
        final w = f['width'] as int? ?? 0, h = f['height'] as int? ?? 0;
        if (w != _w || h != _h) {
          _w = w;
          _h = h;
          _events.add({'type': 'size', 'width': w, 'height': h});
        }
        unawaited(_channel.invokeMethod('frame', {'id': _texture}));
      case 10:
        _events.add({'type': 'closed', 'reason': json()['reason']});
    }
  }

  @override
  void send(Map<String, Object?> line) {
    try {
      _process?.stdin.writeln(jsonEncode(line));
    } catch (_) {}
  }

  @override
  Future<void> stop() async {
    _stopping = true;
    send({'t': 'bye'});
    final p = _process;
    if (p != null) {
      await p.exitCode.timeout(
        const Duration(seconds: 2),
        onTimeout: () {
          p.kill();
          return -1;
        },
      );
    }
    final texture = _texture;
    if (texture != null) {
      await _channel.invokeMethod('close', {'id': texture});
    }
    final path = _path;
    if (path != null) {
      try {
        File(path).deleteSync();
      } catch (_) {}
    }
    await _events.close();
  }
}

/// Settings: let paired devices view or control this device's screen.
class DesktopHostSettings extends StatefulWidget {
  const DesktopHostSettings({super.key, this.contentPadding, this.core});

  /// On Linux, used to check whether a capture backend works here.
  final CoreBridge? core;

  /// Padding of each row; null keeps the list-tile default.
  final EdgeInsetsGeometry? contentPadding;
  @override
  State<DesktopHostSettings> createState() => _DesktopHostSettingsState();
}

class _DesktopHostSettingsState extends State<DesktopHostSettings>
    with WidgetsBindingObserver {
  Map<String, dynamic> status = {};

  /// Linux: null while unknown, '' when a backend works, else why none does.
  String? _linuxReason;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    if (Platform.isAndroid) {
      unawaited(_call());
    } else {
      unawaited(_checkBackends());
    }
  }

  Future<void> _checkBackends() async {
    final core = widget.core;
    if (core == null) return;
    try {
      final reply = await core.run(['desktop', 'backends']);
      if (reply is! List) return;
      String reason = '';
      var ok = false;
      for (final b in reply.whereType<Map>()) {
        if (b['id'] == 'test-pattern-v1') continue;
        if (b['available'] == true) {
          ok = true;
          break;
        }
        reason = '${b['reason'] ?? ''}';
      }
      if (mounted) setState(() => _linuxReason = ok ? '' : reason);
    } catch (_) {}
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    // Back from Android's accessibility settings.
    if (state == AppLifecycleState.resumed && Platform.isAndroid) {
      unawaited(_call());
    }
  }

  Future<void> _call([bool? enable]) async {
    try {
      final r = await LocalCore.channel.invokeMapMethod<String, dynamic>(
        'desktopHost',
        {'enable': ?enable},
      );
      if (mounted && r != null) setState(() => status = r);
    } on PlatformException catch (_) {}
  }

  @override
  Widget build(BuildContext context) {
    if (!Platform.isAndroid) {
      final reason = _linuxReason;
      return ListTile(
        key: const ValueKey('settings-desktop-host'),
        contentPadding: widget.contentPadding,
        title: Text(
          reason == null
              ? 'Remote desktop'
              : reason.isEmpty
              ? 'Remote desktop · Ready'
              : 'Remote desktop · Unavailable',
        ),
        subtitle: Text(
          reason != null && reason.isNotEmpty
              ? 'Other devices cannot see this screen: $reason.'
              : 'Paired devices you allow (Devices → device → Remote desktop access) '
                    'can view or control this screen. The first session asks for '
                    'approval on this computer; later sessions start without asking.',
        ),
      );
    }
    final on = status['enabled'] == true;
    final privileged = status['privileged'] == true;
    final a11y = status['accessibility'] == true;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        SwitchListTile(
          key: const ValueKey('settings-desktop-host'),
          contentPadding: widget.contentPadding,
          title: const Text('Share this phone\'s screen'),
          subtitle: Text(
            !on
                ? 'Let allowed devices view or control it'
                : privileged
                ? 'On · no prompt (Root/Shizuku)'
                : 'On · asks before each session',
          ),
          value: on,
          onChanged: (v) => _call(v),
        ),
        if (on && !privileged)
          ListTile(
            key: const ValueKey('settings-desktop-accessibility'),
            contentPadding: widget.contentPadding,
            leading: Icon(
              a11y ? Icons.check_circle_outline : Icons.touch_app_outlined,
            ),
            title: const Text('Remote control'),
            subtitle: Text(
              a11y
                  ? 'Enabled: allowed devices can tap, swipe and use Back, Home and Recents.'
                  : 'View only until you enable "Covey remote control" in Accessibility.',
            ),
            trailing: a11y
                ? null
                : TextButton(
                    onPressed: () => LocalCore.channel.invokeMethod(
                      'desktopAccessibilitySettings',
                    ),
                    child: const Text('Enable'),
                  ),
          ),
        if (on && status['sound_supported'] == true)
          ListTile(
            key: const ValueKey('settings-desktop-sound'),
            contentPadding: widget.contentPadding,
            leading: Icon(
              status['sound'] == true
                  ? Icons.volume_up_outlined
                  : Icons.volume_off_outlined,
            ),
            title: const Text('Share sound'),
            subtitle: Text(
              status['sound'] == true
                  ? 'Viewers who turn on sound hear what apps play (not calls, '
                        'and not apps that block capture).'
                  : 'Needs the microphone permission, which Android uses for '
                        'sharing app sound. Nothing is recorded from the microphone.',
            ),
            trailing: status['sound'] == true
                ? null
                : TextButton(
                    onPressed: () async {
                      try {
                        await LocalCore.channel.invokeMethod(
                          'requestAppPermission',
                          {'id': 'microphone'},
                        );
                      } on PlatformException catch (_) {}
                      await _call();
                    },
                    child: const Text('Allow'),
                  ),
          ),
      ],
    );
  }
}

class _HostCursor {
  const _HostCursor({
    required this.image,
    required this.visible,
    required this.x,
    required this.y,
    required this.w,
    required this.h,
  });

  final ui.Image image;
  final bool visible;

  /// Top-left corner and size, as fractions of the screen.
  final double x, y, w, h;
}

/// Draws the pointer for hosts whose video has none (Linux root capture
/// reads the display before the cursor is added). The host's real cursor
/// shape and position are used when it sends them; otherwise an arrow
/// follows the pointer this viewer sends.
class _LocalPointer extends StatelessWidget {
  const _LocalPointer({
    required this.pointer,
    required this.host,
    required this.size,
  });

  final ValueNotifier<Offset?>? pointer;
  final ValueNotifier<_HostCursor?> host;
  final Size size;

  @override
  Widget build(BuildContext context) => IgnorePointer(
    child: ValueListenableBuilder<_HostCursor?>(
      valueListenable: host,
      builder: (context, c, _) {
        if (c != null) {
          if (!c.visible) return const SizedBox.shrink();
          return Stack(
            children: [
              Positioned(
                left: c.x * size.width,
                top: c.y * size.height,
                width: c.w * size.width,
                height: c.h * size.height,
                child: RawImage(
                  image: c.image,
                  fit: BoxFit.fill,
                  filterQuality: FilterQuality.medium,
                ),
              ),
            ],
          );
        }
        final local = pointer;
        if (local == null) return const SizedBox.shrink();
        return ValueListenableBuilder<Offset?>(
          valueListenable: local,
          builder: (context, p, _) {
            if (p == null) return const SizedBox.shrink();
            return Stack(
              children: [
                Positioned(
                  left: p.dx * size.width - 3,
                  top: p.dy * size.height - 2,
                  // An upward arrow tilted like a desktop pointer.
                  child: Transform.rotate(
                    angle: -0.52,
                    alignment: Alignment.topLeft,
                    child: const Icon(
                      Icons.navigation,
                      size: 20,
                      color: Colors.white,
                      shadows: [Shadow(blurRadius: 2)],
                    ),
                  ),
                ),
              ],
            );
          },
        );
      },
    ),
  );
}
