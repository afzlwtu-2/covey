import 'dart:convert';
import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter_driver/driver_extension.dart';
import 'package:material_ui/material_ui.dart';
import 'package:flutter/services.dart';

import 'core/app_cache.dart';
import 'core/bridge.dart';
import 'core/links.dart';
import 'core/debug_trace.dart';
import 'core/dev_server.dart';
import 'core/linux_shell.dart';
import 'core/window_effects.dart';
import 'features/chat/chat_device_stats.dart' show applyChatStatsSettings;
import 'features/chat/chat_limits_panel.dart' show bindOtherModelLimits;
import 'features/chat/chat_thread.dart' show applyChatThreadSettings;
import 'features/chat/chat_client.dart';
import 'features/chat/chat_list.dart';
import 'features/covey_keyboard.dart';
import 'features/device_groups.dart';
import 'features/covey_mark.dart';
import 'features/network_rules.dart';
import 'features/registry.dart';
import 'features/remote_files.dart';
import 'features/device_addresses.dart';
import 'features/device_status.dart';
import 'features/device_kind.dart';
import 'features/incoming_pair.dart';
import 'features/pair_dialog.dart';
import 'features/connections_hub.dart';
import 'features/home_actions.dart';
import 'features/home_dashboard.dart';
import 'features/appearance.dart';
import 'features/circuit_theme.dart';
import 'features/modules.dart';
import 'features/addons.dart';
import 'features/monitor.dart';
import 'features/theme_plugins.dart';
import 'features/settings_screen.dart';
import 'features/app_updates.dart';
import 'features/changelog.dart';
import 'features/access_screen.dart';
import 'features/phone_files.dart';
import 'features/permission_wizard.dart';
import 'features/quick_share.dart';
import 'features/remote_desktop.dart' show openRemoteDesktop;
import 'features/ssh_bootstrap.dart';
import 'features/ssh_hosts.dart';
import 'features/local_terminal.dart';
import 'features/system_stats.dart';
import 'features/peer_link_badge.dart';
import 'features/ssh_names.dart';
import 'features/restart_countdown.dart';
import 'features/update_migrations.dart';
import 'features/terminal_font.dart';

void main() {
  if (kDebugMode) {
    enableFlutterDriverExtension();
  }
  final binding = WidgetsFlutterBinding.ensureInitialized();
  DevServer.install();
  if (Platform.isAndroid) {
    ChatClient.onAgentDown = () async {
      try {
        await LocalCore.channel.invokeMethod<void>('ensureAgent');
      } catch (_) {}
    };
  }
  final prevFlutterErr = FlutterError.onError;
  FlutterError.onError = (details) {
    DevServer.noteError(
      'FlutterError',
      details.exceptionAsString(),
      details.stack,
    );
    DebugTrace.logError(
      'FlutterError',
      details.exceptionAsString(),
      error: details.stack,
    );
    if (prevFlutterErr != null) {
      prevFlutterErr(details);
    } else {
      FlutterError.presentError(details);
    }
  };
  PlatformDispatcher.instance.onError = (err, stack) {
    DevServer.noteError('Uncaught', '$err', stack);
    DebugTrace.logError('Uncaught', '$err', error: stack);
    return false;
  };
  binding.deferFirstFrame();
  runApp(
    CoveyApp(core: LocalCore(), onAppearanceReady: binding.allowFirstFrame),
  );
}

class CoveyApp extends StatefulWidget {
  const CoveyApp({super.key, required this.core, this.onAppearanceReady});
  final CoreBridge core;
  final VoidCallback? onAppearanceReady;
  @override
  State<CoveyApp> createState() => _CoveyAppState();
}

class _CoveyAppState extends State<CoveyApp> {
  String appearance = 'circuit';
  List<MatteArtItem> matteItems = defaultMatteItems();
  bool matteNight = false;
  AmoledStyleConfig amoledConfig = AmoledStyleConfig.defaults();
  CircuitConfig circuitConfig = const CircuitConfig();
  Set<WorkspaceModule> _hidden = {};
  bool _appearanceReady = false;
  final _homeKey = GlobalKey<_BridgeHomeState>();

  @override
  void initState() {
    super.initState();
    // Before MaterialApp adds its Navigator's observer, so Back closes a keyboard first.
    KeyboardBackHandler.instance.install();
    SystemChrome.setEnabledSystemUIMode(SystemUiMode.edgeToEdge);
    unawaited(_loadAppearance());
  }

  @override
  void dispose() {
    KeyboardBackHandler.instance.uninstall();
    super.dispose();
  }

  Future<void> _loadAppearance() async {
    final core = widget.core;
    try {
      if (core is LocalCore) {
        await core.prepare();
        await Addons.of(core).load(bootstrap: true);
        Addons.of(core).follow('${core.stateDir}/wake/modules');
      }
      unawaited(bindOtherModelLimits(core));
      if (core is LocalCore && Platform.isLinux) {
        LinuxShell.loadWindowOpacity(core);
        _translucent = await LinuxShell.windowTranslucent();
      }
      try {
        // Startup read the theme with the add-on choices; one core process less.
        final saved =
            Addons.of(core).theme ??
            (await core.run(['theme']) as Map)['theme'] as String?;
        appearance = saved ?? 'circuit';
      } catch (e) {
        DebugTrace.logCore('Appearance', 'Saved theme unavailable: $e');
      }
      final values = await (core is LocalCore
          ? core.startupSettings()
          : core.appSettings());
      ThemePlugin.loadPack(values['theme_pack'] as String?);
      _hidden = WorkspaceModule.hiddenFrom(values[WorkspaceModule.preference]);
      applyChatStatsSettings(values);
      applyChatThreadSettings(values);
      if (values.containsKey('debug_mode')) {
        DebugTrace.setEnabled(values['debug_mode'] != false);
      }
      final rawMatte = values['matte_items'] as String?;
      if (rawMatte != null && rawMatte.isNotEmpty) {
        matteItems = decodeMatteItems(rawMatte);
      }
      matteNight = values['matte_night'] == true;
      unawaited(LauncherIcon.apply(appearance, matteNight: matteNight));
      circuitConfig = CircuitConfig.decode(values['circuit_config'] as String?);
      amoledConfig = decodeAmoledConfig(
        values['amoled_config'] as String?,
        appearance: appearance,
      );
    } catch (e) {
      DebugTrace.logError(
        'Appearance',
        'Startup settings unavailable',
        error: e,
      );
    } finally {
      if (mounted) setState(() => _appearanceReady = true);
      if (mounted) unawaited(SettingsScreen.prefetch(widget.core));
      widget.onAppearanceReady?.call();
    }
  }

  /// The Linux window can show the desktop behind it (see [LinuxShell.windowOpacity]).
  bool _translucent = false;

  ThemeData get dark {
    final custom = ThemePlugin.resolve(appearance).dark;
    if (custom != null) return custom(appearance, amoledConfig);
    final scheme = ColorScheme.fromSeed(
      seedColor: const Color(0xff41c6b5),
      brightness: Brightness.dark,
    );
    return ThemeData(
      colorScheme: scheme,
      scaffoldBackgroundColor: const Color(0xff101615),
      useMaterial3: true,
    );
  }

  /// The real app finishes an update on screen before it opens; test fakes open directly.
  Widget _gated(Widget home) => widget.core is LocalCore
      ? UpdateGate.platform(
          core: widget.core,
          child: RestartCountdownWatcher(core: widget.core, child: home),
        )
      : home;

  @override
  Widget build(BuildContext context) {
    if (!_appearanceReady) return const SizedBox.shrink();
    return MaterialApp(
      title: 'Covey',
      debugShowCheckedModeBanner: false,
      navigatorObservers: [DebugNavigatorObserver()],
      themeAnimationDuration: Duration.zero,
      theme:
          ThemePlugin.resolve(appearance).light?.call(matteNight) ??
          ThemeData(
            colorScheme: ColorScheme.fromSeed(
              seedColor: const Color(0xff176b62),
            ),
            scaffoldBackgroundColor: const Color(0xfff4f7f6),
            useMaterial3: true,
          ),
      darkTheme: dark,
      // The boundary lets Developer Mode capture screenshots, dialogs included.
      builder: (context, child) => RepaintBoundary(
        key: DevServer.boundaryKey,
        child: WindowEffects(
          opacity: _translucent ? LinuxShell.windowOpacity : null,
          child: AppearanceSurface(
            appearance: appearance,
            matteItems: matteItems,
            matteNight: matteNight,
            amoledConfig: amoledConfig,
            circuitConfig: circuitConfig,
            child: TerminalWorkspaceScope(
              openRemote: (target) =>
                  _homeKey.currentState?._openRemoteTerminal(target),
              openLocalDirectory: (root, path) async {
                await _homeKey.currentState?._openLocalTerminalDirectory(
                  root,
                  path,
                );
              },
              openLocalPath: (path) async {
                await _homeKey.currentState?._openLocalTerminalPath(path);
              },
              openRemoteDirectory: (peer, root, path) async {
                await _homeKey.currentState?._openRemoteTerminalDirectory(
                  peer,
                  root,
                  path,
                );
              },
              openRemotePath: (peer, path) async {
                await _homeKey.currentState?._openRemoteTerminalPath(
                  peer,
                  path,
                );
              },
              child: CoveyKeyboardScope(
                core: widget.core,
                appearance: appearance,
                amoled: amoledConfig,
                child: child ?? const SizedBox.shrink(),
              ),
            ),
          ),
        ),
      ),
      themeMode: ThemePlugin.resolve(appearance).mode,
      home: _gated(
        BridgeHome(
          key: _homeKey,
          initialHidden: _hidden,
          core: widget.core,
          appearance: appearance,
          matteItems: matteItems,
          matteNight: matteNight,
          amoledConfig: amoledConfig,
          circuitConfig: circuitConfig,
          onCircuitConfig: (cfg) {
            if (mounted) setState(() => circuitConfig = cfg);
          },
          onAppearance: (value) {
            if (mounted) {
              setState(() => appearance = value);
            }
          },
          onMatteItems: (items, night) {
            if (appearance == 'matte') {
              unawaited(LauncherIcon.apply(appearance, matteNight: night));
            }
            if (mounted) {
              setState(() {
                matteItems = items;
                matteNight = night;
              });
            }
          },
          onAmoledConfig: (cfg) {
            if (mounted) {
              setState(() => amoledConfig = cfg);
            }
          },
        ),
      ),
    );
  }
}

class BridgeHome extends StatefulWidget {
  const BridgeHome({
    super.key,
    required this.core,
    required this.appearance,
    required this.matteItems,
    this.initialHidden = const {},
    this.matteNight = false,
    required this.amoledConfig,
    required this.onAppearance,
    required this.onMatteItems,
    required this.onAmoledConfig,
    this.circuitConfig = const CircuitConfig(),
    this.onCircuitConfig,
  });
  final CoreBridge core;
  final Set<WorkspaceModule> initialHidden;
  final String appearance;
  final List<MatteArtItem> matteItems;
  final bool matteNight;
  final AmoledStyleConfig amoledConfig;
  final ValueChanged<String> onAppearance;
  final void Function(List<MatteArtItem> items, bool night) onMatteItems;
  final ValueChanged<AmoledStyleConfig> onAmoledConfig;
  final CircuitConfig circuitConfig;
  final ValueChanged<CircuitConfig>? onCircuitConfig;
  @override
  State<BridgeHome> createState() => _BridgeHomeState();
}

class _HomeSnapshot {
  Map<String, dynamic>? identity;
  Map<String, dynamic>? capabilities;
  List<dynamic> peers = [];
  List<dynamic> candidates = [];
}

class _BridgeHomeState extends State<BridgeHome> {
  static final Expando<_HomeSnapshot> _homeCache = Expando<_HomeSnapshot>(
    'homeCache',
  );
  WorkspaceModule tab = WorkspaceModule.home;
  late Set<WorkspaceModule> _hidden = widget.initialHidden;
  List<WorkspaceModule> get _destinations =>
      WorkspaceModule.destinations(_hidden, tab, available: _available);
  bool _available(WorkspaceModule m) =>
      m.fixed || hasAddon(widget.core, m.name);
  void _servicesChanged() {
    if (!mounted || Addons.of(widget.core).busy) return;
    setState(() {
      if (!_available(tab)) tab = WorkspaceModule.home;
      if (!hasAddon(widget.core, 'files')) {
        _filesVisited = false;
        _terminalDirectories = null;
      }
    });
  }

