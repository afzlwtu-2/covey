/// App-wide Covey keyboard settings screen (layout, sizing, haptics, sound, voice typing, decoration, and key/gesture mappings), shared between Global Settings, the 123+ / Alt gear key, and Terminal settings.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import 'addons.dart';
import '../core/bridge.dart';
import 'appearance.dart';
import 'covey_keyboard.dart';
import 'folder_name_dialog.dart' show TextPromptDialog;
import 'keyboard_decoration.dart';
import 'local_terminal.dart'
    show
        TerminalKeyboardConfig,
        triggerCoveyKeyFeedback,
        voiceLanguageLabel,
        voiceLanguages;
import 'terminal_voice.dart' show ParakeetModelTile, RomanVoiceSettings;

/// Shared action labels for Covey keyboard gesture & config-key mappings.
const kCoveyKeyboardActionLabels = <String, String>{
  'keyboard_settings': 'Covey Keyboard Settings',
  'terminal_settings': 'Terminal Settings (Termux)',
  'command_palette': 'Command Palette (Terminal)',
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
  'prompt_box': 'Prompt Box (Terminal)',
  'font_preset': 'Cycle Font Size Preset (Terminal)',
};

/// Full app-wide Covey Keyboard Settings page (used from Settings → Keyboard,
/// from the 123+ / Alt ↘ gear icon anywhere in the app, and linked from Terminal settings).
class CoveyKeyboardSettingsScreen extends StatefulWidget {
  const CoveyKeyboardSettingsScreen({
    super.key,
    required this.core,
    this.appearance = 'system',
    this.amoled,
    this.onConfigChanged,
  });

  final CoreBridge core;
  final String appearance;
  final AmoledStyleConfig? amoled;
  final ValueChanged<TerminalKeyboardConfig>? onConfigChanged;

  /// Lets tests show the Android-only settings on the host.
  @visibleForTesting
  static bool? debugIsAndroid;

  @override
  State<CoveyKeyboardSettingsScreen> createState() =>
      _CoveyKeyboardSettingsScreenState();
}

