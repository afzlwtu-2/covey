// Debug-only preview of the band below Covey's keyboard (CPU/RAM/GPU meters, tmux and keyboard-switch buttons) for portrait Waydroid checks without a Termux bootstrap: flutter run -t tool/nav_band_preview.dart.
import 'package:covey/core/bridge.dart';
import 'package:covey/features/appearance.dart';
import 'package:covey/features/local_terminal.dart';
import 'package:covey/features/system_stats.dart';
import 'package:flutter/services.dart';
import 'package:flutter_driver/driver_extension.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  enableFlutterDriverExtension();
  // As the app does (main.dart): draw under the navigation strip.
  SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
  SystemChrome.setSystemUIOverlayStyle(
    const SystemUiOverlayStyle(
      systemNavigationBarColor: Colors.transparent,
      systemNavigationBarContrastEnforced: false,
    ),
  );
  final core = LocalCore();
  runApp(
    MaterialApp(
      debugShowCheckedModeBanner: false,
      theme: ThemeData.dark(),
      home: Scaffold(
        appBar: AppBar(title: const Text('Band preview')),
        body: SafeArea(
          bottom: false,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Expanded(
                child: Container(
                  margin: const EdgeInsets.fromLTRB(6, 4, 6, 6),
                  padding: const EdgeInsets.all(8),
                  decoration: BoxDecoration(
                    color: const Color(0xff0b0f1a),
                    borderRadius: BorderRadius.circular(16),
                    border: Border.all(color: const Color(0xff2a3550)),
                  ),
                  child: const Text(
                    '~ \$ tmux\n[0] 0:fish* 1:htop 2:logs',
                    style: TextStyle(fontFamily: 'monospace', fontSize: 13),
                  ),
                ),
              ),
              UnexpectedTextKeyboard(
                config: const TerminalKeyboardConfig(),
                appearance: 'system',
                amoled: AmoledStyleConfig.defaults(),
                layer: UnexpectedKeyboardLayer.qwerty,
                shift: false,
                capsLock: false,
                ctrl: false,
                fn: false,
                onKey: (_, {isRepeat = false}) {},
                onFeedback: (_, {isSwipeSlot = false, isRepeat = false}) {},
                core: core,
                bandButtons: [
                  NavBandButton(
                    key: const ValueKey('band-tmux-prev'),
                    icon: Icons.chevron_left,
                    tooltip: 'Previous tmux window',
                    onTap: () {},
                  ),
                  NavBandButton(
                    key: const ValueKey('band-tmux-next'),
                    icon: Icons.chevron_right,
                    tooltip: 'Next tmux window',
                    onTap: () {},
                  ),
                  NavBandButton(
                    key: const ValueKey('band-keyboard-switch'),
                    icon: Icons.keyboard_alt_outlined,
                    tooltip: 'Switch to the system keyboard',
                    onTap: () {},
                  ),
                ],
              ),
            ],
          ),
        ),
      ),
    ),
  );
}
