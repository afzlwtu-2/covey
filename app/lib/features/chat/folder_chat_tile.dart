/// Shared project-folder tile and drill-in header for the Projects screen on both Android and laptop: shows each folder with its workspace badge, last chat title as subtitle, last running time, last-chat and all-chats total working time, and last worked time.
library;

import 'package:material_ui/material_ui.dart';

import '../../core/formatters.dart' show workspaceName;
import 'agents_style.dart';
import 'chat_processes.dart';
import 'provider_mark.dart';

/// Sentinel key identifying the always-pinned Quick Chat folder (isolated /tmp/chat-id-xxxxxxx chats).
const kQuickChatFolderKey = '__quick__';

/// Normalizes a path by trimming whitespace and trailing slashes (except root `/`).
String normalizeFolderPath(String path) {
  var p = path.trim();
  while (p.length > 1 && p.endsWith('/')) {
    p = p.substring(0, p.length - 1);
  }
  return p;
}

/// Reports whether [path] is the user's home directory (or Termux's home directory),
/// where Covey never starts chats directly.
bool isHomeDirectory(String path, String? homeDir) {
  final clean = normalizeFolderPath(path);
  if (clean.isEmpty) return false;
  if (homeDir != null && homeDir.trim().isNotEmpty) {
    if (clean == normalizeFolderPath(homeDir)) return true;
  }
  return clean == '/data/data/com.termux/files/home' ||
      clean == '/data/user/0/com.termux/files/home';
}

/// Reports whether a chat info map belongs to an isolated Quick Chat temp directory.
bool isQuickChatInfo(Map info) {
  if (info['quick'] == true) return true;
  return isQuickChatPath('${info['cwd'] ?? ''}');
}

/// Reports whether [path] looks like a Covey isolated Quick Chat directory (`…/tmp/chat-id-…`).
bool isQuickChatPath(String path) {
  final clean = normalizeFolderPath(path);
  if (clean.isEmpty) return false;
  final slash = clean.lastIndexOf('/');
  if (slash <= 0) return false;
  final base = clean.substring(slash + 1);
  final parent = clean.substring(0, slash);
  if (!base.startsWith('chat-id-') || base.length <= 'chat-id-'.length) {
    return false;
  }
  return parent == '/tmp' ||
      parent.endsWith('/usr/tmp') ||
      parent.endsWith('/tmp');
}

/// Formats a worked duration in milliseconds compactly (e.g. `42s`, `4m 12s`, `2h 15m`, `1d 3h`).
String formatWorkedDuration(int ms) {
  if (ms <= 0) return '0s';
  final secs = ms ~/ 1000;
  if (secs < 60) return '${secs}s';
  final mins = secs ~/ 60;
  final remS = secs % 60;
  if (mins < 60) return remS == 0 ? '${mins}m' : '${mins}m ${remS}s';
  final hrs = mins ~/ 60;
  final remM = mins % 60;
  if (hrs < 24) return remM == 0 ? '${hrs}h' : '${hrs}h ${remM}m';
  final days = hrs ~/ 24;
  final remH = hrs % 24;
  return remH == 0 ? '${days}d' : '${days}d ${remH}h';
}

/// Formats when work last happened relative to [now] (`Just now`, `5m ago`, `2h ago`, `3d ago`).
String formatLastWorkedAgo(int unixMs, DateTime now) {
  if (unixMs <= 0) return '';
  final diff = now.difference(DateTime.fromMillisecondsSinceEpoch(unixMs));
  if (diff.inSeconds < 60) return 'just now';
  if (diff.inMinutes < 60) return '${diff.inMinutes}m ago';
  if (diff.inHours < 24) return '${diff.inHours}h ago';
  return '${diff.inDays}d ago';
}

/// Total working time (ms) accumulated by one chat, including any live running turn.
int chatTotalWorkedMs(Map info, DateTime now) {
  var total = (info['worked_ms'] as num?)?.toInt() ?? 0;
  final started = (info['turn_started'] as num?)?.toInt() ?? 0;
  if (started > 0) {
    final live = now.millisecondsSinceEpoch - started;
    if (live > 0) total += live;
  }
  return total < 0 ? 0 : total;
}

