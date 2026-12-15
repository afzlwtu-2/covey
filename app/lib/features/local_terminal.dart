import 'covey_keyboard.dart';
import 'keyboard_decoration.dart';

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math' as math;

import 'package:flutter/foundation.dart' show defaultTargetPlatform;
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';
import 'package:xterm3/xterm.dart';

import '../core/bridge.dart';
import 'folder_name_dialog.dart';
import 'terminal_browser.dart';
import 'terminal_voice.dart';
import 'terminal_bell_scanner.dart';
import 'terminal_copy_mode.dart';
import 'appearance.dart';
import 'circuit_theme.dart';
import 'terminal_font.dart';
import 'system_stats.dart';

const double _keyboardSidePadding = 2;
const double _keyboardKeyGap = 2;

/// Distance from the keyboard edge to the Q and P key borders.
const double coveyKeyboardKeyInset = _keyboardSidePadding + _keyboardKeyGap;

class _TerminalVisualPalette {
  const _TerminalVisualPalette({
    required this.terminalTheme,
    required this.backgroundOpacity,
    required this.terminalCardColor,
    required this.terminalCardBorder,
    required this.terminalCardMargin,
    required this.terminalCardRadius,
    required this.deckColor,
    required this.keyColor,
    required this.actionKeyColor,
    required this.spaceBarColor,
    required this.activeKeyColor,
    required this.pressedKeyColor,
    required this.borderColor,
    required this.activeBorderColor,
    required this.borderWidth,
    required this.labelColor,
    required this.activeLabelColor,
    required this.lockedLabelColor,
    required this.subLabelColor,
    required this.spaceLabelColor,
  });

  final TerminalTheme terminalTheme;
  final double backgroundOpacity;
  final Color terminalCardColor;
  final Border? terminalCardBorder;
  final EdgeInsets terminalCardMargin;
  final BorderRadius terminalCardRadius;
  final Color deckColor;
  final Color keyColor;
  final Color actionKeyColor;
  final Color spaceBarColor;
  final Color activeKeyColor;
  final Color pressedKeyColor;
  final Color borderColor;
  final Color activeBorderColor;
  final double borderWidth;
  final Color labelColor;
  final Color activeLabelColor;
  final Color lockedLabelColor;
  final Color subLabelColor;
  final Color spaceLabelColor;

  static _TerminalVisualPalette resolve(
    BuildContext context,
    String appearance,
    AmoledStyleConfig amoled,
  ) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;

    if (appearance == 'matte' && theme.brightness == Brightness.light) {
      const ink = Color(0xff1b1e14);
      const cream = Color(0xfff7f3dd);
      const parchment = Color(0xffede9c9);
      const olive = Color(0xff4e5c1f);
      const gold = Color(0xffe5b93c);
      return _TerminalVisualPalette(
        terminalTheme: const TerminalTheme(
          cursor: olive,
          selection: Color(0x66e5b93c),
          foreground: ink,
          background: cream,
          black: ink,
          red: Color(0xffb91c1c),
          green: Color(0xff3f6212),
          yellow: Color(0xffa16207),
          blue: Color(0xff1d4ed8),
          magenta: Color(0xff7e22ce),
          cyan: Color(0xff0f766e),
          white: Color(0xff57534e),
          brightBlack: Color(0xff78716c),
          brightRed: Color(0xffdc2626),
          brightGreen: Color(0xff4d7c0f),
          brightYellow: Color(0xffca8a04),
          brightBlue: Color(0xff2563eb),
          brightMagenta: Color(0xff9333ea),
          brightCyan: Color(0xff0d9488),
          brightWhite: ink,
          searchHitBackground: gold,
          searchHitBackgroundCurrent: olive,
          searchHitForeground: cream,
        ),
        backgroundOpacity: 0.0,
        terminalCardColor: const Color(0xd1f7f3dd),
        terminalCardBorder: Border.all(color: ink, width: 1.6),
        terminalCardMargin: const EdgeInsets.fromLTRB(
          coveyKeyboardKeyInset,
          4,
          coveyKeyboardKeyInset,
          4,
        ),
        terminalCardRadius: BorderRadius.circular(18),
        deckColor: Colors.transparent,
        keyColor: cream,
        actionKeyColor: parchment,
        spaceBarColor: cream,
        activeKeyColor: gold,
        pressedKeyColor: const Color(0xfff0dda1),
        borderColor: ink,
        activeBorderColor: ink,
        borderWidth: 1.6,
        labelColor: ink,
        activeLabelColor: ink,
        lockedLabelColor: olive,
        subLabelColor: const Color(0xff4b503a),
        spaceLabelColor: const Color(0xff4b503a),
      );
    }

    if (isCircuitTheme(appearance)) {
      final c = CircuitPalette.night;
      return _TerminalVisualPalette(
        terminalTheme: TerminalTheme(
          cursor: c.accent,
          selection: c.accent2.withValues(alpha: 0.32),
          foreground: c.text,
          background: c.void0,
          black: const Color(0xff1b2439),
          red: c.danger,
          green: c.signal,
          yellow: c.warn,
          blue: c.info,
          magenta: c.accent2,
          cyan: c.accent,
          white: const Color(0xffb7c4dc),
          brightBlack: c.faint,
          brightRed: const Color(0xffff8aa0),
          brightGreen: const Color(0xffd0ff8f),
          brightYellow: const Color(0xffffd77f),
          brightBlue: const Color(0xff86d8ff),
          brightMagenta: const Color(0xffb3a9ff),
          brightCyan: const Color(0xff8bfbe9),
          brightWhite: Colors.white,
          searchHitBackground: c.warn,
          searchHitBackgroundCurrent: c.accent,
          searchHitForeground: c.onAccent,
        ),
        backgroundOpacity: 0.0,
        terminalCardColor: c.void0.withValues(alpha: 0.76),
        terminalCardBorder: Border.all(color: c.border),
        terminalCardMargin: const EdgeInsets.fromLTRB(
          coveyKeyboardKeyInset,
          4,
          coveyKeyboardKeyInset,
          6,
        ),
        terminalCardRadius: BorderRadius.circular(16),
        deckColor: Colors.transparent,
        keyColor: const Color(0xff0e1424),
        actionKeyColor: const Color(0xff0a0f1c),
        spaceBarColor: const Color(0xff111829),
        activeKeyColor: Color.alphaBlend(
          c.accent.withValues(alpha: 0.28),
          c.void1,
        ),
        pressedKeyColor: const Color(0xff1b2439),
        borderColor: c.border,
        activeBorderColor: c.accent,
        borderWidth: 1.0,
        labelColor: c.text,
        activeLabelColor: c.accent,
        lockedLabelColor: c.accent2,
        subLabelColor: c.muted,
        spaceLabelColor: c.faint,
      );
    }

    if (isAmoledTheme(appearance)) {
      final accent = Color(amoled.selectedTabColor);
      final peak = Color(amoled.peakColor);
      final edge = Color(amoled.edgeColor);
      final selText = Color(amoled.selectedTextColor);
      final activeFg =
          ThemeData.estimateBrightnessForColor(accent) == Brightness.light
          ? selText
          : Colors.white;
      return _TerminalVisualPalette(
        terminalTheme: TerminalTheme(
          cursor: Color(amoled.buttonColor),
          selection: peak.withValues(alpha: 0.35),
          foreground: const Color(0xfff0f6fc),
          background: Colors.black,
          black: const Color(0xff161b22),
          red: const Color(0xffff7b72),
          green: const Color(0xff3fb950),
          yellow: const Color(0xffd29922),
          blue: const Color(0xff58a6ff),
          magenta: const Color(0xffbc8cff),
          cyan: const Color(0xff39c5cf),
          white: const Color(0xffb1bac4),
          brightBlack: const Color(0xff6e7681),
          brightRed: const Color(0xffffa198),
          brightGreen: const Color(0xff56d364),
          brightYellow: const Color(0xffe3b341),
          brightBlue: const Color(0xff79c0ff),
          brightMagenta: const Color(0xffd2a8ff),
          brightCyan: const Color(0xff56d4dd),
          brightWhite: Colors.white,
          searchHitBackground: const Color(0xffd29922),
          searchHitBackgroundCurrent: peak,
          searchHitForeground: Colors.black,
        ),
        backgroundOpacity: 0.0,
        terminalCardColor: Colors.transparent,
        terminalCardBorder: null,
        terminalCardMargin: EdgeInsets.zero,
        terminalCardRadius: BorderRadius.zero,
        deckColor: Colors.transparent,
        keyColor: const Color(0xff080808),
        actionKeyColor: const Color(0xff040404),
        spaceBarColor: const Color(0xff0a0a0a),
        activeKeyColor: accent,
        pressedKeyColor: const Color(0xff1a1a1a),
        borderColor: Color.lerp(const Color(0xff262626), edge, 0.28)!,
        activeBorderColor: accent,
        borderWidth: 1.0,
        labelColor: const Color(0xfff5f5f5),
        activeLabelColor: activeFg,
        lockedLabelColor: peak,
        subLabelColor: const Color(0xffb8b8b8),
        spaceLabelColor: const Color(0xff8a8a8a),
      );
    }

    final isLight =
        appearance == 'light' ||
        (appearance == 'system' && theme.brightness == Brightness.light);
    if (isLight) {
      const fg = Color(0xff172120);
      final bg = theme.scaffoldBackgroundColor;
      return _TerminalVisualPalette(
        terminalTheme: TerminalTheme(
          cursor: scheme.primary,
          selection: scheme.primary.withValues(alpha: 0.24),
          foreground: fg,
          background: bg,
          black: fg,
          red: const Color(0xffb91c1c),
          green: const Color(0xff15803d),
          yellow: const Color(0xffb45309),
          blue: const Color(0xff1d4ed8),
          magenta: const Color(0xff7e22ce),
          cyan: const Color(0xff0f766e),
          white: const Color(0xff64748b),
          brightBlack: const Color(0xff475569),
          brightRed: const Color(0xffdc2626),
          brightGreen: const Color(0xff16a34a),
          brightYellow: const Color(0xffd97706),
          brightBlue: const Color(0xff2563eb),
          brightMagenta: const Color(0xff9333ea),
          brightCyan: const Color(0xff0d9488),
          brightWhite: fg,
          searchHitBackground: const Color(0xfffacc15),
          searchHitBackgroundCurrent: scheme.primary,
          searchHitForeground: Colors.white,
        ),
        backgroundOpacity: 0.0,
        terminalCardColor: Colors.transparent,
        terminalCardBorder: null,
        terminalCardMargin: EdgeInsets.zero,
        terminalCardRadius: BorderRadius.zero,
        deckColor: const Color(0xffe5ecea),
        keyColor: Colors.white,
        actionKeyColor: const Color(0xffd6e0dd),
        spaceBarColor: const Color(0xfff0f5f3),
        activeKeyColor: scheme.primary,
        pressedKeyColor: scheme.primaryContainer,
        borderColor: const Color(0xffb8c7c3),
        activeBorderColor: scheme.primary,
        borderWidth: 1.0,
        labelColor: fg,
        activeLabelColor: scheme.onPrimary,
        lockedLabelColor: const Color(0xff15803d),
        subLabelColor: const Color(0xff4c5c59),
        spaceLabelColor: const Color(0xff647572),
      );
    }

    // Standard Dark theme
    final bg = theme.scaffoldBackgroundColor;
    return _TerminalVisualPalette(
      terminalTheme: TerminalTheme(
        cursor: scheme.primary,
        selection: scheme.primary.withValues(alpha: 0.28),
        foreground: const Color(0xffe6edf3),
        background: bg,
        black: const Color(0xff161b22),
        red: const Color(0xffff7b72),
        green: const Color(0xff3fb950),
        yellow: const Color(0xffd29922),
        blue: const Color(0xff58a6ff),
        magenta: const Color(0xffbc8cff),
        cyan: const Color(0xff39c5cf),
        white: const Color(0xffb1bac4),
        brightBlack: const Color(0xff6e7681),
        brightRed: const Color(0xffffa198),
        brightGreen: const Color(0xff56d364),
        brightYellow: const Color(0xffe3b341),
        brightBlue: const Color(0xff79c0ff),
        brightMagenta: const Color(0xffd2a8ff),
        brightCyan: const Color(0xff56d4dd),
        brightWhite: Colors.white,
        searchHitBackground: const Color(0xffd29922),
        searchHitBackgroundCurrent: scheme.primary,
        searchHitForeground: Colors.black,
      ),
      backgroundOpacity: 0.0,
      terminalCardColor: Colors.transparent,
      terminalCardBorder: null,
      terminalCardMargin: EdgeInsets.zero,
      terminalCardRadius: BorderRadius.zero,
      deckColor: const Color(0xff141c1b),
      keyColor: const Color(0xff212c2a),
      actionKeyColor: const Color(0xff18211f),
      spaceBarColor: const Color(0xff1c2624),
      activeKeyColor: scheme.primary,
      pressedKeyColor: const Color(0xff2c3a37),
      borderColor: const Color(0xff31403d),
      activeBorderColor: scheme.primary,
      borderWidth: 1.0,
      labelColor: const Color(0xffe6edf3),
      activeLabelColor: scheme.onPrimary,
      lockedLabelColor: const Color(0xff3fb950),
      subLabelColor: const Color(0xffa5b8b4),
      spaceLabelColor: const Color(0xff7c908c),
    );
  }
}

class TerminalSystemStats {
  const TerminalSystemStats({
    this.rooted = false,
    this.shizuku = false,
    this.cpuAvailable = false,
    this.ramAvailable = true,
    this.gpuAvailable = false,
    this.cpuSource = '',
    this.gpuSource = '',
    this.cpuPercent = 0,
    this.ramPercent = 0,
    this.ramUsedGb = 0.0,
    this.ramTotalGb = 0.0,
    this.gpuPercent = 0,
  });

  final bool rooted;
  final bool shizuku;
  final bool cpuAvailable;
  final bool ramAvailable;
  final bool gpuAvailable;
  final String cpuSource;
  final String gpuSource;
  final int cpuPercent;
  final int ramPercent;
  final double ramUsedGb;
  final double ramTotalGb;
  final int gpuPercent;
}

class TerminalKeyboardConfig {
  const TerminalKeyboardConfig({
    this.fontSize = 13.5,
    this.rowHeight = 48.0,
    this.showNumberRow = false,
    this.showSubLabels = true,
    this.hapticFeedback = true,
    this.soundFeedback = false,
    this.vibrateDurationMs = 18,
    this.showKeyPopup = true,
    this.pressAnimation = true,
    this.bellMode = 'beep_vibrate',
    this.flickThreshold = 12.0,
    this.shell = 'fish',
    this.showCpuUsage = true,
    this.showRamUsage = true,
    this.showGpuUsage = true,
    this.statusBand = 'auto',
    this.statsIntervalMs = 2000,
    this.configKeyAction = 'terminal_settings',
    this.spaceNorthAction = 'command_palette',
    this.spaceSouthAction = 'switch_backward',
    this.enterNorthAction = 'voice_typing',
    this.fontPresets = const [11.0, 13.5, 17.0],
    this.voiceLanguage = '',
    this.voicePreferOffline = true,
    this.voiceAutoRun = false,
    this.voiceEngine = 'system',
    this.voiceRomanEngine = 'auto',
    this.useSystemKeyboard = false,
  });

  /// BCP-47-style private tag for Urdu speech written as Roman Urdu.
  static const romanUrdu = 'ur-PK-x-roman';

  final double fontSize;

  /// Font sizes the Aa toggle and the font preset action cycle through.
  final List<double> fontPresets;

  /// BCP-47 language for voice typing, or empty for the device language.
  final String voiceLanguage;
  final bool voicePreferOffline;

  /// Whether the dictation panel's primary button also presses Enter.
  final bool voiceAutoRun;

  /// 'system' (Android speech service) or 'parakeet' (on-device Parakeet TDT).
  final String voiceEngine;

  /// How Roman Urdu is heard: 'auto' (Android's offline Hindi pack when installed, otherwise
  /// written down online by Gemini or agy), 'offline' (only the pack) or 'online'.
  final String voiceRomanEngine;

  static const romanEngines = {'auto', 'offline', 'online'};

  /// Use the phone's keyboard (IME) instead of the built-in Termux keyboard.
  final bool useSystemKeyboard;
  final double rowHeight;
  final bool showNumberRow;
  final bool showSubLabels;
  final bool hapticFeedback;
  final bool soundFeedback;
  final int vibrateDurationMs;
  final bool showKeyPopup;
  final bool pressAnimation;
  final String bellMode;
  final double flickThreshold;
  final String shell;
  final bool showCpuUsage;
  final bool showRamUsage;
  final bool showGpuUsage;

  /// Where the meters and the tmux/keyboard buttons go: auto (beside the gesture bar when
  /// there is room, else above the terminal), bottom, top or off.
  final String statusBand;
  final int statsIntervalMs;
  final String configKeyAction;
  final String spaceNorthAction;
  final String spaceSouthAction;
  final String enterNorthAction;

  TerminalKeyboardConfig copyWith({
    double? fontSize,
    List<double>? fontPresets,
    String? voiceLanguage,
    bool? voicePreferOffline,
    bool? voiceAutoRun,
    String? voiceEngine,
    String? voiceRomanEngine,
    bool? useSystemKeyboard,
    double? rowHeight,
    bool? showNumberRow,
    bool? showSubLabels,
    bool? hapticFeedback,
    bool? soundFeedback,
    int? vibrateDurationMs,
    bool? showKeyPopup,
    bool? pressAnimation,
    String? bellMode,
    double? flickThreshold,
    String? shell,
    bool? showCpuUsage,
    bool? showRamUsage,
    bool? showGpuUsage,
    String? statusBand,
    int? statsIntervalMs,
    String? configKeyAction,
    String? spaceNorthAction,
    String? spaceSouthAction,
    String? enterNorthAction,
  }) => TerminalKeyboardConfig(
    fontSize: fontSize ?? this.fontSize,
    rowHeight: rowHeight ?? this.rowHeight,
    showNumberRow: showNumberRow ?? this.showNumberRow,
    showSubLabels: showSubLabels ?? this.showSubLabels,
    hapticFeedback: hapticFeedback ?? this.hapticFeedback,
    soundFeedback: soundFeedback ?? this.soundFeedback,
    vibrateDurationMs: vibrateDurationMs ?? this.vibrateDurationMs,
    showKeyPopup: showKeyPopup ?? this.showKeyPopup,
    pressAnimation: pressAnimation ?? this.pressAnimation,
    bellMode: bellMode ?? this.bellMode,
    flickThreshold: flickThreshold ?? this.flickThreshold,
    shell: shell ?? this.shell,
    showCpuUsage: showCpuUsage ?? this.showCpuUsage,
    showRamUsage: showRamUsage ?? this.showRamUsage,
    showGpuUsage: showGpuUsage ?? this.showGpuUsage,
    statusBand: statusBand ?? this.statusBand,
    statsIntervalMs: statsIntervalMs ?? this.statsIntervalMs,
    configKeyAction: configKeyAction ?? this.configKeyAction,
    spaceNorthAction: spaceNorthAction ?? this.spaceNorthAction,
    spaceSouthAction: spaceSouthAction ?? this.spaceSouthAction,
    enterNorthAction: enterNorthAction ?? this.enterNorthAction,
    fontPresets: fontPresets ?? this.fontPresets,
    voiceLanguage: voiceLanguage ?? this.voiceLanguage,
    voicePreferOffline: voicePreferOffline ?? this.voicePreferOffline,
    voiceAutoRun: voiceAutoRun ?? this.voiceAutoRun,
    voiceEngine: voiceEngine ?? this.voiceEngine,
    voiceRomanEngine: voiceRomanEngine ?? this.voiceRomanEngine,
    useSystemKeyboard: useSystemKeyboard ?? this.useSystemKeyboard,
  );

  Map<String, dynamic> toJson() => {
    'font_size': fontSize,
    'row_height': rowHeight,
    'show_number_row': showNumberRow,
    'show_sub_labels': showSubLabels,
    'haptic_feedback': hapticFeedback,
    'sound_feedback': soundFeedback,
    'vibrate_duration_ms': vibrateDurationMs,
    'show_key_popup': showKeyPopup,
    'press_animation': pressAnimation,
    'bell_mode': bellMode,
    'flick_threshold': flickThreshold,
    'shell': shell,
    'show_cpu_usage': showCpuUsage,
    'show_ram_usage': showRamUsage,
    'show_gpu_usage': showGpuUsage,
    'status_band': statusBand,
    'stats_interval_ms': statsIntervalMs,
    'config_key_action': configKeyAction,
    'space_north_action': spaceNorthAction,
    'space_south_action': spaceSouthAction,
    'enter_north_action': enterNorthAction,
    'font_presets': fontPresets,
    'voice_language': voiceLanguage,
    'voice_prefer_offline': voicePreferOffline,
    'voice_auto_run': voiceAutoRun,
    'voice_engine': voiceEngine,
    'voice_roman_engine': voiceRomanEngine,
    'use_system_keyboard': useSystemKeyboard,
    'config_version': 2,
  };

  factory TerminalKeyboardConfig.fromJson(Map<String, dynamic> map) {
    const base = TerminalKeyboardConfig();
    return TerminalKeyboardConfig(
      fontSize: ((map['font_size'] as num?)?.toDouble() ?? base.fontSize).clamp(
        8.0,
        28.0,
      ),
      rowHeight: ((map['row_height'] as num?)?.toDouble() ?? base.rowHeight)
          .clamp(34.0, 66.0),
      showNumberRow: map['show_number_row'] == true,
      showSubLabels: map['show_sub_labels'] != false,
      hapticFeedback: map['haptic_feedback'] != false,
      soundFeedback: map['sound_feedback'] == true,
      vibrateDurationMs:
          ((map['vibrate_duration_ms'] as num?)?.toInt() ??
                  base.vibrateDurationMs)
              .clamp(0, 60),
      showKeyPopup: map['show_key_popup'] != false,
      pressAnimation: map['press_animation'] != false,
      bellMode: (map['bell_mode'] as String?)?.isNotEmpty == true
          ? map['bell_mode'] as String
          : base.bellMode,
      flickThreshold:
          ((map['flick_threshold'] as num?)?.toDouble() ?? base.flickThreshold)
              .clamp(6.0, 32.0),
      shell: (map['shell'] as String?)?.isNotEmpty == true
          ? map['shell'] as String
          : base.shell,
      showCpuUsage: map['show_cpu_usage'] != false,
      showRamUsage: map['show_ram_usage'] != false,
      showGpuUsage: map['show_gpu_usage'] != false,
      statusBand: switch (map['status_band']) {
        final String v
            when const ['auto', 'bottom', 'top', 'off'].contains(v) =>
          v,
        _ => 'auto',
      },
      statsIntervalMs:
          ((map['stats_interval_ms'] as num?)?.toInt() ?? base.statsIntervalMs)
              .clamp(500, 30000),
      configKeyAction:
          (map['config_key_action'] as String?) == 'termux_settings'
          ? 'terminal_settings'
          : ((map['config_key_action'] as String?) ?? base.configKeyAction),
      spaceNorthAction:
          (map['space_north_action'] as String?) ?? base.spaceNorthAction,
      spaceSouthAction:
          (map['space_south_action'] as String?) ?? base.spaceSouthAction,
      // Version 1 stored the old Enter-up default; it becomes voice typing.
      enterNorthAction:
          ((map['config_version'] as num?) ?? 1) < 2 &&
              (map['enter_north_action'] == null ||
                  map['enter_north_action'] == 'command_palette')
          ? base.enterNorthAction
          : (map['enter_north_action'] as String?) ?? base.enterNorthAction,
      fontPresets: parseFontPresets(map['font_presets']) ?? base.fontPresets,
      voiceLanguage: (map['voice_language'] as String?)?.trim() ?? '',
      voicePreferOffline: map['voice_prefer_offline'] != false,
      voiceAutoRun: map['voice_auto_run'] == true,
      voiceEngine: map['voice_engine'] == 'parakeet' ? 'parakeet' : 'system',
      voiceRomanEngine: romanEngines.contains(map['voice_roman_engine'])
          ? map['voice_roman_engine'] as String
          : 'auto',
      useSystemKeyboard: map['use_system_keyboard'] == true,
    );
  }

