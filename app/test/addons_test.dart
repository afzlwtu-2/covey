// Checks a bare device's shell, service choices with their dependencies, monitoring, offline packages and imported themes against a core that behaves like `covey-core modules`.
import 'dart:async';

import 'package:covey/core/bridge.dart';
import 'package:covey/features/addons.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_new.dart';
import 'package:covey/features/permission_wizard.dart';
import 'package:covey/features/modules.dart';
import 'package:covey/features/monitor.dart';
import 'package:covey/features/packages.dart';
import 'package:covey/features/server_addons.dart';
import 'package:covey/features/theme_plugins.dart';
import 'package:covey/main.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'widget_test.dart' show FakeCore;

const _catalog = [
  ('files', 'Files', null, 'client'),
  ('files.host', 'Browse this device', 'files', 'host'),
  ('sync', 'Folder sync', 'files', 'both'),
  ('vaults', 'Vaults', 'files', 'local'),
  ('share', 'Text Share', null, 'client'),
  ('agents', 'Agents', null, 'client'),
  ('agents.host', 'Run agents here', 'agents', 'host'),
  ('codex', 'Codex', 'agents.host', 'provider'),
  ('monitor', 'Monitoring', null, 'client'),
  ('monitor.host', 'Share readings', 'monitor', 'host'),
  ('terminal', 'Remote terminal', null, 'both'),
  ('tray', 'Tray icon', null, 'local'),
  ('setup', 'Set up over SSH', null, 'client'),
  ('backup', 'Backup and restore', null, 'local'),
  ('voice', 'Voice', null, 'local'),
  ('developer', 'Developer tools', null, 'both'),
];

class ModuleCore extends FakeCore {
  ModuleCore([Iterable<String> on = const []]) : enabled = {...on};
  final Set<String> enabled;
  int revision = 1;
  bool broken = false;
  final asked = <List<String>>[];
  Map packages = {};
  bool offers = true;
  Map source = {
    'url': 'https://example.org/v1',
    'any_server': false,
    'default': 'https://example.org/v1',
  };

  /// Holds the download of an add-on open until it completes.
  Completer<void>? downloading;

  @override
  Future<dynamic> runDownload(
    List<String> arguments,
    TransferProgressCallback onProgress,
  ) async {
    if (downloading case final wait?) {
      onProgress({
        'download': {'name': 'Files', 'done': 3200000, 'total': 6400000},
      });
      await wait.future;
    }
    return run(arguments);
  }

  String? serverProblem;
  String? trayHint;
  final serverOn = <String>{'files.host'};

