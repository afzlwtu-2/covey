import 'dart:async';
import 'dart:convert';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/screen_cache.dart';
import 'folder_name_dialog.dart';
import 'media_viewer.dart';

/// Unlocked vault keys stay in this process only and are dropped after
/// [idleLock] without vault activity, on Lock, or when the app exits.
class VaultSession {
  static const idleLock = Duration(minutes: 10);
  static final Map<String, String> _keys = {};

  /// Password vaults that are open but not written to disk yet, by session
  /// ID. They hold the password until something is added to them.
  static final Map<String, String> _pending = {};

  /// A pending session ID maps to the real vault ID once it is written.
  static final Map<String, String> _aliases = {};
  static int _sessions = 0;
  static Timer? _timer;
  static final ValueNotifier<int> changes = ValueNotifier(0);

  static String resolve(String id) {
    for (var i = 0; i < 8 && _aliases.containsKey(id); i++) {
      id = _aliases[id]!;
    }
    return id;
  }

  static String? key(String id) {
    final k = _keys[resolve(id)];
    if (k != null) touch();
    return k;
  }

  static bool isPending(String id) => _pending.containsKey(resolve(id));

  static bool isUnlocked(String id) =>
      _keys.containsKey(resolve(id)) || isPending(id);

  static void store(String id, String key) {
    _keys[id] = key;
    touch();
    changes.value++;
  }

  /// Opens a password vault that is not on disk yet.
  static String storePending(String password) {
    final id = 'pending-${++_sessions}';
    _pending[id] = password;
    touch();
    changes.value++;
    return id;
  }

  static String? pendingPassword(String id) => _pending[resolve(id)];

  static void replacePendingPassword(String id, String password) {
    if (_pending.containsKey(resolve(id))) _pending[resolve(id)] = password;
  }

  /// Moves an open session to the vault's new ID: after a pending vault is
  /// written, or after a password change renames its folder.
  static void materialized(String previousId, String id, String key) {
    _pending.remove(previousId);
    _keys.remove(previousId);
    if (previousId != id) {
      _aliases[previousId] = id;
      // Media opened under the old ID must not stay readable through it.
      MediaUrls.onVaultLock?.call(previousId);
    }
    _keys[id] = key;
    touch();
  }

  static void touch() {
    _timer?.cancel();
    if (_keys.isNotEmpty || _pending.isNotEmpty) {
      _timer = Timer(idleLock, lockAll);
    }
  }

  static void lock(String id) {
    final real = resolve(id);
    _keys.remove(real);
    _pending.remove(real);
    _aliases.removeWhere((k, _) => resolve(k) == real);
    MediaUrls.onVaultLock?.call(real);
    if (_keys.isEmpty && _pending.isEmpty) _timer?.cancel();
    changes.value++;
  }

  static void lockAll() {
    _keys.clear();
    _pending.clear();
    _aliases.clear();
    MediaUrls.onVaultLock?.call(null);
    _timer?.cancel();
    changes.value++;
  }
}

class VaultApi {
  VaultApi(this.core);
  final CoreBridge core;

  Future<dynamic> call(String op, [Map<String, dynamic>? body]) =>
      core.run(['vault', op], input: body == null ? null : jsonEncode(body));

  Future<List<Map<String, dynamic>>> list() async =>
      (await call('list') as List)
          .map((e) => Map<String, dynamic>.from(e as Map))
          .toList();

  /// Calls an operation that needs the unlocked key. A password vault that
  /// is not on disk yet lists as empty and is written by its first change.
  Future<dynamic> unlocked(
    String id,
    String op,
    Map<String, dynamic> body,
  ) async {
    if (VaultSession.isPending(id)) {
      switch (op) {
        case 'ls':
          return {'entries': const []};
        case 'import' || 'mkdir':
          await _materialize(id);
        default:
          throw StateError('That item no longer exists.');
      }
    }
    final key = VaultSession.key(id);
    if (key == null) throw StateError('The vault is locked.');
    return call(op, {...body, 'id': VaultSession.resolve(id), 'key': key});
  }

  Future<void> _materialize(String pendingId) async {
    final password = VaultSession.pendingPassword(pendingId);
    if (password == null) throw StateError('The vault is locked.');
    final result = await call('materialize', {'passphrase': password}) as Map;
    VaultSession.materialized(
      VaultSession.resolve(pendingId),
      result['id'] as String,
      result['key'] as String,
    );
  }

  /// Opens the password vault for [password]: its contents when it exists,
  /// otherwise an empty vault that is created when something is added.
  /// Returns the session ID.
  Future<String> openWithPassword(String password) async {
    final result = await call('open', {'passphrase': password}) as Map;
    final id = '${result['id'] ?? ''}';
    if (id.isEmpty) return VaultSession.storePending(password);
    VaultSession.store(id, result['key'] as String);
    return id;
  }

  Future<List<Map<String, dynamic>>> ls(String id, String path) async {
    final result = await unlocked(id, 'ls', {'path': path}) as Map;
    return (result['entries'] as List)
        .map((e) => Map<String, dynamic>.from(e as Map))
        .toList();
  }
}

String _summary(Map result) {
  final parts = <String>[
    '${result['files']} file${result['files'] == 1 ? '' : 's'}',
    if ((result['folders'] as int? ?? 0) > 0) '${result['folders']} folders',
    humanBytes(result['bytes'] as int? ?? 0),
    if ((result['skipped'] as int? ?? 0) > 0)
      '${result['skipped']} links or special files skipped',
  ];
  return parts.join(' · ');
}

