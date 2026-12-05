import 'package:covey/core/bridge.dart';
import 'package:covey/features/agents/agents_backend.dart';
import 'package:covey/features/agents/covey_agents_directory.dart';
import 'package:covey/features/agents/agents_tab.dart';
import 'package:covey/features/agents/ui/diff_view.dart';
import 'package:covey/features/agents/ui/markdown.dart';
import 'package:covey/features/agents/ui/thread_screen.dart';
import 'package:covey/features/agents/ui/timeline.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'fakes/fake_agents.dart';

final _now = DateTime.utc(2026, 12, 2, 8, 0);

Widget _app(Widget child, {ThemeMode mode = ThemeMode.light}) => MaterialApp(
  theme: ThemeData(useMaterial3: true),
  darkTheme: ThemeData(useMaterial3: true, brightness: Brightness.dark),
  themeMode: mode,
  builder: (context, child) => MediaQuery(
    data: MediaQuery.of(context).copyWith(disableAnimations: true),
    child: child!,
  ),
  home: Scaffold(body: child),
);

void _phone(WidgetTester tester) {
  tester.view.physicalSize = const Size(420, 900);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
}

const _claude = AgentProvider(
  id: 'claudeAgent',
  label: 'Claude',
  installed: true,
  ready: true,
  version: '2.1.334',
  models: [
    AgentModel(id: 'opus', label: 'Opus', efforts: ['low', 'high']),
    AgentModel(id: 'sonnet', label: 'Sonnet'),
  ],
  defaultModel: 'opus',
);

const _agy = AgentProvider(
  id: 'antigravity',
  label: 'Antigravity',
  installed: true,
  ready: false,
  message: 'Sign in required',
);

AgentThreadSummary _summary(
  String id,
  AgentThreadStatus status, {
  String providerId = 'claudeAgent',
  Duration ago = const Duration(minutes: 5),
}) => AgentThreadSummary(
  id: id,
  title: 'Thread $id',
  providerId: providerId,
  status: status,
  projectName: 'covey',
  model: 'opus',
  updatedAt: _now.subtract(ago),
);

AgentThreadState _state(
  String id,
  AgentThreadStatus status,
  List<AgentItem> items,
) => AgentThreadState(
  summary: _summary(id, status),
  items: items,
  cwd: '/home/u/covey',
);

Future<void> _pumpThread(
  WidgetTester tester,
  FakeAgentsBackend backend,
  String id,
) async {
  _phone(tester);
  await tester.pumpWidget(
    _app(AgentThreadScreen(backend: backend, threadId: id, hostName: 'Laptop')),
  );
  await tester.pump();
  await tester.pump();
}

/// A core that answers every command with `{}`, like the app's widget-test FakeCore.
class _EmptyCore implements CoreBridge {
  final calls = <List<String>>[];

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    calls.add(arguments);
    return <String, dynamic>{};
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

/// Opening the host fails once, as when the directory cannot reach the gateway yet.
class _OpenFailsOnceDirectory extends FakeAgentsDirectory {
  _OpenFailsOnceDirectory({super.backends});
  bool _failed = false;

  @override
  AgentsBackend open(AgentHost host) {
    if (!_failed) {
      _failed = true;
      throw StateError('gateway not ready');
    }
    return super.open(host);
  }
}

/// Answers `t3 gateway` with a token the test can change, and no hosts.
class _GatewayCore implements CoreBridge {
  String token = 'first';

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    if (arguments.length == 2 && arguments[1] == 'gateway') {
      return {'url': 'http://127.0.0.1:4000/', 'token': token};
    }
    return {'hosts': <Object>[]};
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  group('Agents home', () {
    testWidgets(
      'Covey directory over a core without agent support explains it',
      (tester) async {
        _phone(tester);
        final core = _EmptyCore();
        await tester.pumpWidget(
          _app(AgentsTab(directory: CoveyAgentsDirectory(core))),
        );
        await tester.pumpAndSettle();
        expect(core.calls.first, ['t3', 'gateway']);
        expect(
          find.byKey(const ValueKey('agents-hosts-error')),
          findsOneWidget,
        );
        expect(find.textContaining('unexpected reply'), findsOneWidget);
        expect(find.byType(CircularProgressIndicator), findsNothing);
      },
    );

    testWidgets('a restarted agent replaces the backends opened before', (
      tester,
    ) async {
      _phone(tester);
      final first = FakeAgentsBackend(
        providerList: const [_claude],
        threadList: [_summary('a', AgentThreadStatus.idle)],
      );
      final dir = FakeEpochDirectory(backends: {'local': first});
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      expect(find.text('Thread a'), findsOneWidget);

      // The agent restarted: a new gateway, so the old backend is useless.
      dir.epoch++;
      dir.backends['local'] = FakeAgentsBackend(
        providerList: const [_claude],
        threadList: [_summary('z', AgentThreadStatus.idle)],
      );
      await tester.tap(find.byKey(const ValueKey('agents-refresh')));
      await tester.pumpAndSettle();
      expect(first.closed, isTrue);
      expect(find.text('Thread z'), findsOneWidget);
    });

    testWidgets('a host that fails to open can be retried', (tester) async {
      _phone(tester);
      final dir = _OpenFailsOnceDirectory(
        backends: {
          'local': FakeAgentsBackend(providerList: const [_claude]),
        },
      );
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('agents-connect-error')),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('agents-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-connect-error')), findsNothing);
      expect(find.byKey(const ValueKey('agents-no-threads')), findsOneWidget);
    });

    testWidgets('the Covey directory notices a new gateway', (tester) async {
      final core = _GatewayCore();
      final dir = CoveyAgentsDirectory(core);
      await dir.hosts();
      await dir.hosts();
      expect(dir.epoch, 0);
      core.token = 'restarted';
      await dir.hosts();
      expect(dir.epoch, 1);
    });