/// Last running turn duration (ms) for one chat (live duration while working, else `last_turn_ms`,
/// falling back to `worked_ms` for chats recorded before `last_turn_ms` existed).
int chatLastRunMs(Map info, DateTime now) {
  final started = (info['turn_started'] as num?)?.toInt() ?? 0;
  if (started > 0) {
    final live = now.millisecondsSinceEpoch - started;
    return live > 0 ? live : 0;
  }
  final lastTurn = (info['last_turn_ms'] as num?)?.toInt() ?? 0;
  if (lastTurn > 0) return lastTurn;
  final worked = (info['worked_ms'] as num?)?.toInt() ?? 0;
  return worked > 0 ? worked : 0;
}

/// Timestamp (unix ms) when a chat was last worked on (`last_worked`, else `updated`, else `created`).
int chatLastWorkedMs(Map info) {
  final lw = (info['last_worked'] as num?)?.toInt() ?? 0;
  if (lw > 0) return lw;
  final upd = (info['updated'] as num?)?.toInt() ?? 0;
  if (upd > 0) return upd;
  return (info['created'] as num?)?.toInt() ?? 0;
}

/// Reports whether a chat is currently active (working, starting, waiting for an answer,
/// mid-turn with a live `turn_started` timestamp, or between turns while its agent's
/// background shells or subagents run).
bool isChatActive(Map info) {
  final st = '${info['status'] ?? ''}';
  if (st == 'working' || st == 'starting' || chatNeedsAttention(info)) {
    return true;
  }
  return ((info['turn_started'] as num?)?.toInt() ?? 0) > 0 ||
      chatBackgroundCount(info) > 0;
}

/// Old agents also expose the waiting state for chat questions and approvals.
bool chatNeedsAttention(Map info) =>
    info['needs_attention'] == true || info['status'] == 'waiting';

/// Background shells and subagents a chat's agent runs between turns (0 while it sleeps:
/// those died with its process).
int chatBackgroundCount(Map info) {
  if ('${info['status'] ?? ''}' == 'sleeping') return 0;
  return (info['background'] as num?)?.toInt() ?? 0;
}

/// Orders folder keys stably on the Projects tab so active/working folders never fall back to
/// their original creation position:
///   1. Quick Chat (always pinned at the very top)
///   2. Explicitly pinned folders (in owner's pinned order)
///   3. Working / waiting folders (any folder with an active chat, most recently worked first)
///   4. Current / last opened folder (if not already placed)
///   5. Remaining folders, most recently worked first (a project you just finished stays near
///      the top; folders never worked in keep their stable order below)
List<String> orderFolderKeys({
  required Iterable<String> allKeys,
  required String primaryQuickKey,
  required Iterable<String> pinnedKeys,
  required bool Function(String key) isWorking,
  String? currentFolderKey,
  int Function(String key)? lastWorkedMs,
}) {
  // Most recently worked first; equal times (and folders never worked in) keep their order.
  List<String> recentFirst(List<String> keys) {
    if (lastWorkedMs == null) return keys;
    final at = {for (final k in keys) k: lastWorkedMs(k)};
    final indexed = [for (var i = 0; i < keys.length; i++) (i, keys[i])];
    indexed.sort((a, b) {
      final c = at[b.$2]!.compareTo(at[a.$2]!);
      return c != 0 ? c : a.$1.compareTo(b.$1);
    });
    return [for (final e in indexed) e.$2];
  }

  final keyList = allKeys.toList(growable: false);
  final keySet = keyList.toSet();
  final quickKeys = [
    if (keySet.contains(primaryQuickKey)) primaryQuickKey,
    for (final k in keyList)
      if (k != primaryQuickKey && k.endsWith('|$kQuickChatFolderKey')) k,
  ];
  final placed = <String>{...quickKeys};
  final orderedPinned = <String>[
    for (final k in pinnedKeys)
      if (keySet.contains(k) && placed.add(k)) k,
  ];
  final workingKeys = recentFirst(<String>[
    for (final k in keyList)
      if (!placed.contains(k) && isWorking(k) && placed.add(k)) k,
  ]);
  return [
    ...quickKeys,
    ...orderedPinned,
    ...workingKeys,
    if (currentFolderKey != null &&
        keySet.contains(currentFolderKey) &&
        placed.add(currentFolderKey))
      currentFolderKey,
    ...recentFirst([
      for (final k in keyList)
        if (placed.add(k)) k,
    ]),
  ];
}

