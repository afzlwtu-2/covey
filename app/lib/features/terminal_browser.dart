import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';

/// The browser pane above the Android terminal's local tabs. The page lives until the pane is
/// closed; hiding it, or switching to another device's tab, keeps it running (out of sight, at
/// full size) so agents driving it over CDP keep working. With agent control on, an agent can
/// start the page with no pane at all, and opening the pane shows it.
class TerminalBrowserController extends ChangeNotifier {
  TerminalBrowserController() {
    _live.add(this);
    _channel.setMethodCallHandler(_dispatch);
  }

  /// Every controller (the terminal's and an agent chat's) hears the one page's events.
  static final _live = <TerminalBrowserController>{};

  static Future<Object?> _dispatch(MethodCall call) async {
    for (final c in _live.toList()) {
      c._handle(call);
    }
    return null;
  }

  void _handle(MethodCall call) {
    if (call.method == 'state' && call.arguments is Map) {
      final state = Map<String, dynamic>.from(call.arguments as Map);
      if (state['closed'] == true) {
        // The one page ended (closed from the terminal or a chat): every pane closes.
        backgroundPage = false;
        open = false;
        hidden = false;
        editing = false;
        notifyListeners();
      } else {
        _apply(state);
      }
    } else if (call.method == 'picked' && call.arguments is String) {
      final waiting = _pick;
      if (waiting == null || waiting.isCompleted) return;
      try {
        final value = jsonDecode(call.arguments as String);
        waiting.complete(
          value is Map ? Map<String, dynamic>.from(value) : null,
        );
      } catch (_) {
        waiting.complete(null);
      }
      _pick = null;
      notifyListeners();
    }
  }

  @override
  void dispose() {
    _live.remove(this);
    if (_pick case final waiting? when !waiting.isCompleted) {
      waiting.complete(null);
    }
    super.dispose();
  }

  Completer<Map<String, dynamic>?>? _pick;

  /// Waiting for the user to tap an element on the page.
  bool get picking => _pick != null;

  /// "Point at an element": the next tap on the page is reported instead of reaching it.
  /// Null when cancelled.
  Future<Map<String, dynamic>?> pick() async {
    cancelPick();
    final waiting = _pick = Completer<Map<String, dynamic>?>();
    notifyListeners();
    try {
      await _channel.invokeMethod<void>('pick');
    } on PlatformException {
      _pick = null;
      notifyListeners();
      return null;
    }
    return waiting.future;
  }

  void cancelPick() {
    final waiting = _pick;
    if (waiting == null) return;
    _pick = null;
    if (!waiting.isCompleted) waiting.complete(null);
    clearPickMark();
    notifyListeners();
  }

  /// Removes the outline a pick leaves on the page (kept for the screenshot that follows).
  void clearPickMark() => unawaited(
    _channel
        .invokeMethod<void>('pick', {'cancel': true})
        .catchError((Object _) {}),
  );

  /// The page's console lines since it loaded (level, text, source, line, at).
  Future<List<Map<String, dynamic>>> console({bool clear = false}) async {
    try {
      final lines =
          await _channel.invokeListMethod<Object?>('console', {
            'clear': clear,
          }) ??
          const [];
      return [
        for (final l in lines)
          if (l is Map) Map<String, dynamic>.from(l),
      ];
    } catch (_) {
      return const [];
    }
  }

  /// Saves what the page shows as a PNG and returns its path (readable from Covey's Termux).
  Future<String?> screenshot() async {
    try {
      return await _channel.invokeMethod<String>('screenshot');
    } catch (_) {
      return null;
    }
  }

  static const _channel = MethodChannel('dev.covey/terminal_browser');
  static const splitFraction = 0.45;
  static const largeFraction = 0.85;
  static const cdpKey = 'terminal_browser_cdp';
  static const urlKey = 'terminal_browser_url';
  static const desktopKey = 'terminal_browser_desktop';
  static const autoHideKey = 'terminal_browser_autohide';

  /// How long a revealed bar stays up in fullscreen when it auto-hides.
  static const barRevealTime = Duration(seconds: 4);

  CoreBridge? core;
  bool open = false;
  bool hidden = false;

  /// The terminal shows a local tab. The pane belongs to local tabs only: on another
  /// device's tab it steps aside (the page keeps running) and comes back on a local one.
  bool localSession = true;

