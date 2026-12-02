// Timeline entries of a thread, in the T3 Code feed style (apps/mobile/src/features/threads/
// ThreadFeed.tsx, thread-work-log.tsx, work-log-layout.tsx, PendingApprovalCard.tsx,
// ProposedPlanCard.tsx): user messages in rounded bubbles on the right, assistant replies as
// full-width Markdown, and tool work as compact muted rows with a 24 px icon slot that expand
// into monospace detail indented under the label.

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../agents_backend.dart';
import 'agents_style.dart';
import 'diff_view.dart';
import 'markdown.dart';

typedef ApprovalResponder = Future<void> Function(
  String requestId,
  String optionId,
);

/// Default choices when a provider sends an approval without its own options (T3's defaults).
const kDefaultApprovalOptions = [
  AgentApprovalOption(id: 'accept', label: 'Allow once'),
  AgentApprovalOption(id: 'acceptForSession', label: 'Allow for session'),
  AgentApprovalOption(id: 'decline', label: 'Decline', allow: false),
];

class AgentTimelineEntry extends StatelessWidget {
  const AgentTimelineEntry({
    super.key,
    required this.item,
    required this.onRespond,
    this.approvalKey,
  });

  final AgentItem item;
  final ApprovalResponder onRespond;
  final Key? approvalKey;

  @override
  Widget build(BuildContext context) => switch (item) {
    final AgentUserMessage m => UserBubble(message: m),
    final AgentAssistantMessage m => AssistantMessageView(message: m),
    final AgentReasoning r => ReasoningRow(reasoning: r),
    final AgentToolCall t => ToolCallRow(call: t),
    final AgentApprovalRequest a => ApprovalCard(
      key: approvalKey,
      request: a,
      onRespond: onRespond,
    ),
    final AgentPlan p => PlanCard(plan: p),
    final AgentNotice n => NoticeRow(notice: n),
  };
}

class UserBubble extends StatelessWidget {
  const UserBubble({super.key, required this.message});
  final AgentUserMessage message;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return LayoutBuilder(
      builder: (context, c) => Align(
        alignment: Alignment.centerRight,
        child: ConstrainedBox(
          constraints: BoxConstraints(maxWidth: c.maxWidth * 0.85),
          child: Container(
            key: ValueKey('agents-user-${message.id}'),
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
            decoration: BoxDecoration(
              color: p.userBubble,
              borderRadius: BorderRadius.circular(kAgentsCardRadius),
            ),
            child: SelectableText(
              message.text,
              style: TextStyle(
                fontSize: 15,
                height: 1.45,
                color: p.onUserBubble,
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class AssistantMessageView extends StatelessWidget {
  const AssistantMessageView({super.key, required this.message});
  final AgentAssistantMessage message;

  @override
  Widget build(BuildContext context) => Column(
    key: ValueKey('agents-assistant-${message.id}'),
    crossAxisAlignment: CrossAxisAlignment.stretch,
    children: [
      MarkdownView(data: message.markdown),
      if (message.streaming)
        const Padding(
          padding: EdgeInsets.only(top: 4),
          child: Align(
            alignment: Alignment.centerLeft,
            child: StreamingCaret(),
          ),
        ),
    ],
  );
}

/// Blinking block shown under a reply while it streams; static when animations are off.
class StreamingCaret extends StatefulWidget {
  const StreamingCaret({super.key});

  @override
  State<StreamingCaret> createState() => _StreamingCaretState();
}

class _StreamingCaretState extends State<StreamingCaret>
    with SingleTickerProviderStateMixin {
  late final AnimationController _c = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 900),
  );

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (MediaQuery.maybeDisableAnimationsOf(context) ?? false) {
      _c.stop();
      _c.value = 1;
    } else if (!_c.isAnimating) {
      _c.repeat(reverse: true);
    }
  }

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return FadeTransition(
      key: const ValueKey('agents-streaming-caret'),
      opacity: _c,
      child: Container(
        width: 8,
        height: 14,
        decoration: BoxDecoration(
          color: p.muted,
          borderRadius: BorderRadius.circular(2),
        ),
      ),
    );
  }
}

/// A work-log style row: icon slot, muted label, trailing status, expandable body.
class WorkRow extends StatefulWidget {
  const WorkRow({
    super.key,
    required this.rowKey,
    required this.icon,
    required this.label,
    this.iconColor,
    this.labelColor,
    this.trailing,
    this.body,
    this.initiallyExpanded = false,
  });

  final Key rowKey;
  final IconData icon;
  final String label;
  final Color? iconColor;
  final Color? labelColor;
  final Widget? trailing;
  final Widget? body;
  final bool initiallyExpanded;

  @override
  State<WorkRow> createState() => _WorkRowState();
}

class _WorkRowState extends State<WorkRow> {
  late bool _open = widget.initiallyExpanded;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final canOpen = widget.body != null;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        InkWell(
          key: widget.rowKey,
          borderRadius: BorderRadius.circular(6),
          onTap: canOpen ? () => setState(() => _open = !_open) : null,
          child: ConstrainedBox(
            constraints: const BoxConstraints(minHeight: 32),
            child: Row(
              children: [
                SizedBox(
                  width: 24,
                  height: 24,
                  child: Icon(
                    widget.icon,
                    size: 16,
                    color: widget.iconColor ?? p.muted,
                  ),
                ),
                const SizedBox(width: 6),
                Expanded(
                  child: Text(
                    widget.label,
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 14,
                      color: widget.labelColor ?? p.muted,
                    ),
                  ),
                ),
                if (widget.trailing != null) ...[
                  const SizedBox(width: 6),
                  widget.trailing!,
                ],
                if (canOpen)
                  AnimatedRotation(
                    turns: _open ? 0.25 : 0,
                    duration: const Duration(milliseconds: 120),
                    child: Icon(
                      Icons.chevron_right,
                      size: 18,
                      color: p.muted.withValues(alpha: 0.6),
                    ),
                  ),
              ],
            ),
          ),
        ),
        if (_open && canOpen)
          Padding(
            padding: const EdgeInsets.only(left: 30, top: 4, bottom: 6),
            child: widget.body,
          ),
      ],
    );
  }
}