  /// Accepts a list or "11, 13.5, 17"; keeps 2–6 distinct sizes in 8–28 pt.
  static List<double>? parseFontPresets(Object? raw) {
    final values = switch (raw) {
      final List<dynamic> list => list.map((v) => (v as num?)?.toDouble()),
      final String text =>
        text
            .split(RegExp(r'[,\s]+'))
            .where((v) => v.isNotEmpty)
            .map(double.tryParse),
      _ => null,
    };
    if (values == null) return null;
    final sizes = <double>{
      for (final v in values)
        if (v != null && v >= 8 && v <= 28) (v * 2).round() / 2,
    }.toList()..sort();
    return sizes.length < 2 ? null : sizes.take(6).toList();
  }
}

class TerminalWorkspaceScope extends InheritedWidget {
  const TerminalWorkspaceScope({
    super.key,
    required this.openRemote,
    this.openLocalDirectory,
    this.openRemoteDirectory,
    required super.child,
  });

  final void Function(Map<String, dynamic> target) openRemote;
  final Future<void> Function(String root, String path)? openLocalDirectory;
  final Future<void> Function(
    Map<String, dynamic> peer,
    String root,
    String path,
  )?
  openRemoteDirectory;

  static TerminalWorkspaceScope? of(BuildContext context) =>
      context.getInheritedWidgetOfExactType<TerminalWorkspaceScope>();

  @override
  bool updateShouldNotify(TerminalWorkspaceScope oldWidget) =>
      openRemote != oldWidget.openRemote ||
      openLocalDirectory != oldWidget.openLocalDirectory ||
      openRemoteDirectory != oldWidget.openRemoteDirectory;
}

class _TerminalSessionEntry {
  _TerminalSessionEntry({
    required this.id,
    required this.name,
    required this.terminal,
    this.remote,
  }) : copyWatch = TerminalCopyModeWatcher(terminal);

  final String id;
  String name;
  final Terminal terminal;
  final Map<String, dynamic>? remote;
  final GlobalKey<TerminalViewState> viewKey = GlobalKey<TerminalViewState>();
  final FocusNode focusNode = FocusNode();

  /// tmux copy-mode detection and the touch-selection guard for this tab.
  final TerminalCopyModeWatcher copyWatch;
  VoidCallback? onBell;
  bool resourcesDisposed = false;

  /// Unsent text in this tab's prompt box.
  String promptDraft = '';

  void disposeResources() {
    if (resourcesDisposed) return;
    resourcesDisposed = true;
    focusNode.dispose();
    copyWatch.dispose();
  }

  StreamController<List<int>>? rawOutput;

  /// Output that arrived while the terminal was not in front (Linux; Android holds it natively).
  final held = <List<int>>[];
  int heldBytes = 0;
  bool heldTrimmed = false;

  /// Bells in held output still alert, at most once a second.
  final bells = TerminalBellScanner();
  DateTime? lastHeldBell;
  LocalTerminalLink? link;
  StreamSubscription<String>? frames;
  StreamSubscription<String>? text;
  bool ready = false;
  bool closing = false;

  /// Output watchdog: a session that is ready but never prints is stuck.
  bool sawOutput = false;
  bool stalled = false;
  Timer? stallTimer;
  String? setupPhase;
  String? setupMessage;
  int? setupBytes;
  int? setupTotal;

  Future<void> close() async {
    closing = true;
    stallTimer?.cancel();
    stallTimer = null;
    await frames?.cancel();
    frames = null;
    await text?.cancel();
    text = null;
    await rawOutput?.close();
    rawOutput = null;
    held.clear();
    heldBytes = 0;
    heldTrimmed = false;
    final active = link;
    link = null;
    if (active != null) {
      try {
        await active.close();
      } catch (_) {}
    }
  }
}

class _TerminalWorkspaceCache {
  final List<_TerminalSessionEntry> sessions = [];
  int currentIndex = 0;
  int nextSessionNumber = 1;
  TerminalKeyboardConfig config = const TerminalKeyboardConfig();
  bool configLoaded = false;
  TerminalSystemStats stats = const TerminalSystemStats();
  final List<String> clipboardHistory = [];
  final TerminalBrowserController browser = TerminalBrowserController();
}

/// Voice typing language choices; the key is passed to the recognizer.
const voiceLanguages = <String, String>{
  '': 'Device language',
  'en-US': 'English (US)',
  'en-PK': 'English (Pakistan)',
  'ur-PK': 'Urdu (Urdu script)',
  TerminalKeyboardConfig.romanUrdu: 'Urdu → Roman Urdu',
};

String voiceLanguageLabel(String code) => voiceLanguages[code] ?? code;

class LocalTerminalScreen extends StatefulWidget {
  const LocalTerminalScreen({
    super.key,
    required this.core,
    this.appearance = 'system',
    this.amoledConfig,
    this.isActive = true,
    this.onConfigChanged,
    this.onStatsChanged,
    this.onOpenAppSettings,
    this.onTerminalExited,
    this.onLeave,
    this.startsRemote = false,
    this.onSessionChanged,
    this.onBrowserAvailableChanged,
    this.onBrowserFullscreenChanged,
  });

  final CoreBridge core;
  final String appearance;
  final AmoledStyleConfig? amoledConfig;
  final bool isActive;
  final ValueChanged<TerminalKeyboardConfig>? onConfigChanged;
  final ValueChanged<TerminalSystemStats>? onStatsChanged;
  final VoidCallback? onOpenAppSettings;
  final VoidCallback? onTerminalExited;

  /// Leaves the terminal screen (back to where it was opened from) while other tabs stay open.
  final VoidCallback? onLeave;

  /// The screen opens for another device's terminal: no local tab is started alongside it.
  final bool startsRemote;
  final ValueChanged<String?>? onSessionChanged;

  /// Whether the browser pane can open on the current tab (local tabs only).
  final ValueChanged<bool>? onBrowserAvailableChanged;
  final ValueChanged<bool>? onBrowserFullscreenChanged;

  @override
  State<LocalTerminalScreen> createState() => LocalTerminalScreenState();
}

enum UnexpectedKeyboardLayer { qwerty, numeric, greekMath }