/// Orders chats inside a folder so active (working/starting/waiting) chats stay above idle
/// chats while preserving each group's stable creation order.
List<T> orderFolderChats<T>(List<T> chats, Map Function(T chat) infoOf) {
  final active = <T>[];
  final rest = <T>[];
  for (final c in chats) {
    if (isChatActive(infoOf(c))) {
      active.add(c);
    } else {
      rest.add(c);
    }
  }
  return [...active, ...rest];
}

/// Aggregated timing and status summary for one project folder's chats.
class FolderChatSummary {
  const FolderChatSummary({
    this.lastChat,
    required this.lastChatTitle,
    required this.lastChatProvider,
    required this.lastChatWorking,
    required this.lastRunMs,
    required this.lastChatTotalMs,
    required this.allChatsTotalMs,
    required this.lastWorkedMs,
    required this.workingCount,
    required this.waitingCount,
    this.backgroundCount = 0,
    this.processCount = 0,
    required this.chatCount,
  });

  final Map<String, dynamic>? lastChat;
  final String lastChatTitle;
  final String lastChatProvider;
  final bool lastChatWorking;
  final int lastRunMs;
  final int lastChatTotalMs;
  final int allChatsTotalMs;
  final int lastWorkedMs;
  final int workingCount;
  final int waitingCount;

  /// Chats between turns whose agent still runs background shells or subagents.
  final int backgroundCount;

  /// Processes the folder's chats started that still run (shells, browsers, servers).
  final int processCount;
  final int chatCount;

  static FolderChatSummary fromChats(
    List<Map<String, dynamic>> chats,
    DateTime now,
  ) {
    if (chats.isEmpty) {
      return const FolderChatSummary(
        lastChatTitle: 'No chats',
        lastChatProvider: '',
        lastChatWorking: false,
        lastRunMs: 0,
        lastChatTotalMs: 0,
        allChatsTotalMs: 0,
        lastWorkedMs: 0,
        workingCount: 0,
        waitingCount: 0,
        chatCount: 0,
      );
    }
    var last = chats.first;
    var lastScore = _recencyScore(last);
    var allTotal = 0;
    var maxWorkedAt = 0;
    var working = 0;
    var waiting = 0;
    var background = 0;
    var processes = 0;
    for (final c in chats) {
      processes += chatProcessCount(c);
      final st = '${c['status'] ?? ''}';
      if (st == 'working' ||
          st == 'starting' ||
          ((c['turn_started'] as num?)?.toInt() ?? 0) > 0) {
        working++;
      } else if (st != 'waiting' && chatBackgroundCount(c) > 0) {
        background++;
      }
      if (chatNeedsAttention(c)) waiting++;
      allTotal += chatTotalWorkedMs(c, now);
      final lw = chatLastWorkedMs(c);
      if (lw > maxWorkedAt) maxWorkedAt = lw;
      final score = _recencyScore(c);
      if (score > lastScore) {
        last = c;
        lastScore = score;
      }
    }
    final rawTitle = '${last['title'] ?? ''}'.trim();
    return FolderChatSummary(
      lastChat: last,
      lastChatTitle: rawTitle.isEmpty ? 'New chat' : rawTitle,
      lastChatProvider: '${last['provider'] ?? ''}',
      lastChatWorking:
          '${last['status'] ?? ''}' == 'working' ||
          '${last['status'] ?? ''}' == 'starting' ||
          ((last['turn_started'] as num?)?.toInt() ?? 0) > 0,
      lastRunMs: chatLastRunMs(last, now),
      lastChatTotalMs: chatTotalWorkedMs(last, now),
      allChatsTotalMs: allTotal,
      lastWorkedMs: maxWorkedAt,
      workingCount: working,
      waitingCount: waiting,
      backgroundCount: background,
      processCount: processes,
      chatCount: chats.length,
    );
  }

