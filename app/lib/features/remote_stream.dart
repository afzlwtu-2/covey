// Streams paired-device files to players through `covey-core stream-serve` (Range requests, a small read-ahead buffer) and saves a whole file on request.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'media_viewer.dart';
import '../core/ui_helpers.dart';

/// The stream server's view of one file (`GET …/status`).
class StreamStatus {
  StreamStatus(this.raw);
  final Map<String, dynamic> raw;

  int get size => (raw['size'] as num?)?.toInt() ?? 0;
  int get cached => (raw['cached'] as num?)?.toInt() ?? 0;
  int get fetched => (raw['fetched'] as num?)?.toInt() ?? 0;
  String? get error => raw['error'] as String?;
  Map<String, dynamic> get keep =>
      Map<String, dynamic>.from(raw['keep'] as Map? ?? const {});
  String get keepState => keep['state'] as String? ?? 'idle';
  int get keepDone => (keep['done'] as num?)?.toInt() ?? 0;
  String? get keptPath => keep['path'] as String?;
  String? get keptXxh64 => keep['xxh64'] as String?;
  String? get keepError => keep['error'] as String?;
  bool get saving => keepState == 'downloading' || keepState == 'verifying';

  /// Cached byte ranges as fractions of the file, for the buffer bar.
  List<(double, double)> get ranges => [
    if (size > 0)
      for (final r in (raw['ranges'] as List? ?? const []))
        if (r is List && r.length == 2)
          ((r[0] as num) / size, (r[1] as num) / size),
  ];

  /// One line for the player: what is buffered and what crossed the network.
  String get bufferLine =>
      'Buffered ${humanBytes(cached)} of ${humanBytes(size)} · '
      '${humanBytes(fetched)} received';

  String get keepLine => switch (keepState) {
    'downloading' =>
      'Saving whole file… ${size == 0 ? 0 : (keepDone * 100 ~/ size)}% '
          '(${humanBytes(keepDone)} of ${humanBytes(size)})',
    'verifying' => 'Checking XXH64 against the source…',
    'saved' => 'Saved · XXH64 $keptXxh64 matches the source',
    'failed' => 'Not saved: ${keepError ?? 'unknown error'}',
    _ => '',
  };
}

/// Talks to a running stream server for one peer.
abstract interface class StreamControl {
  String fileUrl(String root, String path, String name);

  /// `status` or `keep` for one file, for the Android player to call itself.
  String controlUrl(String op, String root, String path);
  Future<StreamStatus> status(String root, String path);
  Future<StreamStatus> keep(String root, String path);
}

/// `covey-core stream-serve PEER KEEP_DIR`: one loopback server per paired
/// device, started on first use and stopped with the app or after it idles.
class RemoteStreamServer implements StreamControl {
  RemoteStreamServer(this.base, {this.process});

  /// `http://127.0.0.1:PORT/TOKEN`
  final String base;
  final Process? process;
  bool exited = false;
  final _http = HttpClient()..idleTimeout = const Duration(seconds: 5);

  static final _servers = <String, Future<RemoteStreamServer>>{};

  /// The running server for [peer], started if needed.
  static Future<RemoteStreamServer> forPeer(
    CoreBridge core,
    String peer,
    String keepDir,
  ) {
    final key = '$peer\n$keepDir';
    final running = _servers[key];
    if (running != null) {
      return running.then((s) => s.exited ? _restart(core, peer, keepDir) : s);
    }
    return _restart(core, peer, keepDir);
  }

  static Future<RemoteStreamServer> _restart(
    CoreBridge core,
    String peer,
    String keepDir,
  ) {
    final key = '$peer\n$keepDir';
    final started = _start(core, peer, keepDir);
    _servers[key] = started;
    started.catchError((Object _) {
      _servers.remove(key);
      return RemoteStreamServer('');
    });
    return started;
  }

  static Future<RemoteStreamServer> _start(
    CoreBridge core,
    String peer,
    String keepDir,
  ) async {
    final process = await core.startCliProcess([
      'stream-serve',
      peer,
      keepDir.isEmpty ? '-' : keepDir,
    ]);
    final errors = StringBuffer();
    process.stderr
        .transform(utf8.decoder)
        .listen(errors.write, onError: (_) {});
    final lines = process.stdout
        .transform(utf8.decoder)
        .transform(const LineSplitter());
    final first = Completer<String>();
    lines.listen(
      (line) {
        if (!first.isCompleted) first.complete(line);
      },
      onDone: () {
        if (!first.isCompleted) first.completeError(StateError('exited'));
      },
      onError: (_) {},
    );
    final String line;
    try {
      line = await first.future.timeout(const Duration(seconds: 45));
    } catch (_) {
      process.kill();
      final detail = errors.toString().trim();
      throw StateError(
        detail.isEmpty
            ? 'The device did not answer the stream request.'
            : detail.split('\n').last,
      );
    }
    final server = RemoteStreamServer(parseReady(line), process: process);
    unawaited(process.exitCode.then((_) => server.exited = true));
    return server;
  }

