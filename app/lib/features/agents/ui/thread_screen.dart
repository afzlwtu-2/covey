// Thread screen: header with the provider mark, a live timeline, a pending-approval banner, a
// working indicator and a sticky composer. Layout follows T3 Code's ThreadDetailScreen.tsx,
// ThreadFeed.tsx, ThreadComposer.tsx and floating-working-control.tsx.

import 'dart:async';

import 'package:flutter/rendering.dart' show ScrollDirection;
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../agents_backend.dart';
import 'agents_style.dart';
import 'home_widgets.dart' show UsageWindowBar;
import 'provider_mark.dart';
import 'timeline.dart';

class AgentThreadScreen extends StatefulWidget {
  const AgentThreadScreen({
    super.key,
    required this.backend,
    required this.threadId,
    this.hostName,
    this.providers = const [],
    this.initialSummary,
  });

  final AgentsBackend backend;
  final String threadId;
  final String? hostName;
  final List<AgentProvider> providers;
  final AgentThreadSummary? initialSummary;

  @override
  State<AgentThreadScreen> createState() => _AgentThreadScreenState();
}

class _AgentThreadScreenState extends State<AgentThreadScreen> {
  final _scroll = ScrollController();
  final _composer = TextEditingController();
  final _composerFocus = FocusNode();
  final _approvalKeys = <String, GlobalKey>{};
  // The last few threads seen on each host connection reopen as they were
  // while the stream catches up.
  static final _recent = Expando<Map<String, AgentThreadState>>();
  StreamSubscription<AgentThreadState>? _sub;
  late AgentThreadState? _state = _recent[widget.backend]?[widget.threadId];
  List<AgentProvider> _loadedProviders = const [];
  Object? _streamError;
  bool _follow = true;
  bool _sending = false;
  bool _changingSelection = false;
  bool _scrollScheduled = false;
  bool _interrupting = false;
  bool _loadingEarlier = false;
  DateTime? _runningSince;
  Timer? _ticker;

  @override
  void initState() {
    super.initState();
    _composer.addListener(_onComposerChanged);
    _subscribe();
    unawaited(_loadProviders());
  }

