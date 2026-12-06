// "Manage agents" for one host: agents on/off for that device, and a switch per provider.
// Switching on a provider that is not installed makes the host install it (Covey's Termux and
// npm prefix on the phone, Covey's npm prefix on computers); progress is polled while it runs.

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../agents_backend.dart';
import 'agents_style.dart';
import 'provider_mark.dart';

/// Returns true when anything changed (the caller reloads providers).
Future<bool> showManageAgentsSheet(
  BuildContext context, {
  required AgentSetupApi api,
  required String hostName,
  Future<void> Function()? prepareTerminal,
  AgentsSharing? sharing,
  Duration pollInterval = const Duration(milliseconds: 1500),
}) async =>
    await showModalBottomSheet<bool>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      useSafeArea: true,
      builder: (_) => ManageAgentsSheet(
        api: api,
        hostName: hostName,
        prepareTerminal: prepareTerminal,
        sharing: sharing,
        pollInterval: pollInterval,
      ),
    ) ??
    false;

class ManageAgentsSheet extends StatefulWidget {
  const ManageAgentsSheet({
    super.key,
    required this.api,
    required this.hostName,
    this.prepareTerminal,
    this.sharing,
    this.pollInterval = const Duration(milliseconds: 1500),
  });

  /// Set only on this device: lets the user allow paired devices to use these agents.
  final AgentsSharing? sharing;

  final AgentSetupApi api;
  final String hostName;

  /// Sets up Covey's terminal on this device (Android); null for other hosts.
  final Future<void> Function()? prepareTerminal;
  final Duration pollInterval;

  @override
  State<ManageAgentsSheet> createState() => _ManageAgentsSheetState();
}

