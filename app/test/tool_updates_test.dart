// Tests the agent CLI updates UI against a fake updates API: the compact line per device, the metered warning, copies from a paired device, settings, free Wi-Fi names, skipping a tool and following a running update.

import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_list.dart';
import 'package:covey/features/chat/tool_updates.dart';
import 'package:flutter/gestures.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

Map<String, dynamic> _status({
  bool free = false,
  String why = 'metered network',
  String ssid = '',
  String running = '',
  Map<String, dynamic>? settings,
  List<Map<String, dynamic>>? tools,
}) => {
  'registry': 1,
  'free': free,
  'why': why,
  'running': running,
  'plan': running.isNotEmpty
      ? 'Updating $running…'
      : '2 updates wait for an unmetered network ($why)',
  'network': {
    'online': true,
    'metered': !free,
    'wifi': ssid.isNotEmpty,
    'ssid': ssid,
    'source': 'networkmanager',
  },
  'settings': settings ?? <String, dynamic>{},
  'holds': [
    {'tool': 'claude', 'where': '~/.claude/settings.json', 'done': true},
  ],
  'checked_at': DateTime.now().millisecondsSinceEpoch ~/ 1000,
  'tools':
      tools ??
      [
        {
          'id': 'claude',
          'name': 'Claude Code',
          'installed': '2.1.340',
          'latest': '2.1.345',
          'update': true,
          'state': 'available',
          'kind': 'native',
          'path': '/home/u/.local/bin/claude',
        },
        {
          'id': 'codex',
          'name': 'Codex',
          'installed': '0.175.0',
          'latest': '0.176.0',
          'update': true,
          'state': 'available',
          'peer': 'Vivo',
          'peer_id': 'vivo',
        },
        {
          'id': 'qwen',
          'name': 'Qwen Code',
          'installed': '0.29.0',
          'latest': '0.29.0',
          'update': false,
          'state': 'current',
        },
      ],
};

class _Fake extends ChatClient {
  _Fake(this.byHost) : super('/nonexistent/chat.sock');

  /// Device (null = this one) → its updates status; a missing device answers 404.
  final Map<String?, Map<String, dynamic>> byHost;
  final calls = <String>[];
  final bodies = <String, Object?>{};

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    final key = '$method ${host ?? ''}$path';
    calls.add(key);
    bodies[key] = body;
    if (path.startsWith('/updates')) {
      final s = byHost[host];
      if (s == null) throw ChatError('not_found', 'no updates API');
      switch ((method, path)) {
        case ('GET', '/updates') || ('POST', '/updates/check'):
          return s;
        case ('PUT', '/updates/settings'):
          s['settings'] = Map<String, dynamic>.from(body! as Map);
          return s;
      }
      return {'status': 'started'};
    }
    switch ((method, path)) {
      case ('GET', ''):
        return {'sessions': <Object>[], 'providers': <Object>[]};
      case ('GET', '/quota'):
        return {'quotas': <Object>[]};
    }
    return {'status': 'ok'};
  }
}

Widget _tab(_Fake client) => MaterialApp(
  home: Scaffold(
    body: AgentChatsTab(
      core: LocalCore(),
      peers: const [
        {'id': 'poco', 'name': 'POCO', 'status': 'paired'},
        {'id': 'old', 'name': 'Old phone', 'status': 'paired'},
      ],
      client: client,
    ),
  ),
);

Widget _sheet(_Fake client, {Duration poll = const Duration(seconds: 3)}) =>
    MaterialApp(
      home: Scaffold(
        body: ToolUpdatesSheet(
          client: client,
          host: null,
          hostName: 'Laptop',
          pollEvery: poll,
        ),
      ),
    );