  @override
  void didUpdateWidget(AgentThreadScreen oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.threadId != widget.threadId ||
        !identical(oldWidget.backend, widget.backend)) {
      _state = _recent[widget.backend]?[widget.threadId];
      _loadedProviders = const [];
      _follow = true;
      _runningSince = null;
      _approvalKeys.clear();
      _composer.clear();
      _subscribe();
      unawaited(_loadProviders());
    }
  }

  @override
  void dispose() {
    unawaited(_sub?.cancel());
    _ticker?.cancel();
    _composer.removeListener(_onComposerChanged);
    _composer.dispose();
    _composerFocus.dispose();
    _scroll.dispose();
    super.dispose();
  }

  Future<void> _loadProviders() async {
    if (widget.providers.isNotEmpty) return;
    final backend = widget.backend;
    try {
      final providers = await backend.providers();
      if (mounted && identical(widget.backend, backend)) {
        setState(() => _loadedProviders = providers);
      }
    } catch (_) {
      // Session-advertised capabilities still arrive with the thread.
    }
  }

  AgentProvider? _provider(String? id) =>
      widget.providers.where((p) => p.id == id).firstOrNull ??
      _loadedProviders.where((p) => p.id == id).firstOrNull;

  void _onComposerChanged() => setState(() {});

  void _subscribe() {
    unawaited(_sub?.cancel());
    _streamError = null;
    _sub = widget.backend
        .watchThread(widget.threadId)
        .listen(
          _onState,
          onError: (Object e) {
            if (mounted) setState(() => _streamError = e);
          },
          // The tab closed this connection (for example the Covey agent restarted).
          onDone: () {
            if (mounted) {
              setState(
                () => _streamError = StateError(
                  'the connection to the agent host closed. Go back and open the thread again',
                ),
              );
            }
          },
        );
  }

  void _onState(AgentThreadState s) {
    if (!mounted) return;
    final recent = _recent[widget.backend] ??= {};
    recent
      ..remove(widget.threadId)
      ..[widget.threadId] = s;
    if (recent.length > 6) recent.remove(recent.keys.first);
    final running = s.summary.status == AgentThreadStatus.running;
    setState(() {
      _state = s;
      _streamError = null;
      if (running) {
        _runningSince ??= DateTime.now();
      } else {
        _runningSince = null;
      }
    });
    _syncTicker(running);
    if (_follow && !_loadingEarlier) _scrollToEnd();
  }

  void _syncTicker(bool running) {
    if (running && _ticker == null) {
      _ticker = Timer.periodic(const Duration(seconds: 1), (_) {
        if (mounted) setState(() {});
      });
    } else if (!running) {
      _ticker?.cancel();
      _ticker = null;
    }
  }

  void _scrollToEnd({bool animate = false, int passes = 3}) {
    if (_scrollScheduled) return;
    _scrollScheduled = true;
    WidgetsBinding.instance.addPostFrameCallback((_) async {
      _scrollScheduled = false;
      if (!mounted || !_follow || !_scroll.hasClients) return;
      final max = _scroll.position.maxScrollExtent;
      if (animate) {
        await _scroll.animateTo(
          max,
          duration: const Duration(milliseconds: 220),
          curve: Curves.easeOut,
        );
      } else {
        _scroll.jumpTo(max);
      }
      // A lazy list only estimates its extent; settle on the real end.
      if (mounted &&
          _scroll.hasClients &&
          passes > 1 &&
          _scroll.position.maxScrollExtent - _scroll.position.pixels > 1) {
        _scrollToEnd(passes: passes - 1);
      }
    });
    WidgetsBinding.instance.ensureVisualUpdate();
  }

  /// Adds the next page of older messages above the ones shown, keeping the view where it is.
  Future<void> _loadEarlier() async {
    if (_loadingEarlier || (_state?.earlierCount ?? 0) <= 0) return;
    final before = _scroll.hasClients ? _scroll.position.maxScrollExtent : 0.0;
    final at = _scroll.hasClients ? _scroll.position.pixels : 0.0;
    setState(() => _loadingEarlier = true);
    try {
      await widget.backend.loadEarlier(widget.threadId);
    } catch (e) {
      _toast('Could not load earlier messages: $e');
    }
    if (!mounted) return;
    setState(() => _loadingEarlier = false);
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted || !_scroll.hasClients) return;
      final grown = _scroll.position.maxScrollExtent - before;
      if (grown > 0) _scroll.jumpTo(at + grown);
    });
  }

  Future<void> _toggleMute() async {
    final muted = _state?.summary.muted ?? false;
    try {
      await widget.backend.setMuted(widget.threadId, !muted);
      _toast(
        muted
            ? 'Alerts from this agent are back on'
            : 'Alerts from this agent are muted',
      );
    } catch (e) {
      _toast('Could not change alerts: $e');
    }
  }

  AgentSessionControl? get _control {
    final b = widget.backend;
    return b is AgentSessionControl ? b as AgentSessionControl : null;
  }

  /// Ends the agent process; the thread and its history stay.
  Future<void> _endSession() async {
    final control = _control;
    if (control == null) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('End this session?'),
        content: const Text(
          'The agent stops and frees its place on the host. The thread stays, and a new '
          'message picks it up again where the agent supports that.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: const ValueKey('agents-end-session-confirm'),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('End session'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      await control.endSession(widget.threadId);
      _toast('Session ended');
    } catch (e) {
      _toast('Could not end the session: ${agentsErrorText(e)}');
    }
  }

  Future<void> _resumeSession() async {
    final control = _control;
    if (control == null) return;
    setState(() => _changingSelection = true);
    try {
      await control.resumeSession(widget.threadId);
    } catch (e) {
      _toast('Could not resume the session: ${agentsErrorText(e)}');
    } finally {
      if (mounted) setState(() => _changingSelection = false);
    }
  }

  Future<void> _changeMode() async {
    final control = _control;
    if (control == null) return;
    final current = _state?.summary.mode;
    final picked = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (ctx) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            for (final m in kAgentPermissionModes.entries)
              ListTile(
                key: ValueKey('agents-mode-${m.key}'),
                title: Text(m.value.label),
                subtitle: Text(m.value.detail),
                trailing: m.key == current ? const Icon(Icons.check) : null,
                onTap: () => Navigator.pop(ctx, m.key),
              ),
          ],
        ),
      ),
    );
    if (picked == null || picked == current || !mounted) return;
    try {
      await control.setMode(widget.threadId, picked);
      _toast('Permission mode: ${kAgentPermissionModes[picked]!.label}');
    } catch (e) {
      _toast('Could not change the mode: ${agentsErrorText(e)}');
    }
  }

  bool _onScroll(ScrollNotification n) {
    if (n.metrics.axis != Axis.vertical || n.depth != 0) return false;
    if (n is ScrollUpdateNotification &&
        n.dragDetails != null &&
        n.metrics.extentBefore < 80) {
      unawaited(_loadEarlier());
    }
    final atEnd = n.metrics.extentAfter < 48;
    if (n is UserScrollNotification && n.direction != ScrollDirection.idle) {
      if (_follow) setState(() => _follow = false);
    } else if (n is ScrollUpdateNotification && n.dragDetails != null) {
      if (_follow != atEnd) setState(() => _follow = atEnd);
    } else if (n is ScrollEndNotification && atEnd && !_follow) {
      setState(() => _follow = true);
    }
    return false;
  }

  void _toast(String text) {
    if (mounted) {
      ScaffoldMessenger.maybeOf(context)
          ?.showSnackBar(SnackBar(content: Text(text)));
    }
  }

  Future<void> _send({String? command}) async {
    final text = command ?? _composer.text.trim();
    if (text.isEmpty || !_canSend) return;
    setState(() => _sending = true);
    try {
      await widget.backend.sendMessage(widget.threadId, text);
      if (!mounted) return;
      if (command == null && _composer.text.trim() == text) _composer.clear();
      setState(() => _follow = true);
      _scrollToEnd(animate: true);
    } catch (e) {
      _toast('Could not send: ${agentsErrorText(e)}');
    } finally {
      if (mounted) setState(() => _sending = false);
    }
  }

  bool get _canSend =>
      _state != null &&
      _streamError == null &&
      !_sending &&
      !_changingSelection;

  Future<void> _pickSelection({
    required AgentSelection kind,
    required Map<String, String> choices,
    required String? current,
  }) async {
    final backend = widget.backend;
    if (backend is! AgentSelectionControl) return;
    final thread = widget.threadId;
    final label = kind == AgentSelection.model ? 'Model' : 'Effort';
    final picked = await showDialog<String>(
      context: context,
      builder: (ctx) => SimpleDialog(
        title: Text(label),
        children: [
          for (final choice in choices.entries)
            SimpleDialogOption(
              key: ValueKey('agents-${kind.name}-${choice.key}'),
              onPressed: () => Navigator.pop(ctx, choice.key),
              child: Row(
                children: [
                  Expanded(child: Text(choice.value)),
                  if (choice.key == current) const Icon(Icons.check, size: 18),
                ],
              ),
            ),
        ],
      ),
    );
    if (!mounted ||
        picked == null ||
        picked == current ||
        widget.threadId != thread ||
        !identical(widget.backend, backend)) {
      return;
    }
    if (!_canChangeSelection) {
      _toast('Wait for the current turn to finish');
      return;
    }
    setState(() => _changingSelection = true);
    try {
      await (backend as AgentSelectionControl).setSelection(
        thread,
        kind,
        picked,
      );
    } catch (e) {
      _toast('Could not change ${label.toLowerCase()}: ${agentsErrorText(e)}');
    } finally {
      if (mounted) setState(() => _changingSelection = false);
    }
  }

  bool get _canChangeSelection =>
      _canSend &&
      _state?.canConfigure == true &&
      _state?.summary.ended == false &&
      switch (_state?.summary.status) {
        AgentThreadStatus.idle || AgentThreadStatus.error => true,
        _ => false,
      };

  Future<void> _showUsage(AgentProvider provider) async {
    List<AgentUsageWindow> windows = provider.usage;
    try {
      final fresh = await widget.backend.providers(refresh: true);
      windows =
          fresh.where((p) => p.id == provider.id).firstOrNull?.usage ?? windows;
    } catch (e) {
      _toast('Could not refresh usage: ${agentsErrorText(e)}');
    }
    if (!mounted) return;
    await showDialog<void>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('${provider.label} usage limits'),
        content: windows.isEmpty
            ? const Text('The provider has no usage data for this account.')
            : SingleChildScrollView(
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    for (final window in windows)
                      Padding(
                        padding: const EdgeInsets.symmetric(vertical: 8),
                        child: UsageWindowBar(
                          window: window,
                          color: AgentsPalette.of(ctx).primary,
                          now: DateTime.now(),
                        ),
                      ),
                  ],
                ),
              ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: const Text('Close'),
          ),
        ],
      ),
    );
  }

  Widget _sessionControls(AgentThreadState state, AgentProvider? provider) {
    final model = state.summary.model;
    final models = state.models ?? provider?.models ?? const [];
    final modelChoices = {for (final m in models) m.id: m.label};
    final modelInfo = models.where((m) => m.id == model).firstOrNull;
    final efforts =
        state.effortChoices ??
        {for (final e in modelInfo?.efforts ?? const <String>[]) e: e};
    final selection = widget.backend is AgentSelectionControl;
    final usageCommand = state.usageCommand;
    final hasWindows = provider?.usage.isNotEmpty == true;
    final canResume = state.canResume && _control != null;
    if ((!selection || modelChoices.isEmpty && efforts.isEmpty) &&
        !hasWindows &&
        !canResume &&
        usageCommand == null) {
      return const SizedBox.shrink();
    }
    return SingleChildScrollView(
      scrollDirection: Axis.horizontal,
      padding: const EdgeInsets.symmetric(horizontal: 12),
      child: Row(
        children: [
          if (canResume && state.summary.status != AgentThreadStatus.running)
            _sessionChip(
              key: const ValueKey('agents-resume-session'),
              icon: Icons.play_arrow,
              label: 'Resume session',
              tooltip: 'Resume to change session settings',
              onPressed: _canSend ? _resumeSession : null,
            ),
          if (selection && modelChoices.isNotEmpty)
            _sessionChip(
              key: const ValueKey('agents-change-model'),
              icon: Icons.memory,
              label: modelChoices[model] ?? model ?? 'Model',
              tooltip: 'Change model',
              onPressed: !_canChangeSelection
                  ? null
                  : () => _pickSelection(
                      kind: AgentSelection.model,
                      choices: modelChoices,
                      current: model,
                    ),
            ),
          if (selection && efforts.isNotEmpty)
            _sessionChip(
              key: const ValueKey('agents-change-effort'),
              icon: Icons.tune,
              label: efforts[state.effort] ?? state.effort ?? 'Effort',
              tooltip: 'Change effort',
              onPressed: !_canChangeSelection
                  ? null
                  : () => _pickSelection(
                      kind: AgentSelection.effort,
                      choices: efforts,
                      current: state.effort,
                    ),
            ),
          if (hasWindows || usageCommand != null)
            _sessionChip(
              key: const ValueKey('agents-usage-limits'),
              icon: Icons.speed,
              label: 'Usage limits',
              tooltip: 'View account usage limits',
              onPressed: hasWindows
                  ? () => _showUsage(provider!)
                  : (!_canChangeSelection
                        ? null
                        : () => _send(command: usageCommand)),
            ),
          if (_changingSelection)
            const Padding(
              padding: EdgeInsets.all(8),
              child: SizedBox.square(
                dimension: 14,
                child: CircularProgressIndicator(strokeWidth: 2),
              ),
            ),
        ],
      ),
    );
  }

  Widget _sessionChip({
    required Key key,
    required IconData icon,
    required String label,
    required String tooltip,
    required VoidCallback? onPressed,
  }) => Padding(
    padding: const EdgeInsets.only(right: 6),
    child: Tooltip(
      message: tooltip,
      child: ActionChip(
        key: key,
        avatar: Icon(icon, size: 16),
        label: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 156),
          child: Text(label, maxLines: 1, overflow: TextOverflow.ellipsis),
        ),
        onPressed: onPressed,
      ),
    ),
  );

  Future<void> _interrupt() async {
    if (_interrupting) return;
    setState(() => _interrupting = true);
    try {
      await widget.backend.interrupt(widget.threadId);
    } catch (e) {
      _toast('Could not stop: ${agentsErrorText(e)}');
    } finally {
      if (mounted) setState(() => _interrupting = false);
    }
  }

  Future<void> _respond(String requestId, String optionId) async {
    try {
      await widget.backend.respondToApproval(
        widget.threadId,
        requestId,
        optionId,
      );
    } catch (e) {
      _toast('Could not answer: ${agentsErrorText(e)}');
    }
  }

  Future<void> _answer(
    AgentUserInputRequest request,
    Map<String, Object> answers,
  ) async {
    try {
      if (request.answerByMessage) {
        final text = [
          for (final q in request.questions)
            if (answers[q.id] != null)
              '${q.header ?? q.question}: ${answers[q.id] is List ? (answers[q.id] as List).join(', ') : answers[q.id]}',
        ].join('\n');
        await widget.backend.sendMessage(widget.threadId, text);
      } else {
        await widget.backend.answerQuestions(
          widget.threadId,
          request.requestId,
          answers,
        );
      }
    } catch (e) {
      _toast('Could not answer: ${agentsErrorText(e)}');
    }
  }

  Future<void> _dismissQuestion(String requestId) async {
    try {
      await widget.backend.dismissQuestions(widget.threadId, requestId);
    } catch (e) {
      _toast('Could not dismiss: ${agentsErrorText(e)}');
    }
  }

  void _revealApproval() {
    final s = _state;
    if (s == null) return;
    final pending = s.items
        .where(
          (i) =>
              (i is AgentApprovalRequest && i.resolved == null) ||
              (i is AgentUserInputRequest && i.answered == null),
        )
        .firstOrNull;
    if (pending == null) return;
    final requestId = pending is AgentApprovalRequest
        ? pending.requestId
        : (pending as AgentUserInputRequest).requestId;
    final ctx = _approvalKeys[requestId]?.currentContext;
    if (ctx != null) {
      unawaited(
        Scrollable.ensureVisible(
          ctx,
          alignment: 0.1,
          duration: const Duration(milliseconds: 220),
        ),
      );
    } else {
      setState(() => _follow = true);
      _scrollToEnd(animate: true);
    }
  }

  String _providerLabel(String id) =>
      _provider(id)?.label ?? providerFallbackLabel(id);

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final s = _state;
    final summary = s?.summary ?? widget.initialSummary;
    final running = summary?.status == AgentThreadStatus.running;
    final busy =
        running || summary?.status == AgentThreadStatus.waitingApproval;
    final provider = _provider(summary?.providerId);
    final subtitle = [
      if (summary != null) _providerLabel(summary.providerId),
      if (summary?.model != null &&
          (s?.models ?? provider?.models ?? const []).isEmpty)
        summary!.model!,
      if (summary?.projectName != null)
        summary!.projectName!
      else if (s?.cwd != null)
        s!.cwd!.split('/').where((x) => x.isNotEmpty).lastOrNull ?? s.cwd!,
      if (widget.hostName != null) widget.hostName!,
    ].join(' · ');
    return Scaffold(
      backgroundColor: p.screen,
      appBar: AppBar(
        titleSpacing: 0,
        title: Row(
          children: [
            if (summary != null) ...[
              ProviderMark(
                providerId: summary.providerId,
                size: 20,
                running: running,
              ),
              const SizedBox(width: 10),
            ],
            Expanded(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                mainAxisSize: MainAxisSize.min,
                children: [
                  Text(
                    (summary?.muted == true ? '🔕 ' : '') +
                        (summary?.title.isNotEmpty == true
                            ? summary!.title
                            : 'Thread'),
                    key: const ValueKey('agents-thread-title'),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: const TextStyle(
                      fontSize: 16,
                      fontWeight: FontWeight.w700,
                    ),
                  ),
                  if (subtitle.isNotEmpty)
                    Text(
                      subtitle,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12, color: p.muted),
                    ),
                ],
              ),
            ),
          ],
        ),
        actions: [
          PopupMenuButton<String>(
            key: const ValueKey('agents-thread-menu'),
            tooltip: 'More',
            onSelected: (v) {
              switch (v) {
                case 'mute':
                  unawaited(_toggleMute());
                case 'mode':
                  unawaited(_changeMode());
                case 'end':
                  unawaited(_endSession());
                case 'id':
                  Clipboard.setData(ClipboardData(text: widget.threadId));
                  _toast('Thread ID copied');
                case 'cwd':
                  if (s?.cwd != null) {
                    Clipboard.setData(ClipboardData(text: s!.cwd!));
                    _toast('Folder path copied');
                  }
              }
            },
            itemBuilder: (_) => [
              PopupMenuItem(
                key: const ValueKey('agents-thread-mute'),
                value: 'mute',
                child: Text(
                  s?.summary.muted == true
                      ? 'Turn alerts back on'
                      : 'Mute alerts from this agent',
                ),
              ),
              if (_control != null)
                PopupMenuItem(
                  key: const ValueKey('agents-thread-mode'),
                  value: 'mode',
                  child: Text(
                    [
                      'Permission mode',
                      ?kAgentPermissionModes[s?.summary.mode]?.label,
                    ].join(' · '),
                  ),
                ),
              if (_control != null && s?.summary.ended != true)
                const PopupMenuItem(
                  key: ValueKey('agents-thread-end'),
                  value: 'end',
                  child: Text('End session'),
                ),
              const PopupMenuItem(value: 'id', child: Text('Copy thread ID')),
              if (s?.cwd != null)
                const PopupMenuItem(
                  value: 'cwd',
                  child: Text('Copy folder path'),
                ),
            ],
          ),
        ],
      ),
      body: Column(
        children: [
          if (s?.hasPendingApproval == true || s?.hasPendingQuestion == true)
            _approvalBanner(p, question: s?.hasPendingApproval != true),
          if (_streamError != null) _streamErrorBanner(p),
          Expanded(child: _timeline(p, s)),
          if (running) _workingRow(p, summary!),
          if (s != null) _sessionControls(s, provider),
          _composerBar(p, busy),
        ],
      ),
    );
  }

  Widget _approvalBanner(AgentsPalette p, {bool question = false}) => Material(
    color: p.warningBg,
    child: InkWell(
      key: const ValueKey('agents-pending-approval-banner'),
      onTap: _revealApproval,
      child: Padding(
        padding: const EdgeInsets.symmetric(
          horizontal: kAgentsPagePadding,
          vertical: 10,
        ),
        child: Row(
          children: [
            Icon(Icons.shield_outlined, size: 18, color: p.warning),
            const SizedBox(width: 10),
            Expanded(
              child: Text(
                question
                    ? 'Waiting for your answer'
                    : 'Waiting for your approval',
                style: TextStyle(
                  fontSize: 14,
                  fontWeight: FontWeight.w600,
                  color: p.warning,
                ),
              ),
            ),
            Text(
              'Review',
              style: TextStyle(
                fontSize: 13,
                fontWeight: FontWeight.w700,
                color: p.warning,
              ),
            ),
          ],
        ),
      ),
    ),
  );

  Widget _streamErrorBanner(AgentsPalette p) => Material(
    color: p.dangerBg,
    child: Padding(
      padding: const EdgeInsets.fromLTRB(kAgentsPagePadding, 4, 8, 4),
      child: Row(
        children: [
          Icon(Icons.cloud_off_outlined, size: 18, color: p.danger),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
              'Connection lost: ${agentsErrorText(_streamError!)}',
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 13, color: p.danger),
            ),
          ),
          TextButton(
            key: const ValueKey('agents-thread-reconnect'),
            onPressed: () => setState(_subscribe),
            child: const Text('Retry'),
          ),
        ],
      ),
    ),
  );

  Widget _timeline(AgentsPalette p, AgentThreadState? s) {
    if (s == null) {
      if (_streamError != null) {
        return Center(
          child: Text(
            'This thread could not be loaded.',
            style: TextStyle(color: p.muted),
          ),
        );
      }
      return const Center(child: CircularProgressIndicator());
    }
    final items = s.items;
    final hasEarlier = s.earlierCount > 0;
    return Stack(
      children: [
        NotificationListener<ScrollNotification>(
          onNotification: _onScroll,
          child: NotificationListener<ScrollMetricsNotification>(
            onNotification: (n) {
              if (n.depth == 0 && _follow && !_loadingEarlier) _scrollToEnd();
              return false;
            },
            child: ListView.separated(
              key: const ValueKey('agents-timeline'),
              controller: _scroll,
              padding: const EdgeInsets.fromLTRB(
                kAgentsPagePadding - 4,
                16,
                kAgentsPagePadding - 4,
                24,
              ),
              itemCount:
                  (items.isEmpty ? 1 : items.length) + (hasEarlier ? 1 : 0),
              separatorBuilder: (_, i) => SizedBox(
                height: hasEarlier
                    ? (i == 0 ? 8 : _gapAfter(items, i - 1))
                    : _gapAfter(items, i),
              ),
              itemBuilder: (context, row) {
                if (hasEarlier && row == 0) {
                  return Center(
                    child: TextButton.icon(
                      key: const ValueKey('agents-load-earlier'),
                      onPressed: _loadingEarlier ? null : _loadEarlier,
                      icon: _loadingEarlier
                          ? const SizedBox(
                              width: 16,
                              height: 16,
                              child: CircularProgressIndicator(strokeWidth: 2),
                            )
                          : const Icon(Icons.history, size: 18),
                      label: Text(
                        'Load earlier messages (${s.earlierCount} more)',
                      ),
                    ),
                  );
                }
                final i = row - (hasEarlier ? 1 : 0);
                if (items.isEmpty) {
                  return Padding(
                    padding: const EdgeInsets.only(top: 48),
                    child: Text(
                      'No messages yet.',
                      textAlign: TextAlign.center,
                      style: TextStyle(color: p.muted),
                    ),
                  );
                }
                final item = items[i];
                return AgentTimelineEntry(
                  key: ValueKey('agents-item-${item.id}'),
                  item: item,
                  onRespond: _respond,
                  onAnswer: _answer,
                  onDismiss: _dismissQuestion,
                  approvalKey: item is AgentApprovalRequest
                      ? _approvalKeys.putIfAbsent(item.requestId, GlobalKey.new)
                      : item is AgentUserInputRequest
                      ? _approvalKeys.putIfAbsent(item.requestId, GlobalKey.new)
                      : null,
                );
              },
            ),
          ),
        ),
        if (!_follow)
          Positioned(
            right: 16,
            bottom: 12,
            child: FloatingActionButton.small(
              key: const ValueKey('agents-jump-latest'),
              heroTag: null,
              tooltip: 'Jump to latest',
              onPressed: () {
                setState(() => _follow = true);
                _scrollToEnd(animate: true);
              },
              child: const Icon(Icons.arrow_downward),
            ),
          ),
      ],
    );
  }

  /// Work rows sit close together; messages and cards get more room (T3 feed rhythm).
  double _gapAfter(List<AgentItem> items, int i) {
    if (i + 1 >= items.length) return 0;
    bool compact(AgentItem x) => x is AgentToolCall || x is AgentReasoning;
    return compact(items[i]) && compact(items[i + 1]) ? 2 : 14;
  }

  Widget _workingRow(AgentsPalette p, AgentThreadSummary summary) {
    final since = _runningSince;
    return Padding(
      key: const ValueKey('agents-working-indicator'),
      padding: const EdgeInsets.fromLTRB(
        kAgentsPagePadding,
        6,
        kAgentsPagePadding,
        0,
      ),
      child: Row(
        children: [
          ProviderMark(providerId: summary.providerId, size: 16, running: true),
          const SizedBox(width: 8),
          Text(
            'Working',
            style: TextStyle(
              fontSize: 13,
              fontWeight: FontWeight.w600,
              color: providerColor(summary.providerId, dark: p.dark),
            ),
          ),
          if (since != null) ...[
            const SizedBox(width: 6),
            Text(
              agentsElapsed(DateTime.now().difference(since)),
              style: TextStyle(
                fontSize: 12,
                color: p.muted,
                fontFeatures: const [FontFeature.tabularFigures()],
              ),
            ),
          ],
        ],
      ),
    );
  }

  Widget _composerBar(AgentsPalette p, bool running) {
    final hasText = _composer.text.trim().isNotEmpty;
    return SafeArea(
      top: false,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(12, 6, 12, 10),
        child: Container(
          decoration: BoxDecoration(
            color: p.groupedCard,
            borderRadius: BorderRadius.circular(27),
            border: Border.all(color: p.border),
          ),
          padding: const EdgeInsets.fromLTRB(16, 4, 6, 4),
          child: Row(
            crossAxisAlignment: CrossAxisAlignment.end,
            children: [
              Expanded(
                child: TextField(
                  key: const ValueKey('agents-composer-field'),
                  controller: _composer,
                  focusNode: _composerFocus,
                  minLines: 1,
                  maxLines: 6,
                  keyboardType: TextInputType.multiline,
                  textCapitalization: TextCapitalization.sentences,
                  style: TextStyle(fontSize: 15, color: p.foreground),
                  decoration: InputDecoration(
                    hintText: running ? 'Steer or queue a message…' : 'Reply…',
                    border: InputBorder.none,
                    isDense: true,
                    contentPadding: const EdgeInsets.symmetric(vertical: 12),
                  ),
                ),
              ),
              if (running) ...[
                const SizedBox(width: 4),
                _roundButton(
                  key: const ValueKey('agents-composer-interrupt'),
                  tooltip: 'Stop',
                  icon: Icons.stop_rounded,
                  background: p.foreground,
                  foreground: p.screen,
                  onPressed: _interrupting || _streamError != null
                      ? null
                      : _interrupt,
                ),
              ],
              if (!running || hasText) ...[
                const SizedBox(width: 4),
                _roundButton(
                  key: const ValueKey('agents-composer-send'),
                  tooltip: 'Send',
                  icon: Icons.arrow_upward_rounded,
                  background: hasText ? p.primary : p.subtle,
                  foreground: hasText ? p.onPrimary : p.muted,
                  onPressed: hasText && _canSend ? _send : null,
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _roundButton({
    required Key key,
    required String tooltip,
    required IconData icon,
    required Color background,
    required Color foreground,
    required VoidCallback? onPressed,
  }) => Padding(
    padding: const EdgeInsets.only(bottom: 4),
    child: Tooltip(
      message: tooltip,
      child: Material(
        color: onPressed == null
            ? background.withValues(alpha: 0.5)
            : background,
        shape: const CircleBorder(),
        child: InkWell(
          key: key,
          customBorder: const CircleBorder(),
          onTap: onPressed,
          child: SizedBox.square(
            dimension: 36,
            child: Icon(icon, size: 20, color: foreground),
          ),
        ),
      ),
    ),
  );
}
