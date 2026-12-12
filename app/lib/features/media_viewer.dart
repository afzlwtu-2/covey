import 'dart:async';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'remote_stream.dart';

enum MediaKind { image, video, audio, pdf, other }

const _images = {'jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp', 'heic', 'heif'};
const _videos = {'mp4', 'm4v', 'mkv', 'webm', 'mov', '3gp', 'ts', 'avi'};
const _audio = {'mp3', 'm4a', 'aac', 'ogg', 'opus', 'flac', 'wav', 'amr'};

MediaKind mediaKindOf(String name) {
  final dot = name.lastIndexOf('.');
  if (dot < 0) return MediaKind.other;
  final ext = name.substring(dot + 1).toLowerCase();
  if (_images.contains(ext)) return MediaKind.image;
  if (_videos.contains(ext)) return MediaKind.video;
  if (_audio.contains(ext)) return MediaKind.audio;
  if (ext == 'pdf') return MediaKind.pdf;
  return MediaKind.other;
}

IconData mediaIcon(MediaKind kind, {bool directory = false}) {
  if (directory) return Icons.folder_outlined;
  return switch (kind) {
    MediaKind.image => Icons.image_outlined,
    MediaKind.video => Icons.movie_outlined,
    MediaKind.audio => Icons.audiotrack_outlined,
    MediaKind.pdf => Icons.picture_as_pdf_outlined,
    MediaKind.other => Icons.insert_drive_file_outlined,
  };
}

String humanBytes(int n) {
  if (n < 1024) return '$n B';
  const units = ['KiB', 'MiB', 'GiB', 'TiB'];
  var v = n / 1024;
  var i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return '${v.toStringAsFixed(v >= 100 ? 0 : 1)} ${units[i]}';
}

/// Builds token-protected loopback URLs served by `covey-core media-serve`.
/// Vault files stream with HTTP ranges and decrypt only the chunks read.
class MediaUrls {
  MediaUrls(this.core);
  final CoreBridge core;

  static void Function(String? id)? onVaultLock;

  Future<String> _base() async {
    final base = await core.mediaBaseUrl();
    if (base == null) throw StateError('The media viewer is unavailable.');
    onVaultLock ??= (id) => unawaited(
      core.mediaCommand(
        id == null ? {'op': 'lock_all'} : {'op': 'lock', 'id': id},
      ),
    );
    return base;
  }

  Future<String> local(String nativePath) async =>
      '${await _base()}/local?path=${Uri.encodeQueryComponent(nativePath)}';

  /// [key] is the unlocked vault key; the server keeps it until Lock.
  Future<String> vault(String id, String key, String path) async {
    final base = await _base();
    await core.mediaCommand({'op': 'unlock', 'id': id, 'key': key});
    return '$base/vault/${Uri.encodeComponent(id)}?path=${Uri.encodeQueryComponent(path)}';
  }
}

class MediaItem {
  MediaItem({required this.name, required this.url, this.remote})
    : kind = mediaKindOf(name);
  final String name;
  final MediaKind kind;
  final Future<String> Function() url;

  /// Set for a paired device's file: it streams through `stream-serve`, so
  /// the player can buffer and keep the whole file.
  final Future<RemoteFile> Function()? remote;
}

/// Opens [items][index] in the matching built-in viewer. Photos can be swiped.
Future<void> openMedia(
  BuildContext context,
  List<MediaItem> items,
  int index,
) async {
  final item = items[index];
  switch (item.kind) {
    case MediaKind.image:
      final photos = items.where((i) => i.kind == MediaKind.image).toList();
      await Navigator.push<void>(
        context,
        MaterialPageRoute(
          builder: (_) =>
              PhotoViewer(items: photos, initial: photos.indexOf(item)),
        ),
      );
    case MediaKind.video || MediaKind.audio:
      final remote = await item.remote?.call();
      final url = remote?.url ?? await item.url();
      if (Platform.isAndroid) {
        await LocalCore.channel.invokeMethod('playMedia', {
          'url': url,
          'title': item.name,
          'audio': item.kind == MediaKind.audio,
          if (remote != null) ...{
            'statusUrl': remote.control.controlUrl(
              'status',
              remote.root,
              remote.path,
            ),
            'keepUrl': remote.control.controlUrl(
              'keep',
              remote.root,
              remote.path,
            ),
          },
        });
      } else if (remote != null) {
        if (!context.mounted) return;
        await Navigator.push<void>(
          context,
          MaterialPageRoute(builder: (_) => StreamPlayerScreen(file: remote)),
        );
      } else {
        await launchDesktopPlayer(url, item.name);
      }
    case MediaKind.pdf:
      if (Platform.isAndroid) {
        if (!context.mounted) return;
        await Navigator.push<void>(
          context,
          MaterialPageRoute(builder: (_) => PdfViewer(item: item)),
        );
      } else {
        await _openExternally(await item.url());
      }
    case MediaKind.other:
      break;
  }
}

