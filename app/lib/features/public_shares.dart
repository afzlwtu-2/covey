import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';
import 'package:qr_flutter/qr_flutter.dart';

import 'addons.dart';
import '../core/bridge.dart';
import '../core/screen_cache.dart';
import '../core/ui_helpers.dart';

/// Read-only HTTP/FTP sharing of individual files and folders with devices
/// that are not paired. The agent serves `public-share` configuration.
class PublicShareApi {
  PublicShareApi(this.core);
  final CoreBridge core;

  Future<Map<String, dynamic>> list() async => Map<String, dynamic>.from(
    await core.run(['public-share', 'list']) as Map,
  );

  Future<dynamic> _edit(String op, Map<String, dynamic> body) async {
    final result = await core.run([
      'public-share',
      op,
    ], input: jsonEncode(body));
    // The desktop server exits when nothing is shared; start it again after
    // any change. Android agents always watch the configuration.
    await core.startPublicShareServer();
    return result;
  }

  Future<Map<String, dynamic>> create(Map<String, dynamic> body) async =>
      Map<String, dynamic>.from(await _edit('create', body) as Map);

  Future<void> update(Map<String, dynamic> body) => _edit('update', body);
  Future<void> remove(String id) => _edit('remove', {'id': id});
  Future<void> settings(Map<String, dynamic> body) => _edit('settings', body);
}

/// The latest share listing, shared by Files, Home and the shares screen so
/// that every place shows which items are shared and can stop them.
class PublicShareState {
  static final ValueNotifier<Map<String, dynamic>?> data = ValueNotifier(null);
  static Future<void>? _loading;

  static Future<void> refresh(CoreBridge core) =>
      _loading ??= _load(core).whenComplete(() => _loading = null);

  static Future<void> _load(CoreBridge core) async {
    if (!hasAddon(core, 'public')) {
      data.value = null;
      return;
    }
    try {
      var next = await PublicShareApi(core).list();
      if (await _refreshAppPackage(core, next)) {
        next = await PublicShareApi(core).list();
      }
      data.value = next;
    } catch (_) {
      // Keep the previous listing; screens show their own errors.
    }
  }

  /// An app update installs the APK at a new path; keep its share working.
  static Future<bool> _refreshAppPackage(
    CoreBridge core,
    Map<String, dynamic> listing,
  ) async {
    final share = (listing['shares'] as List? ?? const [])
        .whereType<Map>()
        .where((s) => s['key'] == appPackageKey)
        .firstOrNull;
    if (share == null || !Platform.isAndroid) return false;
    final package = await appPackage();
    if (package == null) return false;
    final alias = appPackageName(package);
    if (share['path'] == package['path'] && share['alias'] == alias) {
      return false;
    }
    await PublicShareApi(
      core,
    ).create({'key': appPackageKey, 'path': package['path'], 'alias': alias});
    return true;
  }

  static List<Map<String, dynamic>> get shares =>
      (data.value?['shares'] as List? ?? const [])
          .map((e) => Map<String, dynamic>.from(e as Map))
          .toList();

  /// Shares that are serving now (not paused or expired).
  static List<Map<String, dynamic>> get active =>
      shares.where((s) => s['active'] == true).toList();

  static bool get serverRunning =>
      (data.value?['server'] as Map?)?['running'] == true;

  /// The share whose path is exactly [nativePath], active or paused.
  static Map<String, dynamic>? forPath(String? nativePath) {
    if (nativePath == null) return null;
    final clean = nativePath.length > 1 && nativePath.endsWith('/')
        ? nativePath.substring(0, nativePath.length - 1)
        : nativePath;
    return shares.where((s) => s['path'] == clean).firstOrNull;
  }

  static Future<void> stop(CoreBridge core, Map share) async {
    await PublicShareApi(core).remove('${share['id']}');
    await refresh(core);
  }
}

const appPackageKey = 'app-package';

/// The installed APK (Android only).
Future<Map<String, dynamic>?> appPackage() async {
  if (!Platform.isAndroid) return null;
  try {
    return await LocalCore.channel.invokeMapMethod<String, dynamic>(
      'appPackage',
    );
  } on PlatformException {
    return null;
  }
}

String appPackageName(Map package) =>
    'Covey-${package['version'] ?? 'app'}.apk';

/// Shares the installed APK over HTTP and FTP so that a nearby phone can
/// install Covey from a browser without pairing or internet access.
Future<void> shareAppPackage(BuildContext context, CoreBridge core) async {
  final messenger = ScaffoldMessenger.maybeOf(context);
  final package = await appPackage();
  if (package == null || package['complete'] != true) {
    messenger?.showSnackBar(
      const SnackBar(
        content: Text('This installation cannot be shared as a single APK.'),
      ),
    );
    return;
  }
  try {
    final share = await PublicShareApi(core).create({
      'key': appPackageKey,
      'path': package['path'],
      'name': 'Covey app',
      'alias': appPackageName(package),
      'http': true,
      'ftp': true,
      'expires_in_hours': 24,
    });
    await core.startPublicShareServer();
    unawaited(PublicShareState.refresh(core));
    if (context.mounted) await showPublicShareLinks(context, core, share);
  } catch (e) {
    messenger?.showSnackBar(
      SnackBar(content: Text('Could not share the app: ${plainError(e)}')),
    );
  }
}