  static int _recencyScore(Map info) {
    final base = chatLastWorkedMs(info);
    if (chatNeedsAttention(info)) return base + 2000000000000;
    if (info['status'] == 'working') return base + 1000000000000;
    return base;
  }
}

/// Shared Folder Tile used on both Android and laptop Projects screens.
class FolderChatTile extends StatelessWidget {
  const FolderChatTile({
    super.key,
    required this.tileKey,
    this.openListKey,
    this.inspectKey,
    this.secretsKey,
    required this.folderName,
    required this.fullPath,
    this.hostName,
    this.workspaceLabel,
    this.isWorkspace = false,
    required this.summary,
    required this.now,
    this.isCurrentFolder = false,
    this.isQuickChat = false,
    this.isPinned = false,
    this.loanStatus,
    this.loanPeerName,
    required this.onTap,
    this.onOpenList,
    this.onInspect,
    this.onSecrets,
    this.onBorrow,
    this.onReturnProject,
    this.onNewChat,
    this.onTogglePin,
  });

  final Key tileKey;
  final Key? openListKey;
  final Key? inspectKey;
  final Key? secretsKey;
  final String folderName;
  final String fullPath;
  final String? hostName;
  final String? workspaceLabel;
  final bool isWorkspace;
  final FolderChatSummary summary;
  final DateTime now;
  final bool isCurrentFolder;
  final bool isQuickChat;
  final bool isPinned;
  final String? loanStatus; // 'lent', 'borrowed', 'pending', or null
  final String? loanPeerName;
  final VoidCallback onTap;
  final VoidCallback? onOpenList;
  final VoidCallback? onInspect;
  final VoidCallback? onSecrets;
  final VoidCallback? onBorrow;
  final VoidCallback? onReturnProject;
  final VoidCallback? onNewChat;
  final VoidCallback? onTogglePin;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final isLent = loanStatus == 'lent';
    final isBorrowed = loanStatus == 'borrowed';
    final hasWorking = summary.workingCount > 0 || summary.backgroundCount > 0;
    final iconColor = isLent
        ? p.warning
        : hasWorking
        ? p.working
        : (isQuickChat || isCurrentFolder || isPinned || isBorrowed)
        ? p.primary
        : p.muted;
    final borderColor = isLent
        ? p.warning.withValues(alpha: 0.45)
        : isCurrentFolder
        ? p.primary.withValues(alpha: 0.65)
        : isQuickChat
        ? p.primary.withValues(alpha: 0.35)
        : p.border;
    final bgColor = isLent
        ? p.subtle.withValues(alpha: 0.25)
        : isCurrentFolder
        ? p.primary.withValues(alpha: 0.08)
        : isQuickChat
        ? p.primary.withValues(alpha: 0.05)
        : p.subtle.withValues(alpha: 0.45);
    final titleText = [
      folderName,
      if (hostName != null && hostName!.isNotEmpty) hostName!,
    ].join(' · ');
    final subtitleText = isLent
        ? 'Locked · Lent to ${loanPeerName ?? 'paired device'} until returned'
        : isBorrowed && summary.chatCount == 0
        ? 'Borrowed from ${loanPeerName ?? 'paired device'} · tap + to start a chat'
        : summary.chatCount == 0 && isQuickChat
        ? 'Chat without a project'
        : summary.chatCount == 0 && isWorkspace
        ? 'Workspace · tap + to start a chat'
        : summary.chatCount == 0
        ? 'No chats yet · tap + to start'
        : summary.lastChatTitle;
    final hasMenu =
        onTogglePin != null ||
        onInspect != null ||
        onSecrets != null ||
        onBorrow != null ||
        onReturnProject != null ||
        (!isQuickChat && !isLent && onNewChat != null);

