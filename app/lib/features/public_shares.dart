import 'dart:async';
import 'dart:convert';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';
import 'package:qr_flutter/qr_flutter.dart';

import '../core/bridge.dart';

/// Read-only HTTP/FTP sharing of individual files and folders with devices
/// that are not paired. The agent serves `public-share` configuration.
class PublicShareApi {
  PublicShareApi(this.core);
  final CoreBridge core;

  Future<Map<String, dynamic>> list() async => Map<String, dynamic>.from(
    await core.run(['public-share', 'list']) as Map,
  );

  Future<dynamic> _edit(String op, Map<String, dynamic> body) =>
      core.run(['public-share', op], input: jsonEncode(body));

  Future<Map<String, dynamic>> create(Map<String, dynamic> body) async =>
      Map<String, dynamic>.from(await _edit('create', body) as Map);

  Future<void> update(Map<String, dynamic> body) => _edit('update', body);
  Future<void> remove(String id) => _edit('remove', {'id': id});
  Future<void> settings(Map<String, dynamic> body) => _edit('settings', body);
}

/// Opens the create flow for a local file or folder, then shows its links.
Future<void> sharePublicly(
  BuildContext context,
  CoreBridge core, {
  required String nativePath,
  required String name,
  required bool isDirectory,
}) async {
  final created = await showDialog<Map<String, dynamic>>(
    context: context,
    builder: (_) => _CreatePublicShareDialog(
      api: PublicShareApi(core),
      nativePath: nativePath,
      name: name,
      isDirectory: isDirectory,
    ),
  );
  if (created == null || !context.mounted) return;
  await core.startPublicShareServer();
  if (!context.mounted) return;
  await showPublicShareLinks(context, core, created);
}

class _CreatePublicShareDialog extends StatefulWidget {
  const _CreatePublicShareDialog({
    required this.api,
    required this.nativePath,
    required this.name,
    required this.isDirectory,
  });
  final PublicShareApi api;
  final String nativePath, name;
  final bool isDirectory;

  @override
  State<_CreatePublicShareDialog> createState() =>
      _CreatePublicShareDialogState();
}

class _CreatePublicShareDialogState extends State<_CreatePublicShareDialog> {
  bool http = true, ftp = true, busy = false;
  String passwordMode = 'generate';
  int expiresInHours = 0;
  final password = TextEditingController();
  String? error;

  @override
  void dispose() {
    password.dispose();
    super.dispose();
  }

