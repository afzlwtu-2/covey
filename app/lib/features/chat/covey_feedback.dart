/// Displays the Covey development feedback agents recorded on this or a paired device.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';
import 'chat_limits_panel.dart' show HostChipStrip;

class CoveyFeedbackScreen extends StatefulWidget {
  const CoveyFeedbackScreen({
    super.key,
    required this.client,
    required this.hosts,
    required this.cache,
  });

  final ChatClient client;
  final List<ChatHost> hosts;
  final Map<String?, List<Map<String, dynamic>>> cache;

  @override
  State<CoveyFeedbackScreen> createState() => _CoveyFeedbackScreenState();
}

class _CoveyFeedbackScreenState extends State<CoveyFeedbackScreen> {
  String? _host;
  int _read = 0;
  bool _loading = false;
  bool _showProgress = false;
  String? _error;
  Timer? _loadingDelay;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  @override
  void dispose() {
    _loadingDelay?.cancel();
    super.dispose();
  }

  Future<void> _load() async {
    final host = _host;
    final read = ++_read;
    _loadingDelay?.cancel();
    setState(() {
      _loading = true;
      _showProgress = false;
      _error = null;
    });
    if (!widget.cache.containsKey(host)) {
      _loadingDelay = Timer(const Duration(milliseconds: 300), () {
        setState(() => _showProgress = true);
      });
    }
    try {
      final reports = await widget.client.feedback(host);
      if (!mounted || _read != read) return;
      setState(() => widget.cache[host] = reports);
    } catch (e) {
      if (!mounted || _read != read) return;
      setState(() {
        _error = e is ChatError && e.code == 'not_found'
            ? 'Feedback is unavailable on this version of Covey.'
            : agentsErrorText(e);
      });
    } finally {
      if (mounted && _read == read) {
        _loadingDelay?.cancel();
        setState(() {
          _loading = false;
          _showProgress = false;
        });
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final reports = widget.cache[_host] ?? const [];
    final error = _error;
    return Scaffold(
      appBar: AppBar(
        title: const Text('Covey feedback'),
        actions: [
          IconButton(
            tooltip: 'Refresh feedback',
            onPressed: _loading ? null : _load,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: Column(
        children: [
          if (widget.hosts.length > 1)
            HostChipStrip(
              hosts: widget.hosts,
              selectedHostId: _host,
              keyPrefix: 'feedback-host',
              horizontalPadding: 12,
              onSelect: (host) {
                if (_host == host.id) return;
                _host = host.id;
                unawaited(_load());
              },
            ),
          if (_showProgress) const LinearProgressIndicator(),
          if (error != null)
            Padding(padding: const EdgeInsets.all(16), child: Text(error)),
          if (reports.isEmpty && !_loading && error == null)
            const Padding(
              padding: EdgeInsets.all(24),
              child: Text('No feedback on this device yet.'),
            ),
          Expanded(
            child: ListView.builder(
              key: ValueKey(_host),
              itemCount: reports.length,
              itemBuilder: (context, index) {
                final report = reports[index];
                final created = (report['created'] as num?)?.toInt();
                final project = report['project'];
                final kind = switch (report['kind']) {
                  'bug' => 'Bug',
                  'workflow' => 'Workflow',
                  _ => 'Improvement',
                };
                final locale = MaterialLocalizations.of(context);
                return ExpansionTile(
                  key: ValueKey((_host, created, index)),
                  title: Text('${report['title']}'),
                  subtitle: Text(
                    [
                      kind,
                      if (project is String && project.isNotEmpty) project,
                      if (created != null)
                        locale.formatShortDate(
                          DateTime.fromMillisecondsSinceEpoch(created),
                        ),
                    ].join(' · '),
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                  ),
                  expandedCrossAxisAlignment: CrossAxisAlignment.stretch,
                  childrenPadding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
                  children: [SelectableText('${report['detail']}')],
                );
              },
            ),
          ),
        ],
      ),
    );
  }
}
