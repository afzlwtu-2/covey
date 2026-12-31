import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/debug_trace.dart';
import '../core/ui_helpers.dart';
import 'addons.dart';

/// SSH names: `ssh NAME`, `ssh NAME.covey` and `covey ssh NAME` reach a paired device
/// through the Covey agent, without Tailscale or DNS. A device sets its own name; a name
/// set here for another device stands in until that device sets one.
class SshNames {
  static Future<Map<String, dynamic>> report(CoreBridge core) async =>
      Map<String, dynamic>.from(await core.run(['ssh-names']) as Map);

  static Future<Map<String, dynamic>> setSelf(
    CoreBridge core,
    String name,
  ) async => Map<String, dynamic>.from(
    await core.run(['ssh-name', 'self', name.trim()]) as Map,
  );

  static Future<Map<String, dynamic>> setPeer(
    CoreBridge core,
    String peerId,
    String name,
  ) async => Map<String, dynamic>.from(
    await core.run(['ssh-name', 'set', peerId, name.trim()]) as Map,
  );

  static Future<Map<String, dynamic>> configStatus(CoreBridge core) async =>
      Map<String, dynamic>.from(
        await core.run(['ssh-config', 'status']) as Map,
      );

  static Future<void> setConfig(CoreBridge core, bool on) =>
      core.run(['ssh-config', on ? 'on' : 'off']);

  static final _valid = RegExp(r'^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$');

  /// null when [name] is empty (clears) or valid.
  static String? validate(String name) {
    final clean = name.trim().toLowerCase();
    if (clean.isEmpty || _valid.hasMatch(clean)) return null;
    return 'Use lowercase letters, digits and hyphens (up to 63)';
  }

  static String describeConflict(Map conflict) {
    final owners = (conflict['owners'] as List? ?? const [])
        .whereType<Map>()
        .map((o) => o['self'] == true ? 'this device' : '${o['name']}')
        .toSet()
        .toList();
    return '“${conflict['name']}” is used by ${owners.join(' and ')}';
  }

  static bool _warned = false;

  /// Once per start: on Linux keep ~/.ssh/config's names current, then warn about any SSH
  /// name that two devices claim.
  static Future<void> checkOnStart(
    BuildContext context,
    CoreBridge core,
  ) async {
    if (_warned) return;
    _warned = true;
    // Without Remote terminal nothing here opens SSH, and there is no place to rename one.
    final addons = Addons.of(core);
    await addons.load();
    if (!addons.has('terminal') || !context.mounted) return;
    if (Platform.isLinux) {
      try {
        await core.run(['ssh-config', 'sync']);
      } catch (error) {
        DebugTrace.logCore('SSH names', 'config sync failed: $error');
      }
    }
    List conflicts;
    try {
      conflicts = (await report(core))['conflicts'] as List? ?? const [];
    } catch (error) {
      DebugTrace.logCore('SSH names', 'report failed: $error');
      return;
    }
    if (conflicts.isEmpty || !context.mounted) return;
    final messenger = ScaffoldMessenger.maybeOf(context);
    if (messenger == null) return;
    final text = conflicts.whereType<Map>().map(describeConflict).join('; ');
    // A short notice: the conflict itself stays listed under SSH names until it is fixed.
    messenger.showSnackBar(
      SnackBar(
        key: const ValueKey('ssh-name-conflict-banner'),
        duration: const Duration(seconds: 4),
        content: Text(
          'SSH name conflict: $text. Rename one under Networks → Services → SSH names.',
        ),
      ),
    );
  }
}

/// Opens Linux terminals in the user's own tmux rather than inside the Covey window.
class ExternalTerminal {
  static const enabledKey = 'linux_external_terminal';
  static const emulatorKey = 'linux_terminal_emulator';

  static Future<bool> enabled(CoreBridge core) async {
    if (!Platform.isLinux || core is! LocalCore) return false;
    try {
      return (await core.appSettings())[enabledKey] != false;
    } catch (_) {
      return true;
    }
  }