/// Asks for the passphrase and stores the unlocked key. Returns success.
Future<bool> unlockVault(
  BuildContext context,
  CoreBridge core,
  Map<String, dynamic> vault,
) async {
  if (VaultSession.isUnlocked('${vault['id']}')) return true;
  final ok = await showDialog<bool>(
    context: context,
    builder: (_) => _PassphraseDialog(
      title: 'Unlock ${vault['name']}',
      action: 'Unlock',
      onSubmit: (passphrase, _) async {
        final result = await VaultApi(
          core,
        ).call('unlock', {'id': vault['id'], 'passphrase': passphrase}) as Map;
        VaultSession.store('${vault['id']}', result['key'] as String);
      },
    ),
  );
  return ok == true;
}

/// The core reports errors as JSON inside a PlatformException; show only
/// its message.
String _readableError(Object e) {
  var text = e is PlatformException ? (e.message ?? e.code) : '$e';
  try {
    final decoded = jsonDecode(text);
    if (decoded is Map && decoded['message'] is String) {
      text = decoded['message'] as String;
    }
  } catch (_) {}
  return text.replaceFirst('Exception: ', '').replaceFirst('Bad state: ', '');
}

class _PassphraseDialog extends StatefulWidget {
  const _PassphraseDialog({
    required this.title,
    required this.action,
    required this.onSubmit,
    this.confirm = false,
    this.current = false,
    this.intro,
    this.minLength = 8,
  });
  final String title, action;
  final String? intro;
  final bool confirm, current;
  final int minLength;
  final Future<void> Function(String passphrase, String current) onSubmit;

  @override
  State<_PassphraseDialog> createState() => _PassphraseDialogState();
}

class _PassphraseDialogState extends State<_PassphraseDialog> {
  final pass = TextEditingController(),
      again = TextEditingController(),
      old = TextEditingController();
  bool busy = false, obscure = true;
  String? error;

  @override
  void dispose() {
    pass.dispose();
    again.dispose();
    old.dispose();
    super.dispose();
  }

