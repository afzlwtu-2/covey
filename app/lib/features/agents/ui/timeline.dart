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

/// Answers an agent's questions (question ID → string or list of strings).
typedef QuestionResponder = Future<void> Function(
  AgentUserInputRequest request,
  Map<String, Object> answers,
);

typedef QuestionDismisser = Future<void> Function(String requestId);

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
    this.onAnswer,
    this.onDismiss,
  });

  final AgentItem item;
  final ApprovalResponder onRespond;
  final Key? approvalKey;
  final QuestionResponder? onAnswer;
  final QuestionDismisser? onDismiss;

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
    final AgentUserInputRequest q => QuestionCard(
      key: approvalKey,
      request: q,
      onAnswer: onAnswer,
      onDismiss: onDismiss,
    ),
    final AgentPlan p => PlanCard(plan: p),
    final AgentNotice n => NoticeRow(notice: n),
  };
}

/// An agent's questions with T3's answer rules: an option answers with its value (or label),
/// multiple-choice questions answer with a list, typed text replaces the options when the agent
/// allows it, and optional questions may stay empty.
class QuestionCard extends StatefulWidget {
  const QuestionCard({
    super.key,
    required this.request,
    this.onAnswer,
    this.onDismiss,
  });

  final AgentUserInputRequest request;
  final QuestionResponder? onAnswer;
  final QuestionDismisser? onDismiss;

  @override
  State<QuestionCard> createState() => _QuestionCardState();
}

class _QuestionCardState extends State<QuestionCard> {
  final _selected = <String, Set<String>>{};
  final _custom = <String, TextEditingController>{};
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    for (final q in widget.request.questions) {
      _selected[q.id] = <String>{};
      _custom[q.id] = TextEditingController(text: q.initialAnswer ?? '');
    }
  }

  @override
  void dispose() {
    for (final c in _custom.values) {
      c.dispose();
    }
    super.dispose();
  }

  /// The answer for one question, or null when it has none yet.
  Object? _answerFor(AgentQuestion q) {
    final typed = _custom[q.id]?.text.trim() ?? '';
    if (q.allowCustomAnswer && typed.isNotEmpty) return typed;
    final chosen = [
      for (final o in q.options)
        if (_selected[q.id]!.contains(o.answer)) o.answer,
    ];
    if (q.multiSelect) {
      return chosen.isNotEmpty ? chosen : (q.required ? null : <String>[]);
    }
    if (chosen.isNotEmpty) return chosen.first;
    if (!q.required && q.options.isEmpty) return '';
    return null;
  }

  Map<String, Object>? get _answers {
    final out = <String, Object>{};
    for (final q in widget.request.questions) {
      final a = _answerFor(q);
      if (a == null) {
        if (!q.required) continue;
        return null;
      }
      out[q.id] = a;
    }
    return out;
  }

  Future<void> _run(Future<void> Function() action) async {
    if (_busy) return;
    setState(() => _busy = true);
    try {
      await action();
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final r = widget.request;
    if (r.answered != null) {
      final status = r.answered!['_status'];
      final summary = status != null
          ? (status == 'dismissed' || status == 'cancelled'
                ? 'Dismissed'
                : 'Closed · $status')
          : [
              for (final q in r.questions)
                if (r.answered![q.id] != null)
                  '${q.header ?? q.question}: ${r.answered![q.id]}',
            ].join(' · ');
      return WorkRow(
        rowKey: ValueKey('agents-question-answered-${r.requestId}'),
        icon: status == null ? Icons.question_answer_outlined : Icons.block,
        iconColor: status == null ? p.success : p.muted,
        label: status == null ? 'Answered · $summary' : summary,
      );
    }
    final answers = _answers;
    return AgentsCard(
      key: ValueKey('agents-question-${r.requestId}'),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Text(
            r.questions.length > 1 ? 'QUESTIONS' : 'QUESTION',
            style: TextStyle(
              fontSize: 11,
              fontWeight: FontWeight.w700,
              letterSpacing: 1.1,
              color: p.warning,
            ),
          ),
          for (final q in r.questions) ...[
            const SizedBox(height: 10),
            if (q.header != null && q.header != q.question)
              Text(q.header!, style: TextStyle(fontSize: 12.5, color: p.muted)),
            Text(
              q.question,
              style: TextStyle(
                fontSize: 16,
                fontWeight: FontWeight.w700,
                height: 1.3,
                color: p.foreground,
              ),
            ),
            if (q.options.isNotEmpty) ...[
              const SizedBox(height: 8),
              for (final o in q.options)
                Padding(
                  padding: const EdgeInsets.only(bottom: 6),
                  child: _optionTile(q, o, p),
                ),
            ],
            if (q.allowCustomAnswer) ...[
              const SizedBox(height: 4),
              TextField(
                key: ValueKey('agents-question-text-${r.requestId}-${q.id}'),
                controller: _custom[q.id],
                enabled: !_busy,
                minLines: 1,
                maxLines: 4,
                onChanged: (_) => setState(() {}),
                decoration: InputDecoration(
                  isDense: true,
                  hintText: q.options.isEmpty
                      ? 'Your answer'
                      : 'Or type your own answer',
                  border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(10),
                  ),
                ),
              ),
            ],
          ],
          const SizedBox(height: 12),
          FilledButton(
            key: ValueKey('agents-question-send-${r.requestId}'),
            onPressed: _busy || answers == null || widget.onAnswer == null
                ? null
                : () => _run(() => widget.onAnswer!(r, answers)),
            child: Text(_busy ? 'Sending…' : 'Send answer'),
          ),
          if (widget.onDismiss != null && !r.answerByMessage) ...[
            const SizedBox(height: 8),
            OutlinedButton(
              key: ValueKey('agents-question-dismiss-${r.requestId}'),
              onPressed: _busy
                  ? null
                  : () => _run(() => widget.onDismiss!(r.requestId)),
              child: const Text('Dismiss'),
            ),
          ],
        ],
      ),
    );
  }

  Widget _optionTile(AgentQuestion q, AgentQuestionOption o, AgentsPalette p) {
    final picked = _selected[q.id]!.contains(o.answer);
    return InkWell(
      key: ValueKey(
        'agents-question-option-${widget.request.requestId}-${q.id}-${o.answer}',
      ),
      borderRadius: BorderRadius.circular(10),
      onTap: _busy
          ? null
          : () => setState(() {
              final set = _selected[q.id]!;
              if (q.multiSelect) {
                picked ? set.remove(o.answer) : set.add(o.answer);
              } else {
                set
                  ..clear()
                  ..add(o.answer);
                _custom[q.id]!.clear();
              }
            }),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
        decoration: BoxDecoration(
          borderRadius: BorderRadius.circular(10),
          border: Border.all(color: picked ? p.foreground : p.border),
          color: picked ? p.codeBg : null,
        ),
        child: Row(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Icon(
              q.multiSelect
                  ? (picked ? Icons.check_box : Icons.check_box_outline_blank)
                  : (picked
                        ? Icons.radio_button_checked
                        : Icons.radio_button_unchecked),
              size: 18,
              color: picked ? p.foreground : p.muted,
            ),
            const SizedBox(width: 10),
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    o.label,
                    style: TextStyle(
                      fontSize: 14,
                      fontWeight: FontWeight.w600,
                      color: p.foreground,
                    ),
                  ),
                  if (o.description != null && o.description!.isNotEmpty)
                    Text(
                      o.description!,
                      style: TextStyle(fontSize: 12.5, color: p.muted),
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
