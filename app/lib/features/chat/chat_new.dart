/// Starting a chat: the new-chat sheet (device, agent, folder, permissions, first message), the folder picker and the history of each agent's saved sessions to resume.
library;

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';
import 'chat_client.dart';
import 'provider_mark.dart';

/// What a sheet asks the chats pane to open: a chat on [host].
class OpenChat {
  const OpenChat(this.host, this.info);
  final String? host;
  final Map<String, dynamic> info;
}

/// New chat: pick the device, the agent, the folder and the permissions, then write the first message.
class NewChatSheet extends StatefulWidget {
  const NewChatSheet({
    super.key,
    required this.client,
    required this.hosts,
    required this.host,
    this.cwd,
    this.provider,
  });

  final ChatClient client;
  final List<ChatHost> hosts;
  final ChatHost host;
  final String? cwd;
  final String? provider;

  @override
  State<NewChatSheet> createState() => _NewChatSheetState();
}

class _NewChatSheetState extends State<NewChatSheet> {
  late ChatHost host = widget.host;
  Map<String, dynamic>? overview;
  String? provider;
  String? cwd;
  bool yolo = false;
  bool busy = false;
  String? error;
  final prompt = TextEditingController();

  @override
  void initState() {
    super.initState();
    provider = widget.provider;
    cwd = widget.cwd;
    unawaited(_load());
  }