class LocalTerminalScreenState extends State<LocalTerminalScreen>
    with WidgetsBindingObserver {
  static final Expando<_TerminalWorkspaceCache> _workspaces =
      Expando<_TerminalWorkspaceCache>('terminalWorkspaces');

  late final _TerminalWorkspaceCache _workspace;
  final GlobalKey _stackRootKey = GlobalKey();
  final _KeyPopupOverlayController _popupController =
      _KeyPopupOverlayController();
  final Map<int, Offset> _touchPointers = <int, Offset>{};
  double? _pinchBaseDistance;
  double? _pinchBaseFontSize;
  late bool _keyboardVisible = defaultTargetPlatform != TargetPlatform.linux;
  VoidCallback? _removeBackCloser;

  /// Back hides the terminal keyboard first when this terminal is the screen in front; the next
  /// Back leaves the terminal.
  bool _closeKeyboardOnBack() {
    if (!mounted || !_inFront) return false;
    if (_workspace.browser.dismissKeyboard()) return true;
    if (_config.useSystemKeyboard || _workspace.browser.fullscreen) {
      return false;
    }
    if (_clipboardPanelOpen) {
      setState(() => _clipboardPanelOpen = false);
      return true;
    }
    if (!_keyboardVisible) return false;
    setState(() => _keyboardVisible = false);
    return true;
  }

  bool _clipboardPanelOpen = false;
  bool _composePending = false;
  DateTime? _lastShiftTap;
  bool _restoringSessions = false;
  final _directoryRequests = <String, Completer<TerminalDirectories>>{};

  // Unexpected Keyboard sticky modifiers
  bool _shift = false;
  bool _capsLock = false;
  bool _ctrl = false;
  bool _alt = false;
  bool _fn = false;
  bool _meta = false;
  UnexpectedKeyboardLayer _layer = UnexpectedKeyboardLayer.qwerty;

  _TerminalSessionEntry get _currentSession =>
      _workspace.sessions[_workspace.currentIndex.clamp(
        0,
        _workspace.sessions.length - 1,
      )];

  TerminalKeyboardConfig get _config => _workspace.config;

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    SystemStatsService.instance.stats.addListener(_statsChanged);
    _removeBackCloser = KeyboardBackHandler.instance.add(_closeKeyboardOnBack);
    _workspace =
        _workspaces[widget.core] ??
        (_workspaces[widget.core] = _TerminalWorkspaceCache());
    _workspace.browser.addListener(_browserChanged);
    CoveyKeyboardService.instance.keyConfig.addListener(_keyboardConfigChanged);
    if (!_workspace.configLoaded) {
      unawaited(_loadSavedConfig());
    }
    if (_workspace.sessions.isEmpty) {
      if (!widget.startsRemote) unawaited(_restoreOrCreateSession());
    } else {
      // Rebind callbacks to the current mounted state
      for (final s in _workspace.sessions) {
        _bindTerminalCallbacks(s);
      }
    }
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      widget.onConfigChanged?.call(_config);
      widget.onStatsChanged?.call(_workspace.stats);
      _syncStatsPolling();
      _syncInFront();
      _ensureTerminalFocus();
    });
  }

  @override
  void didUpdateWidget(covariant LocalTerminalScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.isActive != widget.isActive) {
      if (!widget.isActive) {
        WidgetsBinding.instance.addPostFrameCallback((_) {
          if (mounted && !widget.isActive) _workspace.browser.leaveFullscreen();
        });
      }
      _syncInFront();
      if (widget.isActive && _workspace.sessions.isEmpty) {
        unawaited(_restoreOrCreateSession());
      }
      _syncStatsPolling();
      if (widget.isActive) {
        unawaited(_loadSavedConfig());
        WidgetsBinding.instance.addPostFrameCallback(
          (_) => _ensureTerminalFocus(),
        );
      }
    }
  }

  void _ensureTerminalFocus() {
    if (!mounted ||
        !widget.isActive ||
        _workspace.sessions.isEmpty ||
        _workspace.browser.editing ||
        _workspace.browser.fullscreen) {
      return;
    }
    widget.onSessionChanged?.call(_currentSession.remote?['name'] as String?);
    final node = _currentSession.focusNode;
    // Never take focus from a text field in a dialog or sheet: that closes
    // its keyboard and leaves the field unusable.
    final primary = FocusManager.instance.primaryFocus;
    if (primary != null &&
        primary != node &&
        primary.context?.findAncestorStateOfType<EditableTextState>() != null) {
      return;
    }
    if (!node.hasFocus) {
      node.requestFocus();
    }
    if (_config.useSystemKeyboard) {
      _currentSession.viewKey.currentState?.requestKeyboard();
    }
  }

  @override
  void dispose() {
    _workspace.browser.removeListener(_browserChanged);
    CoveyKeyboardService.instance.keyConfig.removeListener(
      _keyboardConfigChanged,
    );
    _workspace.browser.leaveFullscreen();
    WidgetsBinding.instance.removeObserver(this);
    _removeBackCloser?.call();
    for (final s in _workspace.sessions) {
      s.onBell = null;
      s.stallTimer?.cancel();
      s.stallTimer = null;
    }
    SystemStatsService.instance.unwatch(this);
    SystemStatsService.instance.stats.removeListener(_statsChanged);
    _popupController.clearAll();
    _popupController.dispose();
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    _syncStatsPolling();
    _syncInFront();
  }

  /// The terminal is the visible screen and Covey is on screen (an inactive window, such as
  /// one behind the notification shade, still counts).
  bool get _inFront {
    final lifecycle = WidgetsBinding.instance.lifecycleState;
    return widget.isActive &&
        (lifecycle == null ||
            lifecycle == AppLifecycleState.resumed ||
            lifecycle == AppLifecycleState.inactive);
  }

  bool? _shownSent;

  /// Output is not streamed into the UI while the terminal is hidden: Android holds it natively
  /// and Linux here, and both deliver it on return. Shells and SSH sessions keep running.
  void _syncInFront() {
    final front = _inFront;
    if (front) {
      for (final s in _workspace.sessions) {
        _flushHeld(s);
      }
    }
    if (_shownSent == front ||
        widget.core is! LocalCore ||
        !Platform.isAndroid) {
      return;
    }
    _shownSent = front;
    unawaited(
      LocalCore.channel
          .invokeMethod<void>('localTerminalShown', {'shown': front})
          .catchError((_) {}),
    );
  }

  static const _heldLimit = 1 << 20;

  void _hold(_TerminalSessionEntry entry, List<int> bytes) {
    entry.held.add(bytes);
    entry.heldBytes += bytes.length;
    while (entry.heldBytes > _heldLimit && entry.held.length > 1) {
      entry.heldBytes -= entry.held.removeAt(0).length;
      entry.heldTrimmed = true;
    }
  }

  void _ringHeldBell(_TerminalSessionEntry entry) {
    final now = DateTime.now();
    final last = entry.lastHeldBell;
    if (last != null && now.difference(last) < const Duration(seconds: 1)) {
      return;
    }
    entry.lastHeldBell = now;
    _handleTerminalBell();
  }

  void _flushHeld(_TerminalSessionEntry entry) {
    final out = entry.rawOutput;
    if (entry.held.isEmpty || out == null) return;
    if (entry.heldTrimmed) {
      out.add(
        utf8.encode(
          '\r\n\x1b[2m[Older output from while the terminal was hidden was dropped]\x1b[0m\r\n',
        ),
      );
    }
    for (final chunk in entry.held) {
      out.add(chunk);
    }
    entry.held.clear();
    entry.heldBytes = 0;
    entry.heldTrimmed = false;
  }

  bool get _statsVisible {
    final lifecycle = WidgetsBinding.instance.lifecycleState;
    return widget.isActive &&
        (lifecycle == null || lifecycle == AppLifecycleState.resumed);
  }

  void _syncStatsPolling() {
    final service = SystemStatsService.instance;
    if (_statsVisible && SystemStatsService.supported) {
      service.watch(this, widget.core, _config);
    } else {
      service.unwatch(this);
    }
  }

  Future<void> refreshStatsNow() => SystemStatsService.instance.refresh();

  void _statsChanged() {
    final s = SystemStatsService.instance.stats.value;
    _workspace.stats = s;
    if (mounted) widget.onStatsChanged?.call(s);
  }

  Future<void> _loadSavedConfig() async {
    _workspace.configLoaded = true;
    try {
      final settings = await widget.core.appSettings();
      final raw =
          (settings['terminal_keyboard_config'] ??
                  settings['termux_keyboard_config'])
              as String?;
      if (raw != null && raw.isNotEmpty) {
        final decoded = Map<String, dynamic>.from(jsonDecode(raw) as Map);
        final next = TerminalKeyboardConfig.fromJson(decoded);
        if (mounted) {
          setState(() {
            _workspace.config = next;
          });
          widget.onConfigChanged?.call(next);
          _syncStatsPolling();
        } else {
          _workspace.config = next;
        }
      }
    } catch (_) {}
  }

  /// The voice language picked in a voice box opened from the Covey keyboard
  /// elsewhere (saved there); keep it so a later save here does not undo it.
  void _keyboardConfigChanged() {
    final shared = CoveyKeyboardService.instance.keyConfig.value;
    if (_workspace.configLoaded &&
        shared.useSystemKeyboard != _workspace.config.useSystemKeyboard) {
      // The quick switch (here or in a text box): close one keyboard, open the other.
      final toSystem = shared.useSystemKeyboard;
      setState(() {
        _workspace.config = _workspace.config.copyWith(
          useSystemKeyboard: toSystem,
        );
        if (!toSystem) _keyboardVisible = true;
      });
      _workspace.browser.useCoveyKeyboard(!toSystem);
      widget.onConfigChanged?.call(_workspace.config);
      if (toSystem) {
        WidgetsBinding.instance.addPostFrameCallback((_) {
          if (!mounted || _workspace.sessions.isEmpty) return;
          _currentSession.focusNode.requestFocus();
          _currentSession.viewKey.currentState?.requestKeyboard();
        });
      } else {
        unawaited(
          SystemChannels.textInput.invokeMethod<void>('TextInput.hide'),
        );
      }
    }
    final code = shared.voiceLanguage;
    if (!_workspace.configLoaded || code == _workspace.config.voiceLanguage) {
      return;
    }
    _workspace.config = _workspace.config.copyWith(voiceLanguage: code);
  }

  /// Saves the language picked in the voice box opened from this terminal.
  void _voiceLanguageChanged(String code) =>
      unawaited(_saveConfig(_config.copyWith(voiceLanguage: code)));

  Future<void> _saveConfig(TerminalKeyboardConfig updated) async {
    final prev = _workspace.config;
    setState(() => _workspace.config = updated);
    CoveyKeyboardService.instance.configure(updated);
    _workspace.browser.useCoveyKeyboard(!updated.useSystemKeyboard);
    widget.onConfigChanged?.call(updated);
    if (prev.statsIntervalMs != updated.statsIntervalMs ||
        prev.showCpuUsage != updated.showCpuUsage ||
        prev.showRamUsage != updated.showRamUsage ||
        prev.showGpuUsage != updated.showGpuUsage) {
      _syncStatsPolling();
    }
    try {
      await widget.core.appSettings(
        update: {'terminal_keyboard_config': jsonEncode(updated.toJson())},
      );
    } catch (_) {}
  }

  /// Puts what other apps copied at the top of Covey's clipboard list.
  Future<void> _syncSystemClipboard() async {
    try {
      final text = (await Clipboard.getData(Clipboard.kTextPlain))?.text;
      if (text != null && text.trim().isNotEmpty && mounted) {
        setState(() => _recordClipboard(text));
      }
    } catch (_) {}
  }

  void _recordClipboard(String text) {
    final trimmed = text.trim();
    if (trimmed.isEmpty) return;
    _workspace.clipboardHistory.remove(trimmed);
    _workspace.clipboardHistory.insert(0, trimmed);
    if (_workspace.clipboardHistory.length > 12) {
      _workspace.clipboardHistory.removeLast();
    }
  }

  void _bindTerminalCallbacks(_TerminalSessionEntry session) {
    session.onBell = _handleTerminalBell;
    session.terminal.onOutput = (text) => _sendRawText(text, session: session);
    session.terminal.onResize = (columns, rows, _, _) {
      unawaited(
        _sendFrame({'columns': columns, 'rows': rows}, session: session),
      );
    };
  }

  void _handleTerminalBell() {
    if (_config.bellMode == 'ignore') return;
    if (widget.core is LocalCore) {
      if (Platform.isAndroid) {
        unawaited(
          LocalCore.channel
              .invokeMethod<void>('terminalBell', {'mode': _config.bellMode})
              .catchError((_) {}),
        );
        return;
      }
      if (Platform.isLinux &&
          (_config.bellMode == 'beep' || _config.bellMode == 'beep_vibrate')) {
        unawaited(
          Process.run('/usr/bin/paplay', [
            '/usr/share/sounds/freedesktop/stereo/bell.oga',
          ]).catchError((_) => ProcessResult(0, 0, '', '')),
        );
        return;
      }
    }
    if (_config.bellMode == 'vibrate' || _config.bellMode == 'beep_vibrate') {
      HapticFeedback.mediumImpact();
    } else {
      SystemSound.play(SystemSoundType.alert);
    }
  }

  void _triggerKeyFeedback(
    String token, {
    bool isSwipeSlot = false,
    bool isRepeat = false,
  }) => triggerCoveyKeyFeedback(
    widget.core,
    _config,
    token,
    isSwipeSlot: isSwipeSlot,
    isRepeat: isRepeat,
  );

  Future<void> _restoreOrCreateSession() async {
    if (_restoringSessions) return;
    _restoringSessions = true;
    try {
      final local = widget.core;
      var existing = const <String>[];
      if (local is LocalCore) {
        try {
          existing = await local.detachedLocalTerminals();
        } on PlatformException {
          // The normal terminal remains available if lookup fails.
        } on MissingPluginException {
          // A platform without the persistence method uses its normal terminal.
        }
      }
      // Only remote tabs may be open (the screen first opened for another device).
      if (!mounted || _workspace.sessions.any((e) => e.remote == null)) return;
      final open = {for (final e in _workspace.sessions) e.id};
      existing = [
        for (final id in existing)
          if (!open.contains(id)) id,
      ];
      if (existing.isEmpty) {
        await _createNewSession();
      } else {
        for (final id in existing) {
          if (!mounted) break;
          await _createNewSession(existingId: id);
        }
      }
    } finally {
      _restoringSessions = false;
    }
  }

  /// Tabs that leave the terminal screen when they end (opened from Home or a device page).
  final Set<String> _leaveOnExit = {};

  /// Opens this device's own terminal when no tab is one (the screen may hold only remote tabs).
  void ensureLocalSession() {
    if (!_workspace.sessions.any((e) => e.remote == null)) {
      unawaited(_restoreOrCreateSession());
    }
  }

  Future<void> openRemote(
    Map<String, dynamic> target, {
    bool leaveOnExit = false,
  }) async {
    if (defaultTargetPlatform == TargetPlatform.android &&
        target['peer'] is String &&
        target['ssh_host'] == null &&
        target['guest_session'] == null &&
        target['terminal_workspace'] != true) {
      try {
        final caps = await widget.core.run(
          terminalPeerCommand('peer-caps', target),
        ) as Map;
        if ((caps['features'] as List? ?? const []).contains(
          'terminal-files-v1',
        )) {
          target = {...target, 'terminal_workspace': true};
        }
      } catch (_) {
        // A peer without the workspace feature still opens its regular SSH shell.
      }
    }
    if (mounted) {
      await _createNewSession(remote: target, leaveOnExit: leaveOnExit);
    }
  }

  Map<String, dynamic>? get currentPairedTarget {
    if (_workspace.sessions.isEmpty) return null;
    final target = _currentSession.remote;
    return target?['peer'] is String &&
            target?['ssh_host'] == null &&
            target?['guest_session'] == null
        ? target
        : null;
  }

  /// The open terminal tabs of [core]'s workspace: null for a tab on this device, else the
  /// remote target (`peer` or `ssh_host`). Empty before the terminal has been opened.
  static List<Map<String, dynamic>?> openTabs(CoreBridge core) => [
    for (final entry
        in _workspaces[core]?.sessions ?? const <_TerminalSessionEntry>[])
      if (!entry.closing) entry.remote,
  ];

  /// True when [remote] (a terminal target) and [target] reach the same device.
  static bool sameDevice(Map? remote, Map target) {
    if (remote == null) return false;
    if (target['ssh_host'] case final String host when host.isNotEmpty) {
      return remote['ssh_host'] == host;
    }
    if (target['guest_session'] != null) return false;
    return target['peer'] is String &&
        remote['peer'] == target['peer'] &&
        remote['ssh_host'] == null &&
        remote['guest_session'] == null;
  }

  /// Shows the open tab to [target]'s device instead of opening a second one; false when
  /// there is none.
  bool selectRemote(Map<String, dynamic> target) {
    final index = _workspace.sessions.indexWhere(
      (entry) => !entry.closing && sameDevice(entry.remote, target),
    );
    if (index < 0) return false;
    setState(() => _workspace.currentIndex = index);
    WidgetsBinding.instance.addPostFrameCallback((_) => _ensureTerminalFocus());
    return true;
  }

  /// Ends the open tabs to [target]'s device: their SSH connections stop (the device's own
  /// tmux workspace, if any, keeps running there). Returns how many closed.
  Future<int> closeRemote(Map<String, dynamic> target) async {
    final doomed = [
      for (final entry in _workspace.sessions)
        if (!entry.closing && sameDevice(entry.remote, target)) entry,
    ];
    if (doomed.isEmpty) return 0;
    for (final entry in doomed) {
      entry.closing = true;
    }
    setState(() {
      _workspace.sessions.removeWhere(doomed.contains);
      _workspace.currentIndex = _workspace.sessions.isEmpty
          ? 0
          : _workspace.currentIndex.clamp(0, _workspace.sessions.length - 1);
    });
    for (final entry in doomed) {
      await entry.close();
      entry.disposeResources();
    }
    if (mounted && _workspace.sessions.isEmpty) {
      if (widget.onTerminalExited case final exited?) {
        exited();
      } else {
        unawaited(_createNewSession());
      }
    }
    return doomed.length;
  }

  bool selectRemoteWorkspace(String peer) {
    final index = _workspace.sessions.indexWhere(
      (entry) =>
          entry.ready &&
          entry.remote?['peer'] == peer &&
          entry.remote?['terminal_workspace'] == true,
    );
    if (index < 0) return false;
    setState(() => _workspace.currentIndex = index);
    WidgetsBinding.instance.addPostFrameCallback((_) => _ensureTerminalFocus());
    return true;
  }

  void selectLocalSession() {
    final local = _workspace.sessions.indexWhere(
      (entry) => entry.remote == null,
    );
    if (local >= 0) {
      setState(() => _workspace.currentIndex = local);
      WidgetsBinding.instance.addPostFrameCallback(
        (_) => _ensureTerminalFocus(),
      );
    } else if (_workspace.sessions.isNotEmpty) {
      unawaited(_createNewSession());
    }
  }

  Future<TerminalDirectories> paneDirectories({
    bool localSession = false,
  }) async {
    if (_workspace.sessions.isEmpty) return emptyTerminalDirectories;
    final entry = localSession
        ? _workspace.sessions.where((entry) => entry.remote == null).firstOrNull
        : _currentSession;
    if (entry == null) return emptyTerminalDirectories;
    final link = entry.link;
    if (!entry.ready || link == null) return emptyTerminalDirectories;
    final id = DateTime.now().microsecondsSinceEpoch.toString();
    final response = _directoryRequests[id] = Completer<TerminalDirectories>();
    try {
      return await link
          .send({'directory_request': id})
          .then((_) => response.future)
          .timeout(
            const Duration(seconds: 4),
            onTimeout: () => emptyTerminalDirectories,
          );
    } catch (_) {
      return emptyTerminalDirectories;
    } finally {
      _directoryRequests.remove(id);
    }
  }

  /// Android: a browser pane above the terminal that CLI agents can drive over CDP.
  bool get browserSupported => Platform.isAndroid && widget.core is LocalCore;

  bool get browserOpen => _workspace.browser.open;

  bool leaveBrowserFullscreen() => _workspace.browser.leaveFullscreen();

  void _browserChanged() {
    if (!mounted) return;
    setState(() {});
    widget.onBrowserFullscreenChanged?.call(_workspace.browser.fullscreen);
    widget.onBrowserAvailableChanged?.call(browserAvailable);
  }

  /// The pane can open here: Android, this device's terminal, on a local tab.
  bool get browserAvailable =>
      browserSupported && _workspace.browser.localSession;

  /// The browser page is running with no pane showing it (an agent is using it).
  bool get browserInBackground =>
      _workspace.browser.backgroundPage && !_workspace.browser.open;

  Future<void> toggleBrowserPane() async {
    if (!browserAvailable) return;
    final browser = _workspace.browser;
    browser.useCoveyKeyboard(!_config.useSystemKeyboard);
    if (!browser.open) {
      await browser.show(widget.core);
    } else if (browser.hidden) {
      browser.setFraction(TerminalBrowserController.splitFraction);
    } else {
      browser.hide();
    }
    if (mounted) setState(() {});
  }

  Future<void> _createNewSession({
    String? existingId,
    Map<String, dynamic>? remote,
    bool leaveOnExit = false,
  }) async {
    final num = _workspace.nextSessionNumber++;
    final id =
        existingId ?? 'terminal-$num-${DateTime.now().microsecondsSinceEpoch}';
    if (leaveOnExit) _leaveOnExit.add(id);
    late final _TerminalSessionEntry entry;
    final terminal = Terminal(
      maxLines: 5000,
      allowRemoteResize: false,
      onBell: () => entry.onBell?.call(),
      onClipboardQuery: (_) => _workspace.clipboardHistory.isNotEmpty
          ? _workspace.clipboardHistory.first
          : null,
      onClipboardStore: (_, data) {
        _recordClipboard(data);
        Clipboard.setData(ClipboardData(text: data));
      },
    );
    entry = _TerminalSessionEntry(
      id: id,
      name: remote?['name'] as String? ?? 'Session $num',
      terminal: terminal,
      remote: remote,
    );
    _bindTerminalCallbacks(entry);
    setState(() {
      _workspace.sessions.add(entry);
      _workspace.currentIndex = _workspace.sessions.length - 1;
    });
    WidgetsBinding.instance.addPostFrameCallback((_) => _ensureTerminalFocus());
    await _startSessionProcess(entry, reattach: existingId != null);
  }

  Future<void> _startSessionProcess(
    _TerminalSessionEntry entry, {
    bool reattach = false,
  }) async {
    await entry.close();
    if (!mounted) return;
    entry.closing = false;
    entry.sawOutput = false;
    setState(() {
      entry.stalled = false;
      entry.ready = false;
      if (!reattach && entry.remote == null && Platform.isAndroid) {
        entry.setupPhase = 'prepare';
        entry.setupMessage = 'Starting Termux terminal...';
        entry.setupBytes = null;
        entry.setupTotal = null;
      } else {
        entry.setupPhase = null;
        entry.setupMessage = null;
        entry.setupBytes = null;
        entry.setupTotal = null;
      }
    });

    final local = widget.core;
    if (local is! LocalCore) {
      entry.terminal.write('\x1b[1;36m\uf120 ~\x1b[0m \x1b[1;32m❯\x1b[0m \r\n');
      if (mounted) setState(() => entry.ready = true);
      return;
    }

    final rawOut = StreamController<List<int>>();
    entry.rawOutput = rawOut;
    entry.text = rawOut.stream
        .transform(const Utf8Decoder(allowMalformed: true))
        .listen(entry.terminal.write);

    try {
      final link = await local.openLocalTerminal({
        'session_id': entry.id,
        if (reattach) 'reattach': true,
        if (entry.remote != null) 'remote': entry.remote,
        'columns': entry.terminal.viewWidth > 0 ? entry.terminal.viewWidth : 80,
        'rows': entry.terminal.viewHeight > 0 ? entry.terminal.viewHeight : 24,
        if (_config.shell.isNotEmpty && _config.shell != 'fish')
          'shell': _config.shell,
      });
      if (!mounted) {
        await link.close();
        return;
      }
      entry.link = link;
      entry.frames = link.frames.listen(
        (event) => _onFrame(entry, event),
        onDone: () => _handleSessionExited(entry),
        onError: (Object _) {
          if (mounted) setState(() => entry.ready = false);
        },
      );
    } catch (error) {
      if (mounted) {
        final message = error is PlatformException ? error.message : null;
        entry.terminal.write(
          '\r\n${message ?? 'Unable to open this terminal.'}\r\n',
        );
        setState(() {
          entry.ready = false;
          entry.setupMessage = null;
          entry.setupPhase = null;
          entry.setupBytes = null;
          entry.setupTotal = null;
        });
      }
    }
  }

  void _handleSessionExited(_TerminalSessionEntry entry) {
    if (!mounted || entry.closing) return;
    final idx = _workspace.sessions.indexOf(entry);
    if (idx < 0) return;
    final leave = _leaveOnExit.remove(entry.id);
    unawaited(entry.close().whenComplete(entry.disposeResources));
    setState(() {
      _workspace.sessions.removeAt(idx);
      if (_workspace.sessions.isNotEmpty) {
        _workspace.currentIndex = _workspace.currentIndex.clamp(
          0,
          _workspace.sessions.length - 1,
        );
      } else {
        _workspace.currentIndex = 0;
      }
    });
    if (_workspace.sessions.isEmpty) {
      if (widget.onTerminalExited != null) {
        widget.onTerminalExited!();
      } else {
        unawaited(_createNewSession());
      }
    } else if (leave && widget.onLeave != null) {
      // A device's terminal opened from Home ended (ctrl-b d): back to Home, not into
      // whichever tab is left.
      widget.onLeave!();
    }
  }

  void _onFrame(_TerminalSessionEntry entry, String event) {
    if (!mounted) return;
    try {
      final frame = jsonDecode(event) as Map;
      if (frame['directory_request'] case final String id) {
        final request = _directoryRequests.remove(id);
        if (frame['directories'] case final Map directories
            when request != null) {
          request.complete((
            current: directories['current'] as String?,
            client: directories['client'] as String?,
            paths: (directories['paths'] as List? ?? [])
                .whereType<String>()
                .toList(),
          ));
        }
        return;
      }
      // A bell in output Android holds while the terminal is hidden.
      if (frame['bell'] == true) {
        _ringHeldBell(entry);
        return;
      }
      if (frame['data'] case final String data) {
        final bytes = base64Decode(data);
        if (_inFront) {
          entry.bells.take(bytes, strip: false);
          entry.rawOutput?.add(bytes);
        } else {
          final (kept, rang) = entry.bells.take(bytes);
          if (rang) _ringHeldBell(entry);
          _hold(entry, kept);
        }
        if (!entry.sawOutput) {
          entry.sawOutput = true;
          entry.stallTimer?.cancel();
          if (entry.stalled) setState(() => entry.stalled = false);
        }
      }
      if (frame['state'] == 'setup') {
        setState(() {
          entry.setupPhase = frame['phase'] as String? ?? 'setup';
          entry.setupMessage =
              frame['message'] as String? ?? 'Setting up Termux environment...';
          entry.setupBytes = (frame['bytes'] as num?)?.toInt();
          entry.setupTotal = (frame['total'] as num?)?.toInt();
        });
      } else if (frame['state'] == 'ready') {
        if (!entry.ready) {
          final target = entry.remote?['peer'] ?? entry.remote?['ssh_host'];
          if (target is String && target.isNotEmpty) {
            unawaited(
              widget.core
                  .run(['terminal-usage', target])
                  .then<void>((_) {}, onError: (Object _) {}),
            );
          }
        }
        if (!entry.sawOutput) {
          entry.stallTimer?.cancel();
          entry.stallTimer = Timer(_stallTimeout, () {
            if (mounted && !entry.sawOutput && !entry.closing) {
              setState(() => entry.stalled = true);
            }
          });
        }
        setState(() {
          entry.ready = true;
          entry.setupPhase = null;
          entry.setupMessage = null;
          entry.setupBytes = null;
          entry.setupTotal = null;
        });
        if (entry.terminal.viewWidth > 0 && entry.terminal.viewHeight > 0) {
          unawaited(
            _sendFrame({
              'columns': entry.terminal.viewWidth,
              'rows': entry.terminal.viewHeight,
            }, session: entry),
          );
        }
      } else if (frame['state'] == 'closed') {
        if (frame['error'] case final String error when error.isNotEmpty) {
          entry.terminal.write('\r\n$error\r\n');
          setState(() {
            entry.ready = false;
            entry.setupPhase = null;
            entry.setupMessage = null;
            entry.setupBytes = null;
            entry.setupTotal = null;
          });
          return;
        }
        _handleSessionExited(entry);
      }
    } on FormatException {
      // ignore malformed frame
    }
  }

  static const _stallTimeout = Duration(seconds: 10);

  Widget _buildStalledBanner(
    BuildContext context,
    _TerminalSessionEntry entry,
  ) {
    final scheme = Theme.of(context).colorScheme;
    return Container(
      key: const ValueKey('terminal-stalled-banner'),
      color: scheme.errorContainer,
      padding: const EdgeInsets.fromLTRB(12, 6, 6, 6),
      child: Row(
        children: [
          Icon(
            Icons.hourglass_disabled,
            size: 18,
            color: scheme.onErrorContainer,
          ),
          const SizedBox(width: 8),
          Expanded(
            child: Text(
              'This terminal is not responding.',
              style: TextStyle(color: scheme.onErrorContainer),
            ),
          ),
          TextButton(
            key: const ValueKey('terminal-stalled-restart'),
            onPressed: () => _startSessionProcess(entry),
            child: const Text('Restart session'),
          ),
        ],
      ),
    );
  }

  /// Space above the first row so the grid ends at the window's bottom edge: what is left
  /// over after whole rows goes to the top, and tmux's status line sits on the border instead
  /// of a partial empty row below it. The row height is the view's own, read after layout.
  double _terminalTopGap(_TerminalSessionEntry entry, double height) {
    double? line;
    try {
      line = entry.viewKey.currentState?.renderTerminal.lineHeight;
    } catch (_) {}
    final gap = line == null || line <= 0 || !height.isFinite
        ? 0.0
        : math.max(0.0, height - (height / line).floor() * line - 0.5);
    // The first layout, or a font size change, measures a new row height; lay out again.
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      double? now;
      try {
        now = entry.viewKey.currentState?.renderTerminal.lineHeight;
      } catch (_) {}
      if (now != null && now > 0 && now != line) setState(() {});
    });
    return gap;
  }

  Widget _buildSetupBanner(BuildContext context, _TerminalSessionEntry entry) {
    final scheme = Theme.of(context).colorScheme;
    final bytes = entry.setupBytes;
    final total = entry.setupTotal;
    final double? fraction = (bytes != null && total != null && total > 0)
        ? (bytes / total).clamp(0.0, 1.0)
        : null;
    String formatMiB(int value) =>
        '${(value / (1024 * 1024)).toStringAsFixed(1)} MiB';
    final detail = switch ((bytes, total, fraction)) {
      (final int b, final int t, final double f) when t > 0 =>
        '${formatMiB(b)} / ${formatMiB(t)} · ${(f * 100).floor()}%',
      (final int b, _, _) when b > 0 => formatMiB(b),
      _ => null,
    };
    return Padding(
      key: const ValueKey('termux-setup-progress'),
      padding: const EdgeInsets.fromLTRB(8, 6, 8, 4),
      child: DecoratedBox(
        decoration: BoxDecoration(
          color: scheme.surfaceContainerHigh.withValues(alpha: 0.92),
          borderRadius: BorderRadius.circular(10),
          border: Border.all(
            color: scheme.outlineVariant.withValues(alpha: 0.6),
          ),
        ),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      entry.setupMessage ?? 'Setting up Termux environment...',
                      style: Theme.of(context).textTheme.labelLarge,
                    ),
                  ),
                  if (detail != null) ...[
                    const SizedBox(width: 8),
                    Text(
                      detail,
                      style: Theme.of(context).textTheme.labelMedium
                          ?.copyWith(color: scheme.onSurfaceVariant),
                    ),
                  ],
                ],
              ),
              const SizedBox(height: 8),
              ClipRRect(
                borderRadius: BorderRadius.circular(4),
                child: LinearProgressIndicator(value: fraction),
              ),
            ],
          ),
        ),
      ),
    );
  }

  void _sendRawText(String text, {_TerminalSessionEntry? session}) =>
      unawaited(_writeRawText(text, session: session));

  /// Sends [text] to the session in 8 KiB frames and completes once all are sent.
  Future<void> _writeRawText(
    String text, {
    _TerminalSessionEntry? session,
  }) async {
    if (text.isEmpty) return;
    final target = session ?? _currentSession;
    if (widget.core is! LocalCore) {
      target.terminal.write(text);
      return;
    }
    if (!target.ready) return;
    final bytes = utf8.encode(text);
    const frameBytes = 8 * 1024;
    for (
      var index = 0;
      index < bytes.length && mounted && target.ready;
      index += frameBytes
    ) {
      final end = (index + frameBytes).clamp(0, bytes.length);
      await _sendFrame({
        'data': base64Encode(bytes.sublist(index, end)),
      }, session: target);
    }
  }

  /// Types a prompt into the pane as one paste, then presses Enter when [submit].
  ///
  /// Programs that enable bracketed paste (Claude Code, Codex, shells) receive a
  /// multi-line prompt as one message instead of one submission per line.
  Future<void> _sendPrompt(
    String text, {
    required bool submit,
    _TerminalSessionEntry? session,
  }) async {
    final target = session ?? _currentSession;
    final payload = promptPastePayload(
      text,
      bracketed: target.terminal.bracketedPasteMode,
    );
    if (payload.isEmpty) return;
    await _writeRawText(payload, session: target);
    if (!submit) return;
    // TUIs that time keystrokes to detect pastes would fold an immediate Enter into it.
    await Future<void>.delayed(const Duration(milliseconds: 120));
    if (mounted) await _writeRawText('\r', session: target);
  }

  Future<void> _sendFrame(
    Map<String, dynamic> frame, {
    _TerminalSessionEntry? session,
  }) async {
    final target = session ?? _currentSession;
    if (!target.ready) return;
    try {
      await target.link?.send(frame);
    } catch (_) {
      if (mounted) setState(() => target.ready = false);
    }
  }

  Future<void> _pasteClipboard() async {
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    final text = data?.text;
    if (text != null && text.isNotEmpty) {
      _recordClipboard(text);
      _currentSession.terminal.paste(text);
    }
    _ensureTerminalFocus();
  }

  Future<void> _copyTerminalBuffer() async {
    final lines = <String>[];
    final buf = _currentSession.terminal.buffer;
    for (var i = 0; i < buf.lines.length; i++) {
      final line = buf.lines[i].toString().trimRight();
      if (line.isNotEmpty) lines.add(line);
    }
    final text = lines.join('\n');
    if (text.isNotEmpty) {
      _recordClipboard(text);
      await Clipboard.setData(ClipboardData(text: text));
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(
            content: Text('Termux output copied to clipboard'),
            duration: Duration(seconds: 1),
          ),
        );
      }
    }
  }

  /// The one-tap switch between Covey's keyboard and the system keyboard.
  void _switchKeyboard() {
    final service = CoveyKeyboardService.instance;
    service.configure(_config);
    unawaited(service.switchKeyboard());
  }

  void _sendTmuxPrefixCommand(String key) {
    // Ctrl-B (prefix) + key controls tmux tabs/windows & sessions cleanly
    _sendRawText('\x02$key');
  }

  void _executeMappedAction(String action) {
    switch (action) {
      case 'terminal_settings':
      case 'termux_settings':
        openTerminalSettings();
        return;
      case 'app_settings':
        widget.onOpenAppSettings?.call();
        return;
      case 'command_palette':
        _openCommandPalette();
        return;
      case 'new_session':
        _sendTmuxPrefixCommand('c');
        return;
      case 'next_session':
        _sendTmuxPrefixCommand('n');
        return;
      case 'prev_session':
        _sendTmuxPrefixCommand('p');
        return;
      case 'tmux_scratchpad':
        _sendTmuxPrefixCommand('f');
        return;
      case 'copy_mode':
        _sendTmuxPrefixCommand('[');
        return;
      case 'paste':
        unawaited(_pasteClipboard());
        return;
      case 'copy_buffer':
        unawaited(_copyTerminalBuffer());
        return;
      case 'switch_backward':
        setState(() {
          _layer = switch (_layer) {
            UnexpectedKeyboardLayer.qwerty => UnexpectedKeyboardLayer.numeric,
            UnexpectedKeyboardLayer.numeric => UnexpectedKeyboardLayer.qwerty,
            UnexpectedKeyboardLayer.greekMath => UnexpectedKeyboardLayer.qwerty,
          };
        });
        return;
      case 'hide_keyboard':
        setState(() => _keyboardVisible = !_keyboardVisible);
        return;
      case 'clear_screen':
        _sendRawText('\x0c');
        return;
      case 'tab':
        _sendRawText('\t');
        return;
      case 'esc':
        _sendRawText('\x1b');
        return;
      case 'ctrl_c':
        _sendRawText('\x03');
        return;
      case 'voice_typing':
        unawaited(openVoiceTyping());
        return;
      case 'prompt_box':
        unawaited(openPromptBox());
        return;
      case 'font_preset':
        cycleFontPreset();
        return;
    }
  }

  /// Opens the prompt box for the current tab and sends its text into the pane.
  Future<void> openPromptBox() async {
    final session = _currentSession;
    final result = await showCoveyPromptBox(
      context,
      widget.core,
      _config,
      draft: session.promptDraft,
      onDraft: (value) => session.promptDraft = value,
      onLanguage: _voiceLanguageChanged,
    );
    if (result == null || !mounted) return;
    session.promptDraft = '';
    await _sendPrompt(result.text, submit: result.run, session: session);
    if (!mounted) return;
    WidgetsBinding.instance.addPostFrameCallback((_) => _ensureTerminalFocus());
  }

  /// Opens the dictation panel and types its text into the current session.
  Future<void> openVoiceTyping() async {
    final result = await showCoveyVoiceTyping(
      context,
      widget.core,
      _config,
      onLanguage: _voiceLanguageChanged,
    );
    if (result == null || !mounted) return;
    _sendRawText(result.run ? '${result.text}\r' : result.text);
    WidgetsBinding.instance.addPostFrameCallback((_) => _ensureTerminalFocus());
  }

  /// Moves to the next larger preset, wrapping to the smallest.
  void cycleFontPreset() {
    final presets = _config.fontPresets;
    final current = _config.fontSize;
    final next = presets.firstWhere(
      (p) => p > current + 0.01,
      orElse: () => presets.first,
    );
    _applyFontSize(next);
  }

  Future<void> chooseFontPreset() async {
    final chosen = await showDialog<double>(
      context: context,
      builder: (ctx) => SimpleDialog(
        title: const Text('Terminal font size'),
        children: [
          for (final p in _config.fontPresets)
            SimpleDialogOption(
              key: ValueKey('font-preset-${p.toStringAsFixed(1)}'),
              onPressed: () => Navigator.pop(ctx, p),
              child: Row(
                children: [
                  Icon(
                    (p - _config.fontSize).abs() < 0.01
                        ? Icons.radio_button_checked
                        : Icons.radio_button_unchecked,
                    size: 18,
                  ),
                  const SizedBox(width: 12),
                  Text('${p.toStringAsFixed(p % 1 == 0 ? 0 : 1)} pt'),
                ],
              ),
            ),
        ],
      ),
    );
    if (chosen != null) _applyFontSize(chosen);
  }

  void _applyFontSize(double size) {
    unawaited(_saveConfig(_config.copyWith(fontSize: size)));
    ScaffoldMessenger.maybeOf(context)
      ?..hideCurrentSnackBar()
      ..showSnackBar(
        SnackBar(
          content: Text(
            'Font ${size.toStringAsFixed(size % 1 == 0 ? 0 : 1)} pt',
          ),
          duration: const Duration(milliseconds: 900),
        ),
      );
  }

  Future<void> _browserKey(String token) async {
    final browser = _workspace.browser;
    final key = switch (token) {
      'cursor_left' => 'left',
      'cursor_right' => 'right',
      _ => token,
    };
    if (key == 'paste' || (_ctrl && key.toLowerCase() == 'v')) {
      final text = (await Clipboard.getData(Clipboard.kTextPlain))?.text;
      if (browser.editing && text != null) {
        await browser.input('text', text: text);
      }
    } else if (_ctrl && const {'a', 'c', 'x'}.contains(key.toLowerCase())) {
      await browser.input('ctrl-${key.toLowerCase()}');
    } else if (key == 'space' || key.runes.length == 1) {
      await browser.input(
        'text',
        text: key == 'space'
            ? ' '
            : (_shift || _capsLock ? key.toUpperCase() : key),
      );
    } else if (const {
      'enter',
      'backspace',
      'delete',
      'left',
      'right',
      'up',
      'down',
      'tab',
    }.contains(key)) {
      await browser.input(key);
    }
    if (mounted && (_shift || _ctrl)) {
      setState(() {
        _shift = false;
        _ctrl = false;
      });
    }
  }

  void _handleUnexpectedKey(String token, {bool isRepeat = false}) {
    if (token.isEmpty || token == 'noop') return;
    if (token == kKeyRepeatEndToken) {
      if (_shift || _ctrl || _alt || _fn || _meta) {
        setState(() {
          _shift = false;
          _ctrl = false;
          _alt = false;
          _fn = false;
          _meta = false;
        });
      }
      return;
    }
    if (isRepeat) {
      _triggerKeyFeedback(token, isRepeat: true);
    }
    if (_workspace.browser.editing &&
        !const {
          'shift',
          'capslock',
          'ctrl',
          'alt',
          'fn',
          'switch_numeric',
          'switch_text',
          'switch_greekmath',
        }.contains(token)) {
      unawaited(_browserKey(token));
      return;
    }

    if (token == 'config') {
      _executeMappedAction(_config.configKeyAction);
      return;
    }
    if (token == 'tool:app.command_palette:󱎱') {
      _executeMappedAction(_config.spaceNorthAction);
      return;
    }
    if (token == 'switch_backward') {
      _executeMappedAction(_config.spaceSouthAction);
      return;
    }
    if (token == 'tool:voice.dictate:') {
      _executeMappedAction(_config.enterNorthAction);
      return;
    }
    if (token.startsWith('tool:window.previous')) {
      _sendTmuxPrefixCommand('p');
      return;
    }
    if (token.startsWith('tool:window.next')) {
      _sendTmuxPrefixCommand('n');
      return;
    }
    if (token.startsWith('tool:session.previous')) {
      _sendTmuxPrefixCommand('(');
      return;
    }
    if (token.startsWith('tool:session.next')) {
      _sendTmuxPrefixCommand(')');
      return;
    }

    switch (token) {
      case 'shift':
        final now = DateTime.now();
        final isDoubleTap =
            _lastShiftTap != null &&
            now.difference(_lastShiftTap!).inMilliseconds < 350;
        _lastShiftTap = now;
        setState(() {
          if (isDoubleTap) {
            _capsLock = true;
            _shift = false;
          } else if (_capsLock) {
            _capsLock = false;
            _shift = false;
          } else {
            _shift = !_shift;
          }
        });
        return;
      case 'capslock':
        setState(() {
          _capsLock = !_capsLock;
          _shift = false;
        });
        return;
      case 'ctrl':
        setState(() => _ctrl = !_ctrl);
        return;
      case 'alt':
        setState(() => _alt = !_alt);
        return;
      case 'fn':
        setState(() => _fn = !_fn);
        return;
      case 'meta':
      case 'superscript':
      case 'subscript':
      case 'ordinal':
      case 'arrows':
      case 'box':
        setState(() => _meta = !_meta);
        return;
      case 'switch_numeric':
        setState(() => _layer = UnexpectedKeyboardLayer.numeric);
        return;
      case 'switch_text':
        setState(() => _layer = UnexpectedKeyboardLayer.qwerty);
        return;
      case 'switch_greekmath':
        setState(() => _layer = UnexpectedKeyboardLayer.greekMath);
        return;
      case 'switch_clipboard':
        if (!_clipboardPanelOpen) unawaited(_syncSystemClipboard());
        setState(() => _clipboardPanelOpen = !_clipboardPanelOpen);
        return;
      case 'paste':
        unawaited(_pasteClipboard());
        return;
      case 'change_method':
        setState(() => _keyboardVisible = !_keyboardVisible);
        return;
      case 'compose':
        setState(() => _composePending = !_composePending);
        if (_composePending) {
          unawaited(_copyTerminalBuffer());
          setState(() => _composePending = false);
        }
        return;
    }

    var effective = token;
    if (_fn && fnKeymap.containsKey(token)) {
      effective = fnKeymap[token]!;
    }

    String? seq = _specialSequence(effective);
    if (seq == null) {
      var ch = effective;
      final upper = _shift || _capsLock;
      if (upper && ch.length == 1) {
        ch = _shiftedChar(ch);
      }
      if (_ctrl && ch.length == 1) {
        final code = ch.toUpperCase().codeUnitAt(0);
        if (code >= 64 && code <= 95) {
          seq = String.fromCharCode(code - 64);
        } else if (ch == ' ') {
          seq = '\x00';
        } else if (ch == '_') {
          seq = '\x1f';
        } else {
          seq = ch;
        }
      } else {
        seq = ch;
      }
      if (_alt || _meta) {
        seq = '\x1b$seq';
      }
    } else if ((_alt || _meta) && !seq.startsWith('\x1b')) {
      seq = '\x1b$seq';
    }

    _sendRawText(seq);

    if (!isRepeat && (_shift || _ctrl || _alt || _fn || _meta)) {
      setState(() {
        _shift = false;
        _ctrl = false;
        _alt = false;
        _fn = false;
        _meta = false;
      });
    }
  }

  String _shiftedChar(String ch) {
    const map = {
      '`': '~',
      '1': '!',
      '2': '@',
      '3': '#',
      '4': r'$',
      '5': '%',
      '6': '^',
      '7': '&',
      '8': '*',
      '9': '(',
      '0': ')',
      '-': '_',
      '=': '+',
      '[': '{',
      ']': '}',
      r'\': '|',
      ';': ':',
      "'": '"',
      ',': '<',
      '.': '>',
      '/': '?',
    };
    return map[ch] ?? ch.toUpperCase();
  }

  String? _specialSequence(String token) => switch (token) {
    'esc' => '\x1b',
    'tab' => '\t',
    'enter' || 'action' => '\r',
    'space' => ' ',
    'backspace' => '\x7f',
    'delete' => '\x1b[3~',
    'insert' => '\x1b[2~',
    'up' || 'cursor_up' => '\x1b[A',
    'down' || 'cursor_down' => '\x1b[B',
    'right' || 'cursor_right' => '\x1b[C',
    'left' || 'cursor_left' => '\x1b[D',
    'home' => '\x1b[H',
    'end' => '\x1b[F',
    'page_up' => '\x1b[5~',
    'page_down' => '\x1b[6~',
    'f1' => '\x1bOP',
    'f2' => '\x1bOQ',
    'f3' => '\x1bOR',
    'f4' => '\x1bOS',
    'f5' => '\x1b[15~',
    'f6' => '\x1b[17~',
    'f7' => '\x1b[18~',
    'f8' => '\x1b[19~',
    'f9' => '\x1b[20~',
    'f10' => '\x1b[21~',
    'f11' => '\x1b[23~',
    'f12' => '\x1b[24~',
    '^C' => '\x03',
    '^D' => '\x04',
    '^Z' => '\x1a',
    '^L' => '\x0c',
    _ => null,
  };

  // Exact <modmap> from termux_launcher_qwerty.xml + KeyModifier.java apply_fn_*
  static const Map<String, String> fnKeymap = {
    'q': 'f1',
    'w': 'f2',
    'e': 'f3',
    'r': 'f4',
    't': 'f5',
    'y': 'f6',
    'u': 'f7',
    'i': 'f8',
    'o': 'f9',
    'p': 'f10',
    'a': 'esc',
    's': 'tab',
    'd': 'home',
    'f': 'up',
    'g': 'end',
    'h': 'page_up',
    'j': 'left',
    'k': 'down',
    'l': 'right',
    'z': 'f11',
    'x': 'f12',
    'c': 'insert',
    'v': 'delete',
    'b': 'page_down',
    'n': '^C',
    'm': '^D',
    // KeyModifier.apply_fn_keyevent / apply_fn_event (KeyModifier.java:274-299)
    'up': 'page_up',
    'down': 'page_down',
    'left': 'home',
    'right': 'end',
    'esc': 'insert',
    'switch_numeric': 'switch_greekmath',
  };

  void _openCommandPalette() {
    showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      builder: (ctx) {
        final actions = <(IconData, String, String, VoidCallback)>[
          if (browserAvailable)
            (
              Icons.travel_explore,
              'Browser pane',
              'Show or hide a web page above the terminal (agents can drive it over CDP)',
              () {
                Navigator.pop(ctx);
                unawaited(toggleBrowserPane());
              },
            ),
          (
            Icons.add_box_outlined,
            'New tmux tab (^B c)',
            'Create a new tmux window in this session',
            () {
              Navigator.pop(ctx);
              _sendTmuxPrefixCommand('c');
            },
          ),
          (
            Icons.swap_horiz_outlined,
            'Next tmux tab (^B n)',
            'Switch to next tmux window',
            () {
              Navigator.pop(ctx);
              _sendTmuxPrefixCommand('n');
            },
          ),
          (
            Icons.vertical_split_outlined,
            'Split pane side-by-side (^B %)',
            'Split current tmux pane horizontally',
            () {
              Navigator.pop(ctx);
              _sendTmuxPrefixCommand('%');
            },
          ),
          (
            Icons.horizontal_split_outlined,
            'Split pane top/bottom (^B ")',
            'Split current tmux pane vertically',
            () {
              Navigator.pop(ctx);
              _sendTmuxPrefixCommand('"');
            },
          ),
          (
            Icons.layers_outlined,
            'Floating scratchpad (^B f)',
            'Open persistent tmux scratch popup (~/.tmux.conf)',
            () {
              Navigator.pop(ctx);
              _sendTmuxPrefixCommand('f');
            },
          ),
          (
            Icons.highlight_alt_outlined,
            'Selection / Copy mode (^B [)',
            'Activate tmux selection with key (v select, y copy, q exit)',
            () {
              Navigator.pop(ctx);
              _sendTmuxPrefixCommand('[');
            },
          ),
          (
            Icons.content_paste_outlined,
            'Paste from clipboard',
            'Insert system clipboard into tmux',
            () {
              Navigator.pop(ctx);
              unawaited(_pasteClipboard());
            },
          ),
          (
            Icons.copy_all_outlined,
            'Copy Termux output',
            'Copy visible scrollback buffer to clipboard',
            () {
              Navigator.pop(ctx);
              unawaited(_copyTerminalBuffer());
            },
          ),
          (
            Icons.tune_outlined,
            'Termux & Keyboard Settings',
            'Font size, row height, system monitor, and key mappings',
            () {
              Navigator.pop(ctx);
              openTerminalSettings();
            },
          ),
        ];
        return SafeArea(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 12, 16, 16),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    const Icon(Icons.terminal_outlined),
                    const SizedBox(width: 10),
                    Expanded(
                      child: Text(
                        'Termux Command Palette',
                        style: Theme.of(ctx).textTheme.titleMedium,
                      ),
                    ),
                    Text(
                      _currentSession.name,
                      style: Theme.of(ctx).textTheme.bodySmall,
                    ),
                  ],
                ),
                const SizedBox(height: 8),
                for (final (icon, title, sub, tap) in actions)
                  ListTile(
                    dense: true,
                    leading: Icon(icon),
                    title: Text(title),
                    subtitle: Text(sub),
                    onTap: tap,
                  ),
              ],
            ),
          ),
        );
      },
    ).whenComplete(
      () => WidgetsBinding.instance.addPostFrameCallback(
        (_) => _ensureTerminalFocus(),
      ),
    );
  }

  void openTerminalSettings() {
    showModalBottomSheet<void>(
      context: context,
      isScrollControlled: true,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setSheetState) {
          Future<void> updateCfg(TerminalKeyboardConfig next) async {
            await _saveConfig(next);
            setSheetState(() {});
          }

          const actionLabels = <String, String>{
            'terminal_settings': 'Termux & Keyboard Settings',
            'command_palette': 'Command Palette',
            'new_session': 'New tmux Tab (^B c)',
            'next_session': 'Next tmux Tab (^B n)',
            'prev_session': 'Previous tmux Tab (^B p)',
            'tmux_scratchpad': 'Floating tmux Scratchpad (^B f)',
            'copy_mode': 'Selection / Copy Mode (^B [)',
            'paste': 'Paste Clipboard',
            'copy_buffer': 'Copy Termux Scrollback',
            'switch_backward': 'Switch Layout (QWERTY ↔ 123+)',
            'hide_keyboard': 'Hide / Show In-App Keyboard',
            'clear_screen': 'Clear Screen (^L)',
            'tab': 'Send Tab',
            'esc': 'Send Esc',
            'ctrl_c': 'Send Ctrl+C',
            'app_settings': 'Covey App Settings',
            'voice_typing': 'Voice Typing (speech to text)',
            'prompt_box': 'Prompt Box (type or dictate, then send)',
            'font_preset': 'Cycle Font Size Preset',
          };

          Widget mappingTile({
            required String title,
            required String subtitle,
            required String currentValue,
            required ValueChanged<String> onSelected,
          }) {
            return ListTile(
              dense: true,
              title: Text(title),
              subtitle: Text(
                '$subtitle · ${actionLabels[currentValue] ?? currentValue}',
              ),
              trailing: const Icon(Icons.chevron_right, size: 18),
              onTap: () async {
                final chosen = await showDialog<String>(
                  context: ctx,
                  builder: (dCtx) => SimpleDialog(
                    title: Text(title),
                    children: [
                      for (final entry in actionLabels.entries)
                        SimpleDialogOption(
                          onPressed: () => Navigator.pop(dCtx, entry.key),
                          child: Row(
                            children: [
                              Icon(
                                entry.key == currentValue
                                    ? Icons.radio_button_checked
                                    : Icons.radio_button_unchecked,
                                size: 18,
                              ),
                              const SizedBox(width: 10),
                              Expanded(child: Text(entry.value)),
                            ],
                          ),
                        ),
                    ],
                  ),
                );
                if (chosen != null) {
                  onSelected(chosen);
                }
              },
            );
          }

          return SafeArea(
            child: DraggableScrollableSheet(
              expand: false,
              initialChildSize: 0.82,
              minChildSize: 0.45,
              maxChildSize: 0.94,
              builder: (ctx, scrollController) => ListView(
                controller: scrollController,
                padding: const EdgeInsets.fromLTRB(20, 14, 20, 24),
                children: [
                  Row(
                    children: [
                      const Icon(Icons.tune_outlined),
                      const SizedBox(width: 10),
                      Expanded(
                        child: Text(
                          'Termux & Keyboard Settings',
                          style: Theme.of(ctx).textTheme.titleLarge,
                        ),
                      ),
                      if (widget.onOpenAppSettings != null)
                        TextButton.icon(
                          onPressed: () {
                            Navigator.pop(ctx);
                            widget.onOpenAppSettings!.call();
                          },
                          icon: const Icon(Icons.settings_outlined, size: 16),
                          label: const Text('App Settings'),
                        ),
                    ],
                  ),
                  const SizedBox(height: 12),
                  Text(
                    'tmux Tabs & Workspace',
                    style: Theme.of(ctx).textTheme.titleSmall,
                  ),
                  const SizedBox(height: 8),
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      ActionChip(
                        avatar: const Icon(Icons.add, size: 16),
                        label: const Text('New tab (^B c)'),
                        onPressed: () {
                          Navigator.pop(ctx);
                          _sendTmuxPrefixCommand('c');
                        },
                      ),
                      ActionChip(
                        avatar: const Icon(Icons.chevron_left, size: 16),
                        label: const Text('Prev tab (^B p)'),
                        onPressed: () {
                          Navigator.pop(ctx);
                          _sendTmuxPrefixCommand('p');
                        },
                      ),
                      ActionChip(
                        avatar: const Icon(Icons.chevron_right, size: 16),
                        label: const Text('Next tab (^B n)'),
                        onPressed: () {
                          Navigator.pop(ctx);
                          _sendTmuxPrefixCommand('n');
                        },
                      ),
                      ActionChip(
                        avatar: const Icon(Icons.layers_outlined, size: 16),
                        label: const Text('Scratchpad (^B f)'),
                        onPressed: () {
                          Navigator.pop(ctx);
                          _sendTmuxPrefixCommand('f');
                        },
                      ),
                      ActionChip(
                        avatar: const Icon(Icons.refresh, size: 16),
                        label: const Text('Reattach tmux'),
                        onPressed: () {
                          unawaited(_startSessionProcess(_currentSession));
                        },
                      ),
                    ],
                  ),
                  const Divider(height: 28),
                  Text(
                    'Top Bar System Monitor',
                    style: Theme.of(ctx).textTheme.titleSmall,
                  ),
                  const SizedBox(height: 4),
                  Text(
                    Platform.isLinux
                        ? 'This computer — CPU and RAM from /proc; no GPU monitor'
                        : _workspace.stats.rooted
                        ? 'Root active — CPU, RAM & GPU monitors available'
                        : (_workspace.stats.shizuku
                              ? 'Shizuku active — CPU & RAM available${_workspace.stats.gpuAvailable ? ', GPU available' : ' (GPU restricted to Root on this kernel)'}'
                              : 'Standard mode — RAM works via Binder; CPU & GPU disabled until Root or Shizuku is enabled in Settings'),
                    style: Theme.of(ctx).textTheme.bodySmall,
                  ),
                  SwitchListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Show CPU usage'),
                    subtitle: Text(
                      _workspace.stats.cpuAvailable
                          ? Platform.isLinux
                                ? 'Active (/proc/stat)'
                                : 'Active via ${_workspace.stats.cpuSource == 'shizuku' ? 'Shizuku' : 'Root'} (/proc/stat)'
                          : 'Disabled — enable Root or Shizuku in Global Settings',
                    ),
                    value:
                        _config.showCpuUsage && _workspace.stats.cpuAvailable,
                    onChanged: _workspace.stats.cpuAvailable
                        ? (v) => updateCfg(_config.copyWith(showCpuUsage: v))
                        : null,
                  ),
                  SwitchListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Show RAM usage'),
                    subtitle: Text(
                      Platform.isLinux ? 'From /proc/meminfo' : 'Available in Standard, Shizuku & Root via Binder MemoryInfo',
                    ),
                    value:
                        _config.showRamUsage && _workspace.stats.ramAvailable,
                    onChanged: _workspace.stats.ramAvailable
                        ? (v) => updateCfg(_config.copyWith(showRamUsage: v))
                        : null,
                  ),
                  SwitchListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Show GPU usage'),
                    subtitle: Text(
                      _workspace.stats.gpuAvailable
                          ? 'Active via ${_workspace.stats.gpuSource == 'shizuku' ? 'Shizuku' : 'Root'}'
                          : (_workspace.stats.shizuku
                                ? 'Disabled — GPU sysfs requires Root on this kernel'
                                : 'Disabled — enable Root access in Global Settings'),
                    ),
                    value:
                        _config.showGpuUsage && _workspace.stats.gpuAvailable,
                    onChanged: _workspace.stats.gpuAvailable
                        ? (v) => updateCfg(_config.copyWith(showGpuUsage: v))
                        : null,
                  ),
                  if (Platform.isAndroid)
                    ListTile(
                      key: const ValueKey('terminal-status-band'),
                      dense: true,
                      contentPadding: EdgeInsets.zero,
                      title: const Text('Meters and tmux buttons'),
                      subtitle: const Text(
                        'Auto uses the space beside the gesture bar, or a slim strip above the terminal when the phone has none',
                      ),
                      trailing: DropdownButton<String>(
                        value: _config.statusBand,
                        underline: const SizedBox.shrink(),
                        items: const [
                          DropdownMenuItem(value: 'auto', child: Text('Auto')),
                          DropdownMenuItem(
                            value: 'bottom',
                            child: Text('Below keyboard'),
                          ),
                          DropdownMenuItem(
                            value: 'top',
                            child: Text('Above terminal'),
                          ),
                          DropdownMenuItem(value: 'off', child: Text('Off')),
                        ],
                        onChanged: (v) {
                          if (v != null) {
                            updateCfg(_config.copyWith(statusBand: v));
                          }
                        },
                      ),
                    ),
                  ListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Monitor update interval'),
                    subtitle: Text(
                      'Poll frequency (${(_config.statsIntervalMs / 1000).toStringAsFixed(_config.statsIntervalMs % 1000 == 0 ? 0 : 1)}s) via single persistent shell & Binder API',
                    ),
                    trailing: DropdownButton<int>(
                      value:
                          const {
                            500,
                            1000,
                            2000,
                            3000,
                            5000,
                            10000,
                          }.contains(_config.statsIntervalMs)
                          ? _config.statsIntervalMs
                          : 2000,
                      items: const [
                        DropdownMenuItem(value: 500, child: Text('0.5s')),
                        DropdownMenuItem(value: 1000, child: Text('1s')),
                        DropdownMenuItem(value: 2000, child: Text('2s')),
                        DropdownMenuItem(value: 3000, child: Text('3s')),
                        DropdownMenuItem(value: 5000, child: Text('5s')),
                        DropdownMenuItem(value: 10000, child: Text('10s')),
                      ],
                      onChanged: (v) {
                        if (v == null) return;
                        updateCfg(_config.copyWith(statsIntervalMs: v));
                      },
                    ),
                  ),
                  const Divider(height: 28),
                  Text(
                    'Termux Display & Shell',
                    style: Theme.of(ctx).textTheme.titleSmall,
                  ),
                  const SizedBox(height: 8),
                  Row(
                    children: [
                      const Expanded(child: Text('Termux font size')),
                      IconButton(
                        visualDensity: VisualDensity.compact,
                        icon: const Icon(Icons.remove),
                        onPressed: () => updateCfg(
                          _config.copyWith(
                            fontSize: (_config.fontSize - 0.5).clamp(8.0, 28.0),
                          ),
                        ),
                      ),
                      Text('${_config.fontSize.toStringAsFixed(1)} pt'),
                      IconButton(
                        visualDensity: VisualDensity.compact,
                        icon: const Icon(Icons.add),
                        onPressed: () => updateCfg(
                          _config.copyWith(
                            fontSize: (_config.fontSize + 0.5).clamp(8.0, 28.0),
                          ),
                        ),
                      ),
                    ],
                  ),
                  Slider(
                    value: _config.fontSize,
                    min: 8.0,
                    max: 24.0,
                    divisions: 32,
                    label: '${_config.fontSize.toStringAsFixed(1)} pt',
                    onChanged: (v) => updateCfg(_config.copyWith(fontSize: v)),
                  ),
                  ListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Default shell'),
                    subtitle: Text(_config.shell),
                    trailing: DropdownButton<String>(
                      value:
                          const {
                            'fish',
                            'bash',
                            '/system/bin/sh',
                          }.contains(_config.shell)
                          ? _config.shell
                          : 'fish',
                      items: const [
                        DropdownMenuItem(
                          value: 'fish',
                          child: Text('fish (Termux default)'),
                        ),
                        DropdownMenuItem(value: 'bash', child: Text('bash')),
                        DropdownMenuItem(
                          value: '/system/bin/sh',
                          child: Text('/system/bin/sh'),
                        ),
                      ],
                      onChanged: (v) async {
                        if (v == null) return;
                        await updateCfg(_config.copyWith(shell: v));
                        unawaited(_startSessionProcess(_currentSession));
                      },
                    ),
                  ),
                  const Divider(height: 28),
                  Text(
                    'Unexpected Keyboard Layout & Sizing',
                    style: Theme.of(ctx).textTheme.titleSmall,
                  ),
                  const SizedBox(height: 6),
                  Row(
                    children: [
                      const Expanded(child: Text('Key row height')),
                      Text('${_config.rowHeight.round()} dp'),
                    ],
                  ),
                  Slider(
                    value: _config.rowHeight,
                    min: 36.0,
                    max: 62.0,
                    divisions: 26,
                    label: '${_config.rowHeight.round()} dp',
                    onChanged: (v) => updateCfg(_config.copyWith(rowHeight: v)),
                  ),
                  Row(
                    children: [
                      const Expanded(child: Text('Corner flick threshold')),
                      Text('${_config.flickThreshold.round()} px'),
                    ],
                  ),
                  Slider(
                    value: _config.flickThreshold,
                    min: 8.0,
                    max: 26.0,
                    divisions: 18,
                    label: '${_config.flickThreshold.round()} px',
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(flickThreshold: v)),
                  ),
                  SwitchListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Show dedicated number row (1–0)'),
                    subtitle: const Text(
                      'Adds number_row.xml above QWERTY keys',
                    ),
                    value: _config.showNumberRow,
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(showNumberRow: v)),
                  ),
                  SwitchListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Show corner sub-labels'),
                    subtitle: const Text(
                      'Display NW / NE / SW / SE flick symbols on keycaps',
                    ),
                    value: _config.showSubLabels,
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(showSubLabels: v)),
                  ),
                  SwitchListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Floating key & swipe preview popup'),
                    subtitle: const Text(
                      'In-app keyboard glyph popup above pressed/swiped key',
                    ),
                    value: _config.showKeyPopup,
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(showKeyPopup: v)),
                  ),
                  SwitchListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('TouchFx press & swipe vector animation'),
                    subtitle: const Text(
                      'Keycap press scale, directional swipe vector & trail',
                    ),
                    value: _config.pressAnimation,
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(pressAnimation: v)),
                  ),
                  const Divider(height: 28),
                  Text(
                    'Haptics, Keypress Sound & Bell',
                    style: Theme.of(ctx).textTheme.titleSmall,
                  ),
                  const SizedBox(height: 6),
                  SwitchListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Haptic feedback on key & swipe'),
                    subtitle: const Text(
                      'Vibrates on key down and when crossing into a corner flick',
                    ),
                    value: _config.hapticFeedback,
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(hapticFeedback: v)),
                  ),
                  if (_config.hapticFeedback) ...[
                    Row(
                      children: [
                        const Expanded(child: Text('Vibration duration')),
                        Text('${_config.vibrateDurationMs} ms'),
                      ],
                    ),
                    Slider(
                      value: _config.vibrateDurationMs.toDouble(),
                      min: 0,
                      max: 60,
                      divisions: 30,
                      label: '${_config.vibrateDurationMs} ms',
                      onChanged: (v) {
                        final ms = v.round();
                        updateCfg(_config.copyWith(vibrateDurationMs: ms));
                      },
                      onChangeEnd: (_) => _triggerKeyFeedback('space'),
                    ),
                  ],
                  SwitchListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Keypress sound click'),
                    subtitle: const Text(
                      'Play Android system keypress sound on tap',
                    ),
                    value: _config.soundFeedback,
                    onChanged: (v) {
                      updateCfg(_config.copyWith(soundFeedback: v));
                    },
                  ),
                  ListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text(r"Bell (printf '\a')"),
                    subtitle: const Text(
                      'Audio bell.ogg and/or vibration when shell emits BEL (0x07)',
                    ),
                    trailing: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        DropdownButton<String>(
                          value:
                              const {
                                'beep_vibrate',
                                'beep',
                                'vibrate',
                                'ignore',
                              }.contains(_config.bellMode)
                              ? _config.bellMode
                              : 'beep_vibrate',
                          items: const [
                            DropdownMenuItem(
                              value: 'beep_vibrate',
                              child: Text('Beep + Vibrate'),
                            ),
                            DropdownMenuItem(
                              value: 'beep',
                              child: Text('Beep (bell.ogg)'),
                            ),
                            DropdownMenuItem(
                              value: 'vibrate',
                              child: Text('Vibrate only'),
                            ),
                            DropdownMenuItem(
                              value: 'ignore',
                              child: Text('Ignore'),
                            ),
                          ],
                          onChanged: (v) {
                            if (v == null) return;
                            updateCfg(_config.copyWith(bellMode: v));
                          },
                        ),
                        IconButton(
                          tooltip: 'Test bell',
                          icon: const Icon(
                            Icons.notifications_active_outlined,
                            size: 18,
                          ),
                          onPressed: _handleTerminalBell,
                        ),
                      ],
                    ),
                  ),
                  const Divider(height: 28),
                  SwitchListTile(
                    key: const ValueKey('terminal-use-system-keyboard'),
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Use device keyboard'),
                    subtitle: const Text(
                      'Type with your phone keyboard (Gboard, SwiftKey, …) instead of the '
                      'built-in Termux keyboard. Gestures such as Enter ↑ are built-in only; '
                      'a mic button keeps voice typing available.',
                    ),
                    value: _config.useSystemKeyboard,
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(useSystemKeyboard: v)),
                  ),
                  KeyboardDecorationTile(
                    tileKey: const ValueKey('terminal-keyboard-decoration'),
                    core: widget.core,
                    appearance: widget.appearance,
                    amoled: widget.amoledConfig,
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                  ),
                  const SizedBox(height: 12),
                  Text(
                    'Font size presets',
                    style: Theme.of(ctx).textTheme.titleSmall,
                  ),
                  ListTile(
                    key: const ValueKey('terminal-font-presets'),
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: Text(
                      _config.fontPresets
                          .map((p) => p.toStringAsFixed(p % 1 == 0 ? 0 : 1))
                          .join(' · '),
                    ),
                    subtitle: const Text(
                      'Tap Aa in the Termux bar to cycle, long-press to pick. '
                      'Also available as a key or swipe action.',
                    ),
                    trailing: const Icon(Icons.edit_outlined, size: 18),
                    onTap: () async {
                      final edited = await showDialog<String>(
                        context: ctx,
                        builder: (_) => TextPromptDialog(
                          title: 'Font size presets',
                          label: 'Sizes in pt, e.g. 11, 13.5, 17',
                          initial: _config.fontPresets
                              .map((p) => p.toStringAsFixed(p % 1 == 0 ? 0 : 1))
                              .join(', '),
                          action: 'Save',
                        ),
                      );
                      if (edited == null) return;
                      final parsed = TerminalKeyboardConfig.parseFontPresets(
                        edited,
                      );
                      if (parsed == null) {
                        if (ctx.mounted) {
                          ScaffoldMessenger.maybeOf(ctx)?.showSnackBar(
                            const SnackBar(
                              content: Text(
                                'Enter 2 to 6 sizes between 8 and 28 pt.',
                              ),
                            ),
                          );
                        }
                        return;
                      }
                      await updateCfg(_config.copyWith(fontPresets: parsed));
                    },
                  ),
                  const SizedBox(height: 12),
                  Text(
                    'Voice typing',
                    style: Theme.of(ctx).textTheme.titleSmall,
                  ),
                  RadioGroup<String>(
                    groupValue: _config.voiceEngine,
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(voiceEngine: v ?? 'system')),
                    child: const Column(
                      children: [
                        RadioListTile<String>(
                          key: ValueKey('terminal-voice-engine-system'),
                          dense: true,
                          contentPadding: EdgeInsets.zero,
                          value: 'system',
                          title: Text('Android speech service'),
                          subtitle: Text(
                            'No download. Live text while you speak; on-device when the phone has an offline language.',
                          ),
                        ),
                        RadioListTile<String>(
                          key: ValueKey('terminal-voice-engine-parakeet'),
                          dense: true,
                          contentPadding: EdgeInsets.zero,
                          value: 'parakeet',
                          title: Text('Parakeet on-device AI'),
                          subtitle: Text(
                            'NVIDIA Parakeet TDT 0.6B v3, fully offline, 25 European languages detected '
                            'automatically. Text appears after you tap Done. Needs a 586 MiB download '
                            'and about 1.2 GB of free memory while it runs.',
                          ),
                        ),
                      ],
                    ),
                  ),
                  if (_config.voiceEngine == 'parakeet')
                    const ParakeetModelTile(),
                  ListTile(
                    key: const ValueKey('terminal-voice-language'),
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Language'),
                    subtitle: Text(voiceLanguageLabel(_config.voiceLanguage)),
                    trailing: const Icon(Icons.chevron_right, size: 18),
                    onTap: () async {
                      final chosen = await showDialog<String>(
                        context: ctx,
                        builder: (dCtx) => SimpleDialog(
                          title: const Text('Voice typing language'),
                          children: [
                            for (final entry in voiceLanguages.entries)
                              SimpleDialogOption(
                                key: ValueKey('voice-language-${entry.key}'),
                                onPressed: () => Navigator.pop(dCtx, entry.key),
                                child: Text(entry.value),
                              ),
                            SimpleDialogOption(
                              onPressed: () =>
                                  Navigator.pop(dCtx, '\u0000custom'),
                              child: const Text('Other language…'),
                            ),
                          ],
                        ),
                      );
                      if (chosen == null || !ctx.mounted) return;
                      var language = chosen;
                      if (chosen == '\u0000custom') {
                        final typed = await showDialog<String>(
                          context: ctx,
                          builder: (_) => TextPromptDialog(
                            title: 'Voice typing language',
                            label: 'BCP-47 tag such as de-DE or ar-SA',
                            initial:
                                voiceLanguages.containsKey(
                                  _config.voiceLanguage,
                                )
                                ? ''
                                : _config.voiceLanguage,
                            action: 'Save',
                            allowEmpty: true,
                          ),
                        );
                        if (typed == null) return;
                        language = typed;
                      }
                      await updateCfg(
                        _config.copyWith(voiceLanguage: language),
                      );
                    },
                  ),
                  RomanVoiceSettings(
                    core: widget.core,
                    dense: true,
                    value: _config.voiceRomanEngine,
                    onChanged: (v) {
                      CoveyKeyboardService.instance.configure(
                        CoveyKeyboardService.instance.keyConfig.value.copyWith(
                          voiceRomanEngine: v,
                        ),
                      );
                      unawaited(
                        updateCfg(_config.copyWith(voiceRomanEngine: v)),
                      );
                    },
                  ),
                  SwitchListTile(
                    key: const ValueKey('terminal-voice-offline'),
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Prefer on-device recognition'),
                    subtitle: const Text(
                      'Keeps speech on the phone when an offline speech model is installed '
                      '(Android 12+). Off allows the speech service to use the network.',
                    ),
                    value: _config.voicePreferOffline,
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(voicePreferOffline: v)),
                  ),
                  SwitchListTile(
                    key: const ValueKey('terminal-voice-autorun'),
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: const Text('Make Insert & Run the main button'),
                    subtitle: const Text(
                      'Off: dictated text is inserted for review and Enter is yours to press.',
                    ),
                    value: _config.voiceAutoRun,
                    onChanged: (v) =>
                        updateCfg(_config.copyWith(voiceAutoRun: v)),
                  ),
                  const SizedBox(height: 12),
                  Text(
                    'Key & Gesture Mappings',
                    style: Theme.of(ctx).textTheme.titleSmall,
                  ),
                  const SizedBox(height: 4),
                  mappingTile(
                    title: 'Settings key (Alt ↘ gear icon)',
                    subtitle: 'Bottom-right flick on Alt key',
                    currentValue: _config.configKeyAction,
                    onSelected: (v) =>
                        updateCfg(_config.copyWith(configKeyAction: v)),
                  ),
                  mappingTile(
                    title: 'Spacebar North swipe (Space ↑)',
                    subtitle: 'Upward flick on Spacebar',
                    currentValue: _config.spaceNorthAction,
                    onSelected: (v) =>
                        updateCfg(_config.copyWith(spaceNorthAction: v)),
                  ),
                  mappingTile(
                    title: 'Spacebar South swipe (Space ↓)',
                    subtitle: 'Downward flick on Spacebar',
                    currentValue: _config.spaceSouthAction,
                    onSelected: (v) =>
                        updateCfg(_config.copyWith(spaceSouthAction: v)),
                  ),
                  mappingTile(
                    title: 'Enter North swipe (Enter ↑)',
                    subtitle: 'Upward flick on Enter key',
                    currentValue: _config.enterNorthAction,
                    onSelected: (v) =>
                        updateCfg(_config.copyWith(enterNorthAction: v)),
                  ),
                  const SizedBox(height: 12),
                  OutlinedButton.icon(
                    onPressed: () => updateCfg(const TerminalKeyboardConfig()),
                    icon: const Icon(Icons.restore_outlined),
                    label: const Text('Reset Termux & Keyboard defaults'),
                  ),
                ],
              ),
            ),
          );
        },
      ),
    ).whenComplete(
      () => WidgetsBinding.instance.addPostFrameCallback(
        (_) => _ensureTerminalFocus(),
      ),
    );
  }

  Widget _buildClipboardPanel(_TerminalVisualPalette palette) {
    return Container(
      height: _config.rowHeight * 4 + 22,
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: palette.deckColor == Colors.transparent
            ? palette.keyColor
            : palette.deckColor,
        border: Border(
          top: BorderSide(
            color: palette.borderColor,
            width: palette.borderWidth,
          ),
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(
                Icons.content_paste_outlined,
                size: 18,
                color: palette.labelColor,
              ),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  'Clipboard & Quick Actions',
                  style: TextStyle(
                    fontFamily: kTerminalFontFamily,
                    fontSize: 13,
                    fontWeight: FontWeight.w600,
                    color: palette.labelColor,
                  ),
                ),
              ),
              TextButton.icon(
                onPressed: () {
                  unawaited(_pasteClipboard());
                  setState(() => _clipboardPanelOpen = false);
                },
                icon: const Icon(Icons.paste, size: 16),
                label: const Text('Paste now'),
              ),
              TextButton.icon(
                onPressed: () {
                  unawaited(_copyTerminalBuffer());
                  setState(() => _clipboardPanelOpen = false);
                },
                icon: const Icon(Icons.copy_all_outlined, size: 16),
                label: const Text('Copy output'),
              ),
              IconButton(
                visualDensity: VisualDensity.compact,
                icon: Icon(
                  Icons.keyboard_return,
                  size: 18,
                  color: palette.labelColor,
                ),
                onPressed: () => setState(() => _clipboardPanelOpen = false),
              ),
            ],
          ),
          const SizedBox(height: 6),
          Expanded(
            child: _workspace.clipboardHistory.isEmpty
                ? Center(
                    child: Text(
                      'Tap "Paste now" to paste system clipboard, or "Copy output" to copy scrollback.',
                      style: TextStyle(
                        fontFamily: kTerminalFontFamily,
                        fontSize: 11.5,
                        color: palette.subLabelColor,
                      ),
                    ),
                  )
                : ListView.separated(
                    itemCount: _workspace.clipboardHistory.length,
                    separatorBuilder: (_, _) => const SizedBox(height: 4),
                    itemBuilder: (context, idx) {
                      final item = _workspace.clipboardHistory[idx];
                      return InkWell(
                        onTap: () {
                          // The pasted item becomes the phone's clipboard too.
                          _recordClipboard(item);
                          unawaited(
                            Clipboard.setData(ClipboardData(text: item)),
                          );
                          _currentSession.terminal.paste(item);
                          setState(() => _clipboardPanelOpen = false);
                          _ensureTerminalFocus();
                        },
                        child: Container(
                          padding: const EdgeInsets.symmetric(
                            horizontal: 10,
                            vertical: 6,
                          ),
                          decoration: BoxDecoration(
                            color: palette.actionKeyColor,
                            borderRadius: BorderRadius.circular(6),
                            border: Border.all(
                              color: palette.borderColor,
                              width: 0.8,
                            ),
                          ),
                          child: Text(
                            item.replaceAll('\n', ' ↵ '),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              fontFamily: kTerminalFontFamily,
                              fontSize: 12,
                              color: palette.labelColor,
                            ),
                          ),
                        ),
                      );
                    },
                  ),
          ),
        ],
      ),
    );
  }

  void _handleTerminalPointerDown(PointerDownEvent event) {
    _currentSession.copyWatch.pointerDown(event.kind);
    _touchPointers[event.pointer] = event.position;
    if (_touchPointers.length == 2) {
      final pts = _touchPointers.values.toList(growable: false);
      _pinchBaseDistance = (pts[0] - pts[1]).distance;
      _pinchBaseFontSize = _config.fontSize;
    } else if (_touchPointers.length > 2) {
      _pinchBaseDistance = null;
      _pinchBaseFontSize = null;
    }
  }

  void _handleTerminalPointerMove(PointerMoveEvent event) {
    if (!_touchPointers.containsKey(event.pointer)) return;
    _touchPointers[event.pointer] = event.position;
    final watch = _currentSession.copyWatch;
    if (_touchPointers.length == 1 && watch.heldTouchScrolls) {
      // The wheel goes to the pane under the finger.
      final render = _currentSession.viewKey.currentState?.renderTerminal;
      final at = render?.getCellOffset(render.globalToLocal(event.position));
      watch.heldTouchMoved(
        event.delta.dy,
        _config.fontSize * 1.18,
        at: at ?? const CellOffset(0, 0),
      );
    }
    if (_touchPointers.length == 2 &&
        _pinchBaseDistance != null &&
        _pinchBaseDistance! > 12 &&
        _pinchBaseFontSize != null) {
      final pts = _touchPointers.values.toList(growable: false);
      final currentDist = (pts[0] - pts[1]).distance;
      final scale = currentDist / _pinchBaseDistance!;
      final next = (_pinchBaseFontSize! * scale).clamp(8.0, 26.0);
      if ((next - _config.fontSize).abs() >= 0.25) {
        setState(() => _workspace.config = _config.copyWith(fontSize: next));
      }
    }
  }

  void _handleTerminalPointerEnd(PointerEvent event) {
    _touchPointers.remove(event.pointer);
    if (_touchPointers.length < 2 && _pinchBaseFontSize != null) {
      _pinchBaseDistance = null;
      _pinchBaseFontSize = null;
      unawaited(_saveConfig(_config));
    }
  }

  @override
  Widget build(BuildContext context) =>
      // Has its own key and touch feedback settings.
      CircuitHapticsOptOut(child: _buildScreen(context));

  Widget _buildScreen(BuildContext context) {
    if (_workspace.sessions.isEmpty) {
      return const SizedBox.shrink();
    }
    final palette = _TerminalVisualPalette.resolve(
      context,
      widget.appearance,
      widget.amoledConfig ??
          AmoledStyleConfig.defaults(red: widget.appearance == 'amoled-red'),
    );
    final current = _currentSession;
    final browser = _workspace.browser;
    // The browser pane belongs to local tabs; another device's tab moves it aside.
    if (browser.localSession != (current.remote == null)) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted && _workspace.sessions.isNotEmpty) {
          browser.setLocalSession(_currentSession.remote == null);
        }
      });
    }

    final coveyKeyboardShown =
        !(_clipboardPanelOpen && !browser.editing && !browser.fullscreen) &&
        (browser.editing || (_keyboardVisible && !browser.fullscreen)) &&
        !_config.useSystemKeyboard;

    final place = browser.fullscreen
        ? BandPlace.none
        : bandPlace(context, _config);
    Widget band(double height, {required bool gestureGap}) => NavBand(
      key: ValueKey('terminal-band-${place.name}'),
      height: height,
      core: widget.core,
      config: _config,
      foreground: palette.labelColor,
      muted: palette.subLabelColor,
      accent: palette.activeBorderColor,
      buttonColor: palette.keyColor.withValues(alpha: 0.55),
      gestureGap: gestureGap,
      buttons: [
        NavBandButton(
          key: const ValueKey('band-tmux-prev'),
          icon: Icons.chevron_left,
          tooltip: 'Previous tmux window',
          onTap: () => _sendTmuxPrefixCommand('p'),
        ),
        NavBandButton(
          key: const ValueKey('band-tmux-next'),
          icon: Icons.chevron_right,
          tooltip: 'Next tmux window',
          onTap: () => _sendTmuxPrefixCommand('n'),
        ),
        NavBandButton(
          key: const ValueKey('band-keyboard-switch'),
          icon: Icons.keyboard_alt_outlined,
          tooltip: _config.useSystemKeyboard
              ? 'Switch to the Covey keyboard'
              : 'Switch to the system keyboard',
          onTap: _switchKeyboard,
        ),
      ],
    );

    return Stack(
      key: _stackRootKey,
      children: [
        // One decoration frame for the window and the keyboard, so their light stays in step.
        KeyboardDecorFrame(
          terminalKeyboard: !browser.editing,
          appearance: widget.appearance,
          enabled: coveyKeyboardShown,
          windowEnabled: true,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              // No room beside the gesture bar (or chosen in Terminal settings): a slim strip
              // above the terminal windows.
              if (place == BandPlace.top)
                band(bandStripHeight, gestureGap: false),
              Expanded(
                child: TerminalBrowserSplit(
                  controller: _workspace.browser,
                  child: Listener(
                    behavior: HitTestBehavior.translucent,
                    onPointerDown: _handleTerminalPointerDown,
                    onPointerMove: _handleTerminalPointerMove,
                    onPointerUp: _handleTerminalPointerEnd,
                    onPointerCancel: _handleTerminalPointerEnd,
                    child: Padding(
                      padding: palette.terminalCardMargin,
                      child: TerminalWindowDecoration(
                        radius: palette.terminalCardRadius.topLeft.x,
                        borderColor: palette.terminalCardBorder?.top.color,
                        borderWidth: palette.borderWidth,
                        builder: (context, plainBorder) => Container(
                          // Less at the bottom: tmux's status line sits just above the border.
                          padding: const EdgeInsets.fromLTRB(6, 4, 6, 2),
                          decoration: BoxDecoration(
                            color: palette.terminalCardColor,
                            borderRadius: palette.terminalCardRadius,
                            border: plainBorder
                                ? palette.terminalCardBorder
                                : Border.all(
                                    color: Colors.transparent,
                                    width:
                                        palette.terminalCardBorder?.top.width ??
                                        0,
                                  ),
                          ),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            children: [
                              if (!current.ready &&
                                  current.setupMessage != null)
                                _buildSetupBanner(context, current),
                              if (current.stalled)
                                _buildStalledBanner(context, current),
                              Expanded(
                                child: Stack(
                                  children: [
                                    Positioned.fill(
                                      child: LayoutBuilder(
                                        builder: (context, box) => TerminalView(
                                          key: current.viewKey,
                                          current.terminal,
                                          padding: EdgeInsets.only(
                                            top: _terminalTopGap(
                                              current,
                                              box.maxHeight,
                                            ),
                                          ),
                                          controller:
                                              current.copyWatch.controller,
                                          focusNode: current.focusNode,
                                          theme: palette.terminalTheme,
                                          backgroundOpacity:
                                              palette.backgroundOpacity,
                                          textStyle: TerminalStyle(
                                            fontFamily: kTerminalFontFamily,
                                            fontFamilyFallback:
                                                kTerminalFontFallback,
                                            fontSize: _config.fontSize,
                                            height: 1.18,
                                          ),
                                          autofocus:
                                              !browser.fullscreen &&
                                              !browser.editing,
                                          hardwareKeyboardOnly:
                                              !_config.useSystemKeyboard,
                                          readOnly: false,
                                        ),
                                      ),
                                    ),
                                    Positioned(
                                      left: 4,
                                      right: 4,
                                      bottom: 4,
                                      child: IgnorePointer(
                                        child: ValueListenableBuilder<bool>(
                                          valueListenable:
                                              current.copyWatch.copyMode,
                                          builder: (context, on, _) => on
                                              ? TmuxCopyModeHint(
                                                  background: palette.keyColor
                                                      .withValues(alpha: 0.94),
                                                  foreground:
                                                      palette.labelColor,
                                                  accent:
                                                      palette.activeBorderColor,
                                                )
                                              : const SizedBox.shrink(),
                                        ),
                                      ),
                                    ),
                                  ],
                                ),
                              ),
                            ],
                          ),
                        ),
                      ),
                    ),
                  ),
                ),
              ),
              if (_clipboardPanelOpen &&
                  !browser.editing &&
                  !browser.fullscreen)
                _buildClipboardPanel(palette)
              else if (coveyKeyboardShown)
                _UnexpectedKeyboardWidget(
                  palette: palette,
                  config: _config,
                  shift: _shift,
                  capsLock: _capsLock,
                  ctrl: _ctrl,
                  alt: _alt,
                  fn: _fn,
                  meta: _meta,
                  layer: _layer,
                  onKey: _handleUnexpectedKey,
                  onFeedback: _triggerKeyFeedback,
                  stackRootKey: _stackRootKey,
                  popupController: _popupController,
                  textField: browser.editing,
                ),
              if (place == BandPlace.bottom)
                band(bottomBandHeight(context), gestureGap: true)
              else
                // Keeps the terminal clear of the gesture bar.
                SizedBox(height: navBandHeight(context)),
            ],
          ),
        ),
        if (_config.showKeyPopup)
          Positioned.fill(
            child: IgnorePointer(
              child: _KeyPopupOverlay(
                controller: _popupController,
                palette: palette,
              ),
            ),
          ),
        if (_config.useSystemKeyboard && !browser.fullscreen)
          Positioned(
            right: 12,
            bottom:
                12 +
                (place == BandPlace.bottom
                    ? bottomBandHeight(context)
                    : navBandHeight(context)),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [
                FloatingActionButton.small(
                  key: const ValueKey('terminal-system-voice'),
                  heroTag: 'terminal-system-voice',
                  tooltip: 'Voice typing',
                  backgroundColor: palette.activeKeyColor,
                  foregroundColor: palette.activeLabelColor,
                  onPressed: () => unawaited(openVoiceTyping()),
                  child: const Icon(Icons.mic_none),
                ),
                // The band beside the gesture bar has the switch; without it, here.
                if (place == BandPlace.none) ...[
                  const SizedBox(height: 8),
                  FloatingActionButton.small(
                    key: const ValueKey('terminal-covey-keyboard'),
                    heroTag: 'terminal-covey-keyboard',
                    tooltip: 'Switch to the Covey keyboard',
                    backgroundColor: palette.activeKeyColor,
                    foregroundColor: palette.activeLabelColor,
                    onPressed: _switchKeyboard,
                    child: const Icon(Icons.swap_horiz),
                  ),
                ],
                const SizedBox(height: 8),
                FloatingActionButton.small(
                  key: const ValueKey('terminal-system-keyboard'),
                  heroTag: 'terminal-system-keyboard',
                  tooltip: 'Show keyboard',
                  backgroundColor: palette.activeKeyColor,
                  foregroundColor: palette.activeLabelColor,
                  onPressed: () {
                    _currentSession.focusNode.requestFocus();
                    _currentSession.viewKey.currentState?.requestKeyboard();
                  },
                  child: const Icon(Icons.keyboard_alt_outlined),
                ),
              ],
            ),
          )
        else if (!_keyboardVisible)
          Positioned(
            right: 12,
            bottom:
                12 +
                (place == BandPlace.bottom
                    ? bottomBandHeight(context)
                    : navBandHeight(context)),
            child: FloatingActionButton.small(
              tooltip: 'Show Unexpected Keyboard',
              backgroundColor: palette.activeKeyColor,
              foregroundColor: palette.activeLabelColor,
              onPressed: () => setState(() => _keyboardVisible = true),
              child: const Icon(Icons.keyboard_alt_outlined),
            ),
          ),
      ],
    );
  }
}