    testWidgets('the local device can be selected when host discovery fails', (
      tester,
    ) async {
      _phone(tester);
      final dir = FakeAgentsDirectory(
        hosts: const [
          AgentHost(deviceId: 'laptop', name: 'Laptop', available: true),
          AgentHost(deviceId: 'local', name: 'This phone', available: true),
        ],
        hostsError: StateError('gateway not running'),
      );
      await tester.pumpWidget(
        _app(
          AgentsTab(
            directory: dir,
            localDeviceName: 'POCO X6 Pro 5G',
            clock: () => _now,
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-hosts-error')), findsOneWidget);
      expect(find.text('Agents are unavailable'), findsOneWidget);
      expect(find.textContaining('gateway not running'), findsOneWidget);
      expect(find.byType(CircularProgressIndicator), findsNothing);
      expect(find.byKey(const ValueKey('agents-new-thread')), findsNothing);
      final switcher = find.byKey(const ValueKey('agents-host-switcher'));
      expect(find.text('POCO X6 Pro 5G (this device)'), findsOneWidget);
      await tester.tap(switcher);
      await tester.pumpAndSettle();
      final local = find.byKey(const ValueKey('agents-host-local'));
      expect(local, findsOneWidget);
      expect(find.text('Local agent unavailable'), findsOneWidget);
      await tester.tap(local);
      await tester.pumpAndSettle();
      expect(local, findsNothing);
      expect(dir.opened, isEmpty);

      dir.hostsError = null;
      dir.backends['local'] = FakeAgentsBackend(providerList: const [_claude]);
      await tester.tap(find.byKey(const ValueKey('agents-retry')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-hosts-error')), findsNothing);
      expect(find.byKey(const ValueKey('agents-no-threads')), findsOneWidget);
      expect(find.text('This phone'), findsOneWidget);
      expect(dir.opened, ['local']);
    });

    testWidgets('host switcher shows reasons and switches backends', (
      tester,
    ) async {
      _phone(tester);
      final dir = FakeAgentsDirectory(
        hosts: const [
          AgentHost(deviceId: 'local', name: 'This phone', available: true),
          AgentHost(
            deviceId: 'laptop',
            name: 'Laptop',
            available: true,
            detail: 'LAN',
          ),
          AgentHost(
            deviceId: 'desk',
            name: 'Desktop',
            detail: 'No agent server answered',
          ),
        ],
        backends: {
          'local': FakeAgentsBackend(
            providerList: const [_claude],
            threadList: [_summary('a', AgentThreadStatus.idle)],
          ),
          'laptop': FakeAgentsBackend(
            providerList: const [_claude],
            threadList: [_summary('b', AgentThreadStatus.idle)],
          ),
        },
      );
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      expect(find.text('Thread a'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('agents-host-switcher')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-host-desk')), findsOneWidget);
      expect(find.text('No agent server answered'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agents-host-laptop')));
      await tester.pumpAndSettle();
      expect(dir.opened, contains('laptop'));
      expect(find.text('Thread b'), findsOneWidget);
      expect(find.text('Thread a'), findsNothing);

      await tester.tap(find.byKey(const ValueKey('agents-host-switcher')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agents-host-desk')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('agents-host-unavailable')),
        findsOneWidget,
      );
      expect(
        find.textContaining('Agents are not available on Desktop'),
        findsOneWidget,
      );
      expect(find.textContaining('t3 serve'), findsNothing);
      expect(find.textContaining('curl'), findsNothing);
      expect(dir.opened, isNot(contains('desk')));
    });

    testWidgets(
      'an unshared host says what to do on that device, with no commands',
      (tester) async {
        _phone(tester);
        final dir = FakeAgentsDirectory(
          hosts: const [
            AgentHost(
              deviceId: 'laptop',
              name: 'Laptop',
              detail: 'agents not shared by that device',
            ),
          ],
        );
        await tester.pumpWidget(
          _app(AgentsTab(directory: dir, clock: () => _now)),
        );
        await tester.pumpAndSettle();
        expect(find.text('Laptop has not shared its agents'), findsOneWidget);
        expect(
          find.textContaining('Share with paired devices'),
          findsOneWidget,
        );
        expect(find.textContaining('t3'), findsNothing);
        expect(find.textContaining('curl'), findsNothing);
      },
    );

    testWidgets('this device can share its agents from Manage', (tester) async {
      _phone(tester);
      final backend = FakeSetupBackend(
        state: const AgentSetup(
          enabled: false,
          os: 'linux',
          terminalReady: true,
          providers: [
            AgentProviderSetup(
              id: 'qwen',
              label: 'Qwen Code',
              enabled: false,
              installed: false,
              installable: true,
            ),
          ],
        ),
      );
      final dir = FakePreparingDirectory(backends: {'local': backend});
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agents-manage-empty')));
      await tester.pumpAndSettle();
      expect(
        tester
            .widget<SwitchListTile>(
              find.byKey(const ValueKey('agents-share-switch')),
            )
            .value,
        isFalse,
      );
      await tester.tap(find.byKey(const ValueKey('agents-share-switch')));
      await tester.pumpAndSettle();
      expect(dir.sharingCalls, [true]);
    });

    testWidgets(
      'backgrounding the app stops the live streams; returning resumes',
      (tester) async {
        _phone(tester);
        final backend = FakeAgentsBackend(
          providerList: const [_claude],
          threadList: [_summary('a', AgentThreadStatus.idle)],
        );
        final dir = FakeAgentsDirectory(
          hosts: const [
            AgentHost(deviceId: 'local', name: 'This phone', available: true),
          ],
          backends: {'local': backend},
        );
        await tester.pumpWidget(
          _app(AgentsTab(directory: dir, clock: () => _now)),
        );
        await tester.pumpAndSettle();
        tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.paused);
        expect(backend.activeCalls, [false]);
        tester.binding.handleAppLifecycleStateChanged(
          AppLifecycleState.resumed,
        );
        expect(backend.activeCalls, [false, true]);
      },
    );

    testWidgets('the thread list stream stops while a thread is open', (
      tester,
    ) async {
      _phone(tester);
      final backend = FakeAgentsBackend(
        providerList: const [_claude],
        threadList: [_summary('a', AgentThreadStatus.idle)],
        states: {'a': _state('a', AgentThreadStatus.idle, const [])},
      );
      final dir = FakeAgentsDirectory(backends: {'local': backend});
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      expect(backend.threadListeners, 1);
      await tester.tap(find.byKey(const ValueKey('agents-thread-a')));
      await tester.pumpAndSettle();
      expect(backend.threadListeners, 0);
      expect(backend.watchers('a'), 1);
      await tester.pageBack();
      await tester.pumpAndSettle();
      expect(backend.threadListeners, 1);
      expect(backend.watchers('a'), 0);
      expect(find.byKey(const ValueKey('agents-thread-a')), findsOneWidget);
    });

    testWidgets('sessions started outside Covey can be continued here', (
      tester,
    ) async {
      _phone(tester);
      final backend = FakeExternalBackend(
        providerList: const [_claude],
        threadList: [_summary('a', AgentThreadStatus.idle)],
        external: [
          AgentExternalSession(
            providerId: _claude.id,
            sessionId: 'live',
            cwd: '/home/u/covey',
            title: 'Fix the relay',
            updatedAt: _now,
            active: true,
          ),
          AgentExternalSession(
            providerId: _claude.id,
            sessionId: 'old',
            cwd: '/home/u/notes',
            title: 'Write notes',
            updatedAt: _now.subtract(const Duration(days: 2)),
          ),
        ],
      );
      final dir = FakeAgentsDirectory(backends: {'local': backend});
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      double y(Key key) => tester.getTopLeft(find.byKey(key)).dy;
      // Open ones first, then Covey's threads, then the earlier ones (collapsed).
      expect(
        y(const ValueKey('agents-group-external-active')),
        lessThan(y(const ValueKey('agents-thread-a'))),
      );
      expect(
        y(const ValueKey('agents-thread-a')),
        lessThan(y(const ValueKey('agents-group-external'))),
      );
      expect(
        find.byKey(ValueKey('agents-external-${_claude.id}-old')),
        findsNothing,
      );
      await tester.tap(find.byKey(const ValueKey('agents-group-external')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(ValueKey('agents-external-${_claude.id}-old')),
        findsOneWidget,
      );

      // A session still open elsewhere asks first.
      await tester.tap(
        find.byKey(ValueKey('agents-external-${_claude.id}-live')),
      );
      await tester.pumpAndSettle();
      expect(find.text('Still open on that device'), findsOneWidget);
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(backend.continued, isEmpty);
      await tester.tap(
        find.byKey(ValueKey('agents-external-${_claude.id}-live')),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agents-external-continue')));
      await tester.pumpAndSettle();
      expect(backend.continued, ['live']);
      expect(backend.watchers('cont-live'), 1, reason: 'the thread opens');
      await tester.pageBack();
      await tester.pumpAndSettle();
      expect(
        find.byKey(ValueKey('agents-external-${_claude.id}-live')),
        findsNothing,
      );
    });

    testWidgets('Manage offers the shell\'s launch command for an agent', (
      tester,
    ) async {
      _phone(tester);
      final backend = FakeSetupBackend(
        state: const AgentSetup(
          enabled: true,
          os: 'linux',
          terminalReady: true,
          providers: [
            AgentProviderSetup(
              id: 'claude',
              label: 'Claude',
              enabled: true,
              installed: true,
              installable: true,
              launchTool: 'claude',
              launchSuggestion: '/home/u/.local/bin/ch launch --',
              launchEditable: true,
            ),
          ],
        ),
      );
      final dir = FakePreparingDirectory(backends: {'local': backend});
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agents-manage')));
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('agents-launch-suggestion-claude')),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('agents-launch-use-claude')));
      await tester.pumpAndSettle();
      expect(backend.setupCalls.last, [
        'update',
        null,
        null,
        {'claude': '/home/u/.local/bin/ch launch --'},
      ]);
    });

    testWidgets('a muted agent shows a bell-off mark in the list', (
      tester,
    ) async {
      _phone(tester);
      final dir = FakeAgentsDirectory(
        hosts: const [
          AgentHost(deviceId: 'local', name: 'This phone', available: true),
        ],
        backends: {
          'local': FakeAgentsBackend(
            providerList: const [_claude],
            threadList: [
              _summary('a', AgentThreadStatus.idle).withMuted(true),
              _summary('b', AgentThreadStatus.idle),
            ],
          ),
        },
      );
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-muted-a')), findsOneWidget);
      expect(find.byKey(const ValueKey('agents-muted-b')), findsNothing);
    });

    testWidgets('Manage agents turns agents on and installs a provider', (
      tester,
    ) async {
      _phone(tester);
      final backend = FakeSetupBackend(
        state: const AgentSetup(
          enabled: false,
          os: 'android',
          terminalReady: false,
          providers: [
            AgentProviderSetup(
              id: 'qwen',
              label: 'Qwen Code',
              enabled: false,
              installed: false,
              installable: true,
              note: 'Covey sets up its terminal first',
            ),
            AgentProviderSetup(
              id: 'claude',
              label: 'Claude',
              enabled: false,
              installed: false,
              installable: false,
              note: 'Claude Code has no Android build yet',
            ),
          ],
        ),
      );
      final dir = FakePreparingDirectory(backends: {'local': backend});
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-none-on')), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('agents-manage-empty')));
      await tester.pumpAndSettle();
      expect(find.text('Claude Code has no Android build yet'), findsOneWidget);
      final claudeSwitch = tester.widget<Switch>(
        find.byKey(const ValueKey('agents-setup-provider-claude')),
      );
      expect(claudeSwitch.onChanged, isNull);
      // Provider switches wait for agents to be on.
      expect(
        tester
            .widget<Switch>(
              find.byKey(const ValueKey('agents-setup-provider-qwen')),
            )
            .onChanged,
        isNull,
      );

      await tester.tap(find.byKey(const ValueKey('agents-setup-enabled')));
      await tester.pumpAndSettle();
      expect(backend.setupCalls.last, ['update', true, null]);

      await tester.tap(
        find.byKey(const ValueKey('agents-setup-provider-qwen')),
      );
      await tester.pump();
      await tester.pump();
      expect(dir.prepared, 1, reason: 'Termux is set up before installing');
      expect(backend.setupCalls.last, [
        'update',
        null,
        {'qwen': true},
      ]);
      expect(
        find.text('Installing… Install @qwen-code/qwen-code'),
        findsOneWidget,
      );

      await tester.pump(const Duration(seconds: 2));
      await tester.pump();
      expect(
        tester
            .widget<Text>(
              find.byKey(const ValueKey('agents-setup-status-qwen')),
            )
            .data,
        'Installed · on',
      );

      Navigator.of(
        tester.element(find.byKey(const ValueKey('agents-manage-sheet'))),
      ).maybePop();
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-none-on')), findsNothing);
      // The home screen lists threads, not agents: the agents are in the status sheet and
      // chosen when a thread starts.
      expect(find.text('Qwen Code'), findsNothing);
      expect(find.byKey(const ValueKey('agents-new-thread')), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agents-status')));
      await tester.pumpAndSettle();
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('agents-status-sheet')),
          matching: find.text('Qwen Code'),
        ),
        findsOneWidget,
      );
    });

    testWidgets('a device with both backends lists them as two hosts', (
      tester,
    ) async {
      _phone(tester);
      final dir = FakeAgentsDirectory(
        hosts: const [
          AgentHost(deviceId: 'laptop', name: 'Laptop', available: true),
          AgentHost(
            deviceId: 'laptop',
            name: 'Laptop · T3',
            available: true,
            backend: 't3',
          ),
        ],
        backends: {
          'laptop': FakeAgentsBackend(
            providerList: const [_claude],
            threadList: [_summary('acp', AgentThreadStatus.idle)],
          ),
          'laptop@t3': FakeAgentsBackend(
            providerList: const [_claude],
            threadList: [_summary('t3', AgentThreadStatus.idle)],
          ),
        },
      );
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      expect(find.text('Thread acp'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('agents-host-switcher')));
      await tester.pumpAndSettle();
      expect(find.text('Laptop · T3'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agents-host-laptop@t3')));
      await tester.pumpAndSettle();
      expect(dir.opened, ['laptop', 'laptop@t3']);
      expect(find.text('Thread t3'), findsOneWidget);
      expect(find.text('Thread acp'), findsNothing);
    });

    testWidgets('provider card renders usage, countdowns and unknown values', (
      tester,
    ) async {
      _phone(tester);
      final dir = FakeAgentsDirectory(
        backends: {
          'local': FakeAgentsBackend(
            providerList: [
              AgentProvider(
                id: 'claudeAgent',
                label: 'Claude',
                installed: true,
                ready: true,
                version: '2.1.334',
                usage: [
                  AgentUsageWindow(
                    label: '5h',
                    usedPercent: 40,
                    resetsAt: _now.add(const Duration(hours: 2, minutes: 5)),
                    source: 'provider API',
                  ),
                  const AgentUsageWindow(label: 'Weekly'),
                ],
              ),
              _agy,
              const AgentProvider(
                id: 'qwen',
                label: 'Qwen',
                installed: false,
                ready: false,
              ),
            ],
          ),
        },
      );
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('agents-provider-claudeAgent')),
        findsNothing,
      );
      await tester.tap(find.byKey(const ValueKey('agents-status')));
      await tester.pumpAndSettle();
      final claude = find.byKey(const ValueKey('agents-provider-claudeAgent'));
      expect(claude, findsOneWidget);
      expect(
        find.descendant(of: claude, matching: find.text('· 2.1.334')),
        findsOneWidget,
      );
      expect(
        find.descendant(of: claude, matching: find.text('Ready')),
        findsOneWidget,
      );
      final fiveH = find.byKey(const ValueKey('agents-usage-claudeAgent-5h'));
      expect(
        find.descendant(of: fiveH, matching: find.text('60% left')),
        findsOneWidget,
      );
      expect(
        find.descendant(of: fiveH, matching: find.text('resets in 2h 05m')),
        findsOneWidget,
      );
      final weekly = find.byKey(
        const ValueKey('agents-usage-claudeAgent-Weekly'),
      );
      expect(
        find.descendant(of: weekly, matching: find.text('unknown')),
        findsOneWidget,
      );
      expect(find.text('Usage from provider API'), findsOneWidget);
      expect(find.text('Needs setup'), findsOneWidget);
      expect(find.text('Sign in required'), findsOneWidget);
      expect(find.text('Not installed'), findsOneWidget);
      // Only what needs attention stays on the home screen: one line per agent that cannot
      // start a thread.
      Navigator.of(
        tester.element(find.byKey(const ValueKey('agents-status-sheet'))),
      ).pop();
      await tester.pumpAndSettle();
      expect(
        find.byKey(const ValueKey('agents-not-ready-antigravity')),
        findsOneWidget,
      );
      expect(find.text('Antigravity: Sign in required'), findsOneWidget);
      expect(
        find.byKey(const ValueKey('agents-not-ready-claudeAgent')),
        findsNothing,
      );
    });

    testWidgets('thread list groups working, approval and recent threads', (
      tester,
    ) async {
      _phone(tester);
      final backend = FakeAgentsBackend(
        providerList: const [_claude],
        threadList: [
          _summary(
            'idle',
            AgentThreadStatus.idle,
            ago: const Duration(hours: 3),
          ),
          _summary('run', AgentThreadStatus.running, providerId: 'codex'),
          _summary('wait', AgentThreadStatus.waitingApproval),
          _summary('err', AgentThreadStatus.error),
          _summary('old', AgentThreadStatus.archived),
        ],
      );
      final dir = FakeAgentsDirectory(backends: {'local': backend});
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();

      double y(String key) => tester.getTopLeft(find.byKey(ValueKey(key))).dy;
      expect(y('agents-group-working'), lessThan(y('agents-thread-run')));
      expect(y('agents-thread-run'), lessThan(y('agents-group-approval')));
      expect(y('agents-group-approval'), lessThan(y('agents-thread-wait')));
      expect(y('agents-thread-wait'), lessThan(y('agents-group-recent')));
      expect(y('agents-group-recent'), lessThan(y('agents-thread-err')));
      expect(y('agents-thread-err'), lessThan(y('agents-thread-idle')));
      expect(find.text('Approval'), findsOneWidget);
      expect(find.text('Failed'), findsOneWidget);
      expect(find.text('3h'), findsOneWidget);
      expect(find.text('Archived (1)'), findsOneWidget);
      expect(find.byKey(const ValueKey('agents-thread-old')), findsNothing);
      await tester.tap(find.byKey(const ValueKey('agents-group-archived')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-thread-old')), findsOneWidget);

      // Live updates re-group without a refresh.
      backend.pushThreads([_summary('run', AgentThreadStatus.idle)]);
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-group-working')), findsNothing);
      expect(find.byKey(const ValueKey('agents-group-recent')), findsOneWidget);
    });

    testWidgets('new thread sheet picks folder, model and effort and starts', (
      tester,
    ) async {
      _phone(tester);
      final backend = FakeAgentsBackend(
        providerList: const [_claude, _agy],
        projectList: const [
          AgentProject(
            id: 'removed',
            name: 'Old project',
            path: '/tmp/covey-work',
          ),
        ],
        directories: {
          '/home/u': ['covey', 'notes'],
          '/home/u/covey': ['app'],
        },
        threadList: [_summary('a', AgentThreadStatus.idle)],
      );
      backend.states['new-1'] = _state('new-1', AgentThreadStatus.running, [
        const AgentUserMessage(id: 'u', text: 'Fix the tests'),
      ]);
      final dir = FakeAgentsDirectory(backends: {'local': backend});
      await tester.pumpWidget(
        _app(AgentsTab(directory: dir, clock: () => _now)),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const ValueKey('agents-new-thread')));
      await tester.pumpAndSettle();
      final agy = tester.widget<ChoiceChip>(
        find.byKey(const ValueKey('agents-new-provider-antigravity')),
      );
      expect(agy.onSelected, isNull, reason: 'unready providers are disabled');
      final claude = tester.widget<ChoiceChip>(
        find.byKey(const ValueKey('agents-new-provider-claudeAgent')),
      );
      expect(claude.selected, isTrue);
      FilledButton start() => tester.widget<FilledButton>(
        find.byKey(const ValueKey('agents-new-start')),
      );
      expect(start().onPressed, isNull);
      expect(find.text('/home/u'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('agents-new-folder')));
      await tester.pumpAndSettle();
      expect(backend.calls, contains(equals(['list', null])));
      await tester.tap(find.byKey(const ValueKey('agents-folder-entry-covey')));
      await tester.pumpAndSettle();
      expect(backend.calls, contains(equals(['list', '/home/u/covey'])));
      expect(
        find.byKey(const ValueKey('agents-folder-entry-app')),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const ValueKey('agents-folder-up')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agents-folder-entry-covey')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agents-folder-select')));
      await tester.pumpAndSettle();
      expect(find.text('/home/u/covey'), findsOneWidget);

      await tester.ensureVisible(
        find.byKey(const ValueKey('agents-new-effort-high')),
      );
      await tester.tap(find.byKey(const ValueKey('agents-new-effort-high')));
      await tester.pump();
      await tester.enterText(
        find.byKey(const ValueKey('agents-new-prompt')),
        'Fix the tests',
      );
      await tester.pump();
      expect(start().onPressed, isNotNull);
      // Supervised is the default; pick Auto-accept edits instead.
      final supervised = find.byKey(
        const ValueKey('agents-new-permission-approval-required'),
      );
      await tester.ensureVisible(supervised);
      expect(tester.widget<ChoiceChip>(supervised).selected, isTrue);
      await tester.tap(
        find.byKey(const ValueKey('agents-new-permission-auto-accept-edits')),
      );
      await tester.pump();
      await tester.ensureVisible(
        find.byKey(const ValueKey('agents-new-start')),
      );
      await tester.tap(find.byKey(const ValueKey('agents-new-start')));
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 400));
      await tester.pump();

      final req = backend.lastStart!;
      expect(req.providerId, 'claudeAgent');
      expect(req.cwd, '/home/u/covey');
      expect(req.prompt, 'Fix the tests');
      expect(req.model, 'opus');
      expect(req.effort, 'high');
      expect(req.permissionMode, 'auto-accept-edits');
      expect(find.byKey(const ValueKey('agents-thread-title')), findsOneWidget);
      expect(find.text('Thread new-1'), findsWidgets);
      expect(find.text('Fix the tests'), findsOneWidget);
    });
  });

  group('Thread screen', () {
    testWidgets('ends a session and changes its permission mode', (
      tester,
    ) async {
      final backend = FakeSessionBackend();
      backend.states['t'] = _state('t', AgentThreadStatus.idle, [
        const AgentUserMessage(id: 'u', text: 'Hello'),
      ]);
      await _pumpThread(tester, backend, 't');
      await tester.tap(find.byKey(const ValueKey('agents-thread-menu')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agents-thread-mode')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agents-mode-full-access')));
      await tester.pumpAndSettle();
      expect(backend.calls, contains(equals(['mode', 't', 'full-access'])));

      await tester.tap(find.byKey(const ValueKey('agents-thread-menu')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('agents-thread-end')));
      await tester.pumpAndSettle();
      await tester.tap(
        find.byKey(const ValueKey('agents-end-session-confirm')),
      );
      await tester.pumpAndSettle();
      expect(backend.calls, contains(equals(['end', 't'])));
    });

    testWidgets(
      'chat changes model and effort and preserves a draft when checking usage',
      (tester) async {
        final backend = FakeSessionBackend();
        const state = AgentThreadState(
          summary: AgentThreadSummary(
            id: 't',
            title: 'Editing session',
            providerId: 'claude',
            model: 'opus',
            status: AgentThreadStatus.idle,
          ),
          items: [],
          models: [
            AgentModel(id: 'opus', label: 'Opus'),
            AgentModel(id: 'sonnet', label: 'Sonnet'),
          ],
          effort: 'low',
          effortChoices: {'low': 'Low', 'high': 'High'},
          usageCommand: '/usage',
        );
        backend.states['t'] = state;
        await _pumpThread(tester, backend, 't');
        await tester.tap(find.byKey(const ValueKey('agents-change-model')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('agents-model-sonnet')));
        await tester.pumpAndSettle();
        expect(
          backend.calls,
          contains(equals(['selection', 't', AgentSelection.model, 'sonnet'])),
        );

        await tester.tap(find.byKey(const ValueKey('agents-change-effort')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('agents-effort-high')));
        await tester.pumpAndSettle();
        expect(
          backend.calls,
          contains(equals(['selection', 't', AgentSelection.effort, 'high'])),
        );

        final field = find.byKey(const ValueKey('agents-composer-field'));
        await tester.enterText(field, 'Keep this draft');
        await tester.tap(find.byKey(const ValueKey('agents-usage-limits')));
        await tester.pumpAndSettle();
        expect(backend.calls, contains(equals(['send', 't', '/usage'])));
        expect(
          tester.widget<TextField>(field).controller!.text,
          'Keep this draft',
        );
      },
    );

    testWidgets('hosts without session control offer neither', (tester) async {
      final backend = FakeAgentsBackend();
      backend.states['t'] = _state('t', AgentThreadStatus.idle, const []);
      await _pumpThread(tester, backend, 't');
      await tester.tap(find.byKey(const ValueKey('agents-thread-menu')));
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('agents-thread-mode')), findsNothing);
      expect(find.byKey(const ValueKey('agents-thread-end')), findsNothing);
      expect(find.text('Copy web app link'), findsNothing);
    });