  @override
  void dispose() {
    prompt.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    setState(() {
      overview = null;
      error = null;
    });
    try {
      final o = await widget.client.overview(host.id);
      if (!mounted) return;
      final available = _providers(o).where((p) => p['available'] == true);
      setState(() {
        overview = o;
        if (!available.any((p) => p['id'] == provider)) {
          provider = available.isEmpty ? null : '${available.first['id']}';
        }
        final recent = [
          for (final r in (o['recent'] as List?) ?? const []) '$r',
        ];
        cwd ??= recent.isNotEmpty ? recent.first : '${o['home'] ?? ''}';
      });
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  static List<Map> _providers(Map o) => [
    for (final p in (o['providers'] as List?) ?? const [])
      if (p is Map) p,
  ];

  Future<void> _start() async {
    if (provider == null || (cwd ?? '').isEmpty || busy) return;
    final p = _providers(overview!).firstWhere((p) => p['id'] == provider);
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final info = await widget.client.create(host.id, {
        'provider': provider,
        'cwd': cwd,
        if (yolo)
          'mode': '${p['yolo'] ?? ''}'.isNotEmpty ? p['yolo'] : 'covey-yolo',
        if (prompt.text.trim().isNotEmpty) 'prompt': prompt.text.trim(),
      });
      if (mounted) Navigator.pop(context, OpenChat(host.id, info));
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  Future<void> _pickFolder() async {
    final picked = await showModalBottomSheet<String>(
      context: context,
      isScrollControlled: true,
      showDragHandle: true,
      builder: (_) => FolderPicker(
        client: widget.client,
        host: host.id,
        start: cwd,
        recent: [
          for (final r in (overview?['recent'] as List?) ?? const []) '$r',
        ],
      ),
    );
    if (picked != null) setState(() => cwd = picked);
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final o = overview;
    final providers = o == null ? const <Map>[] : _providers(o);
    final dark = Theme.of(context).brightness == Brightness.dark;
    return Padding(
      padding: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(20, 0, 20, 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text('New chat', style: Theme.of(context).textTheme.titleLarge),
              if (widget.hosts.length > 1) ...[
                const SizedBox(height: 14),
                _label(p, 'Device'),
                Wrap(
                  spacing: 6,
                  runSpacing: 6,
                  children: [
                    for (final h in widget.hosts)
                      ChoiceChip(
                        label: Text(h.name),
                        selected: h == host,
                        onSelected: (_) {
                          if (h == host) return;
                          setState(() {
                            host = h;
                            cwd = null;
                          });
                          unawaited(_load());
                        },
                      ),
                  ],
                ),
              ],
              const SizedBox(height: 14),
              _label(p, 'Agent'),
              if (o == null && error == null)
                const Padding(
                  padding: EdgeInsets.all(12),
                  child: Center(
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                )
              else
                Wrap(
                  spacing: 6,
                  runSpacing: 6,
                  children: [
                    for (final pr in providers)
                      ChoiceChip(
                        key: ValueKey('new-chat-agent-${pr['id']}'),
                        avatar: ProviderMark(
                          providerId: '${pr['id']}',
                          size: 16,
                        ),
                        label: Text(
                          pr['available'] == true
                              ? '${pr['name']}'
                              : '${pr['name']} (not installed)',
                        ),
                        selected: pr['id'] == provider,
                        selectedColor: providerColor(
                          '${pr['id']}',
                          dark: dark,
                        ).withValues(alpha: 0.18),
                        onSelected: pr['available'] == true
                            ? (_) => setState(() => provider = '${pr['id']}')
                            : null,
                      ),
                  ],
                ),
              const SizedBox(height: 14),
              _label(p, 'Folder'),
              Material(
                color: p.subtle.withValues(alpha: 0.6),
                borderRadius: BorderRadius.circular(14),
                child: ListTile(
                  key: const ValueKey('new-chat-folder'),
                  dense: true,
                  leading: const Icon(Icons.folder_outlined),
                  title: Text(
                    (cwd ?? '').isEmpty ? 'Choose a folder' : cwd!,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                  ),
                  trailing: const Icon(Icons.chevron_right),
                  shape: RoundedRectangleBorder(
                    borderRadius: BorderRadius.circular(14),
                  ),
                  onTap: o == null ? null : _pickFolder,
                ),
              ),
              const SizedBox(height: 8),
              SwitchListTile(
                contentPadding: EdgeInsets.zero,
                value: yolo,
                onChanged: (v) => setState(() => yolo = v),
                secondary: Icon(Icons.bolt, color: yolo ? p.danger : p.muted),
                title: const Text('YOLO'),
                subtitle: const Text(
                  'Approve every command and edit without asking. You can change it later in the chat.',
                ),
              ),
              const SizedBox(height: 6),
              TextField(
                key: const ValueKey('new-chat-prompt'),
                controller: prompt,
                minLines: 2,
                maxLines: 8,
                decoration: InputDecoration(
                  hintText: 'What should the agent do? (optional)',
                  border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(14),
                  ),
                ),
              ),
              if (error != null)
                Padding(
                  padding: const EdgeInsets.only(top: 10),
                  child: Text(error!, style: TextStyle(color: p.danger)),
                ),
              const SizedBox(height: 14),
              FilledButton.icon(
                key: const ValueKey('new-chat-start'),
                onPressed: provider == null || (cwd ?? '').isEmpty || busy
                    ? null
                    : _start,
                icon: busy
                    ? const SizedBox.square(
                        dimension: 16,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.arrow_upward),
                label: const Text('Start'),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

Widget _label(AgentsPalette p, String text) => Padding(
  padding: const EdgeInsets.only(bottom: 6),
  child: Text(
    text,
    style: TextStyle(fontSize: 12, fontWeight: FontWeight.w600, color: p.muted),
  ),
);

/// Browses a device's folders; recent chat folders come first.
class FolderPicker extends StatefulWidget {
  const FolderPicker({
    super.key,
    required this.client,
    required this.host,
    this.start,
    this.recent = const [],
  });

  final ChatClient client;
  final String? host;
  final String? start;
  final List<String> recent;

  @override
  State<FolderPicker> createState() => _FolderPickerState();
}

class _FolderPickerState extends State<FolderPicker> {
  Map<String, dynamic>? dir;
  String? error;
  bool moved = false; // recent folders show until the owner browses

  @override
  void initState() {
    super.initState();
    unawaited(_open(widget.start));
  }

  Future<void> _open(String? path) async {
    try {
      final d = await widget.client.dirs(widget.host, path);
      if (!mounted) return;
      setState(() {
        dir = d;
        error = null;
      });
    } catch (e) {
      if (!mounted) return;
      if (path != null && dir == null) return _open(null);
      setState(() => error = agentsErrorText(e));
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final d = dir;
    final path = '${d?['path'] ?? ''}';
    final dirs = [for (final s in (d?['dirs'] as List?) ?? const []) '$s'];
    return SafeArea(
      child: SizedBox(
        height: MediaQuery.sizeOf(context).height * 0.75,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(8, 0, 12, 4),
              child: Row(
                children: [
                  IconButton(
                    tooltip: 'Up',
                    icon: const Icon(Icons.arrow_upward),
                    onPressed: d == null || d['parent'] == path
                        ? null
                        : () {
                            moved = true;
                            unawaited(_open('${d['parent']}'));
                          },
                  ),
                  Expanded(
                    child: Text(
                      path,
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                        fontFamily: kAgentsMono,
                        fontSize: 13,
                      ),
                    ),
                  ),
                  if (d?['git'] == true)
                    Padding(
                      padding: const EdgeInsets.only(left: 6),
                      child: AgentsPill(label: 'git', color: p.success),
                    ),
                ],
              ),
            ),
            if (error != null)
              Padding(
                padding: const EdgeInsets.all(12),
                child: Text(error!, style: TextStyle(color: p.danger)),
              ),
            Expanded(
              child: d == null && error == null
                  ? const Center(
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : ListView(
                      children: [
                        if (!moved && widget.recent.isNotEmpty) ...[
                          const AgentsSectionHeader(label: 'Recent'),
                          for (final r in widget.recent)
                            ListTile(
                              dense: true,
                              leading: const Icon(Icons.history),
                              title: Text(
                                r,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                              ),
                              onTap: () => Navigator.pop(context, r),
                            ),
                          const AgentsSectionHeader(label: 'Folders'),
                        ],
                        for (final name in dirs)
                          ListTile(
                            dense: true,
                            leading: const Icon(Icons.folder_outlined),
                            title: Text(name),
                            onTap: () {
                              moved = true;
                              unawaited(
                                _open(
                                  path.endsWith('/')
                                      ? '$path$name'
                                      : '$path/$name',
                                ),
                              );
                            },
                          ),
                        if (dirs.isEmpty && d != null)
                          Padding(
                            padding: const EdgeInsets.all(20),
                            child: Text(
                              'No folders here',
                              style: TextStyle(color: p.muted),
                            ),
                          ),
                      ],
                    ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
              child: FilledButton(
                key: const ValueKey('folder-use'),
                onPressed: d == null
                    ? null
                    : () => Navigator.pop(context, path),
                child: Text(
                  'Use ${path.split('/').where((s) => s.isNotEmpty).lastOrNull ?? path}',
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Every agent's saved sessions on a device, including ones started in a terminal; picking one resumes it as a Covey chat.
class HistorySheet extends StatefulWidget {
  const HistorySheet({
    super.key,
    required this.client,
    required this.hosts,
    required this.host,
  });

  final ChatClient client;
  final List<ChatHost> hosts;
  final ChatHost host;

  @override
  State<HistorySheet> createState() => _HistorySheetState();
}

class _HistorySheetState extends State<HistorySheet> {
  late ChatHost host = widget.host;
  List<Map<String, dynamic>>? entries;
  Map errors = const {};
  String? error;
  String? provider;
  String query = '';
  String? opening;

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load({bool refresh = false}) async {
    setState(() {
      error = null;
      if (!refresh) entries = null;
    });
    try {
      final r = await widget.client.history(host.id, refresh: refresh);
      if (!mounted) return;
      setState(() {
        entries =
            [
              for (final e in (r['entries'] as List?) ?? const [])
                if (e is Map) Map<String, dynamic>.from(e),
            ]..sort(
              (a, b) => ((b['updated'] as num?) ?? 0).compareTo(
                (a['updated'] as num?) ?? 0,
              ),
            );
        errors = r['errors'] is Map ? r['errors'] as Map : const {};
      });
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _resume(Map<String, dynamic> e) async {
    final chat = '${e['chat'] ?? ''}';
    if (chat.isNotEmpty) {
      Navigator.pop(
        context,
        OpenChat(host.id, {
          'id': chat,
          'provider': e['provider'],
          'title': e['title'],
        }),
      );
      return;
    }
    setState(() => opening = '${e['native_id']}');
    try {
      final info = await widget.client.create(host.id, {
        'provider': e['provider'],
        'cwd': '${e['cwd'] ?? ''}',
        'resume': e['native_id'],
        'title': e['title'],
      });
      if (mounted) Navigator.pop(context, OpenChat(host.id, info));
    } catch (err) {
      if (mounted) setState(() => error = agentsErrorText(err));
    } finally {
      if (mounted) setState(() => opening = null);
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final all = entries;
    final providers = <String>{
      for (final e in all ?? const <Map>[]) '${e['provider']}',
    };
    final q = query.toLowerCase();
    final shown = [
      for (final e in all ?? const <Map<String, dynamic>>[])
        if ((provider == null || e['provider'] == provider) &&
            (q.isEmpty ||
                '${e['title']}'.toLowerCase().contains(q) ||
                '${e['cwd']}'.toLowerCase().contains(q)))
          e,
    ];
    final now = DateTime.now();
    return SafeArea(
      child: SizedBox(
        height: MediaQuery.sizeOf(context).height * 0.85,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 8, 4),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      'Resume a session',
                      style: Theme.of(context).textTheme.titleLarge,
                    ),
                  ),
                  IconButton(
                    tooltip: 'Refresh',
                    icon: const Icon(Icons.refresh),
                    onPressed: () => unawaited(_load(refresh: true)),
                  ),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
              child: Text(
                'Sessions saved by each agent on ${host.id == null ? 'this device' : host.name}, including those started in a terminal.',
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ),
            if (widget.hosts.length > 1)
              SizedBox(
                height: 44,
                child: ListView(
                  scrollDirection: Axis.horizontal,
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  children: [
                    for (final h in widget.hosts)
                      Padding(
                        padding: const EdgeInsets.only(right: 6),
                        child: ChoiceChip(
                          label: Text(h.name),
                          selected: h == host,
                          onSelected: (_) {
                            if (h == host) return;
                            setState(() => host = h);
                            unawaited(_load());
                          },
                        ),
                      ),
                  ],
                ),
              ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
              child: TextField(
                decoration: InputDecoration(
                  isDense: true,
                  prefixIcon: const Icon(Icons.search),
                  hintText: 'Search titles and folders',
                  border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(14),
                  ),
                ),
                onChanged: (v) => setState(() => query = v),
              ),
            ),
            if (providers.length > 1)
              SizedBox(
                height: 44,
                child: ListView(
                  scrollDirection: Axis.horizontal,
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  children: [
                    Padding(
                      padding: const EdgeInsets.only(right: 6),
                      child: ChoiceChip(
                        label: const Text('All'),
                        selected: provider == null,
                        onSelected: (_) => setState(() => provider = null),
                      ),
                    ),
                    for (final id in providers)
                      Padding(
                        padding: const EdgeInsets.only(right: 6),
                        child: ChoiceChip(
                          avatar: ProviderMark(providerId: id, size: 16),
                          label: Text(providerFallbackLabel(id)),
                          selected: provider == id,
                          onSelected: (_) => setState(() => provider = id),
                        ),
                      ),
                  ],
                ),
              ),
            if (error != null)
              Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 20,
                  vertical: 6,
                ),
                child: Text(error!, style: TextStyle(color: p.danger)),
              ),
            for (final e in errors.entries)
              Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 20,
                  vertical: 2,
                ),
                child: Text(
                  '${providerFallbackLabel('${e.key}')}: ${e.value}',
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: p.warning),
                ),
              ),
            Expanded(
              child: all == null
                  ? (error == null
                        ? const Center(
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : const SizedBox())
                  : shown.isEmpty
                  ? Center(
                      child: Text(
                        'No saved sessions',
                        style: TextStyle(color: p.muted),
                      ),
                    )
                  : ListView.builder(
                      itemCount: shown.length,
                      itemBuilder: (context, i) {
                        final e = shown[i];
                        final updated = (e['updated'] as num?)?.toInt() ?? 0;
                        return ListTile(
                          leading: ProviderMark(
                            providerId: '${e['provider']}',
                            size: 22,
                          ),
                          title: Text(
                            '${e['title'] ?? ''}'.isEmpty
                                ? 'Untitled session'
                                : '${e['title']}',
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          subtitle: Text(
                            [
                              if ('${e['cwd'] ?? ''}'.isNotEmpty) '${e['cwd']}',
                              if (updated > 0)
                                agentsRelativeTime(
                                  DateTime.fromMillisecondsSinceEpoch(updated),
                                  now,
                                ),
                            ].join(' · '),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          trailing: opening == '${e['native_id']}'
                              ? const SizedBox.square(
                                  dimension: 18,
                                  child: CircularProgressIndicator(
                                    strokeWidth: 2,
                                  ),
                                )
                              : '${e['chat'] ?? ''}'.isNotEmpty
                              ? AgentsPill(label: 'open', color: p.primary)
                              : null,
                          onTap: opening != null
                              ? null
                              : () => unawaited(_resume(e)),
                        );
                      },
                    ),
            ),
          ],
        ),
      ),
    );
  }
}