class _CoveyKeyboardSettingsScreenState
    extends State<CoveyKeyboardSettingsScreen> {
  TerminalKeyboardConfig _config =
      CoveyKeyboardService.instance.keyConfig.value;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final settings = await widget.core.appSettings();
      final raw =
          (settings['terminal_keyboard_config'] ??
                  settings['termux_keyboard_config'])
              as String?;
      if (!mounted) return;
      if (raw != null && raw.isNotEmpty) {
        final parsed = TerminalKeyboardConfig.fromJson(
          Map<String, dynamic>.from(jsonDecode(raw) as Map),
        );
        setState(() => _config = parsed);
        CoveyKeyboardService.instance.configure(parsed);
      }
    } catch (_) {}
  }

  Future<void> _updateCfg(TerminalKeyboardConfig next) async {
    setState(() => _config = next);
    CoveyKeyboardService.instance.configure(next);
    widget.onConfigChanged?.call(next);
    try {
      await widget.core.appSettings(
        update: {'terminal_keyboard_config': jsonEncode(next.toJson())},
      );
    } catch (_) {}
  }

  Widget _mappingTile({
    required String title,
    required String subtitle,
    required String currentValue,
    required ValueChanged<String> onSelected,
  }) {
    return ListTile(
      contentPadding: EdgeInsets.zero,
      title: Text(title),
      subtitle: Text(
        '$subtitle · ${kCoveyKeyboardActionLabels[currentValue] ?? currentValue}',
      ),
      trailing: const Icon(Icons.chevron_right),
      onTap: () async {
        final chosen = await showDialog<String>(
          context: context,
          builder: (dCtx) => SimpleDialog(
            title: Text(title),
            children: [
              for (final entry in kCoveyKeyboardActionLabels.entries)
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
        if (chosen != null) onSelected(chosen);
      },
    );
  }

  Widget _header(String text) => Padding(
    padding: const EdgeInsets.only(top: 20, bottom: 4),
    child: Text(
      text,
      style: Theme.of(context).textTheme.titleSmall
          ?.copyWith(color: Theme.of(context).colorScheme.primary),
    ),
  );

  /// A labelled slider with its value on the right, so the row never wraps at 360 dp.
  Widget _slider({
    required String label,
    required String value,
    required double current,
    required double min,
    required double max,
    required int divisions,
    required ValueChanged<double> onChanged,
    ValueChanged<double>? onChangeEnd,
  }) => Column(
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      Padding(
        padding: const EdgeInsets.only(top: 8),
        child: Row(
          children: [
            Expanded(child: Text(label)),
            Text(value),
          ],
        ),
      ),
      Slider(
        value: current,
        min: min,
        max: max,
        divisions: divisions,
        label: value,
        onChanged: onChanged,
        onChangeEnd: onChangeEnd,
      ),
    ],
  );

  Widget _toggle({
    Key? key,
    required String title,
    required String subtitle,
    required bool value,
    required ValueChanged<bool> onChanged,
  }) => SwitchListTile(
    key: key,
    contentPadding: EdgeInsets.zero,
    title: Text(title),
    subtitle: Text(subtitle),
    value: value,
    onChanged: onChanged,
  );

  /// Resets layout, feedback, voice typing and mappings after the owner confirms; the keyboard
  /// choice and the terminal's own settings stay.
  Future<void> _confirmReset() async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('Reset keyboard settings?'),
        content: const Text(
          'Layout and sizing, touch feedback and the key and gesture '
          'mappings return to their defaults. The keyboard choice, decoration and the '
          'terminal\'s font, shell, bell and status band stay as they are.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('keyboard-reset-confirm'),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('Reset'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    await _updateCfg(
      const TerminalKeyboardConfig().copyWith(
        fontSize: _config.fontSize,
        shell: _config.shell,
        bellMode: _config.bellMode,
        showCpuUsage: _config.showCpuUsage,
        showRamUsage: _config.showRamUsage,
        showGpuUsage: _config.showGpuUsage,
        statusBand: _config.statusBand,
        statsIntervalMs: _config.statsIntervalMs,
        fontPresets: _config.fontPresets,
        useSystemKeyboard: _config.useSystemKeyboard,
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final amoled =
        widget.amoled ??
        AmoledStyleConfig.defaults(red: widget.appearance == 'amoled-red');
    final isAndroid =
        CoveyKeyboardSettingsScreen.debugIsAndroid ?? Platform.isAndroid;
    void update(TerminalKeyboardConfig next) => unawaited(_updateCfg(next));
    return Scaffold(
      appBar: AppBar(title: const Text('Covey keyboard settings')),
      // The saved settings are cached, so the screen shows them at once with no loading bar.
      body: ListView(
        key: const ValueKey('covey-keyboard-settings-list'),
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 32),
        children: [
          if (isAndroid) ...[
            _header('Keyboard'),
            _toggle(
              key: const ValueKey('keyboard-use-system-keyboard'),
              title: 'Use device keyboard',
              subtitle:
                  'Type with your phone keyboard (Gboard, SwiftKey, …) instead of '
                  'Covey\'s keyboard in text boxes and the terminal',
              value: _config.useSystemKeyboard,
              onChanged: (v) => update(_config.copyWith(useSystemKeyboard: v)),
            ),
          ],
          _header('Look'),
          KeyboardDecorationTile(
            tileKey: const ValueKey('global-keyboard-decoration'),
            core: widget.core,
            appearance: widget.appearance,
            amoled: amoled,
            contentPadding: EdgeInsets.zero,
          ),
          if (isAndroid) ...[
            _toggle(
              title: 'Number row',
              subtitle: 'A 1–0 row above the letters',
              value: _config.showNumberRow,
              onChanged: (v) => update(_config.copyWith(showNumberRow: v)),
            ),
            _toggle(
              title: 'Corner labels',
              subtitle: 'Show the flick symbols in each key\'s corners',
              value: _config.showSubLabels,
              onChanged: (v) => update(_config.copyWith(showSubLabels: v)),
            ),
            _header('Layout & sizing'),
            _slider(
              label: 'Key row height',
              value: '${_config.rowHeight.round()} dp',
              current: _config.rowHeight,
              min: 36.0,
              max: 62.0,
              divisions: 26,
              onChanged: (v) => update(_config.copyWith(rowHeight: v)),
            ),
            _slider(
              label: 'Corner flick distance',
              value: '${_config.flickThreshold.round()} px',
              current: _config.flickThreshold,
              min: 8.0,
              max: 26.0,
              divisions: 18,
              onChanged: (v) => update(_config.copyWith(flickThreshold: v)),
            ),
            _header('Touch feedback'),
            _toggle(
              title: 'Key preview popup',
              subtitle: 'Shows the key or flick symbol above your finger',
              value: _config.showKeyPopup,
              onChanged: (v) => update(_config.copyWith(showKeyPopup: v)),
            ),
            _toggle(
              title: 'Press animation',
              subtitle: 'Keys dip when pressed and draw the swipe direction',
              value: _config.pressAnimation,
              onChanged: (v) => update(_config.copyWith(pressAnimation: v)),
            ),
            _toggle(
              title: 'Vibrate on keys',
              subtitle: 'On key down and when a flick reaches a corner',
              value: _config.hapticFeedback,
              onChanged: (v) => update(_config.copyWith(hapticFeedback: v)),
            ),
            if (_config.hapticFeedback)
              _slider(
                label: 'Vibration length',
                value: '${_config.vibrateDurationMs} ms',
                current: _config.vibrateDurationMs.toDouble(),
                min: 0,
                max: 60,
                divisions: 30,
                onChanged: (v) =>
                    update(_config.copyWith(vibrateDurationMs: v.round())),
                onChangeEnd: (_) =>
                    triggerCoveyKeyFeedback(widget.core, _config, 'space'),
              ),
            _toggle(
              title: 'Key click sound',
              subtitle: 'Android\'s keypress sound on each tap',
              value: _config.soundFeedback,
              onChanged: (v) => update(_config.copyWith(soundFeedback: v)),
            ),
            if (hasAddon(widget.core, 'voice')) ...[
              _header('Voice typing'),
              RadioGroup<String>(
                groupValue: _config.voiceEngine,
                onChanged: (v) =>
                    update(_config.copyWith(voiceEngine: v ?? 'system')),
                child: const Column(
                  children: [
                    RadioListTile<String>(
                      key: ValueKey('terminal-voice-engine-system'),
                      contentPadding: EdgeInsets.zero,
                      value: 'system',
                      title: Text('Android speech service'),
                      subtitle: Text(
                        'No download. Live text while you speak; on-device when the phone has an offline language.',
                      ),
                    ),
                    RadioListTile<String>(
                      key: ValueKey('terminal-voice-engine-parakeet'),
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
              if (_config.voiceEngine == 'parakeet') const ParakeetModelTile(),
              ListTile(
                key: const ValueKey('terminal-voice-language'),
                contentPadding: EdgeInsets.zero,
                title: const Text('Language'),
                subtitle: Text(voiceLanguageLabel(_config.voiceLanguage)),
                trailing: const Icon(Icons.chevron_right),
                onTap: _pickVoiceLanguage,
              ),
              RomanVoiceSettings(
                core: widget.core,
                dense: true,
                value: _config.voiceRomanEngine,
                onChanged: (v) => update(_config.copyWith(voiceRomanEngine: v)),
              ),
              _toggle(
                key: const ValueKey('terminal-voice-offline'),
                title: 'Prefer on-device recognition',
                subtitle:
                    'Keeps speech on the phone when an offline speech model is installed '
                    '(Android 12+). Off allows the speech service to use the network.',
                value: _config.voicePreferOffline,
                onChanged: (v) =>
                    update(_config.copyWith(voicePreferOffline: v)),
              ),
              _toggle(
                key: const ValueKey('terminal-voice-autorun'),
                title: 'Make Insert & Run the main button',
                subtitle: 'Off: dictated text is inserted for review and Enter is yours to press.',
                value: _config.voiceAutoRun,
                onChanged: (v) => update(_config.copyWith(voiceAutoRun: v)),
              ),
            ],
            const SizedBox(height: 12),
            // Rare changes stay folded away.
            ExpansionTile(
              key: const ValueKey('keyboard-advanced'),
              tilePadding: EdgeInsets.zero,
              childrenPadding: EdgeInsets.zero,
              shape: const Border(),
              collapsedShape: const Border(),
              title: const Text('Advanced'),
              subtitle: const Text('Key and gesture mappings, reset'),
              children: [
                _mappingTile(
                  title: 'Settings key (123+ / Alt ↘ gear)',
                  subtitle: 'Bottom-right flick on 123+ or Alt',
                  currentValue: _config.configKeyAction,
                  onSelected: (v) =>
                      update(_config.copyWith(configKeyAction: v)),
                ),
                _mappingTile(
                  title: 'Space ↑ swipe',
                  subtitle: 'Upward flick on Space',
                  currentValue: _config.spaceNorthAction,
                  onSelected: (v) =>
                      update(_config.copyWith(spaceNorthAction: v)),
                ),
                _mappingTile(
                  title: 'Space ↓ swipe',
                  subtitle: 'Downward flick on Space',
                  currentValue: _config.spaceSouthAction,
                  onSelected: (v) =>
                      update(_config.copyWith(spaceSouthAction: v)),
                ),
                _mappingTile(
                  title: 'Enter ↑ swipe',
                  subtitle: 'Upward flick on Enter',
                  currentValue: _config.enterNorthAction,
                  onSelected: (v) =>
                      update(_config.copyWith(enterNorthAction: v)),
                ),
                ListTile(
                  key: const ValueKey('keyboard-reset'),
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.restore_outlined),
                  title: const Text('Reset keyboard settings'),
                  onTap: _confirmReset,
                ),
              ],
            ),
          ],
        ],
      ),
    );
  }

  Future<void> _pickVoiceLanguage() async {
    final chosen = await showDialog<String>(
      context: context,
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
            onPressed: () => Navigator.pop(dCtx, '\u0000custom'),
            child: const Text('Other language…'),
          ),
        ],
      ),
    );
    if (chosen == null || !mounted) return;
    var language = chosen;
    if (chosen == '\u0000custom') {
      final typed = await showDialog<String>(
        context: context,
        builder: (_) => TextPromptDialog(
          title: 'Voice typing language',
          label: 'BCP-47 tag such as de-DE or ar-SA',
          initial: voiceLanguages.containsKey(_config.voiceLanguage)
              ? ''
              : _config.voiceLanguage,
          action: 'Save',
          allowEmpty: true,
        ),
      );
      if (typed == null) return;
      language = typed;
    }
    await _updateCfg(_config.copyWith(voiceLanguage: language));
  }
}