  Future<void> submit() async {
    if (passwordMode == 'custom' && password.text.isEmpty) {
      setState(() => error = 'Enter a password or choose another option.');
      return;
    }
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final share = await widget.api.create({
        'path': widget.nativePath,
        'name': widget.name,
        'http': http,
        'ftp': ftp,
        'expires_in_hours': expiresInHours,
        if (passwordMode == 'generate') 'generate_password': true,
        if (passwordMode == 'custom') 'password': password.text,
      });
      if (mounted) Navigator.pop(context, share);
    } catch (e) {
      if (mounted) {
        setState(() {
          busy = false;
          error = '$e';
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return AlertDialog(
      key: const ValueKey('public-share-create-dialog'),
      title: Text('Share “${widget.name}”'),
      content: SizedBox(
        width: 380,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                'Devices on your network can download this '
                '${widget.isDirectory ? 'folder' : 'file'} without pairing. '
                'Access is read-only.',
                style: theme.textTheme.bodyMedium,
              ),
              const SizedBox(height: 8),
              SwitchListTile(
                key: const ValueKey('public-share-http'),
                contentPadding: EdgeInsets.zero,
                title: const Text('HTTP (web browser)'),
                subtitle: const Text('Open a link or scan a QR code'),
                value: http,
                onChanged: busy
                    ? null
                    : (v) => setState(() {
                        http = v;
                        if (!v && !ftp) ftp = true;
                      }),
              ),
              SwitchListTile(
                key: const ValueKey('public-share-ftp'),
                contentPadding: EdgeInsets.zero,
                title: const Text('FTP'),
                subtitle: const Text('For file managers, TVs and FTP clients'),
                value: ftp,
                onChanged: busy
                    ? null
                    : (v) => setState(() {
                        ftp = v;
                        if (!v && !http) http = true;
                      }),
              ),
              const SizedBox(height: 8),
              DropdownButtonFormField<String>(
                key: const ValueKey('public-share-password-mode'),
                isExpanded: true,
                initialValue: passwordMode,
                decoration: const InputDecoration(labelText: 'Password'),
                items: const [
                  DropdownMenuItem(
                    value: 'generate',
                    child: Text('Generate a password'),
                  ),
                  DropdownMenuItem(
                    value: 'custom',
                    child: Text('Choose a password'),
                  ),
                  DropdownMenuItem(
                    value: 'none',
                    child: Text('No password (link only)'),
                  ),
                ],
                onChanged: busy
                    ? null
                    : (v) => setState(() => passwordMode = v ?? 'generate'),
              ),
              if (passwordMode == 'custom')
                TextField(
                  key: const ValueKey('public-share-password'),
                  controller: password,
                  decoration: const InputDecoration(labelText: 'Password'),
                  enabled: !busy,
                ),
              const SizedBox(height: 8),
              DropdownButtonFormField<int>(
                key: const ValueKey('public-share-expiry'),
                isExpanded: true,
                initialValue: expiresInHours,
                decoration: const InputDecoration(labelText: 'Stop sharing'),
                items: const [
                  DropdownMenuItem(value: 1, child: Text('After 1 hour')),
                  DropdownMenuItem(value: 24, child: Text('After 1 day')),
                  DropdownMenuItem(value: 168, child: Text('After 7 days')),
                  DropdownMenuItem(value: 0, child: Text('Never (manual)')),
                ],
                onChanged: busy
                    ? null
                    : (v) => setState(() => expiresInHours = v ?? 0),
              ),
              if (ftp)
                Padding(
                  padding: const EdgeInsets.only(top: 12),
                  child: Text(
                    'FTP sends the password unencrypted. Use it only on networks you trust.',
                    style: theme.textTheme.bodySmall,
                  ),
                ),
              if (error != null)
                Padding(
                  padding: const EdgeInsets.only(top: 12),
                  child: Text(
                    error!,
                    style: TextStyle(color: theme.colorScheme.error),
                  ),
                ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: busy ? null : () => Navigator.pop(context),
          child: const Text('Cancel'),
        ),
        FilledButton(
          key: const ValueKey('public-share-create'),
          onPressed: busy ? null : submit,
          child: const Text('Start sharing'),
        ),
      ],
    );
  }
}

String _expiryLabel(Map share) {
  final expires = share['expires_at'] as int? ?? 0;
  if (expires == 0) return 'No expiry';
  final at = DateTime.fromMillisecondsSinceEpoch(expires);
  final left = at.difference(DateTime.now());
  if (left.isNegative) return 'Expired';
  if (left.inHours >= 24) return 'Expires in ${left.inDays} d';
  if (left.inMinutes >= 60) return 'Expires in ${left.inHours} h';
  return 'Expires in ${left.inMinutes.clamp(1, 59)} min';
}

/// Shows the HTTP links (with QR code) and FTP login for a share.
Future<void> showPublicShareLinks(
  BuildContext context,
  CoreBridge core,
  Map<String, dynamic> share,
) => showDialog<void>(
  context: context,
  builder: (_) => _PublicShareLinksDialog(share: share),
);

class _PublicShareLinksDialog extends StatefulWidget {
  const _PublicShareLinksDialog({required this.share});
  final Map<String, dynamic> share;
  @override
  State<_PublicShareLinksDialog> createState() =>
      _PublicShareLinksDialogState();
}

class _PublicShareLinksDialogState extends State<_PublicShareLinksDialog> {
  int selected = 0;

  void copy(String text, String what) {
    Clipboard.setData(ClipboardData(text: text));
    ScaffoldMessenger.maybeOf(context)
        ?.showSnackBar(SnackBar(content: Text('$what copied')));
  }

  Widget copyRow(String label, String value, {Key? key}) => ListTile(
    key: key,
    dense: true,
    contentPadding: EdgeInsets.zero,
    title: Text(label),
    subtitle: SelectableText(value),
    trailing: IconButton(
      tooltip: 'Copy $label',
      icon: const Icon(Icons.copy_outlined),
      onPressed: () => copy(value, label),
    ),
  );

  @override
  Widget build(BuildContext context) {
    final share = widget.share;
    final httpUrls = (share['http_urls'] as List? ?? const []).cast<String>();
    final ftpUrls = (share['ftp_urls'] as List? ?? const []).cast<String>();
    final password = '${share['password'] ?? ''}';
    final index = selected.clamp(0, httpUrls.isEmpty ? 0 : httpUrls.length - 1);
    return AlertDialog(
      key: const ValueKey('public-share-links-dialog'),
      title: Text('${share['name']}'),
      content: SizedBox(
        width: 400,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                '${share['kind'] == 'directory' ? 'Folder' : 'File'} · read-only · ${_expiryLabel(share)}',
              ),
              if (httpUrls.isNotEmpty) ...[
                const SizedBox(height: 12),
                Center(
                  child: ConstrainedBox(
                    constraints: const BoxConstraints(maxWidth: 220),
                    child: QrImageView(
                      key: const ValueKey('public-share-qr'),
                      data: httpUrls[index],
                      backgroundColor: Colors.white,
                      semanticsLabel: 'Share link QR code',
                    ),
                  ),
                ),
                if (httpUrls.length > 1)
                  Wrap(
                    spacing: 6,
                    children: [
                      for (var i = 0; i < httpUrls.length; i++)
                        ChoiceChip(
                          label: Text(
                            Uri.parse(httpUrls[i]).host,
                            style: const TextStyle(fontSize: 12),
                          ),
                          selected: i == index,
                          onSelected: (_) => setState(() => selected = i),
                        ),
                    ],
                  ),
                copyRow(
                  'Web link',
                  httpUrls[index],
                  key: const ValueKey('public-share-http-url'),
                ),
              ],
              if (ftpUrls.isNotEmpty) ...[
                copyRow(
                  'FTP address',
                  ftpUrls[httpUrls.isEmpty
                      ? 0
                      : index.clamp(0, ftpUrls.length - 1)],
                ),
                copyRow('FTP user', '${share['user']}'),
              ],
              if (password.isNotEmpty)
                copyRow(
                  'Password',
                  password,
                  key: const ValueKey('public-share-password-value'),
                )
              else
                const Text('No password. Anyone with the link can download.'),
              if (password.isNotEmpty && httpUrls.isNotEmpty)
                const Text(
                  'Browsers ask for the password; any user name works.',
                ),
            ],
          ),
        ),
      ),
      actions: [
        FilledButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('Done'),
        ),
      ],
    );
  }
}