class ReasoningRow extends StatelessWidget {
  const ReasoningRow({super.key, required this.reasoning});
  final AgentReasoning reasoning;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final firstLine = reasoning.text
        .split('\n')
        .map((l) => l.trim())
        .firstWhere((l) => l.isNotEmpty, orElse: () => '');
    final label = reasoning.streaming
        ? (firstLine.isEmpty ? 'Thinking…' : 'Thinking · $firstLine')
        : (firstLine.isEmpty ? 'Thought' : 'Thought · $firstLine');
    return WorkRow(
      rowKey: ValueKey('agents-reasoning-${reasoning.id}'),
      icon: Icons.lightbulb_outline,
      iconColor: reasoning.streaming ? p.working : null,
      label: label,
      body: reasoning.text.trim().isEmpty
          ? null
          : SelectableText(
              reasoning.text.trim(),
              style: TextStyle(
                fontSize: 13.5,
                height: 1.5,
                fontStyle: FontStyle.italic,
                color: p.muted,
              ),
            ),
    );
  }
}

IconData toolIcon(AgentToolKind kind) => switch (kind) {
  AgentToolKind.shell => Icons.terminal,
  AgentToolKind.edit => Icons.edit_outlined,
  AgentToolKind.read => Icons.visibility_outlined,
  AgentToolKind.search => Icons.search,
  AgentToolKind.web => Icons.public,
  AgentToolKind.mcp => Icons.extension_outlined,
  AgentToolKind.other => Icons.build_outlined,
};

class ToolCallRow extends StatelessWidget {
  const ToolCallRow({super.key, required this.call});
  final AgentToolCall call;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final failed = call.status == AgentToolStatus.failed;
    final running = call.status == AgentToolStatus.running;
    return WorkRow(
      rowKey: ValueKey('agents-tool-${call.id}'),
      icon: toolIcon(call.kind),
      iconColor: failed
          ? p.danger
          : running
          ? p.working
          : null,
      label: call.title,
      labelColor: failed ? p.danger : null,
      trailing: running
          ? Text('Running', style: TextStyle(fontSize: 11, color: p.working))
          : failed
          ? Text('Failed', style: TextStyle(fontSize: 11, color: p.danger))
          : null,
      body: _body(context, p),
    );
  }

  Widget? _body(BuildContext context, AgentsPalette p) {
    final input = call.input?.trimRight();
    final output = call.output?.trimRight();
    final diff = call.diff;
    final hasInput = input != null && input.isNotEmpty;
    final hasOutput = output != null && output.isNotEmpty;
    if (!hasInput && !hasOutput && (diff == null || diff.isEmpty)) return null;
    final children = <Widget>[];
    if (call.kind == AgentToolKind.shell) {
      children.add(
        _MonoBox(
          key: ValueKey('agents-tool-body-${call.id}'),
          copyText: [if (hasInput) input, if (hasOutput) output].join('\n'),
          children: [
            if (hasInput)
              TextSpan(
                text: '\$ $input${hasOutput ? '\n' : ''}',
                style: TextStyle(
                  color: p.foreground,
                  fontWeight: FontWeight.w600,
                ),
              ),
            if (hasOutput)
              TextSpan(
                text: output,
                style: TextStyle(color: p.muted),
              ),
          ],
        ),
      );
    } else {
      if (diff != null && diff.isNotEmpty) {
        children.add(
          DiffView(key: ValueKey('agents-tool-body-${call.id}'), diff: diff),
        );
      } else if (hasInput) {
        children.add(
          _MonoBox(
            key: ValueKey('agents-tool-body-${call.id}'),
            copyText: input,
            children: [
              TextSpan(
                text: input,
                style: TextStyle(color: p.foreground),
              ),
            ],
          ),
        );
      }
      if (hasOutput) {
        if (children.isNotEmpty) children.add(const SizedBox(height: 6));
        children.add(
          _MonoBox(
            key: children.isEmpty
                ? ValueKey('agents-tool-body-${call.id}')
                : ValueKey('agents-tool-output-${call.id}'),
            copyText: output,
            children: [
              TextSpan(
                text: output,
                style: TextStyle(color: p.muted),
              ),
            ],
          ),
        );
      }
    }
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: children,
    );
  }
}

