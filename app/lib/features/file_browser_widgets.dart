/// Shared file browser primitives (view-mode toggle, selection toggle, media grid, path breadcrumbs, empty-folder state, and entry sorting) reused across Files, Vaults, Remote Files, and SFTP.
library;

import 'package:material_ui/material_ui.dart';

/// Sorts file browser entries with folders first (optional), then case-insensitive by name.
List<Map<String, dynamic>> sortFileEntries(
  Iterable<Map<String, dynamic>> entries, {
  bool foldersFirst = true,
}) {
  final list = entries.toList();
  list.sort((a, b) {
    if (foldersFirst) {
      final aDir = a['kind'] == 'directory' || a['is_dir'] == true;
      final bDir = b['kind'] == 'directory' || b['is_dir'] == true;
      if (aDir != bDir) return aDir ? -1 : 1;
    }
    return '${a['name'] ?? ''}'.toLowerCase().compareTo(
      '${b['name'] ?? ''}'.toLowerCase(),
    );
  });
  return list;
}

/// Toggle button switching a file pane between list view and media grid view.
class FileViewToggleButton extends StatelessWidget {
  const FileViewToggleButton({
    super.key,
    required this.grid,
    required this.onToggle,
    this.iconSize,
    this.style,
  });

  final bool grid;
  final VoidCallback? onToggle;
  final double? iconSize;
  final ButtonStyle? style;

  @override
  Widget build(BuildContext context) => IconButton(
    tooltip: grid ? 'List view' : 'Grid view',
    style: style,
    onPressed: onToggle,
    icon: Icon(grid ? Icons.view_list : Icons.grid_view, size: iconSize),
  );
}

/// Toggle button entering or leaving multi-select mode in a file browser.
class FileSelectionToggleButton extends StatelessWidget {
  const FileSelectionToggleButton({
    super.key,
    required this.selecting,
    required this.onToggle,
    this.iconSize,
    this.style,
  });

  final bool selecting;
  final VoidCallback? onToggle;
  final double? iconSize;
  final ButtonStyle? style;

  @override
  Widget build(BuildContext context) => IconButton(
    tooltip: selecting ? 'Done selecting' : 'Select',
    style: style,
    onPressed: onToggle,
    icon: Icon(
      selecting ? Icons.check_box : Icons.check_box_outline_blank,
      size: iconSize,
    ),
  );
}

/// Responsive media grid view shared by local/remote file panes and encrypted vaults.
class FileMediaGridView extends StatelessWidget {
  const FileMediaGridView({
    super.key,
    required this.itemCount,
    required this.itemBuilder,
    this.maxCrossAxisExtent = 140,
    this.childAspectRatio = 0.82,
    this.padding = const EdgeInsets.all(4),
  });

  final int itemCount;
  final IndexedWidgetBuilder itemBuilder;
  final double maxCrossAxisExtent;
  final double childAspectRatio;
  final EdgeInsetsGeometry padding;

  @override
  Widget build(BuildContext context) => GridView.builder(
    padding: padding,
    gridDelegate: SliverGridDelegateWithMaxCrossAxisExtent(
      maxCrossAxisExtent: maxCrossAxisExtent,
      childAspectRatio: childAspectRatio,
    ),
    itemCount: itemCount,
    itemBuilder: itemBuilder,
  );
}

/// Horizontal scrollable breadcrumb trail for navigating nested folders.
class FileBreadcrumbBar extends StatelessWidget {
  const FileBreadcrumbBar({
    super.key,
    required this.parts,
    required this.onSelectDepth,
    this.rootIcon = Icons.folder_outlined,
  });

  final List<String> parts;

  /// Called with `-1` when tapping the root icon, or `0..parts.length-1` for a segment.
  final ValueChanged<int> onSelectDepth;
  final IconData rootIcon;

  @override
  Widget build(BuildContext context) => SingleChildScrollView(
    scrollDirection: Axis.horizontal,
    padding: const EdgeInsets.symmetric(horizontal: 8),
    child: Row(
      children: [
        TextButton(
          onPressed: () => onSelectDepth(-1),
          child: Icon(rootIcon, size: 18),
        ),
        for (var i = 0; i < parts.length; i++) ...[
          const Text('/'),
          TextButton(
            onPressed: () => onSelectDepth(i),
            child: Text(parts[i]),
          ),
        ],
      ],
    ),
  );
}

/// Consistent empty-folder state across file browsers.
class FileEmptyView extends StatelessWidget {
  const FileEmptyView({
    super.key,
    required this.message,
    this.scrollable = false,
    this.compact = false,
  });

  final String message;

  /// Wrap in a [ListView] so pull-to-refresh ([RefreshIndicator]) still works when empty.
  final bool scrollable;

  /// Compact tile variant for embedded split-pane lists.
  final bool compact;

  @override
  Widget build(BuildContext context) {
    if (compact) {
      return ListTile(
        dense: true,
        title: Text(message, style: const TextStyle(fontSize: 12)),
      );
    }
    if (scrollable) {
      return ListView(
        children: [
          Padding(
            padding: const EdgeInsets.all(32),
            child: Text(message, textAlign: TextAlign.center),
          ),
        ],
      );
    }
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Text(
          message,
          textAlign: TextAlign.center,
          style: Theme.of(context).textTheme.bodySmall,
        ),
      ),
    );
  }
}