  /// A page is running with no pane showing it (an agent started or kept it).
  bool backgroundPage = false;
  bool fullscreen = false;
  bool barAutoHide = false;
  bool barRevealed = false;

  /// Where the floating eye was dragged to, as fractions of the pane; null
  /// keeps it at the page's bottom right.
  Offset? eyePosition;
  Timer? _barTimer;
  bool editing = false;
  bool coveyKeyboard = true;
  Size? viewport;
  double fraction = splitFraction;
  String startUrl = '';
  bool desktop = true;
  String url = '';
  String title = '';
  bool canGoBack = false;
  int progress = 100;
  bool cdpEnabled = false;
  bool cdpRunning = false;
  String? cdpError;
  String _savedUrl = '';

  void _apply(Map<String, dynamic> state) {
    url = '${state['url'] ?? ''}';
    title = '${state['title'] ?? ''}';
    canGoBack = state['can_go_back'] == true;
    progress = (state['progress'] as num?)?.toInt() ?? progress;
    desktop = state['desktop'] != false;
    editing = state['editing'] == true && open && !hidden && localSession;
    backgroundPage = state['attached'] == false;
    if (url.isNotEmpty &&
        url != 'about:blank' &&
        progress >= 100 &&
        url != _savedUrl) {
      _savedUrl = url;
      unawaited(_save({urlKey: url}));
    }
    notifyListeners();
  }

  Future<void> _save(Map<String, dynamic> update) async {
    try {
      await core?.appSettings(update: update);
    } catch (_) {}
  }

  Future<void> show(CoreBridge bridge) async {
    core = bridge;
    if (!open) {
      try {
        final settings = await bridge.appSettings();
        startUrl = '${settings[urlKey] ?? ''}';
        desktop = settings[desktopKey] != false;
        cdpEnabled = settings[cdpKey] == true;
        barAutoHide = settings[autoHideKey] == true;
      } catch (_) {}
      open = true;
    }
    hidden = false;
    if (fraction < 0.15) fraction = splitFraction;
    notifyListeners();
  }

  /// Called once the native view exists: applies the agent-control choice.
  Future<void> attached() => setCdp(cdpEnabled, persist: false);

  void setFraction(double value) {
    leaveFullscreen();
    hidden = false;
    fraction = value.clamp(0.12, 0.9);
    notifyListeners();
  }

  void hide() {
    leaveFullscreen();
    editing = false;
    hidden = true;
    notifyListeners();
  }

  void close() {
    leaveFullscreen();
    editing = false;
    open = false;
    hidden = false;
    backgroundPage = false;
    notifyListeners();
    if (defaultTargetPlatform == TargetPlatform.android) {
      unawaited(
        _channel.invokeMethod<void>('close').catchError((Object _) => null),
      );
    }
  }

  /// The terminal switched tabs: [local] is false on another device's tab.
  void setLocalSession(bool local) {
    if (localSession == local) return;
    localSession = local;
    if (!local) {
      leaveFullscreen();
      editing = false;
      _hideBar();
    }
    notifyListeners();
  }

  /// The pane is open but out of the way on another device's tab.
  bool get parked => open && !localSession;

  void setViewport(Size? size) {
    viewport = size;
    notifyListeners();
  }

  /// Fullscreen keeps Android's status bar: hiding it leaves its space
  /// behind as a black band.
  void enterFullscreen(List<DeviceOrientation> orientations) {
    hidden = false;
    fullscreen = true;
    _hideBar();
    unawaited(SystemChrome.setPreferredOrientations(orientations));
    notifyListeners();
  }

  bool leaveFullscreen() {
    if (!fullscreen) return false;
    fullscreen = false;
    _hideBar();
    unawaited(SystemChrome.setPreferredOrientations(const []));
    notifyListeners();
    return true;
  }

  /// With auto-hide, the bar is out of sight until revealed.
  bool get barCollapsed => barOverlays && !barRevealed;

  /// With auto-hide, the page reaches the terminal (or the screen edge in
  /// fullscreen) and the bar floats over its bottom edge while revealed. A
  /// hidden page keeps its bar, the only way back to it.
  bool get barOverlays => barAutoHide && open && !hidden && localSession;

