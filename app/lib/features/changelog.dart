import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'chat/agents_style.dart';
import 'chat/markdown.dart';

class ChangelogRelease {
  const ChangelogRelease(this.version, this.items);
  final String version;
  final List<String> items;
}

/// Parses `## X.Y.Z` sections with `- ` items, newest first.
class Changelog {
  static const asset = 'assets/CHANGELOG.md';
  static final _heading = RegExp(r'^##\s+v?(\d+\.\d+\.\d+)\b');

  static List<ChangelogRelease> parse(String markdown) {
    final releases = <ChangelogRelease>[];
    String? version;
    var items = <String>[];
    void flush() {
      if (version != null && items.isNotEmpty) {
        releases.add(ChangelogRelease(version, items));
      }
    }

    for (final raw in const LineSplitter().convert(markdown)) {
      final line = raw.trimRight();
      final heading = _heading.firstMatch(line);
      if (heading != null) {
        flush();
        version = heading.group(1);
        items = [];
      } else if (line.startsWith('## ')) {
        flush();
        version = null;
      } else if (version != null && line.trimLeft().startsWith('- ')) {
        items.add(line.trimLeft().substring(2));
      } else if (version != null &&
          line.startsWith('  ') &&
          items.isNotEmpty &&
          line.trim().isNotEmpty) {
        items[items.length - 1] = '${items.last} ${line.trim()}';
      }
    }
    flush();
    return releases;
  }

  static List<int>? parts(String version) {
    final m = RegExp(r'(\d+)\.(\d+)\.(\d+)').firstMatch(version);
    if (m == null) return null;
    return [for (var i = 1; i <= 3; i++) int.parse(m.group(i)!)];
  }

  static int compare(String a, String b) {
    final x = parts(a) ?? const [0, 0, 0], y = parts(b) ?? const [0, 0, 0];
    for (var i = 0; i < 3; i++) {
      if (x[i] != y[i]) return x[i].compareTo(y[i]);
    }
    return 0;
  }

  /// Releases newer than [after] and not newer than [upTo] (when given).
  static List<ChangelogRelease> between(
    List<ChangelogRelease> releases, {
    String? after,
    String? upTo,
  }) => releases
      .where(
        (r) =>
            (after == null || compare(r.version, after) > 0) &&
            (upTo == null || compare(r.version, upTo) <= 0),
      )
      .toList();

  static Future<List<ChangelogRelease>> bundled() async {
    try {
      return parse(await rootBundle.loadString(asset));
    } catch (_) {
      return const [];
    }
  }
}

class ChangelogView extends StatelessWidget {
  const ChangelogView({super.key, required this.releases, this.shrink = false});
  final List<ChangelogRelease> releases;
  final bool shrink;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return ListView(
      shrinkWrap: shrink,
      padding: shrink ? EdgeInsets.zero : const EdgeInsets.all(16),
      children: [
        for (final release in releases) ...[
          Padding(
            padding: const EdgeInsets.only(top: 8, bottom: 4),
            child: Text(
              'Version ${release.version}',
              style: theme.textTheme.titleMedium?.copyWith(
                fontWeight: FontWeight.w700,
              ),
            ),
          ),
          for (final item in release.items)
            Padding(
              padding: const EdgeInsets.only(bottom: 6),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  const Padding(
                    padding: EdgeInsets.only(top: 7, right: 10),
                    child: Icon(Icons.circle, size: 6),
                  ),
                  Expanded(
                    child: Text.rich(
                      markdownPreviewSpan(
                        item,
                        DefaultTextStyle.of(context).style,
                        AgentsPalette.of(context),
                      ),
                    ),
                  ),
                ],
              ),
            ),
        ],
      ],
    );
  }
}

class ChangelogScreen extends StatelessWidget {
  const ChangelogScreen({super.key});

  @override
  Widget build(BuildContext context) => Scaffold(
    appBar: AppBar(title: const Text('What’s new')),
    body: FutureBuilder<List<ChangelogRelease>>(
      future: Changelog.bundled(),
      // The notes are a bundled asset, ready within a frame.
      builder: (context, snapshot) => !snapshot.hasData
          ? const SizedBox.shrink()
          : ChangelogView(releases: snapshot.data!),
    ),
  );
}

/// Shows the notes for versions added since the owner last read them. A fresh
/// install records the current notes silently.
class WhatsNew {
  static const _marker = 'whats-new-seen';

  static File _file(CoreBridge core) =>
      File('${File(core.downloads).parent.path}/$_marker');

  static Future<void> showIfUpdated(
    BuildContext context,
    CoreBridge core, {
    String? installedVersion,
  }) async {
    var releases = await Changelog.bundled();
    if (installedVersion != null) {
      releases = Changelog.between(releases, upTo: installedVersion);
    }
    if (!context.mounted) return;
    await showFor(context, _file(core), releases);
  }

  /// Shows [releases] newer than the version in [marker] and records the newest
  /// once the dialog is closed, so notes nobody read (the app opened by a script
  /// after an install, several updates in a row) add up until the owner sees them.
  static Future<void> showFor(
    BuildContext context,
    File marker,
    List<ChangelogRelease> releases,
  ) async {
    if (releases.isEmpty) return;
    final newest = releases.first.version;
    String? seen;
    try {
      seen = (await marker.readAsString()).trim();
    } on FileSystemException {
      seen = null;
    }
    if (seen == newest) return;
    Future<void> record() async {
      try {
        await marker.writeAsString(newest, flush: true);
      } on FileSystemException {
        // Shown again next time.
      }
    }

    // A seen version above the newest one means the numbering restarted
    // (1.0.x before the 0.x beta): show the newest notes.
    final restarted =
        seen != null &&
        Changelog.parts(seen) != null &&
        Changelog.compare(seen, newest) > 0;
    final fresh = restarted
        ? [releases.first]
        : Changelog.between(releases, after: seen);
    if (seen == null || seen.isEmpty || fresh.isEmpty) {
      await record();
      return;
    }
    if (!context.mounted) return;
    await showDialog<void>(
      context: context,
      builder: (context) => AlertDialog(
        key: const ValueKey('whats-new-dialog'),
        title: Text(
          fresh.length == 1
              ? 'What’s new in Covey $newest'
              : 'What’s new in Covey ${fresh.last.version}–$newest',
        ),
        content: SizedBox(
          width: 420,
          child: ChangelogView(releases: fresh, shrink: true),
        ),
        actions: [
          FilledButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Got it'),
          ),
        ],
      ),
    );
    await record();
  }
}
