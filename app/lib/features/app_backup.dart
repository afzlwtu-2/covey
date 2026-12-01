import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'vaults.dart' show LocalPathPicker;

/// Backs up Covey's own data (identity, pairings, access rules, SSH logins,
/// settings, vault list and password vaults, shares, sync and private network
/// state) to one encrypted file, and restores it after a reinstall.
Future<void> backUpAppData(BuildContext context, CoreBridge core) async {
  final choice = await showDialog<(String, bool)>(
    context: context,
    builder: (_) => const _BackupDialog(),
  );
  if (choice == null || !context.mounted) return;
  final (passphrase, received) = choice;
  final messenger = ScaffoldMessenger.maybeOf(context);
  try {
    Map? report;
    if (Platform.isAndroid) {
      report = await LocalCore.channel.invokeMapMethod<String, dynamic>(
        'appBackupCreate',
        {'passphrase': passphrase, 'received': received},
      );
    } else {
      final folder = await LocalPathPicker.show(
        context,
        core,
        title: 'Save the backup in',
        pickFolder: true,
      );
      if (folder == null || folder.isEmpty) return;
      final stamp = DateTime.now()
          .toUtc()
          .toIso8601String()
          .replaceAll(RegExp(r'[-:]'), '')
          .substring(0, 15);
      final path = '${folder.first}/covey-backup-$stamp.coveybak';
      report = await core.run([
        'app-backup',
        'create',
        '--out',
        path,
        if (received) '--received',
      ], input: '$passphrase\n') as Map;
      report = {...report, 'path': path};
    }
    if (report == null) return;
    messenger?.showSnackBar(
      SnackBar(
        duration: const Duration(seconds: 8),
        content: Text(
          'Backup saved and verified (XXH64 ${report['xxh64']}). '
          'Keep the passphrase: without it the backup cannot be opened.',
        ),
      ),
    );
  } catch (e) {
    messenger?.showSnackBar(SnackBar(content: Text(_message(e))));
  }
}

Future<void> restoreAppData(BuildContext context, CoreBridge core) async {
  final passphrase = await showDialog<String>(
    context: context,
    builder: (_) => const _RestoreDialog(),
  );
  if (passphrase == null || !context.mounted) return;
  final messenger = ScaffoldMessenger.maybeOf(context);
  String? linuxPath;
  if (!Platform.isAndroid) {
    final picked = await LocalPathPicker.show(
      context,
      core,
      title: 'Choose the backup file',
    );
    if (picked == null || picked.isEmpty || !context.mounted) return;
    linuxPath = picked.first;
  }
  Future<Map?> attempt({bool allowOther = false, bool reuse = false}) async {
    if (Platform.isAndroid) {
      return LocalCore.channel.invokeMapMethod<String, dynamic>(
        'appBackupRestore',
        {
          'passphrase': passphrase,
          'allow_other_device': allowOther,
          'reuse': reuse,
        },
      );
    }
    return await core.run([
          'app-backup',
          'restore',
          '--in',
          linuxPath!,
          '--stop-agent',
          if (allowOther) '--allow-other-device',
        ], input: '$passphrase\n')
        as Map;
  }

  try {
    Map? result;
    try {
      result = await attempt();
    } catch (e) {
      if (!_isOtherDevice(e) || !context.mounted) rethrow;
      final ok = await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: const Text('Backup from another device'),
          content: const Text(
            'This backup was made on a different device. Restoring it gives '
            'this device that device’s identity, pairings and network keys. '
            'Only continue if you are moving to this device and will stop '
            'using the old one; otherwise both would claim to be the same '
            'device.',
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(context, true),
              child: const Text('Restore anyway'),
            ),
          ],
        ),
      );
      if (ok != true) return;
      result = await attempt(allowOther: true, reuse: true);
    }
    if (result == null) return;
    messenger?.showSnackBar(
      SnackBar(
        duration: const Duration(seconds: 10),
        content: Text(
          Platform.isAndroid
              ? 'Restored. Covey restarts now with the restored data.'
              : 'Restored. Close and reopen Covey to load the restored data.',
        ),
      ),
    );
  } catch (e) {
    messenger?.showSnackBar(SnackBar(content: Text(_message(e))));
  }
}

bool _isOtherDevice(Object e) =>
    (e is PlatformException && e.code == 'other_device') ||
    '$e'.contains('other_device');

String _message(Object e) {
  var text = e is PlatformException ? (e.message ?? e.code) : '$e';
  try {
    final decoded = jsonDecode(text);
    if (decoded is Map && decoded['message'] is String) {
      text = decoded['message'] as String;
    }
  } catch (_) {}
  for (final code in [
    'wrong_passphrase: ',
    'not_backup: ',
    'other_device: ',
    'agent_running: ',
  ]) {
    text = text.replaceFirst(code, '');
  }
  return text.replaceFirst('Exception: ', '').replaceFirst('Bad state: ', '');
}

class _BackupDialog extends StatefulWidget {
  const _BackupDialog();
  @override
  State<_BackupDialog> createState() => _BackupDialogState();
}

class _BackupDialogState extends State<_BackupDialog> {
  final pass = TextEditingController(), again = TextEditingController();
  bool received = false, obscure = true;
  String? error;

  @override
  void dispose() {
    pass.dispose();
    again.dispose();
    super.dispose();
  }