  String? _parent(String id) => _catalog.firstWhere((d) => d.$1 == id).$3;

  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    asked.add(arguments);
    switch (arguments.first) {
      case 'modules':
        final ids = arguments.skip(1).where((a) => !a.startsWith('--')).skip(1);
        switch (arguments[1]) {
          case 'enable':
            for (String? id in ids) {
              while (id != null) {
                enabled.add(id);
                id = _parent(id);
              }
            }
            revision++;
          case 'disable':
            enabled.removeAll(ids);
            if (enabled.any(
              (e) => _parent(e) != null && !enabled.contains(_parent(e)),
            )) {
              throw StateError('turn off dependent add-ons first');
            }
            revision++;
          case 'restore':
            broken = false;
        }
        if (broken) throw StateError('unreadable service inventory');
        return {
          'version': 1,
          'revision': revision,
          'enabled': enabled.toList(),
          'catalog': [
            for (final d in _catalog)
              {
                'id': d.$1,
                'name': d.$2,
                'parent': ?d.$3,
                'role': d.$4,
                'about': 'About ${d.$2}',
              },
          ],
        };
      case 'monitor':
        return {
          'cpu_available': true, 'cpu_percent': 12, //
          'ram_available': true,
          'ram_percent': 50,
          'ram_used_gb': 4.0,
          'ram_total_gb': 8.0,
          'gpu_available': false,
        };
      case 'tray':
        return {'host': trayHint == null, 'hint': ?trayHint};
      case 'monitor-peer':
        throw StateError('monitor_access_denied');
      case 'server-addons' when arguments.length < 2 || arguments[1] == 'retry':
        return {
          'servers': [
            {'peer': 'srv', 'name': 'dubai', 'problem': ?serverProblem},
          ],
        };
      case 'server-addons':
        if (serverProblem == 'denied') {
          throw StateError('remote 403: server_addons_denied');
        }
        if (arguments.length > 3) {
          arguments[2] == 'on'
              ? serverOn.add(arguments[3])
              : serverOn.remove(arguments[3]);
        }
        return {
          'addons': [
            for (final (id, name) in [
              ('files.host', 'Browse files'),
              ('agents.host', 'Agent sign-ins and projects'),
              ('terminal', 'Terminal'),
            ])
              {
                'id': id,
                'name': name,
                'about': 'About $name',
                'on': serverOn.contains(id),
                'used_by': [if (id == 'files.host') 'ProBook'],
              },
          ],
        };
      case 'packages':
        if (arguments[1] == 'source') {
          if (arguments.length > 3) {
            source = {
              ...source,
              'any_server': arguments[3] == 'on',
              'url': arguments.elementAtOrNull(4) ?? source['default'],
            };
          }
          return source;
        }
        if (arguments[1] == 'remove') packages = {};
        return {'supported': true, 'packages': packages};
      case 'packages-offered':
        if (!offers) throw StateError('offline');
        return {
          'packages': [
            {'id': 'linux-x86_64-core', 'version': '0.4.0', 'bytes': 10485760},
          ],
        };
      case 'packages-pull':
        return {
          'supported': true,
          'packages': packages = {
            arguments[2]: {
              'id': arguments[2],
              'version': '0.4.0',
              'bytes': 10485760,
            },
          },
        };
      case 'peers':
        return [
          {'id': 'peer1', 'name': 'Laptop', 'status': 'paired'},
        ];
    }
    return super.run(arguments, input: input);
  }
}

/// A chat service on a device where no agent CLI is turned on.
class _NoAgentsClient extends ChatClient {
  _NoAgentsClient() : super('/nonexistent.sock');

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Map<String, String>? query,
    Object? body,
    Duration timeout = const Duration(seconds: 30),
  }) async => path == ''
      ? {'home': '/home/me', 'providers': const [], 'accounts': const []}
      : const <String, dynamic>{};
}

Future<ModuleCore> _app(WidgetTester tester, ModuleCore core, Size size) async {
  await tester.binding.setSurfaceSize(size);
  addTearDown(() => tester.binding.setSurfaceSize(null));
  await Addons.of(core).load();
  await tester.pumpWidget(CoveyApp(core: core));
  await tester.pumpAndSettle();
  return core;
}

