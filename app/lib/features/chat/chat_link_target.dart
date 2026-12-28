/// Classifies and resolves paths and credential links tapped inside chat messages so credentials open Agent Hub and files open in their viewer or player instead of Files.
library;

/// Strips `file://`, `#fragment` and trailing `:line(:col)` from a path tapped in chat.
String cleanChatPath(String raw) {
  var text = raw.trim();
  if (text.startsWith('file://')) {
    text = text.substring(7);
    try {
      text = Uri.decodeFull(text);
    } catch (_) {}
  }
  final hash = text.indexOf('#');
  if (hash >= 0) text = text.substring(0, hash);
  text = text.trim();
  final lower = text.toLowerCase();
  if (!lower.startsWith('credential:') &&
      !lower.startsWith('secret:') &&
      !lower.startsWith('covey://')) {
    text = text.replaceFirst(RegExp(r':\d+(?::\d+)?$'), '');
  }
  return text.trim();
}

/// Whether [raw] explicitly names a Covey credential or secret store path, with its optional entry name.
({bool isCredential, String? name}) credentialRefFromLink(String raw) {
  final text = cleanChatPath(raw);
  final lower = text.toLowerCase();
  for (final scheme in const ['credential:', 'secret:']) {
    if (lower.startsWith(scheme)) {
      final rest = text.substring(scheme.length).replaceFirst(RegExp(r'^/+'), '').trim();
      return (isCredential: true, name: rest.isEmpty ? null : rest);
    }
  }
  if (lower == 'covey://credentials' || lower.startsWith('covey://credentials/')) {
    final rest = text.length <= 'covey://credentials'.length
        ? ''
        : text.substring('covey://credentials'.length).replaceFirst(RegExp(r'^/+'), '').trim();
    return (isCredential: true, name: rest.isEmpty ? null : rest);
  }
  final dirMatch = RegExp(
    r'^(?:~|.*)?(?:/|^)(?:\.config/agents?-secrets|\.afzl-covey/(?:secrets|credentials))(?:/(.*))?$',
  ).firstMatch(text);
  if (dirMatch != null) {
    final rest = (dirMatch.group(1) ?? '').replaceAll(RegExp(r'^/+|/+$'), '').trim();
    return (
      isCredential: true,
      name: rest.isEmpty || _isStoreContainerFile(rest) ? null : rest,
    );
  }
  if (RegExp(
    r'(?:^|/)\.afzl-covey/secrets\.(?:enc|age|json|db)$',
    caseSensitive: false,
  ).hasMatch(text)) {
    return (isCredential: true, name: null);
  }
  return (isCredential: false, name: null);
}

bool _isStoreContainerFile(String name) => RegExp(
  r'^(?:secrets\.(?:enc|age|json|db)|store\.json|device\.key|recovery\.key)$',
  caseSensitive: false,
).hasMatch(name);

/// Matches a tapped path against the Agent Hub's known credential names (or its plaintext secrets folder).
String? matchHubCredentialName(
  String raw,
  Iterable<String> knownNames, {
  String secretsDir = '',
}) {
  final clean = cleanChatPath(raw).replaceAll(RegExp(r'^/+|/+$'), '');
  if (clean.isEmpty) return null;
  final candidates = <String>[clean];
  for (final prefix in const ['credentials/', 'secrets/']) {
    if (clean.toLowerCase().startsWith(prefix) && clean.length > prefix.length) {
      candidates.add(clean.substring(prefix.length));
    }
  }
  final dir = secretsDir.trim().replaceAll(RegExp(r'/+$'), '');
  if (dir.isNotEmpty) {
    final full = cleanChatPath(raw);
    if (full.startsWith('$dir/')) {
      final rel = full.substring(dir.length + 1).replaceAll(RegExp(r'^/+|/+$'), '');
      if (rel.isNotEmpty) candidates.add(rel);
    }
  }
  for (final candidate in candidates) {
    for (final name in knownNames) {
      if (name == candidate) return name;
    }
  }
  for (final candidate in candidates) {
    final lower = candidate.toLowerCase();
    for (final name in knownNames) {
      if (name.toLowerCase() == lower) return name;
    }
  }
  return null;
}

/// Resolves [clean] relative to [cwd] and expands `~/` using [home] when provided.
String resolveChatFilePath(String clean, {String cwd = '', String home = ''}) {
  var path = clean.trim();
  if (path.isEmpty) return path;
  final cleanHome = home.trim().replaceFirst(RegExp(r'/+$'), '');
  if (cleanHome.isNotEmpty) {
    if (path == '~') return cleanHome;
    if (path.startsWith('~/')) return '$cleanHome/${path.substring(2)}';
  }
  if (!path.startsWith('/') && !path.startsWith('~')) {
    final cleanCwd = cwd.trim().replaceFirst(RegExp(r'/+$'), '');
    if (cleanCwd.isNotEmpty) {
      path = '$cleanCwd/${path.replaceFirst(RegExp(r'^\./'), '')}';
    }
  }
  return path;
}

/// Maps a file path to its matching Covey Files root and relative file path (keeping the file name).
({String root, String path})? fileInRoots(
  String path,
  List<Map<String, dynamic>> roots,
) {
  final target = path.trim().replaceFirst(RegExp(r'/+$'), '');
  if (target.isEmpty) return null;
  String clean(String rel) =>
      rel.split('/').where((p) => p.isNotEmpty && p != '.').join('/');
  bool safe(String rel) => !rel.split('/').contains('..');
  if (target.startsWith('~/')) {
    final rel = clean(target.substring(2));
    if (rel.isEmpty || !safe(rel)) return null;
    for (final id in const ['home', 'termux_home']) {
      if (roots.any((r) => r['id'] == id)) {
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
          : candidate.startsWith('$base/');
      if (!inside || base.length <= bestLength) continue;
      final rel = clean(candidate.substring(base.length));
      if (rel.isEmpty || !safe(rel)) continue;
      best = (root: '${root['id']}', path: rel);
      bestLength = base.length;
    }
  }
  if (best != null) return best;
  final rel = clean(target);
  if (rel.isNotEmpty &&
      roots.any((r) => r['id'] == 'filesystem') &&
      safe(target)) {
    return (root: 'filesystem', path: rel);
  }
  return null;
}
