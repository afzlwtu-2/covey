// Shows the CPU, RAM and GPU use of the device an agent chat runs on inside the empty message box, refreshed at the interval chosen in Settings → Agent chats.
import 'dart:async';

import 'package:flutter/foundation.dart'
    show ValueListenable, visibleForTesting;
import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart';
import '../../core/debug_trace.dart';
import '../local_terminal.dart' show TerminalSystemStats;
import '../system_stats.dart' show SystemStatsMeters, systemStatsFromMap;
import 'chat_client.dart';

/// How often the empty message box reads the chat device's figures, in ms (0 = off). Saved
/// in the app settings (`chat_stats_interval_ms`).
final chatStatsIntervalMs = ValueNotifier<int>(2000);
bool _intervalLoaded = false;

/// The intervals Settings offers (0 = off).
const chatStatsIntervals = [0, 1000, 2000, 5000, 10000, 30000];

/// Applies the saved `chat_stats_interval_ms` value from an `appSettings` map (used at
/// startup so turned-off stats never flash or poll before Settings opens).
void applyChatStatsSettings(Map<String, dynamic> settings) {
  final raw = settings['chat_stats_interval_ms'];
  final v = int.tryParse('${raw ?? ''}');
  if (v != null && v >= 0) chatStatsIntervalMs.value = v;
  _intervalLoaded = true;
}

@visibleForTesting
void resetChatStatsIntervalForTest({int value = 2000}) {
  chatStatsIntervalMs.value = value;
  _intervalLoaded = false;
}

Future<void> loadChatStatsInterval(CoreBridge core) async {
  if (_intervalLoaded) return;
  try {
    applyChatStatsSettings(await core.appSettings());
  } catch (e) {
    DebugTrace.logError(
      'Settings',
      'Could not load chat stats interval',
      error: e,
    );
  }
}

Future<void> saveChatStatsInterval(CoreBridge? core, int ms) async {
  chatStatsIntervalMs.value = ms;
  _intervalLoaded = true;
  if (core == null) return;
  try {
    await core.appSettings(update: {'chat_stats_interval_ms': '$ms'});
  } catch (e) {
    DebugTrace.logError(
      'Settings',
      'Could not save chat stats interval',
      error: e,
    );
  }
}

/// "Off", "1 s", "2 s"…
String chatStatsIntervalLabel(int ms) => ms <= 0 ? 'Off' : '${ms ~/ 1000} s';

/// The last figures per chat device, so a reopened chat shows them at once.
final _lastStats = <String, (TerminalSystemStats, DateTime)>{};

/// Devices whose Covey has no `GET /v1/chat/system` (older releases): not asked again.
final _unsupported = <String>{};

/// The hint of the empty message box: [hint] on the left and, when the chat device reports
/// them, its CPU, RAM and GPU meters on the right. It reads them only while [input] is empty
/// and the app is in front; the box's own hint fade hides it as soon as text is typed.
class ChatDeviceStatsHint extends StatefulWidget {
  const ChatDeviceStatsHint({
    super.key,
    required this.client,
    required this.host,
    required this.input,
    required this.hint,
    required this.hintStyle,
    required this.foreground,
    required this.muted,
    required this.accent,
  });

  final ChatClient client;
  final String? host;
  final ValueListenable<TextEditingValue> input;
  final String hint;
  final TextStyle? hintStyle;
  final Color foreground;
  final Color muted;
  final Color accent;

  @override
  State<ChatDeviceStatsHint> createState() => _ChatDeviceStatsHintState();
}