/// Lists every HTTP/FTP share with its server state, links and controls.
class PublicSharesScreen extends StatefulWidget {
  const PublicSharesScreen({super.key, required this.core});
  final CoreBridge core;
  @override
  State<PublicSharesScreen> createState() => _PublicSharesScreenState();
}

class _PublicSharesScreenState extends State<PublicSharesScreen> {
  late final api = PublicShareApi(widget.core);
  Map<String, dynamic>? data;
  String? error;
  Timer? refresh;

  @override
  void initState() {
    super.initState();
    load(startServer: true);
    refresh = Timer.periodic(const Duration(seconds: 5), (_) => load());
  }

  @override
  void dispose() {
    refresh?.cancel();
    super.dispose();
  }

  Future<void> load({bool startServer = false}) async {
    try {
      var next = await api.list();
      if (startServer &&
          (next['server'] as Map?)?['running'] != true &&
          (next['shares'] as List? ?? const []).isNotEmpty &&
          await widget.core.startPublicShareServer()) {
        await Future<void>.delayed(const Duration(milliseconds: 2500));
        next = await api.list();
      }
      if (mounted) {
        setState(() {
          data = next;
          error = null;
        });
      }
    } catch (e) {
      if (mounted) setState(() => error = '$e');
    }
  }

  Future<void> act(Future<void> Function() action) async {
    try {
      await action();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('$e')));
      }
    }
    await load();
  }

  Future<void> editSettings() async {
    final current = data;
    if (current == null) return;
    final saved = await showDialog<Map<String, dynamic>>(
      context: context,
      builder: (_) => _ShareSettingsDialog(current: current),
    );
    if (saved != null) await act(() => api.settings(saved));
  }

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final shares = (data?['shares'] as List? ?? const [])
        .map((e) => Map<String, dynamic>.from(e as Map))
        .toList();
    final server = Map<String, dynamic>.from(data?['server'] as Map? ?? {});
    final running = server['running'] == true;
    String listenerText(String key, String label) {
      final l = server[key] as Map?;
      if (l == null || l['port'] == 0) return '$label idle';
      if (l['running'] == true) return '$label on port ${l['port']}';
      return '$label error: ${l['error'] ?? 'stopped'}';
    }

    return Scaffold(
      appBar: AppBar(
        title: const Text('HTTP & FTP shares'),
        actions: [
          IconButton(
            tooltip: 'Server settings',
            icon: const Icon(Icons.tune),
            onPressed: data == null ? null : editSettings,
          ),
        ],
      ),
      body: data == null
          ? Center(
              child: error == null
                  ? const CircularProgressIndicator()
                  : Text(error!),
            )
          : RefreshIndicator(
              onRefresh: load,
              child: ListView(
                padding: const EdgeInsets.all(12),
                children: [
                  Card(
                    child: ListTile(
                      key: const ValueKey('public-share-server-status'),
                      leading: Icon(
                        running
                            ? Icons.wifi_tethering
                            : Icons.portable_wifi_off,
                        color: running
                            ? theme.colorScheme.primary
                            : theme.colorScheme.error,
                      ),
                      title: Text(
                        running
                            ? 'Sharing server running'
                            : 'Server not running',
                      ),
                      subtitle: Text(
                        running
                            ? '${listenerText('http', 'HTTP')} · ${listenerText('ftp', 'FTP')}\n'
                                  '${(data!['addresses'] as List? ?? const []).join(', ')}'
                            : 'Shares become reachable when the DeviceBridge agent is running. '
                                  'On Linux, update or restart the agent service if this persists.',
                      ),
                      isThreeLine: true,
                    ),
                  ),
                  if (shares.isEmpty)
                    const Padding(
                      padding: EdgeInsets.all(24),
                      child: Text(
                        'Nothing is shared. In Files, open a file or folder menu and choose “Share via HTTP / FTP…”.',
                        textAlign: TextAlign.center,
                      ),
                    ),
                  for (final share in shares)
                    Card(
                      key: ValueKey('public-share-${share['id']}'),
                      child: Column(
                        children: [
                          ListTile(
                            leading: Icon(
                              share['kind'] == 'directory'
                                  ? Icons.folder_shared_outlined
                                  : Icons.insert_drive_file_outlined,
                            ),
                            title: Text('${share['name']}'),
                            subtitle: Text(
                              [
                                [
                                  if (share['http'] == true) 'HTTP',
                                  if (share['ftp'] == true) 'FTP',
                                ].join(' + '),
                                if (share['missing'] == true) 'Item missing',
                                if (share['active'] != true)
                                  share['disabled'] == true
                                      ? 'Paused'
                                      : 'Expired',
                                if (share['active'] == true)
                                  _expiryLabel(share),
                                '${share['downloads'] ?? 0} downloads',
                                '${share['path']}',
                              ].join(' · '),
                            ),
                            trailing: Switch(
                              value: share['disabled'] != true,
                              onChanged: (v) => act(
                                () => api.update({
                                  'id': share['id'],
                                  'disabled': !v,
                                }),
                              ),
                            ),
                            onTap: () => showPublicShareLinks(
                              context,
                              widget.core,
                              share,
                            ),
                          ),
                          OverflowBar(
                            alignment: MainAxisAlignment.end,
                            children: [
                              TextButton.icon(
                                icon: const Icon(Icons.qr_code_2),
                                label: const Text('Links'),
                                onPressed: () => showPublicShareLinks(
                                  context,
                                  widget.core,
                                  share,
                                ),
                              ),
                              TextButton.icon(
                                icon: const Icon(Icons.password),
                                label: const Text('New password'),
                                onPressed: () => act(
                                  () => api.update({
                                    'id': share['id'],
                                    'generate_password': true,
                                  }),
                                ),
                              ),
                              TextButton.icon(
                                key: ValueKey(
                                  'public-share-remove-${share['id']}',
                                ),
                                icon: const Icon(Icons.stop_circle_outlined),
                                label: const Text('Stop sharing'),
                                onPressed: () =>
                                    act(() => api.remove('${share['id']}')),
                              ),
                            ],
                          ),
                        ],
                      ),
                    ),
                ],
              ),
            ),
    );
  }
}