/// A short address such as 192.168.1.5:8780/k7m3pq that is easy to type.
String? typedShareLink(String url) {
  final uri = Uri.tryParse(url);
  if (uri == null || uri.host.isEmpty) return null;
  final host = uri.host.contains(':') ? '[${uri.host}]' : uri.host;
  final path = uri.path.endsWith('/') && uri.path.length > 1
      ? uri.path.substring(0, uri.path.length - 1)
      : uri.path;
  return '$host:${uri.port}$path';
}

/// Shows the links of an existing share, or offers to stop it.
Future<void> manageSharedItem(
  BuildContext context,
  CoreBridge core,
  Map<String, dynamic> share,
) async {
  final action = await showModalBottomSheet<String>(
    context: context,
    builder: (context) => SafeArea(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          ListTile(
            leading: const Icon(Icons.wifi_tethering),
            title: Text('${share['name']}'),
            subtitle: Text(
              [
                [
                  if (share['http'] == true) 'HTTP',
                  if (share['ftp'] == true) 'FTP',
                ].join(' + '),
                if (share['active'] != true)
                  share['disabled'] == true ? 'Paused' : 'Expired',
                '${share['downloads'] ?? 0} downloads',
              ].join(' · '),
            ),
          ),
          ListTile(
            key: const ValueKey('shared-item-links'),
            leading: const Icon(Icons.qr_code_2),
            title: const Text('Show link and password'),
            onTap: () => Navigator.pop(context, 'links'),
          ),
          ListTile(
            key: const ValueKey('shared-item-stop'),
            leading: const Icon(Icons.stop_circle_outlined),
            title: const Text('Stop sharing'),
            onTap: () => Navigator.pop(context, 'stop'),
          ),
        ],
      ),
    ),
  );
  if (!context.mounted) return;
  if (action == 'links') await showPublicShareLinks(context, core, share);
  if (action == 'stop') {
    try {
      await PublicShareState.stop(core, share);
    } catch (e) {
      if (context.mounted) {
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          SnackBar(content: Text('Could not stop sharing: ${plainError(e)}')),
        );
      }
    }
  }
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
  unawaited(PublicShareState.refresh(core));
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
          error = plainError(e);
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
  builder: (_) => _PublicShareLinksDialog(share: share, core: core),
);

class _PublicShareLinksDialog extends StatefulWidget {
  const _PublicShareLinksDialog({required this.share, required this.core});
  final Map<String, dynamic> share;
  final CoreBridge core;
  @override
  State<_PublicShareLinksDialog> createState() =>
      _PublicShareLinksDialogState();
}

class _PublicShareLinksDialogState extends State<_PublicShareLinksDialog> {
  int selected = 0;
  bool stopping = false;

  Future<void> stop() async {
    setState(() => stopping = true);
    try {
      await PublicShareState.stop(widget.core, widget.share);
      if (mounted) Navigator.pop(context);
    } catch (e) {
      if (!mounted) return;
      setState(() => stopping = false);
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
        SnackBar(content: Text('Could not stop sharing: ${plainError(e)}')),
      );
    }
  }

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
                if (typedShareLink(httpUrls[index]) case final typed?) ...[
                  const SizedBox(height: 8),
                  Text(
                    'Type this in any browser',
                    style: Theme.of(context).textTheme.labelMedium,
                  ),
                  SelectableText(
                    typed,
                    key: const ValueKey('public-share-typed-link'),
                    style: Theme.of(context).textTheme.titleLarge?.copyWith(
                      fontFamily: 'monospace',
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                ],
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
        if (share['id'] != null)
          TextButton.icon(
            key: const ValueKey('public-share-links-stop'),
            icon: const Icon(Icons.stop_circle_outlined),
            label: const Text('Stop sharing'),
            onPressed: stopping ? null : stop,
          ),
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
  late Map<String, dynamic>? data = ScreenCache.read(
    widget.core,
    'public-shares',
  );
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
      PublicShareState.data.value = next;
      ScreenCache.write(widget.core, 'public-shares', next);
      if (mounted) {
        setState(() {
          data = next;
          error = null;
        });
      }
    } catch (e) {
      if (mounted) setState(() => error = plainError(e));
    }
  }

  Future<void> act(Future<void> Function() action) async {
    try {
      await action();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(plainError(e))));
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
          if (Platform.isAndroid)
            IconButton(
              key: const ValueKey('public-share-app'),
              tooltip: 'Share this app (APK)',
              icon: const Icon(Icons.android),
              onPressed: () =>
                  shareAppPackage(context, widget.core).then((_) => load()),
            ),
          IconButton(
            tooltip: 'Server settings',
            icon: const Icon(Icons.tune),
            onPressed: data == null ? null : editSettings,
          ),
        ],
      ),
      body: data == null
          ? Center(child: error == null ? null : Text(error!))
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
                            : 'Shares become reachable when the Covey agent is running. '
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
                                if ((share['http_urls'] as List?)?.firstOrNull
                                    case final String url)
                                  ?typedShareLink(url),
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