  /// The base URL from the server's first output line.
  static String parseReady(String line) {
    final info = jsonDecode(line) as Map;
    final port = info['port'];
    final token = info['token'];
    if (port is! int || token is! String || token.length < 16) {
      throw StateError('Stream server failed: $line');
    }
    return 'http://127.0.0.1:$port/$token';
  }

  String _query(String root, String path) =>
      'root=${Uri.encodeQueryComponent(root)}&path=${Uri.encodeQueryComponent(path)}';

  /// The name segment only helps players pick a demuxer and title.
  @override
  String fileUrl(String root, String path, String name) =>
      '$base/f/${Uri.encodeComponent(name)}?${_query(root, path)}';

  @override
  String controlUrl(String op, String root, String path) =>
      '$base/$op?${_query(root, path)}';

  Future<StreamStatus> _call(String method, String op, String query) async {
    final req = await _http.openUrl(method, Uri.parse('$base/$op?$query'));
    final res = await req.close();
    final body = await res.transform(utf8.decoder).join();
    final decoded = body.isEmpty ? const {} : jsonDecode(body);
    if (res.statusCode >= 300) {
      throw StateError(
        decoded is Map
            ? '${decoded['error'] ?? res.statusCode}'
            : '${res.statusCode}',
      );
    }
    return StreamStatus(Map<String, dynamic>.from(decoded as Map));
  }

  @override
  Future<StreamStatus> status(String root, String path) =>
      _call('GET', 'status', _query(root, path));

  @override
  Future<StreamStatus> keep(String root, String path) =>
      _call('POST', 'keep', _query(root, path));
}

/// A paired device's file opened for streaming.
class RemoteFile {
  RemoteFile({
    required this.control,
    required this.root,
    required this.path,
    required this.name,
    required this.device,
  });
  final StreamControl control;
  final String root, path, name, device;
  String get url => control.fileUrl(root, path, name);
}

/// Where "Keep whole file" saves: the user's Downloads folder (phone storage
/// on Android when Covey may write there), else Covey's own downloads.
Future<String> streamKeepDir(
  CoreBridge core,
  List<Map<String, dynamic>> localRoots,
) async {
  if (Platform.isAndroid) {
    // Kotlin names shared storage `internal`; it is usable with all-files access.
    final phone = localRoots
        .where(
          (r) =>
              (r['id'] == 'internal' || r['id'] == 'phone_storage') &&
              r['available'] != false,
        )
        .firstOrNull?['native_path'];
    if (phone is String && phone.isNotEmpty) {
      final dir = Directory('$phone/Download');
      try {
        if (dir.existsSync()) return dir.path;
      } catch (_) {}
    }
    return core.downloads;
  }
  final home = Platform.environment['HOME'] ?? '';
  try {
    final dirs = File('$home/.config/user-dirs.dirs');
    if (dirs.existsSync()) {
      final m = RegExp(
        r'^XDG_DOWNLOAD_DIR="(.*)"$',
        multiLine: true,
      ).firstMatch(dirs.readAsStringSync());
      final dir = m?.group(1)?.replaceFirst(r'$HOME', home);
      if (dir != null && dir.startsWith('/') && Directory(dir).existsSync()) {
        return dir;
      }
    }
  } catch (_) {}
  if (home.isNotEmpty && Directory('$home/Downloads').existsSync()) {
    return '$home/Downloads';
  }
  return core.downloads;
}

/// Desktop: plays [url] in an installed media player (mpv first: it seeks
/// with Range requests and keeps only a small buffer), else the default app.
Future<void> launchDesktopPlayer(String url, String title) async {
  for (final player in const ['mpv', 'celluloid', 'vlc', 'totem', 'haruna']) {
    final path = _which(player);
    if (path == null) continue;
    final args = switch (player) {
      'mpv' => [
        '--force-window=immediate',
        '--title=$title',
        '--cache=yes',
        '--cache-secs=30',
        '--demuxer-max-bytes=64MiB',
        '--',
        url,
      ],
      'vlc' => ['--meta-title=$title', url],
      _ => [url],
    };
    await Process.start(path, args, mode: ProcessStartMode.detached);
    return;
  }
  await Process.start('xdg-open', [url], mode: ProcessStartMode.detached);
}

String? _which(String name) {
  for (final dir in (Platform.environment['PATH'] ?? '').split(':')) {
    if (dir.isEmpty) continue;
    final f = File('$dir/$name');
    try {
      if (f.existsSync()) return f.path;
    } catch (_) {}
  }
  return null;
}

/// Desktop streaming screen: the player runs in its own window while this
/// shows the buffer and saves the whole file without stopping playback.
class StreamPlayerScreen extends StatefulWidget {
  const StreamPlayerScreen({
    super.key,
    required this.file,
    this.launch = launchDesktopPlayer,
    this.poll = const Duration(seconds: 1),
  });
  final RemoteFile file;
  final Future<void> Function(String url, String title) launch;
  final Duration poll;
  @override
  State<StreamPlayerScreen> createState() => _StreamPlayerScreenState();
}

