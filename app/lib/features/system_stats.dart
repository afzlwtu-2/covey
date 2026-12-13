// This device's CPU, RAM and GPU use, sampled while a screen shows it, and the slim band that
// shows it with keyboard and tmux buttons in the gesture-navigation strip below a keyboard.
import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/linux_shell.dart';
import 'chat/chat_client.dart' show ChatClient;
import 'local_terminal.dart';

/// Samples this device's CPU, RAM and GPU use while at least one screen watches it (the terminal
/// bar, the band below a keyboard). Root or Shizuku adds CPU and GPU; RAM needs neither.
class SystemStatsService {
  SystemStatsService._();
  static final instance = SystemStatsService._();

  final stats = ValueNotifier(const TerminalSystemStats());

  /// True once a sample arrived (the band hides its meters until then).
  bool get sampled => _sampled;
  bool _sampled = false;

  final _watchers = <Object>{};
  TerminalKeyboardConfig _config = const TerminalKeyboardConfig();
  CoreBridge? _core;
  Timer? _timer;
  bool _busy = false;
  LinuxResourceSampler? _linux;
  ChatClient? _agent;
  bool _agentNoGpu = false;

  static bool get supported =>
      !kIsWeb && (Platform.isAndroid || Platform.isLinux);

  /// [who] shows the figures; sampling runs on [core] (this device only) with [config]'s
  /// interval and choices.
  void watch(Object who, CoreBridge core, TerminalKeyboardConfig config) {
    _core = core;
    final changed =
        config.statsIntervalMs != _config.statsIntervalMs ||
        config.showCpuUsage != _config.showCpuUsage ||
        config.showRamUsage != _config.showRamUsage ||
        config.showGpuUsage != _config.showGpuUsage;
    _config = config;
    if (_watchers.add(who) || changed) _sync();
  }

  void unwatch(Object who) {
    if (_watchers.remove(who)) _sync();
  }

  void _sync() {
    _timer?.cancel();
    _timer = null;
    if (_watchers.isEmpty || !supported || _core is! LocalCore) return;
    unawaited(refresh());
    if (!_config.showCpuUsage &&
        !_config.showRamUsage &&
        !_config.showGpuUsage) {
      return;
    }
    final ms = _config.statsIntervalMs.clamp(500, 30000);
    _timer = Timer.periodic(Duration(milliseconds: ms), (_) {
      unawaited(refresh());
    });
  }

  /// The Linux readout: CPU and RAM from /proc here, the GPU from the local agent (it reads
  /// AMD's busy figure, or Intel's engine counters through Covey's CAP_PERFMON helper), the
  /// same figures the agent chat box shows.
  Future<Map<String, dynamic>> _linuxSample() async {
    final out = await (_linux ??= LinuxResourceSampler()).sample();
    final core = _core;
    if (!_config.showGpuUsage || _agentNoGpu || core is! LocalCore) return out;
    try {
      final g = await (_agent ??= ChatClient('${core.stateDir}/chat.sock'))
          .request(
            'GET',
            null,
            '/system',
            query: {'need': 'gpu'},
            timeout: const Duration(seconds: 2),
          );
      if (g is Map && g['gpu_available'] == true) {
        out['gpu_available'] = true;
        out['gpu_percent'] = g['gpu_percent'];
        out['gpu_source'] = g['gpu_source'];
      }
    } on FormatException {
      _agentNoGpu = true; // an agent from before the device readout
    } catch (_) {}
    return out;
  }

  Future<void> refresh() async {
    if (_busy || !supported || _core is! LocalCore) return;
    _busy = true;
    try {
      final raw = Platform.isLinux
          ? await _linuxSample()
          : await LocalCore.channel.invokeMethod<dynamic>(
              'terminalSystemStats',
              <String, dynamic>{
                'need_cpu': _config.showCpuUsage,
                'need_ram': _config.showRamUsage,
                'need_gpu': _config.showGpuUsage,
              },
            );
      if (raw is! Map) return;
      _sampled = true;
      stats.value = systemStatsFromMap(raw);
    } catch (_) {
    } finally {
      _busy = false;
    }
  }
}

