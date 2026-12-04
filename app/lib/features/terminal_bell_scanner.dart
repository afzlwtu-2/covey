/// Finds the bells in terminal output that is held instead of drawn, so they still alert.
///
/// A bell that ends an OSC sequence (a window title, a hyperlink) is a terminator, not an
/// alert, and stays in the output. Standalone bells are taken out: they have already rung, and
/// the terminal must not ring them again when the held output is drawn.
class TerminalBellScanner {
  static const _normal = 0, _escape = 1, _osc = 2, _oscEscape = 3;
  int _state = _normal;

  /// Returns [bytes] without its standalone bells, and whether it had any. With [strip] false
  /// the output is only followed (it is being drawn and rings by itself).
  (List<int>, bool) take(List<int> bytes, {bool strip = true}) {
    List<int>? kept;
    var rang = false;
    for (var i = 0; i < bytes.length; i++) {
      final b = bytes[i];
      var bell = false;
      switch (_state) {
        case _normal:
          if (b == 0x1b) {
            _state = _escape;
          } else if (b == 0x07) {
            bell = true;
          }
        case _escape:
          _state = b == 0x5d ? _osc : (b == 0x1b ? _escape : _normal);
          if (_state == _normal && b == 0x07) bell = true;
        case _osc:
          if (b == 0x07 || b == 0x18 || b == 0x1a) {
            _state = _normal;
          } else if (b == 0x1b) {
            _state = _oscEscape;
          }
        case _oscEscape:
          _state = b == 0x5d ? _osc : (b == 0x1b ? _escape : _normal);
      }
      if (bell && strip) {
        rang = true;
        kept ??= List<int>.of(bytes.sublist(0, i));
      } else {
        kept?.add(b);
      }
    }
    return (kept ?? bytes, rang);
  }
}
