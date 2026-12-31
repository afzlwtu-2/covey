// Checks a bare device's shell, service choices with their dependencies, monitoring, offline packages and imported themes against a core that behaves like `covey-core modules`.
import 'dart:async';
import 'dart:convert';

import 'package:covey/core/bridge.dart';
import 'package:covey/core/links.dart';
import 'package:covey/features/addon_store.dart';
import 'package:covey/features/addons.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_new.dart';
import 'package:covey/features/permission_wizard.dart';
import 'package:covey/features/modules.dart';
import 'package:covey/features/monitor.dart';
import 'package:covey/features/network_rules.dart';
import 'package:covey/features/packages.dart';
import 'package:covey/features/preset_editor.dart';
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

  /// What the repositories offer besides Covey's own add-ons, and what is installed of it.
  final repos = <Map>[
    {
      'url': 'https://covey.example/v1',
      'name': 'Covey',
      'key': '',
      'enabled': true,
      'builtin': true,
      'count': 10,
    },
  ];
  final plugins = <Map>[];
  final pluginSettings = <String, String>{};
  final presets = <String, Map>{};
  final pluginLinks = <String, String>{};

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
          'plugin_links': pluginLinks,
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
        if (arguments[1] == 'remove') packages = {};
        return {'supported': true, 'packages': packages};
      case 'store':
        if (broken) throw StateError('unreadable service inventory');
        return {
          'repos': repos,
          'items': [
            for (final d in _catalog)
              if (d.$3 == null)
                {
                  'id': d.$1,
                  'name': d.$2,
                  'type': 'addon',
                  'about': 'About ${d.$2}',
                  'repo': 'https://covey.example/v1',
                  'repo_name': 'Covey',
                  'version': '0.4.0',
                  'size': 6400000,
                  'on': enabled.contains(d.$1),
                },
            for (final p in plugins)
              if (repos.any(
                (r) => r['url'] == p['repo'] && r['enabled'] == true,
              ))
                p,
          ],
        };
      case 'install' || 'remove':
        final install = arguments.first == 'install';
        final id = arguments[1].split('/').last;
        final plugin = plugins
            .where(
              (p) =>
                  p['id'] == id &&
                  (install || p['on'] == true) &&
                  (!arguments[1].contains('/') ||
                      arguments[1].startsWith('${p['repo_name']}/')),
            )
            .firstOrNull;
        if (plugin != null) {
          plugin['on'] = install;
          plugin['installed'] = install ? plugin['version'] : '';
          plugin.remove('update');
        } else if (install) {
          enabled.add(id);
        } else {
          enabled.removeWhere((e) => e == id || _parent(e) == id);
        }
        return {'supported': true, 'packages': packages};
      case 'repo':
        final at = repos.indexWhere((r) => r['url'] == arguments.last);
        switch (arguments[1]) {
          case 'look':
            if (!arguments[2].startsWith('https://')) {
              throw StateError('no repository at ${arguments[2]}');
            }
            return {
              'url': arguments[2],
              'name': 'Samples',
              'about': 'Two examples',
              'key': 'ab' * 32,
              'packages': [
                {'id': 'linux-x86_64-hello', 'name': 'Hello'},
                {'id': 'android-aarch64-hello', 'name': 'Hello'},
                {'id': 'linux-x86_64-files'},
                {'id': 'linux-x86_64-tsnet'},
              ],
            };
          case 'add':
            repos.add({
              'url': arguments[2],
              'name': 'Samples',
              'key': arguments[3],
              'enabled': true,
              'builtin': false,
              'count': 1,
            });
          case 'on' || 'off':
            repos[at]['enabled'] = arguments[1] == 'on';
          case 'remove':
            repos.removeAt(at);
        }
        return {'repos': repos};
      case 'run' when arguments[2] == 'config':
        if (arguments[3] == 'get') {
          final text = pluginSettings[arguments[1]];
          if (text == null) throw StateError('no settings');
          return jsonDecode(text);
        }
        jsonDecode(input!);
        pluginSettings[arguments[1]] = input;
        return {'saved': arguments[1]};
      case 'plugin-data':
        final plugin = plugins.firstWhere((p) => p['id'] == arguments[2]);
        switch (arguments[1]) {
          case 'delete':
            plugin.remove('data');
          case 'export':
            return {'path': '${arguments[3]}/hello.coveydata', 'files': 1};
        }
        return {'files': 1};
      case 'preset':
        switch (arguments[1]) {
          case 'make':
            return {
              'covey_preset': 1,
              'addons': enabled.toList(),
              'plugins': [
                for (final p in plugins)
                  if (p['on'] == true)
                    {
                      'id': p['id'],
                      'key': p['key'],
                      'settings': {'greeting': 'Hello'},
                    },
              ],
              'run': [
                {
                  'args': ['theme', 'dark'],
                },
              ],
            };
          case 'save':
            presets[arguments[2]] = jsonDecode(input!) as Map;
          case 'show':
            return presets[arguments[2]];
          case 'remove':
            presets.remove(arguments[2]);
        }
        return {'presets': presets.keys.toList()};
      case 'open':
        return {'name': 'Hello', 'url': 'http://127.0.0.1:4000/.covey/once'};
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