/// What the prompt box writes to the pane: control characters other than
/// newline and tab removed (they could end a bracketed paste early or change
/// terminal state), wrapped in bracketed-paste markers when the program asked for
/// them, otherwise with newlines sent as carriage returns like a typed paste.
String promptPastePayload(String text, {required bool bracketed}) {
  final clean = text
      .replaceAll('\r\n', '\n')
      .replaceAll('\r', '\n')
      .replaceAll(RegExp(r'[\x00-\x08\x0b-\x1f\x7f]'), '')
      .replaceAll(RegExp(r'\n+$'), '');
  if (clean.trim().isEmpty) return '';
  return bracketed ? '\x1b[200~$clean\x1b[201~' : clean.replaceAll('\n', '\r');
}

void triggerCoveyKeyFeedback(
  CoreBridge? core,
  TerminalKeyboardConfig config,
  String token, {
  bool isSwipeSlot = false,
  bool isRepeat = false,
}) {
  if (isRepeat) {
    if (config.hapticFeedback) {
      HapticFeedback.selectionClick();
    }
    return;
  }
  if (!config.hapticFeedback && !config.soundFeedback) return;
  if (core is LocalCore && Platform.isAndroid) {
    unawaited(
      LocalCore.channel
          .invokeMethod<void>('terminalKeyFeedback', {
            'key': token,
            'haptic': config.hapticFeedback,
            'sound': config.soundFeedback,
            'is_swipe_slot': isSwipeSlot,
            'duration_ms': config.vibrateDurationMs,
          })
          .catchError((_) {}),
    );
    return;
  }
  if (config.hapticFeedback) {
    if (isSwipeSlot) {
      HapticFeedback.selectionClick();
    } else {
      HapticFeedback.lightImpact();
    }
  }
  if (config.soundFeedback && !isSwipeSlot) {
    SystemSound.play(SystemSoundType.click);
  }
}

