// PathText: a folder path on one line that drops leading folders ("…/mine/covey") rather than its end, so the folder you are in always shows.
import 'package:material_ui/material_ui.dart';

class PathText extends StatelessWidget {
  const PathText(this.path, {super.key, this.style});

  final String path;
  final TextStyle? style;

  /// The longest tail of [path] that fits [maxWidth]: whole folders first, then the last
  /// folder's own end when even it is too long.
  static String fit(
    String path,
    double maxWidth,
    TextStyle style,
    TextDirection direction, {
    TextScaler scaler = TextScaler.noScaling,
  }) {
    bool fits(String s) {
      final painter = TextPainter(
        text: TextSpan(text: s, style: style),
        textDirection: direction,
        textScaler: scaler,
        maxLines: 1,
      )..layout();
      final ok = painter.width <= maxWidth;
      painter.dispose();
      return ok;
    }

    if (path.isEmpty || fits(path)) return path;
    final parts = path.split('/');
    for (var i = 1; i < parts.length; i++) {
      final tail = '…/${parts.sublist(i).join('/')}';
      if (fits(tail)) return tail;
    }
    final last = parts.lastWhere((p) => p.isNotEmpty, orElse: () => path);
    final runes = last.runes.toList();
    for (var i = 1; i < runes.length; i++) {
      final tail = '…${String.fromCharCodes(runes.sublist(i))}';
      if (fits(tail)) return tail;
    }
    return '…';
  }

  @override
  Widget build(BuildContext context) {
    final effective = DefaultTextStyle.of(context).style.merge(style);
    return LayoutBuilder(
      builder: (context, c) => Text(
        c.maxWidth.isFinite
            ? fit(
                path,
                c.maxWidth,
                effective,
                Directionality.of(context),
                scaler: MediaQuery.textScalerOf(context),
              )
            : path,
        maxLines: 1,
        softWrap: false,
        overflow: TextOverflow.clip,
        style: style,
      ),
    );
  }
}
