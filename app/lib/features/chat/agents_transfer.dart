/// Export agents and Import agents: this device's agent seats, profiles and credentials as one file under a passphrase, and back (also from an old Covey's data folder).
library;

import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart';
import '../vaults.dart' show LocalPathPicker;
import 'agents_style.dart';
import 'chat_client.dart';
import 'hub_secrets.dart' show hubErrorText;
import 'provider_mark.dart' show agentDisplayName;

const _slow = Duration(minutes: 3);

/// Asks for a passphrase and a folder, writes the file there and says what is in it.
Future<void> exportAgents(
  BuildContext context,
  ChatClient client,
  CoreBridge core,
) async {
  var pin = false;
  try {
    pin = (await client.hubStore(null))['exists'] == true;
  } catch (_) {
    // The export itself says what is wrong.
  }
  if (!context.mounted) return;
  final done = await showDialog<Map>(
    context: context,
    builder: (_) => _TransferDialog(client: client, core: core, pin: pin),
  );
  if (done != null && context.mounted) await _showResult(context, done);
}

/// Asks for the file or folder, adds what is in it and says what came. Returns whether
/// anything was added.
Future<bool> importAgents(
  BuildContext context,
  ChatClient client,
  CoreBridge core,
) async {
  final picked = await LocalPathPicker.show(
    context,
    core,
    title: 'Agents export or old Covey folder',
  );
  if (picked == null || picked.isEmpty || !context.mounted) return false;
  final done = await showDialog<Map>(
    context: context,
    builder: (_) => _TransferDialog(
      client: client,
      core: core,
      from: picked.first,
      folder: FileSystemEntity.isDirectorySync(picked.first),
    ),
  );
  if (done == null) return false;
  if (context.mounted) await _showResult(context, done, imported: true);
  return ((done['seats'] as List?) ?? const []).isNotEmpty ||
      ((done['credentials'] as num?) ?? 0) > 0;
}

/// The one form of both: an export without [from], else an import of it.
class _TransferDialog extends StatefulWidget {
  const _TransferDialog({
    required this.client,
    required this.core,
    this.pin = false,
    this.from,
    this.folder = false,
  });

  final ChatClient client;
  final CoreBridge core;

  /// This device has a credential store: an export needs its PIN.
  final bool pin;
  final String? from;
  final bool folder;

  @override
  State<_TransferDialog> createState() => _TransferDialogState();
}

class _TransferDialogState extends State<_TransferDialog> {
  final _pass = TextEditingController();
  final _again = TextEditingController();
  final _pin = TextEditingController();
  bool _hidden = true, _busy = false;
  late bool _credentials = widget.pin;
  String? _error;

  bool get _import => widget.from != null;

  @override
  void dispose() {
    _pass.dispose();
    _again.dispose();
    _pin.dispose();
    super.dispose();
  }

  String? get _wrong {
    if (_import) {
      return !widget.folder && _pass.text.isEmpty
          ? 'Enter the passphrase of this file.'
          : null;
    }
    if (_pass.text.length < 8) return 'Use at least 8 characters.';
    if (_pass.text != _again.text) return 'The passphrases do not match.';
    if (widget.pin && _pin.text.length < 4) {
      return 'Enter your credentials PIN.';
    }
    return null;
  }