Map _plugin(String repo, String name, String key) => {
  'id': 'hello',
  'name': 'Hello',
  'about': 'Greets you',
  'type': 'plugin',
  'repo': repo,
  'repo_name': name,
  'key': key,
  'version': '1.0.0',
  'size': 2100000,
  'on': false,
  'command': true,
  'page': true,
  'background': true,
};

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
        await tester.tap(find.byKey(const ValueKey('install-files')));
        await tester.pumpAndSettle();
        expect(core.enabled, {'files'});
        expect(find.text('Covey · Installed · choose extras'), findsOneWidget);
        await tester.tap(find.byKey(const ValueKey('item-files')));
        await tester.pumpAndSettle();
        await tester.ensureVisible(find.byKey(const ValueKey('addon-vaults')));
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
    await tester.pumpWidget(MaterialApp(home: StoreScreen(core: core)));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('item-files')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('remove-files')));
    await tester.pumpAndSettle();
    expect(
      find.textContaining('also turns off Folder sync, Vaults'),
      findsOneWidget,
    );
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    expect(core.enabled, contains('files'));
    await tester.tap(find.byKey(const ValueKey('remove-files')));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, 'Remove'));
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
    await tester.pumpWidget(MaterialApp(home: StoreScreen(core: core)));
    await tester.pumpAndSettle();
    // A failure shows where it happened, and goes with the next try.
    final failed = core.downloading = Completer<void>();
    await tester.tap(find.byKey(const ValueKey('install-files')));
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
    await tester.tap(find.byKey(const ValueKey('install-files')));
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

  testWidgets('Only helpers are removed under Downloaded packages', (
    tester,
  ) async {
    final core = ModuleCore(['files']);
    core.packages = {
      for (final kind in ['files', 'tsnet', 'hello'])
        'linux-x86_64-$kind': {
          'id': 'linux-x86_64-$kind',
          'name': kind == 'hello' ? 'Hello there' : '',
          'version': '0.4.0',
          'bytes': 6000000,
        },
    };
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: PackageScreen(core: core)));
    await tester.pumpAndSettle();
    expect(find.text('Files'), findsOneWidget);
    expect(find.text('Hello there'), findsOneWidget);
    expect(find.byType(PopupMenuButton<String>), findsOneWidget);
    expect(
      find.byKey(const ValueKey('package-menu-linux-x86_64-tsnet')),
      findsOneWidget,
    );
  });

  testWidgets('A repository is looked at, trusted, switched off and removed', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    const address = 'https://plugins.example/covey';
    final core = ModuleCore();
    core.plugins.add(_plugin(address, 'Samples', 'ab' * 32));
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: StoreScreen(core: core)));
    await tester.pumpAndSettle();
    expect(find.byKey(ValueKey('repo-$address')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('repositories')));
    await tester.pumpAndSettle();
    expect(find.byTooltip('Remove Covey'), findsNothing);
    await tester.tap(find.byKey(const ValueKey('add-repository')));
    await tester.pumpAndSettle();
    Future<void> next(String text) async {
      await tester.enterText(
        find.byKey(const ValueKey('repository-address')),
        text,
      );
      await tester.tap(find.byKey(const ValueKey('repository-next')));
      await tester.pumpAndSettle();
    }

    await next('nowhere');
    expect(find.text('no repository at nowhere'), findsOneWidget);
    await next(address);
    expect(find.text('Hello, Files'), findsOneWidget);
    expect(find.textContaining('only if you trust'), findsOneWidget);
    expect(core.repos, hasLength(1));
    await tester.tap(find.byKey(const ValueKey('repository-next')));
    await tester.pumpAndSettle();
    // It is added with the key that was shown.
    expect(core.repos.last['key'], 'ab' * 32);
    expect(find.text('1 add-on'), findsOneWidget);
    await tester.pageBack();
    await tester.pumpAndSettle();
    expect(find.text('Covey, Samples'), findsOneWidget);
    // Its chip leaves only what it offers.
    final chip = find.byKey(const ValueKey('repo-$address'));
    await tester.ensureVisible(chip);
    await tester.tap(chip);
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('item-files')), findsNothing);
    expect(find.byKey(const ValueKey('item-hello')), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('repositories')));
    await tester.pumpAndSettle();
    await tester.tap(find.byType(Switch).last);
    await tester.pumpAndSettle();
    expect(find.text('Off'), findsOneWidget);
    await tester.tap(find.byTooltip('Remove Samples'));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, 'Remove'));
    await tester.pumpAndSettle();
    expect(core.repos, hasLength(1));
    await tester.pageBack();
    await tester.pumpAndSettle();
    // The chosen repository is gone, and so is the choice.
    expect(find.byKey(const ValueKey('item-files')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('A plugin is found, installed, opened, set up and removed', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore();
    // Two repositories have a plugin with the same name.
    for (final (name, key) in [('One', 'aa'), ('Two', 'bb')]) {
      final url = 'https://${name.toLowerCase()}.example';
      core.repos.add({'url': url, 'name': name, 'enabled': true, 'count': 1});
      core.plugins.add(_plugin(url, name, key));
    }
    core.pluginSettings['hello'] = '{"greeting":"Hello"}';
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: StoreScreen(core: core)));
    await tester.pumpAndSettle();
    await tester.enterText(find.byKey(const ValueKey('store-search')), 'hello');
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('item-files')), findsNothing);
    expect(find.byKey(const ValueKey('item-hello')), findsNWidgets(2));
    await tester.tap(find.byKey(const ValueKey('install-hello')).last);
    await tester.pumpAndSettle();
    expect(core.asked, contains(equals(['install', 'Two/hello'])));
    expect(find.text('Two · Installed'), findsOneWidget);
    await tester.tap(find.text('Two · Installed'));
    await tester.pumpAndSettle();
    expect(find.textContaining('Not made by Covey'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('open-hello')));
    await tester.pumpAndSettle();
    expect(core.calls.last.first, 'open-page');
    final row = find.byKey(const ValueKey('plugin-settings'));
    await tester.ensureVisible(row);
    await tester.tap(row);
    await tester.pumpAndSettle();
    final text = find.byKey(const ValueKey('settings-text'));
    await tester.enterText(text, 'not json');
    await tester.tap(find.text('Save'));
    await tester.pumpAndSettle();
    expect(text, findsOneWidget);
    expect(core.pluginSettings['hello'], contains('Hello'));
    await tester.enterText(text, '{"greeting":"Salam"}');
    await tester.tap(find.text('Save'));
    await tester.pumpAndSettle();
    expect(text, findsNothing);
    expect(core.pluginSettings['hello'], contains('Salam'));
    final remove = find.byKey(const ValueKey('remove-hello'));
    await tester.ensureVisible(remove);
    await tester.tap(remove);
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, 'Remove'));
    await tester.pumpAndSettle();
    expect(core.plugins.last['on'], isFalse);
    expect(find.byKey(const ValueKey('install-hello')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('Updates, refusals and unreachable repositories are shown', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore();
    core.repos.first['error'] = 'could not be reached';
    core.repos.add({'url': 'https://one', 'name': 'One', 'enabled': true});
    core.plugins
      ..add({
        ..._plugin('https://one', 'One', 'aa'),
        'on': true,
        'installed': '0.9.0',
        'update': true,
      })
      ..add({
        ..._plugin('https://one', 'One', 'aa'),
        'id': 'later',
        'name': 'Later',
        'link': true,
        'refused': 'needs Covey 9.0 or newer',
      });
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: StoreScreen(core: core)));
    await tester.pumpAndSettle();
    expect(find.text('Covey: could not be reached'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('show-installed')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Update'));
    await tester.pumpAndSettle();
    expect(core.plugins.first['installed'], '1.0.0');
    expect(find.text('Update'), findsNothing);
    await tester.ensureVisible(find.byKey(const ValueKey('show-links')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('show-links')));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('item-hello')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('item-later')));
    await tester.pumpAndSettle();
    expect(
      find.text('Cannot be installed: it needs Covey 9.0 or newer.'),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('Updates stand first, are counted and installed together', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore();
    core.repos.add({'url': 'https://one', 'name': 'One', 'enabled': true});
    for (final id in ['hello', 'zebra']) {
      core.plugins.add({
        ..._plugin('https://one', 'One', 'aa'),
        'id': id,
        'name': id,
        'on': true,
        'installed': '0.9.0',
        'update': true,
      });
    }
    await Addons.of(core).load();
    final store = AddonStore.of(core);
    await store.check();
    expect(store.updates, hasLength(2));
    await tester.pumpWidget(MaterialApp(home: StoreScreen(core: core)));
    await tester.pumpAndSettle();
    expect(find.text('Updates · 2'), findsOneWidget);
    expect(find.text('0.9.0 → 1.0.0 · One'), findsNWidgets(2));
    expect(
      tester.getTopLeft(find.byKey(const ValueKey('item-zebra'))).dy,
      lessThan(tester.getTopLeft(find.text('Everything else')).dy),
    );
    await tester.tap(find.byKey(const ValueKey('update-all')));
    await tester.pumpAndSettle();
    expect(core.plugins.map((p) => p['installed']), ['1.0.0', '1.0.0']);
    expect(find.byKey(const ValueKey('store-updates')), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('A plugin is removed with its data only when asked', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore();
    core.repos.add({'url': 'https://one', 'name': 'One', 'enabled': true});
    final plugin = {
      ..._plugin('https://one', 'One', 'aa'),
      'on': true,
      'installed': '1.0.0',
      'data': 2300,
    };
    core.plugins.add(plugin);
    await Addons.of(core).load();
    final store = AddonStore.of(core);
    await store.open();
    await tester.pumpWidget(
      MaterialApp(
        home: StoreItemScreen(core: core, itemKey: AddonStore.keyOf(plugin)),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('3 KB'), findsOneWidget);
    final menu = find.byKey(const ValueKey('plugin-data-menu'));
    await tester.tap(menu);
    await tester.pumpAndSettle();
    expect(find.text('Export data…'), findsOneWidget);
    expect(find.text('Import data…'), findsOneWidget);
    await tester.tapAt(const Offset(5, 700));
    await tester.pumpAndSettle();
    expect(
      await store.exportData(plugin, '/tmp/out'),
      '/tmp/out/hello.coveydata',
    );
    expect(await store.importData(plugin, '/tmp/x.coveydata'), isTrue);
    Future<void> remove({required bool data}) async {
      await tester.tap(find.byKey(const ValueKey('remove-hello')));
      await tester.pumpAndSettle();
      if (data) {
        await tester.tap(find.byKey(const ValueKey('remove-data')));
        await tester.pumpAndSettle();
        expect(find.textContaining('cannot be brought back'), findsOneWidget);
      }
      await tester.tap(find.widgetWithText(FilledButton, 'Remove'));
      await tester.pumpAndSettle();
    }

    await remove(data: false);
    expect(plugin['data'], 2300);
    expect(find.textContaining('used again when you install'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('install-hello')));
    await tester.pumpAndSettle();
    await remove(data: true);
    expect(core.asked.last, isNot(contains('delete')));
    expect(core.asked, contains(equals(['plugin-data', 'delete', 'hello'])));
    expect(plugin['data'], isNull);
    expect(menu, findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('A preset is chosen, changed, saved and deleted', (tester) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore(['files', 'sync', 'share']);
    core.repos.add({
      'url': 'https://one',
      'name': 'One',
      'key': 'aa',
      'enabled': true,
    });
    core.plugins.add(_plugin('https://one', 'One', 'aa'));
    await Addons.of(core).load();
    var choice = const PresetChoice(presetNeeded);
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: StatefulBuilder(
            builder: (context, setState) => PresetField(
              core: core,
              value: choice,
              onChanged: (v) => setState(() => choice = v),
            ),
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('Automatic'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('ssh-preset-edit')));
    await tester.pumpAndSettle();
    Future<void> tap(String key) async {
      final at = find.byKey(ValueKey(key));
      await tester.scrollUntilVisible(at, 200);
      await tester.pumpAndSettle();
      await tester.tap(at);
      await tester.pumpAndSettle();
    }

    // Extras follow what they belong to, both ways.
    expect(find.byKey(const ValueKey('preset-sync')), findsOneWidget);
    await tap('preset-files');
    expect(find.byKey(const ValueKey('preset-sync')), findsNothing);
    await tap('preset-agents');
    await tap('preset-agents.host');
    await tap('preset-codex');
    await tap('preset-plugin-hello');
    await tap('preset-settings-hello');
    await tester.enterText(
      find.byKey(const ValueKey('settings-text')),
      '{"greeting":"Salam"}',
    );
    await tester.tap(find.text('Save'));
    await tester.pumpAndSettle();
    expect(find.text('Also runs 1 Covey command there.'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('preset-menu')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Save as preset'));
    await tester.pumpAndSettle();
    await tester.enterText(find.byType(TextField), 'Office');
    await tester.tap(find.widgetWithText(FilledButton, 'Save'));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('preset-use')));
    await tester.pumpAndSettle();
    expect(choice.id, '=Office');
    expect(choice.json, core.presets['Office']);
    expect((choice.json!['addons'] as List).toSet(), {
      'share',
      'agents',
      'agents.host',
      'codex',
    });
    expect(choice.json!['plugins'], [
      {
        'id': 'hello',
        'key': 'aa',
        'settings': {'greeting': 'Salam'},
      },
    ]);
    // The new device learns where the plugin's updates come from.
    expect(choice.json!['repos'], [
      {'url': 'https://one', 'key': 'aa', 'name': 'One'},
    ]);
    expect(choice.json!['run'], hasLength(1));
    expect(find.text('Office'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('ssh-preset-edit')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('preset-menu')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Delete preset'));
    await tester.pumpAndSettle();
    await tester.tap(find.widgetWithText(FilledButton, 'Delete'));
    await tester.pumpAndSettle();
    expect(core.presets, isEmpty);
    expect(choice.id, presetNeeded);
    expect(choice.json, isNull);
    expect(tester.takeException(), isNull);
  });

  testWidgets('A link that is not installed counts as turned off', (
    tester,
  ) async {
    final core = ModuleCore();
    expect((await NetworkRules.load(core)).allows('relay'), isTrue);
    await Addons.of(core).load();
    final rules = await NetworkRules.load(core);
    expect(rules.allows('relay'), isFalse);
    expect(rules.allows('tailnet'), isFalse);
    expect(rules.allows('direct'), isTrue);
    core.pluginLinks['tcplink'] = 'TCP link';
    core.enabled.add('relay');
    await Addons.of(core).load();
    expect((await NetworkRules.load(core)).allows('relay'), isTrue);
    expect(DeviceLinks.of(core).has('tcplink'), isTrue);
    expect(pluginLinkName('tcplink'), 'TCP link');
  });

  testWidgets('A server shows what it runs, who uses it and what is waiting', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(360, 740));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    final core = ModuleCore()..serverProblem = 'offline';
    await Addons.of(core).load();
    await tester.pumpWidget(MaterialApp(home: StoreScreen(core: core)));
    await tester.pumpAndSettle();
    final row = find.byKey(const ValueKey('server-addons-srv'));
    await tester.scrollUntilVisible(
      row,
      300,
      scrollable: find
          .descendant(
            of: find.byType(ListView),
            matching: find.byType(Scrollable),
          )
          .first,
    );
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
    await tester.pumpWidget(MaterialApp(home: StoreScreen(core: core)));
    await tester.pumpAndSettle();
    final install = find.byKey(const ValueKey('install-tray'));
    expect(find.byKey(const ValueKey('tray-hint')), findsNothing);
    await tester.tap(install);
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