/// Owns its text controllers so they outlive the dialog's closing animation.
class _ShareSettingsDialog extends StatefulWidget {
  const _ShareSettingsDialog({required this.current});
  final Map<String, dynamic> current;
  @override
  State<_ShareSettingsDialog> createState() => _ShareSettingsDialogState();
}

class _ShareSettingsDialogState extends State<_ShareSettingsDialog> {
  late final httpPort = TextEditingController(
    text: '${widget.current['http_port']}',
  );
  late final ftpPort = TextEditingController(
    text: '${widget.current['ftp_port']}',
  );
  late final passive = TextEditingController(
    text: (widget.current['ftp_passive_min'] as int? ?? 0) == 0
        ? ''
        : '${widget.current['ftp_passive_min']}-${widget.current['ftp_passive_max']}',
  );
  late bool allowPublic = widget.current['allow_public'] == true;

  @override
  void dispose() {
    httpPort.dispose();
    ftpPort.dispose();
    passive.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('Sharing server'),
    content: SizedBox(
      width: 360,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          TextField(
            controller: httpPort,
            keyboardType: TextInputType.number,
            decoration: const InputDecoration(labelText: 'HTTP port'),
          ),
          TextField(
            controller: ftpPort,
            keyboardType: TextInputType.number,
            decoration: const InputDecoration(labelText: 'FTP port'),
          ),
          TextField(
            controller: passive,
            decoration: const InputDecoration(
              labelText: 'FTP passive ports (optional, e.g. 2122-2130)',
            ),
          ),
          SwitchListTile(
            contentPadding: EdgeInsets.zero,
            title: const Text('Allow public addresses'),
            subtitle: const Text(
              'Off: only local, private and Tailscale networks can connect.',
            ),
            value: allowPublic,
            onChanged: (v) => setState(() => allowPublic = v),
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
        onPressed: () {
          final range = passive.text.trim().split('-');
          Navigator.pop(context, {
            'http_port': int.tryParse(httpPort.text.trim()) ?? 0,
            'ftp_port': int.tryParse(ftpPort.text.trim()) ?? 0,
            'ftp_passive_min': range.length == 2
                ? int.tryParse(range[0].trim()) ?? -1
                : 0,
            'ftp_passive_max': range.length == 2
                ? int.tryParse(range[1].trim()) ?? -1
                : 0,
            'allow_public': allowPublic,
          });
        },
        child: const Text('Save'),
      ),
    ],
  );
}
