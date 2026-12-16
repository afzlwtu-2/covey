/// Shared byte-size, transfer-rate, path-shortening and relative-time formatters used across Covey's Flutter screens.
library;

/// Bytes in at most three significant digits so totals keep one short line:
/// 980 B, 2.0 KiB, 761 MiB, 0.99 GiB.
String formatBytesCompact(num bytes) {
  var b = bytes.toDouble();
  if (b <= 0) return '0 B';
  if (b < 1000) return '${b.toInt()} B';
  const units = ['KiB', 'MiB', 'GiB', 'TiB'];
  var unit = -1;
  while (b >= 1000 && unit < units.length - 1) {
    b /= 1024;
    unit++;
  }
  final digits = b < 10
      ? (unit == 0 ? 1 : 2)
      : b < 100
      ? 1
      : 0;
  return '${b.toStringAsFixed(digits)} ${units[unit]}';
}

/// Transfer speed in compact binary units (B/s, KiB/s, MiB/s).
String formatRateCompact(double bytesPerSec) {
  if (bytesPerSec <= 1) return '0 B/s';
  if (bytesPerSec < 1024) return '${bytesPerSec.toStringAsFixed(0)} B/s';
  if (bytesPerSec < 1024 * 1024) {
    return '${(bytesPerSec / 1024).toStringAsFixed(1)} KiB/s';
  }
  return '${(bytesPerSec / (1024 * 1024)).toStringAsFixed(2)} MiB/s';
}

/// Human-readable file or payload size (`12 B`, `4.2 KiB` / `4.2 KB`, `12.5 MiB` / `12.5 MB`).
String formatBytesHuman(
  num bytes, {
  bool binary = true,
  bool zeroEmpty = false,
  int kbDecimals = 1,
}) {
  if (bytes <= 0) return zeroEmpty ? '' : '0 B';
  if (bytes < 1024) return '${bytes.toInt()} B';
  final units = binary
      ? const ['KiB', 'MiB', 'GiB', 'TiB']
      : const ['KB', 'MB', 'GB', 'TB'];
  var v = bytes / 1024;
  var i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  final decimals = i == 0
      ? (v >= 100 ? 0 : kbDecimals)
      : (i >= 2 && binary && v < 10 ? 2 : (v >= 100 ? 0 : 1));
  return '${v.toStringAsFixed(decimals)} ${units[i]}';
}

/// The end of a long path so its last folders stay visible (`…/mine/covey`).
String tailPath(String path, int max) =>
    path.length <= max ? path : '…${path.substring(path.length - max + 1)}';

/// Keeps the last [segments] path components (`…/a/b/c`).
String shortPath(String path, {int segments = 3}) {
  final parts = path.split('/').where((s) => s.isNotEmpty).toList();
  if (parts.length <= segments) return path;
  return '…/${parts.sublist(parts.length - segments).join('/')}';
}

/// The final component of a path (`covey` for `/home/afzl/@Projects/mine/covey`).
String pathLeaf(String path) {
  final parts = path.split('/').where((s) => s.isNotEmpty).toList();
  return parts.isEmpty ? path : parts.last;
}

/// A workspace or subworkspace as people say it: its folders without the @
/// (`@Firm/@Sub` → `Firm/Sub`).
String workspaceName(String workspace) => [
  for (final s in workspace.trim().split('/'))
    s.length > 1 && s.startsWith('@') ? s.substring(1) : s,
].join('/');

/// What two workspace names are compared by: `@Teresol` and a saved `Teresol` are one.
String workspaceKey(String workspace) => workspaceName(workspace).toLowerCase();