    testWidgets('mutes and unmutes alerts from the thread menu', (
      tester,
    ) async {
      final backend = FakeAgentsBackend();
      backend.states['t'] = _state('t', AgentThreadStatus.idle, [
        const AgentUserMessage(id: 'u', text: 'Hello'),
      ]);
      await _pumpThread(tester, backend, 't');
      await tester.tap(find.byKey(const ValueKey('agents-thread-menu')));
      await tester.pumpAndSettle();
      expect(find.text('Mute alerts from this agent'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agents-thread-mute')));
      await tester.pumpAndSettle();
      expect(backend.calls, contains(equals(['mute', 't', true])));
      expect(find.textContaining('🔕'), findsOneWidget);

      await tester.tap(find.byKey(const ValueKey('agents-thread-menu')));
      await tester.pumpAndSettle();
      expect(find.text('Turn alerts back on'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agents-thread-mute')));
      await tester.pumpAndSettle();
      expect(backend.calls, contains(equals(['mute', 't', false])));
      expect(find.textContaining('🔕'), findsNothing);
    });

    testWidgets('older messages load on request and join up above the latest', (
      tester,
    ) async {
      final backend = FakeAgentsBackend();
      backend.states['t'] = AgentThreadState(
        summary: _summary('t', AgentThreadStatus.idle),
        items: const [
          AgentUserMessage(id: 'u3', text: 'Third'),
          AgentAssistantMessage(id: 'a3', markdown: 'Latest answer'),
        ],
        earlierCount: 2,
      );
      backend.earlierPages['t'] = [
        const [
          AgentUserMessage(id: 'u1', text: 'First'),
          AgentAssistantMessage(id: 'a1', markdown: 'First answer'),
        ],
      ];
      await _pumpThread(tester, backend, 't');
      expect(find.text('First'), findsNothing);
      expect(find.text('Load earlier messages (2 more)'), findsOneWidget);
      await tester.tap(find.byKey(const ValueKey('agents-load-earlier')));
      await tester.pumpAndSettle();
      expect(backend.calls, contains(equals(['earlier', 't'])));
      expect(find.byKey(const ValueKey('agents-load-earlier')), findsNothing);
      await tester.drag(
        find.byKey(const ValueKey('agents-timeline')),
        const Offset(0, 600),
      );
      await tester.pumpAndSettle();
      expect(find.text('First'), findsOneWidget);
      expect(find.text('Third'), findsOneWidget);
    });

    testWidgets('streams assistant markdown updates', (tester) async {
      final backend = FakeAgentsBackend();
      backend.states['t'] = _state('t', AgentThreadStatus.running, [
        const AgentUserMessage(id: 'u', text: 'Hello'),
        const AgentAssistantMessage(id: 'a', markdown: 'Work', streaming: true),
      ]);
      await _pumpThread(tester, backend, 't');
      expect(find.text('Hello'), findsOneWidget);
      expect(
        find.byKey(const ValueKey('agents-streaming-caret')),
        findsOneWidget,
      );
      expect(
        find.byKey(const ValueKey('agents-working-indicator')),
        findsOneWidget,
      );

      backend.pushState(
        _state('t', AgentThreadStatus.running, [
          const AgentUserMessage(id: 'u', text: 'Hello'),
          const AgentAssistantMessage(
            id: 'a',
            markdown: 'Working on **it**\n\n```dart\nvoid main() {',
            streaming: true,
          ),
        ]),
      );
      await tester.pump();
      await tester.pump();
      expect(
        find.textContaining('Working on', findRichText: true),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('md-code-copy-1')), findsOneWidget);
      expect(find.text('void main() {'), findsOneWidget);

      backend.pushState(
        _state('t', AgentThreadStatus.idle, [
          const AgentUserMessage(id: 'u', text: 'Hello'),
          const AgentAssistantMessage(id: 'a', markdown: 'Done.'),
        ]),
      );
      await tester.pump();
      await tester.pump();
      expect(find.textContaining('Done.', findRichText: true), findsOneWidget);
      expect(
        find.byKey(const ValueKey('agents-streaming-caret')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey('agents-working-indicator')),
        findsNothing,
      );
    });

    testWidgets(
      'tool cards expand; shell shows command and output, edit shows diff',
      (tester) async {
        final backend = FakeAgentsBackend();
        backend.states['t'] = _state('t', AgentThreadStatus.idle, [
          const AgentToolCall(
            id: 'sh',
            kind: AgentToolKind.shell,
            title: 'Run ls',
            status: AgentToolStatus.done,
            input: 'ls -la',
            output: 'go.mod\napp',
          ),
          const AgentToolCall(
            id: 'ed',
            kind: AgentToolKind.edit,
            title: 'Edit main.go',
            status: AgentToolStatus.failed,
            diff:
                'diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n'
                '@@ -1,3 +1,3 @@\n package main\n-old line\n+new line\n',
          ),
        ]);
        await _pumpThread(tester, backend, 't');
        expect(find.byKey(const ValueKey('agents-tool-body-sh')), findsNothing);
        await tester.tap(find.byKey(const ValueKey('agents-tool-sh')));
        await tester.pump();
        expect(
          find.byKey(const ValueKey('agents-tool-body-sh')),
          findsOneWidget,
        );
        expect(
          find.textContaining('\$ ls -la', findRichText: true),
          findsOneWidget,
        );
        expect(
          find.textContaining('go.mod', findRichText: true),
          findsOneWidget,
        );

        expect(find.text('Failed'), findsOneWidget);
        await tester.tap(find.byKey(const ValueKey('agents-tool-ed')));
        await tester.pump();
        expect(
          find.byKey(const ValueKey('agents-diff-file-header')),
          findsOneWidget,
        );
        expect(find.text('main.go'), findsOneWidget);
        expect(find.text('+1'), findsOneWidget);
        expect(find.text('−1'), findsOneWidget);
        final added = tester.widget<Text>(find.text('new line'));
        final removed = tester.widget<Text>(find.text('old line'));
        expect(added.style!.color, const Color(0xFF047857));
        expect(removed.style!.color, const Color(0xFFBE123C));
      },
    );

    testWidgets('approval buttons call respondToApproval with the right IDs', (
      tester,
    ) async {
      final backend = FakeAgentsBackend();
      backend.states['t'] = _state('t', AgentThreadStatus.waitingApproval, [
        const AgentApprovalRequest(
          id: 'ap',
          requestId: 'req-9',
          summary: 'Run rm -rf build',
          detail: 'rm -rf build',
          options: [
            AgentApprovalOption(id: 'yes', label: 'Allow once'),
            AgentApprovalOption(id: 'always', label: 'Always allow'),
            AgentApprovalOption(id: 'no', label: 'Deny', allow: false),
          ],
        ),
      ]);
      await _pumpThread(tester, backend, 't');
      expect(
        find.byKey(const ValueKey('agents-pending-approval-banner')),
        findsOneWidget,
      );
      expect(find.text('APPROVAL NEEDED'), findsOneWidget);
      final deny = tester.widget<FilledButton>(
        find.byKey(const ValueKey('agents-approval-req-9-no')),
      );
      expect(
        deny.style!.backgroundColor!.resolve({}),
        const Color(0xFFFCEBEC),
        reason: 'deny is styled as a danger action',
      );
      await tester.tap(find.byKey(const ValueKey('agents-approval-req-9-no')));
      await tester.pump();
      expect(backend.calls, contains(equals(['respond', 't', 'req-9', 'no'])));

      backend.pushState(
        _state('t', AgentThreadStatus.running, [
          const AgentApprovalRequest(
            id: 'ap',
            requestId: 'req-9',
            summary: 'Run rm -rf build',
            options: [
              AgentApprovalOption(id: 'yes', label: 'Allow once'),
              AgentApprovalOption(id: 'no', label: 'Deny', allow: false),
            ],
            resolved: 'no',
          ),
        ]),
      );
      await tester.pump();
      await tester.pump();
      expect(
        find.byKey(const ValueKey('agents-pending-approval-banner')),
        findsNothing,
      );
      expect(find.textContaining('Declined · Deny'), findsOneWidget);
    });

    testWidgets('composer sends and interrupts while running', (tester) async {
      final backend = FakeAgentsBackend();
      backend.states['t'] = _state('t', AgentThreadStatus.running, [
        const AgentUserMessage(id: 'u', text: 'Start'),
      ]);
      await _pumpThread(tester, backend, 't');
      expect(
        find.byKey(const ValueKey('agents-composer-interrupt')),
        findsOneWidget,
      );
      expect(find.byKey(const ValueKey('agents-composer-send')), findsNothing);
      await tester.tap(find.byKey(const ValueKey('agents-composer-interrupt')));
      await tester.pump();
      expect(backend.calls, contains(equals(['interrupt', 't'])));

      await tester.enterText(
        find.byKey(const ValueKey('agents-composer-field')),
        'Also update docs\nplease',
      );
      await tester.pump();
      await tester.tap(find.byKey(const ValueKey('agents-composer-send')));
      await tester.pump();
      await tester.pump();
      expect(
        backend.calls,
        contains(equals(['send', 't', 'Also update docs\nplease'])),
      );
      expect(
        tester
            .widget<TextField>(
              find.byKey(const ValueKey('agents-composer-field')),
            )
            .controller!
            .text,
        isEmpty,
      );

      backend.pushState(_state('t', AgentThreadStatus.idle, const []));
      await tester.pump();
      await tester.pump();
      expect(
        find.byKey(const ValueKey('agents-composer-interrupt')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey('agents-composer-send')),
        findsOneWidget,
      );
    });

    testWidgets(
      'follows new output until the user scrolls up; cancels on dispose',
      (tester) async {
        final backend = FakeAgentsBackend();
        List<AgentItem> items(int n) => [
          for (var i = 0; i < n; i++)
            AgentAssistantMessage(
              id: 'm$i',
              markdown: 'Message $i\n\nline two',
            ),
        ];
        backend.states['t'] = _state('t', AgentThreadStatus.running, items(30));
        await _pumpThread(tester, backend, 't');
        await tester.pump();
        final list = find.byKey(const ValueKey('agents-timeline'));
        ScrollPosition pos() => tester
            .state<ScrollableState>(
              find
                  .descendant(of: list, matching: find.byType(Scrollable))
                  .first,
            )
            .position;
        expect(pos().extentAfter, lessThan(1));
        expect(backend.watchers('t'), 1);

        backend.pushState(_state('t', AgentThreadStatus.running, items(32)));
        await tester.pump();
        await tester.pump();
        await tester.pump();
        await tester.pump();
        expect(pos().extentAfter, lessThan(1));

        await tester.drag(list, const Offset(0, 400));
        await tester.pump();
        expect(
          find.byKey(const ValueKey('agents-jump-latest')),
          findsOneWidget,
        );
        final before = pos().pixels;
        backend.pushState(_state('t', AgentThreadStatus.running, items(34)));
        await tester.pump();
        await tester.pump();
        await tester.pump();
        expect(pos().pixels, closeTo(before, 1));
        expect(pos().extentAfter, greaterThan(100));

        await tester.tap(find.byKey(const ValueKey('agents-jump-latest')));
        await tester.pumpAndSettle();
        expect(pos().extentAfter, lessThan(1));

        await tester.pumpWidget(_app(const SizedBox()));
        await tester.pump();
        expect(backend.watchers('t'), 0);
      },
    );
  });

  group('Agent questions', () {
    AgentUserInputRequest question({Map<String, String>? answered}) =>
        AgentUserInputRequest(
          id: 'q1',
          requestId: 'r1',
          answered: answered,
          questions: const [
            AgentQuestion(
              id: 'color',
              header: 'Colour',
              question: 'Which colour?',
              options: [
                AgentQuestionOption(label: 'Red', value: 'red'),
                AgentQuestionOption(label: 'Blue', description: 'Calm'),
              ],
            ),
            AgentQuestion(
              id: 'tools',
              question: 'Which tools?',
              multiSelect: true,
              allowCustomAnswer: false,
              options: [
                AgentQuestionOption(label: 'git'),
                AgentQuestionOption(label: 'make'),
              ],
            ),
            AgentQuestion(
              id: 'notes',
              question: 'Anything else?',
              required: false,
            ),
          ],
        );

    Future<List<Map<String, Object>>> pump(
      WidgetTester tester,
      AgentUserInputRequest q,
      List<String> dismissed,
    ) async {
      final sent = <Map<String, Object>>[];
      await tester.pumpWidget(
        _app(
          SingleChildScrollView(
            child: QuestionCard(
              request: q,
              onAnswer: (r, a) async => sent.add(a),
              onDismiss: (id) async => dismissed.add(id),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      return sent;
    }

    FilledButton sendButton(WidgetTester tester) => tester.widget<FilledButton>(
      find.byKey(const ValueKey('agents-question-send-r1')),
    );

    testWidgets(
      'answers follow T3 rules: values, lists, typed text, optional',
      (tester) async {
        final dismissed = <String>[];
        final sent = await pump(tester, question(), dismissed);
        expect(find.text('QUESTIONS'), findsOneWidget);
        // Required questions unanswered: cannot send yet.
        expect(sendButton(tester).onPressed, isNull);
        await tester.tap(
          find.byKey(const ValueKey('agents-question-option-r1-color-red')),
        );
        await tester.tap(
          find.byKey(const ValueKey('agents-question-option-r1-tools-git')),
        );
        await tester.tap(
          find.byKey(const ValueKey('agents-question-option-r1-tools-make')),
        );
        await tester.pump();
        expect(sendButton(tester).onPressed, isNotNull);
        await tester.tap(find.byKey(const ValueKey('agents-question-send-r1')));
        await tester.pumpAndSettle();
        // An optional free-text question left blank answers "" (as T3's own client does).
        expect(sent.single, {
          'color': 'red',
          'tools': ['git', 'make'],
          'notes': '',
        });

        // Typed text replaces the chosen option; the option without a value answers by label.
        await tester.tap(
          find.byKey(const ValueKey('agents-question-option-r1-color-Blue')),
        );
        await tester.enterText(
          find.byKey(const ValueKey('agents-question-text-r1-notes')),
          'Keep it small',
        );
        await tester.pump();
        await tester.tap(find.byKey(const ValueKey('agents-question-send-r1')));
        await tester.pumpAndSettle();
        expect(sent.last['color'], 'Blue');
        expect(sent.last['notes'], 'Keep it small');
        await tester.enterText(
          find.byKey(const ValueKey('agents-question-text-r1-color')),
          'Green, please',
        );
        await tester.pump();
        await tester.tap(find.byKey(const ValueKey('agents-question-send-r1')));
        await tester.pumpAndSettle();
        expect(sent.last['color'], 'Green, please');
        // Multiple choice without custom answers has no text field.
        expect(
          find.byKey(const ValueKey('agents-question-text-r1-tools')),
          findsNothing,
        );

        await tester.tap(
          find.byKey(const ValueKey('agents-question-dismiss-r1')),
        );
        await tester.pumpAndSettle();
        expect(dismissed, ['r1']);
      },
    );

    testWidgets('an answered question collapses to a summary row', (
      tester,
    ) async {
      await pump(
        tester,
        question(answered: const {'color': 'red', 'tools': 'git, make'}),
        [],
      );
      expect(find.textContaining('Answered · Colour: red'), findsOneWidget);
      expect(
        find.byKey(const ValueKey('agents-question-send-r1')),
        findsNothing,
      );
      await pump(
        tester,
        question(answered: const {'_status': 'dismissed'}),
        [],
      );
      expect(find.text('Dismissed'), findsOneWidget);
    });
  });

  group('Markdown', () {
    test('parses blocks including an unterminated code fence', () {
      final blocks = parseMarkdown(
        '# Title\n\nSome *text* here\nsame paragraph\n\n- one\n  - nested\n1. first\n\n'
        '> quoted\n\n---\n\n```py\nprint(1)\n',
      );
      expect(blocks[0], isA<MdHeading>());
      expect((blocks[0] as MdHeading).text, 'Title');
      expect(
        (blocks[1] as MdParagraph).text,
        'Some *text* here same paragraph',
      );
      final list = blocks[2] as MdList;
      expect(list.items.map((i) => i.depth), [0, 1, 0]);
      expect(list.items[2].ordered, isTrue);
      expect(blocks[3], isA<MdQuote>());
      expect(blocks[4], isA<MdRule>());
      final code = blocks[5] as MdCodeBlock;
      expect(code.language, 'py');
      expect(code.code, 'print(1)\n');
      expect(code.closed, isFalse);
      final closed = parseMarkdown('```\na\n```\nafter');
      expect((closed[0] as MdCodeBlock).closed, isTrue);
      expect((closed[1] as MdParagraph).text, 'after');
    });

    test('inline formatting and partial markers', () {
      final runs = parseInline(
        'a **bold** _it_ `code` [link](https://x.y) ~~gone~~ **open',
      );
      MdInline run(String t) => runs.firstWhere((r) => r.text == t);
      expect(run('bold').bold, isTrue);
      expect(run('it').italic, isTrue);
      expect(run('code').code, isTrue);
      expect(run('link').link, 'https://x.y');
      expect(run('gone').strike, isTrue);
      expect(runs.map((r) => r.text).join(), contains('**open'));
      expect(parseInline('snake_case_name').single.text, 'snake_case_name');
      expect(parseInline('see https://a.b/c.').first.text, 'see ');
      expect(parseInline('see https://a.b/c.')[1].link, 'https://a.b/c');
      expect(parseInline('`unclosed').single.text, '`unclosed');
    });

    testWidgets('renders code blocks with copy and handles link taps', (
      tester,
    ) async {
      String? tapped;
      await tester.pumpWidget(
        _app(
          MarkdownView(
            selectable: false,
            onLinkTap: (u) => tapped = u,
            data: '## Head\n\n[docs](https://docs.example)\n\n```sh\necho hi\n```',
          ),
        ),
      );
      expect(find.text('echo hi'), findsOneWidget);
      expect(find.text('sh'), findsOneWidget);
      expect(find.byKey(const ValueKey('md-code-copy-2')), findsOneWidget);
      await tester.tapOnText(find.textRange.ofSubstring('docs'));
      expect(tapped, 'https://docs.example');
    });

    testWidgets('renders in dark mode', (tester) async {
      await tester.pumpWidget(
        _app(
          const MarkdownView(
            data: '- a\n- b\n\n| x | y |\n|---|---|\n| 1 | 2 |',
          ),
          mode: ThemeMode.dark,
        ),
      );
      expect(find.byType(Table), findsOneWidget);
      expect(tester.takeException(), isNull);
    });
  });

  test('unified diff parser counts lines per file', () {
    final files = parseUnifiedDiff(
      '--- a/x.txt\n+++ b/x.txt\n@@ -1,2 +1,2 @@\n-a\n+b\n c\n'
      '--- a/y.txt\n+++ b/y.txt\n@@ -0,0 +1 @@\n+new\n',
    );
    expect(files.map((f) => f.path), ['x.txt', 'y.txt']);
    expect(files[0].added, 1);
    expect(files[0].removed, 1);
    expect(files[1].added, 1);
    expect(files[0].lines.last.text, 'c');
  });
}