/// Desktop: the default browser or player streams the loopback URL.
Future<void> _openExternally(String url) async {
  await Process.start('xdg-open', [url], mode: ProcessStartMode.detached);
}

class PhotoViewer extends StatefulWidget {
  const PhotoViewer({super.key, required this.items, required this.initial});
  final List<MediaItem> items;
  final int initial;
  @override
  State<PhotoViewer> createState() => _PhotoViewerState();
}

class _PhotoViewerState extends State<PhotoViewer> {
  late final controller = PageController(initialPage: widget.initial);
  late int current = widget.initial;
  bool zoomed = false;
  final urls = <int, Future<String>>{};

  @override
  void dispose() {
    controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Scaffold(
    backgroundColor: Colors.black,
    appBar: AppBar(
      backgroundColor: Colors.black54,
      foregroundColor: Colors.white,
      title: Text(
        '${widget.items[current].name}  ·  ${current + 1}/${widget.items.length}',
        overflow: TextOverflow.ellipsis,
      ),
    ),
    body: PageView.builder(
      key: const ValueKey('photo-viewer-pages'),
      controller: controller,
      // While zoomed, horizontal drags pan the photo instead of paging.
      physics: zoomed ? const NeverScrollableScrollPhysics() : null,
      itemCount: widget.items.length,
      onPageChanged: (i) => setState(() => current = i),
      itemBuilder: (context, i) => FutureBuilder<String>(
        future: urls.putIfAbsent(i, widget.items[i].url),
        builder: (context, snap) {
          if (snap.hasError) {
            return Center(
              child: Text(
                '${snap.error}',
                style: const TextStyle(color: Colors.white),
              ),
            );
          }
          if (!snap.hasData) {
            return const Center(child: CircularProgressIndicator());
          }
          return _ZoomablePage(
            onZoomChanged: (zoomed) {
              if (zoomed != this.zoomed) setState(() => this.zoomed = zoomed);
            },
            child: Center(
              child: Image.network(
                snap.data!,
                fit: BoxFit.contain,
                loadingBuilder: (context, child, progress) => progress == null
                    ? child
                    : const Center(child: CircularProgressIndicator()),
                errorBuilder: (context, error, stack) => const Text(
                  'This image cannot be shown.',
                  style: TextStyle(color: Colors.white),
                ),
              ),
            ),
          );
        },
      ),
    ),
  );
}

/// Pinch-zoom that pans only while zoomed, so an unzoomed swipe pages.
class _ZoomablePage extends StatefulWidget {
  const _ZoomablePage({required this.child, required this.onZoomChanged});
  final Widget child;
  final ValueChanged<bool> onZoomChanged;
  @override
  State<_ZoomablePage> createState() => _ZoomablePageState();
}

class _ZoomablePageState extends State<_ZoomablePage> {
  final controller = TransformationController();
  bool zoomed = false;

  @override
  void initState() {
    super.initState();
    controller.addListener(() {
      final next = controller.value.getMaxScaleOnAxis() > 1.01;
      if (next != zoomed) {
        setState(() => zoomed = next);
        widget.onZoomChanged(next);
      }
    });
  }

  @override
  void dispose() {
    controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => GestureDetector(
    onDoubleTap: () => controller.value = Matrix4.identity(),
    child: InteractiveViewer(
      transformationController: controller,
      maxScale: 8,
      panEnabled: zoomed,
      child: widget.child,
    ),
  );
}

/// Android PDF viewer backed by the platform PdfRenderer.
class PdfViewer extends StatefulWidget {
  const PdfViewer({super.key, required this.item});
  final MediaItem item;
  @override
  State<PdfViewer> createState() => _PdfViewerState();
}

class _PdfViewerState extends State<PdfViewer> {
  String? handle, error;
  int pages = 0, current = 0;
  final rendered = <int, Future<Uint8List?>>{};

  @override
  void initState() {
    super.initState();
    () async {
      try {
        final url = await widget.item.url();
        final doc = await LocalCore.channel.invokeMapMethod<String, dynamic>(
          'pdfOpen',
          {'url': url},
        );
        if (!mounted) {
          if (doc != null) {
            unawaited(
              LocalCore.channel.invokeMethod('pdfClose', {
                'handle': doc['handle'],
              }),
            );
          }
          return;
        }
        setState(() {
          handle = doc!['handle'] as String;
          pages = doc['pages'] as int;
        });
      } catch (e) {
        if (mounted) {
          setState(
            () => error = e is PlatformException ? e.message ?? e.code : '$e',
          );
        }
      }
    }();
  }

