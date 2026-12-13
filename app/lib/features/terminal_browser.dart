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
///
/// The browser has tabs, one shown or two side by side or stacked; the user and agents (through
/// the CDP bridge's `/covey/` endpoints) open, switch, close and lay them out, and both see the
/// same state. The bar and the calls here act on the active tab.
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
        // The browser ended (closed from the terminal or a chat): every pane closes.
        backgroundPage = false;
        open = false;
        hidden = false;
        editing = false;
        tabs = const [];
        activeTab = null;
        layoutMode = 'single';
        layoutTabs = const [];
        notifyListeners();
      } else {
        _apply(state);
      }
    } else if (call.method == 'pane' && call.arguments is Map) {
      _paneRequest('${(call.arguments as Map)['pane'] ?? ''}');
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

  /// Every open tab, in opening order.
  List<BrowserTab> tabs = const [];
  String? activeTab;

  /// `single`, `columns` (side by side) or `rows` (stacked).
  String layoutMode = 'single';

  /// The tabs on screen in slot order (left or top first).
  List<String> layoutTabs = const [];

  /// The first slot's share of a split.
  double splitRatio = 0.5;
  bool _draggingSplit = false;

  /// Two tabs share the pane.
  bool get splitView => layoutMode != 'single' && layoutTabs.length == 2;

  /// What the pane looks like, for agents: normal, maximized or hidden.
  String get paneState => !open || hidden || parked
      ? 'hidden'
      : fullscreen
      ? 'maximized'
      : 'normal';
  String _reportedPane = 'hidden';

  /// Tells the Android side how the pane looks whenever that changes, so `/covey/tabs` reports
  /// it. A controller that never opened a pane stays quiet.
  @override
  void notifyListeners() {
    final pane = paneState;
    if (pane != _reportedPane && (open || _reportedPane != 'hidden')) {
      _reportedPane = pane;
      if (defaultTargetPlatform == TargetPlatform.android) {
        unawaited(
          _channel
              .invokeMethod<void>('pane', {'pane': pane})
              .catchError((Object _) {}),
        );
      }
    }
    super.notifyListeners();
  }

  /// An agent asked for the pane to be maximized (the whole terminal area), normal or hidden.
  void _paneRequest(String pane) {
    if (!open || !localSession) return;
    switch (pane) {
      case 'maximized':
        hidden = false;
        if (!fullscreen) {
          enterFullscreen(const []);
        } else {
          notifyListeners();
        }
      case 'normal':
        leaveFullscreen();
        if (hidden) setFraction(fraction < 0.15 ? splitFraction : fraction);
      case 'hidden':
        hide();
    }
  }

  void _apply(Map<String, dynamic> state) {
    url = '${state['url'] ?? ''}';
    title = '${state['title'] ?? ''}';
    canGoBack = state['can_go_back'] == true;
    progress = (state['progress'] as num?)?.toInt() ?? progress;
    desktop = state['desktop'] != false;
    editing = state['editing'] == true && open && !hidden && localSession;
    backgroundPage = state['attached'] == false;
    if (state['tabs'] is List) {
      tabs = [
        for (final t in state['tabs'] as List)
          if (t is Map) BrowserTab.fromMap(t),
      ];
    }
    if (state['tab'] != null) activeTab = '${state['tab']}';
    if (state['layout'] case final Map layout) {
      layoutMode = '${layout['mode'] ?? 'single'}';
      layoutTabs = [
        if (layout['tabs'] case final List ids)
          for (final id in ids) '$id',
      ];
      if (!_draggingSplit) {
        splitRatio = (layout['ratio'] as num?)?.toDouble() ?? splitRatio;
      }
    }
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

  /// Opens a tab at [address] (blank when empty); it becomes the active tab unless
  /// [background]. Returns its id.
  Future<String?> newTab(String address, {bool background = false}) =>
      _channel.invokeMethod<String>('newTab', {
        'url': address,
        'background': background,
      });

  Future<void> activateTab(String id) => _tabCall('activate', {'id': id});

  Future<void> closeTab(String id) => _tabCall('closeTab', {'id': id});

  /// Shows one tab, or two side by side (`columns`) or stacked (`rows`).
  Future<void> setLayout(String mode) => _tabCall('layout', {'mode': mode});

  /// Moves the split's divider while it is dragged; [commitSplit] saves it.
  void dragSplit(double ratio) {
    _draggingSplit = true;
    splitRatio = ratio.clamp(0.2, 0.8);
    notifyListeners();
  }

  Future<void> commitSplit() async {
    _draggingSplit = false;
    await _tabCall('layout', {'ratio': splitRatio});
  }

  Future<void> _tabCall(String method, Map<String, Object?> args) async {
    final state = await _channel.invokeMapMethod<String, dynamic>(method, args);
    if (state != null && state.isNotEmpty) _apply(state);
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

/// The pane's pages: one tab, or two side by side or stacked with a draggable divider. Each
/// slot is its own platform view; the Android side puts the right tab's WebView in it.
class _BrowserView extends StatefulWidget {
  const _BrowserView({required this.controller});
  final TerminalBrowserController controller;

  static const dividerSize = 10.0;

  @override
  State<_BrowserView> createState() => _BrowserViewState();
}

class _BrowserViewState extends State<_BrowserView> {
  late final Map<String, dynamic> _params = {
    'url': widget.controller.startUrl,
    'desktop': widget.controller.desktop,
    'covey_keyboard': widget.controller.coveyKeyboard,
  };
  final _views = <int, Widget>{};

  Widget _view(int slot) => _views.putIfAbsent(
    slot,
    () => AndroidView(
      viewType: 'dev.covey/terminal_browser',
      creationParams: {..._params, 'slot': slot},
      creationParamsCodec: const StandardMessageCodec(),
      // The page gets its own scrolling, pinch zoom and taps.
      gestureRecognizers: {
        Factory<OneSequenceGestureRecognizer>(EagerGestureRecognizer.new),
      },
      onPlatformViewCreated: slot == 0
          ? (_) => unawaited(widget.controller.attached())
          : null,
    ),
  );

  @override
  Widget build(BuildContext context) {
    if (defaultTargetPlatform != TargetPlatform.android) {
      return const ColoredBox(color: Colors.black12);
    }
    final c = widget.controller;
    final scheme = Theme.of(context).colorScheme;
    return LayoutBuilder(
      builder: (context, constraints) {
        final full = constraints.biggest;
        final split = c.splitView;
        final rows = c.layoutMode == 'rows';
        const gap = _BrowserView.dividerSize;
        final extent = (rows ? full.height : full.width) - gap;
        final first = (extent * c.splitRatio).roundToDouble();
        final rects = !split
            ? [Offset.zero & full]
            : rows
            ? [
                Rect.fromLTWH(0, 0, full.width, first),
                Rect.fromLTWH(0, first + gap, full.width, extent - first),
              ]
            : [
                Rect.fromLTWH(0, 0, first, full.height),
                Rect.fromLTWH(first + gap, 0, extent - first, full.height),
              ];
        final active = c.layoutTabs.indexOf(c.activeTab ?? '');
        return Stack(
          children: [
            for (var slot = 0; slot < rects.length; slot++)
              Positioned.fromRect(
                key: ValueKey('terminal-browser-slot-$slot'),
                rect: rects[slot],
                // Fullscreen and splits fill their space at its own resolution; the chosen
                // resolution applies again to a single page in the split pane.
                child: Builder(
                  builder: (context) {
                    final size =
                        (split || c.fullscreen ? null : c.viewport) ??
                        rects[slot].size;
                    return FittedBox(
                      fit: BoxFit.contain,
                      child: SizedBox(
                        width: size.width,
                        height: size.height,
                        child: _view(slot),
                      ),
                    );
                  },
                ),
              ),
            if (split)
              Positioned(
                key: const ValueKey('terminal-browser-divider'),
                left: rows ? 0 : first,
                top: rows ? first : 0,
                width: rows ? full.width : gap,
                height: rows ? gap : full.height,
                child: GestureDetector(
                  behavior: HitTestBehavior.opaque,
                  onHorizontalDragUpdate: rows
                      ? null
                      : (d) => c.dragSplit(
                          c.splitRatio + d.delta.dx / extent.clamp(1, 1e9),
                        ),
                  onHorizontalDragEnd: rows
                      ? null
                      : (_) => unawaited(c.commitSplit().catchError((_) {})),
                  onVerticalDragUpdate: rows
                      ? (d) => c.dragSplit(
                          c.splitRatio + d.delta.dy / extent.clamp(1, 1e9),
                        )
                      : null,
                  onVerticalDragEnd: rows
                      ? (_) => unawaited(c.commitSplit().catchError((_) {}))
                      : null,
                  child: MouseRegion(
                    cursor: rows
                        ? SystemMouseCursors.resizeRow
                        : SystemMouseCursors.resizeColumn,
                    child: ColoredBox(
                      color: scheme.surfaceContainerHigh,
                      child: Center(
                        child: Container(
                          width: rows ? 28 : 3,
                          height: rows ? 3 : 28,
                          decoration: BoxDecoration(
                            color: scheme.outline,
                            borderRadius: BorderRadius.circular(2),
                          ),
                        ),
                      ),
                    ),
                  ),
                ),
              ),
            // In a split, a thin line marks the tab the bar acts on.
            if (split && active >= 0)
              Positioned(
                key: const ValueKey('terminal-browser-active-mark'),
                left: rects[active].left,
                top: rects[active].top,
                width: rects[active].width,
                height: 2,
                child: IgnorePointer(child: ColoredBox(color: scheme.primary)),
              ),
          ],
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
    final address = await _askAddress(
      context,
      'Go to',
      controller.url == 'about:blank' ? '' : controller.url,
    );
    if (address == null || address.isEmpty) return;
    try {
      await controller.load(address);
    } on PlatformException catch (error) {
      if (context.mounted) _snack(context, error.message ?? '$error');
    }
  }

  static void _snack(BuildContext context, String text) =>
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));

  /// Asks for an address; null when cancelled, empty for a blank page.
  static Future<String?> _askAddress(
    BuildContext context,
    String title,
    String initial, {
    String action = 'Go',
  }) {
    var draft = initial;
    return showDialog<String>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(title),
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
            child: Text(action),
          ),
        ],
      ),
    );
  }

  /// "New tab": asks for its address (empty opens a blank page).
  Future<void> _newTab(BuildContext context) async {
    final address = await _askAddress(context, 'New tab', '', action: 'Open');
    if (address == null) return;
    try {
      await controller.newTab(address);
    } on PlatformException catch (error) {
      if (context.mounted) _snack(context, error.message ?? '$error');
    }
  }

  /// One tab, or two side by side or stacked. With a single tab open, a split first asks what
  /// the second one shows.
  Future<void> _layout(BuildContext context, String mode) async {
    try {
      if (mode != 'single' && controller.tabs.length < 2) {
        final address = await _askAddress(
          context,
          'Second tab',
          '',
          action: 'Open',
        );
        if (address == null) return;
        await controller.newTab(address, background: true);
      }
      await controller.setLayout(mode);
    } on PlatformException catch (error) {
      if (context.mounted) _snack(context, error.message ?? '$error');
    }
  }

  /// The tab list: switch, close, open a tab and choose the layout.
  Future<void> _showTabs(BuildContext context) => showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (sheet) => ListenableBuilder(
      listenable: controller,
      builder: (sheet, _) {
        final scheme = Theme.of(sheet).colorScheme;
        final many = controller.tabs.length > 1;
        return SafeArea(
          child: ConstrainedBox(
            constraints: BoxConstraints(
              maxHeight: MediaQuery.sizeOf(sheet).height * 0.7,
            ),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 0, 8, 4),
                  child: Row(
                    children: [
                      Expanded(
                        child: Text(
                          'Tabs',
                          style: Theme.of(sheet).textTheme.titleMedium,
                        ),
                      ),
                      TextButton.icon(
                        key: const ValueKey('terminal-browser-sheet-new-tab'),
                        onPressed: () {
                          Navigator.pop(sheet);
                          unawaited(_newTab(context));
                        },
                        icon: const Icon(Icons.add, size: 18),
                        label: const Text('New tab'),
                      ),
                    ],
                  ),
                ),
                Flexible(
                  child: ListView(
                    shrinkWrap: true,
                    children: [
                      for (final tab in controller.tabs)
                        ListTile(
                          key: ValueKey('terminal-browser-tab-${tab.id}'),
                          dense: true,
                          selected: tab.active,
                          leading: Icon(
                            tab.visible
                                ? Icons.visibility_outlined
                                : Icons.tab_outlined,
                            size: 20,
                          ),
                          title: Text(
                            tab.label,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          subtitle: tab.label == tab.url || tab.url.isEmpty
                              ? null
                              : Text(
                                  tab.url,
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  style: TextStyle(
                                    color: scheme.onSurfaceVariant,
                                  ),
                                ),
                          trailing: many
                              ? IconButton(
                                  key: ValueKey(
                                    'terminal-browser-close-${tab.id}',
                                  ),
                                  tooltip: 'Close tab',
                                  icon: const Icon(Icons.close, size: 18),
                                  onPressed: () => unawaited(
                                    controller
                                        .closeTab(tab.id)
                                        .catchError((Object _) {}),
                                  ),
                                )
                              : null,
                          onTap: () {
                            Navigator.pop(sheet);
                            unawaited(
                              controller
                                  .activateTab(tab.id)
                                  .catchError((Object _) {}),
                            );
                          },
                        ),
                    ],
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
                  child: SegmentedButton<String>(
                    key: const ValueKey('terminal-browser-layout'),
                    showSelectedIcon: false,
                    style: const ButtonStyle(
                      visualDensity: VisualDensity.compact,
                    ),
                    segments: const [
                      ButtonSegment(
                        value: 'single',
                        icon: Icon(Icons.crop_square, size: 18),
                        label: Text('Single'),
                      ),
                      ButtonSegment(
                        value: 'columns',
                        icon: Icon(Icons.vertical_split_outlined, size: 18),
                        label: Text('Side by side'),
                      ),
                      ButtonSegment(
                        value: 'rows',
                        icon: Icon(Icons.horizontal_split_outlined, size: 18),
                        label: Text('Stacked'),
                      ),
                    ],
                    selected: {
                      controller.splitView ? controller.layoutMode : 'single',
                    },
                    onSelectionChanged: (value) =>
                        unawaited(_layout(context, value.first)),
                  ),
                ),
              ],
            ),
          ),
        );
      },
    ),
  );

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
              // The tab count shows once there is more than one tab; New tab is in the menu.
              if (controller.tabs.length > 1)
                Tooltip(
                  message: 'Tabs',
                  child: InkWell(
                    key: const ValueKey('terminal-browser-tabs'),
                    onTap: () => unawaited(_showTabs(context)),
                    child: SizedBox(
                      width: 30,
                      height: 28,
                      child: Center(
                        child: Container(
                          constraints: const BoxConstraints(minWidth: 18),
                          height: 16,
                          padding: const EdgeInsets.symmetric(horizontal: 2),
                          alignment: Alignment.center,
                          decoration: BoxDecoration(
                            border: Border.all(
                              color: controller.splitView
                                  ? scheme.primary
                                  : iconColor,
                              width: 1.4,
                            ),
                            borderRadius: BorderRadius.circular(3),
                          ),
                          child: Text(
                            '${controller.tabs.length}',
                            style: TextStyle(
                              fontSize: 10,
                              height: 1,
                              fontWeight: FontWeight.w700,
                              color: controller.splitView
                                  ? scheme.primary
                                  : iconColor,
                            ),
                          ),
                        ),
                      ),
                    ),
                  ),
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
                    case 'newtab':
                      if (context.mounted) await _newTab(context);
                    case 'single' || 'columns' || 'rows':
                      if (context.mounted) await _layout(context, value);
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
                  // One row for tabs keeps the menu short: New tab and the three layouts.
                  PopupMenuItem<String>(
                    enabled: false,
                    padding: const EdgeInsets.only(left: 12, right: 4),
                    child: _TabsMenuRow(controller: controller),
                  ),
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

/// One browser tab as the Android side reports it.
@immutable
class BrowserTab {
  const BrowserTab({
    required this.id,
    this.url = '',
    this.title = '',
    this.active = false,
    this.visible = false,
  });

  factory BrowserTab.fromMap(Map<Object?, Object?> map) => BrowserTab(
    id: '${map['id'] ?? ''}',
    url: '${map['url'] ?? ''}',
    title: '${map['title'] ?? ''}',
    active: map['active'] == true,
    visible: map['visible'] == true,
  );

  final String id;
  final String url;
  final String title;
  final bool active;

  /// Shown in the pane right now.
  final bool visible;

  /// What the tab list shows for it.
  String get label => title.trim().isNotEmpty
      ? title.trim()
      : url.isEmpty || url == 'about:blank'
      ? 'New tab'
      : url;
}

/// The ⋮ menu's tab row: New tab, then one tab, two side by side or two stacked. Each button
/// closes the menu with its choice.
class _TabsMenuRow extends StatelessWidget {
  const _TabsMenuRow({required this.controller});
  final TerminalBrowserController controller;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final current = controller.splitView ? controller.layoutMode : 'single';
    Widget choice(String value, IconData glyph, String tip) => IconButton(
      key: ValueKey('terminal-browser-menu-$value'),
      tooltip: tip,
      iconSize: 20,
      visualDensity: VisualDensity.compact,
      isSelected: value == current,
      color: scheme.onSurfaceVariant,
      selectedIcon: Icon(glyph, color: scheme.primary),
      icon: Icon(glyph),
      onPressed: () => Navigator.pop(context, value),
    );
    return Row(
      children: [
        Expanded(
          child: Text(
            controller.tabs.length > 1
                ? 'Tabs (${controller.tabs.length})'
                : 'Tabs',
            style: Theme.of(context).textTheme.bodyLarge
                ?.copyWith(color: scheme.onSurface),
          ),
        ),
        IconButton(
          key: const ValueKey('terminal-browser-menu-newtab'),
          tooltip: 'New tab',
          iconSize: 20,
          visualDensity: VisualDensity.compact,
          color: scheme.onSurfaceVariant,
          icon: const Icon(Icons.add),
          onPressed: () => Navigator.pop(context, 'newtab'),
        ),
        choice('single', Icons.crop_square, 'Single tab'),
        choice(
          'columns',
          Icons.vertical_split_outlined,
          'Split tabs side by side',
        ),
        choice('rows', Icons.horizontal_split_outlined, 'Split tabs stacked'),
      ],
    );
  }
}
