// Keeps the rows of a list in place while the owner points at it, so a click never lands on a row that just moved there.
import 'dart:async';

import 'package:flutter/gestures.dart';
import 'package:flutter/widgets.dart';

/// Remembers the order each list was last shown in and keeps it while the pointer is on the
/// list: a project that starts working moves up once the pointer leaves.
class SteadyOrder {
  SteadyOrder(this._onReleased);

  /// Called when held rows may move to their new place.
  final VoidCallback _onReleased;

  /// A mouse that rests on the list without moving holds the rows this long.
  static const mouseHold = Duration(seconds: 20);

  /// A finger leaves no pointer behind: the rows stay this long after the last touch.
  static const touchHold = Duration(seconds: 5);

  final _shown = <String, List<String>>{};
  final _kept = <String, bool>{};
  Timer? _timer;

  bool get held => _timer?.isActive ?? false;

  /// The order to show [fresh] in. While held, rows keep their place, rows that are gone
  /// leave, and new ones follow at the end. [list] names the list and its filter: another
  /// filter is a new list.
  List<String> apply(String list, List<String> fresh) {
    final last = held ? _shown[list] : null;
    if (last == null) return _shown[list] = List.of(fresh);
    final now = fresh.toSet();
    final kept = [
      for (final k in last)
        if (now.contains(k)) k,
    ];
    final had = kept.toSet();
    return _shown[list] = [
      ...kept,
      for (final k in fresh)
        if (had.add(k)) k,
    ];
  }

  /// Something above the rows that would push them down: appears and goes only when the
  /// rows may move.
  bool keep(String name, bool fresh) {
    final last = held ? _kept[name] : null;
    return _kept[name] = last ?? fresh;
  }

  void _hold(PointerDeviceKind kind) {
    _timer?.cancel();
    _timer = Timer(
      kind == PointerDeviceKind.mouse || kind == PointerDeviceKind.trackpad
          ? mouseHold
          : touchHold,
      _onReleased,
    );
  }

  /// Lets the rows move at once, for a change the owner made to the order (a pin).
  void release() {
    if (!held) return;
    _timer?.cancel();
    _onReleased();
  }

  void dispose() => _timer?.cancel();

  /// Wraps the list whose rows stay in place under the pointer.
  Widget region({required Widget child}) => MouseRegion(
    opaque: false,
    onEnter: (e) => _hold(e.kind),
    onHover: (e) => _hold(e.kind),
    onExit: (_) => release(),
    child: Listener(
      behavior: HitTestBehavior.translucent,
      onPointerDown: (e) => _hold(e.kind),
      onPointerMove: (e) => _hold(e.kind),
      onPointerUp: (e) => _hold(e.kind),
      onPointerSignal: (e) => _hold(e.kind),
      child: child,
    ),
  );
}
