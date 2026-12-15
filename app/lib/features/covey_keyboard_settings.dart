/// App-wide Covey keyboard settings screen (layout, sizing, haptics, sound, voice typing, decoration, and key/gesture mappings), shared between Global Settings, the 123+ / Alt gear key, and Terminal settings.
library;

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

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
  'terminal_settings': 'Covey Keyboard Settings',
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

  @override
  State<CoveyKeyboardSettingsScreen> createState() =>
      _CoveyKeyboardSettingsScreenState();
}

class _CoveyKeyboardSettingsScreenState
    extends State<CoveyKeyboardSettingsScreen> {
  TerminalKeyboardConfig _config = CoveyKeyboardService.instance.keyConfig.value;
  bool _loaded = false;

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
        setState(() {
          _config = parsed;
          _loaded = true;
        });
        CoveyKeyboardService.instance.configure(parsed);
        return;
      }
    } catch (_) {}
    if (mounted) setState(() => _loaded = true);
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
      dense: true,
      contentPadding: EdgeInsets.zero,
      title: Text(title),
      subtitle: Text(
        '$subtitle · ${kCoveyKeyboardActionLabels[currentValue] ?? currentValue}',
      ),
      trailing: const Icon(Icons.chevron_right, size: 18),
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

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final amoled =
        widget.amoled ??
        AmoledStyleConfig.defaults(red: widget.appearance == 'amoled-red');
    final isAndroid = Platform.isAndroid;
    return Scaffold(
      appBar: AppBar(title: const Text('Covey keyboard settings')),
      body: ListView(
        key: const ValueKey('covey-keyboard-settings-list'),
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 32),
        children: [
          if (!_loaded) const LinearProgressIndicator(),
          if (isAndroid) ...[
            SwitchListTile(
              key: const ValueKey('keyboard-use-system-keyboard'),
              dense: true,
              contentPadding: EdgeInsets.zero,
              title: const Text('Use device keyboard'),
              subtitle: const Text(
                'Type with your phone keyboard (Gboard, SwiftKey, …) instead of the '
                'built-in Covey keyboard across text fields and Termux.',
              ),
              value: _config.useSystemKeyboard,
              onChanged: (v) =>
                  unawaited(_updateCfg(_config.copyWith(useSystemKeyboard: v))),
            ),
            const Divider(height: 24),
          ],
          KeyboardDecorationTile(
            tileKey: const ValueKey('global-keyboard-decoration'),
            core: widget.core,
            appearance: widget.appearance,
            amoled: amoled,
            dense: true,
            contentPadding: EdgeInsets.zero,
          ),
          if (isAndroid) ...[
            const Divider(height: 24),
            Text(
              'Layout & Sizing',
              style: theme.textTheme.titleSmall,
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
              onChanged: (v) =>
                  unawaited(_updateCfg(_config.copyWith(rowHeight: v))),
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
                  unawaited(_updateCfg(_config.copyWith(flickThreshold: v))),
            ),
            SwitchListTile(
              dense: true,
              contentPadding: EdgeInsets.zero,
              title: const Text('Show dedicated number row (1–0)'),
              subtitle: const Text('Adds a number row above QWERTY keys'),
              value: _config.showNumberRow,
              onChanged: (v) =>
                  unawaited(_updateCfg(_config.copyWith(showNumberRow: v))),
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
                  unawaited(_updateCfg(_config.copyWith(showSubLabels: v))),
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
                  unawaited(_updateCfg(_config.copyWith(showKeyPopup: v))),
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
                  unawaited(_updateCfg(_config.copyWith(pressAnimation: v))),
            ),
            const Divider(height: 24),
            Text(
              'Haptics & Keypress Sound',
              style: theme.textTheme.titleSmall,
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
                  unawaited(_updateCfg(_config.copyWith(hapticFeedback: v))),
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
                onChanged: (v) => unawaited(
                  _updateCfg(_config.copyWith(vibrateDurationMs: v.round())),
                ),
                onChangeEnd: (_) =>
                    triggerCoveyKeyFeedback(widget.core, _config, 'space'),
              ),
            ],
            SwitchListTile(
              dense: true,
              contentPadding: EdgeInsets.zero,
              title: const Text('Keypress sound click'),
              subtitle: const Text('Play Android system keypress sound on tap'),
              value: _config.soundFeedback,
              onChanged: (v) =>
                  unawaited(_updateCfg(_config.copyWith(soundFeedback: v))),
            ),
            const Divider(height: 24),
            Text('Voice typing', style: theme.textTheme.titleSmall),
            RadioGroup<String>(
              groupValue: _config.voiceEngine,
              onChanged: (v) => unawaited(
                _updateCfg(_config.copyWith(voiceEngine: v ?? 'system')),
              ),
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
            if (_config.voiceEngine == 'parakeet') const ParakeetModelTile(),
            ListTile(
              key: const ValueKey('terminal-voice-language'),
              dense: true,
              contentPadding: EdgeInsets.zero,
              title: const Text('Language'),
              subtitle: Text(voiceLanguageLabel(_config.voiceLanguage)),
              trailing: const Icon(Icons.chevron_right, size: 18),
              onTap: () async {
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
                if (chosen == null || !context.mounted) return;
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
              },
            ),
            RomanVoiceSettings(
              core: widget.core,
              dense: true,
              value: _config.voiceRomanEngine,
              onChanged: (v) =>
                  unawaited(_updateCfg(_config.copyWith(voiceRomanEngine: v))),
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
              onChanged: (v) => unawaited(
                _updateCfg(_config.copyWith(voicePreferOffline: v)),
              ),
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
                  unawaited(_updateCfg(_config.copyWith(voiceAutoRun: v))),
            ),
            const Divider(height: 24),
            Text('Key & Gesture Mappings', style: theme.textTheme.titleSmall),
            const SizedBox(height: 4),
            _mappingTile(
              title: 'Settings key (123+ / Alt ↘ gear icon)',
              subtitle: 'Bottom-right flick on 123+ or Alt key',
              currentValue: _config.configKeyAction,
              onSelected: (v) =>
                  unawaited(_updateCfg(_config.copyWith(configKeyAction: v))),
            ),
            _mappingTile(
              title: 'Spacebar North swipe (Space ↑)',
              subtitle: 'Upward flick on Spacebar',
              currentValue: _config.spaceNorthAction,
              onSelected: (v) =>
                  unawaited(_updateCfg(_config.copyWith(spaceNorthAction: v))),
            ),
            _mappingTile(
              title: 'Spacebar South swipe (Space ↓)',
              subtitle: 'Downward flick on Spacebar',
              currentValue: _config.spaceSouthAction,
              onSelected: (v) =>
                  unawaited(_updateCfg(_config.copyWith(spaceSouthAction: v))),
            ),
            _mappingTile(
              title: 'Enter North swipe (Enter ↑)',
              subtitle: 'Upward flick on Enter key',
              currentValue: _config.enterNorthAction,
              onSelected: (v) =>
                  unawaited(_updateCfg(_config.copyWith(enterNorthAction: v))),
            ),
            const SizedBox(height: 12),
            OutlinedButton.icon(
              onPressed: () => unawaited(
                _updateCfg(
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
                  ),
                ),
              ),
              icon: const Icon(Icons.restore_outlined),
              label: const Text('Reset keyboard defaults'),
            ),
          ],
        ],
      ),
    );
  }
}