  /// The tmux window it opened, or null when tmux is not installed.
  static Future<Map<String, dynamic>?> open(
    CoreBridge core, {
    Map<String, dynamic>? remote,
    String? dir,
  }) async {
    var emulator = '';
    try {
      emulator = '${(await core.appSettings())[emulatorKey] ?? ''}'.trim();
    } catch (_) {}
    final trimmedDir = dir?.trim() ?? '';
    try {
      final result = await core.run(
        ['terminal-open', '-'],
        input: jsonEncode({
          'remote': ?remote,
          if (trimmedDir.isNotEmpty) 'dir': trimmedDir,
          if (emulator.isNotEmpty) 'emulator': emulator,
        }),
      );
      return Map<String, dynamic>.from(result as Map);
    } catch (error) {
      if ('$error'.contains('tmux is not installed')) return null;
      rethrow;
    }
  }
}

/// This device's own SSH name and, on Linux, the ~/.ssh/config switch. Lives in the SSH
/// card under Networks → Services.
class SshNameSettings extends StatefulWidget {
  const SshNameSettings({super.key, required this.core});
  final CoreBridge core;

  @override
  State<SshNameSettings> createState() => _SshNameSettingsState();
}

class _SshNameSettingsState extends State<SshNameSettings> {
  Map<String, dynamic>? _report;
  Map<String, dynamic>? _config;
  String? _error;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final report = await SshNames.report(widget.core);
      final config = Platform.isLinux
          ? await SshNames.configStatus(widget.core)
          : null;
      if (!mounted) return;
      setState(() {
        _report = report;
        _config = config;
        _error = null;
      });
    } catch (error) {
      if (mounted) setState(() => _error = plainError(error));
    }
  }

  Map get _self => (_report?['self'] as Map?) ?? const {};

  Future<void> _editSelf() async {
    final current = '${_self['ssh_name'] ?? ''}';
    final name = await promptSshName(
      context,
      title: 'SSH name of this device',
      initial: current,
      hint: (_self['automatic'] as List?)?.firstOrNull as String?,
      help:
          'Paired devices reach this device with ssh NAME (or NAME.covey) through Covey, '
          'and it replaces any name they set for it. Leave empty to use the device name.',
    );
    if (name == null || name == current) return;
    try {
      await SshNames.setSelf(widget.core, name);
    } catch (error) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(plainError(error))));
      }
    }
    await _load();
  }

  @override
  Widget build(BuildContext context) {
    final conflicts = (_report?['conflicts'] as List? ?? const [])
        .whereType<Map>()
        .toList();
    final peers = (_report?['peers'] as List? ?? const [])
        .whereType<Map>()
        .where((p) => (p['reachable'] as List?)?.isNotEmpty == true)
        .toList();
    final selfName = '${_self['ssh_name'] ?? ''}';
    final automatic = (_self['automatic'] as List?)?.firstOrNull;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        ListTile(
          key: const ValueKey('ssh-name-self'),
          leading: const Icon(Icons.badge_outlined),
          title: const Text('SSH name of this device'),
          subtitle: Text(
            _error ??
                (selfName.isNotEmpty
                    ? 'ssh $selfName from paired devices'
                    : automatic != null
                    ? 'Not set · paired devices can use ssh $automatic'
                    : 'Not set'),
          ),
          trailing: const Icon(Icons.edit_outlined),
          onTap: _report == null ? null : _editSelf,
        ),
        for (final conflict in conflicts)
          ListTile(
            leading: Icon(
              Icons.warning_amber_rounded,
              color: Theme.of(context).colorScheme.error,
            ),
            title: Text(SshNames.describeConflict(conflict)),
            subtitle: const Text('ssh by this name reaches none of them'),
          ),
        if (_config != null && _config!['supported'] == true)
          SwitchListTile(
            key: const ValueKey('ssh-name-user-config'),
            secondary: const Icon(Icons.settings_ethernet),
            title: const Text('Use these names in my ssh config'),
            subtitle: Text(
              _config!['enabled'] == true
                  ? 'Your ~/.ssh/config includes Covey’s names. NAME.covey always goes '
                        'through Covey; a plain NAME does when nothing else resolves it '
                        '(for example without Tailscale).'
                  : 'Off · covey ssh NAME still works',
            ),
            value: _config!['enabled'] == true,
            onChanged: (value) async {
              await SshNames.setConfig(widget.core, value);
              await _load();
            },
          ),
        if (peers.isNotEmpty)
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
            child: Text(
              peers
                  .map(
                    (p) =>
                        '${p['name']}: ${(p['reachable'] as List).join(', ')}',
                  )
                  .join('\n'),
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ),
      ],
    );
  }
}

