// The Agent Hub's encrypted credential store in the app: the PIN sheet (device, one chat or New chat), the set-up wizard with its recovery key, a stored credential's page with Reveal and Copy (the clipboard clears after 30 s), the editor, the activity log and the card a chat shows while its agent waits for the PIN.
import 'dart:async';
import 'dart:convert';
import 'dart:io' show Platform;

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../../core/formatters.dart' show formatBytesHuman;
import '../../core/ui_helpers.dart' show EnterSubmitField, LateProgress;
import 'agents_style.dart';
import 'chat_client.dart';

/// Kinds a stored credential can have, with their labels.
const hubKinds = <String, String>{
  'ssh': 'SSH login',
  'token': 'API token',
  'password': 'Password',
  'key': 'Key',
  'env': 'Env file',
  'keystore': 'Keystore or certificate',
  'url': 'URL with login',
  'file': 'File',
  'note': 'Note',
};

/// The message a store error shows.
String hubErrorText(Object e) {
  if (e is ChatError) {
    return switch (e.code) {
      'wrong_pin' => 'Wrong PIN',
      'wrong_recovery_key' => 'That recovery key does not open this store',
      'hub_locked' => 'Locked: enter your PIN',
      'local_only' => 'Only Covey on that device can do this',
      'hub_needs_recovery' =>
        'This device cannot open the store: use the recovery key',
      _ => e.message.isEmpty ? e.code : e.message,
    };
  }
  return agentsErrorText(e);
}

/// Copies a secret and clears the clipboard 30 seconds later if it still holds it.
Future<void> copySecret(BuildContext context, String text, String what) async {
  await Clipboard.setData(ClipboardData(text: text));
  if (context.mounted) {
    ScaffoldMessenger.maybeOf(context)?.showSnackBar(
      SnackBar(content: Text('$what copied · the clipboard clears in 30 s')),
    );
  }
  Timer(const Duration(seconds: 30), () async {
    try {
      final now = await Clipboard.getData(Clipboard.kTextPlain);
      if (now?.text == text) {
        await Clipboard.setData(const ClipboardData(text: ''));
      }
    } catch (_) {}
  });
}

const _core = MethodChannel('dev.covey/core');

/// Fingerprint unlock of this phone's own store (Android Keystore; see HubKeystore.kt):
/// `{state: ready|none_enrolled|no_hardware, saved}`, or null where there is none.
Future<Map?> hubFingerprint() async {
  if (!Platform.isAndroid) return null;
  try {
    return await _core.invokeMethod<Map>('hubFingerprint');
  } catch (_) {
    return null;
  }
}

/// Forgets the fingerprint unlock (the PIN changed).
Future<void> hubForgetFingerprint() async {
  if (!Platform.isAndroid) return;
  try {
    await _core.invokeMethod('hubFingerprintForget');
  } catch (_) {}
}

/// How long an unlock of the whole device lasts.
const hubDurations = <(int, String)>[
  (5, '5 min'),
  (60, '1 h'),
  (480, '8 h'),
  (0, 'Until I lock'),
];

/// Asks for the PIN and runs [submit] with it (and the chosen minutes when [durations]).
/// [recover] adds "Use the recovery key". Returns whether [submit] succeeded.
Future<bool> showHubPinSheet(
  BuildContext context, {
  required String title,
  String? subtitle,
  bool durations = false,
  bool timedOnly = false,
  int initialMinutes = 5,
  String action = 'Unlock',
  required Future<void> Function(String pin, int minutes) submit,
  Future<void> Function(String recovery, String newPin, int minutes)? recover,
  bool fingerprint = false,
}) async {
  final ok = await showModalBottomSheet<bool>(
    context: context,
    isScrollControlled: true,
    showDragHandle: true,
    builder: (_) => _PinSheet(
      title: title,
      subtitle: subtitle,
      durations: durations,
      timedOnly: timedOnly,
      initialMinutes: initialMinutes,
      action: action,
      submit: submit,
      recover: recover,
      fingerprint: fingerprint,
    ),
  );
  return ok == true;
}

class _PinSheet extends StatefulWidget {
  const _PinSheet({
    required this.title,
    required this.subtitle,
    required this.durations,
    required this.timedOnly,
    required this.initialMinutes,
    required this.action,
    required this.submit,
    required this.recover,
    this.fingerprint = false,
  });

  /// The PIN opens this phone's own store: offer the fingerprint.
  final bool fingerprint;
  final String title;
  final String? subtitle;
  final bool durations;
  final bool timedOnly;
  final int initialMinutes;
  final String action;
  final Future<void> Function(String pin, int minutes) submit;
  final Future<void> Function(String recovery, String newPin, int minutes)?
  recover;

  @override
  State<_PinSheet> createState() => _PinSheetState();
}

class _PinSheetState extends State<_PinSheet> {
  final _pin = TextEditingController();
  final _recovery = TextEditingController();
  final _newPin = TextEditingController();
  late int _minutes = widget.initialMinutes;
  bool _useRecovery = false;
  bool _busy = false;
  String? _error;
  Map? _finger; // hubFingerprint()
  bool _saveFinger = true;

  bool get _fingerSaved =>
      _finger?['state'] == 'ready' && _finger?['saved'] == true;
  bool get _fingerOffer =>
      _finger?['state'] == 'ready' && _finger?['saved'] != true;

  @override
  void initState() {
    super.initState();
    if (widget.fingerprint) {
      unawaited(
        hubFingerprint().then((f) {
          if (!mounted || f == null) return;
          setState(() => _finger = f);
          if (_fingerSaved) unawaited(_withFinger());
        }),
      );
    }
  }