  void submit() {
    if (pass.text.length < 8) {
      setState(() => error = 'Use at least 8 characters.');
    } else if (pass.text != again.text) {
      setState(() => error = 'The passphrases do not match.');
    } else if (pass.text.contains('\n')) {
      setState(() => error = 'The passphrase cannot contain a line break.');
    } else {
      Navigator.pop(context, (pass.text, received));
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    key: const ValueKey('app-backup-dialog'),
    title: const Text('Back up Covey data'),
    content: SizedBox(
      width: 420,
      child: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const Text(
              'One encrypted file with this device’s identity and pairings, '
              'access rules, SSH logins, settings, vault list and password '
              'vaults, shares, sync setup and Tailscale/WireGuard state. '
              'Restore it after reinstalling to keep every pairing. Termux '
              'Home has its own backup in Termux settings; vaults stored in '
              'shared storage stay where they are.',
            ),
            TextField(
              key: const ValueKey('app-backup-passphrase'),
              controller: pass,
              obscureText: obscure,
              autofocus: true,
              decoration: InputDecoration(
                labelText: 'Backup passphrase',
                suffixIcon: IconButton(
                  tooltip: obscure ? 'Show' : 'Hide',
                  icon: Icon(
                    obscure ? Icons.visibility : Icons.visibility_off,
                  ),
                  onPressed: () => setState(() => obscure = !obscure),
                ),
              ),
            ),
            TextField(
              key: const ValueKey('app-backup-passphrase-again'),
              controller: again,
              obscureText: obscure,
              decoration: const InputDecoration(labelText: 'Repeat passphrase'),
            ),
            CheckboxListTile(
              contentPadding: EdgeInsets.zero,
              value: received,
              onChanged: (v) => setState(() => received = v == true),
              title: const Text('Include received and deleted files'),
              subtitle: const Text(
                'Downloads, Quick Share inbox and Recycle Bin. Can be large.',
              ),
            ),
            if (error != null)
              Text(
                error!,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
          ],
        ),
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        key: const ValueKey('app-backup-submit'),
        onPressed: submit,
        child: const Text('Choose where to save'),
      ),
    ],
  );
}

class _RestoreDialog extends StatefulWidget {
  const _RestoreDialog();
  @override
  State<_RestoreDialog> createState() => _RestoreDialogState();
}

class _RestoreDialogState extends State<_RestoreDialog> {
  final pass = TextEditingController();
  bool obscure = true;

  @override
  void dispose() {
    pass.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    key: const ValueKey('app-restore-dialog'),
    title: const Text('Restore Covey data'),
    content: SizedBox(
      width: 420,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          const Text(
            'Replaces this installation’s identity, pairings, settings, '
            'vaults list, password vaults, shares and network state with the '
            'backup. The current data is kept in a .pre-restore folder until '
            'the next restore. Covey stops its connections while restoring '
            'and restarts afterwards.',
          ),
          TextField(
            key: const ValueKey('app-restore-passphrase'),
            controller: pass,
            obscureText: obscure,
            autofocus: true,
            decoration: InputDecoration(
              labelText: 'Backup passphrase',
              suffixIcon: IconButton(
                tooltip: obscure ? 'Show' : 'Hide',
                icon: Icon(obscure ? Icons.visibility : Icons.visibility_off),
                onPressed: () => setState(() => obscure = !obscure),
              ),
            ),
          ),
        ],
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        key: const ValueKey('app-restore-submit'),
        onPressed: () => pass.text.isEmpty
            ? null
            : Navigator.pop(context, pass.text),
        child: const Text('Choose backup file'),
      ),
    ],
  );
}

/// Whether the old DeviceBridge app (dev.devicebridge.devicebridge) is
/// installed on this Android device.
Future<bool> legacyAppPresent() async {
  if (!Platform.isAndroid) return false;
  try {
    return await LocalCore.channel.invokeMethod<bool>('legacyAppPresent') ??
        false;
  } on PlatformException {
    return false;
  }
}

/// Root: moves identity, pairings, settings, vaults, network state and
/// optionally Termux Home from the old DeviceBridge app into Covey.
Future<void> moveFromOldApp(BuildContext context) async {
  var termux = true;
  final ok = await showDialog<bool>(
    context: context,
    builder: (context) => StatefulBuilder(
      builder: (context, setState) => AlertDialog(
        key: const ValueKey('legacy-import-dialog'),
        title: const Text('Move data from DeviceBridge'),
        content: SizedBox(
          width: 420,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              const Text(
                'Covey copies the old app’s identity, pairings, access rules, '
                'SSH logins, settings, vaults, shares and network state, so '
                'paired devices keep working. The old app is stopped first. '
                'Needs Root, because Android keeps each app’s data private. '
                'Covey’s current data is kept in a .pre-restore folder, and '
                'Covey restarts when done. Then uninstall the old app.',
              ),
              CheckboxListTile(
                contentPadding: EdgeInsets.zero,
                value: termux,
                onChanged: (v) => setState(() => termux = v == true),
                title: const Text('Also move Termux Home'),
                subtitle: const Text(
                  'Home folder files; reinstall Termux packages afterwards.',
                ),
              ),
            ],
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('legacy-import-start'),
            onPressed: () => Navigator.pop(context, true),
            child: const Text('Move data'),
          ),
        ],
      ),
    ),
  );
  if (ok != true || !context.mounted) return;
  final messenger = ScaffoldMessenger.maybeOf(context);
  messenger?.showSnackBar(
    const SnackBar(content: Text('Moving data from DeviceBridge…')),
  );
  try {
    final result = await LocalCore.channel.invokeMapMethod<String, dynamic>(
      'appBackupImportLegacy',
      {'termux': termux},
    );
    if (result == null) return;
    messenger?.showSnackBar(
      SnackBar(
        duration: const Duration(seconds: 10),
        content: Text(
          'Moved${result['termux_moved'] == true ? ', including Termux Home' : ''}. '
          'Covey restarts now. Uninstall the old DeviceBridge app afterwards.',
        ),
      ),
    );
  } catch (e) {
    messenger?.showSnackBar(SnackBar(content: Text(_message(e))));
  }
}