class _ChatDeviceStatsHintState extends State<ChatDeviceStatsHint>
    with WidgetsBindingObserver {
  Timer? _timer;
  final _inFlight = <String>{};
  TerminalSystemStats? _stats;

  String get _key => '${identityHashCode(widget.client)}|${widget.host ?? ''}';

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    widget.input.addListener(_sync);
    chatStatsIntervalMs.addListener(_restart);
    ChatPresence.changes.addListener(_sync);
    _stats = _fresh(_lastStats[_key]);
    _sync();
  }

  @override
  void didUpdateWidget(ChatDeviceStatsHint old) {
    super.didUpdateWidget(old);
    if (old.input != widget.input) {
      old.input.removeListener(_sync);
      widget.input.addListener(_sync);
    }
    if (old.host != widget.host || old.client != widget.client) {
      _stats = _fresh(_lastStats[_key]);
      _restart();
    }
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    widget.input.removeListener(_sync);
    chatStatsIntervalMs.removeListener(_restart);
    ChatPresence.changes.removeListener(_sync);
    _timer?.cancel();
    super.dispose();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) => _sync();

  /// Figures older than a minute are not shown (the device may have gone).
  TerminalSystemStats? _fresh((TerminalSystemStats, DateTime)? last) =>
      last != null && DateTime.now().difference(last.$2).inSeconds < 60
      ? last.$1
      : null;

  bool get _wanted =>
      chatStatsIntervalMs.value > 0 &&
      widget.input.value.text.isEmpty &&
      !_unsupported.contains(_key) &&
      (widget.host == null || ChatPresence.active) &&
      (WidgetsBinding.instance.lifecycleState ?? AppLifecycleState.resumed) ==
          AppLifecycleState.resumed;

  void _restart() {
    _timer?.cancel();
    _timer = null;
    _sync();
    if (mounted) setState(() {});
  }

  void _sync() {
    if (!_wanted) {
      _timer?.cancel();
      _timer = null;
      return;
    }
    if (_timer != null) return;
    unawaited(_read());
    final ms = chatStatsIntervalMs.value.clamp(1000, 60000);
    _timer = Timer.periodic(Duration(milliseconds: ms), (_) => _read());
  }

  Future<void> _read() async {
    if (!mounted) return;
    final key = _key;
    if (!_inFlight.add(key)) return;
    try {
      final raw = await widget.client.request(
        'GET',
        widget.host,
        '/system',
        query: {'need': 'cpu,ram,gpu'},
        timeout: const Duration(seconds: 5),
      );
      if (raw is! Map) return;
      final s = systemStatsFromMap(raw);
      _lastStats[key] = (s, DateTime.now());
      if (mounted && key == _key) setState(() => _stats = s);
    } on ChatError catch (e) {
      if (e.code == 'not_found' || e.code == '404') _giveUp(key);
      _dropStale(key);
    } on FormatException {
      // An older Covey answers the unknown path with a plain-text 404.
      _giveUp(key);
      _dropStale(key);
    } catch (_) {
      _dropStale(key);
    } finally {
      _inFlight.remove(key);
    }
  }

  void _giveUp(String key) {
    _unsupported.add(key);
    if (!mounted || key != _key) return;
    _timer?.cancel();
    _timer = null;
  }

  void _dropStale(String key) {
    if (!mounted || key != _key) return;
    final last = _lastStats[key];
    if (_fresh(last) == null && _stats != null) {
      setState(() => _stats = null);
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = chatStatsIntervalMs.value > 0 ? _stats : null;
    final any =
        s != null && (s.cpuAvailable || s.ramAvailable || s.gpuAvailable);
    return Row(
      children: [
        Expanded(
          child: Text(
            widget.hint,
            style: widget.hintStyle,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
          ),
        ),
        if (any)
          SystemStatsMeters(
            key: const ValueKey('chat-device-stats'),
            stats: s,
            foreground: widget.foreground,
            muted: widget.muted,
            accent: widget.accent,
            height: 24,
          ),
      ],
    );
  }
}

/// Settings → Agent chats: how often the empty message box refreshes the chat device's CPU,
/// RAM and GPU (or off).
class ChatStatsSettings extends StatefulWidget {
  const ChatStatsSettings({super.key, required this.core});

  final CoreBridge core;

  @override
  State<ChatStatsSettings> createState() => _ChatStatsSettingsState();
}

class _ChatStatsSettingsState extends State<ChatStatsSettings> {
  @override
  void initState() {
    super.initState();
    unawaited(
      loadChatStatsInterval(widget.core).then((_) {
        if (mounted) setState(() {});
      }),
    );
  }

  @override
  Widget build(BuildContext context) => ValueListenableBuilder<int>(
    valueListenable: chatStatsIntervalMs,
    builder: (context, ms, _) => ListTile(
      key: const ValueKey('chat-stats-interval'),
      leading: const Icon(Icons.speed_outlined),
      title: const Text('Device use in the message box'),
      subtitle: const Text(
        "CPU, RAM and GPU of the chat's device while the box is empty",
      ),
      trailing: DropdownButton<int>(
        value: chatStatsIntervals.contains(ms) ? ms : 2000,
        underline: const SizedBox.shrink(),
        items: [
          for (final v in chatStatsIntervals)
            DropdownMenuItem(value: v, child: Text(chatStatsIntervalLabel(v))),
        ],
        onChanged: (v) {
          if (v != null) unawaited(saveChatStatsInterval(widget.core, v));
        },
      ),
    ),
  );
}
