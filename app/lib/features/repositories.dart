// The repositories add-ons and plugins come from: Covey's own and any number the owner adds, each shown with its name, address and number of packages before it is trusted.
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart';
import 'addon_store.dart';
import 'packages.dart';

Future<void> openRepositories(BuildContext context, CoreBridge core) =>
    Navigator.push<void>(
      context,
      MaterialPageRoute(builder: (_) => RepositoriesScreen(core: core)),
    );

class RepositoriesScreen extends StatefulWidget {
  const RepositoriesScreen({super.key, required this.core});
  final CoreBridge core;
  @override
  State<RepositoriesScreen> createState() => _RepositoriesScreenState();
}

class _RepositoriesScreenState extends State<RepositoriesScreen> {
  late final _store = AddonStore.of(widget.core);
  bool _busy = false;
  String? _error;

  Future<void> _change(String action, Map repo) async {
    if (action == 'remove') {
      final ok = await showDialog<bool>(
        context: context,
        builder: (c) => AlertDialog(
          title: Text('Remove ${repo['name']}?'),
          content: const Text(
            'What you installed from it stays, but gets no more updates.',
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(c, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(c, true),
              child: const Text('Remove'),
            ),
          ],
        ),
      );
      if (ok != true) return;
    }
    await _run(['repo', action, '${repo['url']}']);
  }

  Future<void> _run(List<String> command) async {
    if (_busy || !mounted) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await widget.core.run(command);
      await _store.open();
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _add() async {
    final added = await showDialog<bool>(
      context: context,
      builder: (_) => _AddRepository(core: widget.core),
    );
    if (added == true) await _store.open();
  }

  String _state(Map r) {
    if (r['enabled'] != true) return 'Off';
    if ('${r['error'] ?? ''}' case final error when error.isNotEmpty) {
      return error[0].toUpperCase() + error.substring(1);
    }
    final n = r['count'] as num? ?? 0;
    if (n == 0) {
      return (r['seen'] as num? ?? 0) > 0
          ? 'Nothing for this kind of device'
          : 'Not read yet';
    }
    return n == 1 ? '1 add-on' : '$n add-ons';
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: _store,
    builder: (context, _) => Scaffold(
      appBar: AppBar(
        title: const Text('Repositories'),
        actions: [
          IconButton(
            key: const ValueKey('repositories-refresh'),
            onPressed: _store.refreshing ? null : _store.refresh,
            icon: const Icon(Icons.refresh),
            tooltip: 'Read them again',
          ),
        ],
      ),
      body: SafeArea(
        child: Center(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 720),
            child: ListView(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 36),
              children: [
                const Text(
                  'Add as many as you like. Everything they offer appears under Add-ons.',
                ),
                const SizedBox(height: 12),
                FilledButton.icon(
                  key: const ValueKey('add-repository'),
                  onPressed: _busy ? null : _add,
                  icon: const Icon(Icons.add),
                  label: const Text('Add repository'),
                ),
                const SizedBox(height: 8),
                if (_error case final error?)
                  Padding(
                    padding: const EdgeInsets.symmetric(vertical: 8),
                    child: Text(
                      error,
                      style: TextStyle(
                        color: Theme.of(context).colorScheme.error,
                      ),
                    ),
                  ),
                for (final r in _store.repos)
                  Card(
                    child: ListTile(
                      key: ValueKey('repository-${r['url']}'),
                      title: Text('${r['name']}'),
                      subtitle: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            '${r['url']}',
                            maxLines: 2,
                            overflow: TextOverflow.ellipsis,
                          ),
                          Text(_state(r)),
                        ],
                      ),
                      trailing: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Switch(
                            value: r['enabled'] == true,
                            onChanged: _busy
                                ? null
                                : (on) => _change(on ? 'on' : 'off', r),
                          ),
                          if (r['builtin'] != true)
                            IconButton(
                              tooltip: 'Remove ${r['name']}',
                              icon: const Icon(Icons.delete_outline),
                              onPressed: _busy
                                  ? null
                                  : () => _change('remove', r),
                            ),
                        ],
                      ),
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    ),
  );
}

/// Asks for an address, shows what is there, and adds it on the owner's word.
class _AddRepository extends StatefulWidget {
  const _AddRepository({required this.core});
  final CoreBridge core;
  @override
  State<_AddRepository> createState() => _AddRepositoryState();
}

class _AddRepositoryState extends State<_AddRepository> {
  final _address = TextEditingController();
  Map? _found;
  String? _error;
  bool _busy = false;

  @override
  void dispose() {
    _address.dispose();
    super.dispose();
  }

  Future<void> _do(Future<void> Function() action) async {
    if (_busy) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await action();
    } catch (e) {
      if (mounted) setState(() => _error = plainError(e));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _look() => _do(() async {
    final text = _address.text.trim();
    if (text.isEmpty) return;
    final reply = await widget.core.run(['repo', 'look', text]) as Map;
    if (mounted) setState(() => _found = reply);
  });

  /// Adds exactly what was shown: with the key it was signed with a moment ago.
  Future<void> _add() => _do(() async {
    final found = _found!;
    await widget.core.run([
      'repo',
      'add',
      '${found['url']}',
      '${found['key']}',
    ]);
    if (mounted) Navigator.pop(context, true);
  });

  @override
  Widget build(BuildContext context) {
    final found = _found;
    // One name for each thing it offers, whatever kinds of devices it has it for.
    final names = {
      for (final p
          in (found?['packages'] as List? ?? const []).whereType<Map>())
        if (!packageHelpers.contains('${p['id']}'.split('-').last))
          packageLabel('${p['id']}', widget.core, p['name']),
    }.toList();
    final own = AddonStore.of(widget.core).repos
        .any((r) => r['builtin'] == true && r['key'] == found?['key']);
    final theme = Theme.of(context);
    return AlertDialog(
      title: Text(found == null ? 'Add repository' : '${found['name']}'),
      content: SizedBox(
        width: 480,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            spacing: 12,
            children: [
              if (found == null)
                TextField(
                  key: const ValueKey('repository-address'),
                  controller: _address,
                  autofocus: true,
                  autocorrect: false,
                  keyboardType: TextInputType.url,
                  decoration: const InputDecoration(
                    labelText: 'Address',
                    hintText: 'https://example.com/covey',
                    helperText: 'Or the page of a GitHub project',
                  ),
                  onSubmitted: (_) => _look(),
                )
              else ...[
                if ('${found['about'] ?? ''}'.isNotEmpty)
                  Text('${found['about']}'),
                Text(
                  names.isEmpty
                      ? 'It offers nothing yet.'
                      : names.length > 12
                      ? '${names.take(10).join(', ')} and ${names.length - 10} more'
                      : names.join(', '),
                ),
                Text(
                  own ? 'Everything in it is signed by Covey.' : 'Its plugins run with Covey’s own rights and can read your files. Add it only if you trust who runs it.',
                ),
                SelectableText(
                  'Key ${found['key']}',
                  style: theme.textTheme.bodySmall,
                ),
              ],
              if (_error case final error?)
                Text(error, style: TextStyle(color: theme.colorScheme.error)),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context, false),
          child: const Text('Cancel'),
        ),
        FilledButton(
          key: const ValueKey('repository-next'),
          onPressed: _busy ? null : (found == null ? _look : _add),
          child: Text(found == null ? 'Continue' : 'Add'),
        ),
      ],
    );
  }
}