/// The terminal’s keycaps, layout and flick handling for an editable text field.
/// Sent once when a held, repeating key is released: latched modifiers clear without another
/// keystroke.
const String kKeyRepeatEndToken = 'repeat_end';

class UnexpectedTextKeyboard extends StatefulWidget {
  const UnexpectedTextKeyboard({
    super.key,
    required this.config,
    required this.appearance,
    required this.amoled,
    required this.layer,
    required this.shift,
    required this.capsLock,
    required this.ctrl,
    required this.fn,
    required this.onKey,
    required this.onFeedback,
    this.previewDecor,
    this.core,
    this.bandButtons = const [],
  });

  final TerminalKeyboardConfig config;
  final String appearance;
  final AmoledStyleConfig amoled;
  final UnexpectedKeyboardLayer layer;
  final bool shift, capsLock, ctrl, fn;
  final KeyboardDecor? previewDecor;

  /// With [bandButtons], the gesture-navigation strip below the keys shows this device's
  /// meters and the buttons (the keyboard switch).
  final CoreBridge? core;
  final List<NavBandButton> bandButtons;
  final void Function(String token, {bool isRepeat}) onKey;
  final void Function(String token, {bool isSwipeSlot, bool isRepeat})
  onFeedback;

  @override
  State<UnexpectedTextKeyboard> createState() => _UnexpectedTextKeyboardState();
}

