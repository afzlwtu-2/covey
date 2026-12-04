// Agents home building blocks: provider status and usage (T3 Code `UsageLimitsSection.tsx`),
// thread rows and grouping (T3 `thread-list-v2-items.tsx`, `threadListV2.ts`), host switcher
// and empty states.

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../agents_backend.dart';
import 'agents_style.dart';
import 'provider_mark.dart';

// ---------------------------------------------------------------------------------------------
// Provider status and usage

class ProviderStatusPanel extends StatelessWidget {
  const ProviderStatusPanel({
    super.key,
    required this.providers,
    required this.now,
  });

  final List<AgentProvider> providers;
  final DateTime now;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    if (providers.isEmpty) {
      return AgentsCard(
        child: Text(
          'No agents reported by this host. Install Claude Code, Codex or another agent '
          'on it and sign in, then pull to refresh.',
          style: TextStyle(fontSize: 14, color: p.muted, height: 1.4),
        ),
      );
    }
    final sources = {
      for (final pr in providers)
        for (final w in pr.usage)
          if (w.source != null && w.source!.isNotEmpty) w.source!,
    };
    return AgentsCard(
      key: const ValueKey('agents-provider-panel'),
      padding: EdgeInsets.zero,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          for (var i = 0; i < providers.length; i++)
            Container(
              decoration: i == 0
                  ? null
                  : BoxDecoration(
                      border: Border(top: BorderSide(color: p.border)),
                    ),
              child: ProviderStatusSection(provider: providers[i], now: now),
            ),
          if (sources.isNotEmpty)
            Container(
              padding: const EdgeInsets.fromLTRB(16, 10, 16, 12),
              decoration: BoxDecoration(
                border: Border(top: BorderSide(color: p.border)),
              ),
              child: Text(
                'Usage from ${sources.join(', ')}',
                key: const ValueKey('agents-usage-source'),
                style: TextStyle(fontSize: 12, color: p.tertiary),
              ),
            ),
        ],
      ),
    );
  }
}

class ProviderStatusSection extends StatelessWidget {
  const ProviderStatusSection({
    super.key,
    required this.provider,
    required this.now,
  });

  final AgentProvider provider;
  final DateTime now;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final pr = provider;
    final (statusLabel, statusColor) = !pr.installed
        ? ('Not installed', p.muted)
        : pr.ready
        ? ('Ready', p.success)
        : ('Needs setup', p.warning);
    return Padding(
      key: ValueKey('agents-provider-${pr.id}'),
      padding: const EdgeInsets.all(16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              ProviderMark(providerId: pr.id, size: 16),
              const SizedBox(width: 8),
              Flexible(
                child: Text(
                  pr.label,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 16,
                    fontWeight: FontWeight.w500,
                    color: p.foreground,
                  ),
                ),
              ),
              Expanded(
                child: pr.version != null && pr.version!.isNotEmpty
                    ? Padding(
                        padding: const EdgeInsets.only(left: 6),
                        child: Text(
                          '· ${pr.version}',
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 13, color: p.muted),
                        ),
                      )
                    : const SizedBox.shrink(),
              ),
              const SizedBox(width: 8),
              AgentsPill(label: statusLabel, color: statusColor),
            ],
          ),
          if (pr.message != null &&
              pr.message!.isNotEmpty &&
              pr.message != statusLabel) ...[
            const SizedBox(height: 6),
            Text(
              pr.message!,
              style: TextStyle(fontSize: 13, color: p.muted, height: 1.35),
            ),
          ],
          if (pr.installed) ...[
            for (final w in pr.usage) ...[
              const SizedBox(height: 12),
              UsageWindowBar(
                key: ValueKey('agents-usage-${pr.id}-${w.label}'),
                window: w,
                color: providerColor(pr.id, dark: p.dark),
                now: now,
              ),
            ],
            if (pr.usage.isEmpty) ...[
              const SizedBox(height: 8),
              Text(
                'Usage limits unknown',
                style: TextStyle(fontSize: 12, color: p.tertiary),
              ),
            ],
          ],
        ],
      ),
    );
  }
}

/// One usage window: label, percent left, a 6 px bar and the reset countdown.
class UsageWindowBar extends StatelessWidget {
  const UsageWindowBar({
    super.key,
    required this.window,
    required this.color,
    required this.now,
  });