  Future<void> _navigationSettings(BuildContext context) async {
    final value = await chooseNavigation(
      context,
      _hidden,
      available: _available,
    );
    if (value == null || !mounted) return;
    try {
      await widget.core.appSettings(
        update: {
          WorkspaceModule.preference: value.map((m) => m.name).join(','),
        },
      );
      if (!mounted) return;
      setState(() => _hidden = value);
      if (value.contains(tab)) _selectTab(WorkspaceModule.home);
    } catch (_) {
      if (context.mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('Could not save navigation settings.')),
        );
      }
    }
  }

  int _devicesTab = 0;
  bool _terminalOpen = false;
  bool _terminalVisited = false;
  bool _filesVisited = false;
  bool get _filesActive => !_terminalOpen && tab == WorkspaceModule.files;

  /// The terminal screen was first opened for another device, so it starts no local tab.
  bool _terminalStartsRemote = false;
  bool _browserFullscreen = false;
  Future<TerminalDirectories>? _terminalDirectories;
  Map<String, dynamic>? _terminalFilesTarget;
  bool get _terminalFilesVisible =>
      _terminalOpen && _terminalDirectories != null;
  bool get _hasTerminalFiles =>
      defaultTargetPlatform == TargetPlatform.android &&
      hasAddon(widget.core, 'files');
  String? _terminalPeerName;

  /// The paired device the terminal's current tab reaches over Agent SSH (for its link chip).
  String? _terminalPeerId;

  /// The terminal's current tab can show the browser pane (local tabs only).
  bool _terminalBrowserAvailable = true;

  /// An agent's browser page runs with no pane showing it.
  bool _terminalBrowserInBackground = false;
  TerminalKeyboardConfig _terminalConfig = const TerminalKeyboardConfig();
  TerminalSystemStats _terminalStats = const TerminalSystemStats();
  final GlobalKey<LocalTerminalScreenState> _terminalKey =
      GlobalKey<LocalTerminalScreenState>();
  bool busy = false;
  bool _openingThemeEditor = false;
  String? error;
  String? _errorTimed;
  Timer? _errorTimer;

  /// An error stays long enough to read (8 s), then clears itself.
  void _clearErrorLater() {
    if (error == null || error == _errorTimed) return;
    final shown = _errorTimed = error;
    _errorTimer?.cancel();
    _errorTimer = Timer(const Duration(seconds: 8), () {
      if (mounted && error == shown) setState(() => error = null);
      _errorTimed = null;
    });
  }

  List<dynamic> peers = [], candidates = [];
  Map<String, dynamic>? identity, capabilities;
  StreamSubscription<Map<String, dynamic>>? networkEvents;
  StreamSubscription<void>? _sharedDraftEvents;
  StreamSubscription<void>? _openedAlertEvents;
  StreamSubscription<String>? _linuxPages;
  Map<String, dynamic>? _sharedDraft;
  String? listenerState;
  Timer? networkRefresh;
  AppLifecycleListener? _resumed;
  Timer? _peerListPoll;
  Timer? incomingPairingExpiry;
  Timer? pairingCompletion;
  bool checkingPairingCompletion = false;
  Map<String, dynamic>? _permissionsStatus;
  bool _permissionWizardChecked = false;
  final pairingDeadlines = <String, DateTime>{};
  final registry = FeatureRegistry()..register(RemoteFilesFeature());
  @override
  void initState() {
    super.initState();
    Addons.of(widget.core).addListener(_servicesChanged);
    final cached = _homeCache[widget.core];
    if (cached != null) {
      identity = cached.identity;
      capabilities = cached.capabilities;
      peers = cached.peers;
      candidates = cached.candidates;
      _pruneIncomingPairingRequests();
    } else {
      unawaited(_restoreFromAgent());
    }
    unawaited(initialize());
    if (widget.core case final LocalCore local) {
      WidgetsBinding.instance.addPostFrameCallback((_) async {
        unawaited(
          local.prepare().then(
            (_) => ChatPresence.install('${local.stateDir}/chat.sock'),
            onError: (Object _) {},
          ),
        );
        String? installed;
        if (Platform.isAndroid) {
          try {
            installed = (await AppUpdates.version())?.split(' ').first;
          } on PlatformException {
            installed = null;
          }
        } else if (Platform.isLinux) {
          installed = await LinuxShell.installedVersion();
        }
        if (!mounted) return;
        await WhatsNew.showIfUpdated(
          context,
          widget.core,
          installedVersion: installed,
        );
        if (mounted && (Platform.isAndroid || Platform.isLinux)) {
          unawaited(AppUpdates.check(context, core: widget.core));
          _resumed = AppLifecycleListener(
            onResume: () =>
                unawaited(AppUpdates.checkOnResume(context, widget.core)),
          );
        }
        if (mounted) {
          unawaited(SshNames.checkOnStart(context, widget.core));
        }
      });
      if (Platform.isLinux) {
        _linuxPages = LinuxShell.pages.listen(_openLinuxPage);
        unawaited(() async {
          final page = await LinuxShell.ready();
          if (page != null) _openLinuxPage(page);
          await local.prepare();
          await LinuxShell.ensureDaemon(local);
          await LinuxShell.integrate(local);
          final addons = Addons.of(local);
          if (addons.has('tray')) {
            // The switch from before the add-on: carry its "off" over once.
            if ((await local.appSettings())['linux_tray'] == false) {
              await addons.change('tray', false);
              await local.appSettings(update: {'linux_tray': true});
            } else {
              await LinuxShell.ensureTray(local);
            }
          }
        }());
      }
      _openedAlertEvents = local.openedAlertEvents.listen((_) async {
        final alert = await local.takeOpenedAlert();
        if (mounted && alert != null) await _openAgentAlert(alert);
      });
      _sharedDraftEvents = local.sharedDraftEvents.listen(
        (_) async {
          final draft = await local.takeSharedDraft();
          if (!mounted || draft == null) return;
          bool ready() =>
              hasAddon(local, 'share') &&
              (draft['file'] == null || hasAddon(local, 'files'));
          if (!ready()) {
            await openAddons(context, local);
            if (!mounted || !ready()) {
              _sharedDraft = draft;
              return;
            }
          }
          if (ModalRoute.of(context)?.isCurrent == false) {
            await Navigator.of(context).push(
              MaterialPageRoute<void>(
                builder: (_) => Scaffold(
                  appBar: AppBar(title: const Text('Quick Share')),
                  body: QuickShare(
                    core: local,
                    peers: peers,
                    sharedDraft: draft,
                  ),
                ),
              ),
            );
            return;
          }
          setState(() {
            _sharedDraft = draft;
            tab = WorkspaceModule.share;
          });
        },
        onError: (Object error) {
          DebugTrace.logCore('Share', 'Unable to read shared draft: $error');
        },
      );
    }
  }

  void _saveHomeCache() {
    final snap =
        _homeCache[widget.core] ?? (_homeCache[widget.core] = _HomeSnapshot());
    snap.identity = identity;
    snap.capabilities = capabilities;
    snap.peers = peers;
    snap.candidates = candidates;
    final saved = {
      'identity': identity,
      'capabilities': capabilities,
      'peers': peers,
      'ssh_hosts': sshHosts,
    };
    final text = jsonEncode(saved);
    if (text != _homeSaved) {
      _homeSaved = text;
      AppCache.of(widget.core).put('home', saved);
    }
  }

  /// The last copy of Home given to the agent, so an unchanged one is not sent again.
  static String? _homeSaved;

  /// A freshly started app shows what it showed last (kept by the agent) until the live reads
  /// arrive: this device, the paired devices, their routes and terminal use.
  Future<void> _restoreFromAgent() async {
    final cache = await AppCache.of(widget.core).read();
    if (!mounted) return;
    final home = cache['home'];
    final devices = cache['devices'];
    setState(() {
      if (home is Map) {
        if (identity == null && home['identity'] is Map) {
          identity = Map<String, dynamic>.from(home['identity'] as Map);
        }
        if (capabilities == null && home['capabilities'] is Map) {
          capabilities = Map<String, dynamic>.from(home['capabilities'] as Map);
        }
        if (peers.isEmpty && home['peers'] is List) {
          peers = List<dynamic>.from(home['peers'] as List);
        }
        if (sshHosts.isEmpty && home['ssh_hosts'] is List) {
          sshHosts = [
            for (final h in (home['ssh_hosts'] as List).whereType<Map>())
              Map<String, dynamic>.from(h),
          ];
        }
      }
      if (devices is Map && _lastDeviceNetwork == null) {
        final readings = devices['readings'];
        if (readings is Map) {
          _deviceReadings = {
            for (final e in readings.entries)
              if (e.value is Map) '${e.key}': e.value as Map,
          };
        }
        _unreachableDevices = {
          for (final id in (devices['unreachable'] as List?) ?? const []) '$id',
        };
        if (devices['usage'] is Map) _terminalUsage = devices['usage'] as Map;
        // Shown only while this device is on the network they were read on.
        _lastDeviceNetwork = devices['network'] as String?;
      }
    });
  }

  Future<void> initialize() async {
    networkEvents = widget.core.networkEvents.listen((event) {
      if (!mounted) {
        return;
      }
      if (const ['active', 'recovering', 'loopback'].contains(event['state']) ||
          event['tailnet_network_changed'] == true) {
        ChatClient.networkChanged();
      }
      if (event['tailnet_network_changed'] == true ||
          event['usb_state_changed'] == true) {
        return;
      }
      candidates = [];
      setState(() => listenerState = event['state'] as String?);
      networkRefresh?.cancel();
      if (event['state'] == 'active') {
        networkRefresh = Timer(const Duration(milliseconds: 250), () {
          if (mounted) {
            unawaited(_refreshLanCandidates());
          }
        });
      }
    });
    try {
      await widget.core.initialize();
      await Future.wait([
        () async {
          identity = Map<String, dynamic>.from(
            await widget.core.run(['identity']) as Map,
          );
          if (mounted) {
            setState(() {});
          }
        }(),
        () async {
          try {
            capabilities = await widget.core.platformCapabilities();
          } catch (e) {
            DebugTrace.logCore('Home', 'platformCapabilities failed: $e');
          }
        }(),
        refreshPeers(),
      ]);
      _saveHomeCache();
      DebugTrace.logFlow(
        'Home',
        'Initialized (${peers.length} peers, id=${_shortFingerprint(identity?['id'] as String?)})',
      );
      if (mounted) {
        setState(() {});
      }
      if (tab == WorkspaceModule.devices) {
        unawaited(_refreshLanCandidates());
      }
      if (Platform.isAndroid && widget.core is LocalCore) {
        unawaited(_refreshPermissions(autoGrant: true, promptWizard: true));
      }
    } catch (e) {
      DebugTrace.logError('Home', 'Initialize failed', error: e);
      if (mounted) {
        setState(() => error = e.toString());
      }
    }
  }

  @override
  void dispose() {
    Addons.of(widget.core).removeListener(_servicesChanged);
    _errorTimer?.cancel();
    _resumed?.dispose();
    networkEvents?.cancel();
    unawaited(_sharedDraftEvents?.cancel());
    unawaited(_openedAlertEvents?.cancel());
    unawaited(_linuxPages?.cancel());
    networkRefresh?.cancel();
    _peerListPoll?.cancel();
    incomingPairingExpiry?.cancel();
    pairingCompletion?.cancel();
    widget.core.shutdown();
    super.dispose();
  }

  List<Map<String, dynamic>> sshHosts = [];
  Map<String, Map> _deviceReadings = {};
  // Paired devices the last check could reach on no route at all.
  Set<String> _unreachableDevices = {};
  // Paired devices currently running a manual wake/refresh probe.
  final Set<String> _wakingDevices = {};
  Map _terminalUsage = {};
  Set<String> _lastProbedDevices = {};
  DateTime? _lastDeviceProbe;
  String? _lastDeviceNetwork;
  Future<void>? _deviceProbe;
  bool _deviceProbeForced = false;

  String get _deviceNetwork => deviceNetworkKey(widget.core.network);

  bool _androidReading(Map? reading) {
    final caps = reading?['capabilities'];
    return reading?['os'] == 'android' ||
        (caps is Map && caps['os'] == 'android');
  }

  /// Shows a push-wake bolt only for Android peers that are not currently live.
  /// Linux/desktop peers and already-online devices get a plain refresh icon.
  bool _needsWakeIcon(Map? reading, {Map? peer, bool unreachable = false}) {
    final caps = reading?['capabilities'];
    final os =
        '${reading?['os'] ?? (caps is Map ? caps['os'] : null) ?? peer?['os'] ?? ''}'
            .toLowerCase()
            .trim();
    if (os != 'android') return false;
    final st = '${reading?['status'] ?? ''}';
    if (st == 'online' ||
        (st.isEmpty && reading?['transport'] != null && !unreachable)) {
      return false;
    }
    return true;
  }

  Future<void> _wakeDevice(Map<String, dynamic> peer) async {
    final id = '${peer['id'] ?? ''}';
    if (id.isEmpty || _wakingDevices.contains(id)) return;
    setState(() => _wakingDevices.add(id));
    try {
      final reading =
          await widget.core.run(['peer-status', id, 'refresh']) as Map;
      if (!mounted) return;
      setState(() {
        _deviceReadings = {
          ..._deviceReadings,
          id: {
            ...reading,
            'received_at': DateTime.now().millisecondsSinceEpoch,
          },
        };
        _lastDeviceNetwork = _deviceNetwork;
        _unreachableDevices = {..._unreachableDevices}..remove(id);
      });
      AppCache.of(widget.core).put('devices', {
        'network': _deviceNetwork,
        'readings': _deviceReadings,
        'unreachable': _unreachableDevices.toList(),
        'usage': _terminalUsage,
      });
    } catch (_) {
      if (!mounted) return;
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
        SnackBar(
          duration: const Duration(seconds: 4),
          content: Text(
            '${peer['name'] ?? 'Device'} did not answer — it may be powered off or offline.',
          ),
        ),
      );
    } finally {
      if (mounted) {
        setState(() => _wakingDevices.remove(id));
      }
    }
  }

  Future<Map> _probeDeviceReading(String id, {required bool force}) async {
    final reading = await widget.core.run([
      'peer-status',
      id,
      force ? 'check' : 'local',
    ]) as Map;
    return {...reading, 'received_at': DateTime.now().millisecondsSinceEpoch};
  }

  Map? _currentDeviceReading(Object? id) {
    if (_lastDeviceNetwork != _deviceNetwork) return null;
    final reading = _deviceReadings[id];
    final at = reading?['received_at'];
    if (at is! int) return null;
    final age = DateTime.now().millisecondsSinceEpoch - at;
    return age >= 0 && age < const Duration(minutes: 2).inMilliseconds
        ? reading
        : null;
  }

  bool get _canProbeDevices {
    final lifecycle = WidgetsBinding.instance.lifecycleState;
    return mounted &&
        !_terminalOpen &&
        tab.fixed &&
        (lifecycle == null || lifecycle == AppLifecycleState.resumed) &&
        ModalRoute.isCurrentOf(context) != false;
  }

  Future<void> _refreshDeviceReadings({bool force = false}) async {
    if (!_canProbeDevices) return;
    if (_deviceProbe case final pending?) {
      if (!force || _deviceProbeForced) return pending;
      await pending;
      if (!_canProbeDevices) return;
      if (_deviceProbe case final refresh?) return refresh;
    }
    final ids = {
      for (final peer in peers)
        if (peer['status'] == 'paired' && peer['id'] != identity?['id'])
          peer['id'] as String,
    };
    if (ids.isEmpty && sshHosts.isEmpty) return;
    final now = DateTime.now();
    final network = _deviceNetwork;
    if (!force &&
        _lastDeviceProbe != null &&
        now.difference(_lastDeviceProbe!) < const Duration(seconds: 45) &&
        network == _lastDeviceNetwork &&
        setEquals(ids, _lastProbedDevices)) {
      return;
    }
    _lastDeviceProbe = now;
    _lastProbedDevices = ids;
    _deviceProbeForced = force;
    final probe = _readDevices(ids, network, force: force);
    _deviceProbe = probe;
    try {
      await probe;
    } finally {
      _deviceProbe = null;
      _deviceProbeForced = false;
    }
  }

  Future<void> _readDevices(
    Set<String> ids,
    String network, {
    required bool force,
  }) async {
    final core = widget.core;
    final usage = core
        .run(['terminal-usage'])
        .then<Map?>(
          (value) => value is Map ? value : null,
          onError: (Object _) => null,
        );
    final sameNetwork = _lastDeviceNetwork == network;
    final readings = <String, Map>{
      if (sameNetwork)
        for (final id in ids) id: ?_currentDeviceReading(id),
    };
    final unreachable = <String>{
      if (sameNetwork) ..._unreachableDevices.intersection(ids),
    };
    final ordered = ids.toList();
    for (var i = 0; i < ordered.length && _canProbeDevices; i += 3) {
      await Future.wait(
        ordered.skip(i).take(3).map((id) async {
          try {
            readings[id] = await _probeDeviceReading(id, force: force);
            unreachable.remove(id);
          } catch (_) {
            if (force) {
              final previous = _deviceReadings[id];
              if (previous != null) {
                final android = _androidReading(previous);
                readings[id] = {
                  'status': android ? 'sleeping' : 'unverified',
                  if (android) 'os': 'android',
                  'last_handshake_at': previous['last_handshake_at'],
                  'last_handshake_transport':
                      previous['last_handshake_transport'] ??
                      previous['transport'],
                };
              }
              unreachable.add(id);
            } else if (routeTransport(readings[id]?['transport']) == 'lan') {
              // The old LAN path stopped answering. A short-lived relay reading
              // can still be shown when a passive LAN check finds no better path.
              readings.remove(id);
            }
          }
        }),
      );
    }
    final history = await usage;
    if (!_canProbeDevices || network != _deviceNetwork) {
      _lastDeviceProbe = null;
      return;
    }
    setState(() {
      _lastDeviceNetwork = network;
      _deviceReadings = readings;
      _unreachableDevices = unreachable;
      if (history != null) _terminalUsage = history;
    });
    AppCache.of(core).put('devices', {
      'network': network,
      'readings': readings,
      'unreachable': unreachable.toList(),
      'usage': _terminalUsage,
    });
  }

  DeviceGroups? groups;
  bool _inviteOpen = false;
  Set<String>? _knownPaired;
  final _groupQueue = <String>[];
  bool _askingGroups = false;

  /// A device that is newly paired (from either side, by invitation, nearby, SSH or an
  /// introduction) is placed in a group by asking once; devices already grouped are skipped.
  void _noteNewlyPaired() {
    final paired = {
      for (final p in peers)
        if (p['status'] == 'paired') '${p['id']}',
    };
    final known = _knownPaired;
    _knownPaired = paired;
    if (known == null) return;
    if (paired.difference(known).isNotEmpty && _inviteOpen && mounted) {
      // The invitation was just used: close the code, it is single-use.
      _inviteOpen = false;
      Navigator.of(context).maybePop();
    }
    for (final id in paired.difference(known)) {
      if (groups?.members.containsKey(id) != true &&
          !_groupQueue.contains(id)) {
        _groupQueue.add(id);
      }
    }
    if (_groupQueue.isNotEmpty) unawaited(_drainGroupQueue());
  }

  Future<void> _drainGroupQueue() async {
    if (_askingGroups) return;
    _askingGroups = true;
    try {
      while (_groupQueue.isNotEmpty && mounted) {
        // Wait for a running setup to finish: it may place the device itself.
        for (var i = 0; i < 240 && busy && mounted; i++) {
          await Future<void>.delayed(const Duration(milliseconds: 500));
        }
        if (!mounted) return;
        final id = _groupQueue.removeAt(0);
        try {
          groups = await DeviceGroups.load(widget.core);
        } catch (_) {}
        if (groups?.members.containsKey(id) == true) continue;
        final peer = peers.whereType<Map>().firstWhere(
          (p) => '${p['id']}' == id && p['status'] == 'paired',
          orElse: () => const {},
        );
        if (peer.isEmpty || !mounted) continue;
        await askDeviceGroup(
          context,
          widget.core,
          deviceId: id,
          deviceName: '${peer['name']}',
        );
        try {
          groups = await DeviceGroups.load(widget.core);
        } catch (_) {}
        if (mounted) setState(() {});
      }
    } finally {
      _askingGroups = false;
    }
  }

  Future<void> refreshPeers() async {
    try {
      final raw = await widget.core.run(['ssh-hosts']);
      if (raw is List) {
        sshHosts = raw
            .whereType<Map>()
            .map((h) => Map<String, dynamic>.from(h))
            .toList();
      }
    } catch (_) {
      /* Older cores keep existing paired devices usable. */
    }
    peers = await widget.core.run(['peers']) as List;
    if (identity != null) _saveHomeCache();
    try {
      groups = await DeviceGroups.load(widget.core);
    } catch (_) {
      /* Older cores have no groups; every device then stays in the main list. */
    }
    if (!mounted) return;
    _noteNewlyPaired();
    _pruneIncomingPairingRequests();
    final outbound = {
      for (final peer in peers)
        if (peer['status'] == 'outbound') peer['id'] as String,
    };
    pairingDeadlines.removeWhere((id, _) => !outbound.contains(id));
    for (final id in outbound) {
      pairingDeadlines.putIfAbsent(
        id,
        () => DateTime.now().add(const Duration(minutes: 5)),
      );
    }
    _schedulePairingCompletion();
    if (tab.fixed) unawaited(_refreshDeviceReadings());
  }

  void _pruneIncomingPairingRequests() {
    incomingPairingExpiry?.cancel();
    final now = DateTime.now();
    DateTime? nextExpiry;
    final livePeers = <dynamic>[];
    for (final peer in peers) {
      final expires = peer['expires'];
      if (peer['status'] == 'pending' && expires is int) {
        final expiry = DateTime.fromMillisecondsSinceEpoch(expires * 1000);
        if (!expiry.isAfter(now)) continue;
        if (nextExpiry == null || expiry.isBefore(nextExpiry)) {
          nextExpiry = expiry;
        }
      }
      livePeers.add(peer);
    }
    peers = livePeers;
    if (nextExpiry != null) {
      incomingPairingExpiry = Timer(nextExpiry.difference(now), () {
        if (mounted) setState(_pruneIncomingPairingRequests);
      });
    }
  }

  void _schedulePairingCompletion() {
    if (!mounted ||
        checkingPairingCompletion ||
        pairingCompletion?.isActive == true) {
      return;
    }
    final now = DateTime.now();
    if (!pairingDeadlines.values.any(now.isBefore)) return;
    pairingCompletion = Timer(const Duration(seconds: 3), () async {
      if (!mounted) return;
      if (!busy &&
          WidgetsBinding.instance.lifecycleState == AppLifecycleState.resumed) {
        checkingPairingCompletion = true;
        try {
          final now = DateTime.now();
          final pending = pairingDeadlines.entries
              .where((entry) => now.isBefore(entry.value))
              .map((entry) => entry.key)
              .toList();
          for (final id in pending) {
            if (!mounted || busy) break;
            try {
              await _finishInvitation(id);
            } catch (_) {
              // Approval may still be pending or the other device offline.
            }
          }
          if (mounted) setState(() {});
        } finally {
          checkingPairingCompletion = false;
        }
      }
      _schedulePairingCompletion();
    });
  }

  bool _isWaitingForApproval(String id) =>
      pairingDeadlines[id]?.isAfter(DateTime.now()) == true;

  /// Reloads the device list behind the screen, as on returning from a page.
  /// [task] is for work the user started.
  Future<void> _refreshQuietly() async {
    try {
      await refreshPeers();
    } catch (e) {
      DebugTrace.logError('Home', 'Refresh failed', error: e);
    }
    if (mounted) setState(() {});
  }

  Future<void> task(Future<void> Function() action) async {
    if (mounted) {
      setState(() {
        busy = true;
        error = null;
      });
    }
    try {
      await action();
    } catch (e) {
      DebugTrace.logError('Home', 'Action failed', error: e);
      if (mounted) {
        setState(() => error = e.toString());
      }
    } finally {
      if (mounted) {
        setState(() => busy = false);
      }
    }
  }

  Future<void> _refreshLanCandidates() async {
    final network = widget.core.network;
    if (network == null) return;
    try {
      final found = (await widget.core.run(['discover']) as List)
          .where((v) => v['device_id'] != identity?['id'])
          .toList();
      final current = widget.core.network;
      if (mounted &&
          current?['cidr'] == network['cidr'] &&
          current?['interface'] == network['interface'] &&
          current?['network_handle'] == network['network_handle']) {
        setState(() => candidates = found);
      }
    } catch (_) {}
  }

  Future<void> _createInvitation() async {
    Map<String, dynamic>? response;
    await task(() async {
      response = Map<String, dynamic>.from(
        await widget.core.run(['invite', '--code']) as Map,
      );
    });
    final invitation = response;
    if (invitation == null || !mounted) return;
    // The Devices tab's own peer poll notices the pairing and closes this dialog.
    // Only a device that owns a relay setup can hand out a relay pass.
    var ownsRelay = false;
    try {
      if (!DeviceLinks.of(widget.core).has('relay')) throw 'no relay here';
      final status = await widget.core.run(['relay', 'status']) as Map;
      final settings = status['settings'];
      ownsRelay =
          status['owner'] == true &&
          settings is Map &&
          settings['enabled'] == true &&
          settings['relays'] is List &&
          (settings['relays'] as List).isNotEmpty;
    } catch (_) {}
    if (!mounted) return;
    _inviteOpen = true;
    await showDialog<void>(
      context: context,
      builder: (_) => SharePairInvitationDialog(
        invitation: invitation['code'] as String? ?? jsonEncode(invitation),
        fingerprint: invitation['id'] as String,
        relayInvitation: ownsRelay
            ? () async {
                final full = Map<String, dynamic>.from(
                  await widget.core.run(['invite', '--relay-class', 'limited'])
                      as Map,
                );
                if (full['relay'] == null) {
                  throw 'this device has no relay to hand out';
                }
                return SharedInvitation(
                  text: jsonEncode(full),
                  fingerprint: full['id'] as String,
                );
              }
            : null,
      ),
    );
    _inviteOpen = false;
    if (mounted) await _refreshQuietly();
  }

  Future<void> _pairNearby(String id, Map<String, dynamic> candidate) async {
    final name = candidate['device_name'] as String?;
    Map? match;
    if (DeviceLinks.of(widget.core).has('tailnet')) {
      await task(() async {
        try {
          final hint = candidate['tailnet_hint'] as String?;
          final result = await widget.core.run([
            if (hint != null) ...['--endpoint', hint],
            'tailnet-pair-match',
            id,
          ]);
          if (result is Map && result['endpoint'] is String) match = result;
        } catch (_) {
          // The invitation remains available when Tailscale is offline.
        }
      });
    }
    if (!mounted) return;
    final endpoint = match?['endpoint'] as String?;
    if (endpoint == null) {
      await _pairWithInvitation(peerId: id, peerName: name);
      return;
    }
    final choice = await showDialog<bool>(
      context: context,
      builder: (dialog) => SimpleDialog(
        title: Text('Add ${match?['name'] ?? name ?? 'Covey device'}'),
        children: [
          SimpleDialogOption(
            key: const ValueKey('nearby-pair-tailnet'),
            onPressed: () => Navigator.pop(dialog, true),
            child: ListTile(
              leading: const Icon(Icons.vpn_lock_outlined),
              title: const Text('Pair via Tailscale'),
              subtitle: Text('${match?['tailnet_name'] ?? endpoint}'),
            ),
          ),
          SimpleDialogOption(
            onPressed: () => Navigator.pop(dialog, false),
            child: const ListTile(
              leading: Icon(Icons.qr_code),
              title: Text('Scan or enter invitation'),
            ),
          ),
        ],
      ),
    );
    if (!mounted || choice == null) return;
    if (!choice) {
      await _pairWithInvitation(peerId: id, peerName: name);
      return;
    }
    await task(() async {
      await widget.core.run(['--endpoint', endpoint, 'tailnet-pair', id]);
      await refreshPeers();
    });
  }

  Future<void> _pairWithInvitation({
    String? peerId,
    String? peerName,
    bool agent = false,
  }) async {
    var rules = const NetworkRules();

    try {
      rules = await NetworkRules.load(widget.core);
    } catch (_) {}
    if (!mounted) return;
    final invitation = await showDialog<PairInvitationResult>(
      context: context,
      builder: (_) => PairInvitationDialog(
        core: widget.core,
        peerName: peerName,
        agent: agent,
        directAllowed: rules.allows('direct'),
        tailnetAllowed: rules.allows('tailnet'),
        relayAllowed: rules.allows('relay'),
      ),
    );
    if (invitation == null || !mounted) return;
    setState(() => error = null);
    final code = invitation.invite.trim();
    final route = invitation.tailnetEndpoint;
    final viaRelay = invitation.relay;
    final value = decodePairInvitation(code);
    if (value == null) {
      setState(() => error = 'Enter a valid Covey invitation code.');
      return;
    }
    if (!DateTime.now().isBefore(value.expires)) {
      setState(
        () => error =
            'This invitation expired. Create a fresh one on the other device.',
      );
      return;
    }
    final id = value.fingerprint;
    if (peerId != null && peerId != id) {
      setState(() => error = 'This invitation belongs to a different device.');
      return;
    }
    if (id == identity?['id']) {
      setState(() => error = 'Use this invitation on the other device.');
      return;
    }
    final authorized = await showDialog<bool>(
      context: context,
      builder: (dialog) => AlertDialog(
        title: Text('Pair with ${value.name ?? 'this device'}?'),
        content: SelectableText(
          [
            'Verify this fingerprint on the inviting device.',
            id,
            if (identity?['id'] case final String localId)
              'Your fingerprint for their approval\n$localId',
            if (route != null) 'Send this pairing request over Tailscale.',
            if (viaRelay) 'Send this pairing request over Covey relay.',
            'The invitation pairs the devices right away; the inviting device does not ask again.',
          ].join('\n\n'),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(dialog, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(dialog, true),
            child: const Text('Fingerprint matches'),
          ),
        ],
      ),
    );
    if (authorized != true || !mounted) return;
    await task(() async {
      await widget.core.run([
        if (route != null) ...[
          '--transport',
          'tailnet',
          '--endpoint',
          route,
        ] else if (viaRelay) ...[
          '--transport',
          'relay',
        ],
        'pair',
        '-',
      ], input: code);
      pairingDeadlines.remove(id);
      await refreshPeers();
    });
  }

  Future<void> _finishInvitation(String id) async {
    final connection = await widget.core.run(['connection', id]) as Map;
    final endpoint = DeviceLinks.of(widget.core).has('tailnet')
        ? connection['tailnet_endpoint'] as String? ?? ''
        : '';
    await widget.core.run([
      if (endpoint.isNotEmpty) ...[
        '--transport',
        'tailnet',
        '--endpoint',
        endpoint,
      ],
      'finish',
      id,
    ]);
    await refreshPeers();
  }

  /// Desktop and tablet windows use a side rail instead of a bottom bar.
  bool get _wideLayout =>
      defaultTargetPlatform == TargetPlatform.linux ||
      (defaultTargetPlatform != TargetPlatform.android &&
          MediaQuery.sizeOf(context).width >= 840);

  void _selectTab(WorkspaceModule v) {
    if (!_available(v)) {
      unawaited(openAddons(context, widget.core));
      return;
    }
    DebugTrace.logScreen('Tab', v.label);
    setState(() {
      tab = v;
      if (v == WorkspaceModule.files) _filesVisited = true;
    });
    if (v == WorkspaceModule.devices) unawaited(_refreshLanCandidates());
    _watchPeerList(v == WorkspaceModule.devices);
  }

  /// A device can pair from outside this screen (its own side finishing, the CLI, a relay
  /// invitation), so the Devices tab re-reads the list on opening and every few seconds while
  /// it is visible.
  void _watchPeerList(bool on) {
    _peerListPoll?.cancel();
    _peerListPoll = null;
    if (!on) return;
    Future<void> reload() async {
      if (!mounted || tab != WorkspaceModule.devices || busy) return;
      final state = WidgetsBinding.instance.lifecycleState;
      if (state != null && state != AppLifecycleState.resumed) return;
      final before = jsonEncode(peers);
      try {
        await refreshPeers();
      } catch (_) {
        return;
      }
      if (mounted && jsonEncode(peers) != before) setState(() {});
    }

    unawaited(reload());
    _peerListPoll = Timer.periodic(const Duration(seconds: 3), (_) => reload());
  }

  Widget _settingsActionButton() => IconButton(
    key: const ValueKey('top-settings-button'),
    tooltip: 'Settings',
    icon: const Icon(Icons.settings_outlined),
    onPressed: () async {
      await Navigator.push(
        context,
        MaterialPageRoute<void>(
          builder: (_) => SettingsScreen(
            core: widget.core,
            appearance: widget.appearance,
            amoledConfig: widget.amoledConfig,
            onAppearance: _chooseAppearance,
            onNavigation: _navigationSettings,
          ),
        ),
      );
      if (mounted && Platform.isAndroid && widget.core is LocalCore) {
        unawaited(_refreshPermissions(autoGrant: false));
      }
    },
  );

  Widget _networksActionButton() => IconButton(
    key: const ValueKey('top-networks-button'),
    onPressed: busy ? null : _openConnections,
    icon: const Icon(Icons.wifi),
    tooltip: 'Networks',
  );

  bool get _hideWideAgentsTopBar =>
      _wideLayout && !_terminalOpen && tab == WorkspaceModule.agents;

  Widget _navigationRail() => NavigationRail(
    key: const ValueKey('main-navigation-rail'),
    selectedIndex: _destinations.indexOf(tab),
    onDestinationSelected: (i) => _selectTab(_destinations[i]),
    labelType: NavigationRailLabelType.all,
    groupAlignment: -0.85,
    scrollable: true,
    trailingAtBottom: true,
    leading: _hideWideAgentsTopBar || tab == WorkspaceModule.files
        ? Padding(
            padding: const EdgeInsets.only(top: 10, bottom: 6),
            child: CoveyMark(appearance: widget.appearance),
          )
        : null,
    trailing: _hideWideAgentsTopBar || tab == WorkspaceModule.files
        ? Padding(
            padding: const EdgeInsets.only(bottom: 10),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              children: [_networksActionButton(), _settingsActionButton()],
            ),
          )
        : null,
    destinations: [
      for (final m in _destinations)
        NavigationRailDestination(
          icon: Icon(m.icon, key: ValueKey('nav-${m.name}')),
          selectedIcon: KeyedSubtree(
            key: ValueKey('nav-${m.name}'),
            child: _activeIcon(m),
          ),
          label: Text(m.label),
        ),
    ],
  );

  Widget _activeIcon(WorkspaceModule m) => amoledNavIcon(
    context,
    m.selectedIcon,
    widget.appearance,
    config: widget.amoledConfig,
  );

  /// Applies a theme from Settings; Matte, AMOLED and Circuit open their editors on [context].
  Future<void> _chooseAppearance(BuildContext context, String value) async {
    if (_openingThemeEditor) {
      return;
    }
    widget.onAppearance(value);
    unawaited(LauncherIcon.apply(value, matteNight: widget.matteNight));
    unawaited(() async {
      try {
        await widget.core.run(['theme', value]);
      } catch (_) {}
    }());
    final editor = ThemePlugin.resolve(value).editor;
    if (editor == null) return;
    Future<void> persist(Map<String, dynamic> data) async {
      try {
        await widget.core.appSettings(update: data);
      } catch (e) {
        DebugTrace.logCore('Appearance', 'Could not save theme: $e');
      }
    }

    _openingThemeEditor = true;
    try {
      await editor(
        context,
        ThemeBindings(
          matteItems: widget.matteItems,
          matteNight: widget.matteNight,
          amoled: widget.amoledConfig,
          circuit: widget.circuitConfig,
          saveMatte: (items, night) async {
            widget.onMatteItems(items, night);
            await persist({
              'matte_items': encodeMatteItems(items),
              'matte_night': night,
            });
          },
          saveAmoled: (cfg) async {
            widget.onAmoledConfig(cfg);
            await persist({'amoled_config': encodeAmoledConfig(cfg)});
          },
          saveCircuit: (cfg) {
            widget.onCircuitConfig?.call(cfg);
            unawaited(persist({'circuit_config': cfg.encode()}));
          },
        ),
      );
    } finally {
      _openingThemeEditor = false;
    }
  }

  AppBar _terminalToolbar({List<Widget>? fileActions}) {
    final width = MediaQuery.sizeOf(context).width;
    // A phone in portrait (360 dp) cannot fit back, both tabs, browser, prompt box, font size
    // and a usage badge at full size: the buttons go compact there.
    final density = width < 400 ? VisualDensity.compact : null;
    final colors = Theme.of(context).colorScheme;
    // The status band (beside the gesture bar or above the terminal) shows them instead.
    final inBand = bandPlace(context, _terminalConfig) != BandPlace.none;
    final stats = [
      if (_terminalConfig.showCpuUsage && _terminalStats.cpuAvailable)
        (
          label: 'CPU',
          percent: _terminalStats.cpuPercent,
          color: colors.primary,
        ),
      if (_terminalConfig.showRamUsage && _terminalStats.ramAvailable)
        (
          label: 'RAM',
          percent: _terminalStats.ramPercent,
          color: colors.secondary,
        ),
      if (_terminalConfig.showGpuUsage && _terminalStats.gpuAvailable)
        (
          label: 'GPU',
          percent: _terminalStats.gpuPercent,
          color: colors.tertiary,
        ),
    ];
    if (inBand) stats.clear();
    final peer = _terminalPeerName;
    // Which link (LAN, Tailscale, Relay…) this tab's Agent SSH uses; the Files tab shows its own.
    final peerId = _terminalPeerId;
    final link = peerId == null || _terminalFilesVisible
        ? null
        : PeerLinkBadge(
            key: const ValueKey('terminal-link'),
            core: widget.core,
            peer: peerId,
            service: 'ssh',
          );
    return AppBar(
      leadingWidth: density == null ? null : 48,
      leading: IconButton(
        visualDensity: density,
        tooltip: 'Back',
        icon: const Icon(Icons.arrow_back),
        onPressed: _terminalBack,
      ),
      titleSpacing: _hasTerminalFiles ? 0 : null,
      centerTitle: _hasTerminalFiles ? false : null,
      title: _hasTerminalFiles
          ? Row(
              children: [
                IconButton(
                  key: const ValueKey('terminal-shell-tab'),
                  visualDensity: density,
                  tooltip: peer == null ? 'Termux' : 'Termux · $peer',
                  isSelected: !_terminalFilesVisible,
                  icon: const Icon(Icons.terminal_outlined),
                  selectedIcon: const Icon(Icons.terminal_rounded),
                  style: !_terminalFilesVisible
                      ? IconButton.styleFrom(
                          backgroundColor: colors.secondaryContainer,
                          foregroundColor: colors.onSecondaryContainer,
                        )
                      : null,
                  onPressed: () => _selectTerminalTab(0),
                ),
                IconButton(
                  key: const ValueKey('terminal-files-tab'),
                  visualDensity: density,
                  tooltip: 'Files',
                  isSelected: _terminalFilesVisible,
                  icon: const Icon(Icons.folder_outlined),
                  selectedIcon: const Icon(Icons.folder_rounded),
                  style: _terminalFilesVisible
                      ? IconButton.styleFrom(
                          backgroundColor: colors.secondaryContainer,
                          foregroundColor: colors.onSecondaryContainer,
                        )
                      : null,
                  onPressed: () => _selectTerminalTab(1),
                ),
                if (peer != null && width >= 525)
                  Expanded(
                    child: Padding(
                      padding: const EdgeInsets.only(left: 8),
                      child: Row(
                        children: [
                          Flexible(
                            child: Text(peer, overflow: TextOverflow.ellipsis),
                          ),
                          if (link != null) ...[const SizedBox(width: 8), link],
                        ],
                      ),
                    ),
                  )
                else if (link != null)
                  Flexible(
                    child: Padding(
                      padding: const EdgeInsets.only(left: 6),
                      child: Align(
                        alignment: AlignmentDirectional.centerStart,
                        child: link,
                      ),
                    ),
                  ),
              ],
            )
          : InkWell(
              borderRadius: BorderRadius.circular(8),
              onTap: () => _terminalKey.currentState?.openTerminalSettings(),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  const Icon(Icons.terminal_outlined),
                  const SizedBox(width: 10),
                  Flexible(
                    child: Text(
                      peer ?? localTerminalName,
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                  if (link != null) ...[const SizedBox(width: 8), link],
                ],
              ),
            ),
      actions:
          fileActions ??
          [
            // The browser belongs to this device's terminal, on its local tabs.
            if (Platform.isAndroid &&
                widget.core is LocalCore &&
                _terminalBrowserAvailable)
              IconButton(
                key: const ValueKey('terminal-browser-toggle'),
                visualDensity: density,
                tooltip: _terminalBrowserInBackground
                    ? 'Browser pane (an agent is using the page)'
                    : 'Browser pane',
                icon: Badge(
                  isLabelVisible: _terminalBrowserInBackground,
                  smallSize: 7,
                  child: const Icon(Icons.travel_explore),
                ),
                onPressed: () async {
                  await _terminalKey.currentState?.toggleBrowserPane();
                  if (mounted) setState(() {});
                },
              ),
            IconButton(
              key: const ValueKey('terminal-prompt-box'),
              visualDensity: density,
              tooltip: 'Prompt box: write first, then send to this pane',
              icon: const Icon(Icons.edit_note),
              onPressed: () =>
                  unawaited(_terminalKey.currentState?.openPromptBox()),
            ),
            Tooltip(
              message: 'Font size preset (long-press to choose)',
              child: InkWell(
                key: const ValueKey('terminal-font-preset'),
                borderRadius: BorderRadius.circular(8),
                onTap: () => _terminalKey.currentState?.cycleFontPreset(),
                onLongPress: () =>
                    _terminalKey.currentState?.chooseFontPreset(),
                child: Padding(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 8,
                    vertical: 6,
                  ),
                  child: Text(
                    'Aa ${_terminalConfig.fontSize.toStringAsFixed(_terminalConfig.fontSize % 1 == 0 ? 0 : 1)}',
                    style: const TextStyle(
                      fontWeight: FontWeight.w700,
                      fontSize: 13,
                    ),
                  ),
                ),
              ),
            ),
            if (stats.length > 1 && _hasTerminalFiles && width < 525)
              IconButton(
                tooltip: stats
                    .map((stat) => '${stat.label} ${stat.percent}%')
                    .join(' · '),
                icon: const Icon(Icons.monitor_heart_outlined),
                onPressed: () =>
                    _terminalKey.currentState?.openTerminalSettings(),
              )
            else if (stats.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(right: 8),
                child: InkWell(
                  borderRadius: BorderRadius.circular(8),
                  onTap: () =>
                      _terminalKey.currentState?.openTerminalSettings(),
                  child: Row(
                    spacing: 5,
                    children: [
                      for (final stat in stats)
                        _buildStatBadge(
                          context,
                          stat.label,
                          '${stat.percent}%',
                          stat.color,
                          icon: Icons.memory,
                        ),
                    ],
                  ),
                ),
              ),
          ],
    );
  }

  @override
  Widget build(BuildContext context) => PopScope(
    canPop: !_terminalOpen,
    onPopInvokedWithResult: (didPop, _) {
      if (!didPop && _terminalOpen) {
        _terminalBack();
      }
    },
    child: Scaffold(
      appBar: _terminalOpen
          ? (_terminalFilesVisible || _browserFullscreen
                ? null
                : _terminalToolbar())
          : _hideWideAgentsTopBar || tab == WorkspaceModule.files
          ? null
          : AppBar(
              title: Row(
                children: [
                  CoveyMark(appearance: widget.appearance),
                  // On a phone, Home (the device name) and Agents carry their own heading
                  // below; Home's bar holds its actions instead.
                  if ((tab != WorkspaceModule.home &&
                          tab != WorkspaceModule.agents) ||
                      MediaQuery.sizeOf(context).width >= 480) ...[
                    const SizedBox(width: 12),
                    Flexible(
                      child: Text(
                        tab == WorkspaceModule.home ? 'Covey' : tab.label,
                        overflow: TextOverflow.ellipsis,
                      ),
                    ),
                  ],
                ],
              ),
              actions: [
                _settingsActionButton(),
                _networksActionButton(),
                if (tab == WorkspaceModule.home) _homeMenu(),
              ],
            ),
      body: Row(
        children: [
          if (_wideLayout && !_terminalOpen) ...[
            _navigationRail(),
            const VerticalDivider(width: 1),
          ],
          Expanded(
            child: SafeArea(
              top: true,
              // The terminal draws its own band in the gesture-navigation strip.
              bottom: _terminalOpen && _terminalFilesVisible,
              child: Center(
                child: ConstrainedBox(
                  constraints: BoxConstraints(
                    maxWidth:
                        _terminalFilesVisible ||
                            tab == WorkspaceModule.files ||
                            tab == WorkspaceModule.agents
                        ? double.infinity
                        : 1000,
                  ),
                  child: Column(
                    children: [
                      if (busy) const LinearProgressIndicator(),
                      if (error != null) ...[
                        Builder(
                          builder: (_) {
                            _clearErrorLater();
                            return const SizedBox.shrink();
                          },
                        ),
                        Padding(
                          padding: const EdgeInsets.all(16),
                          // Clears itself (see _clearErrorLater) or on a tap; no
                          // Dismiss button that keeps it on screen.
                          child: GestureDetector(
                            onTap: () => setState(() => error = null),
                            child: MaterialBanner(
                              content: Text(error!),
                              actions: const [SizedBox.shrink()],
                            ),
                          ),
                        ),
                      ],
                      Expanded(
                        child: Stack(
                          fit: StackFit.expand,
                          children: [
                            if (!_terminalOpen)
                              switch (tab) {
                                WorkspaceModule.home => home(),
                                WorkspaceModule.monitor => MonitorScreen(
                                  core: widget.core,
                                  peers: peers,
                                ),
                                WorkspaceModule.devices => devices(),
                                WorkspaceModule.agents => AgentChatsTab(
                                  core: widget.core,
                                  peers: peers,
                                  selfId: identity?['id'] as String?,
                                  onOpenTerminal: (peer) => unawaited(
                                    _openQuickTerminal(peer, isPeer: true),
                                  ),
                                ),
                                WorkspaceModule.files =>
                                  const SizedBox.shrink(),
                                WorkspaceModule.share => QuickShare(
                                  core: widget.core,
                                  peers: peers,
                                  sharedDraft: _sharedDraft,
                                  onDraftAccepted: (draft) {
                                    if (mounted &&
                                        identical(_sharedDraft, draft)) {
                                      setState(() => _sharedDraft = null);
                                    }
                                  },
                                ),
                              },
                            // Keep pane locations and in-flight transfers when switching modules.
                            if (_filesVisited)
                              Offstage(
                                key: const ValueKey('workspace-files'),
                                offstage: !_filesActive,
                                child: ExcludeFocus(
                                  excluding: !_filesActive,
                                  child: TickerMode(
                                    enabled: _filesActive,
                                    child: FileManager(
                                      core: widget.core,
                                      candidates: candidates,
                                      embedded: true,
                                    ),
                                  ),
                                ),
                              ),
                            if (_terminalVisited || _terminalOpen)
                              Offstage(
                                offstage:
                                    !_terminalOpen || _terminalFilesVisible,
                                child: TickerMode(
                                  enabled:
                                      _terminalOpen && !_terminalFilesVisible,
                                  child: LocalTerminalScreen(
                                    key: _terminalKey,
                                    core: widget.core,
                                    appearance: widget.appearance,
                                    amoledConfig: widget.amoledConfig,
                                    isActive:
                                        _terminalOpen && !_terminalFilesVisible,
                                    startsRemote: _terminalStartsRemote,
                                    onLeave: () {
                                      if (!mounted || _terminalFilesVisible) {
                                        return;
                                      }
                                      setState(() => _terminalOpen = false);
                                    },
                                    onSessionChanged: (name) {
                                      final peerId =
                                          _terminalKey
                                                  .currentState
                                                  ?.currentPairedTarget?['peer']
                                              as String?;
                                      if (mounted &&
                                          (name != _terminalPeerName ||
                                              peerId != _terminalPeerId)) {
                                        setState(() {
                                          _terminalPeerName = name;
                                          _terminalPeerId = peerId;
                                        });
                                      }
                                    },
                                    onBrowserAvailableChanged: (available) {
                                      final background =
                                          _terminalKey
                                              .currentState
                                              ?.browserInBackground ??
                                          false;
                                      if (mounted &&
                                          (available !=
                                                  _terminalBrowserAvailable ||
                                              background !=
                                                  _terminalBrowserInBackground)) {
                                        setState(() {
                                          _terminalBrowserAvailable = available;
                                          _terminalBrowserInBackground =
                                              background;
                                        });
                                      }
                                    },
                                    onBrowserFullscreenChanged: (value) {
                                      if (mounted &&
                                          _browserFullscreen != value) {
                                        setState(
                                          () => _browserFullscreen = value,
                                        );
                                      }
                                    },
                                    onConfigChanged: (cfg) {
                                      if (mounted) {
                                        setState(() => _terminalConfig = cfg);
                                      }
                                    },
                                    onStatsChanged: (stats) {
                                      if (mounted) {
                                        setState(() => _terminalStats = stats);
                                      }
                                    },
                                    onOpenAppSettings: () async {
                                      await Navigator.push(
                                        context,
                                        MaterialPageRoute<void>(
                                          builder: (_) => SettingsScreen(
                                            core: widget.core,
                                            appearance: widget.appearance,
                                            onAppearance: _chooseAppearance,
                                            onNavigation: _navigationSettings,
                                          ),
                                        ),
                                      );
                                      await _terminalKey.currentState
                                          ?.refreshStatsNow();
                                    },
                                    onTerminalExited: () {
                                      if (!mounted || _terminalFilesVisible) {
                                        return;
                                      }
                                      setState(() {
                                        _terminalOpen = false;
                                        _terminalVisited = false;
                                      });
                                    },
                                  ),
                                ),
                              ),
                            if (_terminalFilesVisible)
                              FileManager(
                                core: widget.core,
                                candidates: candidates,
                                embedded: true,
                                terminalDirectories: _terminalDirectories,
                                terminalPeer: _terminalFilesTarget,
                                appBarBuilder: (actions) =>
                                    _terminalToolbar(fileActions: actions),
                              ),
                          ],
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
      bottomNavigationBar: _terminalOpen || _wideLayout
          ? null
          : NavigationBar(
              selectedIndex:
                  _destinations.length > 5 && _destinations.indexOf(tab) >= 4
                  ? 4
                  : _destinations.indexOf(tab),
              onDestinationSelected: (i) async {
                if (_destinations.length <= 5 || i < 4) {
                  _selectTab(_destinations[i]);
                  return;
                }
                final selected = await showModalBottomSheet<WorkspaceModule>(
                  context: context,
                  useSafeArea: true,
                  builder: (ctx) => SafeArea(
                    child: ListView(
                      shrinkWrap: true,
                      children: [
                        for (final m in _destinations.skip(4))
                          ListTile(
                            key: ValueKey('nav-${m.name}'),
                            leading: Icon(m.icon),
                            title: Text(m.label),
                            selected: m == tab,
                            onTap: () => Navigator.pop(ctx, m),
                          ),
                      ],
                    ),
                  ),
                );
                if (mounted && selected != null) _selectTab(selected);
              },
              destinations: [
                for (final m in _destinations.take(
                  _destinations.length > 5 ? 4 : 5,
                ))
                  NavigationDestination(
                    key: ValueKey('nav-${m.name}'),
                    icon: Icon(m.icon),
                    selectedIcon: _activeIcon(m),
                    label: m.label,
                  ),
                if (_destinations.length > 5)
                  NavigationDestination(
                    key: const ValueKey('nav-more'),
                    icon: const Icon(Icons.more_horiz),
                    label: _destinations.indexOf(tab) >= 4 ? tab.label : 'More',
                  ),
              ],
            ),
    ),
  );
  Widget _buildStatBadge(
    BuildContext context,
    String labelText,
    String valueText,
    Color accent, {
    IconData? icon,
  }) {
    final scheme = Theme.of(context).colorScheme;
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 4),
      decoration: BoxDecoration(
        color: Color.alphaBlend(
          accent.withValues(alpha: 0.14),
          scheme.surface.withValues(alpha: 0.90),
        ),
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: accent.withValues(alpha: 0.42), width: 0.9),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (icon != null) ...[
            Icon(icon, size: 12, color: accent),
            const SizedBox(width: 3),
          ] else ...[
            Text(
              labelText,
              style: TextStyle(
                fontFamily: kTerminalFontFamily,
                fontSize: 9.5,
                fontWeight: FontWeight.w700,
                color: accent,
                height: 1.0,
              ),
            ),
            const SizedBox(width: 3),
          ],
          Text(
            valueText,
            style: TextStyle(
              fontFamily: kTerminalFontFamily,
              fontSize: 11.0,
              fontWeight: FontWeight.w700,
              color: scheme.onSurface,
              height: 1.0,
            ),
          ),
        ],
      ),
    );
  }

  Future<void> _refreshPermissions({
    bool autoGrant = true,
    bool promptWizard = false,
  }) async {
    try {
      final status = await widget.core.permissionsStatus(autoGrant: autoGrant);
      if (!mounted) return;
      // Kept whole: which rows matter depends on the add-ons that are on.
      setState(() => _permissionsStatus = status);
      if (promptWizard && !_permissionWizardChecked) {
        _permissionWizardChecked = true;
        if (status['wizard_completed'] != true &&
            neededPermissions(widget.core, status)['all_essential_granted'] !=
                true) {
          WidgetsBinding.instance.addPostFrameCallback((_) {
            if (mounted) {
              unawaited(_openPermissionWizard(initialStatus: status));
            }
          });
        }
      }
    } catch (e) {
      DebugTrace.logCore('Permissions', 'Unable to read permissions: $e');
    }
  }

  Future<void> _openPermissionWizard({
    Map<String, dynamic>? initialStatus,
  }) async {
    final updated = await showPermissionWizard(
      context,
      widget.core,
      initialStatus: initialStatus ?? _permissionsStatus,
    );
    if (!mounted) return;
    if (updated != null) {
      setState(() => _permissionsStatus = updated);
    }
    unawaited(_refreshPermissions(autoGrant: false));
    try {
      final caps = await widget.core.platformCapabilities();
      if (mounted) {
        setState(() => capabilities = caps);
        _saveHomeCache();
      }
    } catch (_) {}
  }

  Future<void> _openConnections() async {
    await Navigator.push(
      context,
      MaterialPageRoute<void>(
        builder: (_) =>
            ConnectionsHub(core: widget.core, listenerState: listenerState),
      ),
    );
  }

  void _openRemoteTerminal(Map<String, dynamic> target) {
    unawaited(() async {
      if (await _openInTmux(target)) return;
      if (mounted) _openRemoteTerminalHere(target);
    }());
  }

  /// Linux: opens the terminal in the user's tmux on its default socket. False when the
  /// setting is off, tmux is missing or it failed, so the caller opens it in Covey.
  Future<bool> _openInTmux(Map<String, dynamic>? target, {String? dir}) async {
    if (!await ExternalTerminal.enabled(widget.core) || !mounted) return false;
    final messenger = ScaffoldMessenger.maybeOf(context);
    try {
      final opened = await ExternalTerminal.open(
        widget.core,
        remote: target,
        dir: dir,
      );
      if (opened == null) {
        messenger?.showSnackBar(
          const SnackBar(
            content: Text('tmux is not installed, so the terminal opens here.'),
          ),
        );
        return false;
      }
      final peer = target?['peer'] ?? target?['ssh_host'];
      if (peer is String && peer.isNotEmpty) {
        unawaited(
          widget.core
              .run(['terminal-usage', peer])
              .then<void>((_) {}, onError: (Object _) {}),
        );
      }
      // The new terminal window is the feedback: no notice that would stay on screen.
      return true;
    } catch (error) {
      DebugTrace.logCore('Terminal', 'tmux open failed: $error');
      messenger?.showSnackBar(
        SnackBar(content: Text('Could not open tmux: $error. Opening here.')),
      );
      return false;
    }
  }

  void _openLocalTerminalHere() {
    if (!mounted) return;
    final mounted0 = _terminalVisited;
    setState(() {
      _terminalDirectories = null;
      _terminalVisited = true;
      _terminalOpen = true;
      _terminalStartsRemote = false;
    });
    // The screen may hold only tabs to other devices: this device's own one opens too.
    if (mounted0) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _terminalKey.currentState?.ensureLocalSession();
      });
    }
  }

  void _terminalBack() {
    if (_terminalKey.currentState?.leaveBrowserFullscreen() == true) return;
    if (_terminalFilesVisible) {
      _selectTerminalTab(0);
    } else {
      setState(() => _terminalOpen = false);
    }
  }

  void _selectTerminalTab(int index) {
    if (index == 0) {
      if (_terminalFilesVisible) {
        setState(() => _terminalDirectories = null);
      } else {
        _terminalKey.currentState?.openTerminalSettings();
      }
    } else if (!_terminalFilesVisible) {
      FocusManager.instance.primaryFocus?.unfocus();
      setState(() {
        _terminalFilesTarget = _terminalKey.currentState?.currentPairedTarget;
        _terminalDirectories =
            (_terminalFilesTarget == null
                ? _terminalKey.currentState?.paneDirectories()
                : null) ??
            Future.value(emptyTerminalDirectories);
      });
    }
  }

  Future<void> _openLocalTerminalDirectory(String root, String path) async {
    final workspace = await _terminalKey.currentState?.paneDirectories(
      localSession: true,
    );
    await widget.core.localFiles('open-in-termux', {
      'kind': root,
      'path': path,
      if (workspace?.client case final String client) 'client': client,
    });
    if (!mounted) return;
    Navigator.of(context).popUntil((route) => route.isFirst);
    _openLocalTerminalHere();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) _terminalKey.currentState?.selectLocalSession();
    });
  }

  Future<void> _openLocalTerminalPath(String path) async {
    if (Platform.isLinux) {
      if (await _openInTmux(null, dir: path)) return;
      if (mounted) {
        Navigator.of(context).popUntil((route) => route.isFirst);
        _openLocalTerminalHere();
      }
      return;
    }
    final workspace = await _terminalKey.currentState?.paneDirectories(
      localSession: true,
    );
    await widget.core.localFiles('open-in-termux', {
      'absolute_path': path,
      if (workspace?.client case final String client) 'client': client,
    });
    if (!mounted) return;
    Navigator.of(context).popUntil((route) => route.isFirst);
    _openLocalTerminalHere();
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (mounted) _terminalKey.currentState?.selectLocalSession();
    });
  }

  Future<void> _openRemoteTerminalPath(
    Map<String, dynamic> peer,
    String path,
  ) async {
    final id = '${peer['id'] ?? peer['peer'] ?? ''}';
    if (id.isEmpty) return;
    final name = '${peer['name'] ?? id}';
    final target = {'peer': id, 'name': name, 'terminal_workspace': true};
    try {
      final rawRoots = await widget.core.run(['roots', id]);
      if (rawRoots is List) {
        final roots = [
          for (final item in rawRoots)
            if (item is Map) Map<String, dynamic>.from(item),
        ];
        final place = folderInRoots(path, roots, isDirectory: true);
        if (place != null) {
          await widget.core.run(
            terminalPeerCommand('terminal-files', target, [
              place.root,
              place.path,
            ]),
          );
        }
      }
    } catch (_) {}
    if (!mounted) return;
    if (await _openInTmux(target)) return;
    if (mounted) _openRemoteTerminalHere(target, reuseWorkspace: true);
  }

  Future<void> _openRemoteTerminalDirectory(
    Map<String, dynamic> target,
    String root,
    String path,
  ) async {
    await widget.core.run(
      terminalPeerCommand('terminal-files', target, [root, path]),
    );
    if (mounted) {
      _openRemoteTerminalHere({
        ...target,
        'terminal_workspace': true,
      }, reuseWorkspace: true);
    }
  }

  void _openRemoteTerminalHere(
    Map<String, dynamic> target, {
    bool reuseWorkspace = false,
  }) {
    Navigator.of(context).popUntil((route) => route.isFirst);
    setState(() {
      _terminalDirectories = null;
      _terminalOpen = true;
      // First open for another device: no local tab beside it.
      if (!_terminalVisited) _terminalStartsRemote = true;
      _terminalVisited = true;
      _terminalPeerName = target['name'] as String?;
      _terminalPeerId =
          target['ssh_host'] == null && target['guest_session'] == null
          ? target['peer'] as String?
          : null;
    });
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted) return;
      final terminal = _terminalKey.currentState;
      if (reuseWorkspace &&
          terminal?.selectRemoteWorkspace(target['peer'] as String) == true) {
        return;
      }
      if (terminal?.selectRemote(target) == true) return;
      unawaited(terminal?.openRemote(target, leaveOnExit: true));
    });
  }

  /// Shows a page the Linux tray asked for (see LinuxShell.pages).
  Future<void> _openLinuxPage(String page) async {
    if (!mounted) return;
    DebugTrace.logScreen('Tray', page);
    Navigator.of(context).popUntil((route) => route.isFirst);
    final split = page.indexOf(':');
    final kind = split < 0 ? page : page.substring(0, split);
    final id = split < 0 ? '' : page.substring(split + 1);
    switch (kind) {
      case 'devices':
        setState(() => _terminalOpen = false);
        _selectTab(WorkspaceModule.devices);
      case 'share':
        setState(() => _terminalOpen = false);
        _selectTab(WorkspaceModule.share);
      case 'projects' || 'agents':
        setState(() => _terminalOpen = false);
        _selectTab(WorkspaceModule.agents);
      case 'chat':
        // chat:<device>|<chat> from a clicked chat alert or the tray (device empty: here).
        final bar = id.indexOf('|');
        await _openAgentAlert({
          'source': 'chat',
          'from_id': bar < 0 ? '' : id.substring(0, bar),
          'chat': bar < 0 ? id : id.substring(bar + 1),
        });
      case 'settings':
        await Navigator.push(
          context,
          MaterialPageRoute<void>(
            builder: (_) => SettingsScreen(
              core: widget.core,
              appearance: widget.appearance,
              onAppearance: _chooseAppearance,
              onNavigation: _navigationSettings,
            ),
          ),
        );
      case 'device' || 'files' || 'desktop' || 'terminal':
        if (peers.isEmpty) await _refreshQuietly();
        if (!mounted) return;
        final peer = peers
            .whereType<Map>()
            .map((p) => Map<String, dynamic>.from(p))
            .where((p) => p['id'] == id)
            .firstOrNull;
        if (peer == null) {
          _selectTab(WorkspaceModule.devices);
          return;
        }
        setState(() => _terminalOpen = false);
        if (kind != 'device' && !hasAddon(widget.core, kind)) {
          await openAddons(context, widget.core);
          return;
        }
        if (kind == 'desktop') {
          await openRemoteDesktop(
            context,
            widget.core,
            peerId: id,
            name: '${peer['name'] ?? 'Device'}',
          );
          return;
        }
        await _openPeerDetails(
          peer,
          initialAction: kind == 'device' ? null : kind,
        );
    }
  }

  Future<void> _openPeerDetails(
    Map<String, dynamic> peer, {
    String? initialAction,
  }) async {
    await Navigator.push(
      context,
      MaterialPageRoute<void>(
        builder: (_) => DeviceDetail(
          core: widget.core,
          peer: peer,
          registry: registry,
          candidates: candidates,
          initialAction: initialAction,
          initialRoute: _currentDeviceReading(peer['id']),
          initialContact: _deviceReadings[peer['id']],
        ),
      ),
    );
    if (mounted) await _refreshQuietly();
  }

  String _shortFingerprint(String? id) {
    if (id == null || id.isEmpty) {
      return '—';
    }
    if (id.length <= 20) {
      return id;
    }
    return '${id.substring(0, 12)}…${id.substring(id.length - 6)}';
  }

  Widget home() => HomeDashboard(
    core: widget.core,
    identity: identity,
    peers: peers,
    listenerState: listenerState,
    onOpenNetworks: _openConnections,
    onGoToTab: _selectTab,
    hidden: {
      ..._hidden,
      ...WorkspaceModule.values.where((m) => !_available(m)),
    },
    quickTerminals: hasAddon(widget.core, 'terminal')
        ? _quickTerminals()
        : const [],
    onOpenWorkspace:
        defaultTargetPlatform == TargetPlatform.android ||
            hasAddon(widget.core, 'terminal')
        ? _openWorkspace
        : null,
    localTerminalTabs: LocalTerminalScreenState.openTabs(widget.core)
        .where((tab) => tab == null)
        .length,
    refreshDevices: _refreshDeviceReadings,
    permissionsStatus: switch (_permissionsStatus) {
      final status? => neededPermissions(widget.core, status),
      _ => null,
    },
    onOpenPermissions: () => unawaited(_openPermissionWizard()),
  );

  Widget _homeMenu() => HomeMoreMenu(core: widget.core, peers: peers);

  /// This device's terminal (the Workspace on Android), first in Quick terminals.
  void _openWorkspace() => unawaited(() async {
    if (!await _openInTmux(null)) _openLocalTerminalHere();
  }());

  List<QuickTerminal> _quickTerminals() {
    final openTabs = LocalTerminalScreenState.openTabs(widget.core);
    final paired = <String, Map<String, dynamic>>{
      for (final peer in peers.whereType<Map>())
        if (peer['status'] == 'paired' && peer['id'] != identity?['id'])
          peer['id'] as String: Map<String, dynamic>.from(peer),
    };
    final targets = [
      ...paired.values,
      ...sshHosts.where((host) => !paired.containsKey(host['agent_peer_id'])),
    ].where((target) => groups?.isHidden('${target['id']}') != true);
    final ranked =
        targets.map((target) {
          final id = target['id'] as String;
          final isPeer = paired.containsKey(id);
          var count = 0;
          var last = 0;
          for (final key in [
            id,
            if (isPeer)
              for (final host in sshHosts)
                if (host['agent_peer_id'] == id) host['id'],
          ]) {
            final usage = _terminalUsage[key];
            if (usage is! Map) continue;
            count += (usage['count'] as num?)?.toInt() ?? 0;
            final recent = (usage['last'] as num?)?.toInt() ?? 0;
            if (recent > last) last = recent;
          }
          final reading = _currentDeviceReading(id);
          final open = openTabs.where((tab) {
            if (LocalTerminalScreenState.sameDevice(
              tab,
              isPeer ? {'peer': id} : {'ssh_host': id},
            )) {
              return true;
            }
            return isPeer &&
                sshHosts.any(
                  (host) =>
                      host['agent_peer_id'] == id &&
                      LocalTerminalScreenState.sameDevice(tab, {
                        'ssh_host': host['id'],
                      }),
                );
          }).length;
          return (
            target: target,
            isPeer: isPeer,
            reading: reading,
            count: count,
            last: last,
            open: open,
          );
        }).toList()..sort((a, b) {
          // Terminals that are open now come first, so they can be resumed or closed.
          final open = (b.open > 0 ? 1 : 0).compareTo(a.open > 0 ? 1 : 0);
          if (open != 0) return open;
          final count = b.count.compareTo(a.count);
          if (count != 0) return count;
          final last = b.last.compareTo(a.last);
          if (last != 0) return last;
          if ((a.reading == null) != (b.reading == null)) {
            return a.reading == null ? 1 : -1;
          }
          return '${a.target['name']}'.compareTo('${b.target['name']}');
        });
    final openCount = ranked.where((item) => item.open > 0).length;
    final shown = ranked.take(openCount > 2 ? openCount : 2);
    return [
      for (final item in shown)
        QuickTerminal(
          id: item.target['id'] as String,
          name: '${item.target['name']}',
          connection: item.isPeer
              ? _pairedConnectionLabel(
                  item.reading ??
                      (_deviceReadings[item.target['id']]?['status'] ==
                              'sleeping'
                          ? _deviceReadings[item.target['id']]
                          : null),
                  unreachable:
                      _lastDeviceNetwork == _deviceNetwork &&
                      _unreachableDevices.contains(item.target['id']),
                )
              : switch (item.target['transport']) {
                  'tailnet' => 'Tailscale SSH',
                  'wireguard' => 'WireGuard SSH',
                  'adb' => 'SSH over USB',
                  'direct' => 'Direct SSH',
                  _ => 'SSH',
                },
          battery: _peerBattery(item.target['id']),
          lastHandshake: deviceHandshakeText(
            context,
            _deviceReadings[item.target['id']],
          ),
          openTabs: item.open,
          onOpen: () =>
              unawaited(_openQuickTerminal(item.target, isPeer: item.isPeer)),
          onClose: () =>
              unawaited(_closeQuickTerminal(item.target, item.isPeer)),
          waking: item.isPeer && _wakingDevices.contains(item.target['id']),
          wakeIcon:
              item.isPeer &&
              _needsWakeIcon(
                _deviceReadings[item.target['id']],
                peer: item.target,
                unreachable:
                    _lastDeviceNetwork == _deviceNetwork &&
                    _unreachableDevices.contains(item.target['id']),
              ),
          onWake: item.isPeer
              ? () => unawaited(_wakeDevice(item.target))
              : null,
        ),
    ];
  }

  /// Ends the open terminal tabs to a Quick terminals device.
  Future<void> _closeQuickTerminal(
    Map<String, dynamic> target,
    bool isPeer,
  ) async {
    final terminal = _terminalKey.currentState;
    if (terminal == null) return;
    final id = target['id'] as String;
    await terminal.closeRemote(isPeer ? {'peer': id} : {'ssh_host': id});
    if (isPeer) {
      for (final host in sshHosts) {
        if (host['agent_peer_id'] == id) {
          await terminal.closeRemote({'ssh_host': host['id']});
        }
      }
    }
    if (mounted) setState(() {});
  }

  /// A quick terminal opens the terminal itself, the way the device page's Terminal button
  /// does, without showing that page. Only a paired device that cannot be reached, or that
  /// offers no SSH, opens its page, which finds a route and says what is missing.
  /// Opens a terminal to the paired device an agent alert came from.
  Future<void> _openAgentAlert(Map<String, dynamic> alert) async {
    if ('${alert['agent'] ?? ''}'.isNotEmpty || alert['source'] == 'chat') {
      // An agent alert or an agent chat: both are answered on the Agents tab, which opens
      // the chat itself when the alert names one.
      final chat = '${alert['chat'] ?? ''}';
      final from = '${alert['from_id'] ?? ''}';
      if (chat.isNotEmpty) {
        chatOpenRequests.value = ChatOpenRequest(
          from.isEmpty ? null : from,
          chat,
        );
      }
      Navigator.of(context).popUntil((route) => route.isFirst);
      setState(() => _terminalOpen = false);
      _selectTab(WorkspaceModule.agents);
      return;
    }
    final from = '${alert['from_id'] ?? ''}';
    if (peers.isEmpty) await _refreshQuietly();
    if (!mounted) return;
    final peer = peers
        .whereType<Map>()
        .where((p) => p['id'] == from)
        .firstOrNull;
    if (peer == null || peer['status'] != 'paired') {
      ScaffoldMessenger.maybeOf(context)?.showSnackBar(
        SnackBar(
          content: Text(
            '${alert['from'] ?? 'That device'} is no longer paired with this one.',
          ),
        ),
      );
      return;
    }
    await _openQuickTerminal(Map<String, dynamic>.from(peer), isPeer: true);
  }

  Future<void> _openQuickTerminal(
    Map<String, dynamic> target, {
    required bool isPeer,
  }) async {
    void openHost(Map host) =>
        _openRemoteTerminal({'ssh_host': host['id'], 'name': host['name']});
    final id = target['id'] as String;
    // A terminal to this device is already open: go back to it instead of a second one.
    final open = LocalTerminalScreenState.openTabs(widget.core)
        .where(
          (tab) => LocalTerminalScreenState.sameDevice(
            tab,
            isPeer ? {'peer': id} : {'ssh_host': id},
          ),
        )
        .firstOrNull;
    if (open != null) return _openRemoteTerminalHere(open);
    if (!isPeer) return openHost(target);
    var method = 'auto';
    try {
      final saved = await widget.core.run(['peer-ssh-method', id]);
      if (saved is Map) method = '${saved['method'] ?? 'auto'}';
    } catch (_) {}
    final hosts = [
      for (final host in sshHosts)
        if (host['agent_peer_id'] == id) host,
    ];
    if (method.startsWith('ssh:')) {
      final host = hosts.where((h) => 'ssh:${h['id']}' == method).firstOrNull;
      if (host != null) return openHost(host);
    }
    var reading = _currentDeviceReading(id);
    if (reading == null) {
      try {
        reading = await _probeDeviceReading(id, force: false);
      } catch (_) {}
    }
    if (!mounted) return;
    final features = reading?['features'];
    if (reading != null &&
        features is List &&
        features.contains('agent-ssh-v1')) {
      _openRemoteTerminal({'peer': id, 'name': '${target['name']}'});
      return;
    }
    if (method == 'auto' && hosts.length == 1) return openHost(hosts.single);
    if (reading == null || reading['status'] == 'sleeping') {
      // No answer right now: open the terminal on the saved route anyway; it shows its own
      // connection progress and reconnects, instead of a detour through the device page.
      _openRemoteTerminal({'peer': id, 'name': '${target['name']}'});
      return;
    }
    await _openPeerDetails(target, initialAction: 'terminal');
  }

  DeviceBattery? _peerBattery(Object? id) {
    final caps = _currentDeviceReading(id)?['capabilities'];
    return DeviceBattery.from(caps is Map ? caps['battery'] : null);
  }

  String _pairedConnectionLabel(Map? reading, {bool unreachable = false}) {
    if (reading?['status'] == 'sleeping') return 'Sleeping or offline';
    if (reading?['status'] == 'unverified') {
      if (unreachable) return 'Not reachable';
      return reading?['last_handshake_transport'] == 'relay'
          ? 'Off this LAN'
          : 'Route unverified';
    }
    if (reading == null) {
      return unreachable ? 'Not reachable' : 'Route unverified';
    }
    final caps = reading['capabilities'];
    final link = caps is Map ? caps['link'] : null;
    final kinds = {widget.core.network?['kind'], if (link is Map) link['kind']};
    final iface = '${reading['interface'] ?? ''}';
    final transport =
        reading['transport'] ??
        (reading['status'] == 'online'
            ? reading['last_handshake_transport']
            : null);
    return switch (transport) {
      'lan' || 'direct-lan-v1'
          when iface.startsWith('eth') || iface.startsWith('en') =>
        'Ethernet',
      'lan' ||
      'direct-lan-v1' when kinds.contains('hotspot') => 'Wi-Fi hotspot',
      'lan' ||
      'direct-lan-v1' when kinds.contains('wifi_direct') => 'Wi-Fi Direct',
      'lan' ||
      'direct-lan-v1' when kinds.contains('usb_net') => 'USB tethering',
      'lan' || 'direct-lan-v1' => 'Direct TCP',
      'tailnet' || 'tailscaled-v1' || 'tsnet-v1' => 'Tailscale',
      'wireguard' || 'wireguard-v1' => 'WireGuard',
      'relay' => 'Covey relay',
      'adb' => 'ADB over USB',
      'ssh' => 'SSH tunnel',
      _ => pluginLinkName(transport) ?? 'Route unverified',
    };
  }

  Future<void> _openSshHost([Map<String, dynamic>? host]) async {
    final beforeIds = sshHosts.map((h) => '${h['id'] ?? ''}').toSet();
    final upgraded = await Navigator.push<bool>(
      context,
      MaterialPageRoute(
        builder: (_) => SshHostScreen(core: widget.core, host: host),
      ),
    );
    await refreshPeers();
    if (!mounted) return;
    setState(() {
      if (upgraded == true) {
        _devicesTab = 0;
      } else {
        final afterIds = sshHosts.map((h) => '${h['id'] ?? ''}').toSet();
        if (afterIds.difference(beforeIds).isNotEmpty) {
          _devicesTab = 1;
        }
      }
    });
    // A newly saved SSH-only device is placed in a group too.
    for (final h in sshHosts) {
      final id = '${h['id'] ?? ''}';
      if (id.isEmpty || beforeIds.contains(id) || !mounted) continue;
      if (groups?.members.containsKey(id) == true) continue;
      await askDeviceGroup(
        context,
        widget.core,
        deviceId: id,
        deviceName: '${h['name']}',
      );
    }
    if (mounted) await refreshPeers();
  }

  Future<void> _openSshBootstrap([Map<String, dynamic>? savedHost]) async {
    final added = await showDialog<bool>(
      context: context,
      barrierDismissible: false,
      builder: (_) => SshBootstrapDialog(
        core: widget.core,
        compactSetup: true,
        initialHost: savedHost?['host'] as String?,
        initialPort: (savedHost?['port'] as num?)?.toInt(),
        initialUser: savedHost?['user'] as String?,
        initialServiceUser: savedHost?['agent_service_user'] as String?,
        initialExpectedHostKey: savedHost?['expected_host_key'] as String?,
        initialTransport: savedHost?['transport'] as String?,
        associateSshHostId: savedHost?['id'] as String?,
      ),
    );
    if (added == true) {
      await refreshPeers();
      if (mounted) {
        setState(() => _devicesTab = 0);
      }
    }
  }

  Future<String?> _deviceChoices(
    String title,
    List<(String, IconData, String, String?)> choices,
  ) => showModalBottomSheet<String>(
    context: context,
    builder: (sheet) => SafeArea(
      child: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 16, 16, 4),
              child: Text(title, style: Theme.of(sheet).textTheme.titleMedium),
            ),
            for (final (id, icon, label, subtitle) in choices)
              ListTile(
                key: ValueKey(id),
                leading: Icon(icon),
                title: Text(label),
                subtitle: subtitle == null ? null : Text(subtitle),
                onTap: () => Navigator.pop(sheet, id),
              ),
          ],
        ),
      ),
    ),
  );

  Future<void> _addDevice() async {
    // One flat list: invitations first, then agents and SSH.
    final choice = await _deviceChoices('Add a device', [
      const (
        'add-device-scan-invite',
        Icons.qr_code_scanner,
        'Scan or enter invitation',
        null,
      ),
      const (
        'add-device-show-invite',
        Icons.qr_code,
        'Show my invitation',
        null,
      ),
      const (
        'add-device-agent',
        Icons.devices,
        'Nearby Covey agent',
        'Pair with an agent already running',
      ),
      if (hasAddon(widget.core, 'setup'))
        const (
          'add-device-ssh-agent',
          Icons.dns_outlined,
          'Install over SSH',
          'Set up Covey on a computer or phone',
        ),
      if (hasAddon(widget.core, 'terminal'))
        const (
          'add-device-ssh-only',
          Icons.terminal,
          'SSH-only device',
          'Save a login, no Covey needed',
        ),
    ]);
    if (!mounted) return;
    switch (choice) {
      case 'add-device-scan-invite':
        await _pairWithInvitation();
      case 'add-device-show-invite':
        await _createInvitation();
      case 'add-device-agent':
        await _addRunningAgent();
      case 'add-device-ssh-agent':
        await _openSshBootstrap();
      case 'add-device-ssh-only':
        await _openSshHost();
    }
  }

  Future<void> _addRunningAgent() async {
    final known = {identity?['id'], for (final peer in peers) peer['id']};
    final nearby = <String, Map<String, dynamic>>{};
    for (final candidate in candidates.whereType<Map<String, dynamic>>()) {
      final id = candidate['device_id'];
      if (id is String && !known.contains(id)) {
        nearby.putIfAbsent(id, () => candidate);
      }
    }
    if (nearby.isNotEmpty) {
      final choice = await _deviceChoices('Running agents', [
        for (final entry in nearby.entries)
          (
            entry.key,
            Icons.devices,
            '${entry.value['device_name'] ?? entry.value['endpoint']}',
            null,
          ),
        ('invitation', Icons.qr_code_scanner, 'Use an invitation', null),
      ]);
      if (!mounted || choice == null) return;
      final candidate = nearby[choice];
      if (candidate != null) {
        await _pairNearby(choice, candidate);
        return;
      }
    }
    await _pairWithInvitation(agent: true);
  }

  Widget devices() {
    final allActive = peers.where((p) => p['status'] != 'revoked').toList();
    final hiddenPeers = allActive
        .where((p) => groups?.isHidden('${p['id']}') == true)
        .toList();
    final activePeers = allActive
        .where((p) => groups?.isHidden('${p['id']}') != true)
        .toList();
    final revokedPeers = peers.where((p) => p['status'] == 'revoked').toList();
    final pairedIds = {
      for (final peer in allActive)
        if (peer['status'] == 'paired') peer['id'],
    };
    final allSshHosts = sshHosts
        .where((h) => !pairedIds.contains(h['agent_peer_id']))
        .toList();
    final hiddenSshHosts = allSshHosts
        .where((h) => groups?.isHidden('${h['id']}') == true)
        .toList();
    final standaloneSshHosts = allSshHosts
        .where((h) => groups?.isHidden('${h['id']}') != true)
        .toList();
    final knownIds = {identity?['id'], for (final peer in peers) peer['id']};
    final nearby = <String, Map<String, dynamic>>{};
    for (final candidate in candidates.whereType<Map<String, dynamic>>()) {
      final id = candidate['device_id'];
      if (id is String && !knownIds.contains(id)) {
        nearby.putIfAbsent(id, () => candidate);
      }
    }
    final sshLogins =
        hasAddon(widget.core, 'terminal') ||
        hasAddon(widget.core, 'setup') && allSshHosts.isNotEmpty;
    return RefreshIndicator(
      onRefresh: () async {
        await refreshPeers();
        await _refreshDeviceReadings(force: true);
      },
      child: ListView(
        padding: const EdgeInsets.all(24),
        children: [
          Wrap(
            spacing: 12,
            runSpacing: 12,
            children: [
              FilledButton.icon(
                key: const ValueKey('devices-add-device-button'),
                onPressed: busy ? null : _addDevice,
                icon: const Icon(Icons.add),
                label: const Text('Add Device'),
              ),
              OutlinedButton.icon(
                key: const ValueKey('devices-access-button'),
                onPressed: busy
                    ? null
                    : () async {
                        await Navigator.push<void>(
                          context,
                          MaterialPageRoute(
                            builder: (_) => AccessScreen(core: widget.core),
                          ),
                        );
                        if (mounted) await _refreshQuietly();
                      },
                icon: const Icon(Icons.security_outlined),
                label: const Text('Access'),
              ),
            ],
          ),
          const SizedBox(height: 16),
          // Saved SSH logins open with Remote terminal, or take Covey through Set up over SSH.
          if (sshLogins)
            SegmentedButton<int>(
              key: const ValueKey('devices-section-tabs'),
              segments: [
                const ButtonSegment<int>(
                  value: 0,
                  icon: Icon(Icons.devices_outlined),
                  label: Text('Direct'),
                ),
                ButtonSegment<int>(
                  value: 1,
                  icon: const Icon(Icons.terminal),
                  label: Text(
                    standaloneSshHosts.isEmpty
                        ? 'SSH'
                        : 'SSH (${standaloneSshHosts.length})',
                  ),
                ),
              ],
              selected: {_devicesTab},
              onSelectionChanged: (sel) =>
                  setState(() => _devicesTab = sel.first),
            ),
          if (sshLogins) const SizedBox(height: 20),
          if (_devicesTab == 0 || !sshLogins) ...[
            if (activePeers.isNotEmpty)
              Text(
                'Covey devices',
                style: Theme.of(context).textTheme.titleMedium,
              ),
            ...activePeers.map(_peerCard),
            if (hiddenPeers.isNotEmpty)
              ExpansionTile(
                key: const ValueKey('devices-hidden'),
                tilePadding: EdgeInsets.zero,
                leading: const Icon(Icons.visibility_off_outlined),
                title: Text('Hidden devices (${hiddenPeers.length})'),
                children: hiddenPeers.map(_peerCard).toList(),
              ),
            if (activePeers.isEmpty && hiddenPeers.isEmpty && nearby.isEmpty)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 24),
                child: Text('No devices yet. Tap Add Device to pair one.'),
              ),
            if (nearby.isNotEmpty) ...[
              const SizedBox(height: 24),
              Text(
                'Nearby Covey devices',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              for (final entry in nearby.entries)
                ListTile(
                  key: ValueKey('nearby-device-${entry.key}'),
                  leading: const Icon(Icons.wifi),
                  title: Text(
                    entry.value['device_name'] as String? ?? 'Covey device',
                  ),
                  subtitle: Text(
                    '${entry.value['endpoint']} · Unpaired · ${entry.key.length >= 8 ? entry.key.substring(0, 8) : entry.key}',
                  ),
                  trailing: const Icon(Icons.chevron_right),
                  onTap: busy
                      ? null
                      : () => _pairNearby(entry.key, entry.value),
                ),
            ],
            if (revokedPeers.isNotEmpty) ...[
              const SizedBox(height: 24),
              const Divider(),
              const SizedBox(height: 8),
              Text(
                'Revoked devices (${revokedPeers.length})',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 8),
              ...revokedPeers.map(_peerCard),
            ],
          ] else ...[
            if (standaloneSshHosts.isNotEmpty) ...[
              Text(
                'SSH devices',
                style: Theme.of(context).textTheme.titleMedium,
              ),
              const SizedBox(height: 8),
              for (final host in standaloneSshHosts) _sshHostCard(host),
            ] else if (hiddenSshHosts.isEmpty)
              const Padding(
                padding: EdgeInsets.symmetric(vertical: 24),
                child: Text(
                  'No SSH devices yet. Add one with Add Device → SSH-only device.',
                ),
              ),
            if (hiddenSshHosts.isNotEmpty)
              ExpansionTile(
                key: const ValueKey('ssh-hidden'),
                tilePadding: EdgeInsets.zero,
                leading: const Icon(Icons.visibility_off_outlined),
                title: Text('Hidden devices (${hiddenSshHosts.length})'),
                children: hiddenSshHosts.map(_sshHostCard).toList(),
              ),
          ],
        ],
      ),
    );
  }

  Widget _sshHostCard(Map<String, dynamic> host) => Card(
    key: ValueKey('ssh-device-card-${host['id'] ?? host['host']}'),
    child: ListTile(
      leading: const Icon(Icons.terminal),
      title: Text('${host['name']}'),
      subtitle: Text(
        '${host['user']}@${host['host']}:${host['port']}'
        '${(host['transport'] ?? '').toString().isNotEmpty ? ' · ${host['transport']}' : ''}',
      ),
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (hasAddon(widget.core, 'setup'))
            TextButton.icon(
              key: ValueKey('ssh-device-upgrade-${host['id'] ?? host['host']}'),
              onPressed: busy ? null : () => _openSshBootstrap(host),
              icon: const Icon(Icons.upgrade, size: 18),
              label: const Text('Upgrade'),
            ),
          const Icon(Icons.chevron_right),
        ],
      ),
      onTap: () => _openSshHost(host),
    ),
  );

  String _peerName(String id) {
    for (final p in peers) {
      if (p['id'] == id) return '${p['name']}';
    }
    return 'a paired device';
  }

  Widget _peerCard(dynamic p) {
    final serverAgent = isServerAgent(p, reading: _deviceReadings[p['id']]);
    return Card(
      child: ListTile(
        leading: Icon(
          p['status'] == 'revoked'
              ? Icons.block_outlined
              : serverAgent
              ? serverAgentIcon
              : Icons.computer,
        ),
        title: Text('${p['name']}'),
        subtitle: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            if (serverAgent)
              Text(
                serverAgentLabel,
                key: ValueKey('peer-kind-${p['id']}'),
                style: Theme.of(context).textTheme.bodySmall,
              ),
            DeviceAddresses(
              peer: Map<String, dynamic>.from(p),
              candidates: candidates,
            ),
            if (_peerBattery(p['id']) case final battery?
                when p['status'] == 'paired')
              DeviceBatteryLabel(battery),
            if (p['status'] == 'paired') ...[
              if (_deviceReadings[p['id']]?['status'] == 'sleeping')
                const Text('Sleeping or offline'),
              if (deviceHandshakeText(context, _deviceReadings[p['id']])
                  case final last?)
                Text(last, style: Theme.of(context).textTheme.bodySmall),
            ],
            if ((p['tags'] as List?)?.isNotEmpty == true)
              Padding(
                padding: const EdgeInsets.only(top: 4),
                child: Text(
                  (p['tags'] as List? ?? const []).join(' · '),
                  style: Theme.of(context).textTheme.bodySmall,
                ),
              ),
            if (groups?.of('${p['id']}') case final g?)
              Padding(
                padding: const EdgeInsets.only(top: 4),
                child: Text(
                  g.name,
                  key: ValueKey('peer-group-${p['id']}'),
                  style: Theme.of(context).textTheme.bodySmall,
                ),
              ),
            if ((p['introduced_by'] as String?)?.isNotEmpty == true)
              Padding(
                padding: const EdgeInsets.only(top: 2),
                child: Text(
                  'Introduced by ${_peerName(p['introduced_by'] as String)}',
                  style: Theme.of(context).textTheme.bodySmall,
                ),
              ),
          ],
        ),
        trailing: switch (p['status']) {
          'pending' => const Text('Approve request'),
          'outbound' => Text(
            _isWaitingForApproval(p['id'] as String)
                ? 'Waiting for approval'
                : 'Check approval',
          ),
          'paired' => Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              if (_wakingDevices.contains(p['id']))
                const Padding(
                  padding: EdgeInsets.symmetric(horizontal: 10),
                  child: SizedBox(
                    width: 18,
                    height: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  ),
                )
              else
                IconButton(
                  key: ValueKey('device-wake-${p['id']}'),
                  tooltip:
                      _needsWakeIcon(
                        _deviceReadings[p['id']],
                        peer: p is Map ? p : null,
                        unreachable:
                            _lastDeviceNetwork == _deviceNetwork &&
                            _unreachableDevices.contains(p['id']),
                      )
                      ? 'Wake and refresh link'
                      : 'Refresh link',
                  constraints: const BoxConstraints.tightFor(
                    width: 40,
                    height: 40,
                  ),
                  padding: EdgeInsets.zero,
                  icon: Icon(
                    _needsWakeIcon(
                          _deviceReadings[p['id']],
                          peer: p is Map ? p : null,
                          unreachable:
                              _lastDeviceNetwork == _deviceNetwork &&
                              _unreachableDevices.contains(p['id']),
                        )
                        ? Icons.bolt_outlined
                        : Icons.refresh,
                    size: 20,
                  ),
                  onPressed: () =>
                      unawaited(_wakeDevice(Map<String, dynamic>.from(p))),
                ),
              const Icon(Icons.chevron_right),
            ],
          ),
          _ => const Icon(Icons.chevron_right),
        },
        onTap:
            busy ||
                (p['status'] == 'outbound' &&
                    _isWaitingForApproval(p['id'] as String))
            ? null
            : () async {
                if (p['status'] == 'pending') {
                  final allow = await showDialog<bool>(
                    context: context,
                    builder: (_) => IncomingPairDialog(
                      core: widget.core,
                      peer: Map<String, dynamic>.from(p),
                    ),
                  );
                  if (allow != null) {
                    await task(() async {
                      await widget.core.run([
                        'approve',
                        p['id'] as String,
                        'all',
                        '8760h',
                        '1099511627776',
                      ]);
                      // Paired in the app: every service starts off, files only if ticked.
                      await widget.core.run([
                        'access',
                        p['id'] as String,
                        'set',
                        allow ? 'files:browse,files:read' : 'none',
                      ]);
                      await refreshPeers();
                    });
                  }
                } else if (p['status'] == 'outbound') {
                  await task(() => _finishInvitation(p['id'] as String));
                } else if (p['status'] == 'paired' ||
                    p['status'] == 'revoked') {
                  await _openPeerDetails(Map<String, dynamic>.from(p));
                }
              },
      ),
    );
  }
}