    List<Widget> statsFor(bool narrow) => <Widget>[
      if (summary.lastRunMs > 0)
        _StatItem(
          icon: summary.lastChatWorking
              ? Icons.play_arrow
              : Icons.timer_outlined,
          label: 'Run ${formatWorkedDuration(summary.lastRunMs)}',
          tooltip: 'Last running time',
          color: summary.lastChatWorking ? p.working : p.muted,
        ),
      if (summary.lastChatTotalMs > 0)
        _StatItem(
          icon: Icons.chat_bubble_outline,
          label: 'Last chat ${formatWorkedDuration(summary.lastChatTotalMs)}',
          tooltip: 'Total working time for the last chat',
          color: p.muted,
        ),
      if (summary.allChatsTotalMs > 0)
        _StatItem(
          icon: Icons.schedule,
          label: 'All ${formatWorkedDuration(summary.allChatsTotalMs)}',
          tooltip: 'Total working time across all chats in this folder',
          color: p.muted,
        ),
      if (hasWorking)
        _StatItem(
          icon: Icons.bolt,
          // Beside a bare count, this line says what kind of work it is.
          label: narrow && summary.workingCount == 0
              ? 'Background'
              : 'Working now',
          tooltip: 'Last worked time',
          color: p.working,
        )
      else if (summary.lastWorkedMs > 0)
        _StatItem(
          icon: Icons.history,
          label: formatLastWorkedAgo(summary.lastWorkedMs, now),
          tooltip: 'Last worked time',
          color: p.tertiary,
        ),
      if (workspaceLabel != null && workspaceLabel!.isNotEmpty && !isQuickChat)
        _StatItem(
          icon: Icons.workspaces_outlined,
          label: workspaceName(workspaceLabel!),
          tooltip: 'Workspace',
          color:
              (workspaceLabel!.startsWith('@') ||
                  workspaceLabel!.contains('/@'))
              ? p.primary
              : p.muted,
        ),
      if (onInspect != null && !isQuickChat)
        InkWell(
          key: inspectKey,
          onTap: onInspect,
          borderRadius: BorderRadius.circular(6),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 1),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(
                  Icons.inventory_2_outlined,
                  size: 12,
                  color: isLent ? p.warning : p.primary,
                ),
                const SizedBox(width: 3),
                Text(
                  isLent
                      ? 'Locked'
                      : isBorrowed
                      ? 'Borrowed'
                      : 'Project',
                  style: TextStyle(
                    fontSize: 11,
                    fontWeight: FontWeight.w500,
                    color: isLent ? p.warning : p.primary,
                  ),
                ),
              ],
            ),
          ),
        ),
    ];

    Widget tile() {
      return Material(
        color: bgColor,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
          side: BorderSide(
            color: borderColor,
            width: isCurrentFolder ? 1.3 : 1,
          ),
        ),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          key: tileKey,
          onTap: isLent ? onInspect : onTap,
          child: Opacity(
            opacity: isLent ? 0.68 : 1.0,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(12, 9, 6, 9),
              // In a narrow list the folder's name needs the room: the count stands alone (the
              // line below says what kind of work it is) and the secrets are in the menu.
              child: LayoutBuilder(
                builder: (context, box) {
                  final narrow = box.maxWidth < 300;
                  final stats = statsFor(narrow);
                  return Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Row(
                        children: [
                          Icon(
                            isLent
                                ? Icons.lock_outline
                                : isBorrowed
                                ? Icons.folder_copy_outlined
                                : isWorkspace
                                ? Icons.workspaces_outlined
                                : isQuickChat
                                ? Icons.bolt_rounded
                                : isCurrentFolder
                                ? Icons.folder_open_outlined
                                : Icons.folder_outlined,
                            size: 17,
                            color: iconColor,
                          ),
                          const SizedBox(width: 8),
                          Expanded(
                            child: Tooltip(
                              message: [
                                if (isQuickChat)
                                  'Each chat has its own temporary folder'
                                else if (fullPath.isNotEmpty)
                                  fullPath,
                                if (hostName != null && hostName!.isNotEmpty)
                                  hostName!,
                                if (isLent)
                                  'Locked · Lent to ${loanPeerName ?? 'paired device'}',
                                if (isBorrowed)
                                  'Borrowed from ${loanPeerName ?? 'paired device'}',
                              ].join(' · '),
                              child: Row(
                                children: [
                                  Flexible(
                                    child: Text(
                                      titleText,
                                      maxLines: 1,
                                      overflow: TextOverflow.ellipsis,
                                      style: TextStyle(
                                        fontSize: 13.5,
                                        fontWeight: FontWeight.w600,
                                        color: p.foreground,
                                      ),
                                    ),
                                  ),
                                  if (isPinned || isQuickChat) ...[
                                    const SizedBox(width: 4),
                                    Icon(
                                      Icons.push_pin,
                                      size: 12,
                                      color: p.primary.withValues(alpha: 0.7),
                                    ),
                                  ],
                                ],
                              ),
                            ),
                          ),
                          const SizedBox(width: 6),
                          if (isLent)
                            _CountPill(
                              label: 'Lent',
                              bg: p.warningBg,
                              fg: p.warning,
                            )
                          else if (isBorrowed)
                            _CountPill(
                              label: 'Borrowed',
                              bg: p.primary.withValues(alpha: 0.14),
                              fg: p.primary,
                            )
                          else if (summary.workingCount > 0)
                            _CountPill(
                              label: narrow
                                  ? '${summary.workingCount}'
                                  : '${summary.workingCount} working',
                              bg: p.working.withValues(alpha: 0.14),
                              fg: p.working,
                            )
                          else if (summary.backgroundCount > 0)
                            _CountPill(
                              label: narrow
                                  ? '${summary.backgroundCount}'
                                  : summary.backgroundCount == 1
                                  ? 'Background'
                                  : 'Background · ${summary.backgroundCount}',
                              bg: p.working.withValues(alpha: 0.14),
                              fg: p.working,
                            )
                          else
                            Text(
                              '${summary.chatCount}',
                              style: TextStyle(
                                fontSize: 11,
                                color: p.tertiary,
                                fontFeatures: const [
                                  FontFeature.tabularFigures(),
                                ],
                              ),
                            ),
                          if (summary.processCount > 0)
                            ChatProcessBadge(
                              count: summary.processCount,
                              where: 'chats here',
                            ),
                          if (onSecrets != null &&
                              !isQuickChat &&
                              !isLent &&
                              !(narrow && hasMenu))
                            IconButton(
                              key: secretsKey,
                              tooltip: 'Secrets & env in $folderName',
                              visualDensity: VisualDensity.compact,
                              constraints: const BoxConstraints.tightFor(
                                width: 32,
                                height: 32,
                              ),
                              padding: EdgeInsets.zero,
                              iconSize: 16,
                              icon: Icon(Icons.key_outlined, color: p.muted),
                              onPressed: onSecrets,
                            ),
                          if (onNewChat != null && !isLent)
                            IconButton(
                              tooltip: isQuickChat
                                  ? 'New quick chat'
                                  : 'New chat in $folderName',
                              visualDensity: VisualDensity.compact,
                              constraints: const BoxConstraints.tightFor(
                                width: 32,
                                height: 32,
                              ),
                              padding: EdgeInsets.zero,
                              iconSize: 16,
                              icon: Icon(Icons.add, color: p.muted),
                              onPressed: onNewChat,
                            ),
                          if (hasMenu)
                            SizedBox(
                              width: 28,
                              height: 32,
                              child: PopupMenuButton<String>(
                                tooltip: 'Manage $folderName',
                                padding: EdgeInsets.zero,
                                iconSize: 16,
                                icon: Icon(
                                  Icons.more_vert,
                                  size: 16,
                                  color: p.muted,
                                ),
                                onSelected: (v) {
                                  if (v == 'secrets') onSecrets?.call();
                                  if (v == 'inspect') onInspect?.call();
                                  if (v == 'borrow') onBorrow?.call();
                                  if (v == 'return') onReturnProject?.call();
                                  if (v == 'new') onNewChat?.call();
                                  if (v == 'pin') onTogglePin?.call();
                                },
                                itemBuilder: (_) => [
                                  if (onSecrets != null && !isQuickChat)
                                    const PopupMenuItem(
                                      value: 'secrets',
                                      child: Text('Secrets & env files…'),
                                    ),
                                  if (onInspect != null && !isQuickChat)
                                    const PopupMenuItem(
                                      value: 'inspect',
                                      child: Text(
                                        'Project docs & dependencies…',
                                      ),
                                    ),
                                  if (onBorrow != null &&
                                      !isQuickChat &&
                                      !isLent &&
                                      !isBorrowed)
                                    const PopupMenuItem(
                                      value: 'borrow',
                                      child: Text('Borrow folder…'),
                                    ),
                                  if (onReturnProject != null && isBorrowed)
                                    PopupMenuItem(
                                      value: 'return',
                                      child: Text(
                                        'Return to ${loanPeerName ?? 'owner'}…',
                                      ),
                                    ),
                                  if (onNewChat != null && !isLent)
                                    PopupMenuItem(
                                      value: 'new',
                                      child: Text(
                                        isQuickChat
                                            ? 'New quick chat'
                                            : 'New chat in folder',
                                      ),
                                    ),
                                  if (onTogglePin != null && !isQuickChat)
                                    PopupMenuItem(
                                      value: 'pin',
                                      child: Text(
                                        isPinned
                                            ? 'Unpin folder'
                                            : 'Pin folder',
                                      ),
                                    ),
                                ],
                              ),
                            ),
                          if (onOpenList != null && !isLent)
                            IconButton(
                              key: openListKey,
                              tooltip: 'Show chats in $folderName',
                              visualDensity: VisualDensity.compact,
                              constraints: const BoxConstraints.tightFor(
                                width: 32,
                                height: 32,
                              ),
                              padding: EdgeInsets.zero,
                              iconSize: 18,
                              icon: Icon(Icons.chevron_right, color: p.muted),
                              onPressed: onOpenList,
                            ),
                        ],
                      ),
                      const SizedBox(height: 3),
                      Row(
                        children: [
                          if (!isLent &&
                              summary.lastChatProvider.isNotEmpty) ...[
                            ProviderMark(
                              providerId: summary.lastChatProvider,
                              size: 13,
                            ),
                            const SizedBox(width: 6),
                          ],
                          Expanded(
                            child: Text(
                              subtitleText,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontSize: 12,
                                color: isLent ? p.warning : p.muted,
                              ),
                            ),
                          ),
                        ],
                      ),
                      if (stats.isNotEmpty) ...[
                        const SizedBox(height: 6),
                        Wrap(spacing: 10, runSpacing: 3, children: stats),
                      ],
                    ],
                  );
                },
              ),
            ),
          ),
        ),
      );
    }

    return Padding(
      padding: const EdgeInsets.fromLTRB(10, 4, 10, 4),
      child: ChatAttentionOutline(
        active: summary.waitingCount > 0,
        color: p.warning,
        radius: const BorderRadius.all(Radius.circular(12)),
        child: tile(),
      ),
    );
  }
}

