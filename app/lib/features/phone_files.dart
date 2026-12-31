import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'addons.dart';
import 'file_browser_widgets.dart';
import 'path_text.dart';
import 'peer_link_badge.dart';
import 'folder_exclusions.dart';
import 'folder_name_dialog.dart';
import 'local_terminal.dart';
import 'registry.dart';
import 'modules.dart';
import 'remote_files.dart';
import 'sync_screen.dart';
import 'folder_pair_sync.dart';
import 'markdown_viewer.dart';
import 'media_viewer.dart';
import 'public_shares.dart';
import 'remote_stream.dart';
import 'vaults.dart';
import '../core/ui_helpers.dart';

class FileManager extends StatefulWidget {
  const FileManager({
    super.key,
    required this.core,
    this.remotePeer,
    this.remoteRoot,
    this.candidates = const [],
    this.embedded = false,
    this.terminalDirectories,
    this.terminalPeer,
    this.appBarBuilder,
    this.openPath,
    this.openPathIsDirectory = false,
  });
  final CoreBridge core;
  final Map<String, dynamic>? remotePeer;
  final String? remoteRoot;
  final List<dynamic> candidates;
  final bool embedded;
  final Future<TerminalDirectories>? terminalDirectories;
  final Map<String, dynamic>? terminalPeer;
  final PreferredSizeWidget Function(List<Widget>)? appBarBuilder;

  /// A path on the device (absolute or `~/…`) to show first; a file shows its folder.
  final String? openPath;

  /// True when [openPath] is already known to be a folder (even if its name contains a dot).
  final bool openPathIsDirectory;
  @override
  State<FileManager> createState() => _FileManagerState();
}

class _Pane {
  bool grid = false;
  bool selecting = false;
  final Set<String> selected = {};
  String device = 'local', root = 'internal', path = '';
  List<Map<String, dynamic>> roots = [], entries = [];
  String? error;
  // True from the start so the first frame shows loading, not "Folder is empty".
  bool busy = true;
}

typedef _FileDrag = ({int pane, List<Map<String, dynamic>> entries});

typedef _DirectoryShortcut = ({String label, String? root, String path});