  Future<void> submit() async {
    if (widget.confirm && pass.text.length < widget.minLength) {
      setState(() => error = 'Use at least ${widget.minLength} characters.');
      return;
    }
    if (widget.confirm && pass.text != again.text) {
      setState(() => error = 'The passphrases do not match.');
      return;
    }
    setState(() {
      busy = true;
      error = null;
    });
    try {
      await widget.onSubmit(pass.text, old.text);
      if (mounted) Navigator.pop(context, true);
    } catch (e) {
      if (mounted) {
        setState(() {
          busy = false;
          error = _readableError(e);
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    key: const ValueKey('vault-passphrase-dialog'),
    title: Text(widget.title),
    content: SizedBox(
      width: 360,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (widget.intro != null) Text(widget.intro!),
          if (widget.current)
            TextField(
              controller: old,
              obscureText: obscure,
              enabled: !busy,
              decoration: const InputDecoration(
                labelText: 'Current passphrase',
              ),
            ),
          TextField(
            key: const ValueKey('vault-passphrase'),
            controller: pass,
            obscureText: obscure,
            autofocus: true,
            enabled: !busy,
            onSubmitted: widget.confirm ? null : (_) => submit(),
            decoration: InputDecoration(
              labelText: widget.current ? 'New passphrase' : 'Passphrase',
              suffixIcon: IconButton(
                tooltip: obscure ? 'Show' : 'Hide',
                icon: Icon(obscure ? Icons.visibility : Icons.visibility_off),
                onPressed: () => setState(() => obscure = !obscure),
              ),
            ),
          ),
          if (widget.confirm)
            TextField(
              key: const ValueKey('vault-passphrase-again'),
              controller: again,
              obscureText: obscure,
              enabled: !busy,
              decoration: const InputDecoration(labelText: 'Repeat passphrase'),
            ),
          if (busy)
            const Padding(
              padding: EdgeInsets.only(top: 12),
              child: LinearProgressIndicator(),
            ),
          if (error != null)
            Padding(
              padding: const EdgeInsets.only(top: 12),
              child: Text(
                error!,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            ),
        ],
      ),
    ),
    actions: [
      TextButton(
        onPressed: busy ? null : () => Navigator.pop(context, false),
        child: const Text('Cancel'),
      ),
      FilledButton(
        key: const ValueKey('vault-passphrase-submit'),
        onPressed: busy ? null : submit,
        child: Text(widget.action),
      ),
    ],
  );
}

/// Browses local storage roots and returns absolute paths.
/// With [pickFolder], returns the current folder; otherwise selected items.
class LocalPathPicker extends StatefulWidget {
  const LocalPathPicker({
    super.key,
    required this.core,
    required this.title,
    this.pickFolder = false,
  });
  final CoreBridge core;
  final String title;
  final bool pickFolder;

  static Future<List<String>?> show(
    BuildContext context,
    CoreBridge core, {
    required String title,
    bool pickFolder = false,
  }) => showDialog<List<String>>(
    context: context,
    builder: (_) =>
        LocalPathPicker(core: core, title: title, pickFolder: pickFolder),
  );

  @override
  State<LocalPathPicker> createState() => _LocalPathPickerState();
}

class _LocalPathPickerState extends State<LocalPathPicker> {
  List<Map<String, dynamic>> roots = [], entries = [];
  Map<String, dynamic>? root;
  String path = '';
  final selected = <String>{};
  bool busy = true;
  String? error;

  @override
  void initState() {
    super.initState();
    () async {
      try {
        roots = (await widget.core.localFiles('roots', {}) as List)
            .map((e) => Map<String, dynamic>.from(e as Map))
            .where((r) => r['available'] == true && r['native_path'] != null)
            .toList();
        if (roots.isNotEmpty) root = roots.first;
        await load();
      } catch (e) {
        if (mounted) setState(() => error = '$e');
      }
    }();
  }

  Future<void> load() async {
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final list = <Map<String, dynamic>>[];
      if (root != null) {
        var next = '';
        do {
          final response = await widget.core.localFiles('list', {
            'kind': root!['id'],
            'path': path,
            'next': next,
          }) as Map;
          list.addAll(
            (response['entries'] as List).map(
              (e) => Map<String, dynamic>.from(e as Map),
            ),
          );
          next = response['next'] as String? ?? '';
        } while (next.isNotEmpty && list.length < 5000);
        list.sort((a, b) {
          final ad = a['kind'] == 'directory', bd = b['kind'] == 'directory';
          if (ad != bd) return ad ? -1 : 1;
          return '${a['name']}'.toLowerCase().compareTo(
            '${b['name']}'.toLowerCase(),
          );
        });
      }
      if (mounted) setState(() => entries = list);
    } catch (e) {
      if (mounted) setState(() => error = '$e');
    }
    if (mounted) setState(() => busy = false);
  }

  String native(String rel) {
    final base = '${root!['native_path']}';
    if (rel.isEmpty || rel == '.') return base;
    return base.endsWith('/') ? '$base$rel' : '$base/$rel';
  }

  @override
  Widget build(BuildContext context) {
    final crumbs = path.isEmpty ? <String>[] : path.split('/');
    return AlertDialog(
      key: const ValueKey('local-path-picker'),
      title: Text(widget.title),
      content: SizedBox(
        width: 460,
        height: 460,
        child: Column(
          children: [
            Row(
              children: [
                if (roots.length > 1)
                  DropdownButton<String>(
                    value: root?['id'] as String?,
                    items: [
                      for (final r in roots)
                        DropdownMenuItem(
                          value: '${r['id']}',
                          child: Text('${r['name']}'),
                        ),
                    ],
                    onChanged: (id) {
                      root = roots.firstWhere((r) => r['id'] == id);
                      path = '';
                      selected.clear();
                      load();
                    },
                  )
                else if (root != null)
                  Text('${root!['name']}'),
                const Spacer(),
                IconButton(
                  tooltip: 'Up',
                  icon: const Icon(Icons.arrow_upward),
                  onPressed: path.isEmpty
                      ? null
                      : () {
                          path = crumbs.length <= 1
                              ? ''
                              : crumbs.sublist(0, crumbs.length - 1).join('/');
                          load();
                        },
                ),
              ],
            ),
            Align(
              alignment: Alignment.centerLeft,
              child: Text(
                '/${path.isEmpty ? '' : path}',
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ),
            if (busy) const LinearProgressIndicator(),
            if (error != null)
              Text(
                error!,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            Expanded(
              child: ListView(
                children: [
                  for (final e in entries)
                    if (!widget.pickFolder || e['kind'] == 'directory')
                      ListTile(
                        dense: true,
                        leading: widget.pickFolder
                            ? const Icon(Icons.folder_outlined)
                            : Checkbox(
                                value: selected.contains('${e['path']}'),
                                onChanged: (v) => setState(() {
                                  if (v == true) {
                                    selected.add('${e['path']}');
                                  } else {
                                    selected.remove('${e['path']}');
                                  }
                                }),
                              ),
                        title: Text('${e['name']}'),
                        trailing: e['kind'] == 'directory'
                            ? const Icon(Icons.chevron_right)
                            : null,
                        onTap: e['kind'] == 'directory'
                            ? () {
                                path = '${e['path']}';
                                load();
                              }
                            : () => setState(() {
                                final p = '${e['path']}';
                                if (!selected.remove(p)) selected.add(p);
                              }),
                      ),
                ],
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
          key: const ValueKey('local-path-picker-confirm'),
          onPressed: root == null || (!widget.pickFolder && selected.isEmpty)
              ? null
              : () => Navigator.pop(
                  context,
                  widget.pickFolder
                      ? [native(path)]
                      : selected.map(native).toList(),
                ),
          child: Text(
            widget.pickFolder
                ? 'Use this folder'
                : 'Add ${selected.length} item${selected.length == 1 ? '' : 's'}',
          ),
        ),
      ],
    );
  }
}

/// Lists all vaults and opens them.
class VaultsScreen extends StatefulWidget {
  const VaultsScreen({super.key, required this.core});
  final CoreBridge core;
  @override
  State<VaultsScreen> createState() => _VaultsScreenState();
}

class _VaultsScreenState extends State<VaultsScreen> {
  late final api = VaultApi(widget.core);
  late List<Map<String, dynamic>>? vaults = ScreenCache.read(
    widget.core,
    'vaults',
  );
  String? error;

  @override
  void initState() {
    super.initState();
    VaultSession.changes.addListener(_changed);
    load();
  }

  @override
  void dispose() {
    VaultSession.changes.removeListener(_changed);
    super.dispose();
  }

  void _changed() {
    if (mounted) setState(() {});
  }

  Future<void> load() async {
    try {
      final list = await api.list();
      ScreenCache.write(widget.core, 'vaults', list);
      if (mounted) {
        setState(() {
          vaults = list;
          error = null;
        });
      }
    } catch (e) {
      if (mounted) setState(() => error = '$e');
    }
  }

  void snack(String text) =>
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));

  Future<void> create() async {
    final name = TextEditingController(text: 'Vault');
    final folder = await showDialog<Map<String, String>>(
      context: context,
      builder: (context) => _CreateVaultDialog(core: widget.core, name: name),
    );
    // Not disposed: the closed dialog's TextFields still use these during its
    // exit animation, and nothing else holds them, so they are collected.
    if (folder == null || !mounted) return;
    Map<String, dynamic>? created;
    final ok = await showDialog<bool>(
      context: context,
      builder: (_) => _PassphraseDialog(
        title: 'Passphrase for ${folder['name']}',
        action: 'Create vault',
        confirm: true,
        intro: 'There is no recovery. If you forget this passphrase, the files in this vault cannot be decrypted.',
        onSubmit: (passphrase, _) async {
          created = Map<String, dynamic>.from(
            await api.call('create', {
              'name': folder['name'],
              'parent': folder['parent'],
              'passphrase': passphrase,
            }) as Map,
          );
          // Open the new vault without asking for the passphrase again.
          final unlocked = await api.call('unlock', {
            'id': created!['id'],
            'passphrase': passphrase,
          }) as Map;
          VaultSession.store('${created!['id']}', unlocked['key'] as String);
        },
      ),
    );
    await load();
    if (ok == true && created != null && mounted) {
      snack('Created ${created!['path']}');
      await open(created!);
    }
  }

  /// Any password opens a vault: the existing one for that password, or an
  /// empty one that is saved only when something is added to it. The list
  /// never shows password vaults, so their number stays hidden.
  Future<void> openWithPassword() async {
    String? session;
    final ok = await showDialog<bool>(
      context: context,
      builder: (_) => _PassphraseDialog(
        title: 'Open vault',
        action: 'Open',
        intro: 'Enter a vault password.',
        onSubmit: (password, _) async {
          session = await api.openWithPassword(password);
        },
      ),
    );
    if (ok != true || session == null || !mounted) return;
    await Navigator.push<void>(
      context,
      MaterialPageRoute(
        builder: (_) => VaultBrowser(
          core: widget.core,
          vault: {'id': session, 'name': 'Vault', 'password': true},
        ),
      ),
    );
  }

  Future<void> passwordVaultFolder() async {
    String current = '';
    try {
      current = '${(await api.call('store', {}) as Map)['dir']}';
    } catch (e) {
      snack('$e');
      return;
    }
    if (!mounted) return;
    final choice = await showDialog<String>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Password vault folder'),
        content: Text(
          'Password vaults are stored in:\n$current\n\n'
          'The default app folder is private, but uninstalling the app or '
          'clearing its data erases it. Changing the folder does not move '
          'existing vaults; move their folders yourself.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Close'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, 'change'),
            child: const Text('Choose folder…'),
          ),
        ],
      ),
    );
    if (choice != 'change' || !mounted) return;
    final picked = await LocalPathPicker.show(
      context,
      widget.core,
      title: 'Store password vaults in',
      pickFolder: true,
    );
    if (picked == null) return;
    try {
      await api.call('store', {'path': picked.first});
      snack('Password vaults now use ${picked.first}');
    } catch (e) {
      snack('$e');
    }
  }

  Future<void> addExisting() async {
    final picked = await LocalPathPicker.show(
      context,
      widget.core,
      title: 'Open the vault folder',
      pickFolder: true,
    );
    if (picked == null) return;
    try {
      await api.call('add', {'path': picked.first});
      await load();
    } catch (e) {
      if (mounted) snack('$e');
    }
  }

  Future<void> open(Map<String, dynamic> vault) async {
    if (!await unlockVault(context, widget.core, vault) || !mounted) return;
    await Navigator.push<void>(
      context,
      MaterialPageRoute(
        builder: (_) => VaultBrowser(core: widget.core, vault: vault),
      ),
    );
    if (mounted) setState(() {});
  }

  Future<void> changePassphrase(Map<String, dynamic> vault) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (_) => _PassphraseDialog(
        title: 'Change passphrase',
        action: 'Change',
        confirm: true,
        current: true,
        onSubmit: (next, current) => api.call('passphrase', {
          'id': vault['id'],
          'passphrase': current,
          'new_passphrase': next,
        }),
      ),
    );
    if (ok == true && mounted) {
      snack('Passphrase changed. The old passphrase no longer opens it.');
    }
  }

  Future<void> forget(Map<String, dynamic> vault) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('Remove ${vault['name']} from this list?'),
        content: Text(
          'The encrypted folder stays at ${vault['path']}. You can add it again later.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('Remove from list'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    VaultSession.lock('${vault['id']}');
    try {
      await api.call('forget', {'id': vault['id']});
    } catch (e) {
      if (mounted) snack('$e');
    }
    await load();
  }

  @override
  Widget build(BuildContext context) {
    final list = vaults;
    return Scaffold(
      appBar: AppBar(
        title: const Text('Vaults'),
        actions: [
          IconButton(
            tooltip: 'Add an existing vault',
            icon: const Icon(Icons.create_new_folder_outlined),
            onPressed: addExisting,
          ),
          PopupMenuButton<String>(
            onSelected: (_) => passwordVaultFolder(),
            itemBuilder: (_) => const [
              PopupMenuItem(
                value: 'store',
                child: Text('Password vault folder…'),
              ),
            ],
          ),
        ],
      ),
      floatingActionButton: FloatingActionButton.extended(
        key: const ValueKey('vault-create'),
        onPressed: create,
        icon: const Icon(Icons.add),
        label: const Text('New vault'),
      ),
      body: list == null
          ? Center(child: error == null ? null : Text(error!))
          : ListView(
              padding: const EdgeInsets.fromLTRB(12, 12, 12, 96),
              children: [
                Card(
                  child: ListTile(
                    key: const ValueKey('vault-open-password'),
                    leading: const Icon(Icons.password),
                    title: const Text('Open with password'),
                    subtitle: const Text(
                      'Every password opens its own vault. A new password '
                      'opens an empty vault that is saved once you add files. '
                      'Check the password before adding: a typo opens a '
                      'different vault.',
                    ),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: openWithPassword,
                  ),
                ),
                const Card(
                  child: ListTile(
                    leading: Icon(Icons.shield_outlined),
                    title: Text('Encrypted vaults'),
                    subtitle: Text(
                      'File names and contents are encrypted with AES in the '
                      'Cryptomator vault format, so you can keep a vault in a '
                      'cloud-synced folder and open it with Cryptomator '
                      'clients too.',
                    ),
                  ),
                ),
                if (list.isEmpty)
                  const Padding(
                    padding: EdgeInsets.all(24),
                    child: Text(
                      'No vaults yet. Create one, or add an existing vault folder.',
                      textAlign: TextAlign.center,
                    ),
                  ),
                for (final v in list)
                  Card(
                    key: ValueKey('vault-${v['id']}'),
                    child: ListTile(
                      leading: Icon(
                        VaultSession.isUnlocked('${v['id']}')
                            ? Icons.lock_open
                            : Icons.lock_outline,
                      ),
                      title: Text('${v['name']}'),
                      subtitle: Text(
                        v['available'] == true
                            ? '${v['path']}'
                            : 'Missing: ${v['path']}',
                      ),
                      enabled: v['available'] == true,
                      onTap: () => open(v),
                      trailing: PopupMenuButton<String>(
                        onSelected: (value) {
                          switch (value) {
                            case 'lock':
                              VaultSession.lock('${v['id']}');
                            case 'passphrase':
                              changePassphrase(v);
                            case 'forget':
                              forget(v);
                          }
                        },
                        itemBuilder: (_) => [
                          if (VaultSession.isUnlocked('${v['id']}'))
                            const PopupMenuItem(
                              value: 'lock',
                              child: Text('Lock'),
                            ),
                          if (v['available'] == true)
                            const PopupMenuItem(
                              value: 'passphrase',
                              child: Text('Change passphrase'),
                            ),
                          const PopupMenuItem(
                            value: 'forget',
                            child: Text('Remove from list'),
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

class _CreateVaultDialog extends StatefulWidget {
  const _CreateVaultDialog({required this.core, required this.name});
  final CoreBridge core;
  final TextEditingController name;
  @override
  State<_CreateVaultDialog> createState() => _CreateVaultDialogState();
}

class _CreateVaultDialogState extends State<_CreateVaultDialog> {
  String? parent;
  String? error;

  @override
  void initState() {
    super.initState();
    () async {
      try {
        final roots = (await widget.core.localFiles('roots', {}) as List)
            .map((e) => Map<String, dynamic>.from(e as Map))
            .where((r) => r['available'] == true && r['native_path'] != null);
        final first = roots
            .where((r) => r['id'] == 'internal' || r['id'] == 'home')
            .followedBy(roots)
            .firstOrNull;
        if (first != null && mounted) {
          final base = '${first['native_path']}';
          setState(
            () =>
                parent = base.endsWith('/') ? '${base}Vaults' : '$base/Vaults',
          );
        }
      } catch (_) {}
    }();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('New vault'),
    content: SizedBox(
      width: 380,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          TextField(
            key: const ValueKey('vault-name'),
            controller: widget.name,
            decoration: const InputDecoration(labelText: 'Vault name'),
          ),
          const SizedBox(height: 12),
          ListTile(
            contentPadding: EdgeInsets.zero,
            title: const Text('Location'),
            subtitle: Text(parent ?? 'Choose a folder'),
            trailing: TextButton(
              onPressed: () async {
                final picked = await LocalPathPicker.show(
                  context,
                  widget.core,
                  title: 'Vault location',
                  pickFolder: true,
                );
                if (picked != null) setState(() => parent = picked.first);
              },
              child: const Text('Change'),
            ),
          ),
          const Text(
            'Tip: choose a folder that a cloud app syncs to keep an encrypted '
            'copy off this device.',
          ),
          if (error != null)
            Text(
              error!,
              style: TextStyle(color: Theme.of(context).colorScheme.error),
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
        key: const ValueKey('vault-create-next'),
        onPressed: () {
          final name = widget.name.text.trim();
          if (name.isEmpty || name.contains(RegExp(r'[/\\\x00]'))) {
            setState(() => error = 'Enter a name without slashes.');
            return;
          }
          if (parent == null) {
            setState(() => error = 'Choose a location.');
            return;
          }
          Navigator.pop(context, {'name': name, 'parent': parent!});
        },
        child: const Text('Next'),
      ),
    ],
  );
}

/// Browses an unlocked vault.
class VaultBrowser extends StatefulWidget {
  const VaultBrowser({super.key, required this.core, required this.vault});
  final CoreBridge core;
  final Map<String, dynamic> vault;
  @override
  State<VaultBrowser> createState() => _VaultBrowserState();
}

class _VaultBrowserState extends State<VaultBrowser> {
  static bool grid = false;
  late final api = VaultApi(widget.core);
  late final media = MediaUrls(widget.core);
  final thumbs = <String, Future<String>>{};
  final selected = <String>{};
  bool selecting = false;

  void toggle(Map<String, dynamic> e) => setState(() {
    if (!selected.remove('${e['path']}')) selected.add('${e['path']}');
  });

  void tap(Map<String, dynamic> e) => selecting ? toggle(e) : openEntry(e);

  Future<void> deleteSelected() async {
    final items = entries
        .where((e) => selected.contains('${e['path']}'))
        .toList();
    if (items.isEmpty) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('Delete ${items.length} items?'),
        content: const Text(
          'They are deleted from the vault, including folder contents. This cannot be undone.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('Delete'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    setState(() {
      selecting = false;
      selected.clear();
    });
    await run('Deleting…', () async {
      await api.unlocked(id, 'remove', {
        'paths': [for (final e in items) e['path']],
      });
      return 'Deleted ${items.length} items';
    });
  }

  String get id => '${widget.vault['id']}';
  String path = '/';
  List<Map<String, dynamic>> entries = [];
  bool busy = true;
  String? error, notice;

  @override
  void initState() {
    super.initState();
    VaultSession.changes.addListener(_changed);
    load();
  }

  bool get passwordVault => widget.vault['password'] == true;

  @override
  void dispose() {
    VaultSession.changes.removeListener(_changed);
    // A password vault stays open only while it is on screen.
    if (passwordVault) VaultSession.lock(id);
    super.dispose();
  }

  void _changed() {
    if (!VaultSession.isUnlocked(id) && mounted) Navigator.pop(context);
  }

  Future<void> changePassword() async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (_) => _PassphraseDialog(
        title: 'Change password',
        action: 'Change',
        confirm: true,
        minLength: 4,
        current: true,
        onSubmit: (next, current) async {
          if (VaultSession.isPending(id)) {
            if (current != VaultSession.pendingPassword(id)) {
              throw StateError('The current password is wrong.');
            }
            VaultSession.replacePendingPassword(id, next);
            return;
          }
          final result = await api.call('passphrase', {
            'id': VaultSession.resolve(id),
            'passphrase': current,
            'new_passphrase': next,
          }) as Map;
          VaultSession.materialized(
            VaultSession.resolve(id),
            result['id'] as String,
            VaultSession.key(id)!,
          );
        },
      ),
    );
    if (ok == true && mounted) setState(() => notice = 'Password changed.');
  }

  Future<void> destroy() async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Delete this vault?'),
        content: const Text(
          'Everything in it is erased from this device. This cannot be undone.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('vault-destroy-confirm'),
            onPressed: () => Navigator.pop(context, true),
            child: const Text('Delete vault'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    try {
      if (!VaultSession.isPending(id)) {
        await api.unlocked(id, 'destroy', {});
      }
      VaultSession.lock(id);
    } catch (e) {
      if (mounted) setState(() => notice = '$e');
    }
  }

  String child(String name) => path == '/' ? '/$name' : '$path/$name';

  Future<void> load() async {
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final list = await api.ls(id, path);
      if (mounted) setState(() => entries = list);
    } catch (e) {
      if (mounted) setState(() => error = '$e');
    }
    if (mounted) setState(() => busy = false);
  }

  Future<void> run(String label, Future<String?> Function() action) async {
    setState(() {
      busy = true;
      notice = label;
    });
    try {
      final done = await action();
      notice = done;
    } catch (e) {
      notice = '$e';
    }
    if (mounted) await load();
  }

  Future<void> importItems() async {
    final picked = await LocalPathPicker.show(
      context,
      widget.core,
      title: 'Add to ${widget.vault['name']}',
    );
    if (picked == null || picked.isEmpty) return;
    await run('Encrypting…', () async {
      final result = await api.unlocked(id, 'import', {
        'path': path,
        'sources': picked,
      }) as Map;
      return 'Encrypted and verified · ${_summary(result)}';
    });
  }

  Future<void> exportItems(List<String> items) async {
    final picked = await LocalPathPicker.show(
      context,
      widget.core,
      title: 'Export to…',
      pickFolder: true,
    );
    if (picked == null) return;
    await run('Decrypting…', () async {
      final result = await api.unlocked(id, 'export', {
        'paths': items,
        'target': picked.first,
      }) as Map;
      return 'Exported and verified (XXH64) to ${picked.first} · ${_summary(result)}';
    });
  }

  Future<void> newFolder() async {
    final name = await showDialog<String>(
      context: context,
      builder: (_) => const FolderNameDialog(),
    );
    if (name == null) return;
    await run('Creating folder…', () async {
      await api.unlocked(id, 'mkdir', {'path': path, 'name': name});
      return null;
    });
  }

  Future<void> rename(Map<String, dynamic> entry) async {
    final name = await showDialog<String>(
      context: context,
      builder: (_) => TextPromptDialog(
        title: 'Rename',
        label: 'New name',
        initial: '${entry['name']}',
        action: 'Rename',
        selectStem: true,
      ),
    );
    if (name == null || name.isEmpty || name == entry['name']) return;
    await run('Renaming…', () async {
      await api.unlocked(id, 'move', {
        'paths': [entry['path']],
        'target_dir': path,
        'name': name,
      });
      return null;
    });
  }

  Future<void> delete(Map<String, dynamic> entry) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('Delete ${entry['name']}?'),
        content: Text(
          entry['kind'] == 'directory'
              ? 'The folder and everything in it are deleted from the vault. This cannot be undone.'
              : 'The file is deleted from the vault. This cannot be undone.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('Delete'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    await run('Deleting…', () async {
      await api.unlocked(id, 'remove', {
        'paths': [entry['path']],
      });
      return 'Deleted ${entry['name']}';
    });
  }

  Future<void> preview(Map<String, dynamic> entry) async {
    try {
      final data =
          await api.unlocked(id, 'preview', {'path': entry['path']}) as Map;
      if (!mounted) return;
      await showDialog<void>(
        context: context,
        builder: (context) => AlertDialog(
          title: Text('${entry['name']}'),
          content: SizedBox(
            width: 560,
            child: SingleChildScrollView(
              child: SelectableText(
                '${data['text']}${data['truncated'] == true ? '\n… Preview limited to 64 KiB' : ''}',
              ),
            ),
          ),
          actions: [
            TextButton(
              onPressed: () {
                Navigator.pop(context);
                exportItems(['${entry['path']}']);
              },
              child: const Text('Export…'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(context),
              child: const Text('Close'),
            ),
          ],
        ),
      );
    } catch (e) {
      if (mounted) setState(() => notice = '$e');
    }
  }

  Future<String> mediaUrl(String itemPath) {
    final key = VaultSession.key(id);
    if (key == null) return Future.error(StateError('The vault is locked.'));
    return media.vault(VaultSession.resolve(id), key, itemPath);
  }

  void openEntry(Map<String, dynamic> e) {
    if (e['kind'] == 'directory') {
      path = child('${e['name']}');
      thumbs.clear();
      load();
      return;
    }
    if (mediaKindOf('${e['name']}') == MediaKind.other) {
      preview(e);
      return;
    }
    final files = entries.where((x) => x['kind'] == 'file').toList();
    final items = [
      for (final f in files)
        MediaItem(name: '${f['name']}', url: () => mediaUrl('${f['path']}')),
    ];
    openMedia(context, items, files.indexOf(e)).catchError((Object error) {
      if (mounted) setState(() => notice = '$error');
    });
  }

  Widget entryMenu(
    Map<String, dynamic> e, {
    bool compact = false,
  }) => PopupMenuButton<String>(
    iconSize: compact ? 18 : 24,
    onSelected: (value) {
      switch (value) {
        case 'open':
          openEntry(e);
        case 'export':
          exportItems(['${e['path']}']);
        case 'rename':
          rename(e);
        case 'delete':
          delete(e);
      }
    },
    itemBuilder: (_) => [
      if (e['kind'] == 'file' && mediaKindOf('${e['name']}') != MediaKind.other)
        const PopupMenuItem(value: 'open', child: Text('Open')),
      const PopupMenuItem(value: 'export', child: Text('Export (decrypt) to…')),
      const PopupMenuItem(value: 'rename', child: Text('Rename')),
      const PopupMenuItem(value: 'delete', child: Text('Delete')),
    ],
  );

  @override
  Widget build(BuildContext context) {
    final parts = path.split('/').where((p) => p.isNotEmpty).toList();
    return PopScope(
      canPop: path == '/',
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop) {
          path = parts.length <= 1
              ? '/'
              : '/${parts.sublist(0, parts.length - 1).join('/')}';
          load();
        }
      },
      child: Scaffold(
        appBar: AppBar(
          title: Text('${widget.vault['name']}'),
          actions: [
            IconButton(
              key: const ValueKey('vault-select'),
              tooltip: selecting ? 'Done selecting' : 'Select',
              icon: Icon(
                selecting ? Icons.check_box : Icons.check_box_outline_blank,
              ),
              onPressed: () => setState(() {
                selecting = !selecting;
                selected.clear();
              }),
            ),
            IconButton(
              key: const ValueKey('vault-view-toggle'),
              tooltip: grid ? 'List view' : 'Grid view',
              icon: Icon(grid ? Icons.view_list : Icons.grid_view),
              onPressed: () => setState(() => grid = !grid),
            ),
            IconButton(
              tooltip: 'New folder',
              icon: const Icon(Icons.create_new_folder_outlined),
              onPressed: busy ? null : newFolder,
            ),
            IconButton(
              key: const ValueKey('vault-lock'),
              tooltip: 'Lock vault',
              icon: const Icon(Icons.lock_outline),
              onPressed: () => VaultSession.lock(id),
            ),
            if (passwordVault)
              PopupMenuButton<String>(
                key: const ValueKey('vault-password-menu'),
                onSelected: (value) =>
                    value == 'password' ? changePassword() : destroy(),
                itemBuilder: (_) => const [
                  PopupMenuItem(
                    value: 'password',
                    child: Text('Change password'),
                  ),
                  PopupMenuItem(
                    value: 'destroy',
                    child: Text('Delete this vault'),
                  ),
                ],
              ),
          ],
        ),
        floatingActionButton: selecting
            ? null
            : FloatingActionButton.extended(
                key: const ValueKey('vault-import'),
                onPressed: busy ? null : importItems,
                icon: const Icon(Icons.add),
                label: const Text('Add files'),
              ),
        body: Column(
          children: [
            if (selecting)
              Material(
                key: const ValueKey('vault-selection-bar'),
                color: Theme.of(context).colorScheme.secondaryContainer,
                child: Row(
                  children: [
                    const SizedBox(width: 16),
                    Expanded(child: Text('${selected.length} selected')),
                    IconButton(
                      tooltip: 'Select all',
                      icon: const Icon(Icons.select_all),
                      onPressed: () => setState(
                        () =>
                            selected.addAll(entries.map((e) => '${e['path']}')),
                      ),
                    ),
                    IconButton(
                      key: const ValueKey('vault-export-selected'),
                      tooltip: 'Export (decrypt) selected',
                      icon: const Icon(Icons.file_download_outlined),
                      onPressed: selected.isEmpty
                          ? null
                          : () {
                              final items = selected.toList();
                              setState(() {
                                selecting = false;
                                selected.clear();
                              });
                              exportItems(items);
                            },
                    ),
                    IconButton(
                      key: const ValueKey('vault-delete-selected'),
                      tooltip: 'Delete selected',
                      icon: const Icon(Icons.delete_outline),
                      onPressed: selected.isEmpty ? null : deleteSelected,
                    ),
                  ],
                ),
              ),
            SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              padding: const EdgeInsets.symmetric(horizontal: 8),
              child: Row(
                children: [
                  TextButton(
                    onPressed: () {
                      path = '/';
                      load();
                    },
                    child: const Icon(Icons.lock_open, size: 18),
                  ),
                  for (var i = 0; i < parts.length; i++) ...[
                    const Text('/'),
                    TextButton(
                      onPressed: () {
                        path = '/${parts.sublist(0, i + 1).join('/')}';
                        load();
                      },
                      child: Text(parts[i]),
                    ),
                  ],
                ],
              ),
            ),
            if (busy) const LinearProgressIndicator(),
            if (notice != null)
              Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 16,
                  vertical: 6,
                ),
                child: Text(notice!),
              ),
            if (error != null)
              Padding(
                padding: const EdgeInsets.all(16),
                child: Text(
                  error!,
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
              ),
            Expanded(
              child: RefreshIndicator(
                onRefresh: load,
                child: !busy && entries.isEmpty && error == null
                    ? ListView(
                        children: const [
                          Padding(
                            padding: EdgeInsets.all(32),
                            child: Text(
                              'This folder is empty. Use “Add files” to encrypt files into it.',
                              textAlign: TextAlign.center,
                            ),
                          ),
                        ],
                      )
                    : grid
                    ? GridView.builder(
                        key: const ValueKey('vault-grid'),
                        padding: const EdgeInsets.fromLTRB(8, 4, 8, 96),
                        gridDelegate:
                            const SliverGridDelegateWithMaxCrossAxisExtent(
                              maxCrossAxisExtent: 150,
                              childAspectRatio: 0.82,
                            ),
                        itemCount: entries.length,
                        itemBuilder: (context, i) {
                          final e = entries[i];
                          final isDir = e['kind'] == 'directory';
                          return MediaGridTile(
                            key: ValueKey('vault-entry-${e['name']}'),
                            name: '${e['name']}',
                            isDirectory: isDir,
                            subtitle: isDir
                                ? null
                                : humanBytes(e['size'] as int? ?? 0),
                            thumbnail:
                                !isDir &&
                                    mediaKindOf('${e['name']}') ==
                                        MediaKind.image
                                ? thumbs.putIfAbsent(
                                    '${e['path']}',
                                    () => mediaUrl('${e['path']}'),
                                  )
                                : null,
                            onTap: () => tap(e),
                            menu: selecting
                                ? null
                                : entryMenu(e, compact: true),
                            selected: selecting
                                ? selected.contains('${e['path']}')
                                : null,
                          );
                        },
                      )
                    : ListView(
                        padding: const EdgeInsets.only(bottom: 96),
                        children: [
                          for (final e in entries)
                            ListTile(
                              key: ValueKey('vault-entry-${e['name']}'),
                              leading: selecting
                                  ? Checkbox(
                                      value: selected.contains('${e['path']}'),
                                      onChanged: (_) => toggle(e),
                                    )
                                  : Icon(
                                      mediaIcon(
                                        mediaKindOf('${e['name']}'),
                                        directory: e['kind'] == 'directory',
                                      ),
                                    ),
                              title: Text('${e['name']}'),
                              subtitle: e['kind'] == 'directory'
                                  ? null
                                  : Text(humanBytes(e['size'] as int? ?? 0)),
                              onTap: () => tap(e),
                              trailing: selecting ? null : entryMenu(e),
                            ),
                        ],
                      ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Encrypts local items into a chosen vault's root folder.
Future<void> addToVault(
  BuildContext context,
  CoreBridge core,
  List<String> nativePaths,
) async {
  final api = VaultApi(core);
  final messenger = ScaffoldMessenger.of(context);
  List<Map<String, dynamic>> vaults;
  try {
    vaults = (await api.list()).where((v) => v['available'] == true).toList();
  } catch (e) {
    messenger.showSnackBar(SnackBar(content: Text('$e')));
    return;
  }
  if (!context.mounted) return;
  const byPassword = {'id': '', 'name': 'Vault'};
  var vault = vaults.isEmpty
      ? byPassword
      : await showDialog<Map<String, dynamic>>(
          context: context,
          builder: (context) => SimpleDialog(
            title: const Text('Add to vault'),
            children: [
              for (final v in vaults)
                SimpleDialogOption(
                  onPressed: () => Navigator.pop(context, v),
                  child: Text('${v['name']}'),
                ),
              SimpleDialogOption(
                key: const ValueKey('add-to-password-vault'),
                onPressed: () => Navigator.pop(context, byPassword),
                child: const Text('Vault by password…'),
              ),
            ],
          ),
        );
  if (vault == null || !context.mounted) return;
  var session = '';
  if (identical(vault, byPassword)) {
    final ok = await showDialog<bool>(
      context: context,
      builder: (_) => _PassphraseDialog(
        title: 'Add to vault',
        action: 'Add',
        intro: 'Enter the vault password. A new password creates a vault.',
        onSubmit: (password, _) async {
          session = await api.openWithPassword(password);
        },
      ),
    );
    if (ok != true || session.isEmpty || !context.mounted) return;
    vault = {'id': session, 'name': 'the vault'};
  } else if (!await unlockVault(context, core, vault)) {
    return;
  }
  messenger.showSnackBar(
    SnackBar(content: Text('Encrypting into ${vault['name']}…')),
  );
  try {
    final result = await api.unlocked('${vault['id']}', 'import', {
      'path': '/',
      'sources': nativePaths,
    }) as Map;
    messenger.showSnackBar(
      SnackBar(
        content: Text(
          'Added to ${vault['name']} · verified · ${_summary(result)}. The original stays in place.',
        ),
      ),
    );
  } catch (e) {
    messenger.showSnackBar(SnackBar(content: Text('$e')));
  } finally {
    if (session.isNotEmpty) VaultSession.lock(session);
  }
}
