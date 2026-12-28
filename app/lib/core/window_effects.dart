// Pauses Covey's visual effects while the window or activity lacks focus.
import 'package:flutter/foundation.dart' show ValueListenable;
import 'package:material_ui/material_ui.dart';

class WindowEffects extends StatefulWidget {
  const WindowEffects({super.key, this.opacity, required this.child});

  /// Desktop glass is available only when the native window supports it.
  final ValueListenable<double>? opacity;
  final Widget child;

  @override
  State<WindowEffects> createState() => _WindowEffectsState();
}

class _WindowEffectsState extends State<WindowEffects> {
  late bool _focused;
  late final AppLifecycleListener _lifecycle;

  @override
  void initState() {
    super.initState();
    _focused = _hasFocus(WidgetsBinding.instance.lifecycleState);
    _lifecycle = AppLifecycleListener(
      onStateChange: (state) {
        final focused = _hasFocus(state);
        if (focused != _focused) setState(() => _focused = focused);
      },
    );
  }

  bool _hasFocus(AppLifecycleState? state) =>
      state == null || state == AppLifecycleState.resumed;

  @override
  void dispose() {
    _lifecycle.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final media = MediaQuery.of(context);
    final content = TickerMode(
      enabled: _focused,
      child: MediaQuery(
        data: _focused ? media : media.copyWith(disableAnimations: true),
        child: widget.child,
      ),
    );
    final opacity = widget.opacity;
    if (opacity == null) return content;
    final base = Theme.of(context).scaffoldBackgroundColor;
    return ValueListenableBuilder<double>(
      valueListenable: opacity,
      child: ColoredBox(
        // Themes such as Circuit paint their own backdrop over this opaque base.
        color: base.a == 0 ? Colors.black : base.withValues(alpha: 1),
        child: content,
      ),
      builder: (context, value, child) =>
          Opacity(opacity: _focused ? value : 1, child: child),
    );
  }
}