  Future<void> setBarAutoHide(bool value) async {
    barAutoHide = value;
    if (value) {
      revealBar();
    } else {
      _hideBar();
      notifyListeners();
    }
    await _save({autoHideKey: value});
  }

  /// Shows an auto-hiding bar and restarts its timer.
  void revealBar() {
    if (!barOverlays) return;
    _barTimer?.cancel();
    _barTimer = Timer(barRevealTime, () {
      barRevealed = false;
      notifyListeners();
    });
    if (!barRevealed) {
      barRevealed = true;
      notifyListeners();
    }
  }

  void moveEye(Offset fraction) {
    eyePosition = Offset(
      fraction.dx.clamp(0.0, 1.0),
      fraction.dy.clamp(0.0, 1.0),
    );
    notifyListeners();
  }

  void _hideBar() {
    _barTimer?.cancel();
    _barTimer = null;
    barRevealed = false;
  }

  bool dismissKeyboard() {
    if (!editing) return false;
    editing = false;
    notifyListeners();
    return true;
  }

  void useCoveyKeyboard(bool value) {
    if (coveyKeyboard == value) return;
    coveyKeyboard = value;
    if (!value) dismissKeyboard();
    if (open) {
      unawaited(_channel.invokeMethod<void>('keyboard', {'covey': value}));
    }
  }

  Future<void> input(String key, {String? text}) =>
      _channel.invokeMethod<void>('input', {'key': key, 'text': text});

  Future<void> load(String address) async {
    await _channel.invokeMethod<String>('load', {'url': address});
  }

  Future<void> back() => _channel.invokeMethod<void>('back');
  Future<void> reload() => _channel.invokeMethod<void>('reload');

  Future<void> setDesktop(bool value) async {
    desktop = value;
    notifyListeners();
    await _save({desktopKey: value});
    await _channel.invokeMethod<void>('desktop', {'enabled': value});
  }

  Future<String> openExternal() async =>
      await _channel.invokeMethod<String>('openExternal', {'url': url}) ??
      'none';

  Future<void> setCdp(bool value, {bool persist = true}) async {
    cdpEnabled = value;
    if (persist) await _save({cdpKey: value});
    try {
      final status = await _channel.invokeMapMethod<String, dynamic>('cdp', {
        'enabled': value,
      });
      // The listener starts on its own thread; read it back once it is up.
      var settled = status;
      for (var i = 0; value && i < 10 && settled?['running'] != true; i++) {
        if (settled?['error'] != null) break;
        await Future<void>.delayed(const Duration(milliseconds: 200));
        settled = await _channel.invokeMapMethod<String, dynamic>('cdp', {});
      }
      cdpRunning = settled?['running'] == true;
      cdpError = settled?['error'] as String?;
    } on PlatformException catch (error) {
      cdpError = error.message;
    } on MissingPluginException {
      cdpError = 'Not available on this platform';
    }
    notifyListeners();
  }
}

/// Lays the browser pane above [child] (the terminal) with a slim bar between them. All three
/// stay in one Stack so resizing or hiding never recreates the WebView.
class TerminalBrowserSplit extends StatelessWidget {
  const TerminalBrowserSplit({
    super.key,
    required this.controller,
    required this.child,
    this.onPointAt,
    this.onSendPage,
  });

  final TerminalBrowserController controller;
  final Widget child;

  /// An agent chat's feedback actions: point at an element, and send the page to the chat.
  /// With them the bar keeps sizes and auto-hide in its menu, so it fits a phone.
  final VoidCallback? onPointAt;
  final VoidCallback? onSendPage;