class _MonoBox extends StatelessWidget {
  const _MonoBox({super.key, required this.children, required this.copyText});
  final List<TextSpan> children;
  final String copyText;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Container(
      constraints: const BoxConstraints(maxHeight: 260),
      decoration: BoxDecoration(
        color: p.codeBg,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(color: p.border),
      ),
      child: Stack(
        children: [
          SingleChildScrollView(
            padding: const EdgeInsets.fromLTRB(10, 8, 34, 8),
            child: SelectableText.rich(
              TextSpan(
                style: const TextStyle(
                  fontFamily: kAgentsMono,
                  fontSize: 11.5,
                  height: 1.5,
                ),
                children: children,
              ),
            ),
          ),
          Positioned(
            right: 0,
            top: 0,
            child: IconButton(
              tooltip: 'Copy',
              visualDensity: VisualDensity.compact,
              iconSize: 14,
              icon: Icon(Icons.copy_outlined, color: p.muted),
              onPressed: () {
                Clipboard.setData(ClipboardData(text: copyText));
                ScaffoldMessenger.maybeOf(context)
                    ?.showSnackBar(const SnackBar(content: Text('Copied')));
              },
            ),
          ),
        ],
      ),
    );
  }
}

class ApprovalCard extends StatefulWidget {
  const ApprovalCard({
    super.key,
    required this.request,
    required this.onRespond,
  });

  final AgentApprovalRequest request;
  final ApprovalResponder onRespond;

  @override
  State<ApprovalCard> createState() => _ApprovalCardState();
}

class _ApprovalCardState extends State<ApprovalCard> {
  String? _pending;