class _UnexpectedTextKeyboardState extends State<UnexpectedTextKeyboard> {
  final _stack = GlobalKey();
  final _popup = _KeyPopupOverlayController();

  @override
  void dispose() {
    _popup.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final palette = _TerminalVisualPalette.resolve(
      context,
      widget.appearance,
      widget.amoled,
    );
    final bottom = MediaQuery.viewPaddingOf(context).bottom;
    // Chats have no strip above their content, so the band shows only below the keys.
    final band =
        widget.bandButtons.isNotEmpty &&
        bandPlace(context, widget.config) == BandPlace.bottom;
    return Material(
      color: palette.deckColor,
      child: Padding(
        padding: EdgeInsets.only(bottom: band ? 0 : bottom),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            _keys(palette),
            if (band)
              NavBand(
                height: bottomBandHeight(context),
                core: widget.core,
                config: widget.config,
                foreground: palette.labelColor,
                muted: palette.subLabelColor,
                accent: palette.activeBorderColor,
                buttonColor: palette.keyColor.withValues(alpha: 0.55),
                buttons: widget.bandButtons,
              ),
          ],
        ),
      ),
    );
  }

  Widget _keys(_TerminalVisualPalette palette) => Stack(
    key: _stack,
    clipBehavior: Clip.none,
    children: [
      KeyboardDecorFrame(
        appearance: widget.appearance,
        decor: widget.previewDecor,
        child: _UnexpectedKeyboardWidget(
          palette: palette,
          config: widget.config,
          shift: widget.shift,
          capsLock: widget.capsLock,
          ctrl: widget.ctrl,
          alt: false,
          fn: widget.fn,
          meta: false,
          layer: widget.layer,
          onKey: widget.onKey,
          onFeedback: widget.onFeedback,
          stackRootKey: _stack,
          popupController: _popup,
          textField: true,
        ),
      ),
      if (widget.config.showKeyPopup)
        Positioned.fill(
          child: IgnorePointer(
            child: _KeyPopupOverlay(controller: _popup, palette: palette),
          ),
        ),
    ],
  );
}

class _UnexpectedKeySpec {
  const _UnexpectedKeySpec({
    required this.c,
    this.nw,
    this.ne,
    this.sw,
    this.se,
    this.n,
    this.s,
    this.w,
    this.e,
    this.flex = 100,
    this.isAction = false,
    this.isSpaceBar = false,
  }) : isSpacer = false;

  const _UnexpectedKeySpec.spacer(this.flex)
    : c = '',
      nw = null,
      ne = null,
      sw = null,
      se = null,
      n = null,
      s = null,
      w = null,
      e = null,
      isAction = false,
      isSpaceBar = false,
      isSpacer = true;

  final String c;
  final String? nw;
  final String? ne;
  final String? sw;
  final String? se;
  final String? n;
  final String? s;
  final String? w;
  final String? e;
  final int flex;
  final bool isAction;
  final bool isSpaceBar;
  final bool isSpacer;
}

class _UnexpectedKeyboardWidget extends StatelessWidget {
  const _UnexpectedKeyboardWidget({
    required this.palette,
    required this.config,
    required this.shift,
    required this.capsLock,
    required this.ctrl,
    required this.alt,
    required this.fn,
    required this.meta,
    required this.layer,
    required this.onKey,
    required this.onFeedback,
    required this.stackRootKey,
    required this.popupController,
    this.textField = false,
  });

  final _TerminalVisualPalette palette;
  final TerminalKeyboardConfig config;
  final bool shift;
  final bool capsLock;
  final bool ctrl;
  final bool alt;
  final bool fn;
  final bool meta;
  final UnexpectedKeyboardLayer layer;
  final void Function(String token, {bool isRepeat}) onKey;
  final void Function(String token, {bool isSwipeSlot, bool isRepeat})
  onFeedback;
  final GlobalKey stackRootKey;
  final _KeyPopupOverlayController popupController;

  final bool textField;

  // Text fields share the same deck and directional slots. The slots for
  // terminal windows and sessions carry text-editing commands here.
  static _UnexpectedKeySpec _textKey(_UnexpectedKeySpec key) => switch (key.c) {
    'ctrl' => _UnexpectedKeySpec(
      c: key.c,
      ne: 'paste',
      se: key.se,
      flex: key.flex,
      isAction: true,
    ),
    'alt' => _UnexpectedKeySpec(
      c: 'switch_numeric',
      nw: 'fn',
      ne: 'change_method',
      flex: key.flex,
      isAction: true,
    ),
    'space' when key.n != null => _UnexpectedKeySpec(
      c: key.c,
      w: key.w,
      e: key.e,
      n: 'paste',
      nw: 'select_all',
      ne: 'copy',
      sw: 'cut',
      se: 'switch_greekmath',
      flex: key.flex,
      isAction: true,
      isSpaceBar: true,
    ),
    _ => key,
  };

  // Optional number_row.xml from termux-launcher/inapp-keyboard
  static const List<_UnexpectedKeySpec> _numberRow = [
    _UnexpectedKeySpec(c: '1', se: '!', isAction: true),
    _UnexpectedKeySpec(c: '2', se: '@', isAction: true),
    _UnexpectedKeySpec(c: '3', se: '#', isAction: true),
    _UnexpectedKeySpec(c: '4', se: r'$', isAction: true),
    _UnexpectedKeySpec(c: '5', se: '%', isAction: true),
    _UnexpectedKeySpec(c: '6', sw: '^', isAction: true),
    _UnexpectedKeySpec(c: '7', sw: '&', isAction: true),
    _UnexpectedKeySpec(c: '8', sw: '*', isAction: true),
    _UnexpectedKeySpec(c: '9', sw: '(', isAction: true),
    _UnexpectedKeySpec(c: '0', sw: ')', isAction: true),
  ];