  static const barHeight = 28.0;

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: controller,
      builder: (context, _) {
        if (!controller.open) return child;
        return LayoutBuilder(
          builder: (context, constraints) {
            final h = constraints.maxHeight;
            final overlays = controller.barOverlays;
            final barSpace = overlays ? 0.0 : barHeight;
            final parked = controller.parked;
            final webHeight = controller.hidden || parked
                ? (h - barHeight).clamp(1.0, double.infinity)
                : controller.fullscreen
                ? (h - barSpace).clamp(1.0, double.infinity)
                : (controller.fraction * h).clamp(
                    1.0,
                    (h - barSpace - 40).clamp(1.0, double.infinity),
                  );
            final barTop = controller.hidden
                ? 0.0
                : overlays
                ? (webHeight - barHeight).clamp(0.0, double.infinity)
                : webHeight;
            return Stack(
              clipBehavior: Clip.hardEdge,
              children: [
                Positioned(
                  // Hidden, or on another device's tab: parked just below the pane,
                  // clipped out of sight but still attached at full size, so the page
                  // keeps running for agents.
                  top: controller.hidden || parked ? h : 0,
                  left: 0,
                  right: 0,
                  height: webHeight,
                  child: _BrowserView(controller: controller),
                ),
                Positioned(
                  top: controller.fullscreen || parked
                      ? 0
                      : overlays
                      ? webHeight
                      : barTop + barHeight,
                  left: 0,
                  right: 0,
                  bottom: 0,
                  child: Offstage(
                    offstage: controller.fullscreen,
                    child: child,
                  ),
                ),
                if (!controller.barCollapsed && !parked)
                  Positioned(
                    top: barTop,
                    left: 0,
                    right: 0,
                    height: barHeight,
                    // Touching an auto-hiding bar keeps it up a little longer.
                    child: Listener(
                      onPointerDown: (_) => controller.revealBar(),
                      child: _BrowserBar(
                        controller: controller,
                        paneHeight: h,
                        onPointAt: onPointAt,
                        onSendPage: onSendPage,
                      ),
                    ),
                  ),
                if (controller.barCollapsed && !parked)
                  _RevealEye(
                    controller: controller,
                    paneSize: Size(constraints.maxWidth, h),
                    pageBottom: webHeight,
                  ),
              ],
            );
          },
        );
      },
    );
  }
}

/// A small see-through eye that brings an auto-hidden bar back. Drag it
/// anywhere over the pane; a tap reveals the bar.
class _RevealEye extends StatelessWidget {
  const _RevealEye({
    required this.controller,
    required this.paneSize,
    required this.pageBottom,
  });

  final TerminalBrowserController controller;
  final Size paneSize;
  final double pageBottom;

  static const size = 22.0;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final maxLeft = (paneSize.width - size).clamp(0.0, double.infinity);
    final maxTop = (paneSize.height - size).clamp(0.0, double.infinity);
    final saved = controller.eyePosition;
    final left = saved == null ? maxLeft - 6 : saved.dx * maxLeft;
    final top = saved == null
        ? (pageBottom - size - 6).clamp(0.0, maxTop)
        : saved.dy * maxTop;
    return Positioned(
      left: left.clamp(0.0, maxLeft),
      top: top.clamp(0.0, maxTop),
      child: Tooltip(
        message: 'Show browser bar',
        child: GestureDetector(
          key: const ValueKey('terminal-browser-reveal-bar'),
          behavior: HitTestBehavior.opaque,
          onTap: controller.revealBar,
          onPanUpdate: (details) {
            // Several moves can arrive between frames: build on the stored
            // position, not on the one this frame was laid out with.
            final current =
                controller.eyePosition ??
                Offset(
                  maxLeft == 0 ? 0 : left / maxLeft,
                  maxTop == 0 ? 0 : top / maxTop,
                );
            controller.moveEye(
              Offset(
                current.dx + (maxLeft == 0 ? 0 : details.delta.dx / maxLeft),
                current.dy + (maxTop == 0 ? 0 : details.delta.dy / maxTop),
              ),
            );
          },
          child: Container(
            width: size,
            height: size,
            decoration: BoxDecoration(
              shape: BoxShape.circle,
              color: scheme.surfaceContainerHigh.withValues(alpha: 0.45),
              border: Border.all(
                color: scheme.outline.withValues(alpha: 0.5),
                width: 0.8,
              ),
            ),
            child: Icon(
              Icons.visibility_outlined,
              size: 13,
              color: scheme.onSurfaceVariant.withValues(alpha: 0.8),
            ),
          ),
        ),
      ),
    );
  }
}

class _BrowserView extends StatefulWidget {
  const _BrowserView({required this.controller});
  final TerminalBrowserController controller;

  @override
  State<_BrowserView> createState() => _BrowserViewState();
}