/// CPU, RAM and GPU figures as Android's sampler and a Covey agent's `GET /v1/chat/system`
/// report them (the same keys).
TerminalSystemStats systemStatsFromMap(Map<dynamic, dynamic> raw) =>
    TerminalSystemStats(
      rooted: raw['rooted'] == true,
      shizuku: raw['shizuku'] == true,
      cpuAvailable: raw['cpu_available'] == true,
      ramAvailable: raw['ram_available'] != false,
      gpuAvailable: raw['gpu_available'] == true,
      cpuSource: '${raw['cpu_source'] ?? ''}',
      gpuSource: '${raw['gpu_source'] ?? ''}',
      cpuPercent: (raw['cpu_percent'] as num?)?.toInt() ?? 0,
      ramPercent: (raw['ram_percent'] as num?)?.toInt() ?? 0,
      ramUsedGb: (raw['ram_used_gb'] as num?)?.toDouble() ?? 0.0,
      ramTotalGb: (raw['ram_total_gb'] as num?)?.toDouble() ?? 0.0,
      gpuPercent: (raw['gpu_percent'] as num?)?.toInt() ?? 0,
    );

/// The gesture-navigation strip at the bottom of the screen is a band apps may draw in (taps
/// reach the app; only swipes from the edge go to the system). Three-button navigation is a
/// taller bar that takes every touch, so nothing is put there.
bool navBandUsable(BuildContext context) {
  final h = navBandHeight(context);
  return !kIsWeb && Platform.isAndroid && h >= 14 && h <= 36;
}

/// The navigation strip's height, or 0 while the system keyboard covers it.
double navBandHeight(BuildContext context) {
  final view = MediaQuery.viewPaddingOf(context).bottom;
  return MediaQuery.viewInsetsOf(context).bottom > 0 ? 0 : view;
}

/// Where the status band goes on this screen.
enum BandPlace { bottom, top, none }

/// Height of the band when it is not in the gesture area: above the terminal, or below the
/// keyboard on a phone whose gesture bar is hidden.
const double bandStripHeight = 26;

/// The terminal setting `status_band` (auto, bottom, top, off) resolved for this screen:
/// auto uses the gesture-navigation strip when there is one and the strip above the
/// terminal otherwise (phones that hide the gesture bar, three-button navigation).
BandPlace bandPlace(BuildContext context, TerminalKeyboardConfig config) {
  if (kIsWeb || !Platform.isAndroid) return BandPlace.none;
  return switch (config.statusBand) {
    'off' => BandPlace.none,
    'top' => BandPlace.top,
    'bottom' => BandPlace.bottom,
    _ => navBandUsable(context) ? BandPlace.bottom : BandPlace.top,
  };
}

/// The bottom band's height: the gesture strip, or a strip of its own when the phone has
/// none (0 while the system keyboard is up).
double bottomBandHeight(BuildContext context) {
  if (MediaQuery.viewInsetsOf(context).bottom > 0) return 0;
  return navBandUsable(context) ? navBandHeight(context) : bandStripHeight;
}

/// One compact button in the band.
class NavBandButton {
  const NavBandButton({
    required this.key,
    required this.icon,
    required this.tooltip,
    required this.onTap,
    this.active = false,
  });
  final Key key;
  final IconData icon;
  final String tooltip;
  final VoidCallback onTap;
  final bool active;
}

/// The status band: CPU, RAM and GPU meters on the left and [buttons] on the right. Below a
/// keyboard it fills the gesture-navigation strip (leaving the middle to the gesture handle)
/// and never takes more; elsewhere it is a slim strip of [bandStripHeight].
class NavBand extends StatefulWidget {
  const NavBand({
    super.key,
    required this.height,
    required this.core,
    required this.config,
    required this.foreground,
    required this.muted,
    required this.accent,
    required this.buttonColor,
    this.buttons = const [],
    this.gestureGap = true,
  });

  final double height;
  final CoreBridge? core;
  final TerminalKeyboardConfig config;
  final Color foreground;
  final Color muted;
  final Color accent;
  final Color buttonColor;
  final List<NavBandButton> buttons;

  /// Leaves the middle free for the gesture handle (only in the gesture strip).
  final bool gestureGap;

  @override
  State<NavBand> createState() => _NavBandState();
}

class _NavBandState extends State<NavBand> {
  final _service = SystemStatsService.instance;
  bool _watching = false;

  void _syncWatch(bool usable) {
    final core = widget.core;
    final want = usable && core != null;
    if (want) {
      _service.watch(this, core, widget.config);
    } else if (_watching) {
      _service.unwatch(this);
    }
    _watching = want;
  }