/// A paired device's SSH name in its details: the name it set, or the stand-in set here.
class PeerSshNameTile extends StatefulWidget {
  const PeerSshNameTile({
    super.key,
    required this.core,
    required this.peerId,
    required this.deviceName,
  });
  final CoreBridge core;
  final String peerId;
  final String deviceName;

  @override
  State<PeerSshNameTile> createState() => _PeerSshNameTileState();
}

class _PeerSshNameTileState extends State<PeerSshNameTile> {
  Map? _entry;
  List<Map> _conflicts = const [];

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final report = await SshNames.report(widget.core);
      if (!mounted) return;
      final entry = (report['peers'] as List? ?? const [])
          .whereType<Map>()
          .where((p) => p['id'] == widget.peerId)
          .firstOrNull;
      setState(() {
        _entry = entry;
        _conflicts = (report['conflicts'] as List? ?? const [])
            .whereType<Map>()
            .where(
              (c) => (c['owners'] as List? ?? const []).whereType<Map>().any(
                (o) => o['id'] == widget.peerId,
              ),
            )
            .toList();
      });
    } catch (_) {}
  }

  Future<void> _edit() async {
    final entry = _entry;
    if (entry == null) return;
    final local = '${entry['local'] ?? ''}';
    final advertised = '${entry['advertised'] ?? ''}';
    final name = await promptSshName(
      context,
      title: 'SSH name for ${widget.deviceName}',
      initial: local,
      hint: (entry['automatic'] as List?)?.firstOrNull as String?,
      help: advertised.isNotEmpty
          ? '${widget.deviceName} set its own name, $advertised, which is used instead of this one.'
          : 'Used on this device until ${widget.deviceName} sets its own SSH name. '
                'Leave empty to use the device name.',
    );
    if (name == null || name == local) return;
    try {
      await SshNames.setPeer(widget.core, widget.peerId, name);
    } catch (error) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(plainError(error))));
      }
    }
    await _load();
  }

  @override
  Widget build(BuildContext context) {
    final entry = _entry;
    if (entry == null) return const SizedBox.shrink();
    final reachable = (entry['reachable'] as List? ?? const []).join(', ');
    final source = switch (entry['source']) {
      'device' => 'set by ${widget.deviceName}',
      'local' => 'set here until ${widget.deviceName} sets one',
      _ => 'from the device name',
    };
    final superseded = entry['local_superseded'] == true
        ? '\nYour name ${entry['local']} is replaced by ${entry['advertised']}.'
        : '';
    final conflict = _conflicts.isEmpty
        ? ''
        : '\n${_conflicts.map(SshNames.describeConflict).join('; ')}';
    return Card(
      margin: const EdgeInsets.only(bottom: 12),
      child: ListTile(
        key: ValueKey('peer-ssh-name-${widget.peerId}'),
        leading: const Icon(Icons.terminal),
        title: Text(
          reachable.isEmpty ? 'No usable SSH name' : 'ssh $reachable',
        ),
        subtitle: Text('SSH name $source$superseded$conflict'),
        trailing: const Icon(Icons.edit_outlined),
        onTap: _edit,
      ),
    );
  }
}

Future<String?> promptSshName(
  BuildContext context, {
  required String title,
  required String initial,
  required String help,
  String? hint,
}) {
  var draft = initial;
  String? error;
  return showDialog<String>(
    context: context,
    builder: (context) => StatefulBuilder(
      builder: (context, setDialog) {
        void submit() {
          final problem = SshNames.validate(draft);
          if (problem != null) {
            setDialog(() => error = problem);
            return;
          }
          Navigator.pop(context, draft.trim().toLowerCase());
        }

        return AlertDialog(
          title: Text(title),
          content: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              TextFormField(
                key: const ValueKey('ssh-name-input'),
                initialValue: initial,
                autofocus: true,
                decoration: InputDecoration(hintText: hint, errorText: error),
                onChanged: (value) => draft = value,
                onFieldSubmitted: (_) => submit(),
              ),
              const SizedBox(height: 12),
              Text(help, style: Theme.of(context).textTheme.bodySmall),
            ],
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: const Text('Cancel'),
            ),
            FilledButton(onPressed: submit, child: const Text('Save')),
          ],
        );
      },
    ),
  );
}