void main() {
  testWidgets(
    'one compact line per device with updates; old Covey is left out',
    (tester) async {
      tester.view.physicalSize = const Size(420, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      final client = _Fake({
        null: _status(),
        'poco': _status(
          tools: [
            {
              'id': 'agy',
              'name': 'Antigravity',
              'installed': '1.5.20',
              'latest': '1.5.28',
              'update': true,
              'state': 'available',
            },
          ],
        ),
      });
      await tester.pumpWidget(_tab(client));
      await tester.pumpAndSettle();

      // Each device with something to install, named, whichever chip is picked.
      expect(find.byKey(const ValueKey('tool-updates-local')), findsOneWidget);
      expect(find.byKey(const ValueKey('tool-updates-poco')), findsOneWidget);
      expect(find.byKey(const ValueKey('tool-updates-old')), findsNothing);
      expect(
        find.textContaining('Copying from Vivo · 2 updates'),
        findsOneWidget,
      );
      expect(
        find.textContaining('Waiting for unmetered Wi-Fi · 1 update'),
        findsOneWidget,
      );
      expect(find.text('Claude Code, Codex'), findsOneWidget);
      // The header button carries this device's count.
      expect(
        find.descendant(
          of: find.byKey(const ValueKey('agent-tool-updates')),
          matching: find.text('2'),
        ),
        findsOneWidget,
      );

      await tester.tap(find.byKey(const ValueKey('tool-updates-poco')));
      await tester.pumpAndSettle();
      expect(find.text('Tool updates · POCO'), findsOneWidget);
      expect(find.text('1.5.20 → 1.5.28'), findsOneWidget);
    },
  );

  testWidgets('nothing to install: no line, the header button still opens it', (
    tester,
  ) async {
    final client = _Fake({
      null: _status(
        tools: [
          {
            'id': 'qwen',
            'name': 'Qwen Code',
            'installed': '0.29.0',
            'latest': '0.29.0',
            'update': false,
            'state': 'current',
          },
        ],
      ),
    });
    await tester.pumpWidget(_tab(client));
    await tester.pumpAndSettle();
    expect(find.byKey(const ValueKey('tool-updates-local')), findsNothing);
    await tester.tap(find.byKey(const ValueKey('agent-tool-updates')));
    await tester.pumpAndSettle();
    expect(find.text('Tool updates · This device'), findsOneWidget);
    expect(find.byIcon(Icons.check), findsOneWidget);
  });

  testWidgets('metered: Update now asks first; Wait sends nothing', (
    tester,
  ) async {
    final client = _Fake({null: _status()});
    await tester.pumpWidget(_sheet(client));
    await tester.pumpAndSettle();
    expect(find.text('Wi-Fi · metered'), findsNothing);
    expect(find.byKey(const ValueKey('tool-updates-network')), findsOneWidget);
    expect(find.text('metered'), findsOneWidget);
    expect(find.text('2.1.340 → 2.1.345'), findsOneWidget);

    await tester.tap(find.byKey(const ValueKey('tool-update-claude-now')));
    await tester.pumpAndSettle();
    expect(find.text('Update Claude Code now?'), findsOneWidget);
    await tester.tap(find.text('Wait'));
    await tester.pumpAndSettle();
    expect(client.calls, isNot(contains('POST /updates/tools/claude')));

    await tester.tap(find.byKey(const ValueKey('tool-update-claude-now')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('tool-update-metered-ok')));
    await tester.pumpAndSettle();
    expect(client.calls, contains('POST /updates/tools/claude'));
  });

  testWidgets('a copy from a paired device on the LAN needs no warning', (
    tester,
  ) async {
    final client = _Fake({null: _status()});
    await tester.pumpWidget(_sheet(client));
    await tester.pumpAndSettle();
    expect(find.text('0.175.0 → 0.176.0 · on Vivo'), findsOneWidget);
    expect(find.byTooltip('Copy from Vivo now'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('tool-update-codex-now')));
    await tester.pumpAndSettle();
    expect(find.text('Update Codex now?'), findsNothing);
    expect(client.calls, contains('POST /updates/tools/codex'));
  });

  testWidgets('unmetered Wi-Fi updates at once', (tester) async {
    final client = _Fake({
      null: _status(
        free: true,
        why: 'unmetered Wi-Fi T-Guest',
        ssid: 'T-Guest',
      ),
    });
    await tester.pumpWidget(_sheet(client));
    await tester.pumpAndSettle();
    expect(find.text('Wi-Fi T-Guest · unmetered'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('tool-update-claude-now')));
    await tester.pumpAndSettle();
    expect(find.byType(AlertDialog), findsNothing);
    expect(client.calls, contains('POST /updates/tools/claude'));
  });

  testWidgets('settings: switches and free Wi-Fi names keep each other', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(420, 1400);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final client = _Fake({
      null: _status(
        ssid: 'Home',
        why: 'Wi-Fi Home is not on the free list',
        settings: {
          'free_wifi': ['T-Guest'],
        },
      ),
    });
    await tester.pumpWidget(_sheet(client));
    await tester.pumpAndSettle();
    await tester.tap(find.text('Settings'));
    await tester.pumpAndSettle();
    expect(
      find.text('Free Wi-Fi: only these networks count as unmetered.'),
      findsOneWidget,
    );

    await tester.tap(find.byKey(const ValueKey('tool-updates-auto')));
    await tester.pumpAndSettle();
    expect(client.bodies['PUT /updates/settings'], {
      'free_wifi': ['T-Guest'],
      'auto': false,
    });

    // The network it is on now, in one tap.
    await tester.tap(find.byKey(const ValueKey('tool-updates-wifi-current')));
    await tester.pumpAndSettle();
    expect(client.bodies['PUT /updates/settings'], {
      'free_wifi': ['T-Guest', 'Home'],
      'auto': false,
    });
    expect(
      find.byKey(const ValueKey('tool-updates-wifi-current')),
      findsNothing,
    );

    // Another by name.
    await tester.tap(find.byKey(const ValueKey('tool-updates-wifi-new')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const ValueKey('tool-updates-wifi-name')),
      'T3-Floor-2 (5G)',
    );
    await tester.tap(find.byKey(const ValueKey('tool-updates-wifi-add')));
    await tester.pumpAndSettle();
    expect((client.bodies['PUT /updates/settings']! as Map)['free_wifi'], [
      'T-Guest',
      'Home',
      'T3-Floor-2 (5G)',
    ]);

    // Remove one.
    await tester.tap(
      find.descendant(
        of: find.byKey(const ValueKey('tool-updates-wifi-T-Guest')),
        matching: find.byType(Icon),
      ),
    );
    await tester.pumpAndSettle();
    expect((client.bodies['PUT /updates/settings']! as Map)['free_wifi'], [
      'Home',
      'T3-Floor-2 (5G)',
    ]);

    await tester.tap(find.byKey(const ValueKey('tool-updates-hold')));
    await tester.pumpAndSettle();
    expect((client.bodies['PUT /updates/settings']! as Map)['hold'], false);
  });

  testWidgets('a tool can be left alone, by touch or right click', (
    tester,
  ) async {
    final client = _Fake({null: _status()});
    await tester.pumpWidget(_sheet(client));
    await tester.pumpAndSettle();
    await tester.longPress(find.byKey(const ValueKey('tool-update-claude')));
    await tester.pumpAndSettle();
    expect(find.text('/home/u/.local/bin/claude'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('tool-menu-skip')));
    await tester.pumpAndSettle();
    expect(client.bodies['PUT /updates/settings'], {
      'skip': ['claude'],
    });

    // The agent marks it skipped on its next answer.
    final tools = client.byHost[null]!['tools'] as List;
    (tools.first as Map)['state'] = 'skipped';
    await tester.tap(find.byKey(const ValueKey('tool-updates-check')));
    await tester.pumpAndSettle();
    expect(find.textContaining('Covey leaves it alone'), findsOneWidget);
    expect(find.byKey(const ValueKey('tool-update-claude-now')), findsNothing);

    await tester.tap(
      find.byKey(const ValueKey('tool-update-claude')),
      buttons: kSecondaryButton,
    );
    await tester.pumpAndSettle();
    expect(find.text('Let Covey update it again'), findsOneWidget);
    await tester.tap(find.text('Let Covey update it again'));
    await tester.pumpAndSettle();
    expect(client.bodies['PUT /updates/settings'], {'skip': <String>[]});
  });

  testWidgets('a running update is followed until it is done', (tester) async {
    final client = _Fake({null: _status(running: 'claude')});
    await tester.pumpWidget(_sheet(client, poll: const Duration(seconds: 1)));
    await tester.pump();
    await tester.pump();
    expect(find.text('Updating claude…'), findsOneWidget);
    // While one runs, no other starts.
    expect(find.byKey(const ValueKey('tool-update-codex-now')), findsNothing);
    final before = client.calls.where((c) => c == 'GET /updates').length;

    client.byHost[null] = _status(
      tools: [
        {
          'id': 'claude',
          'name': 'Claude Code',
          'installed': '2.1.345',
          'latest': '2.1.345',
          'update': false,
          'state': 'updated',
        },
      ],
    );
    await tester.pump(const Duration(seconds: 1));
    await tester.pump();
    expect(client.calls.where((c) => c == 'GET /updates').length, before + 1);
    expect(find.text('2.1.345 · updated'), findsOneWidget);
    // Done: polling stops.
    await tester.pump(const Duration(seconds: 5));
    expect(client.calls.where((c) => c == 'GET /updates').length, before + 1);
  });

  test('summary lines', () {
    expect(ToolUpdates(_status()).summary, 'Copying from Vivo · 2 updates');
    expect(
      ToolUpdates(_status(settings: {'from_peers': false})).summary,
      'Waiting for unmetered Wi-Fi · 2 updates',
    );
    expect(
      ToolUpdates(_status(settings: {'auto': false, 'from_peers': false}))
          .summary,
      'Automatic updates off · 2 updates',
    );
    expect(
      ToolUpdates(_status(free: true, settings: {'from_peers': false})).summary,
      'Installing on this network · 2 updates',
    );
    expect(
      toolVersionText({'id': 'termux', 'packages': 12, 'update': true}),
      '12 packages to upgrade',
    );
    final failed = ToolUpdates(
      _status(
        tools: [
          {
            'id': 'agy',
            'name': 'Antigravity',
            'state': 'failed',
            'update': true,
          },
        ],
      ),
    );
    expect(failed.summary, 'Waiting for unmetered Wi-Fi · 1 update · 1 failed');
    expect(failed.notable, isTrue);
    expect(failed.waiting, isTrue);
    expect(
      ToolUpdates(_status(free: true, settings: {'from_peers': false})).waiting,
      isFalse,
    );
  });
}