class _BrowserViewState extends State<_BrowserView> {
  late final Map<String, dynamic> _params = {
    'url': widget.controller.startUrl,
    'desktop': widget.controller.desktop,
    'covey_keyboard': widget.controller.coveyKeyboard,
  };

  @override
  Widget build(BuildContext context) {
    if (defaultTargetPlatform != TargetPlatform.android) {
      return const ColoredBox(color: Colors.black12);
    }
    final view = AndroidView(
      viewType: 'dev.covey/terminal_browser',
      creationParams: _params,
      creationParamsCodec: const StandardMessageCodec(),
      // The page gets its own scrolling, pinch zoom and taps.
      gestureRecognizers: {
        Factory<OneSequenceGestureRecognizer>(EagerGestureRecognizer.new),
      },
      onPlatformViewCreated: (_) => unawaited(widget.controller.attached()),
    );
    return LayoutBuilder(
      builder: (context, constraints) {
        // Fullscreen fills the screen at its own resolution; the chosen
        // resolution applies again in the split pane.
        final size =
            (widget.controller.fullscreen
                ? null
                : widget.controller.viewport) ??
            constraints.biggest;
        return FittedBox(
          fit: BoxFit.contain,
          child: SizedBox(width: size.width, height: size.height, child: view),
        );
      },
    );
  }
}

class _BrowserBar extends StatelessWidget {
  const _BrowserBar({
    required this.controller,
    required this.paneHeight,
    this.onPointAt,
    this.onSendPage,
  });
  final TerminalBrowserController controller;
  final double paneHeight;
  final VoidCallback? onPointAt;
  final VoidCallback? onSendPage;

  bool get _chat => onPointAt != null || onSendPage != null;