/// Shared drill-in header bar shown above a folder's chats on both Android and laptop.
class FolderChatsHeader extends StatelessWidget {
  const FolderChatsHeader({
    super.key,
    required this.folderName,
    required this.fullPath,
    this.hostName,
    required this.summary,
    required this.now,
    this.isQuickChat = false,
    this.isPinned = false,
    required this.onBack,
    this.onSecrets,
    this.onNewChat,
    this.onTogglePin,
    this.onDeleteFolder,
    this.refreshButton,
  });

  final String folderName;
  final String fullPath;
  final String? hostName;
  final FolderChatSummary summary;
  final DateTime now;
  final bool isQuickChat;
  final bool isPinned;
  final VoidCallback onBack;
  final VoidCallback? onSecrets;
  final VoidCallback? onNewChat;
  final VoidCallback? onTogglePin;
  final VoidCallback? onDeleteFolder;
  final Widget? refreshButton;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final meta = [
      if (summary.chatCount > 0)
        '${summary.chatCount} ${summary.chatCount == 1 ? 'chat' : 'chats'}',
      if (summary.allChatsTotalMs > 0)
        'All ${formatWorkedDuration(summary.allChatsTotalMs)}',
      if (summary.workingCount > 0)
        'Working now'
      else if (summary.backgroundCount > 0)
        'Background work running'
      else if (summary.processCount > 0)
        '${processCountLabel(summary.processCount)} running'
      else if (summary.lastWorkedMs > 0)
        formatLastWorkedAgo(summary.lastWorkedMs, now),
    ].join(' · ');
    final hasMenu =
        (onTogglePin != null && !isQuickChat) ||
        (onDeleteFolder != null && summary.chatCount > 0);
    return Padding(
      padding: const EdgeInsets.fromLTRB(6, 4, 8, 4),
      child: Row(
        children: [
          IconButton(
            key: const ValueKey('folder-back'),
            tooltip: 'All folders',
            visualDensity: VisualDensity.compact,
            icon: const Icon(Icons.arrow_back, size: 18),
            onPressed: onBack,
          ),
          Expanded(
            child: Tooltip(
              message: [
                if (isQuickChat)
                  'Each chat has its own temporary folder'
                else if (fullPath.isNotEmpty)
                  fullPath,
                if (hostName != null && hostName!.isNotEmpty) hostName!,
              ].join(' · '),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(
                    [
                      folderName,
                      if (hostName != null && hostName!.isNotEmpty) hostName!,
                    ].join(' · '),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 13.5,
                      fontWeight: FontWeight.w600,
                      color: p.foreground,
                    ),
                  ),
                  if (meta.isNotEmpty)
                    Text(
                      meta,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 11,
                        color: p.muted,
                        fontFeatures: const [FontFeature.tabularFigures()],
                      ),
                    ),
                ],
              ),
            ),
          ),
          if (onSecrets != null && !isQuickChat)
            IconButton(
              key: const ValueKey('folder-secrets'),
              tooltip: 'Secrets & env in $folderName',
              visualDensity: VisualDensity.compact,
              iconSize: 18,
              icon: const Icon(Icons.key_outlined),
              onPressed: onSecrets,
            ),
          if (onNewChat != null)
            IconButton(
              key: const ValueKey('folder-new-chat'),
              tooltip: isQuickChat
                  ? 'New quick chat'
                  : 'New chat in $folderName',
              visualDensity: VisualDensity.compact,
              iconSize: 18,
              icon: const Icon(Icons.add),
              onPressed: onNewChat,
            ),
          ?refreshButton,
          if (hasMenu)
            PopupMenuButton<String>(
              tooltip: 'Manage $folderName',
              padding: EdgeInsets.zero,
              iconSize: 18,
              icon: const Icon(Icons.more_vert, size: 18),
              onSelected: (v) {
                if (v == 'pin') onTogglePin?.call();
                if (v == 'delete') onDeleteFolder?.call();
              },
              itemBuilder: (_) => [
                if (onTogglePin != null && !isQuickChat)
                  PopupMenuItem(
                    value: 'pin',
                    child: Text(isPinned ? 'Unpin folder' : 'Pin folder'),
                  ),
                if (onDeleteFolder != null && summary.chatCount > 0)
                  PopupMenuItem(
                    value: 'delete',
                    child: Text(
                      isQuickChat
                          ? 'Remove quick chats…'
                          : 'Remove chats in this folder…',
                      style: TextStyle(color: p.danger),
                    ),
                  ),
              ],
            ),
        ],
      ),
    );
  }
}

class _StatItem extends StatelessWidget {
  const _StatItem({
    required this.icon,
    required this.label,
    required this.tooltip,
    required this.color,
  });

  final IconData icon;
  final String label;
  final String tooltip;
  final Color color;

  @override
  Widget build(BuildContext context) {
    return Tooltip(
      message: tooltip,
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(icon, size: 11, color: color),
          const SizedBox(width: 3),
          Text(
            label,
            style: TextStyle(
              fontSize: 11,
              color: color,
              fontFeatures: const [FontFeature.tabularFigures()],
            ),
          ),
        ],
      ),
    );
  }
}

class _CountPill extends StatelessWidget {
  const _CountPill({required this.label, required this.bg, required this.fg});

  final String label;
  final Color bg;
  final Color fg;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 2),
      decoration: BoxDecoration(
        color: bg,
        borderRadius: BorderRadius.circular(99),
      ),
      child: Text(
        label,
        style: TextStyle(fontSize: 10, fontWeight: FontWeight.w600, color: fg),
      ),
    );
  }
}