class _FileManagerState extends State<FileManager> with WidgetsBindingObserver {
  final panes = [_Pane(), _Pane()];
  List<Map<String, dynamic>> localRoots = [];
  final Map<String, _DirectoryShortcut> _terminalShortcuts = {};
  bool _terminalLocationLoaded = false;
  List<dynamic> peers = [];
  bool transferring = false, showHidden = false;
  // The panes fade in once the first listing is ready. Themes with transparent pages (Circuit)
  // show the outgoing screen through a new one, so a list that fills in late flickers.
  bool firstLoaded = false;
  String? notice;
  Timer? _progressDelay;
  bool _showCopyProgress = false;
  String _copyItem = '', _copyPhase = '';
  int _copyIndex = 0, _copyCount = 0, _copiedBytes = 0;
  int? _copyTotal;
  bool _copyWaiting = false, _movingItems = false;
  List<Map> syncFolders = [];
  List<Map> syncPairs = [];
  String? _pendingOpen;
  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    if (widget.remotePeer != null) {
      panes[0].device = '${widget.remotePeer!['id']}';
      panes[0].root = widget.remoteRoot ?? '';
      panes[0].path = '.';
    } else if (widget.terminalPeer case final Map<String, dynamic> target) {
      panes[0].device = target['peer'] as String;
    }
    _pendingOpen = widget.openPath;
    initialize();
    PublicShareState.data.addListener(_sharesChanged);
    PublicShareState.refresh(widget.core);
  }

  void _sharesChanged() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    _progressDelay?.cancel();
    PublicShareState.data.removeListener(_sharesChanged);
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state == AppLifecycleState.resumed && !transferring) {
      initialize();
      PublicShareState.refresh(widget.core);
    }
  }

  Future<void> initialize() async {
    try {
      final settings = await widget.core.appSettings();
      showHidden = settings['show_hidden'] == true;
      try {
        localRoots = (await widget.core.localFiles('roots', {}) as List)
            .map((e) => Map<String, dynamic>.from(e as Map))
            .toList();
      } catch (_) {
        localRoots = <Map<String, dynamic>>[];
      }
      if (!_terminalLocationLoaded && widget.terminalDirectories != null) {
        if (widget.terminalPeer case final Map<String, dynamic> target) {
          await _readRemoteTerminalFolders(target);
        } else {
          await _readLocalTerminalFolders();
        }
        if (!mounted) return;
        _terminalLocationLoaded = true;
      }
      peers = await widget.core.run(['peers']) as List;
      await readSyncFolders();
      for (final pane in panes) {
        await load(pane, roots: true);
      }
      if (mounted) setState(() => firstLoaded = true);
    } catch (e) {
      if (mounted) {
        setState(() {
          notice = plainError(e);
          firstLoaded = true;
          for (final pane in panes) {
            pane.busy = false;
          }
        });
      }
    }
  }

  Future<void> _readLocalTerminalFolders() async {
    final directories = await widget.terminalDirectories!;
    if (!mounted) return;
    for (final path in directories.paths) {
      _terminalShortcuts[path] = _terminalShortcut(path);
    }
    final current = directories.current;
    final shortcut = _terminalShortcuts[current];
    panes[0].root = shortcut?.root ?? 'termux_home';
    panes[0].path = shortcut?.root == null ? '' : shortcut!.path;
    if (current != null && shortcut?.root == null) {
      notice = 'The current tmux directory is outside Files storage.';
    }
  }

  Future<void> _readRemoteTerminalFolders(Map<String, dynamic> target) async {
    try {
      final result = await widget.core.run(
        terminalPeerCommand('terminal-files', target),
      ) as Map;
      if (!mounted) return;
      for (final folder in (result['folders'] as List).whereType<Map>()) {
        final root = folder['root'] as String;
        final path = folder['path'] as String;
        final prefix = switch (root) {
          'home' || 'termux_home' => '~',
          'phone_storage' => '/sdcard',
          'filesystem' => '',
          _ => root,
        };
        final label = path == '.'
            ? (prefix.isEmpty ? '/' : prefix)
            : '$prefix/$path';
        _terminalShortcuts['$root:$path'] = (
          label: label,
          root: root,
          path: path,
        );
      }
      if (result['current'] case final Map current) {
        panes[0].root = current['root'] as String;
        panes[0].path = current['path'] as String;
      }
    } catch (error) {
      if (mounted) notice = _message(error);
    }
  }

  _DirectoryShortcut _terminalShortcut(String path) {
    for (final root in localRoots) {
      final base = root['native_path'] as String?;
      if (base == null || !(path == base || path.startsWith('$base/'))) {
        continue;
      }
      final relative = path == base ? '' : path.substring(base.length + 1);
      if (relative.contains('\\') ||
          relative.split('/').any((part) => part == '..' || part == '.')) {
        break;
      }
      final kind = root['id'] as String;
      final prefix = kind == 'termux_home' ? '~' : '/sdcard';
      return (
        label: relative.isEmpty ? prefix : '$prefix/$relative',
        root: kind,
        path: relative,
      );
    }
    return (label: path, root: null, path: '');
  }

  Future<void> readSyncFolders() async {
    if (!hasAddon(widget.core, 'sync')) {
      syncFolders = [];
      syncPairs = [];
      return;
    }
    try {
      final status = await widget.core.run(['syncthing', 'status']) as Map;
      syncFolders = (status['registered'] as List? ?? [])
          .whereType<Map>()
          .toList();
      final pairs = await widget.core.run(['sync-pairs']);
      syncPairs = pairs is List ? pairs.whereType<Map>().toList() : [];
    } catch (_) {
      // The sync manager reports engine errors; file browsing stays available.
      syncFolders = [];
    }
    if (mounted) setState(() {});
  }

  String? syncActivity(_Pane pane, String path) {
    for (final pair in syncPairs) {
      if (pair['state'] == 'draft') continue;
      for (final key in ['source', 'target']) {
        final location = pair[key] as Map;
        if (location['device'] == pane.device &&
            location['root'] == pane.root &&
            (location['path'] == path ||
                ((location['path'] == '' || location['path'] == '.') &&
                    (path == '' || path == '.')))) {
          return '${pair['state'] ?? 'paused'}';
        }
      }
    }
    if (pane.device != 'local') return null;
    final root = pane.roots.where((r) => r['id'] == pane.root).firstOrNull;
    final base = root?['native_path'] as String?;
    if (base == null) return null;
    final native = path.isEmpty || path == '.' ? base : '$base/$path';
    return syncFolders
            .where((entry) => entry['source'] == native)
            .firstOrNull?['activity']
        as String?;
  }

  late final _media = MediaUrls(widget.core);
  final _thumbs = <String, Future<String>>{};

  Future<String>? thumbnailFor(_Pane pane, String path, String name) {
    if (mediaKindOf(name) != MediaKind.image) return null;
    final native = nativePathOf(pane, path);
    if (native == null) return null;
    return _thumbs.putIfAbsent(native, () => _media.local(native));
  }

  /// Media opens in the built-in viewers; other files show the text preview.
  /// A paired device's media streams with Range requests (no 64 KiB cap).
  Future<void> openFile(_Pane pane, Map<String, dynamic> entry) async {
    final kind = mediaKindOf('${entry['name']}');
    if (hasAddon(widget.core, 'media') &&
        kind != MediaKind.other &&
        pane.device != 'local' &&
        !isRecycleBin(pane)) {
      return openRemoteMedia(pane, entry);
    }
    if (kind == MediaKind.other ||
        nativePathOf(pane, '${entry['path']}') == null) {
      return preview(pane, entry);
    }
    final files = pane.entries
        .where(
          (e) =>
              e['kind'] == 'file' &&
              (showHidden || !'${e['name']}'.startsWith('.')),
        )
        .toList();
    final items = [
      for (final f in files)
        MediaItem(
          name: '${f['name']}',
          url: () => _media.local(nativePathOf(pane, '${f['path']}')!),
        ),
    ];
    final at = files.indexWhere((f) => f['path'] == entry['path']);
    try {
      await openMedia(context, items, at < 0 ? 0 : at);
    } catch (e) {
      if (mounted) setState(() => notice = plainError(e));
    }
  }

  /// The stream server for a paired device's pane, saving into Downloads.
  Future<RemoteStreamServer> streamServer(_Pane pane) async =>
      RemoteStreamServer.forPeer(
        widget.core,
        pane.device,
        await streamKeepDir(widget.core, localRoots),
      );

  Future<void> openRemoteMedia(_Pane pane, Map<String, dynamic> entry) async {
    final root = pane.root;
    final files = pane.entries
        .where(
          (e) =>
              e['kind'] == 'file' &&
              mediaKindOf('${e['name']}') != MediaKind.other &&
              (showHidden || !'${e['name']}'.startsWith('.')),
        )
        .toList();
    RemoteFile remoteFile(RemoteStreamServer server, Map f) => RemoteFile(
      control: server,
      root: root,
      path: '${f['path']}',
      name: '${f['name']}',
      device: deviceName(pane),
    );
    final items = [
      for (final f in files)
        MediaItem(
          name: '${f['name']}',
          url: () async => remoteFile(await streamServer(pane), f).url,
          remote: () async => remoteFile(await streamServer(pane), f),
        ),
    ];
    final at = files.indexWhere((f) => f['path'] == entry['path']);
    try {
      setState(() => notice = 'Opening ${entry['name']}…');
      await openMedia(context, items, at < 0 ? 0 : at);
      if (mounted) setState(() => notice = null);
    } catch (e) {
      if (mounted) setState(() => notice = plainError(e));
    }
  }

  /// Desktop: saves a paired device's file whole (XXH64-checked) into
  /// Downloads and opens it with the default app.
  Future<void> saveAndOpenRemote(
    _Pane pane,
    Map<String, dynamic> entry,
    void Function(String) progress,
  ) async {
    final server = await streamServer(pane);
    final root = pane.root, path = '${entry['path']}';
    var st = await server.keep(root, path);
    while (st.saving) {
      progress(st.keepLine);
      await Future<void>.delayed(const Duration(milliseconds: 400));
      st = await server.status(root, path);
    }
    if (st.keepState != 'saved' || st.keptPath == null) {
      throw StateError(st.keepLine);
    }
    progress('Saved to ${st.keptPath}');
    await Process.start('xdg-open', [
      st.keptPath!,
    ], mode: ProcessStartMode.detached);
  }

  /// Archive formats the core can extract, or null.
  String? archiveKind(String name) {
    final lower = name.toLowerCase();
    if (RegExp(r'\.(zip|jar|apk)$').hasMatch(lower)) return 'zip';
    if (RegExp(r'\.(tar\.gz|tgz|tar\.bz2|tbz2|tar)$').hasMatch(lower)) {
      return 'tar';
    }
    if (lower.endsWith('.gz')) return 'gz';
    return null;
  }

  String _message(Object e) =>
      e is PlatformException ? e.message ?? e.code : plainError(e);

  Future<void> _reloadLocalPanes() async {
    for (final p in panes) {
      if (p.device == 'local') await load(p);
    }
  }

  Future<void> _runFileOp(String working, Future<String> Function() op) async {
    setState(() {
      transferring = true;
      notice = working;
    });
    try {
      notice = await op();
    } catch (e) {
      notice = _message(e);
    }
    await _reloadLocalPanes();
    if (mounted) setState(() => transferring = false);
  }

  Future<String?> _askText(
    String title,
    String label,
    String initial, {
    String action = 'OK',
  }) => showDialog<String>(
    context: context,
    builder: (_) => TextPromptDialog(
      title: title,
      label: label,
      initial: initial,
      action: action,
      selectStem: true,
    ),
  );

  Future<void> renameEntry(_Pane pane, Map<String, dynamic> entry) async {
    final native = nativePathOf(pane, '${entry['path']}');
    if (native == null) return;
    final name = await _askText(
      'Rename',
      'New name',
      '${entry['name']}',
      action: 'Rename',
    );
    if (name == null || name == entry['name'] || !mounted) return;
    await _runFileOp('Renaming…', () async {
      await widget.core.run([
        'fs',
        'rename',
      ], input: jsonEncode({'path': native, 'name': name}));
      return 'Renamed to $name';
    });
  }

  Future<void> compressEntries(
    _Pane pane,
    List<Map<String, dynamic>> entries,
  ) async {
    final sources = [
      for (final e in entries) nativePathOf(pane, '${e['path']}'),
    ].whereType<String>().toList();
    final target = nativePathOf(pane, pane.path);
    if (sources.isEmpty || target == null) return;
    final result = await showDialog<Map<String, String>>(
      context: context,
      builder: (_) => _CompressDialog(
        initialName: entries.length == 1
            ? '${entries.first['name']}'
            : 'Archive',
      ),
    );
    if (result == null || !mounted) return;
    await _runFileOp('Compressing ${sources.length} item(s)…', () async {
      final sum = await widget.core.run(
        ['archive', 'create'],
        input: jsonEncode({
          'sources': sources,
          'target_dir': target,
          'name': result['name'],
          'format': result['format'],
        }),
      ) as Map;
      return 'Created ${'${sum['path']}'.split('/').last} · ${sum['files']} files · ${humanBytes((sum['bytes'] as num? ?? 0).toInt())}';
    });
    setState(() {
      pane.selecting = false;
      pane.selected.clear();
    });
  }

  Future<void> extractArchive(
    _Pane pane,
    Map<String, dynamic> entry, {
    required bool intoOther,
  }) async {
    final archive = nativePathOf(pane, '${entry['path']}');
    final destPane = intoOther ? panes[1 - panes.indexOf(pane)] : pane;
    final target = nativePathOf(destPane, destPane.path);
    if (archive == null || target == null) return;
    await _runFileOp('Extracting ${entry['name']}…', () async {
      final sum = await widget.core.run([
        'archive',
        'extract',
      ], input: jsonEncode({'archive': archive, 'target_dir': target})) as Map;
      final skipped = (sum['skipped'] as num? ?? 0).toInt();
      return 'Extracted to ${'${sum['path']}'.split('/').last} · ${sum['files']} files${skipped > 0 ? ' · $skipped special or unsafe entries skipped' : ''}';
    });
  }

  List<Map<String, dynamic>> selectedEntries(_Pane pane) => pane.entries
      .where((e) => pane.selected.contains('${e['path']}'))
      .toList();

  Future<bool> _confirm(String title, String body, String action) async =>
      await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: Text(title),
          content: Text(body),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              key: const ValueKey('file-batch-confirm'),
              onPressed: () => Navigator.pop(context, true),
              child: Text(action),
            ),
          ],
        ),
      ) ==
      true;

  void _endSelection(_Pane pane) => setState(() {
    pane.selecting = false;
    pane.selected.clear();
  });

  Future<void> batchTransfer(int from, {required bool move}) async {
    final source = panes[from], target = panes[1 - from];
    final items = selectedEntries(source);
    if (transferring ||
        items.isEmpty ||
        !_checkTransfer(source, target, move)) {
      return;
    }
    final destination = target.path;
    if (move &&
        !await _confirm(
          'Move ${items.length} items?',
          'To ${deviceName(target)} · ${target.root}/$destination. '
              'Moving removes the originals after a verified copy or an instant rename.',
          'Move',
        )) {
      return;
    }
    if (mounted) await _transferItems(source, target, items, destination, move);
  }

  Future<void> batchRemove(_Pane pane, {required bool permanent}) async {
    final items = selectedEntries(pane);
    if (items.isEmpty) return;
    if (!await _confirm(
      permanent
          ? 'Delete ${items.length} items permanently?'
          : 'Move ${items.length} items to Recycle Bin?',
      permanent
          ? 'This cannot be undone.'
          : 'You can restore them later from the Recycle Bin.',
      permanent ? 'Delete' : 'Move to Recycle Bin',
    )) {
      return;
    }
    _endSelection(pane);
    var done = 0;
    final failures = <String>[];
    await _runFileOp(
      '${permanent ? 'Deleting' : 'Recycling'} ${items.length} items…',
      () async {
        for (final e in items) {
          try {
            await widget.core.localFiles(permanent ? 'delete' : 'trash', {
              'kind': pane.root,
              'path': e['path'],
            });
            done++;
          } catch (err) {
            failures.add('${e['name']}: ${_message(err)}');
          }
        }
        return '${permanent ? 'Deleted' : 'Moved to Recycle Bin'} $done of ${items.length}${failures.isEmpty ? '' : ' · ${failures.join('; ')}'}';
      },
    );
  }

  Widget _selectionBar(
    int index,
    _Pane pane,
    List<Map<String, dynamic>> visible,
  ) {
    final other = panes[1 - index];
    final count = pane.selected.length;
    final local = pane.device == 'local';
    final allSelected = count > 0 && count == visible.length;
    final cs = Theme.of(context).colorScheme;
    final buttonStyle = IconButton.styleFrom(
      minimumSize: const Size(36, 36),
      padding: EdgeInsets.zero,
      tapTargetSize: MaterialTapTargetSize.shrinkWrap,
    );
    return Container(
      key: ValueKey('file-pane-$index-selection-bar'),
      color: cs.secondaryContainer.withValues(alpha: 0.6),
      padding: const EdgeInsets.symmetric(horizontal: 4),
      child: Row(
        children: [
          Expanded(
            child: Text(
              '$count selected',
              textAlign: TextAlign.center,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(fontSize: 12),
            ),
          ),
          IconButton(
            key: ValueKey('file-pane-$index-select-all'),
            style: buttonStyle,
            tooltip: allSelected ? 'Select none' : 'Select all',
            icon: Icon(
              allSelected ? Icons.deselect : Icons.select_all,
              size: 18,
            ),
            onPressed: () => setState(() {
              if (allSelected) {
                pane.selected.clear();
              } else {
                pane.selected.addAll(visible.map((e) => '${e['path']}'));
              }
            }),
          ),
          if (!isRecycleBin(other))
            IconButton(
              key: ValueKey('file-pane-$index-copy-selected'),
              style: buttonStyle,
              tooltip: 'Copy selected to other pane',
              icon: const Icon(Icons.copy_outlined, size: 18),
              onPressed: count > 0 && !transferring
                  ? () => batchTransfer(index, move: false)
                  : null,
            ),
          PopupMenuButton<String>(
            key: ValueKey('file-pane-$index-selection-actions'),
            style: buttonStyle,
            tooltip: 'Actions for selected items',
            enabled: count > 0 && !transferring,
            icon: const Icon(Icons.more_vert, size: 18),
            onSelected: (action) {
              final items = selectedEntries(pane);
              switch (action) {
                case 'move':
                  batchTransfer(index, move: true);
                case 'compress':
                  compressEntries(pane, items);
                case 'vault':
                  final natives = [
                    for (final e in items) nativePathOf(pane, '${e['path']}'),
                  ].whereType<String>().toList();
                  _endSelection(pane);
                  addToVault(context, widget.core, natives);
                case 'trash':
                  batchRemove(pane, permanent: false);
                case 'delete':
                  batchRemove(pane, permanent: true);
              }
            },
            itemBuilder: (_) => [
              if (canMove(pane, other))
                const PopupMenuItem(
                  value: 'move',
                  child: Text('Move to other pane'),
                ),
              if (local && nativePathOf(pane, pane.path) != null) ...[
                const PopupMenuItem(
                  value: 'compress',
                  child: Text('Compress…'),
                ),
                if (hasAddon(widget.core, 'vaults'))
                  const PopupMenuItem(
                    value: 'vault',
                    child: Text('Add to vault…'),
                  ),
              ],
              if (local) ...[
                const PopupMenuItem(
                  value: 'trash',
                  child: Text('Move to Recycle Bin'),
                ),
                const PopupMenuItem(
                  value: 'delete',
                  child: Text('Delete permanently'),
                ),
              ],
            ],
          ),
        ],
      ),
    );
  }

  /// The absolute path of a local entry, when its root has one.
  String? nativePathOf(_Pane pane, String path) {
    if (pane.device != 'local' || isRecycleBin(pane)) return null;
    final root = pane.roots.where((r) => r['id'] == pane.root).firstOrNull;
    final base = root?['native_path'] as String?;
    if (base == null || base.isEmpty) return null;
    final rel = path == '.' ? '' : path;
    if (rel.isEmpty) return base;
    return base.endsWith('/') ? '$base$rel' : '$base/$rel';
  }

  Future<void> shareViaServer(
    _Pane pane,
    String path, {
    required bool isDirectory,
    String? name,
  }) async {
    final native = nativePathOf(pane, path);
    if (native == null) return;
    await sharePublicly(
      context,
      widget.core,
      nativePath: native,
      name:
          name ??
          (native.split('/').where((p) => p.isNotEmpty).lastOrNull ?? 'Share'),
      isDirectory: isDirectory,
    );
  }

  bool isRecycleBin(_Pane pane) =>
      pane.device == 'local' && pane.root == 'recycle_bin';

  bool _canOpenInTermux(_Pane pane) {
    final workspace = TerminalWorkspaceScope.of(context);
    if (!Platform.isAndroid || workspace == null) return false;
    if (pane.device != 'local') {
      return workspace.openRemoteDirectory != null &&
          pane.root.isNotEmpty &&
          pane.root != 'saf';
    }
    return workspace.openLocalDirectory != null &&
        const {'termux_home', 'internal'}.contains(pane.root) &&
        pane.roots.any(
          (root) => root['id'] == pane.root && root['available'] == true,
        );
  }

  Future<void> _openInTermux(_Pane pane, String path) async {
    final workspace = TerminalWorkspaceScope.of(context);
    if (transferring || workspace == null) return;
    setState(() => transferring = true);
    try {
      if (pane.device == 'local') {
        await workspace.openLocalDirectory?.call(pane.root, path);
      } else {
        final target = widget.terminalPeer;
        await workspace.openRemoteDirectory?.call(
          target?['peer'] == pane.device
              ? target!
              : {'peer': pane.device, 'name': deviceName(pane)},
          pane.root,
          path.isEmpty ? '.' : path,
        );
      }
    } catch (error) {
      if (mounted) setState(() => notice = _message(error));
    } finally {
      if (mounted) setState(() => transferring = false);
    }
  }

  Map? _peerForPane(String id) =>
      peers.whereType<Map>().where((peer) => peer['id'] == id).firstOrNull ??
      (widget.remotePeer?['id'] == id ? widget.remotePeer : null) ??
      (widget.terminalPeer?['peer'] == id ? widget.terminalPeer : null);

  Future<void> _openPaneConnections(_Pane pane) async {
    final id = pane.device;
    final peer = _peerForPane(id);
    if (peer == null) return;
    await Navigator.push<void>(
      context,
      MaterialPageRoute(
        builder: (_) => DeviceDetail(
          core: widget.core,
          peer: Map<String, dynamic>.from(peer),
          registry: FeatureRegistry()..register(RemoteFilesFeature()),
          candidates: widget.candidates,
        ),
      ),
    );
    if (mounted && pane.device == id) await load(pane, roots: true);
  }

  /// The resumable bulk pull (automatic or TAR, waits for the route after a
  /// drop) for one remote folder, in the existing remote folder screen.
  Future<void> _openResumableDownload(
    _Pane pane,
    Map<String, dynamic> entry,
  ) async {
    final id = pane.device;
    final peer = _peerForPane(id);
    if (peer == null) return;
    await Navigator.push<void>(
      context,
      MaterialPageRoute(
        builder: (_) => FileBrowser(
          core: widget.core,
          peer: Map<String, dynamic>.from(peer),
          registry: FeatureRegistry()..register(RemoteFilesFeature()),
          candidates: widget.candidates,
          root: pane.root,
          path: '${entry['path']}',
        ),
      ),
    );
  }

  bool supportsFolderSync(_Pane pane) {
    if (!hasAddon(widget.core, 'sync')) return false;
    if (pane.root.isEmpty || isRecycleBin(pane)) return false;
    if (pane.device != 'local') return true;
    return pane.roots.any(
      (root) =>
          root['id'] == pane.root &&
          root['available'] == true &&
          root['native_path'] != null,
    );
  }

  Future<void> syncFolder(_Pane pane, String path, String name) async {
    if (!supportsFolderSync(pane)) return;
    try {
      String? localPath;
      if (pane.device == 'local') {
        final location = await widget.core.localFiles('sync-location', {
          'kind': pane.root,
          'path': path,
        }) as Map;
        localPath = location['path'] as String;
      }
      if (!mounted) return;
      final source = SyncLocation(
        device: pane.device,
        name: deviceName(pane),
        root: pane.root,
        path: path,
        localPath: localPath,
      );
      final other = panes[1 - panes.indexOf(pane)];
      SyncLocation? target;
      if (other.device != pane.device &&
          supportsFolderSync(other) &&
          other.path.isNotEmpty &&
          other.path != '.') {
        String? targetPath;
        if (other.device == 'local') {
          targetPath =
              (await widget.core.localFiles('sync-location', {
                    'kind': other.root,
                    'path': other.path,
                  }) as Map)['path']
                  as String;
        }
        target = SyncLocation(
          device: other.device,
          name: deviceName(other),
          root: other.root,
          path: other.path,
          localPath: targetPath,
        );
      } else {
        if (!mounted) return;
        target = await pickSyncFolder(
          context,
          widget.core,
          excludeDevice: pane.device,
        );
      }
      if (!mounted || target == null) return;
      await Navigator.push<void>(
        context,
        MaterialPageRoute(
          builder: (_) => FolderPairSync(
            core: widget.core,
            source: source,
            target: target!,
            fullPull: (location) =>
                openFullFolderPull(context, widget.core, location),
          ),
        ),
      );
      await readSyncFolders();
    } catch (e) {
      if (mounted) {
        setState(() {
          notice = plainError(e);
        });
      }
    }
  }

  Future<void> manageSync() async {
    await openFolderSync(context, widget.core);
    await readSyncFolders();
  }

  Future<dynamic> _remoteFileCommand(
    _Pane pane,
    String command, [
    List<String> args = const [],
  ]) {
    final target = widget.terminalPeer;
    return widget.core.run(
      target?['peer'] == pane.device
          ? terminalPeerCommand(command, target!, args)
          : [command, pane.device, ...args],
    );
  }

  Future<List<Map<String, dynamic>>> listAt(_Pane pane, String path) async {
    final entries = <Map<String, dynamic>>[];
    String next = '';
    do {
      final response = pane.device == 'local'
          ? await widget.core.localFiles('list', {
              'kind': pane.root,
              'path': path,
              'next': next,
            }) as Map
          : await _remoteFileCommand(pane, 'list', [
              pane.root,
              path.isEmpty ? '.' : path,
              next,
            ]) as Map;
      entries.addAll(
        (response['entries'] as List).map(
          (e) => Map<String, dynamic>.from(e as Map),
        ),
      );
      next = response['next'] as String? ?? '';
      if (entries.length >= 20000) {
        break;
      }
    } while (next.isNotEmpty);
    return entries;
  }

  Future<void> load(_Pane pane, {bool roots = false}) async {
    if (mounted) {
      setState(() {
        pane.busy = true;
        pane.error = null;
        if (roots) {
          pane.selecting = false;
          pane.selected.clear();
        }
      });
    }
    try {
      if (roots) {
        pane.roots = pane.device == 'local'
            ? localRoots
            : (await _remoteFileCommand(pane, 'roots') as List)
                  .map((e) => Map<String, dynamic>.from(e as Map))
                  .toList();
        if (identical(pane, panes[0]) && _pendingOpen != null) {
          final place = folderInRoots(
            _pendingOpen!,
            pane.roots,
            isDirectory: widget.openPathIsDirectory,
          );
          _pendingOpen = null;
          if (place != null) {
            pane.root = place.root;
            pane.path = place.path;
          } else {
            notice = 'That folder is outside the folders Files can show.';
          }
        }
        if (!pane.roots.any((r) => r['id'] == pane.root)) {
          if (pane.device != 'local' &&
              pane.root == widget.remoteRoot &&
              const {'home', 'termux_home'}.contains(pane.root)) {
            notice = 'Home is unavailable with the current file access.';
          }
          pane.root = pane.roots.isEmpty ? '' : '${pane.roots.first['id']}';
          pane.path = '';
        }
      }
      final selectedRoot = pane.roots
          .where((r) => r['id'] == pane.root)
          .firstOrNull;
      if (pane.device == 'local' &&
          selectedRoot != null &&
          selectedRoot['available'] != true) {
        pane.entries = [];
        pane.error = null;
      } else {
        pane.entries = pane.root.isEmpty ? [] : await listAt(pane, pane.path);
        final visible = {for (final e in pane.entries) '${e['path']}'};
        pane.selected.retainWhere(visible.contains);
      }
    } catch (e) {
      pane.error = plainError(e);
      pane.entries = [];
    }
    if (mounted) {
      setState(() => pane.busy = false);
    }
  }

  Future<void> chooseRoot(_Pane pane, String root, {String path = ''}) async {
    pane.root = root;
    pane.path = path;
    notice = null;
    if (pane.device == 'local') {
      final info = localRoots.firstWhere((r) => r['id'] == root);
      if (info['available'] != true) {
        try {
          if (root == 'internal') {
            await widget.core.requestAppPermission('storage');
          } else {
            await widget.core.pickTargetTree();
          }
          localRoots = (await widget.core.localFiles('roots', {}) as List)
              .map((e) => Map<String, dynamic>.from(e as Map))
              .toList();
          if (localRoots.any(
            (r) => r['id'] == 'internal' && r['available'] == true,
          )) {
            unawaited(
              widget.core.platformCapabilities().catchError(
                (_) => <String, dynamic>{},
              ),
            );
          }
        } catch (e) {
          if (mounted) {
            setState(() => notice = plainError(e));
          }
        }
      }
    }
    await load(pane, roots: true);
    if (!mounted || pane.device != 'local') return;
    for (final other in panes) {
      if (other != pane &&
          other.root == root &&
          _needsAccess(other) &&
          localRoots.any((r) => r['id'] == root && r['available'] == true)) {
        await load(other, roots: true);
      }
    }
  }

  String deviceName(_Pane pane) => pane.device == 'local'
      ? (Platform.isAndroid ? 'This phone' : 'This device')
      : '${_peerForPane(pane.device)?['name'] ?? 'Paired device'}';
  String join(String parent, String child) => child.isEmpty
      ? parent
      : parent.isEmpty || parent == '.'
      ? child
      : '$parent/$child';
  Future<void> preview(_Pane pane, Map<String, dynamic> entry) async {
    Future<Map<String, dynamic>> fetch() async => Map<String, dynamic>.from(
      pane.device == 'local'
          ? await widget.core.localFiles('preview', {
              'kind': pane.root,
              'path': entry['path'],
            }) as Map
          : await widget.core.run([
              'preview',
              pane.device,
              pane.root,
              '${entry['path']}',
            ]) as Map,
    );
    if (isMarkdownName('${entry['name']}')) {
      final folder = '${entry['path']}';
      final cut = folder.lastIndexOf('/');
      await openMarkdownViewer(
        context,
        title: '${entry['name']}',
        subtitle: cut > 0 ? markdownFolderLabel(folder.substring(0, cut)) : '',
        load: () async {
          final data = await fetch();
          return (
            text: '${data['text'] ?? ''}',
            truncated: data['truncated'] == true,
          );
        },
      );
      return;
    }
    try {
      var data = await fetch();
      if (!mounted) {
        return;
      }
      String? saving;
      var savingBusy = false;
      await showDialog<void>(
        context: context,
        builder: (context) => StatefulBuilder(
          builder: (context, setDialogState) => AlertDialog(
            title: Text('${entry['name']}'),
            content: SizedBox(
              width: 560,
              child: SingleChildScrollView(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    if (saving != null)
                      Padding(
                        padding: const EdgeInsets.only(bottom: 8),
                        child: Text(saving!),
                      ),
                    SelectableText(
                      '${data['text']}${data['truncated'] == true ? '\n… Preview shows the first ${humanBytes((data['limit'] as num?)?.toInt() ?? 1 << 20)}' : ''}',
                    ),
                  ],
                ),
              ),
            ),
            actions: [
              if (pane.device != 'local' && Platform.isLinux)
                TextButton(
                  onPressed: savingBusy
                      ? null
                      : () async {
                          setDialogState(() => savingBusy = true);
                          try {
                            await saveAndOpenRemote(
                              pane,
                              entry,
                              (line) => context.mounted
                                  ? setDialogState(() => saving = line)
                                  : null,
                            );
                          } catch (e) {
                            if (context.mounted) {
                              setDialogState(() => saving = plainError(e));
                            }
                          }
                          if (context.mounted) {
                            setDialogState(() => savingBusy = false);
                          }
                        },
                  child: const Text('Save & open'),
                ),
              TextButton(
                onPressed: () async {
                  final result = await fetch();
                  if (context.mounted) {
                    setDialogState(
                      () => data = Map<String, dynamic>.from(result),
                    );
                  }
                },
                child: const Text('Refresh live'),
              ),
              if (pane.device == 'local')
                TextButton(
                  onPressed: () => widget.core.localFiles('open', {
                    'kind': pane.root,
                    'path': entry['path'],
                  }),
                  child: const Text('Open with…'),
                ),
              FilledButton(
                onPressed: () => Navigator.pop(context),
                child: const Text('Close'),
              ),
            ],
          ),
        ),
      );
    } catch (e) {
      if (mounted) {
        setState(() => notice = plainError(e));
      }
    }
  }

  bool termuxWritable(_Pane pane) =>
      pane.device != 'local' &&
      pane.roots.any(
        (root) => root['id'] == pane.root && root['writable'] == true,
      );

  bool canCopy(_Pane source, _Pane target) =>
      !source.busy &&
      !target.busy &&
      !isRecycleBin(source) &&
      !isRecycleBin(target) &&
      (target.device == 'local'
          ? target.roots.any(
              (root) => root['id'] == target.root && root['available'] == true,
            )
          : termuxWritable(target));

  bool canMove(_Pane source, _Pane target) =>
      canCopy(source, target) &&
      (source.device == 'local' ||
          (target.device == 'local' && termuxWritable(source)));

  bool _checkTransfer(_Pane source, _Pane target, bool move) {
    if (move ? canMove(source, target) : canCopy(source, target)) return true;
    showCoveyNotice(
      context,
      target.busy
          ? 'Wait for the destination to load.'
          : target.device == 'local'
          ? 'Choose a destination folder with storage access.'
          : 'Choose a writable folder on ${deviceName(target)}. '
                'For Termux Home, enable Termux files on the receiving device.',
    );
    return false;
  }

  Future<void> transfer(
    int from,
    Map<String, dynamic> entry, {
    required bool move,
    int? to,
    String? targetDirectory,
    bool offerMove = false,
  }) async {
    final source = panes[from], target = panes[to ?? 1 - from];
    if (transferring || !_checkTransfer(source, target, move)) return;
    final destination = targetDirectory ?? target.path;
    final isFolder = entry['kind'] == 'directory';
    var excluded = <String>[];
    if (move || isFolder || offerMove) {
      final storageName =
          target.roots
              .where((root) => root['id'] == target.root)
              .firstOrNull?['name'] ??
          target.root;
      const actionPadding = EdgeInsets.symmetric(horizontal: 12);
      const actionSize = Size(64, 40);
      final choice = await showDialog<bool>(
        context: context,
        builder: (context) => StatefulBuilder(
          builder: (context, setDialogState) => AlertDialog(
            title: Text(
              offerMove
                  ? 'Copy or move ${entry['name']}?'
                  : '${move ? 'Move' : 'Copy'} ${entry['name']}',
            ),
            content: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text('To ${deviceName(target)} · $storageName/$destination'),
                if (move || offerMove)
                  const Text(
                    'Moving removes the original after a verified copy or an instant rename.',
                  ),
                if (isFolder)
                  TextButton.icon(
                    onPressed: () async {
                      final result = await showDialog<List<String>>(
                        context: context,
                        builder: (_) => FolderExclusions(
                          initial: excluded,
                          load: (relative) => listAt(
                            source,
                            join('${entry['path']}', relative),
                          ),
                        ),
                      );
                      if (result != null && context.mounted) {
                        setDialogState(() => excluded = result);
                      }
                    },
                    icon: const Icon(Icons.filter_alt_outlined),
                    label: Text(
                      excluded.isEmpty
                          ? 'Exclude files or subfolders…'
                          : '${excluded.length} exclusions',
                    ),
                  ),
              ],
            ),
            actionsPadding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
            actions: [
              TextButton(
                style: TextButton.styleFrom(
                  padding: actionPadding,
                  minimumSize: actionSize,
                ),
                onPressed: () => Navigator.pop(context),
                child: const Text('Cancel'),
              ),
              if (offerMove)
                OutlinedButton(
                  style: OutlinedButton.styleFrom(
                    padding: actionPadding,
                    minimumSize: actionSize,
                  ),
                  onPressed: () => Navigator.pop(context, false),
                  child: const Text('Copy'),
                ),
              FilledButton(
                style: FilledButton.styleFrom(
                  padding: actionPadding,
                  minimumSize: actionSize,
                ),
                onPressed: () => Navigator.pop(context, move || offerMove),
                child: Text(move || offerMove ? 'Move' : 'Copy'),
              ),
            ],
          ),
        ),
      );
      if (choice == null || !mounted) return;
      move = choice;
    }
    await _transferItems(source, target, [entry], destination, move, excluded);
  }

  Future<void> _transferItems(
    _Pane source,
    _Pane target,
    List<Map<String, dynamic>> entries,
    String destination,
    bool move, [
    List<String> excluded = const [],
  ]) async {
    if (transferring) return;
    setState(() {
      transferring = true;
      _movingItems = move;
      _copyCount = entries.length;
      notice = null;
      source.selecting = false;
      source.selected.clear();
    });
    _progressDelay = Timer(const Duration(milliseconds: 300), () {
      if (mounted) setState(() => _showCopyProgress = true);
    });
    final failures = <String>[];
    var sourceRemaining = false;
    for (final (index, entry) in entries.indexed) {
      _copyIndex = index + 1;
      _copyItem = '${entry['name']}';
      try {
        final remaining = await _performTransfer(
          source,
          target,
          entry,
          destination,
          move,
          excluded,
        );
        sourceRemaining = sourceRemaining || remaining;
      } catch (e) {
        failures.add('${entry['name']}. ${_message(e)}');
      }
    }
    _progressDelay?.cancel();
    if (!mounted) return;
    setState(() => _showCopyProgress = false);
    if (move && !identical(source, target)) await load(source);
    if (!mounted) return;
    await load(target);
    if (!mounted) return;
    setState(() {
      _copyCount = 0;
      transferring = false;
    });
    if (failures.isNotEmpty) {
      final done = entries.length - failures.length;
      showCoveyNotice(
        context,
        '${move ? 'Moved' : 'Copied'} $done of ${entries.length}. ${failures.first}',
        duration: const Duration(seconds: 4),
      );
    } else if (sourceRemaining) {
      showCoveyNotice(context, 'Some items remain in the source folder.');
    } else if (destination != target.path) {
      showCoveyNotice(
        context,
        '${move ? 'Moved' : 'Copied'} ${entries.length} '
        '${entries.length == 1 ? 'item' : 'items'} to ${destination.split('/').last}.',
      );
    }
  }

  void _startCopyPhase(String phase) {
    if (!mounted) return;
    setState(() {
      _copyPhase = phase;
      _copiedBytes = 0;
      _copyTotal = null;
      _copyWaiting = false;
    });
  }

  void _copyProgress(Map<String, dynamic> event) {
    if (!mounted) return;
    final total = (event['total_bytes'] as num?)?.toInt();
    final bytes =
        (event['sent_bytes'] as num?)?.toInt() ??
        (event['copied_bytes'] as num?)?.toInt() ??
        (event['verified_bytes'] as num?)?.toInt();
    if (total != null && bytes != null) {
      setState(() {
        _copyTotal = total;
        _copiedBytes = bytes.clamp(0, total);
        _copyWaiting = false;
      });
    } else if (event['transfer_state'] == 'waiting') {
      setState(() => _copyWaiting = true);
    } else if (event['transfer_state'] == 'resuming') {
      setState(() => _copyWaiting = false);
    }
  }

  Future<dynamic> _remoteTransfer(
    _Pane pane,
    String command,
    List<String> arguments,
  ) {
    final target = widget.terminalPeer;
    return widget.core.runFileTransfer(
      target?['peer'] == pane.device
          ? terminalPeerCommand(command, target!, arguments)
          : [command, pane.device, ...arguments],
      _copyProgress,
    );
  }

  Future<Map> _push(
    _Pane target,
    String destination,
    String path,
    bool move,
    List<String> excludes,
  ) async {
    _startCopyPhase('Sending to ${deviceName(target)}');
    return await _remoteTransfer(target, 'file-push', [
      target.root,
      destination.isEmpty ? '.' : destination,
      path,
      move ? 'move' : 'copy',
      ...excludes,
    ]) as Map;
  }

  Future<bool> _performTransfer(
    _Pane source,
    _Pane target,
    Map<String, dynamic> entry,
    String destination,
    bool move,
    List<String> excluded,
  ) async {
    final core = widget.core;
    final name = entry['name'] as String;
    final path = entry['path'] as String;
    if (name.isEmpty || name == '.' || name == '..' || name.contains('/')) {
      throw StateError('This item has an invalid name.');
    }
    if (source.device == 'local' && target.device == 'local') {
      _startCopyPhase(move ? 'Moving' : 'Copying');
      final result = await core.localFileTransfer('transfer', {
        'source': {'kind': source.root, 'path': path},
        'target': {'kind': target.root, 'path': destination},
        'move': move,
        'excludes': excluded,
      }, _copyProgress) as Map;
      return move && result['source_remaining'] == true;
    }
    if (source.device == 'local') {
      final ref = {'kind': source.root, 'path': path, 'excludes': excluded};
      _startCopyPhase('Preparing to send');
      final location = await core.localFileTransfer(
        'upload-source',
        ref,
        _copyProgress,
      ) as Map;
      final stage = location['stage'] as String?;
      var uploaded = false;
      try {
        final receipt = await _push(
          target,
          destination,
          location['path'] as String,
          move && stage == null,
          excluded,
        );
        uploaded = true;
        return stage == null
            ? move && receipt['source_remaining'] == true
            : (await core.localFiles('finish-upload', {
                        ...ref,
                        'stage': stage,
                        'move': move,
                      })) ==
                      true &&
                  move;
      } finally {
        if (!uploaded && stage != null) {
          await core.localFiles('finish-upload', {
            ...ref,
            'stage': stage,
            'move': false,
          });
        }
      }
    }
    // Between two peers, use the same verified pull and push as a local copy.
    // Keep the staging private and preserve the basename for the upload.
    Directory? temporary;
    try {
      final remoteTarget = target.device != 'local';
      final String staging;
      if (remoteTarget) {
        temporary = await Directory(core.downloads).parent
            .createTemp('.covey-copy-');
        staging = '${temporary.path}/$name';
      } else if (Platform.isAndroid) {
        staging =
            '${core.downloads}/$name-${DateTime.now().microsecondsSinceEpoch}';
      } else {
        final folder = await core.localFiles('sync-location', {
          'kind': target.root,
          'path': destination,
        }) as Map;
        staging = '${folder['path']}/$name';
      }
      _startCopyPhase('Receiving from ${deviceName(source)}');
      final receipt = await _remoteTransfer(source, 'pull', [
        source.root,
        path,
        staging,
        ...excluded,
      ]) as Map;
      if (remoteTarget) {
        await _push(target, destination, staging, false, const []);
      } else if (Platform.isAndroid) {
        _startCopyPhase('Saving to the destination');
        await core.localFileTransfer('import', {
          'source_path': staging,
          'target': {'kind': target.root, 'path': destination},
          'name': name,
          if (termuxWritable(source)) 'evict_staging': true,
        }, _copyProgress);
      }
      if (!move) return false;
      final digest = receipt['source_xxh64'];
      if (digest is! String) {
        throw StateError(
          'Copy verified. The original was kept because the source receipt is missing.',
        );
      }
      _startCopyPhase('Removing the original');
      final result = await _remoteTransfer(source, 'file-remove', [
        source.root,
        path,
        digest,
        ...excluded,
      ]) as Map;
      return result['source_remaining'] == true;
    } finally {
      await temporary?.delete(recursive: true);
    }
  }

  Future<void> trashEntry(
    _Pane pane,
    Map<String, dynamic> entry, {
    bool confirm = false,
  }) async {
    if (pane.device != 'local' || isRecycleBin(pane)) return;
    if (confirm) {
      final ok = await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: Text('Move ${entry['name']} to Recycle Bin?'),
          content: const Text(
            'You can restore this item later or delete it permanently from the Recycle Bin.',
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: const Text('Cancel'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(context, true),
              child: const Text('Move to Recycle Bin'),
            ),
          ],
        ),
      );
      if (ok != true || !mounted) return;
    }
    setState(() {
      transferring = true;
      notice = null;
    });
    try {
      await widget.core.localFiles('trash', {
        'kind': pane.root,
        'path': entry['path'],
      });
      notice = 'Moved ${entry['name']} to Recycle Bin';
      await load(pane);
      for (final p in panes) {
        if (!identical(p, pane) && p.device == 'local') {
          await load(p);
        }
      }
    } catch (e) {
      notice = plainError(e);
    }
    if (mounted) {
      setState(() => transferring = false);
    }
  }

  Future<void> restoreEntry(_Pane pane, Map<String, dynamic> entry) async {
    if (!isRecycleBin(pane)) return;
    setState(() {
      transferring = true;
      notice = null;
    });
    try {
      await widget.core.localFiles('restore', {'path': entry['path']});
      notice = 'Restored ${entry['name']}';
      await load(pane);
      for (final p in panes) {
        if (!identical(p, pane) && p.device == 'local') {
          await load(p);
        }
      }
    } catch (e) {
      notice = plainError(e);
    }
    if (mounted) {
      setState(() => transferring = false);
    }
  }

  Future<void> deleteEntry(_Pane pane, Map<String, dynamic> entry) async {
    if (pane.device != 'local') return;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('Delete ${entry['name']} permanently?'),
        content: Text(
          'This permanently deletes ${entry['name']} and cannot be undone.',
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
    if (confirmed != true || !mounted) return;
    setState(() {
      transferring = true;
      notice = null;
    });
    try {
      await widget.core.localFiles('delete', {
        'kind': pane.root,
        'path': entry['path'],
      });
      notice = 'Deleted ${entry['name']}';
      await load(pane);
      for (final p in panes) {
        if (!identical(p, pane) && p.device == 'local') {
          await load(p);
        }
      }
    } catch (e) {
      notice = plainError(e);
    }
    if (mounted) {
      setState(() => transferring = false);
    }
  }

  Future<void> emptyRecycleBin(_Pane pane) async {
    if (!isRecycleBin(pane) || pane.entries.isEmpty) return;
    final confirmed = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: const Text('Empty Recycle Bin?'),
        content: Text(
          'Permanently delete all ${pane.entries.length} item(s) in the Recycle Bin? This cannot be undone.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('Empty'),
          ),
        ],
      ),
    );
    if (confirmed != true || !mounted) return;
    setState(() {
      transferring = true;
      notice = null;
    });
    try {
      await widget.core.localFiles('empty-trash', {});
      notice = 'Recycle Bin emptied';
      await load(pane);
    } catch (e) {
      notice = plainError(e);
    }
    if (mounted) {
      setState(() => transferring = false);
    }
  }

  Future<void> newFolder(_Pane pane) async {
    final name = await showDialog<String>(
      context: context,
      builder: (_) => const FolderNameDialog(),
    );
    if (name == null) {
      return;
    }
    try {
      await widget.core.localFiles('mkdir', {
        'kind': pane.root,
        'path': pane.path,
        'name': name,
      });
      await load(pane);
    } catch (e) {
      if (mounted) {
        setState(() => notice = plainError(e));
      }
    }
  }

  Widget _entryTile(
    int index,
    _Pane pane,
    _Pane other,
    bool canSync,
    Map<String, dynamic> entry,
  ) {
    final isDir = entry['kind'] == 'directory';
    final inTrash = isRecycleBin(pane);
    final cs = Theme.of(context).colorScheme;
    final selecting = pane.selecting && !inTrash;
    final isSelected = pane.selected.contains('${entry['path']}');
    final publicShare = inTrash
        ? null
        : PublicShareState.forPath(nativePathOf(pane, '${entry['path']}'));
    void toggle() => setState(() {
      if (!pane.selected.remove('${entry['path']}')) {
        pane.selected.add('${entry['path']}');
      }
    });
    final rawTile = ListTile(
      selected: selecting && isSelected,
      dense: true,
      contentPadding: const EdgeInsets.only(left: 8),
      minLeadingWidth: 18,
      horizontalTitleGap: 7,
      minTileHeight: 44,
      leading: selecting
          ? Checkbox(
              value: isSelected,
              onChanged: transferring ? null : (_) => toggle(),
            )
          : isDir
          ? (inTrash
                ? const Icon(Icons.folder_outlined, size: 18)
                : SyncedFolderIcon(
                    activity: syncActivity(pane, '${entry['path']}'),
                  ))
          : Icon(mediaIcon(mediaKindOf('${entry['name']}')), size: 18),
      title: Row(
        children: [
          Flexible(
            child: Text(
              '${entry['name']}',
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(fontSize: 12),
            ),
          ),
          if (publicShare != null)
            Padding(
              padding: const EdgeInsets.only(left: 4),
              child: Tooltip(
                message: publicShare['active'] == true
                    ? 'Shared over HTTP/FTP'
                    : 'HTTP/FTP share paused or expired',
                child: Icon(
                  Icons.wifi_tethering,
                  key: ValueKey('file-shared-badge-${entry['path']}'),
                  size: 14,
                  color: publicShare['active'] == true
                      ? cs.primary
                      : cs.onSurfaceVariant,
                ),
              ),
            ),
        ],
      ),
      subtitle: isDir && !inTrash
          ? null
          : Text(
              inTrash
                  ? '${entry['original_label'] ?? 'Deleted'}'
                  : humanBytes((entry['size'] as num? ?? 0).toInt()),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
            ),
      onTap: transferring
          ? null
          : selecting
          ? toggle
          : () {
              if (inTrash) {
                showDialog<void>(
                  context: context,
                  builder: (context) => AlertDialog(
                    title: Text('${entry['name']}'),
                    content: Text(
                      'Original location: ${entry['original_label'] ?? 'Unknown'}',
                    ),
                    actions: [
                      TextButton(
                        onPressed: () => Navigator.pop(context),
                        child: const Text('Close'),
                      ),
                      TextButton(
                        onPressed: () {
                          Navigator.pop(context);
                          deleteEntry(pane, entry);
                        },
                        child: const Text('Delete permanently'),
                      ),
                      FilledButton(
                        onPressed: () {
                          Navigator.pop(context);
                          restoreEntry(pane, entry);
                        },
                        child: const Text('Restore'),
                      ),
                    ],
                  ),
                );
              } else if (isDir) {
                pane.path = '${entry['path']}';
                load(pane);
              } else {
                openFile(pane, entry);
              }
            },
      trailing: selecting
          ? null
          : PopupMenuButton<String>(
              tooltip: 'File actions',
              enabled: !transferring,
              onSelected: (value) {
                switch (value) {
                  case 'terminal':
                    _openInTermux(pane, '${entry['path']}');
                  case 'sync':
                    syncFolder(pane, '${entry['path']}', '${entry['name']}');
                  case 'open':
                    openFile(pane, entry);
                  case 'select':
                    setState(() {
                      pane.selecting = true;
                      pane.selected.add('${entry['path']}');
                    });
                  case 'rename':
                    renameEntry(pane, entry);
                  case 'compress':
                    compressEntries(pane, [entry]);
                  case 'extract':
                    extractArchive(pane, entry, intoOther: false);
                  case 'extract-other':
                    extractArchive(pane, entry, intoOther: true);
                  case 'vault':
                    final native = nativePathOf(pane, '${entry['path']}');
                    if (native != null) {
                      addToVault(context, widget.core, [native]);
                    }
                  case 'public':
                    shareViaServer(
                      pane,
                      '${entry['path']}',
                      isDirectory: isDir,
                      name: '${entry['name']}',
                    );
                  case 'public-manage':
                    if (publicShare != null) {
                      manageSharedItem(context, widget.core, publicShare);
                    }
                  case 'bulk':
                    _openResumableDownload(pane, entry);
                  case 'copy':
                    transfer(index, entry, move: false);
                  case 'move':
                    transfer(index, entry, move: true);
                  case 'trash':
                    trashEntry(pane, entry);
                  case 'restore':
                    restoreEntry(pane, entry);
                  case 'delete':
                    deleteEntry(pane, entry);
                }
              },
              itemBuilder: (_) => inTrash
                  ? const [
                      PopupMenuItem(value: 'restore', child: Text('Restore')),
                      PopupMenuItem(
                        value: 'delete',
                        child: Text('Delete permanently'),
                      ),
                    ]
                  : [
                      const PopupMenuItem(
                        value: 'select',
                        child: Text('Select'),
                      ),
                      if (isDir && _canOpenInTermux(pane))
                        const PopupMenuItem(
                          value: 'terminal',
                          child: Text('Open in Termux'),
                        ),
                      if (nativePathOf(pane, '${entry['path']}') != null) ...[
                        const PopupMenuItem(
                          value: 'rename',
                          child: Text('Rename'),
                        ),
                        const PopupMenuItem(
                          value: 'compress',
                          child: Text('Compress…'),
                        ),
                        if (!isDir &&
                            archiveKind('${entry['name']}') != null) ...[
                          const PopupMenuItem(
                            value: 'extract',
                            child: Text('Extract here'),
                          ),
                          if (nativePathOf(other, other.path) != null)
                            const PopupMenuItem(
                              value: 'extract-other',
                              child: Text('Extract to other pane'),
                            ),
                        ],
                      ],
                      if (isDir && canSync)
                        const PopupMenuItem(
                          value: 'sync',
                          child: Text('Sync folder…'),
                        ),
                      if (!isRecycleBin(other))
                        const PopupMenuItem(
                          value: 'copy',
                          child: Text('Copy to other pane'),
                        ),
                      if (canMove(pane, other))
                        const PopupMenuItem(
                          value: 'move',
                          child: Text('Move to other pane'),
                        ),
                      if (isDir && pane.device != 'local')
                        const PopupMenuItem(
                          value: 'bulk',
                          child: Text('Download (resumable, TAR)…'),
                        ),
                      if (entry['kind'] == 'file')
                        const PopupMenuItem(
                          value: 'open',
                          child: Text('Open / live preview'),
                        ),
                      if (publicShare != null)
                        const PopupMenuItem(
                          value: 'public-manage',
                          child: Text('Shared via HTTP / FTP: link or stop…'),
                        )
                      else if (hasAddon(widget.core, 'public') &&
                          pane.device == 'local' &&
                          nativePathOf(pane, '${entry['path']}') != null)
                        const PopupMenuItem(
                          value: 'public',
                          child: Text('Share via HTTP / FTP…'),
                        ),
                      if (pane.device == 'local' &&
                          nativePathOf(pane, '${entry['path']}') != null)
                        if (hasAddon(widget.core, 'vaults'))
                          const PopupMenuItem(
                            value: 'vault',
                            child: Text('Add to vault…'),
                          ),
                      if (pane.device == 'local') ...[
                        const PopupMenuItem(
                          value: 'trash',
                          child: Text('Move to Recycle Bin'),
                        ),
                        const PopupMenuItem(
                          value: 'delete',
                          child: Text('Delete permanently'),
                        ),
                      ],
                    ],
            ),
    );
    final tile = pane.grid
        ? MediaGridTile(
            key: ValueKey('file-grid-$index-${entry['path']}'),
            name: '${entry['name']}',
            isDirectory: isDir,
            subtitle: switch ([
              if (publicShare != null) 'Shared',
              if (!isDir && !inTrash)
                humanBytes((entry['size'] as num? ?? 0).toInt()),
            ].join(' · ')) {
              '' => null,
              final text => text,
            },
            thumbnail: !isDir && !inTrash
                ? thumbnailFor(pane, '${entry['path']}', '${entry['name']}')
                : null,
            leadingBadge: isDir && !inTrash
                ? SyncedFolderIcon(
                    activity: syncActivity(pane, '${entry['path']}'),
                  )
                : null,
            onTap: rawTile.onTap,
            menu: selecting ? null : rawTile.trailing,
            selected: selecting ? isSelected : null,
          )
        : rawTile;
    if (inTrash) return tile;

    Widget targetTile = tile;
    if (isDir) {
      targetTile = DragTarget<_FileDrag>(
        onWillAcceptWithDetails: (details) =>
            _canDrop(details.data, index, '${entry['path']}', onFolder: true),
        onAcceptWithDetails: (details) =>
            _drop(details.data, index, '${entry['path']}'),
        builder: (_, candidates, _) => candidates.isEmpty
            ? tile
            : Material(
                color: cs.primary.withValues(alpha: 0.16),
                shape: RoundedRectangleBorder(
                  side: BorderSide(color: cs.primary),
                  borderRadius: BorderRadius.circular(8),
                ),
                child: tile,
              ),
      );
    }
    if (transferring || (selecting && !isSelected)) return targetTile;
    final items = selecting ? selectedEntries(pane) : [entry];
    final data = (pane: index, entries: items);
    final compactFeedback = MediaQuery.sizeOf(context).width < 600;
    final feedback = Material(
      elevation: 6,
      color: cs.primaryContainer,
      borderRadius: BorderRadius.circular(12),
      child: ConstrainedBox(
        constraints: compactFeedback
            ? const BoxConstraints.tightFor(width: 80)
            : const BoxConstraints(maxWidth: 220),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
          child: Text(
            items.length == 1 ? '${entry['name']}' : '${items.length} items',
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            textAlign: TextAlign.center,
            style: TextStyle(
              color: cs.onPrimaryContainer,
              fontWeight: FontWeight.w600,
            ),
          ),
        ),
      ),
    );
    final ghost = Opacity(opacity: 0.4, child: targetTile);
    return Platform.isAndroid || Platform.isIOS
        ? LongPressDraggable<_FileDrag>(
            data: data,
            feedback: feedback,
            dragAnchorStrategy: compactFeedback
                ? (_, _, _) => const Offset(40, -12)
                : pointerDragAnchorStrategy,
            childWhenDragging: ghost,
            maxSimultaneousDrags: 1,
            hapticFeedbackOnStart: false,
            child: targetTile,
          )
        : Draggable<_FileDrag>(
            data: data,
            feedback: feedback,
            dragAnchorStrategy: pointerDragAnchorStrategy,
            childWhenDragging: ghost,
            maxSimultaneousDrags: 1,
            child: targetTile,
          );
  }

  bool _canDrop(
    _FileDrag drag,
    int index,
    String destination, {
    bool onFolder = false,
  }) {
    if (transferring || (drag.pane == index && !onFolder)) return false;
    final source = panes[drag.pane], target = panes[index];
    if (isRecycleBin(target)) {
      return source.device == 'local' && drag.entries.length == 1;
    }
    if (!canCopy(source, target)) return false;
    if (source.device != target.device || source.root != target.root) {
      return true;
    }
    if ((source.path == '.' ? '' : source.path) ==
        (destination == '.' ? '' : destination)) {
      return false;
    }
    return drag.entries.every((entry) {
      final path = entry['path'] as String;
      return destination != path && !destination.startsWith('$path/');
    });
  }

  void _drop(_FileDrag drag, int index, String destination) {
    final source = panes[drag.pane], target = panes[index];
    if (isRecycleBin(target)) {
      trashEntry(source, drag.entries.single, confirm: true);
    } else if (!source.selecting &&
        drag.entries.length == 1 &&
        canMove(source, target)) {
      transfer(
        drag.pane,
        drag.entries.single,
        move: false,
        to: index,
        targetDirectory: destination,
        offerMove: true,
      );
    } else {
      _transferItems(source, target, drag.entries, destination, false);
    }
  }

  bool _needsAccess(_Pane pane) =>
      pane.device == 'local' &&
      pane.roots.any((r) => r['id'] == pane.root && r['available'] != true);

  // One Android grant covers both panes when they start on the same blocked root.
  bool get _sharedPrompt =>
      panes.every(_needsAccess) &&
      panes.first.root == panes.last.root &&
      !panes.any((p) => p.busy);

  Widget pane(int index) {
    final pane = panes[index];
    final other = panes[1 - index];
    final canSync = supportsFolderSync(pane);
    final inTrash = isRecycleBin(pane);
    final entries = pane.entries
        .where(
          (entry) =>
              inTrash || showHidden || !'${entry['name']}'.startsWith('.'),
        )
        .toList();
    final cs = Theme.of(context).colorScheme;
    return DragTarget<_FileDrag>(
      key: ValueKey('file-pane-$index-drop'),
      onWillAcceptWithDetails: (details) =>
          _canDrop(details.data, index, pane.path),
      onAcceptWithDetails: (details) => _drop(details.data, index, pane.path),
      builder: (context, candidates, rejected) => Material(
        color: candidates.isEmpty
            ? Colors.transparent
            : cs.primaryContainer.withValues(alpha: 0.35),
        shape: candidates.isNotEmpty
            ? RoundedRectangleBorder(
                side: BorderSide(color: cs.primary, width: 1.5),
              )
            : null,
        child: Column(
          children: [
            _paneLocation(index, pane),
            _paneToolbar(index, pane, inTrash: inTrash, canSync: canSync),
            if (pane.selecting) _selectionBar(index, pane, entries),
            // A fixed-height slot, so the list does not jump when loading starts or ends.
            SizedBox(
              height: 4,
              child: pane.busy && !transferring
                  ? const LinearProgressIndicator()
                  : null,
            ),
            if (pane.error != null)
              Padding(
                padding: const EdgeInsets.all(8),
                child: Text(pane.error!, style: const TextStyle(fontSize: 11)),
              ),
            Expanded(
              child: _needsAccess(pane) && !pane.busy
                  ? Center(
                      key: ValueKey('file-pane-$index-storage-prompt'),
                      child: SingleChildScrollView(
                        padding: const EdgeInsets.all(16),
                        child: Column(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Icon(
                              Icons.folder_off_outlined,
                              size: 32,
                              color: cs.primary,
                            ),
                            const SizedBox(height: 8),
                            Text(
                              'Phone storage access needed',
                              textAlign: TextAlign.center,
                              style: Theme.of(context).textTheme.titleSmall
                                  ?.copyWith(fontWeight: FontWeight.w700),
                            ),
                            const SizedBox(height: 6),
                            Text(
                              'To browse internal storage, allow All files access in Android settings.',
                              textAlign: TextAlign.center,
                              style: Theme.of(context).textTheme.bodySmall,
                            ),
                            const SizedBox(height: 12),
                            Wrap(
                              spacing: 8,
                              runSpacing: 8,
                              alignment: WrapAlignment.center,
                              children: [
                                FilledButton.icon(
                                  key: ValueKey(
                                    'file-pane-$index-grant-storage',
                                  ),
                                  onPressed: transferring
                                      ? null
                                      : () => chooseRoot(
                                          pane,
                                          pane.root,
                                          path: pane.path,
                                        ),
                                  icon: const Icon(
                                    Icons.verified_user_outlined,
                                    size: 16,
                                  ),
                                  label: const Text('Grant storage access'),
                                ),
                                if (pane.roots.any(
                                  (r) =>
                                      r['id'] == 'termux_home' &&
                                      r['available'] == true,
                                ))
                                  OutlinedButton.icon(
                                    key: ValueKey(
                                      'file-pane-$index-open-termux-home',
                                    ),
                                    onPressed: transferring
                                        ? null
                                        : () => chooseRoot(pane, 'termux_home'),
                                    icon: const Icon(
                                      Icons.terminal_outlined,
                                      size: 16,
                                    ),
                                    label: const Text('Open Termux Home'),
                                  ),
                              ],
                            ),
                          ],
                        ),
                      ),
                    )
                  : entries.isEmpty && !pane.busy && pane.error == null
                  ? FileEmptyView(
                      message: inTrash
                          ? 'Recycle Bin is empty'
                          : 'Folder is empty',
                    )
                  : pane.grid
                  ? FileMediaGridView(
                      key: ValueKey('file-pane-$index-grid'),
                      padding: const EdgeInsets.all(4),
                      maxCrossAxisExtent: 132,
                      childAspectRatio: 0.8,
                      itemCount: entries.length,
                      itemBuilder: (context, entryIndex) => _entryTile(
                        index,
                        pane,
                        other,
                        canSync,
                        entries[entryIndex],
                      ),
                    )
                  : ListView.builder(
                      itemCount: entries.length,
                      itemBuilder: (context, entryIndex) => _entryTile(
                        index,
                        pane,
                        other,
                        canSync,
                        entries[entryIndex],
                      ),
                    ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _locationPicker({
    required Key key,
    required String label,
    required IconData icon,
    required String? value,
    required List<DropdownMenuItem<String>> items,
    required ValueChanged<String?> onChanged,
    String? hint,
    DropdownButtonBuilder? selectedItemBuilder,
    Widget? trailing,
  }) => Semantics(
    label: label,
    child: SizedBox(
      height: 40,
      child: LayoutBuilder(
        builder: (context, box) => Row(
          children: [
            Icon(icon, size: 16),
            const SizedBox(width: 8),
            Expanded(
              child: DropdownButtonHideUnderline(
                child: DropdownButton<String>(
                  key: key,
                  isExpanded: true,
                  isDense: true,
                  value: value,
                  hint: hint == null
                      ? null
                      : Text(hint, overflow: TextOverflow.ellipsis),
                  iconSize: 18,
                  borderRadius: BorderRadius.circular(12),
                  // Two panes on a phone make each picker half the screen; its menu may use
                  // nearly all of it, so folder paths stay readable.
                  menuWidth: MediaQuery.sizeOf(context).width < 600
                      ? MediaQuery.sizeOf(context).width - 24
                      : null,
                  style: Theme.of(context).textTheme.bodyMedium,
                  selectedItemBuilder: selectedItemBuilder,
                  items: items,
                  onChanged: transferring ? null : onChanged,
                ),
              ),
            ),
            // The link chip keeps to under half the row; the device name keeps the rest.
            if (trailing != null) ...[
              const SizedBox(width: 4),
              ConstrainedBox(
                constraints: BoxConstraints(maxWidth: box.maxWidth * 0.42),
                child: trailing,
              ),
            ],
          ],
        ),
      ),
    ),
  );

  /// The link a remote pane's files use (LAN, Tailscale, Relay…); a tap opens its connection
  /// method, which the chip replaces in the pane toolbar.
  Widget _paneLink(int index, _Pane pane) {
    final connection = IconButton(
      key: ValueKey('file-pane-$index-connection'),
      tooltip: 'Connection method',
      style: IconButton.styleFrom(
        padding: EdgeInsets.zero,
        minimumSize: const Size(32, 32),
        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
      ),
      onPressed: transferring ? null : () => _openPaneConnections(pane),
      icon: const Icon(Icons.settings_ethernet, size: 18),
    );
    return PeerLinkBadge(
      key: ValueKey('file-pane-$index-link'),
      core: widget.core,
      peer: pane.device,
      service: 'files',
      onTap: transferring ? null : () => _openPaneConnections(pane),
      tapTooltip: 'Connection method',
      placeholder: connection,
    );
  }

  Widget _paneLocation(int index, _Pane pane) => Padding(
    padding: const EdgeInsets.fromLTRB(8, 0, 8, 0),
    child: Column(
      children: [
        _locationPicker(
          key: ValueKey('file-pane-$index-device'),
          label: index == 0 ? 'Left device' : 'Right device',
          icon: Icons.devices_outlined,
          value: pane.device,
          items: [
            DropdownMenuItem(
              value: 'local',
              child: Text(Platform.isAndroid ? 'This phone' : 'This device'),
            ),
            if (pane.device != 'local' &&
                !peers.any(
                  (p) => p['id'] == pane.device && p['status'] == 'paired',
                ))
              DropdownMenuItem(
                value: pane.device,
                enabled: false,
                child: Text(deviceName(pane), overflow: TextOverflow.ellipsis),
              ),
            for (final peer in peers.where((p) => p['status'] == 'paired'))
              DropdownMenuItem(
                value: '${peer['id']}',
                child: Text('${peer['name']}', overflow: TextOverflow.ellipsis),
              ),
          ],
          onChanged: (value) {
            if (value == null) return;
            pane.device = value;
            pane.path = '';
            load(pane, roots: true);
          },
          trailing: pane.device == 'local' ? null : _paneLink(index, pane),
        ),
        _storagePicker(index, pane),
      ],
    ),
  );

  static const _tmuxHeader = 'tmux-header';

  /// Storage roots, then the folders of the terminal's tmux tabs as their own
  /// group below a heading, set apart by a rule and an accent edge.
  Widget _storagePicker(int index, _Pane pane) {
    final colors = Theme.of(context).colorScheme;
    final tmux = [
      if (pane.device == (widget.terminalPeer?['peer'] ?? 'local'))
        for (final entry in _terminalShortcuts.entries)
          if (pane.device == 'local' ||
              pane.roots.any((root) => root['id'] == entry.value.root))
            entry,
    ];
    String rootLabel(Map root) =>
        '${root['name'] ?? root['id']}${root['available'] == false ? ' · grant access' : ''}';
    final labels = <String>[
      for (final root in pane.roots) rootLabel(root),
      if (tmux.isNotEmpty) 'tmux tabs',
      for (final entry in tmux) entry.value.label,
    ];
    return _locationPicker(
      key: ValueKey('file-pane-$index-storage'),
      label: index == 0 ? 'Left storage' : 'Right storage',
      icon: Icons.storage_outlined,
      value: pane.roots.any((root) => root['id'] == pane.root)
          ? pane.root
          : null,
      hint: 'Select storage',
      // The closed button shows plain names; the group styling is for the menu.
      selectedItemBuilder: (context) => [
        for (final (i, label) in labels.indexed)
          Align(
            alignment: AlignmentDirectional.centerStart,
            child: i > pane.roots.length
                ? PathText(label)
                : Text(label, overflow: TextOverflow.ellipsis),
          ),
      ],
      items: [
        for (final root in pane.roots)
          DropdownMenuItem(
            value: '${root['id']}',
            child: Text(rootLabel(root), overflow: TextOverflow.ellipsis),
          ),
        if (tmux.isNotEmpty)
          DropdownMenuItem(
            key: ValueKey('file-pane-$index-tmux-group'),
            value: _tmuxHeader,
            enabled: false,
            child: Container(
              height: kMinInteractiveDimension,
              padding: const EdgeInsets.only(top: 8),
              decoration: BoxDecoration(
                border: Border(top: BorderSide(color: colors.outlineVariant)),
              ),
              child: Row(
                children: [
                  Icon(Icons.terminal, size: 14, color: colors.primary),
                  const SizedBox(width: 6),
                  Text(
                    'tmux tabs',
                    style: Theme.of(context).textTheme.labelMedium
                        ?.copyWith(color: colors.primary),
                  ),
                ],
              ),
            ),
          ),
        for (final entry in tmux)
          DropdownMenuItem(
            value: 'tmux:${entry.key}',
            enabled: entry.value.root != null,
            child: Tooltip(
              message: entry.key,
              child: Container(
                height: kMinInteractiveDimension,
                padding: const EdgeInsets.only(left: 10),
                decoration: BoxDecoration(
                  border: Border(
                    left: BorderSide(color: colors.primary, width: 2),
                  ),
                ),
                child: Row(
                  children: [
                    Icon(
                      Icons.folder_open_outlined,
                      size: 16,
                      color: colors.onSurfaceVariant,
                    ),
                    const SizedBox(width: 8),
                    // The last folder matters most: drop leading ones instead.
                    Expanded(child: PathText(entry.value.label)),
                  ],
                ),
              ),
            ),
          ),
      ],
      onChanged: (value) {
        if (value == null) return;
        if (value.startsWith('tmux:')) {
          final shortcut = _terminalShortcuts[value.substring(5)];
          if (shortcut?.root case final String root) {
            chooseRoot(pane, root, path: shortcut!.path);
          }
        } else if (value != _tmuxHeader) {
          chooseRoot(pane, value);
        }
      },
    );
  }

  Widget _paneToolbar(
    int index,
    _Pane pane, {
    required bool inTrash,
    required bool canSync,
  }) {
    final path = pane.path.isEmpty || pane.path == '.' ? '/' : pane.path;
    const buttonSize = 34.0;
    final buttonStyle = IconButton.styleFrom(
      padding: EdgeInsets.zero,
      minimumSize: const Size.square(buttonSize),
      tapTargetSize: MaterialTapTargetSize.shrinkWrap,
    );
    final pathText = Padding(
      padding: const EdgeInsets.only(left: 8),
      child: Tooltip(
        message: path,
        child: PathText(path, style: Theme.of(context).textTheme.bodySmall),
      ),
    );
    // A narrow pane (two panes on a phone) gives the path its own line, so the folder you
    // are in stays readable next to the buttons.
    return LayoutBuilder(
      builder: (context, c) {
        final narrow = c.maxWidth < 320;
        final row = Row(
          children: [
            if (!inTrash && path != '/')
              IconButton(
                tooltip: 'Parent folder',
                style: buttonStyle,
                onPressed: transferring
                    ? null
                    : () {
                        final separator = pane.path.lastIndexOf('/');
                        pane.path = separator < 0
                            ? ''
                            : pane.path.substring(0, separator);
                        load(pane);
                      },
                icon: const Icon(Icons.arrow_upward, size: 18),
              ),
            if (narrow) const Spacer() else Expanded(child: pathText),
            if (!inTrash)
              FileSelectionToggleButton(
                key: ValueKey('file-pane-$index-select'),
                selecting: pane.selecting,
                iconSize: 18,
                style: buttonStyle,
                onToggle: transferring
                    ? null
                    : () => setState(() {
                        pane.selecting = !pane.selecting;
                        pane.selected.clear();
                      }),
              ),
            FileViewToggleButton(
              key: ValueKey('file-pane-$index-view'),
              grid: pane.grid,
              iconSize: 18,
              style: buttonStyle,
              onToggle: () => setState(() => pane.grid = !pane.grid),
            ),
            IconButton(
              tooltip: 'Refresh pane',
              style: buttonStyle,
              onPressed: transferring ? null : () => load(pane, roots: true),
              icon: const Icon(Icons.refresh, size: 18),
            ),
            if (pane.device == 'local' || canSync)
              SizedBox(
                width: buttonSize,
                height: buttonSize,
                child: PopupMenuButton<String>(
                  key: ValueKey('file-pane-$index-actions'),
                  tooltip: 'Folder actions',
                  enabled:
                      !transferring && (!inTrash || pane.entries.isNotEmpty),
                  padding: EdgeInsets.zero,
                  icon: const Icon(Icons.more_vert, size: 18),
                  itemBuilder: (_) => [
                    if (inTrash)
                      const PopupMenuItem(
                        value: 'empty',
                        child: Text('Empty Recycle Bin'),
                      )
                    else ...[
                      if (pane.device == 'local')
                        const PopupMenuItem(
                          value: 'new',
                          child: Text('New folder'),
                        ),
                      if (_canOpenInTermux(pane))
                        const PopupMenuItem(
                          value: 'terminal',
                          child: Text('Open in Termux'),
                        ),
                      if (canSync)
                        const PopupMenuItem(
                          value: 'sync',
                          child: Text('Sync this folder'),
                        ),
                      if (PublicShareState.forPath(
                            nativePathOf(pane, pane.path),
                          ) !=
                          null)
                        const PopupMenuItem(
                          value: 'public-manage',
                          child: Text('This folder is shared: link or stop…'),
                        )
                      else if (hasAddon(widget.core, 'public') &&
                          pane.device == 'local' &&
                          nativePathOf(pane, pane.path) != null)
                        const PopupMenuItem(
                          value: 'public',
                          child: Text('Share this folder via HTTP / FTP…'),
                        ),
                      if (hasAddon(widget.core, 'public') &&
                          pane.device == 'local')
                        const PopupMenuItem(
                          value: 'public-list',
                          child: Text('HTTP & FTP shares'),
                        ),
                    ],
                  ],
                  onSelected: (action) {
                    switch (action) {
                      case 'terminal':
                        _openInTermux(pane, pane.path);
                      case 'new':
                        newFolder(pane);
                      case 'empty':
                        emptyRecycleBin(pane);
                      case 'public':
                        shareViaServer(pane, pane.path, isDirectory: true);
                      case 'public-manage':
                        final share = PublicShareState.forPath(
                          nativePathOf(pane, pane.path),
                        );
                        if (share != null) {
                          manageSharedItem(context, widget.core, share);
                        }
                      case 'public-list':
                        Navigator.push<void>(
                          context,
                          MaterialPageRoute(
                            builder: (_) =>
                                PublicSharesScreen(core: widget.core),
                          ),
                        );
                      case 'sync':
                        syncFolder(
                          pane,
                          pane.path,
                          pane.path
                                  .split('/')
                                  .where(
                                    (part) => part.isNotEmpty && part != '.',
                                  )
                                  .lastOrNull ??
                              pane.root,
                        );
                    }
                  },
                ),
              ),
          ],
        );
        if (!narrow) return row;
        return Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            row,
            Padding(padding: const EdgeInsets.only(bottom: 4), child: pathText),
          ],
        );
      },
    );
  }

  Widget _content() => SafeArea(
    child: Column(
      children: [
        if ((transferring && _copyCount == 0) ||
            (!firstLoaded && widget.terminalDirectories != null))
          const LinearProgressIndicator(),
        if (notice != null)
          Padding(padding: const EdgeInsets.all(12), child: Text(notice!)),
        if (PublicShareState.active case final active when active.isNotEmpty)
          Material(
            key: const ValueKey('files-public-share-banner'),
            color: Theme.of(context).colorScheme.primaryContainer,
            child: ListTile(
              dense: true,
              leading: const Icon(Icons.wifi_tethering),
              title: Text(
                active.length == 1
                    ? 'Sharing “${active.first['name']}” over HTTP/FTP'
                    : 'Sharing ${active.length} items over HTTP/FTP',
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
              subtitle: Text(
                active.map((s) => '${s['path']}').join(', '),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
              trailing: TextButton(
                onPressed: () => Navigator.push<void>(
                  context,
                  MaterialPageRoute(
                    builder: (_) => PublicSharesScreen(core: widget.core),
                  ),
                ).then((_) => PublicShareState.refresh(widget.core)),
                child: const Text('Manage'),
              ),
            ),
          ),
        Expanded(
          child: AnimatedOpacity(
            key: const ValueKey('file-panes-fade'),
            opacity: firstLoaded ? 1 : 0,
            duration: const Duration(milliseconds: 160),
            child: _sharedPrompt
                ? pane(0)
                : Row(
                    children: [
                      Expanded(child: pane(0)),
                      const VerticalDivider(width: 1),
                      Expanded(child: pane(1)),
                    ],
                  ),
          ),
        ),
        if (_showCopyProgress) _copyProgressBar(),
      ],
    ),
  );

  Widget _copyProgressBar() {
    final total = _copyTotal;
    final fraction = total == null || total == 0 ? null : _copiedBytes / total;
    final bytes = total == null || total == 0
        ? ''
        : '${humanBytes(_copiedBytes)} / ${humanBytes(total)}';
    final phase = _copyWaiting
        ? 'Waiting for connection'
        : fraction == 1
        ? 'Verifying and saving'
        : _copyPhase;
    final count = _copyCount == 1 ? '' : ' $_copyIndex of $_copyCount';
    return Padding(
      key: const ValueKey('file-copy-progress'),
      padding: const EdgeInsets.fromLTRB(12, 8, 12, 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(
            '${_movingItems ? 'Moving' : 'Copying'}$count · $_copyItem',
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
          ),
          DefaultTextStyle(
            style: Theme.of(context).textTheme.bodySmall!,
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    phase,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                  ),
                ),
                if (bytes.isNotEmpty) ...[
                  const SizedBox(width: 8),
                  Text(bytes),
                ],
              ],
            ),
          ),
          if (fraction != null) ...[
            const SizedBox(height: 4),
            LinearProgressIndicator(
              value: fraction,
              semanticsLabel: 'Copy progress',
            ),
          ],
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final actions = <Widget>[
      for (final action in ModuleAction.forParent(
        WorkspaceModule.files,
      ).where((a) => hasAddon(widget.core, a.name)))
        IconButton(
          key: ValueKey(
            action == ModuleAction.sync ? 'open-synced-folders' : 'open-vaults',
          ),
          tooltip: action.label,
          icon: Icon(action.icon),
          onPressed: transferring
              ? null
              : () => switch (action) {
                  ModuleAction.sync => manageSync(),
                  ModuleAction.vaults => Navigator.push<void>(
                    context,
                    MaterialPageRoute(
                      builder: (_) => VaultsScreen(core: widget.core),
                    ),
                  ),
                  _ => throw StateError('Unsupported file action'),
                },
        ),
      IconButton(
        tooltip: showHidden ? 'Hide hidden files' : 'Show hidden files',
        icon: Icon(
          showHidden ? Icons.visibility : Icons.visibility_off_outlined,
        ),
        onPressed: () async {
          setState(() => showHidden = !showHidden);
          await widget.core.appSettings(update: {'show_hidden': showHidden});
        },
      ),
    ];
    final appBarBuilder = widget.appBarBuilder;
    return Scaffold(
      appBar:
          appBarBuilder?.call(actions) ??
          AppBar(
            automaticallyImplyLeading: !widget.embedded,
            title: Text(widget.embedded ? 'Files' : 'File manager'),
            actions: actions,
          ),
      body: appBarBuilder == null
          ? _content()
          : Center(
              child: ConstrainedBox(
                constraints: const BoxConstraints(maxWidth: 1000),
                child: _content(),
              ),
            ),
    );
  }
}

class _CompressDialog extends StatefulWidget {
  const _CompressDialog({required this.initialName});
  final String initialName;
  @override
  State<_CompressDialog> createState() => _CompressDialogState();
}

class _CompressDialogState extends State<_CompressDialog> {
  late final name = TextEditingController(text: widget.initialName);
  String format = 'zip';

  @override
  void dispose() {
    name.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    key: const ValueKey('compress-dialog'),
    title: const Text('Compress'),
    content: SizedBox(
      width: 340,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          TextField(
            key: const ValueKey('compress-name'),
            controller: name,
            decoration: const InputDecoration(labelText: 'Archive name'),
          ),
          const SizedBox(height: 12),
          SegmentedButton<String>(
            key: const ValueKey('compress-format'),
            segments: const [
              ButtonSegment(value: 'zip', label: Text('ZIP')),
              ButtonSegment(value: 'tar.gz', label: Text('TAR.GZ')),
              ButtonSegment(value: 'tar', label: Text('TAR')),
            ],
            selected: {format},
            onSelectionChanged: (v) => setState(() => format = v.first),
          ),
          const SizedBox(height: 8),
          Text(
            format == 'zip'
                ? 'Opens everywhere. Photos and videos are stored without recompressing.'
                : 'Keeps permissions and links; best for Linux and Termux.',
            style: Theme.of(context).textTheme.bodySmall,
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
        key: const ValueKey('compress-create'),
        onPressed: () {
          final value = name.text.trim();
          if (value.isEmpty || value.contains('/')) return;
          Navigator.pop(context, {'name': value, 'format': format});
        },
        child: const Text('Create'),
      ),
    ],
  );
}

/// The Files root and folder for [path], a folder or file an agent named on a device whose
/// [roots] are listed: the root with the longest matching absolute path wins, `~/…` goes to
/// the home root, and a file opens its folder. Null when no root holds it.
({String root, String path})? folderInRoots(
  String path,
  List<Map<String, dynamic>> roots, {
  bool isDirectory = false,
}) {
  var target = path.trim().replaceFirst(RegExp(r'/+$'), '');
  final last = target.split('/').last;
  final isFile =
      !isDirectory &&
      last.isNotEmpty &&
      last.lastIndexOf('.') > 0 &&
      !last.endsWith('.');
  if (isFile) {
    final cut = target.lastIndexOf('/');
    target = cut <= 0
        ? (target.startsWith('/') ? '/' : '~')
        : target.substring(0, cut);
  }
  String clean(String rel) =>
      rel.split('/').where((p) => p.isNotEmpty && p != '.').join('/');
  bool safe(String rel) => !rel.split('/').contains('..');
  if (target == '~' || target.startsWith('~/')) {
    final rel = clean(target.substring(1));
    for (final id in const ['home', 'termux_home']) {
      if (roots.any((r) => r['id'] == id) && safe(rel)) {
        return (root: id, path: rel);
      }
    }
    return null;
  }
  if (!target.startsWith('/')) return null;
  final candidates = <String>{target};
  if (target == '/sdcard' || target.startsWith('/sdcard/')) {
    candidates.add('/storage/emulated/0${target.substring(7)}');
  }
  ({String root, String path})? best;
  var bestLength = -1;
  for (final candidate in candidates) {
    for (final root in roots) {
      final base = '${root['native_path'] ?? root['path'] ?? ''}'.replaceFirst(
        RegExp(r'/+$'),
        '',
      );
      if (root['native_path'] == null && root['path'] == null) continue;
      final inside = base.isEmpty
          ? candidate.startsWith('/')
          : candidate == base || candidate.startsWith('$base/');
      if (!inside || base.length <= bestLength) continue;
      final rel = clean(candidate.substring(base.length));
      if (!safe(rel)) continue;
      best = (root: '${root['id']}', path: rel);
      bestLength = base.length;
    }
  }
  if (best != null) return best;
  if (roots.any((r) => r['id'] == 'filesystem') && safe(target)) {
    return (root: 'filesystem', path: clean(target));
  }
  return null;
}
