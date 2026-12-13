// Tests the terminal setting that places the meters and tmux buttons (status band): it is
// saved and read back, unknown values fall back to auto, and the default is auto.
import 'package:covey/features/local_terminal.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('status band setting round-trips and defaults to auto', () {
    expect(const TerminalKeyboardConfig().statusBand, 'auto');
    for (final v in ['auto', 'bottom', 'top', 'off']) {
      final c = const TerminalKeyboardConfig().copyWith(statusBand: v);
      expect(TerminalKeyboardConfig.fromJson(c.toJson()).statusBand, v);
    }
    final odd = const TerminalKeyboardConfig().toJson()..['status_band'] = 'left';
    expect(TerminalKeyboardConfig.fromJson(odd).statusBand, 'auto');
    final old = const TerminalKeyboardConfig().toJson()..remove('status_band');
    expect(TerminalKeyboardConfig.fromJson(old).statusBand, 'auto');
  });
}