  Future<void> _go() async {
    if (_busy) return;
    final wrong = _wrong;
    if (wrong != null) {
      setState(() => _error = wrong);
      return;
    }
    String? folder;
    if (!_import) {
      final picked = await LocalPathPicker.show(
        context,
        widget.core,
        title: 'Save the export in',
        pickFolder: true,
      );
      if (picked == null || picked.isEmpty || !mounted) return;
      folder = picked.first;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      final res = _import
          ? await widget.client.importAgents(
              widget.from!,
              passphrase: widget.folder ? null : _pass.text,
            )
          : await widget.client.exportAgents(
              folder!,
              passphrase: _pass.text,
              pin: widget.pin ? _pin.text : null,
              credentials: _credentials,
            );
      if (mounted) Navigator.pop(context, res);
    } catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _error = hubErrorText(e);
        });
      }
    }
  }

  Widget _field(
    String key,
    TextEditingController c,
    String label, {
    bool eye = false,
    bool digits = false,
  }) => Padding(
    padding: const EdgeInsets.only(top: 12),
    child: TextField(
      key: ValueKey(key),
      controller: c,
      obscureText: _hidden,
      autofocus: eye,
      enabled: !_busy,
      keyboardType: digits ? TextInputType.number : null,
      inputFormatters: [if (digits) FilteringTextInputFormatter.digitsOnly],
      onSubmitted: _import ? (_) => unawaited(_go()) : null,
      decoration: InputDecoration(
        labelText: label,
        suffixIcon: eye
            ? IconButton(
                tooltip: _hidden ? 'Show' : 'Hide',
                icon: Icon(_hidden ? Icons.visibility : Icons.visibility_off),
                onPressed: () => setState(() => _hidden = !_hidden),
              )
            : null,
      ),
    ),
  );

  @override
  Widget build(BuildContext context) => AlertDialog(
    key: const ValueKey('agents-transfer'),
    title: Text(_import ? 'Import agents' : 'Export agents'),
    content: SizedBox(
      width: 420,
      child: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              _import
                  ? 'Adds the profiles, seats and credentials of '
                        '“${widget.from!.split('/').last}”. What is already '
                        'here stays as it is.'
                  : 'One encrypted file with the profiles and seats on this '
                        'device. After importing it elsewhere, use each seat '
                        'on one device only: a second one gets signed out.',
            ),
            if (!widget.folder)
              _field('transfer-pass', _pass, 'Passphrase', eye: true),
            if (!_import) ...[
              _field('transfer-again', _again, 'Repeat passphrase'),
              if (widget.pin) ...[
                _field('transfer-pin', _pin, 'Credentials PIN', digits: true),
                CheckboxListTile(
                  key: const ValueKey('transfer-credentials'),
                  contentPadding: EdgeInsets.zero,
                  value: _credentials,
                  onChanged: _busy
                      ? null
                      : (v) => setState(() => _credentials = v == true),
                  title: const Text('Include credentials'),
                ),
              ],
            ],
            if (_error != null)
              Padding(
                padding: const EdgeInsets.only(top: 10),
                child: Text(
                  _error!,
                  key: const ValueKey('transfer-error'),
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
              ),
          ],
        ),
      ),
    ),
    actions: [
      TextButton(
        onPressed: _busy ? null : () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        key: const ValueKey('transfer-go'),
        onPressed: _busy ? null : () => unawaited(_go()),
        child: _busy
            ? const SizedBox.square(
                dimension: 18,
                child: CircularProgressIndicator(strokeWidth: 2),
              )
            : Text(_import ? 'Import' : 'Choose folder'),
      ),
    ],
  );
}

String _count(int n, String one) => '$n $one${n == 1 ? '' : 's'}';

/// "codex/work" as "Codex · work".
String _seat(String label) {
  final at = label.indexOf('/');
  return at < 0
      ? label
      : '${agentDisplayName(label.substring(0, at))} · ${label.substring(at + 1)}';
}

Future<void> _showResult(
  BuildContext context,
  Map res, {
  bool imported = false,
}) {
  final seats = [for (final s in (res['seats'] as List?) ?? const []) '$s'];
  final skipped = [for (final s in (res['skipped'] as List?) ?? const []) '$s'];
  final credentials = (res['credentials'] as num?)?.toInt() ?? 0;
  final kept = (res['kept'] as num?)?.toInt() ?? 0;
  final p = AgentsPalette.of(context);
  final lines = [
    if (res['path'] != null) 'Saved as ${res['path']}',
    if (seats.isEmpty && credentials == 0 && imported) 'Nothing new to add.',
    if (credentials > 0) _count(credentials, 'credential'),
    if (kept > 0) '${_count(kept, 'credential')} already here',
    if (res['needs_store'] == true)
      'Its credentials were not added, because this device has no PIN yet. '
          'Set one in Agent Hub → Credentials, then import the file again.',
  ];
  return showDialog<void>(
    context: context,
    builder: (context) => AlertDialog(
      key: const ValueKey('transfer-result'),
      title: Text(imported ? 'Agents imported' : 'Agents exported'),
      content: SizedBox(
        width: 420,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              for (final s in seats)
                Padding(
                  padding: const EdgeInsets.only(bottom: 4),
                  child: Text(_seat(s)),
                ),
              for (final l in lines)
                Padding(padding: const EdgeInsets.only(top: 8), child: Text(l)),
              if (skipped.isNotEmpty) ...[
                const SizedBox(height: 12),
                Text(
                  imported ? 'Not added' : 'Not in the file',
                  style: Theme.of(context).textTheme.labelLarge,
                ),
                for (final s in skipped)
                  Padding(
                    padding: const EdgeInsets.only(top: 4),
                    child: Text(_seat(s), style: TextStyle(color: p.muted)),
                  ),
              ],
            ],
          ),
        ),
      ),
      actions: [
        FilledButton(
          key: const ValueKey('transfer-done'),
          onPressed: () => Navigator.pop(context),
          child: const Text('Done'),
        ),
      ],
    ),
  );
}

/// The two calls, answered by this device's own agent only.
extension AgentsTransferClient on ChatClient {
  Future<Map> exportAgents(
    String folder, {
    required String passphrase,
    String? pin,
    bool credentials = false,
  }) async => await request(
    'POST',
    null,
    '/agents/export',
    body: {
      'folder': folder,
      'passphrase': passphrase,
      'pin': ?pin,
      'secrets': credentials,
    },
    timeout: _slow,
  ) as Map;

  Future<Map> importAgents(String path, {String? passphrase}) async =>
      await request(
        'POST',
        null,
        '/agents/import',
        body: {'path': path, 'passphrase': ?passphrase},
        timeout: _slow,
      ) as Map;
}