class _StreamPlayerScreenState extends State<StreamPlayerScreen> {
  StreamStatus? status;
  String? error;
  Timer? timer;

  RemoteFile get file => widget.file;

  @override
  void initState() {
    super.initState();
    unawaited(play());
    timer = Timer.periodic(widget.poll, (_) => refresh());
    refresh();
  }

  @override
  void dispose() {
    timer?.cancel();
    super.dispose();
  }

  Future<void> play() async {
    try {
      await widget.launch(file.url, file.name);
    } catch (e) {
      if (mounted) {
        setState(() => error = 'The player did not start: ${plainError(e)}');
      }
    }
  }

  Future<void> refresh() async {
    try {
      final next = await file.control.status(file.root, file.path);
      if (mounted) setState(() => status = next);
    } catch (e) {
      if (mounted) setState(() => error = plainError(e));
    }
  }

  Future<void> keep() async {
    try {
      final next = await file.control.keep(file.root, file.path);
      if (mounted) setState(() => status = next);
    } catch (e) {
      if (mounted) setState(() => error = plainError(e));
    }
  }

  @override
  Widget build(BuildContext context) {
    final st = status;
    final cs = Theme.of(context).colorScheme;
    final kind = mediaKindOf(file.name);
    final saved = st?.keepState == 'saved';
    return Scaffold(
      appBar: AppBar(title: Text(file.name, overflow: TextOverflow.ellipsis)),
      body: ListView(
        padding: const EdgeInsets.all(16),
        children: [
          Row(
            children: [
              Icon(mediaIcon(kind), size: 40, color: cs.primary),
              const SizedBox(width: 12),
              Expanded(
                child: Text(
                  'Streaming from ${file.device}. Playback reads only what it '
                  'needs plus a small buffer; seeking fetches from the new '
                  'position.',
                ),
              ),
            ],
          ),
          const SizedBox(height: 16),
          _BufferBar(ranges: st?.ranges ?? const []),
          const SizedBox(height: 6),
          Text(
            st?.bufferLine ?? 'Connecting…',
            key: const ValueKey('stream-buffer-line'),
            style: Theme.of(context).textTheme.bodySmall,
          ),
          if (st != null && st.keepState != 'idle') ...[
            const SizedBox(height: 12),
            if (st.saving)
              LinearProgressIndicator(
                value: st.keepState == 'verifying' || st.size == 0
                    ? null
                    : st.keepDone / st.size,
              ),
            const SizedBox(height: 6),
            Text(st.keepLine, key: const ValueKey('stream-keep-line')),
            if (saved && st.keptPath != null)
              SelectableText(
                st.keptPath!,
                style: Theme.of(context).textTheme.bodySmall,
              ),
          ],
          if (error != null) ...[
            const SizedBox(height: 12),
            Text(error!, style: TextStyle(color: cs.error)),
          ],
          const SizedBox(height: 16),
          Wrap(
            spacing: 8,
            runSpacing: 8,
            children: [
              FilledButton.icon(
                icon: const Icon(Icons.play_arrow),
                label: const Text('Play again'),
                onPressed: play,
              ),
              if (saved && st!.keptPath != null)
                OutlinedButton.icon(
                  icon: const Icon(Icons.folder_open),
                  label: const Text('Show in folder'),
                  onPressed: () => Process.start('xdg-open', [
                    File(st.keptPath!).parent.path,
                  ], mode: ProcessStartMode.detached),
                )
              else
                OutlinedButton.icon(
                  key: const ValueKey('stream-keep'),
                  icon: const Icon(Icons.download_for_offline_outlined),
                  label: const Text('Keep whole file'),
                  onPressed: st == null || st.saving ? null : keep,
                ),
            ],
          ),
        ],
      ),
    );
  }
}

/// Cached parts of the file over its full length.
class _BufferBar extends StatelessWidget {
  const _BufferBar({required this.ranges});
  final List<(double, double)> ranges;
  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    return ClipRRect(
      borderRadius: BorderRadius.circular(4),
      child: SizedBox(
        height: 8,
        child: CustomPaint(
          painter: _RangesPainter(
            ranges,
            cs.surfaceContainerHighest,
            cs.primary,
          ),
        ),
      ),
    );
  }
}

class _RangesPainter extends CustomPainter {
  _RangesPainter(this.ranges, this.track, this.fill);
  final List<(double, double)> ranges;
  final Color track, fill;
  @override
  void paint(Canvas canvas, Size size) {
    canvas.drawRect(Offset.zero & size, Paint()..color = track);
    final paint = Paint()..color = fill;
    for (final (a, b) in ranges) {
      canvas.drawRect(
        Rect.fromLTRB(a * size.width, 0, b * size.width, size.height),
        paint,
      );
    }
  }

  @override
  bool shouldRepaint(_RangesPainter old) =>
      old.ranges != ranges || old.fill != fill || old.track != track;
}