  final AgentUsageWindow window;
  final Color color;
  final DateTime now;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final used = window.usedPercent?.clamp(0, 100).toDouble();
    final remaining = used == null ? null : 100 - used;
    final barColor = remaining == null
        ? p.muted
        : remaining <= 10
        ? const Color(0xFFEF4444)
        : remaining <= 30
        ? const Color(0xFFF59E0B)
        : color;
    return Semantics(
      label:
          '${window.label} usage ${used == null ? 'unknown' : '${used.round()} percent used'}',
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            crossAxisAlignment: CrossAxisAlignment.baseline,
            textBaseline: TextBaseline.alphabetic,
            children: [
              Expanded(
                child: Text(
                  window.label,
                  style: TextStyle(fontSize: 14, color: p.foreground),
                ),
              ),
              Text(
                remaining == null ? 'unknown' : '${remaining.round()}% left',
                style: TextStyle(
                  fontSize: 14,
                  fontWeight: FontWeight.w500,
                  color: remaining == null ? p.muted : p.foreground,
                  fontFeatures: const [FontFeature.tabularFigures()],
                ),
              ),
            ],
          ),
          const SizedBox(height: 6),
          ClipRRect(
            borderRadius: BorderRadius.circular(999),
            child: SizedBox(
              height: 6,
              child: Stack(
                fit: StackFit.expand,
                children: [
                  ColoredBox(color: p.subtle),
                  if (remaining != null)
                    FractionallySizedBox(
                      alignment: Alignment.centerLeft,
                      widthFactor: remaining / 100,
                      child: DecoratedBox(
                        decoration: BoxDecoration(
                          color: barColor,
                          borderRadius: BorderRadius.circular(999),
                        ),
                      ),
                    ),
                ],
              ),
            ),
          ),
          const SizedBox(height: 4),
          Row(
            children: [
              Expanded(
                child: Text(
                  used == null ? 'Not reported' : '${used.round()}% used',
                  style: TextStyle(fontSize: 12, color: p.tertiary),
                ),
              ),
              Text(
                window.resetsAt == null
                    ? (used == null ? '' : 'reset time unknown')
                    : agentsResetLabel(window.resetsAt, now),
                style: TextStyle(
                  fontSize: 12,
                  color: p.tertiary,
                  fontFeatures: const [FontFeature.tabularFigures()],
                ),
              ),
            ],
          ),
        ],
      ),
    );
  }
}

// ---------------------------------------------------------------------------------------------
// Thread list

enum ThreadGroup { working, approval, recent, archived }

String threadGroupLabel(ThreadGroup g) => switch (g) {
  ThreadGroup.working => 'Working',
  ThreadGroup.approval => 'Needs approval',
  ThreadGroup.recent => 'Recent',
  ThreadGroup.archived => 'Archived',
};

ThreadGroup threadGroupOf(AgentThreadSummary t) => switch (t.status) {
  AgentThreadStatus.running => ThreadGroup.working,
  AgentThreadStatus.waitingApproval => ThreadGroup.approval,
  AgentThreadStatus.archived => ThreadGroup.archived,
  AgentThreadStatus.idle || AgentThreadStatus.error => ThreadGroup.recent,
};

/// Groups threads in display order, newest first inside each group.
Map<ThreadGroup, List<AgentThreadSummary>> groupThreads(
  List<AgentThreadSummary> threads,
) {
  final out = {for (final g in ThreadGroup.values) g: <AgentThreadSummary>[]};
  for (final t in threads) {
    out[threadGroupOf(t)]!.add(t);
  }
  final epoch = DateTime.fromMillisecondsSinceEpoch(0);
  for (final list in out.values) {
    list.sort((a, b) => (b.updatedAt ?? epoch).compareTo(a.updatedAt ?? epoch));
  }
  out.removeWhere((_, v) => v.isEmpty);
  return out;
}

class ThreadRow extends StatelessWidget {
  const ThreadRow({
    super.key,
    required this.thread,
    required this.now,
    required this.onTap,
    this.providerLabel,
  });

