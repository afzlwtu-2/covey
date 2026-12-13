/// Lists local projects and checkouts and returns edits to a paired device.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';

class ProjectsScreen extends StatefulWidget {
  const ProjectsScreen({super.key, required this.client, required this.peers});

  final ChatClient client;
  final List<ChatHost> peers;

  @override
  State<ProjectsScreen> createState() => _ProjectsScreenState();
}

class _ProjectsScreenState extends State<ProjectsScreen> {
  String? _host;
  List<Map> _projects = [];
  String? _error;
  bool _loading = true;
  bool _transferring = false;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    final host = _host;
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final items = await widget.client.projects(host);
      if (mounted && host == _host) setState(() => _projects = items);
    } catch (e) {
      if (mounted && host == _host) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted && host == _host) setState(() => _loading = false);
    }
  }

  Future<void> _checkout(Map item) async {
    var relative = '${item['relative']}';
    final owner = _host ?? '${item['peer']}';
    List<String>? secrets;
    if (_host != null) {
      var credentialPaths = '';
      var enteredPath = relative;
      secrets = await showDialog<List<String>>(
        context: context,
        builder: (context) => AlertDialog(
          title: const Text('Borrow project'),
          content: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                if (relative.isEmpty)
                  TextField(
                    onChanged: (value) => enteredPath = value,
                    decoration: const InputDecoration(
                      labelText: 'Path inside ~/@Projects',
                    ),
                  )
                else
                  Text(relative),
                const SizedBox(height: 12),
                const Text(
                  'The LAN copy includes project files such as .env and skips Git history and generated output.',
                ),
                const SizedBox(height: 12),
                TextField(
                  onChanged: (value) => credentialPaths = value,
                  minLines: 1,
                  maxLines: 4,
                  decoration: const InputDecoration(
                    labelText: 'Additional credential files (optional)',
                    helperText:
                        'Paths inside ~/.config/agent-secrets, one per line',
                    helperMaxLines: 2,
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
              onPressed: () => Navigator.pop(context, [
                for (final line in credentialPaths.split('\n'))
                  if (line.trim().isNotEmpty) line.trim(),
              ]),
              child: const Text('Borrow'),
            ),
          ],
        ),
      );
      relative = enteredPath.trim();
      if (secrets == null || !mounted || relative.isEmpty) return;
    }
    await _transfer(
      () => widget.client.checkoutProject(owner, relative, secrets ?? const []),
      returnToLocal: true,
    );
  }

  Future<void> _transfer(
    Future<void> Function() send, {
    bool returnToLocal = false,
  }) async {
    setState(() {
      _transferring = true;
      _error = null;
    });
    try {
      await send();
      if (!mounted) return;
      if (returnToLocal) setState(() => _host = null);
      await _load();
    } catch (e) {
      if (!mounted) return;
      if (returnToLocal) {
        setState(() => _host = null);
        await _load();
      }
      if (mounted) setState(() => _error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => _transferring = false);
    }
  }

  Widget _project(Map item) {
    final relative = '${item['relative']}';
    final name = relative.split('/').last;
    final status = item['status'];
    final owner = item['peer_name'];
    final local = '${item['path'] ?? ''}';
    return ListTile(
      leading: Icon(
        status == 'borrowed'
            ? Icons.folder_copy_outlined
            : Icons.folder_outlined,
      ),
      title: Text(name),
      subtitle: Text(
        [
          if (relative != name) relative,
          if (status == 'pending') 'Checkout pending from $owner',
          if (status == 'borrowed') 'Borrowed from $owner',
          if (status == 'returned') 'Returned to $owner · local copy kept',
        ].join('\n'),
        maxLines: 3,
        overflow: TextOverflow.ellipsis,
      ),
      onTap: _transferring || status == 'pending'
          ? null
          : _host != null
          ? () => unawaited(_checkout(item))
          : local.isEmpty
          ? null
          : () => Navigator.pop(context, local),
      trailing: switch (status) {
        'pending' => TextButton(
          onPressed: _transferring ? null : () => unawaited(_checkout(item)),
          child: const Text('Retry'),
        ),
        'borrowed' => TextButton(
          onPressed: _transferring
              ? null
              : () => unawaited(
                  _transfer(() => widget.client.returnProject('${item['id']}')),
                ),
          child: const Text('Return'),
        ),
        _ => const Icon(Icons.chevron_right),
      },
    );
  }

  @override
  Widget build(BuildContext context) {
    final palette = AgentsPalette.of(context);
    return Scaffold(
      appBar: AppBar(
        title: const Text('Projects'),
        actions: [
          IconButton(
            tooltip: 'Refresh projects',
            onPressed: _transferring || _loading ? null : _load,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 16),
            child: DropdownButton<String>(
              isExpanded: true,
              value: _host ?? '',
              items: [
                const DropdownMenuItem(value: '', child: Text('This device')),
                for (final peer in widget.peers)
                  if (peer.id != null)
                    DropdownMenuItem(
                      value: peer.id!,
                      child: Text(peer.name, overflow: TextOverflow.ellipsis),
                    ),
              ],
              onChanged: _transferring
                  ? null
                  : (value) {
                      setState(() {
                        _host = value == '' ? null : value;
                        _projects = [];
                      });
                      unawaited(_load());
                    },
            ),
          ),
          if (_host != null)
            Align(
              alignment: Alignment.centerLeft,
              child: TextButton.icon(
                onPressed: _transferring
                    ? null
                    : () => unawaited(_checkout({'relative': ''})),
                icon: const Icon(Icons.folder_open_outlined),
                label: const Text('Borrow by path'),
              ),
            ),
          if (_loading || _transferring) const LinearProgressIndicator(),
          if (_transferring)
            const Padding(
              padding: EdgeInsets.all(16),
              child: Text('Transferring and verifying project files…'),
            ),
          if (_error != null)
            Padding(
              padding: const EdgeInsets.all(16),
              child: Text(_error!, style: TextStyle(color: palette.danger)),
            ),
          if (!_loading && _error == null && _projects.isEmpty)
            const Padding(
              padding: EdgeInsets.all(16),
              child: Text('No projects found under ~/@Projects.'),
            ),
          Expanded(
            child: ListView.builder(
              itemCount: _projects.length,
              itemBuilder: (context, i) => _project(_projects[i]),
            ),
          ),
        ],
      ),
    );
  }
}