  Future<void> _respond(AgentApprovalOption option) async {
    if (_pending != null) return;
    setState(() => _pending = option.id);
    try {
      await widget.onRespond(widget.request.requestId, option.id);
    } finally {
      if (mounted) setState(() => _pending = null);
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final r = widget.request;
    final options = r.options.isEmpty ? kDefaultApprovalOptions : r.options;
    if (r.resolved != null) {
      final chosen = options.where((o) => o.id == r.resolved).firstOrNull;
      final allowed = chosen?.allow ?? true;
      return WorkRow(
        rowKey: ValueKey('agents-approval-resolved-${r.requestId}'),
        icon: allowed ? Icons.verified_user_outlined : Icons.block,
        iconColor: allowed ? p.success : p.danger,
        label:
            '${allowed ? 'Allowed' : 'Declined'} · ${chosen?.label ?? r.resolved} · ${r.summary}',
        body: r.detail == null || r.detail!.isEmpty
            ? null
            : SelectableText(
                r.detail!,
                style: TextStyle(
                  fontFamily: kAgentsMono,
                  fontSize: 11.5,
                  color: p.muted,
                ),
              ),
      );
    }
    final firstAllow = options.indexWhere((o) => o.allow);
    return AgentsCard(
      key: ValueKey('agents-approval-${r.requestId}'),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(
            'APPROVAL NEEDED',
            style: TextStyle(
              fontSize: 11,
              fontWeight: FontWeight.w700,
              letterSpacing: 1.1,
              color: p.warning,
            ),
          ),
          const SizedBox(height: 8),
          Text(
            r.summary,
            style: TextStyle(
              fontSize: 17,
              fontWeight: FontWeight.w700,
              height: 1.3,
              color: p.foreground,
            ),
          ),
          if (r.detail != null && r.detail!.trim().isNotEmpty) ...[
            const SizedBox(height: 8),
            Container(
              constraints: const BoxConstraints(maxHeight: 160),
              padding: const EdgeInsets.all(10),
              decoration: BoxDecoration(
                color: p.codeBg,
                borderRadius: BorderRadius.circular(10),
                border: Border.all(color: p.border),
              ),
              child: SingleChildScrollView(
                child: SelectableText(
                  r.detail!.trim(),
                  style: TextStyle(
                    fontFamily: kAgentsMono,
                    fontSize: 12,
                    height: 1.45,
                    color: p.foreground,
                  ),
                ),
              ),
            ),
          ],
          const SizedBox(height: 12),
          for (var i = 0; i < options.length; i++) ...[
            if (i > 0) const SizedBox(height: 8),
            _optionButton(options[i], i == firstAllow, p),
          ],
        ],
      ),
    );
  }

  Widget _optionButton(AgentApprovalOption o, bool primary, AgentsPalette p) {
    final key = ValueKey('agents-approval-${widget.request.requestId}-${o.id}');
    final onPressed = _pending == null ? () => _respond(o) : null;
    final child = _pending == o.id
        ? const SizedBox.square(
            dimension: 16,
            child: CircularProgressIndicator(strokeWidth: 2),
          )
        : Text(o.label);
    const shape = StadiumBorder();
    const size = Size.fromHeight(44);
    if (!o.allow) {
      return FilledButton(
        key: key,
        onPressed: onPressed,
        style: FilledButton.styleFrom(
          backgroundColor: p.dangerBg,
          foregroundColor: p.danger,
          minimumSize: size,
          shape: shape,
          side: BorderSide(color: p.danger.withValues(alpha: 0.32)),
        ),
        child: child,
      );
    }
    if (primary) {
      return FilledButton(
        key: key,
        onPressed: onPressed,
        style: FilledButton.styleFrom(minimumSize: size, shape: shape),
        child: child,
      );
    }
    return OutlinedButton(
      key: key,
      onPressed: onPressed,
      style: OutlinedButton.styleFrom(
        minimumSize: size,
        shape: shape,
        side: BorderSide(color: p.border),
        foregroundColor: p.foreground,
      ),
      child: child,
    );
  }
}

class PlanCard extends StatelessWidget {
  const PlanCard({super.key, required this.plan});
  final AgentPlan plan;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final done = plan.steps.where((s) => s.done).length;
    return AgentsCard(
      key: ValueKey('agents-plan-${plan.id}'),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  'Plan',
                  style: TextStyle(
                    fontSize: 15,
                    fontWeight: FontWeight.w700,
                    color: p.foreground,
                  ),
                ),
              ),
              Text(
                '$done of ${plan.steps.length}',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ],
          ),
          const SizedBox(height: 8),
          for (final s in plan.steps)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 3),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Padding(
                    padding: const EdgeInsets.only(top: 2),
                    child: Icon(
                      s.done
                          ? Icons.check_circle
                          : Icons.radio_button_unchecked,
                      size: 16,
                      color: s.done ? p.success : p.muted,
                    ),
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      s.text,
                      style: TextStyle(
                        fontSize: 14,
                        height: 1.4,
                        color: s.done ? p.muted : p.foreground,
                        decoration: s.done ? TextDecoration.lineThrough : null,
                        decorationColor: p.muted,
                      ),
                    ),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }
}

class NoticeRow extends StatelessWidget {
  const NoticeRow({super.key, required this.notice});
  final AgentNotice notice;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    if (notice.error) {
      return Container(
        key: ValueKey('agents-notice-${notice.id}'),
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
        decoration: BoxDecoration(
          color: p.dangerBg,
          borderRadius: BorderRadius.circular(12),
          border: Border.all(color: p.danger.withValues(alpha: 0.32)),
        ),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Icon(Icons.error_outline, size: 16, color: p.danger),
            const SizedBox(width: 8),
            Expanded(
              child: SelectableText(
                notice.text,
                style: TextStyle(fontSize: 13, height: 1.4, color: p.danger),
              ),
            ),
          ],
        ),
      );
    }
    return Padding(
      key: ValueKey('agents-notice-${notice.id}'),
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(
        children: [
          Expanded(child: Container(height: 1, color: p.border)),
          Flexible(
            flex: 4,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 10),
              child: Text(
                notice.text,
                textAlign: TextAlign.center,
                style: TextStyle(fontSize: 12, color: p.tertiary),
              ),
            ),
          ),
          Expanded(child: Container(height: 1, color: p.border)),
        ],
      ),
    );
  }
}