  // Exact 1:1 layout from termux-launcher's inapp-keyboard/src/main/res/xml/termux_launcher_qwerty.xml
  static const List<List<_UnexpectedKeySpec>> _qwertyRows = [
    [
      _UnexpectedKeySpec(c: 'q', ne: '1', se: 'esc'),
      _UnexpectedKeySpec(c: 'w', nw: '~', ne: '2', sw: '@'),
      _UnexpectedKeySpec(c: 'e', nw: '!', ne: '3', sw: '#', se: '€'),
      _UnexpectedKeySpec(c: 'r', ne: '4', sw: r'$'),
      _UnexpectedKeySpec(c: 't', ne: '5', sw: '%'),
      _UnexpectedKeySpec(c: 'y', ne: '6', sw: '^'),
      _UnexpectedKeySpec(c: 'u', ne: '7', sw: '&'),
      _UnexpectedKeySpec(c: 'i', ne: '8', sw: '*'),
      _UnexpectedKeySpec(c: 'o', ne: '9', sw: '(', se: ')'),
      _UnexpectedKeySpec(c: 'p', ne: '0'),
    ],
    [
      _UnexpectedKeySpec.spacer(50),
      _UnexpectedKeySpec(c: 'a', nw: 'tab', ne: '`'),
      _UnexpectedKeySpec(c: 's', ne: '§', sw: 'ß'),
      _UnexpectedKeySpec(c: 'd'),
      _UnexpectedKeySpec(c: 'f'),
      _UnexpectedKeySpec(c: 'g', ne: '-', sw: '_'),
      _UnexpectedKeySpec(c: 'h', ne: '=', sw: '+'),
      _UnexpectedKeySpec(c: 'j', sw: '{', se: '}'),
      _UnexpectedKeySpec(c: 'k', sw: '[', se: ']'),
      _UnexpectedKeySpec(c: 'l', ne: '|', sw: r'\'),
      _UnexpectedKeySpec.spacer(50),
    ],
    [
      _UnexpectedKeySpec(c: 'shift', ne: 'capslock', flex: 150, isAction: true),
      _UnexpectedKeySpec(c: 'z'),
      _UnexpectedKeySpec(c: 'x', ne: '†'),
      _UnexpectedKeySpec(c: 'c', ne: '<', sw: '.'),
      _UnexpectedKeySpec(c: 'v', ne: '>', sw: ','),
      _UnexpectedKeySpec(c: 'b', ne: '?', sw: '/'),
      _UnexpectedKeySpec(c: 'n', ne: ':', sw: ';'),
      _UnexpectedKeySpec(c: 'm', ne: '"', sw: "'"),
      _UnexpectedKeySpec(
        c: 'backspace',
        ne: 'delete',
        flex: 150,
        isAction: true,
      ),
    ],
    [
      _UnexpectedKeySpec(
        c: 'ctrl',
        ne: 'switch_clipboard',
        sw: 'meta',
        se: 'switch_numeric',
        flex: 170,
        isAction: true,
      ),
      _UnexpectedKeySpec(
        c: 'alt',
        nw: 'fn',
        ne: 'change_method',
        se: 'config',
        flex: 130,
        isAction: true,
      ),
      _UnexpectedKeySpec(
        c: 'space',
        w: 'cursor_left',
        e: 'cursor_right',
        s: 'switch_backward',
        n: 'tool:app.command_palette:󱎱',
        nw: 'tool:window.previous:󰜳',
        ne: 'tool:window.next:󰜶',
        sw: 'tool:session.previous:󰜹',
        se: 'tool:session.next:󰜰',
        flex: 400,
        isAction: true,
        isSpaceBar: true,
      ),
      _UnexpectedKeySpec(
        c: 'compose',
        nw: 'home',
        ne: 'page_up',
        sw: 'page_down',
        se: 'end',
        w: 'left',
        e: 'right',
        n: 'up',
        s: 'down',
        flex: 130,
        isAction: true,
      ),
      _UnexpectedKeySpec(
        c: 'enter',
        n: 'tool:voice.dictate:',
        flex: 170,
        isAction: true,
      ),
    ],
  ];

  // Exact 1:1 layout from termux-launcher's inapp-keyboard/src/main/res/xml/numeric.xml
  static const List<List<_UnexpectedKeySpec>> _numericRows = [
    [
      _UnexpectedKeySpec(c: 'esc', ne: '~', se: '!', flex: 75, isAction: true),
      _UnexpectedKeySpec(c: '(', ne: '[', se: '{', flex: 75, isAction: true),
      _UnexpectedKeySpec(c: '7', nw: '<', ne: '>', flex: 100),
      _UnexpectedKeySpec(c: '8', ne: '∞', flex: 100),
      _UnexpectedKeySpec(c: '9', ne: 'π', flex: 100),
      _UnexpectedKeySpec(
        c: '*',
        nw: '√',
        ne: '×',
        sw: '#',
        flex: 75,
        isAction: true,
      ),
      _UnexpectedKeySpec(c: '/', nw: '%', sw: '÷', flex: 75, isAction: true),
    ],
    [
      _UnexpectedKeySpec(c: 'tab', ne: '|', se: r'\', flex: 75, isAction: true),
      _UnexpectedKeySpec(c: ')', ne: ']', se: '}', flex: 75, isAction: true),
      _UnexpectedKeySpec(c: '4', nw: 'box', sw: 'arrows', flex: 100),
      _UnexpectedKeySpec(
        c: '5',
        n: 'up',
        e: 'right',
        w: 'left',
        s: 'down',
        flex: 100,
      ),
      _UnexpectedKeySpec(c: '6', flex: 100),
      _UnexpectedKeySpec(c: '+', nw: 'Σ', ne: r'$', flex: 75, isAction: true),
      _UnexpectedKeySpec(c: '-', nw: '^', flex: 75, isAction: true),
    ],
    [
      _UnexpectedKeySpec(c: 'switch_greekmath', flex: 75, isAction: true),
      _UnexpectedKeySpec(
        c: 'shift',
        ne: 'fn',
        se: 'alt',
        flex: 75,
        isAction: true,
      ),
      _UnexpectedKeySpec(
        c: '1',
        nw: 'superscript',
        ne: 'ordinal',
        sw: 'subscript',
        flex: 100,
      ),
      _UnexpectedKeySpec(c: '2', flex: 100),
      _UnexpectedKeySpec(c: '3', flex: 100),
      _UnexpectedKeySpec(
        c: 'backspace',
        ne: 'delete',
        flex: 150,
        isAction: true,
      ),
    ],
    [
      _UnexpectedKeySpec(
        c: 'switch_text',
        ne: 'ctrl',
        flex: 150,
        isAction: true,
      ),
      _UnexpectedKeySpec(c: '0', flex: 150),
      _UnexpectedKeySpec(
        c: '.',
        nw: ':',
        ne: ',',
        sw: ';',
        flex: 75,
        isAction: true,
      ),
      _UnexpectedKeySpec(
        c: 'action',
        nw: '"',
        ne: "'",
        sw: 'compose',
        se: '_',
        flex: 75,
        isAction: true,
      ),
      _UnexpectedKeySpec(
        c: 'enter',
        nw: '±',
        sw: '=',
        flex: 150,
        isAction: true,
      ),
    ],
  ];

  // Exact 1:1 layout from termux-launcher's inapp-keyboard/src/main/res/xml/greekmath.xml
  static const List<List<_UnexpectedKeySpec>> _greekMathRows = [
    [
      _UnexpectedKeySpec(c: 'θ', ne: '^'),
      _UnexpectedKeySpec(c: 'ω', nw: '⌊', ne: '∨', sw: '↔', se: '⊂'),
      _UnexpectedKeySpec(c: 'ε', nw: '⌋', ne: '∧', sw: '↑', se: '⊃'),
      _UnexpectedKeySpec(c: 'ρ', nw: '⌈', ne: '⊥', sw: '↕', se: '∀'),
      _UnexpectedKeySpec(c: 'τ', nw: '⌉', ne: '∡', se: '⊷'),
      _UnexpectedKeySpec(c: 'ψ', nw: '∥', ne: '⊢', sw: '≪', se: '7'),
      _UnexpectedKeySpec(c: 'υ', nw: '⌀', ne: '⟨', sw: '≡', se: '8'),
      _UnexpectedKeySpec(c: 'ι', nw: '∞', ne: '⟩', sw: '≫', se: '9'),
      _UnexpectedKeySpec(c: 'ο', nw: '∝', sw: '□'),
      _UnexpectedKeySpec(c: 'π', nw: '∅', sw: '∘'),
    ],
    [
      _UnexpectedKeySpec(c: 'α', se: 'ℂ'),
      _UnexpectedKeySpec(c: 'σ', sw: '←', se: '∂'),
      _UnexpectedKeySpec(c: 'δ', sw: '↓', se: '∫'),
      _UnexpectedKeySpec(c: 'φ', sw: '→', se: '∃'),
      _UnexpectedKeySpec(c: 'γ', sw: '∋', se: '∈'),
      _UnexpectedKeySpec(c: 'η', nw: '⊕', se: '4'),
      _UnexpectedKeySpec(c: 'ξ', nw: '⊖', sw: 'ℕ', se: '5'),
      _UnexpectedKeySpec(c: 'κ', nw: '⊙', sw: 'ℝ', se: '6'),
      _UnexpectedKeySpec(c: 'λ', nw: '⊗'),
      _UnexpectedKeySpec(c: 'ϡ', nw: '⌀'),
    ],
    [
      _UnexpectedKeySpec(c: 'shift', ne: 'capslock', flex: 150, isAction: true),
      _UnexpectedKeySpec(c: 'ζ', sw: '⇌', se: '√'),
      _UnexpectedKeySpec(c: 'χ', se: '∪'),
      _UnexpectedKeySpec(c: 'ϛ', se: '∩'),
      _UnexpectedKeySpec(c: 'ϟ', sw: '∇', se: 'ℵ'),
      _UnexpectedKeySpec(c: 'β', nw: '≤', sw: 'ℤ', se: '1'),
      _UnexpectedKeySpec(c: 'ν', nw: '≠', sw: 'ℚ', se: '2'),
      _UnexpectedKeySpec(c: 'μ', nw: '≥', sw: '×', se: '3'),
      _UnexpectedKeySpec(
        c: 'backspace',
        sw: 'delete',
        flex: 150,
        isAction: true,
      ),
    ],
    [
      _UnexpectedKeySpec(
        c: 'switch_text',
        ne: 'esc',
        flex: 120,
        isAction: true,
      ),
      _UnexpectedKeySpec(
        c: 'switch_numeric',
        ne: 'tab',
        flex: 120,
        isAction: true,
      ),
      _UnexpectedKeySpec(c: 'fn', flex: 120, isAction: true),
      _UnexpectedKeySpec(
        c: 'space',
        nw: 'superscript',
        sw: 'subscript',
        flex: 280,
        isAction: true,
        isSpaceBar: true,
      ),
      _UnexpectedKeySpec(c: '0', ne: '.', flex: 120, isAction: true),
      _UnexpectedKeySpec(
        c: 'compose',
        n: 'up',
        e: 'right',
        w: 'left',
        s: 'down',
        flex: 120,
        isAction: true,
      ),
      _UnexpectedKeySpec(
        c: 'enter',
        nw: '=',
        ne: 'action',
        flex: 120,
        isAction: true,
      ),
    ],
  ];

  @override
  Widget build(BuildContext context) {
    final baseRows = switch (layer) {
      UnexpectedKeyboardLayer.qwerty => _qwertyRows,
      UnexpectedKeyboardLayer.numeric => _numericRows,
      UnexpectedKeyboardLayer.greekMath => _greekMathRows,
    };
    final rows = <List<_UnexpectedKeySpec>>[
      if (config.showNumberRow && layer == UnexpectedKeyboardLayer.qwerty)
        _numberRow,
      ...baseRows,
    ];
    final rowH = config.rowHeight;
    final centers = <Offset>[];
    for (var row = 0; row < rows.length; row++) {
      final specs = rows[row];
      final width = specs.fold(0, (sum, key) => sum + key.flex);
      var left = 0;
      for (final spec in specs) {
        if (!spec.isSpacer) {
          centers.add(
            Offset((left + spec.flex / 2) / width, (row + 0.5) / rows.length),
          );
        }
        left += spec.flex;
      }
    }
    var keyIndex = 0;
    return Container(
      padding: const EdgeInsets.fromLTRB(
        _keyboardSidePadding,
        3,
        _keyboardSidePadding,
        4,
      ),
      decoration: BoxDecoration(color: palette.deckColor),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          for (var rIdx = 0; rIdx < rows.length; rIdx++)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 2),
              child: SizedBox(
                height:
                    (config.showNumberRow &&
                        layer == UnexpectedKeyboardLayer.qwerty &&
                        rIdx == 0)
                    ? rowH * 0.78
                    : (rIdx == rows.length - 1 ? rowH * 0.95 : rowH),
                child: Row(
                  children: [
                    for (final spec in rows[rIdx])
                      if (spec.isSpacer)
                        Spacer(flex: spec.flex)
                      else
                        Expanded(
                          flex: spec.flex,
                          child: Padding(
                            padding: const EdgeInsets.symmetric(
                              horizontal: _keyboardKeyGap,
                            ),
                            child: _UnexpectedKeyCap(
                              key: ValueKey('unexpected-key-${spec.c}'),
                              palette: palette,
                              config: config,
                              spec: textField ? _textKey(spec) : spec,
                              center: centers[keyIndex],
                              index: keyIndex++,
                              shift: shift || capsLock,
                              capsLock: capsLock,
                              active:
                                  (spec.c == 'shift' && (shift || capsLock)) ||
                                  (spec.c == 'ctrl' && ctrl) ||
                                  (spec.c == 'alt' && alt) ||
                                  (spec.c == 'fn' && fn) ||
                                  (spec.c == 'meta' && meta),
                              fnActive: fn,
                              onTrigger: onKey,
                              onFeedback: onFeedback,
                              stackRootKey: stackRootKey,
                              popupController: popupController,
                            ),
                          ),
                        ),
                  ],
                ),
              ),
            ),
        ],
      ),
    );
  }
}

class _RenderedSymbol {
  const _RenderedSymbol(
    this.text, {
    this.useSpecialFont = false,
    this.smaller = false,
  });
  final String text;
  final bool useSpecialFont;
  final bool smaller;
}

class _FlickResolution {
  const _FlickResolution(this.slot, this.token);
  final String slot; // 'c', 'nw', 'ne', 'sw', 'se', 'n', 's', 'w', 'e'
  final String token;
}

class _UnexpectedKeyCap extends StatefulWidget {
  const _UnexpectedKeyCap({
    super.key,
    required this.palette,
    required this.config,
    required this.spec,
    required this.center,
    required this.index,
    required this.shift,
    required this.capsLock,
    required this.active,
    required this.fnActive,
    required this.onTrigger,
    required this.onFeedback,
    required this.stackRootKey,
    required this.popupController,
  });

  final _TerminalVisualPalette palette;
  final TerminalKeyboardConfig config;
  final _UnexpectedKeySpec spec;
  final Offset center;
  final int index;
  final bool shift;
  final bool capsLock;
  final bool active;
  final bool fnActive;
  final void Function(String token, {bool isRepeat}) onTrigger;
  final void Function(String token, {bool isSwipeSlot, bool isRepeat})
  onFeedback;
  final GlobalKey stackRootKey;
  final _KeyPopupOverlayController popupController;

  @override
  State<_UnexpectedKeyCap> createState() => _UnexpectedKeyCapState();
}