  @override
  void dispose() {
    _service.unwatch(this);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final usable = widget.height > 0;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) _syncWatch(usable);
    });
    if (!usable) return SizedBox(height: widget.height);
    return SizedBox(
      height: widget.height,
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 10),
        child: Row(
          children: [
            Expanded(
              child: ValueListenableBuilder<TerminalSystemStats>(
                valueListenable: _service.stats,
                builder: (context, s, _) => _meters(s),
              ),
            ),
            // The gesture handle's room.
            if (widget.gestureGap && navBandUsable(context))
              const SizedBox(width: 120)
            else
              const SizedBox(width: 12),
            Expanded(
              child: Row(
                mainAxisAlignment: MainAxisAlignment.end,
                spacing: 6,
                children: [for (final b in widget.buttons) _button(b)],
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _meters(TerminalSystemStats s) {
    if (!_service.sampled) return const SizedBox.shrink();
    final c = widget.config;
    return SystemStatsMeters(
      key: const ValueKey('nav-band-meters'),
      stats: s,
      cpu: c.showCpuUsage,
      ram: c.showRamUsage,
      gpu: c.showGpuUsage,
      foreground: widget.foreground,
      muted: widget.muted,
      accent: widget.accent,
      height: widget.height,
    );
  }

  Widget _button(NavBandButton b) => Tooltip(
    message: b.tooltip,
    child: Material(
      key: b.key,
      color: b.active
          ? widget.accent.withValues(alpha: 0.22)
          : widget.buttonColor,
      borderRadius: BorderRadius.circular(7),
      child: InkWell(
        borderRadius: BorderRadius.circular(7),
        onTap: () {
          unawaited(HapticFeedback.selectionClick());
          b.onTap();
        },
        child: SizedBox(
          width: 34,
          height: (widget.height - 4).clamp(14.0, 28.0),
          child: Icon(
            b.icon,
            size: (widget.height - 8).clamp(12.0, 17.0),
            color: b.active ? widget.accent : widget.foreground,
          ),
        ),
      ),
    ),
  );
}

/// CPU, RAM and GPU meters for one device: the terminal's status band and the empty agent
/// chat box (for the device the chat runs on) share them.
class SystemStatsMeters extends StatelessWidget {
  const SystemStatsMeters({
    super.key,
    required this.stats,
    required this.foreground,
    required this.muted,
    required this.accent,
    required this.height,
    this.cpu = true,
    this.ram = true,
    this.gpu = true,
  });

  final TerminalSystemStats stats;
  final Color foreground;
  final Color muted;
  final Color accent;
  final double height;
  final bool cpu;
  final bool ram;
  final bool gpu;

  @override
  Widget build(BuildContext context) {
    final s = stats;
    final items = [
      if (cpu && s.cpuAvailable) ('CPU', s.cpuPercent),
      if (ram && s.ramAvailable) ('RAM', s.ramPercent),
      if (gpu && s.gpuAvailable) ('GPU', s.gpuPercent),
    ];
    return Row(
      mainAxisSize: MainAxisSize.min,
      spacing: 8,
      children: [
        for (final (label, pct) in items)
          Flexible(
            child: Tooltip(
              message: label == 'RAM' && s.ramTotalGb > 0
                  ? 'RAM ${s.ramUsedGb.toStringAsFixed(1)} of ${s.ramTotalGb.toStringAsFixed(1)} GB'
                  : '$label $pct%',
              child: _Meter(
                label: label,
                percent: pct,
                foreground: foreground,
                muted: muted,
                accent: pct >= 85
                    ? const Color(0xffff6b6b)
                    : pct >= 60
                    ? const Color(0xffffc857)
                    : accent,
                height: height,
              ),
            ),
          ),
      ],
    );
  }
}

/// "CPU 12%" over a hairline bar, sized to the band.
class _Meter extends StatelessWidget {
  const _Meter({
    required this.label,
    required this.percent,
    required this.foreground,
    required this.muted,
    required this.accent,
    required this.height,
  });

  final String label;
  final int percent;
  final Color foreground;
  final Color muted;
  final Color accent;
  final double height;

  @override
  Widget build(BuildContext context) {
    final font = (height * 0.42).clamp(8.5, 11.0);
    return Column(
      mainAxisSize: MainAxisSize.min,
      mainAxisAlignment: MainAxisAlignment.center,
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text.rich(
          TextSpan(
            children: [
              TextSpan(
                text: '$label ',
                style: TextStyle(color: muted, fontWeight: FontWeight.w500),
              ),
              TextSpan(
                text: '$percent%',
                style: TextStyle(
                  color: foreground,
                  fontWeight: FontWeight.w700,
                  fontFeatures: const [FontFeature.tabularFigures()],
                ),
              ),
            ],
          ),
          maxLines: 1,
          overflow: TextOverflow.clip,
          softWrap: false,
          style: TextStyle(fontSize: font, height: 1.1),
        ),
        const SizedBox(height: 2),
        SizedBox(
          width: 44,
          height: 2.5,
          child: ClipRRect(
            borderRadius: BorderRadius.circular(2),
            child: LinearProgressIndicator(
              value: percent / 100,
              backgroundColor: muted.withValues(alpha: 0.25),
              color: accent,
            ),
          ),
        ),
      ],
    );
  }
}