  final AgentThreadSummary thread;
  final DateTime now;
  final VoidCallback onTap;
  final String? providerLabel;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final t = thread;
    final running = t.status == AgentThreadStatus.running;
    final Widget trailing = switch (t.status) {
      AgentThreadStatus.running => Text(
        'Working',
        style: TextStyle(
          fontSize: 12,
          fontWeight: FontWeight.w700,
          color: p.working,
        ),
      ),
      AgentThreadStatus.waitingApproval => AgentsPill(
        label: 'Approval',
        color: p.warning,
        background: p.warningBg,
        icon: Icons.shield_outlined,
      ),
      AgentThreadStatus.error => AgentsPill(
        label: 'Failed',
        color: p.danger,
        background: p.dangerBg,
        icon: Icons.error_outline,
      ),
      _ => Text(
        agentsRelativeTime(t.updatedAt, now),
        style: TextStyle(
          fontSize: 12,
          color: p.tertiary,
          fontFeatures: const [FontFeature.tabularFigures()],
        ),
      ),
    };
    final meta = [
      providerLabel ?? providerFallbackLabel(t.providerId),
      if (t.projectName != null && t.projectName!.isNotEmpty) t.projectName!,
      if (t.model != null && t.model!.isNotEmpty) t.model!,
    ].join(' · ');
    return InkWell(
      key: ValueKey('agents-thread-${t.id}'),
      onTap: onTap,
      child: Padding(
        padding: const EdgeInsets.symmetric(
          horizontal: kAgentsPagePadding,
          vertical: 10,
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                ProviderMark(
                  providerId: t.providerId,
                  size: 16,
                  running: running,
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    t.title.isEmpty ? 'Untitled thread' : t.title,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 15,
                      fontWeight: FontWeight.w500,
                      color: p.foreground,
                    ),
                  ),
                ),
                if (t.muted) ...[
                  const SizedBox(width: 6),
                  Icon(
                    Icons.notifications_off_outlined,
                    key: ValueKey('agents-muted-${t.id}'),
                    size: 14,
                    color: p.muted,
                  ),
                ],
                const SizedBox(width: 8),
                trailing,
              ],
            ),
            const SizedBox(height: 3),
            Padding(
              padding: const EdgeInsets.only(left: 24),
              child: Text(
                meta,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12.5, color: p.muted),
              ),
            ),
            if (t.preview != null && t.preview!.trim().isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(left: 24, top: 2),
                child: Text(
                  t.preview!.trim().replaceAll('\n', ' '),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 13, color: p.tertiary),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

// ---------------------------------------------------------------------------------------------
// Host switcher

class HostSwitcherButton extends StatelessWidget {
  const HostSwitcherButton({
    super.key,
    required this.host,
    required this.onTap,
  });

  final AgentHost? host;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final h = host;
    return Material(
      color: p.groupedCard,
      shape: const StadiumBorder(),
      child: InkWell(
        key: const ValueKey('agents-host-switcher'),
        customBorder: const StadiumBorder(),
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.fromLTRB(12, 8, 8, 8),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(
                h?.deviceId == 'local'
                    ? Icons.smartphone_outlined
                    : Icons.computer_outlined,
                size: 16,
                color: p.foreground,
              ),
              const SizedBox(width: 8),
              Flexible(
                child: Text(
                  h?.name ?? 'Choose host',
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    fontSize: 14,
                    fontWeight: FontWeight.w600,
                    color: p.foreground,
                  ),
                ),
              ),
              if (h != null) ...[
                const SizedBox(width: 6),
                Container(
                  width: 7,
                  height: 7,
                  decoration: BoxDecoration(
                    shape: BoxShape.circle,
                    color: h.available ? p.success : p.muted,
                  ),
                ),
              ],
              const SizedBox(width: 2),
              Icon(Icons.expand_more, size: 18, color: p.muted),
            ],
          ),
        ),
      ),
    );
  }
}

/// Bottom sheet listing hosts; returns the chosen one.
Future<AgentHost?> showHostPicker(
  BuildContext context, {
  required List<AgentHost> hosts,
  required String? selectedId,
}) => showModalBottomSheet<AgentHost>(
  context: context,
  showDragHandle: true,
  builder: (context) {
    final p = AgentsPalette.of(context);
    return SafeArea(
      child: ListView(
        shrinkWrap: true,
        padding: const EdgeInsets.only(bottom: 12),
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
            child: Text(
              'Hosts',
              style: TextStyle(
                fontSize: 17,
                fontWeight: FontWeight.w700,
                color: p.foreground,
              ),
            ),
          ),
          for (final h in hosts)
            ListTile(
              key: ValueKey('agents-host-${h.key}'),
              leading: Icon(
                h.deviceId == 'local'
                    ? Icons.smartphone_outlined
                    : Icons.computer_outlined,
                color: h.available ? p.foreground : p.muted,
              ),
              title: Text(
                h.name,
                style: TextStyle(color: h.available ? p.foreground : p.muted),
              ),
              subtitle: Text(
                h.detail ?? (h.available ? 'Available' : 'Unavailable'),
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(
                  fontSize: 12.5,
                  color: h.available ? p.muted : p.warning,
                ),
              ),
              trailing: h.key == selectedId
                  ? Icon(Icons.check, color: p.primary)
                  : null,
              onTap: () => Navigator.pop(context, h),
            ),
        ],
      ),
    );
  },
);