  /// Opens the store with the PIN the fingerprint unwraps.
  Future<void> _withFinger() async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    String? pin;
    try {
      pin = await _core.invokeMethod<String>('hubFingerprintUnlock');
    } on PlatformException catch (e) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        if (e.message == 'changed') {
          _finger = {..._finger!, 'saved': false};
          _error =
              'A fingerprint was added to this phone, so enter the PIN once.';
        } else if (e.message != 'cancelled') {
          _error = e.message;
        }
      });
      return;
    }
    if (pin == null) {
      if (mounted) setState(() => _busy = false);
      return;
    }
    try {
      await widget.submit(pin, _minutes);
      if (mounted) Navigator.pop(context, true);
    } catch (e) {
      // The saved PIN is out of date (changed elsewhere): forget it.
      if (e is ChatError && e.code == 'wrong_pin') await hubForgetFingerprint();
      if (mounted) {
        setState(() {
          _busy = false;
          _finger = {..._finger!, 'saved': false};
          _error = hubErrorText(e);
        });
      }
    }
  }

  @override
  void dispose() {
    _pin.dispose();
    _recovery.dispose();
    _newPin.dispose();
    super.dispose();
  }

  Future<void> _go() async {
    if (_busy) return;
    final pin = _pin.text.trim();
    if (!_useRecovery && pin.length < 4) {
      setState(() => _error = 'The PIN has at least 4 digits');
      return;
    }
    if (_useRecovery && _newPin.text.trim().length < 4) {
      setState(() => _error = 'Choose a new PIN of at least 4 digits');
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      if (_useRecovery) {
        await widget.recover!(_recovery.text, _newPin.text.trim(), _minutes);
      } else {
        await widget.submit(pin, _minutes);
        if (_fingerOffer && _saveFinger) {
          try {
            await _core.invokeMethod('hubFingerprintSave', {'pin': pin});
          } catch (_) {
            // Cancelled or unavailable: the PIN still works; offer again next time.
          }
        }
      }
      if (mounted) Navigator.pop(context, true);
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = hubErrorText(e);
          _pin.clear();
        });
      }
    }
  }

  Widget _pinField(TextEditingController c, String label, Key key) => TextField(
    key: key,
    controller: c,
    autofocus: true,
    obscureText: true,
    keyboardType: TextInputType.number,
    inputFormatters: [
      FilteringTextInputFormatter.digitsOnly,
      LengthLimitingTextInputFormatter(32),
    ],
    textInputAction: TextInputAction.done,
    onSubmitted: (_) => unawaited(_go()),
    style: const TextStyle(fontSize: 22, letterSpacing: 8),
    decoration: InputDecoration(
      labelText: label,
      border: const OutlineInputBorder(),
    ),
  );

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(20, 0, 20, 28),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  Icon(Icons.lock_outline, color: p.primary),
                  const SizedBox(width: 10),
                  Expanded(
                    child: Text(
                      widget.title,
                      style: Theme.of(context).textTheme.titleMedium,
                    ),
                  ),
                ],
              ),
              if (widget.subtitle != null) ...[
                const SizedBox(height: 4),
                Text(widget.subtitle!, style: TextStyle(color: p.muted)),
              ],
              const SizedBox(height: 14),
              if (!_useRecovery)
                _pinField(_pin, 'PIN', const ValueKey('hub-pin'))
              else ...[
                TextField(
                  key: const ValueKey('hub-recovery'),
                  controller: _recovery,
                  autofocus: true,
                  textCapitalization: TextCapitalization.characters,
                  style: const TextStyle(fontFamily: kAgentsMono),
                  decoration: const InputDecoration(
                    labelText: 'Recovery key',
                    hintText: 'XXXX-XXXX-…',
                    border: OutlineInputBorder(),
                  ),
                ),
                const SizedBox(height: 10),
                _pinField(_newPin, 'New PIN', const ValueKey('hub-new-pin')),
              ],
              if (!_useRecovery && _fingerOffer)
                CheckboxListTile(
                  key: const ValueKey('hub-finger-save'),
                  contentPadding: EdgeInsets.zero,
                  dense: true,
                  value: _saveFinger,
                  onChanged: (v) => setState(() => _saveFinger = v ?? false),
                  title: const Text('Unlock with fingerprint next time'),
                ),
              if (widget.durations) ...[
                const SizedBox(height: 12),
                Text(
                  'Keep credentials open',
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
                const SizedBox(height: 6),
                Wrap(
                  spacing: 6,
                  runSpacing: 6,
                  children: [
                    for (final (m, label) in hubDurations)
                      if (!widget.timedOnly || m > 0)
                        ChoiceChip(
                          key: ValueKey('hub-for-$m'),
                          label: Text(label),
                          selected: _minutes == m,
                          onSelected: (_) => setState(() => _minutes = m),
                        ),
                  ],
                ),
              ],
              if (_error != null) ...[
                const SizedBox(height: 10),
                Text(
                  _error!,
                  key: const ValueKey('hub-pin-error'),
                  style: TextStyle(color: p.danger),
                ),
              ],
              const SizedBox(height: 14),
              FilledButton(
                key: const ValueKey('hub-pin-go'),
                onPressed: _busy ? null : () => unawaited(_go()),
                child: _busy
                    ? const SizedBox.square(
                        dimension: 18,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : Text(
                        _useRecovery ? 'Set new PIN and unlock' : widget.action,
                      ),
              ),
              if (!_useRecovery && _fingerSaved)
                TextButton.icon(
                  key: const ValueKey('hub-finger-go'),
                  onPressed: _busy ? null : () => unawaited(_withFinger()),
                  icon: const Icon(Icons.fingerprint),
                  label: const Text('Use fingerprint'),
                ),
              if (widget.recover != null)
                TextButton(
                  key: const ValueKey('hub-use-recovery'),
                  onPressed: () => setState(() {
                    _useRecovery = !_useRecovery;
                    _error = null;
                  }),
                  child: Text(
                    _useRecovery
                        ? 'Use the PIN'
                        : 'Forgot the PIN? Use the recovery key',
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }
}

/// Unlocks [host]'s whole store with a duration choice; returns whether it opened.
Future<bool> unlockHubDevice(
  BuildContext context, {
  required ChatClient client,
  required String? host,
  required String hostName,
  int initialMinutes = 5,
}) => showHubPinSheet(
  context,
  title: 'Unlock credentials',
  subtitle:
      'On ${hostName == 'This device' ? 'this device' : hostName}. Agents in every '
      'chat there can read them until it locks.',
  durations: true,
  timedOnly: host != null,
  initialMinutes: initialMinutes,
  submit: (pin, m) => client.hubUnlock(host, pin: pin, minutes: m),
  fingerprint: host == null,
  recover: host == null
      ? (rec, pin, m) =>
            client.hubUnlock(host, recovery: rec, newPin: pin, minutes: m)
      : null,
);

/// Unlocks credentials for one chat until it stops (or, with [device], that paired device's
/// credentials for the chat).
Future<bool> unlockHubChat(
  BuildContext context, {
  required ChatClient client,
  required String? host,
  required String hostName,
  required String chat,
  String? device,
  String? deviceName,
  String? need,
}) async {
  final owner = deviceName ?? (host == null ? 'this device' : hostName);
  if (device == null) {
    final result = await client.chatCredentialStatus(host, chat);
    if (!context.mounted) return false;
    final status = result['status'];
    if (status is Map && status['exists'] != true) {
      await showDialog<void>(
        context: context,
        builder: (context) => AlertDialog(
          title: const Text('Credentials haven’t been set up'),
          content: Text(
            'On $owner, open Agents → Agent Hub → Credentials to set a PIN and import credentials.',
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: const Text('Done'),
            ),
          ],
        ),
      );
      return false;
    }
  }
  if (!context.mounted) return false;
  return showHubPinSheet(
    context,
    title: need == null
        ? 'Unlock credentials for this chat'
        : 'Let the agent read $need',
    subtitle:
        'Enter the Agent Hub PIN for $owner. The chat can read '
        'credentials until Covey restarts or you lock them.',
    submit: (pin, _) =>
        client.unlockChatCredentials(host, chat, pin: pin, device: device),
    recover: host == null && device == null
        ? (recovery, newPin, _) => client.unlockChatCredentials(
            host,
            chat,
            recovery: recovery,
            newPin: newPin,
          )
        : null,
    fingerprint: host == null && device == null,
  );
}

/// The set-up wizard: PIN twice, the recovery key (typed back), then the import offer.
Future<bool> openHubSetup(
  BuildContext context, {
  required ChatClient client,
  required String? host,
  required String hostName,
  String? importFrom,
  int importCount = 0,
}) async {
  final ok = await Navigator.of(context).push<bool>(
    MaterialPageRoute(
      builder: (_) => HubSetupScreen(
        client: client,
        host: host,
        hostName: hostName,
        importFrom: importFrom,
        importCount: importCount,
      ),
    ),
  );
  return ok == true;
}

class HubSetupScreen extends StatefulWidget {
  const HubSetupScreen({
    super.key,
    required this.client,
    required this.host,
    required this.hostName,
    this.importFrom,
    this.importCount = 0,
  });

  final ChatClient client;
  final String? host;
  final String hostName;
  final String? importFrom;
  final int importCount;

  @override
  State<HubSetupScreen> createState() => _HubSetupScreenState();
}

class _HubSetupScreenState extends State<HubSetupScreen> {
  final _pin = TextEditingController();
  final _again = TextEditingController();
  final _typed = TextEditingController();
  int _step = 0; // 0 PIN, 1 recovery key, 2 import, 3 done
  String _recovery = '';
  bool _busy = false;
  String? _error;
  Map? _imported;

  @override
  void dispose() {
    _pin.dispose();
    _again.dispose();
    _typed.dispose();
    super.dispose();
  }

  Future<void> _setPin() async {
    final pin = _pin.text.trim();
    if (pin.length < 4) {
      setState(() => _error = 'Use at least 4 digits');
      return;
    }
    if (pin != _again.text.trim()) {
      setState(() => _error = 'The two PINs differ');
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final r = await widget.client.hubSetup(widget.host, pin);
      setState(() {
        _recovery = '${r['recovery_key'] ?? ''}';
        _step = 1;
      });
    } catch (e) {
      setState(() => _error = hubErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  /// Base32 has no 0, 1 or 8: read them as the letters they look like.
  static String _norm(String s) => s
      .toUpperCase()
      .replaceAll(RegExp(r'[^A-Z0-9]'), '')
      .replaceAll('0', 'O')
      .replaceAll('1', 'I')
      .replaceAll('8', 'B');

  Future<void> _import() async {
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final r = await widget.client.hubImport(widget.host);
      setState(() {
        _imported = r;
        _step = 3;
      });
    } catch (e) {
      setState(() => _error = hubErrorText(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Widget _pinField(TextEditingController c, String label, Key key) => TextField(
    key: key,
    controller: c,
    obscureText: true,
    keyboardType: TextInputType.number,
    inputFormatters: [
      FilteringTextInputFormatter.digitsOnly,
      LengthLimitingTextInputFormatter(32),
    ],
    style: const TextStyle(fontSize: 22, letterSpacing: 8),
    decoration: InputDecoration(
      labelText: label,
      border: const OutlineInputBorder(),
    ),
  );

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final steps = ['PIN', 'Recovery key', if (widget.importCount > 0) 'Import'];
    final body = switch (_step) {
      0 => [
        Text('Choose a PIN', style: Theme.of(context).textTheme.titleLarge),
        const SizedBox(height: 6),
        Text(
          'At least 4 digits. The PIN works only together with a key that stays on '
          '${widget.hostName == 'This device' ? 'this device' : widget.hostName}, so a copy of the store elsewhere is useless without the '
          'recovery key. Wrong PINs make you wait longer each time.',
          style: TextStyle(color: p.muted),
        ),
        const SizedBox(height: 16),
        _pinField(_pin, 'PIN', const ValueKey('hub-setup-pin')),
        const SizedBox(height: 10),
        _pinField(_again, 'PIN again', const ValueKey('hub-setup-again')),
        const SizedBox(height: 16),
        FilledButton(
          key: const ValueKey('hub-setup-next'),
          onPressed: _busy ? null : () => unawaited(_setPin()),
          child: const Text('Create the store'),
        ),
      ],
      1 => [
        Text(
          'Save your recovery key',
          style: Theme.of(context).textTheme.titleLarge,
        ),
        const SizedBox(height: 6),
        Text(
          'It opens the store if you forget the PIN or move it to another device. '
          'Covey shows it only now. Keep it in your password manager or on paper.',
          style: TextStyle(color: p.muted),
        ),
        const SizedBox(height: 14),
        AgentsCard(
          padding: const EdgeInsets.all(14),
          child: SelectableText(
            // Two lines of four groups, so no group breaks.
            _recovery.split('-').length == 8
                ? '${_recovery.split('-').take(4).join('-')}-\n${_recovery.split('-').skip(4).join('-')}'
                : _recovery,
            key: const ValueKey('hub-recovery-key'),
            textAlign: TextAlign.center,
            style: TextStyle(
              fontFamily: kAgentsMono,
              fontSize: 17,
              height: 1.5,
              color: p.foreground,
            ),
          ),
        ),
        const SizedBox(height: 8),
        Align(
          alignment: Alignment.centerLeft,
          child: TextButton.icon(
            onPressed: () =>
                unawaited(copySecret(context, _recovery, 'Recovery key')),
            icon: const Icon(Icons.copy, size: 18),
            label: const Text('Copy'),
          ),
        ),
        const SizedBox(height: 6),
        TextField(
          key: const ValueKey('hub-recovery-typed'),
          controller: _typed,
          onChanged: (_) => setState(() {}),
          textCapitalization: TextCapitalization.characters,
          style: const TextStyle(fontFamily: kAgentsMono),
          decoration: const InputDecoration(
            labelText: 'Type or paste it back to confirm',
            border: OutlineInputBorder(),
          ),
        ),
        const SizedBox(height: 16),
        FilledButton(
          key: const ValueKey('hub-recovery-next'),
          onPressed: _norm(_typed.text) == _norm(_recovery)
              ? () => setState(() => _step = widget.importCount > 0 ? 2 : 3)
              : null,
          child: const Text('I saved it'),
        ),
      ],
      2 => [
        Text(
          'Import your credentials',
          style: Theme.of(context).textTheme.titleLarge,
        ),
        const SizedBox(height: 6),
        Text(
          '${widget.importCount} files in ${widget.importFrom ?? 'the secrets folder'} '
          'can be encrypted into the store. The originals stay where they are until '
          'you delete them; backup copies (.bak) are skipped.',
          style: TextStyle(color: p.muted),
        ),
        const SizedBox(height: 16),
        FilledButton(
          key: const ValueKey('hub-import'),
          onPressed: _busy ? null : () => unawaited(_import()),
          child: Text('Import ${widget.importCount} files'),
        ),
        TextButton(
          onPressed: _busy ? null : () => setState(() => _step = 3),
          child: const Text('Not now'),
        ),
      ],
      _ => [
        Icon(Icons.verified_user_outlined, size: 40, color: p.success),
        const SizedBox(height: 10),
        Text(
          'Credentials are encrypted',
          style: Theme.of(context).textTheme.titleLarge,
        ),
        const SizedBox(height: 6),
        Text(
          [
            if (_imported != null)
              '${(_imported!['added'] as List?)?.length ?? 0} imported'
                  '${((_imported!['skipped'] as List?)?.length ?? 0) > 0 ? ', ${(_imported!['skipped'] as List).length} skipped' : ''}.',
            'Agents read them with covey secret get NAME and ask for your PIN in their '
                'chat when they need it. You can also unlock a chat when you start it.',
          ].join(' '),
          style: TextStyle(color: p.muted),
        ),
        const SizedBox(height: 16),
        FilledButton(
          key: const ValueKey('hub-setup-done'),
          onPressed: () => Navigator.pop(context, true),
          child: const Text('Done'),
        ),
      ],
    };
    return Scaffold(
      appBar: AppBar(
        title: const Text('Encrypt credentials'),
        leading: _step == 0 || _step == 3
            ? null
            : const SizedBox.shrink(), // the key is set: no way back to step 1
      ),
      body: SafeArea(
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 520),
            child: ListView(
              padding: const EdgeInsets.fromLTRB(20, 8, 20, 24),
              children: [
                Row(
                  children: [
                    for (final (i, s) in steps.indexed) ...[
                      if (i > 0)
                        Expanded(child: Container(height: 1, color: p.border)),
                      Padding(
                        padding: const EdgeInsets.symmetric(horizontal: 6),
                        child: Text(
                          s,
                          style: TextStyle(
                            fontSize: 12,
                            fontWeight: i == _step ? FontWeight.w700 : null,
                            color: i <= _step ? p.primary : p.muted,
                          ),
                        ),
                      ),
                    ],
                  ],
                ),
                const SizedBox(height: 20),
                ...body,
                if (_error != null) ...[
                  const SizedBox(height: 10),
                  Text(_error!, style: TextStyle(color: p.danger)),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// A value as text, or null when it is binary.
String? secretText(List<int> value) {
  if (value.contains(0)) return null;
  try {
    return utf8.decode(value);
  } catch (_) {
    return null;
  }
}

/// The password in a stored SSH login (the whole value, or its "password:" line).
String sshPasswordOf(String value) {
  final s = value.trimRight();
  if (!s.contains('\n')) return s;
  for (final line in s.split('\n')) {
    final m = RegExp(
      r'^\s*([^:=]*pass[^:=]*)[:=]\s*(.*)$',
      caseSensitive: false,
    ).firstMatch(line);
    if (m != null) return m.group(2)!.trim();
  }
  return s.split('\n').first.trim();
}

/// One stored credential: its fields, Reveal and Copy behind the PIN, Edit and Delete.
class StoreCredentialDetail extends StatefulWidget {
  const StoreCredentialDetail({
    super.key,
    required this.client,
    required this.host,
    required this.hostName,
    required this.entry,
    this.lease,
    required this.onChanged,
    this.autoReveal = false,
  });

  final ChatClient client;
  final String? host;
  final String hostName;
  final Map entry;
  final Map? lease;
  final VoidCallback onChanged;

  /// Prompts to unlock and reveal immediately when opened from a chat credential link.
  final bool autoReveal;

  @override
  State<StoreCredentialDetail> createState() => _StoreCredentialDetailState();
}

class _StoreCredentialDetailState extends State<StoreCredentialDetail> {
  String? _value; // revealed
  bool _binary = false;
  bool _busy = false;
  bool _didAutoReveal = false;

  @override
  void initState() {
    super.initState();
    _maybeAutoReveal();
  }

  @override
  void didUpdateWidget(StoreCredentialDetail old) {
    super.didUpdateWidget(old);
    if (old.entry['name'] != widget.entry['name']) {
      _value = null;
      _binary = false;
      _didAutoReveal = false;
      _maybeAutoReveal();
    } else if (widget.autoReveal && !old.autoReveal) {
      _maybeAutoReveal();
    }
  }

  void _maybeAutoReveal() {
    if (!widget.autoReveal || _didAutoReveal) return;
    _didAutoReveal = true;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted && _value == null && !_busy) unawaited(_reveal());
    });
  }

  String get _name => '${widget.entry['name']}';

  /// The value, asking for the PIN while the store is locked.
  Future<String?> _fetch() async {
    Future<String?> once() async {
      final r = await widget.client.hubSecret(widget.host, _name);
      final text = secretText(r.value);
      if (text == null) {
        _binary = true;
        return '';
      }
      return text;
    }

    setState(() => _busy = true);
    try {
      return await once();
    } on ChatError catch (e) {
      if (e.code != 'hub_locked' || !mounted) rethrow;
      setState(() => _busy = false);
      final ok = await unlockHubDevice(
        context,
        client: widget.client,
        host: widget.host,
        hostName: widget.hostName,
      );
      if (!ok) return null;
      widget.onChanged();
      return await once();
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _reveal() async {
    if (_value != null) {
      setState(() => _value = null);
      return;
    }
    try {
      final v = await _fetch();
      if (mounted && v != null) setState(() => _value = v);
    } catch (e) {
      _snack(hubErrorText(e));
    }
  }

  Future<void> _copy(String what, String Function(String) pick) async {
    try {
      final v = _value ?? await _fetch();
      if (v == null || !mounted) return;
      if (_binary) {
        _snack(
          'This value is a binary file; agents read it with covey secret file',
        );
        return;
      }
      await copySecret(context, pick(v), what);
    } catch (e) {
      _snack(hubErrorText(e));
    }
  }

  void _snack(String text) =>
      ScaffoldMessenger.maybeOf(context)
          ?.showSnackBar(SnackBar(content: Text(text)));

  Future<void> _delete() async {
    final yes = await showDialog<bool>(
      context: context,
      builder: (d) => AlertDialog(
        title: Text('Delete $_name?'),
        content: const Text(
          'Its encrypted value is removed from the store. Agents can no longer read it.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(d, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('hub-delete-yes'),
            onPressed: () => Navigator.pop(d, true),
            child: const Text('Delete'),
          ),
        ],
      ),
    );
    if (yes != true) return;
    try {
      await widget.client.hubDeleteSecret(widget.host, _name);
      widget.onChanged();
      if (mounted) Navigator.maybePop(context);
    } catch (e) {
      _snack(hubErrorText(e));
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final e = widget.entry;
    final kind = '${e['kind'] ?? 'token'}';
    final ssh = kind == 'ssh';
    final local = widget.host == null;
    String s(String k) => '${e[k] ?? ''}';
    Widget field(String label, String value, {Widget? trailing}) => Padding(
      padding: EdgeInsets.symmetric(vertical: trailing == null ? 6 : 0),
      child: Row(
        crossAxisAlignment: trailing == null
            ? CrossAxisAlignment.start
            : CrossAxisAlignment.center,
        children: [
          SizedBox(
            width: 76,
            child: Text(label, style: TextStyle(fontSize: 12, color: p.muted)),
          ),
          Expanded(
            child: SelectableText(
              value,
              style: TextStyle(fontFamily: kAgentsMono, color: p.foreground),
            ),
          ),
          ?trailing,
        ],
      ),
    );
    final login = [
      if (s('user').isNotEmpty) '${s('user')}@',
      s('host'),
      if (s('port').isNotEmpty) ':${s('port')}',
    ].join();
    final lease = widget.lease;
    final shown = _value == null
        ? '•••••••• ${_fmtSize((e['size'] as num?)?.toInt() ?? 0)}'
        : _binary
        ? 'Binary, ${_fmtSize((e['size'] as num?)?.toInt() ?? 0)}'
        : _value!;
    return Column(
      key: const ValueKey('hub-store-detail'),
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        Text(
          ssh && s('host').isNotEmpty ? login : _name,
          style: TextStyle(
            fontSize: 18,
            fontWeight: FontWeight.w700,
            color: p.foreground,
          ),
        ),
        const SizedBox(height: 2),
        Row(
          children: [
            Icon(Icons.lock_outline, size: 14, color: p.success),
            const SizedBox(width: 4),
            Expanded(
              child: Text(
                '${hubKinds[kind] ?? kind} · encrypted on '
                '${widget.hostName == 'This device' ? 'this device' : widget.hostName}',
                style: TextStyle(color: p.muted),
              ),
            ),
          ],
        ),
        const SizedBox(height: 10),
        if (ssh) ...[
          field('Host', s('host')),
          field('Port', s('port').isEmpty ? '22' : s('port')),
          field('User', s('user')),
        ],
        if (s('url').isNotEmpty) field('URL', s('url')),
        field(
          ssh ? 'Password' : 'Value',
          shown,
          trailing: local
              ? IconButton(
                  key: const ValueKey('hub-reveal'),
                  tooltip: _value == null ? 'Reveal' : 'Hide',
                  visualDensity: VisualDensity.compact,
                  icon: _busy
                      ? const SizedBox.square(
                          dimension: 16,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : Icon(
                          _value == null
                              ? Icons.visibility_outlined
                              : Icons.visibility_off_outlined,
                          size: 20,
                        ),
                  onPressed: _busy ? null : () => unawaited(_reveal()),
                )
              : null,
        ),
        field('Name', _name),
        if (s('note').isNotEmpty) field('Note', s('note')),
        if (e['rotating'] == true)
          field(
            'Rotating',
            lease == null
                ? 'One device at a time; free now'
                : 'In use on ${lease['holder_name'] ?? lease['holder']} until '
                      '${_clock((lease['until'] as num?)?.toInt() ?? 0)}',
          ),
        if (s('source').isNotEmpty) field('From', s('source')),
        const SizedBox(height: 10),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            if (local && ssh)
              FilledButton.tonalIcon(
                key: const ValueKey('hub-copy-password'),
                onPressed: () => unawaited(_copy('Password', sshPasswordOf)),
                icon: const Icon(Icons.password, size: 18),
                label: const Text('Copy password'),
              ),
            if (local && !ssh)
              FilledButton.tonalIcon(
                key: const ValueKey('hub-copy-value'),
                onPressed: () => unawaited(_copy('Value', (v) => v)),
                icon: const Icon(Icons.copy, size: 18),
                label: const Text('Copy value'),
              ),
            if (ssh && s('host').isNotEmpty)
              OutlinedButton.icon(
                key: const ValueKey('hub-copy-ssh'),
                onPressed: () => unawaited(
                  _copyText(
                    'ssh ${s('port').isEmpty || s('port') == '22' ? '' : '-p ${s('port')} '}$login'
                        .replaceFirst(RegExp(r':\d+$'), ''),
                    'ssh command',
                  ),
                ),
                icon: const Icon(Icons.terminal, size: 18),
                label: const Text('Copy ssh command'),
              ),
            if (local)
              OutlinedButton.icon(
                key: const ValueKey('hub-edit'),
                onPressed: () async {
                  final saved = await showCredentialEditor(
                    context,
                    client: widget.client,
                    host: widget.host,
                    entry: e,
                  );
                  if (saved) {
                    setState(() => _value = null);
                    widget.onChanged();
                  }
                },
                icon: const Icon(Icons.edit_outlined, size: 18),
                label: const Text('Edit'),
              ),
            if (local && lease != null)
              OutlinedButton(
                key: const ValueKey('hub-end-lease'),
                onPressed: () async {
                  try {
                    await widget.client.hubReleaseLease(widget.host, _name);
                    widget.onChanged();
                  } catch (err) {
                    _snack(hubErrorText(err));
                  }
                },
                child: const Text('End the lease'),
              ),
            if (local)
              TextButton.icon(
                key: const ValueKey('hub-delete'),
                style: TextButton.styleFrom(foregroundColor: p.danger),
                onPressed: () => unawaited(_delete()),
                icon: const Icon(Icons.delete_outline, size: 18),
                label: const Text('Delete'),
              ),
          ],
        ),
        const SizedBox(height: 12),
        Text(
          'Agents use it with',
          style: TextStyle(fontSize: 12, color: p.muted),
        ),
        const SizedBox(height: 2),
        SelectableText(
          [
            'covey secret ${ssh
                ? 'ssh'
                : kind == 'env'
                ? 'env'
                : kind == 'keystore' || kind == 'file'
                ? 'file'
                : 'get'}',
            if (!local) '--device ${widget.hostName}',
            _name,
            if (kind == 'env') '-- COMMAND',
          ].join(' '),
          key: const ValueKey('hub-agent-command'),
          style: TextStyle(
            fontFamily: kAgentsMono,
            fontSize: 12,
            color: p.foreground,
          ),
        ),
        if (!local) ...[
          const SizedBox(height: 12),
          Text(
            'Values open on ${widget.hostName} itself. Agents in chats here ask for '
            "that device's PIN when they read it.",
            style: TextStyle(fontSize: 12, color: p.muted),
          ),
        ],
      ],
    );
  }

  Future<void> _copyText(String text, String what) async {
    await Clipboard.setData(ClipboardData(text: text));
    _snack('$what copied');
  }
}

String _fmtSize(int n) => formatBytesHuman(n, binary: false);

String _clock(int ms) {
  if (ms <= 0) return '';
  final t = DateTime.fromMillisecondsSinceEpoch(ms);
  return '${t.hour.toString().padLeft(2, '0')}:${t.minute.toString().padLeft(2, '0')}';
}

/// Adds a credential ([entry] null) or edits one; returns whether it was saved.
Future<bool> showCredentialEditor(
  BuildContext context, {
  required ChatClient client,
  required String? host,
  Map? entry,
  String? initialName,
  String? initialKind,
  List<String>? initialTags,
  bool fixedName = false,
}) async {
  final ok = await showModalBottomSheet<bool>(
    context: context,
    isScrollControlled: true,
    showDragHandle: true,
    builder: (_) => _CredentialEditor(
      fixedName: fixedName,
      client: client,
      host: host,
      entry: entry,
      initialName: initialName,
      initialKind: initialKind,
      initialTags: initialTags,
    ),
  );
  return ok == true;
}

class _CredentialEditor extends StatefulWidget {
  const _CredentialEditor({
    required this.client,
    required this.host,
    this.entry,
    this.initialName,
    this.initialKind,
    this.initialTags,
    this.fixedName = false,
  });

  /// An agent waits for exactly [initialName]: it is shown and not changed.
  final bool fixedName;
  final ChatClient client;
  final String? host;
  final Map? entry;
  final String? initialName;
  final String? initialKind;
  final List<String>? initialTags;

  @override
  State<_CredentialEditor> createState() => _CredentialEditorState();
}

class _CredentialEditorState extends State<_CredentialEditor> {
  late final _name = TextEditingController(
    text: _s('name').isNotEmpty ? _s('name') : (widget.initialName ?? ''),
  );
  late final _host = TextEditingController(text: _s('host'));
  late final _port = TextEditingController(text: _s('port'));
  late final _user = TextEditingController(text: _s('user'));
  late final _url = TextEditingController(text: _s('url'));
  late final _note = TextEditingController(text: _s('note'));
  final _value = TextEditingController();
  late String _kind = _s('kind').isNotEmpty
      ? _s('kind')
      : (widget.initialKind ?? 'token');
  late bool _rotating = widget.entry?['rotating'] == true;
  bool _showValue = false;
  bool _busy = false;
  String? _error;

  String _s(String k) => '${widget.entry?[k] ?? ''}';
  bool get _editing => widget.entry != null;

  @override
  void initState() {
    super.initState();
    if (!_editing && _kind == 'ssh') _fillLogin(_name.text);
  }

  @override
  void dispose() {
    for (final c in [_name, _host, _port, _user, _url, _note, _value]) {
      c.dispose();
    }
    super.dispose();
  }

  Future<void> _save() async {
    final name = _name.text.trim();
    if (!RegExp(r'^[A-Za-z0-9._@:+/-]{1,200}$').hasMatch(name) ||
        name.contains('..') ||
        name.startsWith('/') ||
        name.endsWith('/')) {
      setState(
        () => _error = 'Use letters, digits and . _ - @ / : + in the name',
      );
      return;
    }
    if (!_editing && _value.text.isEmpty) {
      setState(() => _error = 'Enter the value');
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      if (_kind == 'ssh') _fillLogin(name);
      final existingTags = [
        for (final t in (widget.entry?['tags'] as List?) ?? const []) '$t',
      ];
      final tags = existingTags.isNotEmpty
          ? existingTags
          : (widget.initialTags ?? const <String>[]);
      final entry = <String, dynamic>{
        'name': name,
        'kind': _kind,
        if (_host.text.trim().isNotEmpty) 'host': _host.text.trim(),
        if (_port.text.trim().isNotEmpty) 'port': _port.text.trim(),
        if (_user.text.trim().isNotEmpty) 'user': _user.text.trim(),
        if (_url.text.trim().isNotEmpty) 'url': _url.text.trim(),
        if (_note.text.trim().isNotEmpty) 'note': _note.text.trim(),
        if (tags.isNotEmpty) 'tags': tags,
        if (_rotating) 'rotating': true,
        if (_s('file_name').isNotEmpty) 'file_name': _s('file_name'),
        if (_s('source').isNotEmpty) 'source': _s('source'),
      };
      final value = _value.text.isEmpty ? null : utf8.encode(_value.text);
      if (_editing && name != _s('name')) {
        // A rename: the value moves with it.
        final old = await widget.client.hubSecret(widget.host, _s('name'));
        await widget.client.hubPutSecret(
          widget.host,
          entry,
          value ?? old.value,
        );
        await widget.client.hubDeleteSecret(widget.host, _s('name'));
      } else {
        await widget.client.hubPutSecret(widget.host, entry, value);
      }
      if (mounted) Navigator.pop(context, true);
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = hubErrorText(e);
        });
      }
    }
  }

  /// An SSH login named "user@host" or "user@host_port" fills the fields left empty.
  void _fillLogin(String name) {
    final m = RegExp(r'([^/@]+)@([^/@_]+)(?:_(\d+))?$').firstMatch(name);
    if (m == null) return;
    if (_user.text.trim().isEmpty) _user.text = m.group(1)!;
    if (_host.text.trim().isEmpty) _host.text = m.group(2)!;
    if (_port.text.trim().isEmpty && m.group(3) != null) {
      _port.text = m.group(3)!;
    }
  }

  Widget _text(
    TextEditingController c,
    String label, {
    Key? key,
    String? hint,
    TextInputType? type,
    bool readOnly = false,
  }) => Padding(
    padding: const EdgeInsets.only(bottom: 10),
    child: TextField(
      key: key,
      readOnly: readOnly,
      maxLines: readOnly
          ? null
          : 1, // a name that cannot be scrolled is shown in full
      controller: c,
      keyboardType: type,
      decoration: InputDecoration(
        labelText: label,
        hintText: hint,
        isDense: true,
        border: const OutlineInputBorder(),
      ),
    ),
  );

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final ssh = _kind == 'ssh';
    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(20, 0, 20, 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                _editing ? 'Edit credential' : 'Add credential',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 12),
              _text(
                _name,
                'Name',
                key: const ValueKey('hub-edit-name'),
                hint: ssh ? 'ssh-creds/user@host' : 'service/token',
                readOnly: widget.fixedName,
              ),
              DropdownButtonFormField<String>(
                key: const ValueKey('hub-edit-kind'),
                initialValue: hubKinds.containsKey(_kind) ? _kind : 'token',
                isExpanded: true,
                decoration: const InputDecoration(
                  labelText: 'Kind',
                  isDense: true,
                  border: OutlineInputBorder(),
                ),
                items: [
                  for (final k in hubKinds.entries)
                    DropdownMenuItem(value: k.key, child: Text(k.value)),
                ],
                onChanged: (k) => setState(() => _kind = k ?? _kind),
              ),
              const SizedBox(height: 10),
              if (ssh) ...[
                _text(_host, 'Host', key: const ValueKey('hub-edit-host')),
                Row(
                  children: [
                    Expanded(
                      child: _text(
                        _user,
                        'User',
                        key: const ValueKey('hub-edit-user'),
                      ),
                    ),
                    const SizedBox(width: 10),
                    SizedBox(
                      width: 96,
                      child: _text(
                        _port,
                        'Port',
                        hint: '22',
                        type: TextInputType.number,
                      ),
                    ),
                  ],
                ),
              ],
              if (_kind == 'url' || _kind == 'token')
                _text(_url, 'URL (optional)'),
              EnterSubmitField(
                controller: _value,
                onSubmit: () {
                  if (!_busy) unawaited(_save());
                },
                builder: (context, focusNode) => TextField(
                  key: const ValueKey('hub-edit-value'),
                  controller: _value,
                  focusNode: focusNode,
                  obscureText: !_showValue,
                  minLines: 1,
                  maxLines: _showValue ? 8 : 1,
                  keyboardType: TextInputType.multiline,
                  textInputAction: TextInputAction.newline,
                  decoration: InputDecoration(
                    labelText: ssh ? 'Password or private key' : 'Value',
                    hintText: _editing
                        ? 'Leave empty to keep the stored value'
                        : null,
                    isDense: true,
                    border: const OutlineInputBorder(),
                    suffixIcon: IconButton(
                      tooltip: _showValue ? 'Hide' : 'Show',
                      icon: Icon(
                        _showValue
                            ? Icons.visibility_off_outlined
                            : Icons.visibility_outlined,
                      ),
                      onPressed: () => setState(() => _showValue = !_showValue),
                    ),
                  ),
                ),
              ),
              const SizedBox(height: 10),
              _text(_note, 'Note (visible without the PIN)'),
              // Only tokens refresh themselves; logins and passwords stay put.
              if (const {'token', 'key', 'file', 'env'}.contains(_kind))
                SwitchListTile(
                  key: const ValueKey('hub-edit-rotating'),
                  contentPadding: EdgeInsets.zero,
                  value: _rotating,
                  onChanged: (v) => setState(() => _rotating = v),
                  title: const Text('Rotating token'),
                  subtitle: Text(
                    'It refreshes itself (OAuth). One device uses it at a time and writes '
                    'the new token back.',
                    style: TextStyle(fontSize: 12, color: p.muted),
                  ),
                ),
              if (_error != null)
                Padding(
                  padding: const EdgeInsets.only(bottom: 8),
                  child: Text(_error!, style: TextStyle(color: p.danger)),
                ),
              FilledButton(
                key: const ValueKey('hub-edit-save'),
                onPressed: _busy ? null : () => unawaited(_save()),
                child: const Text('Save encrypted'),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// The store's activity log.
class HubActivityPage extends StatelessWidget {
  const HubActivityPage({
    super.key,
    required this.client,
    required this.host,
    required this.hostName,
  });

  final ChatClient client;
  final String? host;
  final String hostName;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Scaffold(
      appBar: AppBar(
        titleSpacing: 0,
        title: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const Text('Credential activity'),
            Text(hostName, style: TextStyle(fontSize: 12, color: p.muted)),
          ],
        ),
      ),
      body: FutureBuilder<List<Map<String, dynamic>>>(
        future: client.hubActivity(host),
        builder: (context, snap) {
          if (snap.hasError) {
            return Center(child: Text(hubErrorText(snap.error!)));
          }
          final list = snap.data;
          if (list == null) {
            return const Center(child: LateProgress());
          }
          if (list.isEmpty) {
            return Center(
              child: Text('Nothing yet', style: TextStyle(color: p.muted)),
            );
          }
          return ListView.separated(
            itemCount: list.length,
            separatorBuilder: (_, _) => Divider(height: 1, color: p.border),
            itemBuilder: (_, i) {
              final a = list[i];
              final t = DateTime.fromMillisecondsSinceEpoch(
                (a['time'] as num?)?.toInt() ?? 0,
              );
              final action = '${a['action']}';
              final (icon, color) = switch (action) {
                'wrong_pin' => (Icons.gpp_bad_outlined, p.danger),
                'unlock' => (Icons.lock_open, p.primary),
                'lock' => (Icons.lock_outline, p.muted),
                'read' => (Icons.visibility_outlined, p.foreground),
                'delete' => (Icons.delete_outline, p.danger),
                _ => (Icons.edit_note, p.muted),
              };
              return ListTile(
                dense: true,
                leading: Icon(icon, color: color, size: 20),
                title: Text(
                  [
                    _actionName(action),
                    if ('${a['name'] ?? ''}'.isNotEmpty) '${a['name']}',
                  ].join(' · '),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
                subtitle: Text(
                  [
                    '${t.year}-${_two(t.month)}-${_two(t.day)} ${_two(t.hour)}:${_two(t.minute)}',
                    if ('${a['device'] ?? ''}'.isNotEmpty)
                      'from ${a['device']}',
                    if (a['chat'] == 'terminal')
                      'a terminal'
                    else if ('${a['chat'] ?? ''}'.isNotEmpty)
                      'chat ${'${a['chat']}'.substring(0, '${a['chat']}'.length.clamp(0, 8))}',
                    if ('${a['detail'] ?? ''}'.isNotEmpty) '${a['detail']}',
                  ].join(' · '),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                ),
              );
            },
          );
        },
      ),
    );
  }
}

String _two(int n) => n.toString().padLeft(2, '0');

String _actionName(String a) => switch (a) {
  'wrong_pin' => 'Wrong PIN',
  'unlock' => 'Unlocked',
  'lock' => 'Locked',
  'read' => 'Read',
  'write' => 'Saved',
  'delete' => 'Deleted',
  'import' => 'Imported',
  'inbox' => 'Encrypted from inbox',
  'setup' => 'Store created',
  'change_pin' => 'PIN changed',
  'release' => 'Lease ended',
  _ => a,
};

/// The kind a credential's name suggests, so that only the value is left to enter.
String credentialKindFor(String name) =>
    name.startsWith('ssh-creds/') ||
        RegExp(r'(^|/)[^/@]+@[^/@]+$').hasMatch(name)
    ? 'ssh'
    : name.endsWith('.env') || name.endsWith('/env')
    ? 'env'
    : 'token';

/// The card a chat shows while its agent waits for the PIN to read a credential, or for the
/// owner to enter one the Agent Hub does not have.
class SecretWaitCard extends StatelessWidget {
  const SecretWaitCard({
    super.key,
    required this.wait,
    required this.agent,
    required this.onEnter,
  });

  final Map wait;
  final String agent;
  final VoidCallback onEnter;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final device = '${wait['device_name'] ?? ''}';
    final add = wait['add'] == true;
    return Container(
      key: const ValueKey('chat-secret-wait'),
      margin: const EdgeInsets.fromLTRB(12, 6, 12, 6),
      padding: const EdgeInsets.fromLTRB(14, 10, 8, 10),
      decoration: BoxDecoration(
        color: p.primary.withValues(alpha: 0.10),
        borderRadius: BorderRadius.circular(14),
        border: Border.all(color: p.primary.withValues(alpha: 0.35)),
      ),
      child: Row(
        children: [
          Icon(Icons.key_outlined, color: p.primary),
          const SizedBox(width: 12),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  add
                      ? '$agent needs a new credential'
                      : '$agent needs a credential',
                  style: TextStyle(
                    fontWeight: FontWeight.w600,
                    color: p.foreground,
                  ),
                ),
                Text(
                  [
                    '${wait['name']}',
                    if (device.isNotEmpty) 'on $device',
                  ].join(' '),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 12,
                    fontFamily: kAgentsMono,
                    color: p.muted,
                  ),
                ),
              ],
            ),
          ),
          const SizedBox(width: 8),
          FilledButton(
            key: const ValueKey('chat-secret-pin'),
            onPressed: onEnter,
            child: Text(add ? 'Add' : 'Enter PIN'),
          ),
        ],
      ),
    );
  }
}
