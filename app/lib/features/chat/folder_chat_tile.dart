/// Shared project-folder tile and drill-in header for the Agents screen on both Android and laptop: shows each folder with its last chat title as subtitle, last running time, last-chat and all-chats total working time, and last worked time.
library;

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'provider_mark.dart';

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

/// Aggregated timing and status summary for one project folder's chats.
class FolderChatSummary {
  const FolderChatSummary({
    required this.lastChatTitle,
    required this.lastChatProvider,
    required this.lastChatWorking,
    required this.lastRunMs,
    required this.lastChatTotalMs,
    required this.allChatsTotalMs,
    required this.lastWorkedMs,
    required this.workingCount,
    required this.waitingCount,
    required this.chatCount,
  });

  final String lastChatTitle;
  final String lastChatProvider;
  final bool lastChatWorking;
  final int lastRunMs;
  final int lastChatTotalMs;
  final int allChatsTotalMs;
  final int lastWorkedMs;
  final int workingCount;
  final int waitingCount;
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
    for (final c in chats) {
      final st = '${c['status'] ?? ''}';
      if (st == 'working') working++;
      if (st == 'waiting') waiting++;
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
      lastChatTitle: rawTitle.isEmpty ? 'New chat' : rawTitle,
      lastChatProvider: '${last['provider'] ?? ''}',
      lastChatWorking:
          '${last['status'] ?? ''}' == 'working' ||
          ((last['turn_started'] as num?)?.toInt() ?? 0) > 0,
      lastRunMs: chatLastRunMs(last, now),
      lastChatTotalMs: chatTotalWorkedMs(last, now),
      allChatsTotalMs: allTotal,
      lastWorkedMs: maxWorkedAt,
      workingCount: working,
      waitingCount: waiting,
      chatCount: chats.length,
    );
  }

  static int _recencyScore(Map info) {
    final base = chatLastWorkedMs(info);
    final st = '${info['status'] ?? ''}';
    if (st == 'working' || st == 'waiting') return base + 1000000000000;
    return base;
  }
}

/// Shared Folder Tile used on both Android and laptop Agents screens.
class FolderChatTile extends StatelessWidget {
  const FolderChatTile({
    super.key,
    required this.tileKey,
    required this.folderName,
    required this.fullPath,
    this.hostName,
    required this.summary,
    required this.now,
    this.isCurrentFolder = false,
    required this.onTap,
    this.onNewChat,
  });

  final Key tileKey;
  final String folderName;
  final String fullPath;
  final String? hostName;
  final FolderChatSummary summary;
  final DateTime now;
  final bool isCurrentFolder;
  final VoidCallback onTap;
  final VoidCallback? onNewChat;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final hasWaiting = summary.waitingCount > 0;
    final hasWorking = summary.workingCount > 0;
    final iconColor = hasWaiting
        ? p.warning
        : hasWorking
        ? p.working
        : isCurrentFolder
        ? p.primary
        : p.muted;
    final borderColor = isCurrentFolder
        ? p.primary.withValues(alpha: 0.65)
        : hasWaiting
        ? p.warning.withValues(alpha: 0.55)
        : p.border;
    final bgColor = isCurrentFolder
        ? p.primary.withValues(alpha: 0.08)
        : p.subtle.withValues(alpha: 0.45);
    final titleText = [
      folderName,
      if (hostName != null && hostName!.isNotEmpty) hostName!,
    ].join(' · ');

    final stats = <Widget>[
      if (summary.lastRunMs > 0)
        _StatItem(
          icon: summary.lastChatWorking ? Icons.play_arrow : Icons.timer_outlined,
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
          label: 'Working now',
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
    ];

    return Padding(
      padding: const EdgeInsets.fromLTRB(10, 4, 10, 4),
      child: Material(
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
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(12, 9, 6, 9),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                Row(
                  children: [
                    Icon(
                      isCurrentFolder
                          ? Icons.folder_open_outlined
                          : Icons.folder_outlined,
                      size: 17,
                      color: iconColor,
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Tooltip(
                        message: [
                          if (fullPath.isNotEmpty) fullPath,
                          if (hostName != null && hostName!.isNotEmpty)
                            hostName!,
                        ].join(' · '),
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
                    ),
                    const SizedBox(width: 6),
                    if (hasWaiting)
                      _CountPill(
                        label: 'Needs you',
                        bg: p.warningBg,
                        fg: p.warning,
                      )
                    else if (hasWorking)
                      _CountPill(
                        label: '${summary.workingCount} working',
                        bg: p.working.withValues(alpha: 0.14),
                        fg: p.working,
                      )
                    else
                      Text(
                        '${summary.chatCount}',
                        style: TextStyle(
                          fontSize: 11,
                          color: p.tertiary,
                          fontFeatures: const [FontFeature.tabularFigures()],
                        ),
                      ),
                    if (onNewChat != null)
                      IconButton(
                        tooltip: 'New chat in $folderName',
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
                    Icon(Icons.chevron_right, size: 16, color: p.tertiary),
                  ],
                ),
                const SizedBox(height: 3),
                Row(
                  children: [
                    if (summary.lastChatProvider.isNotEmpty) ...[
                      ProviderMark(
                        providerId: summary.lastChatProvider,
                        size: 13,
                      ),
                      const SizedBox(width: 6),
                    ],
                    Expanded(
                      child: Text(
                        summary.lastChatTitle,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 12, color: p.muted),
                      ),
                    ),
                  ],
                ),
                if (stats.isNotEmpty) ...[
                  const SizedBox(height: 6),
                  Wrap(spacing: 10, runSpacing: 3, children: stats),
                ],
              ],
            ),
          ),
        ),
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
    required this.onBack,
    this.onNewChat,
  });

  final String folderName;
  final String fullPath;
  final String? hostName;
  final FolderChatSummary summary;
  final DateTime now;
  final VoidCallback onBack;
  final VoidCallback? onNewChat;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final meta = [
      '${summary.chatCount} ${summary.chatCount == 1 ? 'chat' : 'chats'}',
      if (summary.allChatsTotalMs > 0)
        'All ${formatWorkedDuration(summary.allChatsTotalMs)}',
      if (summary.workingCount > 0)
        'Working now'
      else if (summary.lastWorkedMs > 0)
        formatLastWorkedAgo(summary.lastWorkedMs, now),
    ].join(' · ');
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
                if (fullPath.isNotEmpty) fullPath,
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
          if (onNewChat != null)
            IconButton(
              key: const ValueKey('folder-new-chat'),
              tooltip: 'New chat in $folderName',
              visualDensity: VisualDensity.compact,
              iconSize: 18,
              icon: const Icon(Icons.add),
              onPressed: onNewChat,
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
        style: TextStyle(
          fontSize: 10,
          fontWeight: FontWeight.w600,
          color: fg,
        ),
      ),
    );
  }
}