class _ManageAgentsSheetState extends State<ManageAgentsSheet> {
  // What each host connection last reported, shown while it is read again.
  static final _knownSetup = Expando<AgentSetup>();
  static final _knownSharing = Expando<bool>();
  late AgentSetup? _setup = _knownSetup[widget.api];
  Object? _error;
  bool _busy = false;
  String? _preparing;
  bool _changed = false;
  late bool? _shared = switch (widget.sharing) {
    final api? => _knownSharing[api],
    null => null,
  };
  final _expandedLogs = <String>{};
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    _load();
    unawaited(_loadSharing());
  }

  Future<void> _loadSharing() async {
    final api = widget.sharing;
    if (api == null) return;
    try {
      final on = await api.sharing();
      _knownSharing[api] = on;
      if (mounted) setState(() => _shared = on);
    } catch (_) {}
  }

  Future<void> _toggleSharing(bool on) async {
    final api = widget.sharing;
    if (api == null || _busy) return;
    setState(() {
      _busy = true;
      _shared = on;
    });
    try {
      // A phone prepares Covey's Termux first; a computer needs nothing from the app. The host
      // then installs what its platform needs by itself.
      if (on) await _ensureTerminal();
      await api.setSharing(on);
      _changed = true;
      // Turning it on switches this device's own agent host on; read the result back.
      if (on) await _load();
    } catch (e) {
      if (mounted) {
        setState(() => _shared = !on);
        ScaffoldMessenger.maybeOf(context)?.showSnackBar(
          SnackBar(
            content: Text('Could not change sharing: ${agentsErrorText(e)}'),
          ),
        );
      }
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  void dispose() {
    _poll?.cancel();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      _apply(await widget.api.setup());
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  void _apply(AgentSetup s) {
    _knownSetup[widget.api] = s;
    if (!mounted) return;
    setState(() {
      _setup = s;
      _error = null;
    });
    _poll?.cancel();
    if (s.installing) {
      _poll = Timer(widget.pollInterval, () {
        _changed = true;
        _load();
      });
    }
  }

  Future<void> _run(Future<AgentSetup> Function() action) async {
    setState(() => _busy = true);
    try {
      _changed = true;
      _apply(await action());
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)
            ?.showSnackBar(SnackBar(content: Text(agentsErrorText(e))));
      }
      await _load();
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _ensureTerminal() async {
    final s = _setup;
    if (s == null || s.terminalReady || widget.prepareTerminal == null) return;
    setState(() => _preparing = 'Setting up Covey’s terminal (Termux)…');
    try {
      await widget.prepareTerminal!();
    } finally {
      if (mounted) setState(() => _preparing = null);
    }
  }

  Future<void> _toggleProvider(AgentProviderSetup pr, bool on) =>
      _run(() async {
        if (on && !pr.installed) await _ensureTerminal();
        return widget.api.updateSetup(providers: {pr.id: on});
      });

  Future<void> _toggleAgents(bool on) =>
      _run(() => widget.api.updateSetup(enabled: on));

  Future<void> _setLaunch(AgentProviderSetup pr, String command) =>
      _run(() => widget.api.updateSetup(launch: {pr.id: command.trim()}));

  Future<void> _editLaunch(AgentProviderSetup pr) async {
    final controller = TextEditingController(
      text: pr.launchCommand ?? pr.launchSuggestion ?? '',
    );
    final tool = pr.launchTool ?? pr.id;
    final result = await showDialog<String>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('Run $tool through'),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              'For a proxy, gateway or login wrapper: ${pr.label} runs this '
              'command with its own arguments, as your terminal runs `$tool`. '
              'Leave it empty to run `$tool` directly.',
              style: const TextStyle(fontSize: 13, height: 1.4),
            ),
            const SizedBox(height: 12),
            TextField(
              key: ValueKey('agents-launch-field-${pr.id}'),
              controller: controller,
              autofocus: true,
              style: const TextStyle(fontFamily: 'monospace', fontSize: 13),
              decoration: InputDecoration(
                hintText: '$tool (default)',
                border: const OutlineInputBorder(),
              ),
            ),
          ],
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Cancel'),
          ),
          FilledButton(
            key: ValueKey('agents-launch-save-${pr.id}'),
            onPressed: () => Navigator.pop(context, controller.text),
            child: const Text('Save'),
          ),
        ],
      ),
    );
    controller.dispose();
    if (result != null && mounted) await _setLaunch(pr, result);
  }

  Widget _launchRow(AgentsPalette p, AgentProviderSetup pr) {
    final tool = pr.launchTool ?? pr.id;
    final command = pr.launchCommand;
    final suggestion = pr.launchSuggestion;
    final mono = TextStyle(
      fontFamily: 'monospace',
      fontSize: 12,
      color: p.foreground,
    );
    return Padding(
      key: ValueKey('agents-launch-${pr.id}'),
      padding: const EdgeInsets.only(left: 30, top: 6, right: 8),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Expanded(
                child: Text.rich(
                  TextSpan(
                    style: TextStyle(fontSize: 13, color: p.muted),
                    children: [
                      TextSpan(text: 'Runs $tool as '),
                      TextSpan(text: command ?? tool, style: mono),
                    ],
                  ),
                ),
              ),
              if (pr.launchEditable)
                TextButton(
                  key: ValueKey('agents-launch-edit-${pr.id}'),
                  onPressed: _busy ? null : () => _editLaunch(pr),
                  child: const Text('Change'),
                ),
            ],
          ),
          if (command == null && suggestion != null && pr.launchEditable)
            Container(
              key: ValueKey('agents-launch-suggestion-${pr.id}'),
              margin: const EdgeInsets.only(top: 4),
              padding: const EdgeInsets.fromLTRB(10, 8, 4, 8),
              decoration: BoxDecoration(
                color: p.subtle,
                borderRadius: BorderRadius.circular(8),
              ),
              child: Row(
                children: [
                  Expanded(
                    child: Text.rich(
                      TextSpan(
                        style: TextStyle(fontSize: 12, color: p.muted),
                        children: [
                          TextSpan(text: 'Your shell runs $tool through '),
                          TextSpan(text: suggestion, style: mono),
                          const TextSpan(
                            text: '. Use it if Covey says it is not signed in.',
                          ),
                        ],
                      ),
                    ),
                  ),
                  TextButton(
                    key: ValueKey('agents-launch-use-${pr.id}'),
                    onPressed: _busy ? null : () => _setLaunch(pr, suggestion),
                    child: const Text('Use'),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }

  Future<void> _retry(AgentProviderSetup pr) => _run(() async {
    await _ensureTerminal();
    return widget.api.install(pr.id);
  });

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final s = _setup;
    return PopScope(
      canPop: false,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop) Navigator.of(context).pop(_changed);
      },
      child: Padding(
        padding: const EdgeInsets.fromLTRB(20, 0, 20, 20),
        child: ConstrainedBox(
          constraints: BoxConstraints(
            maxHeight: MediaQuery.sizeOf(context).height * 0.85,
          ),
          child: ListView(
            key: const ValueKey('agents-manage-sheet'),
            shrinkWrap: true,
            children: [
              Text(
                'Agents on ${widget.hostName}',
                style: const TextStyle(
                  fontSize: 20,
                  fontWeight: FontWeight.w600,
                ),
              ),
              const SizedBox(height: 4),
              Text(
                'Switch an agent on to install it and set it up on this device. '
                'Sign in to it once in a terminal.',
                style: TextStyle(fontSize: 13, color: p.muted, height: 1.4),
              ),
              const SizedBox(height: 12),
              if (_error != null && s == null)
                Text(
                  'Could not load: ${agentsErrorText(_error!)}',
                  key: const ValueKey('agents-manage-error'),
                  style: TextStyle(color: p.danger),
                )
              else if (s == null)
                const SizedBox(height: 72)
              else ...[
                if (widget.sharing != null && _shared != null) ...[
                  AgentsCard(
                    padding: EdgeInsets.zero,
                    child: Material(
                      type: MaterialType.transparency,
                      child: SwitchListTile(
                        key: const ValueKey('agents-share-switch'),
                        title: const Text('Share with paired devices'),
                        subtitle: const Text(
                          'Paired devices can start and watch '
                          'agents here. This device sets itself up; nobody else has to run '
                          'a command on it.',
                        ),
                        value: _shared!,
                        onChanged: _busy ? null : _toggleSharing,
                      ),
                    ),
                  ),
                  const SizedBox(height: 8),
                ],
                AgentsCard(
                  padding: EdgeInsets.zero,
                  child: Material(
                    type: MaterialType.transparency,
                    child: SwitchListTile(
                      key: const ValueKey('agents-setup-enabled'),
                      title: const Text('Agents on this device'),
                      subtitle: Text(
                        s.enabled
                            ? 'Threads can run here.'
                            : 'Off: no agent runs on ${widget.hostName}.',
                      ),
                      value: s.enabled,
                      onChanged: _busy ? null : _toggleAgents,
                    ),
                  ),
                ),
                if (_preparing != null)
                  Padding(
                    padding: const EdgeInsets.only(top: 12),
                    child: Row(
                      key: const ValueKey('agents-setup-preparing'),
                      children: [
                        const SizedBox(
                          width: 16,
                          height: 16,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        ),
                        const SizedBox(width: 10),
                        Expanded(child: Text(_preparing!)),
                      ],
                    ),
                  ),
                const SizedBox(height: 12),
                AgentsCard(
                  padding: EdgeInsets.zero,
                  child: Column(
                    children: [
                      for (var i = 0; i < s.providers.length; i++)
                        Container(
                          decoration: i == 0
                              ? null
                              : BoxDecoration(
                                  border: Border(
                                    top: BorderSide(color: p.border),
                                  ),
                                ),
                          child: _providerRow(p, s, s.providers[i]),
                        ),
                    ],
                  ),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _providerRow(AgentsPalette p, AgentSetup s, AgentProviderSetup pr) {
    final job = pr.job;
    final installing = job?.active ?? false;
    final String status;
    Color statusColor = p.muted;
    if (installing) {
      status = job!.state == 'queued'
          ? 'Waiting for another install…'
          : 'Installing… ${job.step ?? ''}'.trim();
    } else if (pr.installed) {
      status = pr.enabled ? 'Installed · on' : 'Installed · off';
    } else if (job?.failed ?? false) {
      status = job!.error ?? 'Install failed';
      statusColor = p.danger;
    } else if (!pr.installable) {
      status = pr.note ?? 'Not available on this device';
    } else {
      status = pr.note != null && pr.note!.isNotEmpty
          ? 'Not installed · ${pr.note}'
          : 'Not installed · switch on to install';
    }
    final canSwitch =
        !_busy &&
        _preparing == null &&
        s.enabled &&
        !installing &&
        (pr.installed || pr.installable);
    final logOpen = _expandedLogs.contains(pr.id);
    return Padding(
      key: ValueKey('agents-setup-row-${pr.id}'),
      padding: const EdgeInsets.fromLTRB(16, 10, 8, 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              ProviderMark(providerId: pr.id, size: 18, running: installing),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      pr.label,
                      style: const TextStyle(
                        fontSize: 16,
                        fontWeight: FontWeight.w500,
                      ),
                    ),
                    const SizedBox(height: 2),
                    Text(
                      status,
                      key: ValueKey('agents-setup-status-${pr.id}'),
                      style: TextStyle(fontSize: 13, color: statusColor),
                    ),
                  ],
                ),
              ),
              if (installing)
                const Padding(
                  padding: EdgeInsets.symmetric(horizontal: 14),
                  child: SizedBox(
                    width: 18,
                    height: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                )
              else
                Switch(
                  key: ValueKey('agents-setup-provider-${pr.id}'),
                  value: pr.enabled && (pr.installed || installing),
                  onChanged: canSwitch ? (v) => _toggleProvider(pr, v) : null,
                ),
            ],
          ),
          if (pr.launchTool != null && pr.installed) _launchRow(p, pr),
          if ((job?.failed ?? false) && !pr.installed)
            Padding(
              padding: const EdgeInsets.only(left: 30, top: 4),
              child: Wrap(
                spacing: 8,
                children: [
                  TextButton(
                    key: ValueKey('agents-setup-retry-${pr.id}'),
                    onPressed: canSwitch ? () => _retry(pr) : null,
                    child: const Text('Retry'),
                  ),
                  if ((job!.log ?? '').isNotEmpty)
                    TextButton(
                      key: ValueKey('agents-setup-log-${pr.id}'),
                      onPressed: () => setState(
                        () => logOpen
                            ? _expandedLogs.remove(pr.id)
                            : _expandedLogs.add(pr.id),
                      ),
                      child: Text(logOpen ? 'Hide log' : 'Show log'),
                    ),
                ],
              ),
            ),
          if (logOpen && (job?.log ?? '').isNotEmpty)
            Container(
              margin: const EdgeInsets.only(left: 30, top: 4, right: 8),
              padding: const EdgeInsets.all(10),
              decoration: BoxDecoration(
                color: p.codeBg,
                borderRadius: BorderRadius.circular(8),
              ),
              child: SelectableText(
                job!.log!,
                style: const TextStyle(fontFamily: 'monospace', fontSize: 12),
              ),
            ),
        ],
      ),
    );
  }
}