void main() {
  for (final platform in [TargetPlatform.android, TargetPlatform.linux]) {
    final desktop = platform == TargetPlatform.linux;
    final size = desktop ? const Size(1260, 780) : const Size(360, 740);

    testWidgets(
      'A bare device grows one service at a time on ${platform.name}',
      (tester) async {
        final core = await _app(tester, ModuleCore(), size);
        for (final m in WorkspaceModule.values) {
          expect(
            find.byKey(ValueKey('nav-${m.name}')),
            m.fixed ? findsOneWidget : findsNothing,
          );
        }
        // No hidden service was asked for anything.
        expect(core.asked.map((a) => a.first), isNot(contains('share-inbox')));
        await tester.tap(find.byKey(const ValueKey('home-choose-addons')));
        await tester.pumpAndSettle();
        expect(find.text('About Files'), findsOneWidget);
        await tester.tap(find.byKey(const ValueKey('addon-files')));
        await tester.pumpAndSettle();
        expect(core.enabled, {'files'});
        await tester.tap(find.byKey(const ValueKey('children-files')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('addon-vaults')));
        await tester.pumpAndSettle();
        await tester.pageBack();
        await tester.pumpAndSettle();
        await tester.pageBack();
        await tester.pumpAndSettle();
        expect(find.byKey(const ValueKey('home-choose-addons')), findsNothing);
        await tester.tap(find.byKey(const ValueKey('nav-files')));
        await tester.pumpAndSettle();
        expect(find.byTooltip('Vaults'), findsOneWidget);
        expect(find.byTooltip('Synced folders'), findsNothing);
        expect(
          core.asked.map((a) => a.first).toSet().intersection({
            'public-share',
            'sync-pairs',
            'agents',
          }),
          isEmpty,
        );
        expect(tester.takeException(), isNull);
      },
      variant: TargetPlatformVariant.only(platform),
    );

    testWidgets(
      'Every service on keeps the shell in shape on ${platform.name}',
      (tester) async {
        await _app(tester, ModuleCore(_catalog.map((d) => d.$1)), size);
        if (desktop) {
          expect(find.byKey(const ValueKey('nav-monitor')), findsOneWidget);
        } else {
          // Agents stays one tap away; the rest is behind More.
          expect(find.byKey(const ValueKey('nav-agents')), findsOneWidget);
          expect(find.byKey(const ValueKey('nav-monitor')), findsNothing);
          await tester.tap(find.byKey(const ValueKey('nav-more')));
          await tester.pumpAndSettle();
          expect(find.byKey(const ValueKey('nav-share')), findsOneWidget);
          await tester.tap(find.byKey(const ValueKey('nav-monitor')));
          await tester.pumpAndSettle();
          expect(find.byType(MonitorScreen), findsOneWidget);
        }
        expect(tester.takeException(), isNull);
      },
      variant: TargetPlatformVariant.only(platform),
    );
  }

  testWidgets('Turning off a parent names what else goes and asks once', (
    tester,
  ) async {
    final core = ModuleCore(['files', 'sync', 'vaults', 'share']);
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: AddonsScreen(core: core)));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('addon-files')));
    await tester.pumpAndSettle();
    expect(find.textContaining('Folder sync, Vaults'), findsWidgets);
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    expect(core.enabled, contains('files'));
    await tester.tap(find.byKey(const ValueKey('addon-files')));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, 'Turn off'));
    await tester.pumpAndSettle();
    expect(core.enabled, {'share'});
  });

  testWidgets('An unreadable inventory keeps connections and offers recovery', (
    tester,
  ) async {
    final core = ModuleCore(['files'])..broken = true;
    await _app(tester, core, const Size(360, 740));
    expect(find.byKey(const ValueKey('nav-devices')), findsOneWidget);
    expect(find.byKey(const ValueKey('nav-files')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('home-choose-addons')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Restore previous choices'));
    await tester.pumpAndSettle();
    await tester.pageBack();
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('nav-files')), findsOneWidget);
  });

  testWidgets('Monitoring reads only while shown and explains a refusal', (
    tester,
  ) async {
    final core = ModuleCore(['monitor']);
    await Addons.of(core).load();
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: MonitorScreen(
            core: core,
            peers: const [
              {'id': 'peer1', 'name': 'Laptop', 'status': 'paired'},
            ],
          ),
        ),
      ),
    );
    await tester.pump();
    await tester.pump();
    expect(find.text('12%'), findsOneWidget);
    expect(find.text('4.0 of 8.0 GB'), findsOneWidget);
    expect(find.text('Not available'), findsOneWidget);
    int reads() => core.asked.where((a) => a.first == 'monitor').length;
    final before = reads();
    await tester.pump(const Duration(seconds: 6));
    expect(reads(), before + 1);
    tester
        .state<NavigatorState>(find.byType(Navigator))
        .push(
          MaterialPageRoute<void>(
            builder: (_) => const Scaffold(body: Text('Over')),
          ),
        );
    await tester.pumpAndSettle();
    final hidden = reads();
    await tester.pump(const Duration(seconds: 20));
    expect(reads(), hidden);
    tester.state<NavigatorState>(find.byType(Navigator)).pop();
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('monitor-device')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Laptop').last);
    await tester.pumpAndSettle();
    expect(find.textContaining('No readings from Laptop'), findsOneWidget);
    expect(find.text('12%'), findsNothing);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('A package comes from a paired device and can be removed', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore();
    await tester.pumpWidget(MaterialApp(home: PackageScreen(core: core)));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('package-device')));
    await tester.pumpAndSettle();
    expect(find.text('Laptop · 0.4.0 · 10.5 MB'), findsOneWidget);
    await tester.tap(find.text('Setup for Linux (PC)'));
    await tester.pumpAndSettle();
    expect(
      core.asked,
      contains(equals(['packages-pull', 'peer1', 'linux-x86_64-core'])),
    );
    expect(find.text('0.4.0 · 10.5 MB'), findsOneWidget);
    await tester.tap(
      find.byKey(const ValueKey('package-menu-linux-x86_64-core')),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.text('Remove'));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, 'Remove'));
    await tester.pumpAndSettle();
    expect(find.text('0.4.0 · 10.5 MB'), findsNothing);
    core.offers = false;
    await tester.tap(find.byKey(const ValueKey('package-device')));
    await tester.pumpAndSettle();
    expect(
      find.text('No connected device has a package to give.'),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('Turning on an add-on shows its download', (tester) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore();
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: AddonsScreen(core: core)));
    await tester.pumpAndSettle();
    // A failure shows where it happened, and goes with the next try.
    final failed = core.downloading = Completer<void>();
    await tester.tap(find.byKey(const ValueKey('addon-files')));
    await tester.pump();
    failed.completeError(StateError('could not reach the download server'));
    await tester.pumpAndSettle();
    expect(
      find.descendant(
        of: find.byKey(const ValueKey('addon-error')),
        matching: find.textContaining('could not reach'),
      ),
      findsOneWidget,
    );
    final wait = core.downloading = Completer<void>();
    await tester.tap(find.byKey(const ValueKey('addon-files')));
    await tester.pump();
    expect(find.text('Downloading Files · 3.2 of 6.4 MB'), findsOneWidget);
    expect(core.enabled, isEmpty);
    core.downloading = null;
    wait.complete();
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('addon-download')), findsNothing);
    expect(find.byKey(const ValueKey('addon-error')), findsNothing);
    expect(core.enabled, {'files'});
    expect(tester.takeException(), isNull);
  });

  testWidgets('Another download server is a developer option', (tester) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore(['files']);
    core.packages = {
      for (final kind in ['files', 'tailnet'])
        'linux-x86_64-$kind': {
          'id': 'linux-x86_64-$kind',
          'version': '0.4.0',
          'bytes': 6000000,
        },
    };
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: PackageScreen(core: core)));
    await tester.pumpAndSettle();
    // An add-on's program goes with its switch; only a helper is removed here.
    expect(find.text('Files'), findsOneWidget);
    expect(
      find.byKey(const ValueKey('package-menu-linux-x86_64-files')),
      findsNothing,
    );
    expect(
      find.byKey(const ValueKey('package-menu-linux-x86_64-tailnet')),
      findsOneWidget,
    );
    expect(find.byKey(const ValueKey('server-address')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('any-server')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('server-address')),
      'http://localhost:8740',
    );
    await tester.tap(find.byTooltip('Save address'));
    await tester.pumpAndSettle();
    expect(core.source['url'], 'http://localhost:8740');
    expect(core.source['any_server'], isTrue);
    await tester.tap(find.byKey(const ValueKey('any-server')));
    await tester.pumpAndSettle();
    expect(core.source['any_server'], isFalse);
    expect(tester.takeException(), isNull);
  });

  testWidgets('A server shows what it runs, who uses it and what is waiting', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore()..serverProblem = 'offline';
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: AddonsScreen(core: core)));
    await tester.pumpAndSettle();
    final row = find.byKey(const ValueKey('server-addons-srv'));
    await tester.scrollUntilVisible(row, 300);
    expect(find.textContaining('when it is back'), findsOneWidget);
    // Opening the screen asks the agent to try again, once.
    int retries() => core.asked.where((a) => a.last == 'retry').length;
    expect(retries(), 1);
    core.serverProblem = null;
    await tester.pump(const Duration(seconds: 5));
    await tester.pumpAndSettle();
    expect(find.textContaining('Follows the add-ons'), findsOneWidget);
    expect(retries(), 1);
    // A change here is on its way for a moment, so the row reads once more by itself.
    await Addons.of(core).change('files', true);
    core.serverProblem = 'denied';
    await tester.pump(const Duration(seconds: 5));
    await tester.pumpAndSettle();
    expect(
      find.textContaining('Terminal and commands on dubai'),
      findsOneWidget,
    );
    core.serverProblem = null;

    await tester.ensureVisible(row);
    await tester.tap(row);
    await tester.pumpAndSettle();
    expect(find.textContaining('Used by ProBook'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('server-addon-terminal')));
    await tester.pumpAndSettle();
    expect(core.serverOn, {'files.host', 'terminal'});
    // Turning off something a device uses names the device and asks.
    await tester.tap(find.byKey(const ValueKey('server-addon-files.host')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    expect(core.serverOn, contains('files.host'));
    await tester.tap(find.byKey(const ValueKey('server-addon-files.host')));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, 'Turn off'));
    await tester.pumpAndSettle();
    expect(core.serverOn, {'terminal'});
    expect(tester.takeException(), isNull);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets('A server that refuses says what to allow', (tester) async {
    final core = ModuleCore()..serverProblem = 'denied';
    await tester.pumpWidget(
      MaterialApp(
        home: ServerAddonsScreen(core: core, peer: 'srv', name: 'dubai'),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.textContaining('Allow this device Terminal'), findsOneWidget);
    expect(find.byType(SwitchListTile), findsNothing);
  });

  test('Imported themes are bounded data with a fallback', () {
    const good = '{"version":1,"name":"Sea","seed":"#0088aa"}';
    ThemePlugin.loadPack(good);
    addTearDown(() => ThemePlugin.loadPack(null));
    expect(ThemePlugin.resolve('pack').label, 'Sea');
    for (final bad in [
      '',
      'not json',
      '[]',
      '{"version":2,"name":"Sea","seed":"#0088aa"}',
      '{"version":1,"name":"Sea","seed":"red"}',
      '{"version":1,"name":"","seed":"#0088aa"}',
      '{"version":1,"name":"Sea","seed":"#0088aa","script":"x"}',
      '{"version":1,"name":"${'x' * 1100}","seed":"#0088aa"}',
    ]) {
      ThemePlugin.loadPack(bad);
      expect(ThemePlugin.imported, isNull, reason: bad);
      expect(ThemePlugin.resolve('pack').id, 'system');
    }
  });

  testWidgets('A device with no agent on says where to choose one', (
    tester,
  ) async {
    final core = ModuleCore(['agents', 'agents.host']);
    await Addons.of(core).load();
    Future<void> open(ChatHost host) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: NewChatSheet(
              key: ValueKey(host.id),
              client: _NoAgentsClient(),
              core: core,
              host: host,
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
    }

    await open(const ChatHost('peer1', 'Laptop'));
    expect(find.textContaining('Laptop runs no agents'), findsOneWidget);
    await open(const ChatHost(null, 'This device'));
    await tester.tap(find.byType(ChooseAgentsButton));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('addon-codex')), findsOneWidget);
  });

  testWidgets('The tray icon is off until added, and says what is missing', (
    tester,
  ) async {
    tester.view.devicePixelRatio = 1;
    tester.view.physicalSize = const Size(360, 2400);
    addTearDown(tester.view.reset);
    final core = ModuleCore()..trayHint = 'Install the AppIndicator extension.';
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: AddonsScreen(core: core)));
    await tester.pumpAndSettle();
    final toggle = find.byKey(const ValueKey('addon-tray'));
    expect(tester.widget<Switch>(toggle).value, isFalse);
    expect(find.byKey(const ValueKey('tray-hint')), findsNothing);
    await tester.tap(toggle);
    await tester.pumpAndSettle();
    expect(core.enabled, contains('tray'));
    expect(find.text('Install the AppIndicator extension.'), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  test('Permissions follow the services that need them', () async {
    const status = {
      'all_essential_granted': false,
      'permissions': [
        {'id': 'storage', 'required': true, 'granted': false},
        {'id': 'microphone', 'required': false, 'granted': false},
        {'id': 'battery', 'required': true, 'granted': true},
      ],
    };
    final core = ModuleCore();
    await Addons.of(core).load();
    final bare = neededPermissions(core, status);
    expect(bare['all_essential_granted'], isTrue);
    expect((bare['permissions'] as List).map((p) => p['id']), ['battery']);
    await Addons.of(core).change('files', true);
    final files = neededPermissions(core, status);
    expect(files['all_essential_granted'], isFalse);
    expect((files['permissions'] as List).map((p) => p['id']), [
      'storage',
      'battery',
    ]);
  });
}