// ---------------------------------------------------------------------------------------------
// Empty and error states

class AgentsMessage extends StatelessWidget {
  const AgentsMessage({
    super.key,
    required this.icon,
    required this.title,
    required this.body,
    this.actions = const [],
    this.commands = const [],
    this.tone,
  });

  final IconData icon;
  final String title;
  final String body;
  final List<Widget> actions;
  final List<String> commands;
  final Color? tone;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Padding(
      padding: const EdgeInsets.symmetric(
        horizontal: kAgentsPagePadding,
        vertical: 24,
      ),
      child: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 420),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(icon, size: 32, color: tone ?? p.muted),
              const SizedBox(height: 12),
              Text(
                title,
                textAlign: TextAlign.center,
                style: TextStyle(
                  fontSize: 17,
                  fontWeight: FontWeight.w700,
                  color: p.foreground,
                ),
              ),
              const SizedBox(height: 6),
              Text(
                body,
                textAlign: TextAlign.center,
                style: TextStyle(fontSize: 14, height: 1.45, color: p.muted),
              ),
              for (final c in commands) ...[
                const SizedBox(height: 8),
                _CommandLine(command: c),
              ],
              if (actions.isNotEmpty) ...[
                const SizedBox(height: 16),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  alignment: WrapAlignment.center,
                  children: actions,
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

class _CommandLine extends StatelessWidget {
  const _CommandLine({required this.command});
  final String command;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Container(
      decoration: BoxDecoration(
        color: p.codeBg,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(color: p.border),
      ),
      padding: const EdgeInsets.only(left: 12),
      child: Row(
        children: [
          Expanded(
            child: SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              child: Text(
                command,
                style: TextStyle(
                  fontFamily: kAgentsMono,
                  fontSize: 12,
                  color: p.foreground,
                ),
              ),
            ),
          ),
          IconButton(
            tooltip: 'Copy command',
            iconSize: 16,
            visualDensity: VisualDensity.compact,
            icon: Icon(Icons.copy_outlined, color: p.muted),
            onPressed: () {
              Clipboard.setData(ClipboardData(text: command));
              ScaffoldMessenger.maybeOf(
                context,
              )?.showSnackBar(const SnackBar(content: Text('Command copied')));
            },
          ),
        ],
      ),
    );
  }
}

/// A session an agent keeps outside Covey; tapping it continues it here.
class ExternalSessionRow extends StatelessWidget {
  const ExternalSessionRow({
    super.key,
    required this.session,
    required this.now,
    required this.onTap,
    this.providerLabel,
  });

  final AgentExternalSession session;
  final DateTime now;
  final VoidCallback onTap;
  final String? providerLabel;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final s = session;
    final title = (s.title ?? '').trim();
    final folder = s.cwd.split('/').where((e) => e.isNotEmpty).lastOrNull;
    final meta = [
      providerLabel ?? providerFallbackLabel(s.providerId),
      folder ?? s.cwd,
    ].join(' · ');
    return InkWell(
      key: ValueKey('agents-external-${s.providerId}-${s.sessionId}'),
      onTap: onTap,
      child: Padding(
        padding: const EdgeInsets.symmetric(
          horizontal: kAgentsPagePadding,
          vertical: 10,
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                ProviderMark(
                  providerId: s.providerId,
                  size: 16,
                  running: s.active,
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(
                    title.isEmpty ? 'Untitled session' : title,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 15,
                      fontWeight: FontWeight.w500,
                      color: p.foreground,
                    ),
                  ),
                ),
                const SizedBox(width: 8),
                if (s.active)
                  AgentsPill(
                    label: 'Open elsewhere',
                    color: p.working,
                    icon: Icons.terminal,
                  )
                else if (s.updatedAt != null)
                  Text(
                    agentsRelativeTime(s.updatedAt!, now),
                    style: TextStyle(
                      fontSize: 12,
                      color: p.tertiary,
                      fontFeatures: const [FontFeature.tabularFigures()],
                    ),
                  ),
              ],
            ),
            const SizedBox(height: 3),
            Padding(
              padding: const EdgeInsets.only(left: 24),
              child: Text(
                meta,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 12.5, color: p.muted),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