class _UnexpectedKeyCapState extends State<_UnexpectedKeyCap>
    with SingleTickerProviderStateMixin {
  Offset? _panStart;
  Offset _panDelta = Offset.zero;
  double? _firstAngle;
  double? _lastAngle;
  double _angularTravel = 0.0;
  final List<Offset> _trailPoints = <Offset>[];
  String _activeSlot = 'c';
  int? _activePointerId;
  double _sliderAccumDx = 0.0;
  bool _sliderMoved = false;
  bool _pressed = false;
  Timer? _repeatDelayTimer;
  Timer? _repeatTickTimer;
  late final AnimationController _pressFxController;

  // Held keys repeat like a hardware keyboard: every character plus editing and movement keys.
  // Modifiers, layer switches, Enter, Esc, action keys and the space bar (its hold-and-slide
  // moves the cursor) never repeat.
  static const Set<String> _repeatableKeys = {
    'backspace',
    'delete',
    'up',
    'down',
    'left',
    'right',
    'tab',
    'page_up',
    'page_down',
    'cursor_left',
    'cursor_right',
  };

  /// Whether holding [token] repeats it.
  static bool isRepeatable(String token) =>
      _repeatableKeys.contains(token) || token.runes.length == 1;

  static const String repeatEndToken = kKeyRepeatEndToken;

  bool _repeated = false;

  static const Set<String> _latchableModifiers = {
    'shift',
    'ctrl',
    'alt',
    'fn',
    'meta',
  };

  // Exact Pointers.DIRECTION_TO_INDEX (Pointers.java:336-338):
  // 16 clockwise sectors starting at Top (0=N, 1..2=NE, 3..4=E, 5..6=SE, 7..8=S, 9..10=SW, 11..12=W, 13..14=NW, 15=N)
  // Slot indices: 1=nw, 2=ne, 3=sw, 4=se, 5=w, 6=e, 7=n, 8=s
  static const List<int> _directionToIndex = <int>[
    7,
    2,
    2,
    6,
    6,
    4,
    4,
    8,
    8,
    3,
    3,
    5,
    5,
    1,
    1,
    7,
  ];
  static const List<int> _sectorSearchOrder = <int>[0, -1, 1, -2, 2, -3, 3];

  @override
  void initState() {
    super.initState();
    // termux-launcher Keyboard2View: PRESS_RAMP_MS = 60L, RELEASE_FADE_MS = 150L
    _pressFxController = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 60),
      reverseDuration: const Duration(milliseconds: 150),
    );
  }

  @override
  void dispose() {
    _cancelRepeat();
    _pressFxController.dispose();
    super.dispose();
  }

  void _cancelRepeat() {
    _repeatDelayTimer?.cancel();
    _repeatDelayTimer = null;
    _repeatTickTimer?.cancel();
    _repeatTickTimer = null;
  }

  void _startRepeatIfApplicable(String token) {
    _cancelRepeat();
    _repeated = false;
    if (!isRepeatable(token)) return;
    void fire() {
      if (mounted && _pressed) {
        _repeated = true;
        widget.onTrigger(_effectiveToken(token), isRepeat: true);
      } else {
        _cancelRepeat();
      }
    }

    _repeatDelayTimer = Timer(const Duration(milliseconds: 320), () {
      fire();
      _repeatTickTimer = Timer.periodic(
        const Duration(milliseconds: 45),
        (_) => fire(),
      );
    });
  }

  String _effectiveToken(String raw) {
    if (widget.fnActive && LocalTerminalScreenState.fnKeymap.containsKey(raw)) {
      return LocalTerminalScreenState.fnKeymap[raw]!;
    }
    return raw;
  }

  (String, String?) _slotAtIndex(int slotIndex) {
    final s = widget.spec;
    return switch (slotIndex) {
      1 => ('nw', s.nw),
      2 => ('ne', s.ne),
      3 => ('sw', s.sw),
      4 => ('se', s.se),
      5 => ('w', s.w),
      6 => ('e', s.e),
      7 => ('n', s.n),
      8 => ('s', s.s),
      _ => ('c', s.c),
    };
  }

  // Exact 16-sector Pointers.onTouchMove + getNearestKeyAtDirection (Pointers.java:326-445)
  _FlickResolution _resolveFlickWithSlot(Offset delta) {
    final s = widget.spec;
    // Pointers.MODIFIER_SWIPE_SLACK = 1.75f for latchable modifiers
    final isLatchable = _latchableModifiers.contains(s.c);
    final threshold = widget.config.flickThreshold * (isLatchable ? 1.35 : 1.0);
    if (delta.distance < threshold) {
      return _FlickResolution('c', s.c);
    }

    // Pointers.java:424-427:
    // double a = Math.atan2(dy, dx) + Math.PI;
    // int direction = ((int)(a * 8 / Math.PI) + 12) % 16;
    final a = math.atan2(delta.dy, delta.dx) + math.pi;
    final direction = ((a * 8.0 / math.pi).floor() + 12) % 16;

    // Pointers.getNearestKeyAtDirection (Pointers.java:357-382):
    // Scans [0, -1, +1, -2, +2, -3, +3] (43% of the circle centered on initial swipe direction)
    for (final offset in _sectorSearchOrder) {
      final d = (direction + offset + 16) % 16;
      final slotIdx = _directionToIndex[d];
      final (slotName, token) = _slotAtIndex(slotIdx);
      if (token != null && token.isNotEmpty) {
        // Pointers.java:374: When the nearest key is a slider (cursor_left/cursor_right),
        // only select it if placed within 18% of the original swipe direction (|offset| < 2).
        final isSlider = token == 'cursor_left' || token == 'cursor_right';
        if (isSlider && offset.abs() >= 2) {
          continue;
        }
        return _FlickResolution(slotName, token);
      }
    }
    return _FlickResolution('c', s.c);
  }

  Rect? _computeKeyBoundsInStack() {
    final keyObj = context.findRenderObject();
    final stackObj = widget.stackRootKey.currentContext?.findRenderObject();
    if (keyObj is! RenderBox || stackObj is! RenderBox || !keyObj.hasSize) {
      return null;
    }
    final topLeft = keyObj.localToGlobal(Offset.zero, ancestor: stackObj);
    return topLeft & keyObj.size;
  }

  // Exact KeyValue.java symbol table from termux-launcher/inapp-keyboard
  _RenderedSymbol _renderToken(String? val, {bool applyShift = false}) {
    if (val == null || val.isEmpty) return const _RenderedSymbol('');
    if (val.startsWith('tool:')) {
      final idx = val.indexOf(':', 5);
      final sym = (idx >= 0 && idx + 1 < val.length)
          ? val.substring(idx + 1)
          : '⌘';
      return _RenderedSymbol(sym, smaller: true);
    }
    return switch (val) {
      'shift' => const _RenderedSymbol('\uE00A', useSpecialFont: true),
      'capslock' => const _RenderedSymbol('\uE012', useSpecialFont: true),
      'backspace' => const _RenderedSymbol('\uE011', useSpecialFont: true),
      'delete' => const _RenderedSymbol('\uE010', useSpecialFont: true),
      'enter' => const _RenderedSymbol('\uE00E', useSpecialFont: true),
      'tab' => const _RenderedSymbol(
        '\uE00F',
        useSpecialFont: true,
        smaller: true,
      ),
      'space' => const _RenderedSymbol(
        '\uE00D',
        useSpecialFont: true,
        smaller: true,
      ),
      'compose' => const _RenderedSymbol('\uE016', useSpecialFont: true),
      'config' => const _RenderedSymbol(
        '\uE004',
        useSpecialFont: true,
        smaller: true,
      ),
      'change_method' => const _RenderedSymbol(
        '\uE009',
        useSpecialFont: true,
        smaller: true,
      ),
      'switch_clipboard' => const _RenderedSymbol(
        '\uE017',
        useSpecialFont: true,
      ),
      'switch_forward' => const _RenderedSymbol(
        '\uE013',
        useSpecialFont: true,
        smaller: true,
      ),
      'switch_backward' => const _RenderedSymbol(
        '\uE014',
        useSpecialFont: true,
        smaller: true,
      ),
      'up' => const _RenderedSymbol('\uE005', useSpecialFont: true),
      'right' || 'cursor_right' => const _RenderedSymbol(
        '\uE006',
        useSpecialFont: true,
        smaller: true,
      ),
      'down' => const _RenderedSymbol('\uE007', useSpecialFont: true),
      'left' || 'cursor_left' => const _RenderedSymbol(
        '\uE008',
        useSpecialFont: true,
        smaller: true,
      ),
      'page_up' => const _RenderedSymbol('\uE002', useSpecialFont: true),
      'page_down' => const _RenderedSymbol('\uE003', useSpecialFont: true),
      'home' => const _RenderedSymbol(
        '\uE00B',
        useSpecialFont: true,
        smaller: true,
      ),
      'end' => const _RenderedSymbol(
        '\uE00C',
        useSpecialFont: true,
        smaller: true,
      ),
      'esc' => const _RenderedSymbol('Esc', smaller: true),
      'ctrl' => const _RenderedSymbol('Ctrl', smaller: true),
      'alt' => const _RenderedSymbol('Alt', smaller: true),
      'fn' => const _RenderedSymbol('Fn', smaller: true),
      'meta' => const _RenderedSymbol('Meta', smaller: true),
      'switch_numeric' => const _RenderedSymbol('123+', smaller: true),
      'switch_text' => const _RenderedSymbol('ABC', smaller: true),
      'switch_greekmath' => const _RenderedSymbol('πλ∇¬', smaller: true),
      'superscript' => const _RenderedSymbol('Sup', smaller: true),
      'subscript' => const _RenderedSymbol('Sub', smaller: true),
      'ordinal' => const _RenderedSymbol('Ord', smaller: true),
      'arrows' => const _RenderedSymbol('Arr', smaller: true),
      'box' => const _RenderedSymbol('Box', smaller: true),
      'insert' => const _RenderedSymbol('Ins', smaller: true),
      'action' => const _RenderedSymbol('↵', smaller: true),
      'paste' => const _RenderedSymbol('󰆒', smaller: true),
      'copy' => const _RenderedSymbol('󰆏', smaller: true),
      'cut' => const _RenderedSymbol('󰆐', smaller: true),
      'select_all' => const _RenderedSymbol('󰒆', smaller: true),
      _ => () {
        if (val.startsWith('f') &&
            val.length <= 3 &&
            int.tryParse(val.substring(1)) != null) {
          return _RenderedSymbol(val.toUpperCase(), smaller: val.length == 3);
        }
        final txt = (applyShift && val.length == 1) ? val.toUpperCase() : val;
        return _RenderedSymbol(txt, smaller: txt.length > 1);
      }(),
    };
  }

  Widget _subLabel(
    Alignment alignment,
    String slotName,
    String? rawToken,
    Color baseColor,
  ) {
    if (!widget.config.showSubLabels || rawToken == null) {
      return const SizedBox.shrink();
    }
    final token = _effectiveToken(rawToken);
    final sym = _renderToken(token);
    if (sym.text.isEmpty) return const SizedBox.shrink();
    final isTargeted = _pressed && _activeSlot == slotName;
    final color = isTargeted ? widget.palette.activeKeyColor : baseColor;
    final baseFontSize = sym.useSpecialFont ? 10.5 : (sym.smaller ? 9.0 : 10.0);
    return Align(
      alignment: alignment,
      child: AnimatedScale(
        scale: isTargeted ? 1.24 : 1.0,
        duration: const Duration(milliseconds: 55),
        child: Text(
          sym.text,
          style: TextStyle(
            fontFamily: sym.useSpecialFont
                ? 'UnexpectedKeyboard'
                : kTerminalFontFamily,
            fontSize: baseFontSize,
            fontWeight: isTargeted ? FontWeight.w700 : FontWeight.w400,
            color: color,
            height: 1.0,
            shadows: isTargeted
                ? [
                    Shadow(
                      color: widget.palette.activeKeyColor.withValues(
                        alpha: 0.65,
                      ),
                      blurRadius: 6,
                    ),
                  ]
                : null,
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final s = widget.spec;
    final p = widget.palette;
    final centerToken = _effectiveToken(s.c);
    final centerSym = _renderToken(centerToken, applyShift: widget.shift);

    final baseBgColor = widget.active
        ? p.activeKeyColor
        : s.isSpaceBar
        ? p.spaceBarColor
        : s.isAction
        ? p.actionKeyColor
        : p.keyColor;

    final labelColor = (s.c == 'shift' && widget.capsLock)
        ? p.lockedLabelColor
        : widget.active
        ? p.activeLabelColor
        : (s.isSpaceBar ? p.spaceLabelColor : p.labelColor);

    final subLabelColor = widget.active
        ? p.activeLabelColor.withValues(alpha: 0.78)
        : p.subLabelColor;

    final swiped =
        _pressed &&
        _panDelta.distance >= widget.config.flickThreshold * 0.72 &&
        _activeSlot != 'c';

    return Listener(
      behavior: HitTestBehavior.opaque,
      onPointerDown: (event) {
        if (_activePointerId != null) return;
        _panStart = event.localPosition;
        _panDelta = Offset.zero;
        _firstAngle = null;
        _lastAngle = null;
        _angularTravel = 0.0;
        _trailPoints
          ..clear()
          ..add(event.localPosition);
        _activeSlot = 'c';
        _activePointerId = event.pointer;
        _sliderAccumDx = 0.0;
        _sliderMoved = false;
        setState(() => _pressed = true);
        if (widget.config.pressAnimation) {
          _pressFxController.forward();
        }
        widget.onFeedback(centerToken, isSwipeSlot: false);
        if (widget.config.showKeyPopup) {
          final bounds = _computeKeyBoundsInStack();
          if (bounds != null) {
            widget.popupController.show(
              pointerId: event.pointer,
              keyBounds: bounds,
              symbol: centerSym,
              slot: 'c',
            );
          }
        }
        _startRepeatIfApplicable(s.c);
      },
      onPointerMove: (event) {
        if (event.pointer != _activePointerId) return;
        final start = _panStart;
        if (start == null) return;
        final delta = event.localPosition - start;
        if (delta.distance >= widget.config.flickThreshold) {
          _cancelRepeat();
        }
        // Continuous horizontal cursor slider on the spacebar
        if (s.isSpaceBar && delta.dx.abs() > delta.dy.abs() * 1.4) {
          _sliderAccumDx += event.delta.dx;
          const stepPx = 14.0;
          while (_sliderAccumDx.abs() >= stepPx) {
            _sliderMoved = true;
            if (_sliderAccumDx > 0) {
              widget.onTrigger('cursor_right', isRepeat: true);
              _sliderAccumDx -= stepPx;
            } else {
              widget.onTrigger('cursor_left', isRepeat: true);
              _sliderAccumDx += stepPx;
            }
          }
          if (_sliderMoved) return;
        }

        final resolved = _resolveFlickWithSlot(delta);
        final slotChanged = resolved.slot != _activeSlot;
        // TouchFx.update angular tracking (Keyboard2View.java:2954-2967)
        if (delta.distance >= widget.config.flickThreshold * 0.72) {
          final angle = math.atan2(delta.dy, delta.dx);
          _firstAngle ??= angle;
          if (_lastAngle != null) {
            var dAngle = angle - _lastAngle!;
            while (dAngle > math.pi) {
              dAngle -= math.pi * 2.0;
            }
            while (dAngle < -math.pi) {
              dAngle += math.pi * 2.0;
            }
            if (dAngle.abs() < 1.25) {
              _angularTravel += dAngle;
            }
          }
          _lastAngle = angle;
        }
        setState(() {
          _panDelta = delta;
          _activeSlot = resolved.slot;
          _trailPoints.add(event.localPosition);
          if (_trailPoints.length > 18) {
            _trailPoints.removeAt(0);
          }
        });
        if (slotChanged) {
          final effToken = _effectiveToken(resolved.token);
          final sym = _renderToken(
            effToken,
            applyShift: resolved.slot == 'c' && widget.shift,
          );
          widget.onFeedback(effToken, isSwipeSlot: true);
          if (widget.config.showKeyPopup && _activePointerId != null) {
            widget.popupController.target(
              pointerId: _activePointerId!,
              symbol: sym,
              slot: resolved.slot,
            );
          }
        }
      },
      onPointerCancel: (event) {
        if (event.pointer != _activePointerId) return;
        _cancelRepeat();
        _panStart = null;
        _panDelta = Offset.zero;
        _trailPoints.clear();
        _activeSlot = 'c';
        _sliderMoved = false;
        if (_activePointerId != null) {
          widget.popupController.hide(_activePointerId!);
          _activePointerId = null;
        }
        if (_pressed) setState(() => _pressed = false);
        _pressFxController.reverse();
      },
      onPointerUp: (event) {
        if (event.pointer != _activePointerId) return;
        _cancelRepeat();
        final start = _panStart;
        _panStart = null;
        final movedSlider = _sliderMoved;
        _sliderMoved = false;
        if (_activePointerId != null) {
          widget.popupController.hide(_activePointerId!);
          _activePointerId = null;
        }
        if (_pressed) {
          setState(() {
            _pressed = false;
            _panDelta = Offset.zero;
            _trailPoints.clear();
            _activeSlot = 'c';
          });
        }
        _pressFxController.reverse();
        final repeated = _repeated;
        _repeated = false;
        if (repeated) {
          // The held key already went out; only let latched modifiers clear.
          widget.onTrigger(repeatEndToken);
        } else if (start != null && !movedSlider) {
          final delta = event.localPosition - start;
          final resolved = _resolveFlickWithSlot(delta);
          widget.onTrigger(resolved.token);
        }
      },
      child: AnimatedBuilder(
        animation: _pressFxController,
        builder: (context, child) {
          final strength = widget.config.pressAnimation
              ? _pressFxController.value
              : (_pressed ? 1.0 : 0.0);
          // Keyboard2View.java:2539: float scale = (!fx.swiped && fxStrength > 0f) ? (1f - 0.035f * fxStrength) : 1f
          final scale = (!swiped && strength > 0.0)
              ? (1.0 - 0.035 * strength)
              : 1.0;
          final bgColor = Color.lerp(baseBgColor, p.pressedKeyColor, strength)!;
          final restingBorder = KeyboardDecorFrame.keyBorderColor(
            context,
            p.borderColor,
          );
          final borderColor = widget.active
              ? p.activeBorderColor
              : Color.lerp(
                  restingBorder,
                  p.activeBorderColor.withValues(alpha: 0.72),
                  swiped ? 0.85 : (strength * 0.45),
                )!;
          final keyBorderWidth = swiped
              ? (p.borderWidth + 0.35)
              : p.borderWidth;
          final suppressBaseBorder =
              KeyboardDecorFrame.suppressesBaseBorder(context) &&
              !widget.active &&
              !swiped;
          return Transform.scale(
            scale: scale,
            child: CustomPaint(
              foregroundPainter:
                  (widget.config.pressAnimation && (strength > 0 || swiped))
                  ? _TouchFxPainter(
                      strength: strength,
                      swiped: swiped,
                      panDelta: _panDelta,
                      firstAngle: _firstAngle,
                      angularTravel: _angularTravel,
                      trailPoints: List<Offset>.of(_trailPoints),
                      accentColor: p.activeKeyColor,
                      pressedColor: p.pressedKeyColor,
                    )
                  : null,
              child: KeyBorderDecoration(
                index: widget.index,
                center: widget.center,
                radius: 5,
                borderColor: borderColor,
                borderWidth: keyBorderWidth,
                child: Container(
                  decoration: BoxDecoration(
                    color: bgColor,
                    borderRadius: BorderRadius.circular(5),
                    border: Border.all(
                      color: suppressBaseBorder
                          ? Colors.transparent
                          : borderColor,
                      width: keyBorderWidth,
                    ),
                  ),
                  padding: const EdgeInsets.symmetric(
                    horizontal: 3.5,
                    vertical: 2.5,
                  ),
                  child: child,
                ),
              ),
            ),
          );
        },
        child: Stack(
          children: [
            _subLabel(Alignment.topLeft, 'nw', s.nw, subLabelColor),
            _subLabel(Alignment.topRight, 'ne', s.ne, subLabelColor),
            _subLabel(Alignment.bottomLeft, 'sw', s.sw, subLabelColor),
            _subLabel(Alignment.bottomRight, 'se', s.se, subLabelColor),
            _subLabel(Alignment.topCenter, 'n', s.n, subLabelColor),
            _subLabel(Alignment.bottomCenter, 's', s.s, subLabelColor),
            _subLabel(Alignment.centerLeft, 'w', s.w, subLabelColor),
            _subLabel(Alignment.centerRight, 'e', s.e, subLabelColor),
            Center(
              child: AnimatedOpacity(
                opacity: (_pressed && _activeSlot != 'c') ? 0.48 : 1.0,
                duration: const Duration(milliseconds: 55),
                child: Text(
                  centerSym.text,
                  style: TextStyle(
                    fontFamily: centerSym.useSpecialFont
                        ? 'UnexpectedKeyboard'
                        : kTerminalFontFamily,
                    fontSize: centerSym.useSpecialFont
                        ? 17.0
                        : (centerSym.smaller ? 12.5 : 16.0),
                    fontWeight: FontWeight.w500,
                    color: labelColor,
                    height: 1.0,
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

// 1:1 port of Keyboard2View.drawTouchFx (lines 2577-2640) + swipe trail
class _TouchFxPainter extends CustomPainter {
  const _TouchFxPainter({
    required this.strength,
    required this.swiped,
    required this.panDelta,
    required this.firstAngle,
    required this.angularTravel,
    required this.trailPoints,
    required this.accentColor,
    required this.pressedColor,
  });

  final double strength;
  final bool swiped;
  final Offset panDelta;
  final double? firstAngle;
  final double angularTravel;
  final List<Offset> trailPoints;
  final Color accentColor;
  final Color pressedColor;

  bool get _isRotating => angularTravel.abs() > 1.05 && firstAngle != null;

  @override
  void paint(Canvas canvas, Size size) {
    final rect = Offset.zero & size;
    final rrect = RRect.fromRectAndRadius(rect, const Radius.circular(5));
    canvas.save();
    canvas.clipRRect(rrect);

    if (!swiped && strength > 0) {
      // Non-swiped press highlight overlay (Keyboard2View.drawTouchFx:2583-2597)
      final fillPaint = Paint()
        ..style = PaintingStyle.fill
        ..color = Colors.white.withValues(alpha: 0.06 * strength);
      canvas.drawRRect(rrect, fillPaint);
    }

    if (swiped) {
      // Swipe trail across finger path
      if (trailPoints.length >= 2) {
        for (var i = 1; i < trailPoints.length; i++) {
          final t = i / trailPoints.length;
          final trailPaint = Paint()
            ..style = PaintingStyle.stroke
            ..strokeCap = StrokeCap.round
            ..strokeWidth = 1.6 + 2.4 * t
            ..color = accentColor.withValues(alpha: 0.14 + 0.36 * t);
          canvas.drawLine(trailPoints[i - 1], trailPoints[i], trailPaint);
        }
      }

      final cx = size.width / 2.0;
      final cy = size.height / 2.0;
      final center = Offset(cx, cy);
      final minDim = math.min(size.width, size.height);

      if (_isRotating) {
        // Circular rotation arc (Keyboard2View.drawTouchFx:2602-2619)
        final ringRadius = minDim * 0.31;
        final arcRect = Rect.fromCircle(center: center, radius: ringRadius);
        final sweep = angularTravel.clamp(-5.76, 5.76);
        final haloPaint = Paint()
          ..style = PaintingStyle.stroke
          ..strokeCap = StrokeCap.round
          ..strokeWidth = math.max(5.0, ringRadius * 0.24)
          ..color = accentColor.withValues(alpha: 0.22);
        canvas.drawArc(arcRect, firstAngle!, sweep, false, haloPaint);
        final strokePaint = Paint()
          ..style = PaintingStyle.stroke
          ..strokeCap = StrokeCap.round
          ..strokeWidth = math.max(1.8, ringRadius * 0.085)
          ..color = accentColor.withValues(alpha: 0.88);
        canvas.drawArc(arcRect, firstAngle!, sweep, false, strokePaint);
      } else {
        // Directional swipe vector line + halo + endpoint dot (Keyboard2View.drawTouchFx:2621-2639)
        final dx = panDelta.dx;
        final dy = panDelta.dy;
        final scale = math.max(
          1.0,
          math.max(
            dx.abs() / math.max(1.0, size.width * 0.40),
            dy.abs() / math.max(1.0, size.height * 0.38),
          ),
        );
        final end = Offset(cx + dx / scale, cy + dy / scale);

        final haloPaint = Paint()
          ..style = PaintingStyle.stroke
          ..strokeCap = StrokeCap.round
          ..strokeWidth = math.max(5.0, minDim * 0.17)
          ..color = accentColor.withValues(alpha: 0.24);
        canvas.drawLine(center, end, haloPaint);

        final linePaint = Paint()
          ..style = PaintingStyle.stroke
          ..strokeCap = StrokeCap.round
          ..strokeWidth = math.max(1.8, minDim * 0.05)
          ..color = accentColor.withValues(alpha: 0.90);
        canvas.drawLine(center, end, linePaint);

        final dotHaloPaint = Paint()
          ..style = PaintingStyle.fill
          ..color = accentColor.withValues(alpha: 0.28);
        canvas.drawCircle(end, math.max(4.8, minDim * 0.11), dotHaloPaint);

        final dotPaint = Paint()
          ..style = PaintingStyle.fill
          ..color = accentColor.withValues(alpha: 0.92);
        canvas.drawCircle(end, math.max(2.2, minDim * 0.058), dotPaint);
      }
    }

    canvas.restore();
  }

  @override
  bool shouldRepaint(covariant _TouchFxPainter oldDelegate) =>
      oldDelegate.strength != strength ||
      oldDelegate.swiped != swiped ||
      oldDelegate.panDelta != panDelta ||
      oldDelegate.angularTravel != angularTravel ||
      oldDelegate.trailPoints.length != trailPoints.length;
}

// 1:1 port of termux-launcher's KeyPopupOverlayView.java + KeyPopupGeometry.java
class _KeyPopupEntry {
  _KeyPopupEntry({
    required this.pointerId,
    required this.keyBounds,
    required this.symbol,
    required this.slot,
    required this.shownAt,
  }) : updatedAt = shownAt;

  final int pointerId;
  final Rect keyBounds;
  _RenderedSymbol symbol;
  _RenderedSymbol? previousSymbol;
  String slot;
  final DateTime shownAt;
  DateTime updatedAt;
  DateTime? exitStartedAt;
  Timer? dwellTimer;
}

class _KeyPopupOverlayController extends ChangeNotifier {
  final Map<int, _KeyPopupEntry> active = <int, _KeyPopupEntry>{};
  final List<_KeyPopupEntry> exiting = <_KeyPopupEntry>[];

  // KeyPopupOverlayView.MIN_VISIBLE_MS = 180L, EXIT_MS = 140L
  static const int minVisibleMs = 180;
  static const int enterMs = 130;
  static const int swapMs = 60;
  static const int exitMs = 140;

  void show({
    required int pointerId,
    required Rect keyBounds,
    required _RenderedSymbol symbol,
    required String slot,
  }) {
    final prev = active.remove(pointerId);
    prev?.dwellTimer?.cancel();
    exiting.removeWhere((e) {
      if (e.keyBounds == keyBounds) {
        e.dwellTimer?.cancel();
        return true;
      }
      return false;
    });
    active[pointerId] = _KeyPopupEntry(
      pointerId: pointerId,
      keyBounds: keyBounds,
      symbol: symbol,
      slot: slot,
      shownAt: DateTime.now(),
    );
    notifyListeners();
  }

  void target({
    required int pointerId,
    required _RenderedSymbol symbol,
    required String slot,
  }) {
    final popup = active[pointerId];
    if (popup == null) return;
    if (popup.slot == slot && popup.symbol.text == symbol.text) return;
    popup.previousSymbol = popup.symbol;
    popup.symbol = symbol;
    popup.slot = slot;
    popup.updatedAt = DateTime.now();
    notifyListeners();
  }

  void hide(int pointerId) {
    final popup = active.remove(pointerId);
    if (popup == null) return;
    exiting.add(popup);
    final elapsedMs = DateTime.now().difference(popup.shownAt).inMilliseconds;
    final remainingMs = minVisibleMs - elapsedMs;
    if (remainingMs > 0) {
      popup.dwellTimer = Timer(Duration(milliseconds: remainingMs), () {
        _startExit(popup);
      });
    } else {
      _startExit(popup);
    }
    notifyListeners();
  }

  void _startExit(_KeyPopupEntry popup) {
    popup.exitStartedAt = DateTime.now();
    notifyListeners();
    popup.dwellTimer = Timer(const Duration(milliseconds: exitMs + 20), () {
      exiting.remove(popup);
      notifyListeners();
    });
  }

  @override
  void dispose() {
    clearAll();
    super.dispose();
  }

  void clearAll() {
    for (final p in active.values) {
      p.dwellTimer?.cancel();
    }
    active.clear();
    for (final p in exiting) {
      p.dwellTimer?.cancel();
    }
    exiting.clear();
  }
}

class _KeyPopupOverlay extends StatefulWidget {
  const _KeyPopupOverlay({required this.controller, required this.palette});

  final _KeyPopupOverlayController controller;
  final _TerminalVisualPalette palette;

  @override
  State<_KeyPopupOverlay> createState() => _KeyPopupOverlayState();
}

class _KeyPopupOverlayState extends State<_KeyPopupOverlay>
    with SingleTickerProviderStateMixin {
  late final AnimationController _ticker;

  static const Cubic _enterCurve = Cubic(0.05, 0.7, 0.1, 1.0);
  static const Cubic _exitCurve = Cubic(0.3, 0.0, 0.8, 0.15);

  @override
  void initState() {
    super.initState();
    _ticker = AnimationController(
      vsync: this,
      duration: const Duration(seconds: 1),
    );
    widget.controller.addListener(_onControllerChanged);
  }

  @override
  void didUpdateWidget(covariant _KeyPopupOverlay oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.controller != widget.controller) {
      oldWidget.controller.removeListener(_onControllerChanged);
      widget.controller.addListener(_onControllerChanged);
    }
  }

  @override
  void dispose() {
    widget.controller.removeListener(_onControllerChanged);
    _ticker.dispose();
    super.dispose();
  }

  void _onControllerChanged() {
    final hasAny =
        widget.controller.active.isNotEmpty ||
        widget.controller.exiting.isNotEmpty;
    if (hasAny && !_ticker.isAnimating) {
      _ticker.repeat();
    } else if (!hasAny && _ticker.isAnimating) {
      _ticker.stop();
    }
    if (mounted) setState(() {});
  }

  // KeyPopupGeometry.metricsFor(label, density)
  double _glyphFontSize(_RenderedSymbol sym) {
    if (sym.useSpecialFont) return 28.0;
    final len = sym.text.runes.length;
    if (len <= 1) return 27.0;
    if (len == 2) return 18.0;
    if (len <= 4) return 14.0;
    return 12.0;
  }

  Widget _buildGlyphText(
    _RenderedSymbol sym,
    double fontSize,
    double alpha,
    _TerminalVisualPalette palette,
  ) {
    final clampedAlpha = alpha.clamp(0.0, 1.0);
    if (clampedAlpha <= 0.01 || sym.text.isEmpty) {
      return const SizedBox.shrink();
    }
    // KeyPopupOverlayView.drawGlyph: dual zero-offset accent glow + crisp foreground ink
    return Text(
      sym.text,
      textAlign: TextAlign.center,
      style: TextStyle(
        fontFamily: sym.useSpecialFont
            ? 'UnexpectedKeyboard'
            : kTerminalFontFamily,
        fontSize: fontSize,
        fontWeight: FontWeight.w600,
        color: palette.labelColor.withValues(alpha: clampedAlpha),
        height: 1.0,
        shadows: [
          Shadow(
            color: palette.activeKeyColor.withValues(
              alpha: 0.78 * clampedAlpha,
            ),
            blurRadius: 4.5,
          ),
          Shadow(
            color: palette.activeKeyColor.withValues(
              alpha: 0.36 * clampedAlpha,
            ),
            blurRadius: 14.0,
          ),
          Shadow(
            color: Colors.black.withValues(alpha: 0.65 * clampedAlpha),
            blurRadius: 6.0,
          ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final entries = <_KeyPopupEntry>[
      ...widget.controller.active.values,
      ...widget.controller.exiting,
    ];
    if (entries.isEmpty) return const SizedBox.shrink();

    return AnimatedBuilder(
      animation: _ticker,
      builder: (context, _) {
        final now = DateTime.now();
        return LayoutBuilder(
          builder: (context, constraints) {
            final maxW = constraints.maxWidth;
            final children = <Widget>[];
            for (final popup in entries) {
              final enterRaw =
                  (now.difference(popup.shownAt).inMilliseconds /
                          _KeyPopupOverlayController.enterMs)
                      .clamp(0.0, 1.0);
              final enterT = _enterCurve.transform(enterRaw);

              final isExiting = popup.exitStartedAt != null;
              final exitRaw = isExiting
                  ? (now.difference(popup.exitStartedAt!).inMilliseconds /
                            _KeyPopupOverlayController.exitMs)
                        .clamp(0.0, 1.0)
                  : 0.0;
              final exitT = _exitCurve.transform(exitRaw);

              final alpha = isExiting
                  ? (1.0 - exitT).clamp(0.0, 1.0)
                  : (enterT * 1.5).clamp(0.0, 1.0);
              if (alpha <= 0.01) continue;

              // KeyPopupOverlayView: ENTER_FROM_SCALE = 0.82f, EXIT_TO_SCALE = 0.9f
              final scale = isExiting
                  ? (1.0 + (0.90 - 1.0) * exitT)
                  : (0.82 + (1.0 - 0.82) * enterT);

              final fontSize = _glyphFontSize(popup.symbol);
              // KeyPopupGeometry: GAP_ABOVE_CAP_DP = 6f, SIDE_MARGIN_DP = 4f
              const gapAboveCap = 8.0;
              const sideMargin = 6.0;
              final anchorY = math.max(
                fontSize / 2 + 4.0,
                popup.keyBounds.top - gapAboveCap - fontSize / 2,
              );
              // KeyPopupOverlayView.translateYPx: rises from keyBounds.top to anchorY, exits -10dp upwards
              final fromCap = popup.keyBounds.top - anchorY;
              final dy = isExiting
                  ? (-10.0 * exitT)
                  : (fromCap * (1.0 - enterT));

              final estHalfWidth = math.max(
                18.0,
                popup.symbol.text.runes.length * fontSize * 0.36 + 10.0,
              );
              final anchorX = popup.keyBounds.center.dx.clamp(
                sideMargin + estHalfWidth,
                math.max(
                  sideMargin + estHalfWidth,
                  maxW - sideMargin - estHalfWidth,
                ),
              );

              final swapRaw =
                  (now.difference(popup.updatedAt).inMilliseconds /
                          _KeyPopupOverlayController.swapMs)
                      .clamp(0.0, 1.0);

              children.add(
                Positioned(
                  left: anchorX - estHalfWidth,
                  top: (anchorY + dy) - fontSize * 0.75,
                  width: estHalfWidth * 2,
                  child: Transform.scale(
                    scale: scale,
                    child: Center(
                      child: Stack(
                        alignment: Alignment.center,
                        children: [
                          if (popup.previousSymbol != null && swapRaw < 1.0)
                            _buildGlyphText(
                              popup.previousSymbol!,
                              _glyphFontSize(popup.previousSymbol!),
                              alpha * (1.0 - swapRaw),
                              widget.palette,
                            ),
                          _buildGlyphText(
                            popup.symbol,
                            fontSize,
                            alpha *
                                (popup.previousSymbol != null ? swapRaw : 1.0),
                            widget.palette,
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              );
            }
            return Stack(clipBehavior: Clip.none, children: children);
          },
        );
      },
    );
  }
}
