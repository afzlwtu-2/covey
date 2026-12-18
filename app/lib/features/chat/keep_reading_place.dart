// Keeps the text the owner is reading still while the newest turn of a bottom-anchored (reversed) chat list grows below it.
import 'package:flutter/rendering.dart';
import 'package:flutter/widgets.dart';

/// How far from the bottom (logical pixels) the owner counts as following the newest output.
const double kFollowSlack = 24;

/// The scroll state of a reversed chat list that holds still while its newest item grows:
/// give the list [controller] and [physics], and wrap the newest item in [KeepReadingPlace].
class ReadingAnchor {
  ReadingAnchor() : controller = ScrollController();

  final ScrollController controller;
  double _pending = 0;

  /// Scroll physics that moves the position by the newest item's growth during layout.
  late final ScrollPhysics physics = _KeepReadingPhysics(this);

  /// The newest item grew by [delta] in this layout.
  void _grew(double delta) {
    if (!controller.hasClients) return;
    final pos = controller.position;
    // At the bottom the owner follows the output: nothing to hold.
    if (!pos.hasPixels || pos.pixels <= kFollowSlack) return;
    _pending += delta;
    // Makes the viewport check its dimensions again; the physics then applies the growth
    // and the viewport lays out again at the corrected offset in the same frame.
    pos.correctBy(0);
  }

  double _take() {
    final d = _pending;
    _pending = 0;
    return d;
  }

  void dispose() => controller.dispose();
}

class _KeepReadingPhysics extends ScrollPhysics {
  const _KeepReadingPhysics(this.anchor, {super.parent});

  final ReadingAnchor anchor;

  @override
  _KeepReadingPhysics applyTo(ScrollPhysics? ancestor) =>
      _KeepReadingPhysics(anchor, parent: buildParent(ancestor));

  @override
  double adjustPositionForNewDimensions({
    required ScrollMetrics oldPosition,
    required ScrollMetrics newPosition,
    required bool isScrolling,
    required double velocity,
  }) {
    final base = super.adjustPositionForNewDimensions(
      oldPosition: oldPosition,
      newPosition: newPosition,
      isScrolling: isScrolling,
      velocity: velocity,
    );
    var grew = anchor._take();
    // A panel under the list (a running command, the working line's second line, the
    // keyboard) changes the list's height. A reversed list keeps its bottom edge, so the
    // text being read moved up and down with every command; while the owner reads above
    // the newest output, keep the top edge still instead.
    if (oldPosition.hasViewportDimension &&
        newPosition.hasViewportDimension &&
        oldPosition.hasPixels &&
        oldPosition.pixels > kFollowSlack) {
      grew += oldPosition.viewportDimension - newPosition.viewportDimension;
    }
    if (grew == 0) return base;
    return (base + grew).clamp(
      newPosition.minScrollExtent,
      newPosition.maxScrollExtent,
    );
  }
}

/// Wraps an item of a reversed list using [anchor]. When [enabled] (the newest item) and the
/// list is scrolled more than [kFollowSlack] up from the bottom, a change in the item's height
/// moves the scroll position by the same amount, so what is on screen does not shift (no frame
/// of jitter). At the bottom the list keeps following the new output.
class KeepReadingPlace extends SingleChildRenderObjectWidget {
  const KeepReadingPlace({
    super.key,
    required this.anchor,
    required this.enabled,
    super.child,
  });

  final ReadingAnchor anchor;
  final bool enabled;

  @override
  RenderObject createRenderObject(BuildContext context) =>
      RenderKeepReadingPlace(anchor, enabled);

  @override
  void updateRenderObject(
    BuildContext context,
    RenderKeepReadingPlace renderObject,
  ) {
    renderObject
      ..anchor = anchor
      ..enabled = enabled;
  }
}

/// The render object of [KeepReadingPlace].
class RenderKeepReadingPlace extends RenderProxyBox {
  /// Reports height changes to [anchor] when [enabled].
  RenderKeepReadingPlace(this.anchor, this.enabled);

  ReadingAnchor anchor;
  bool enabled;

  @override
  void performLayout() {
    final before = hasSize ? size.height : null;
    super.performLayout();
    final delta = before == null ? 0.0 : size.height - before;
    if (enabled && delta != 0) anchor._grew(delta);
  }
}