  @override
  void dispose() {
    if (handle != null) {
      unawaited(LocalCore.channel.invokeMethod('pdfClose', {'handle': handle}));
    }
    super.dispose();
  }

  Future<Uint8List?> page(int i, int width) => rendered.putIfAbsent(
    i,
    () => LocalCore.channel.invokeMethod<Uint8List>('pdfRender', {
      'handle': handle,
      'page': i,
      'width': width,
    }),
  );

  @override
  Widget build(BuildContext context) {
    final width =
        (MediaQuery.sizeOf(context).width *
                MediaQuery.devicePixelRatioOf(context))
            .round();
    return Scaffold(
      appBar: AppBar(
        title: Text(
          pages == 0
              ? widget.item.name
              : '${widget.item.name}  ·  ${current + 1}/$pages',
          overflow: TextOverflow.ellipsis,
        ),
      ),
      body: error != null
          ? Center(child: Text(error!))
          : handle == null
          ? const Center(child: CircularProgressIndicator())
          : PageView.builder(
              itemCount: pages,
              onPageChanged: (i) => setState(() => current = i),
              itemBuilder: (context, i) => FutureBuilder<Uint8List?>(
                future: page(i, width),
                builder: (context, snap) => snap.hasData
                    ? InteractiveViewer(
                        maxScale: 6,
                        child: Center(child: Image.memory(snap.data!)),
                      )
                    : snap.hasError
                    ? Center(child: Text('${snap.error}'))
                    : const Center(child: CircularProgressIndicator()),
              ),
            ),
    );
  }
}

/// A gallery card: an image thumbnail decoded at a small size, or a type icon.
class MediaGridTile extends StatelessWidget {
  const MediaGridTile({
    super.key,
    required this.name,
    required this.isDirectory,
    this.subtitle,
    this.thumbnail,
    this.onTap,
    this.menu,
    this.leadingBadge,
    this.selected,
  });
  final String name;
  final bool isDirectory;
  final String? subtitle;
  final Future<String>? thumbnail;
  final VoidCallback? onTap;
  final Widget? menu;
  final Widget? leadingBadge;

  /// Null outside selection mode; otherwise whether this card is selected.
  final bool? selected;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final kind = isDirectory ? MediaKind.other : mediaKindOf(name);
    final icon = Icon(
      mediaIcon(kind, directory: isDirectory),
      size: 36,
      color: isDirectory ? cs.primary : cs.onSurfaceVariant,
    );
    Widget visual = Center(child: leadingBadge ?? icon);
    if (thumbnail != null && kind == MediaKind.image) {
      visual = FutureBuilder<String>(
        future: thumbnail,
        builder: (context, snap) {
          if (snap.hasError) {
            debugPrint('Thumbnail URL failed for $name: ${snap.error}');
          }
          return snap.hasData
              ? Image.network(
                  snap.data!,
                  fit: BoxFit.cover,
                  cacheWidth: 320,
                  errorBuilder: (context, error, stack) {
                    debugPrint('Thumbnail failed for $name: $error');
                    return Center(child: icon);
                  },
                )
              : Center(child: icon);
        },
      );
    }
    return Card(
      clipBehavior: Clip.antiAlias,
      margin: const EdgeInsets.all(4),
      shape: selected == true
          ? RoundedRectangleBorder(
              borderRadius: BorderRadius.circular(12),
              side: BorderSide(color: cs.primary, width: 2.5),
            )
          : null,
      child: InkWell(
        onTap: onTap,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Expanded(
              child: Stack(
                fit: StackFit.expand,
                children: [
                  Container(
                    color: cs.surfaceContainerHighest.withValues(alpha: 0.5),
                    child: visual,
                  ),
                  if (kind == MediaKind.video)
                    const Center(
                      child: Icon(
                        Icons.play_circle_fill,
                        size: 30,
                        color: Colors.white70,
                      ),
                    ),
                  if (menu != null) Positioned(top: 0, right: 0, child: menu!),
                  if (selected != null)
                    Positioned(
                      top: 4,
                      left: 4,
                      child: Icon(
                        selected!
                            ? Icons.check_circle
                            : Icons.radio_button_unchecked,
                        color: selected! ? cs.primary : Colors.white70,
                        size: 22,
                      ),
                    ),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(6, 4, 6, 4),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    name,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(fontSize: 12),
                  ),
                  if (subtitle != null)
                    Text(
                      subtitle!,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: Theme.of(context).textTheme.bodySmall,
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