  Future<void> _go(BuildContext context) async {
    var draft = controller.url == 'about:blank' ? '' : controller.url;
    final address = await showDialog<String>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Go to'),
        content: TextFormField(
          key: const ValueKey('terminal-browser-address'),
          initialValue: draft,
          autofocus: true,
          keyboardType: TextInputType.url,
          textInputAction: TextInputAction.go,
          decoration: const InputDecoration(hintText: 'Address or search'),
          onChanged: (value) => draft = value,
          onFieldSubmitted: (value) => Navigator.pop(context, value.trim()),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, draft.trim()),
            child: const Text('Go'),
          ),
        ],
      ),
    );
    if (address == null || address.isEmpty) return;
    try {
      await controller.load(address);
    } on PlatformException catch (error) {
      if (context.mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(error.message ?? '$error')));
      }
    }
  }

  Future<void> _toggleCdp(BuildContext context) async {
    if (!controller.cdpEnabled) {
      final ok = await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: const Text('Let agents control this browser?'),
          content: const Text(
            'Opens Chrome DevTools Protocol on 127.0.0.1:9222 while Covey runs, for '
            'Playwright, Puppeteer or MCP tools in this Termux. An agent can start '
            'the browser even with the pane closed; open the pane to watch it. Anything '
            'with this access can read and act on the pages you are signed in to. '
            'Covey accepts only its own Termux and refuses other apps on the phone.',
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(context, true),
              child: const Text('Allow'),
            ),
          ],
        ),
      );
      if (ok != true) return;
    }
    await controller.setCdp(!controller.cdpEnabled);
    if (!context.mounted) return;
    final message = !controller.cdpEnabled
        ? 'Agent control is off.'
        : controller.cdpRunning
        ? 'Agents in Termux can use http://127.0.0.1:9222.'
        : 'Agent control could not start: ${controller.cdpError ?? 'unknown error'}';
    ScaffoldMessenger.of(context)
        .showSnackBar(SnackBar(content: Text(message)));
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final iconColor = scheme.onSurfaceVariant;
    Widget icon(
      IconData glyph,
      String tip,
      VoidCallback? onTap, {
      Key? key,
      bool active = false,
    }) => IconButton(
      key: key,
      tooltip: tip,
      onPressed: onTap,
      iconSize: 17,
      padding: EdgeInsets.zero,
      visualDensity: VisualDensity.compact,
      constraints: const BoxConstraints.tightFor(width: 30, height: 28),
      color: active ? scheme.primary : iconColor,
      icon: Icon(glyph),
    );
    final label = controller.picking
        ? 'Tap the part of the page you mean'
        : controller.title.isNotEmpty
        ? controller.title
        : controller.url.isEmpty || controller.url == 'about:blank'
        ? 'Tap to enter an address'
        : controller.url;
    return Material(
      color: scheme.surfaceContainerHigh,
      child: Stack(
        children: [
          Row(
            children: [
              GestureDetector(
                key: const ValueKey('terminal-browser-drag'),
                behavior: HitTestBehavior.opaque,
                onVerticalDragUpdate: (details) {
                  final base = controller.hidden ? 0.0 : controller.fraction;
                  final next = base + details.delta.dy / paneHeight;
                  if (next < 0.08) {
                    controller.hide();
                  } else {
                    controller.setFraction(next);
                  }
                },
                child: SizedBox(
                  width: 30,
                  height: 28,
                  child: Icon(Icons.drag_handle, size: 18, color: iconColor),
                ),
              ),
              icon(
                Icons.vertical_align_top,
                'Hide (keeps running)',
                controller.hidden ? null : controller.hide,
                key: const ValueKey('terminal-browser-hide'),
              ),
              if (!_chat)
                icon(
                  Icons.horizontal_split_outlined,
                  'Split',
                  () => controller.setFraction(
                    TerminalBrowserController.splitFraction,
                  ),
                  key: const ValueKey('terminal-browser-split'),
                  active:
                      !controller.hidden &&
                      (controller.fraction -
                                  TerminalBrowserController.splitFraction)
                              .abs() <
                          0.02,
                ),
              if (!_chat)
                icon(
                  Icons.vertical_align_bottom,
                  'Large',
                  () => controller.setFraction(
                    TerminalBrowserController.largeFraction,
                  ),
                  key: const ValueKey('terminal-browser-large'),
                  active:
                      !controller.hidden &&
                      controller.fraction >
                          TerminalBrowserController.largeFraction - 0.02,
                ),
              Expanded(
                child: InkWell(
                  key: const ValueKey('terminal-browser-title'),
                  onTap: () => _go(context),
                  child: Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 6),
                    child: Text(
                      label,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: Theme.of(context).textTheme.labelMedium?.copyWith(
                        color: controller.picking ? scheme.primary : null,
                      ),
                    ),
                  ),
                ),
              ),
              if (controller.cdpEnabled)
                Tooltip(
                  message: controller.cdpRunning
                      ? 'Agents connected through 127.0.0.1:9222'
                      : 'Agent control is not running',
                  child: Icon(
                    Icons.smart_toy_outlined,
                    size: 16,
                    color: controller.cdpRunning
                        ? scheme.primary
                        : scheme.error,
                  ),
                ),
              // Back shows only when there is somewhere to go: the bar is narrow on a phone.
              if (controller.canGoBack)
                icon(
                  Icons.arrow_back,
                  'Back',
                  controller.canGoBack ? () => controller.back() : null,
                ),
              icon(Icons.refresh, 'Reload', () => controller.reload()),
              if (onPointAt case final point?)
                icon(
                  Icons.ads_click,
                  controller.picking
                      ? 'Stop pointing'
                      : 'Point at an element to send it to the chat',
                  controller.picking ? controller.cancelPick : point,
                  key: const ValueKey('browser-point-at'),
                  active: controller.picking,
                ),
              if (onSendPage case final send?)
                icon(
                  Icons.rate_review_outlined,
                  'Send this page to the chat',
                  send,
                  key: const ValueKey('browser-send-page'),
                ),
              if (!_chat)
                icon(
                  controller.barAutoHide
                      ? Icons.visibility_off_outlined
                      : Icons.visibility_outlined,
                  controller.barAutoHide
                      ? 'Keep the bar visible'
                      : 'Auto-hide the bar',
                  () => controller.setBarAutoHide(!controller.barAutoHide),
                  key: const ValueKey('terminal-browser-autohide'),
                  active: controller.barAutoHide,
                ),
              PopupMenuButton<String>(
                key: const ValueKey('terminal-browser-menu'),
                tooltip: 'Browser',
                iconSize: 18,
                padding: EdgeInsets.zero,
                icon: Icon(Icons.more_vert, color: iconColor),
                onSelected: (value) async {
                  final messenger = ScaffoldMessenger.of(context);
                  switch (value) {
                    case 'go':
                      await _go(context);
                    case 'copy':
                      await Clipboard.setData(
                        ClipboardData(text: controller.url),
                      );
                      messenger.showSnackBar(
                        const SnackBar(content: Text('Address copied')),
                      );
                    case 'external':
                      final opened = await controller.openExternal();
                      if (opened == 'none') {
                        messenger.showSnackBar(
                          const SnackBar(
                            content: Text('No browser can open this address'),
                          ),
                        );
                      }
                    case 'desktop':
                      await controller.setDesktop(!controller.desktop);
                    case 'viewport':
                      final size = await showDialog<Size>(
                        context: context,
                        builder: (dialog) => SimpleDialog(
                          title: const Text('Browser resolution'),
                          children: [
                            SimpleDialogOption(
                              onPressed: () => Navigator.pop(dialog, Size.zero),
                              child: const Text('Fit pane'),
                            ),
                            for (final size in const [
                              Size(1280, 720),
                              Size(1920, 1080),
                              Size(1080, 1920),
                            ])
                              SimpleDialogOption(
                                onPressed: () => Navigator.pop(dialog, size),
                                child: Text(
                                  '${size.width.toInt()} × ${size.height.toInt()}',
                                ),
                              ),
                          ],
                        ),
                      );
                      if (size != null) {
                        controller.setViewport(size == Size.zero ? null : size);
                      }
                    case 'fullscreen':
                      controller.fullscreen
                          ? controller.leaveFullscreen()
                          : controller.enterFullscreen(const []);
                    case 'portrait':
                      controller.enterFullscreen(const [
                        DeviceOrientation.portraitUp,
                      ]);
                    case 'landscape':
                      controller.enterFullscreen(const [
                        DeviceOrientation.landscapeLeft,
                        DeviceOrientation.landscapeRight,
                      ]);
                    case 'split':
                      controller.setFraction(
                        TerminalBrowserController.splitFraction,
                      );
                    case 'large':
                      controller.setFraction(
                        TerminalBrowserController.largeFraction,
                      );
                    case 'autohide':
                      await controller.setBarAutoHide(!controller.barAutoHide);
                    case 'cdp':
                      if (context.mounted) await _toggleCdp(context);
                    case 'close':
                      controller.close();
                  }
                },
                itemBuilder: (context) => [
                  const PopupMenuItem(value: 'go', child: Text('Go to…')),
                  if (_chat) ...[
                    const PopupMenuItem(
                      value: 'split',
                      child: Text('Half height'),
                    ),
                    const PopupMenuItem(value: 'large', child: Text('Large')),
                    CheckedPopupMenuItem(
                      value: 'autohide',
                      checked: controller.barAutoHide,
                      child: const Text('Auto-hide this bar'),
                    ),
                  ],
                  const PopupMenuItem(
                    value: 'copy',
                    child: Text('Copy address'),
                  ),
                  const PopupMenuItem(
                    value: 'external',
                    child: Text('Open in Chrome'),
                  ),
                  CheckedPopupMenuItem(
                    value: 'desktop',
                    checked: controller.desktop,
                    child: const Text('Desktop site'),
                  ),
                  const PopupMenuItem(
                    value: 'viewport',
                    child: Text('Browser resolution…'),
                  ),
                  PopupMenuItem(
                    value: 'fullscreen',
                    child: Text(
                      controller.fullscreen ? 'Exit fullscreen' : 'Fullscreen',
                    ),
                  ),
                  const PopupMenuItem(
                    value: 'portrait',
                    child: Text('Fullscreen portrait'),
                  ),
                  const PopupMenuItem(
                    value: 'landscape',
                    child: Text('Fullscreen landscape'),
                  ),
                  CheckedPopupMenuItem(
                    value: 'cdp',
                    checked: controller.cdpEnabled,
                    child: const Text('Agent control (CDP)'),
                  ),
                  const PopupMenuDivider(),
                  const PopupMenuItem(
                    value: 'close',
                    child: Text('Close browser'),
                  ),
                ],
              ),
            ],
          ),
          if (controller.progress < 100)
            Positioned(
              left: 0,
              right: 0,
              bottom: 0,
              child: LinearProgressIndicator(
                value: controller.progress / 100,
                minHeight: 2,
              ),
            ),
        ],
      ),
    );
  }
}
