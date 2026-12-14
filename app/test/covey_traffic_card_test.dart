// Tests the Home traffic card: Covey-only rows by service, transport and link, the filter, the totals reset and the relay warning.
import 'package:covey/features/covey_traffic_card.dart';
import 'package:covey/features/terminal_traffic.dart';
import 'package:covey/features/traffic_light.dart' show formatBytesCompact;
import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

final _snapshot = {
  'since': DateTime.now()
      .subtract(const Duration(hours: 2))
      .millisecondsSinceEpoch,
  'records': [
    // The app's Tailscale node: wire bytes, plus an SSH stream inside it.
    {
      'service': 'tsnet',
      'transport': 'tailnet',
      'link': 'wlan0',
      'rx': 5000,
      'tx': 3000,
    },
    {
      'service': 'ssh',
      'transport': 'tailnet',
      'link': 'tsnet',
      'inner': true,
      'rx': 4000,
      'tx': 2000,
    },
    {
      'service': 'files',
      'transport': 'lan',
      'link': 'wlan0',
      'rx': 1 << 20,
      'tx': 100,
    },
    {
      'service': 'covey',
      'transport': 'relay',
      'link': 'rmnet_data2',
      'rx': 300,
      'tx': 200,
    },
    {
      'service': 'terminal',
      'transport': 'internet',
      'link': 'wlan0',
      'rx': 700,
      'tx': 50,
    },
  ],
};

TrafficRow _row(List<TrafficRow> rows, String id) =>
    rows.firstWhere((r) => r.id == id);

void main() {
  test('services count tunnelled bytes once, by purpose', () {
    final rows = trafficRows(
      _snapshot,
      TrafficView.service,
      terminalMeasured: true,
    );
    expect(rows.map((r) => r.id), ['tsnet', 'covey', 'terminal', 'files']);
    expect(_row(rows, 'tsnet').total, 8000);
    // SSH is part of the Terminal row.
    expect(_row(rows, 'terminal').total, 750 + 6000);
  });

  test('transports and links count wire bytes only', () {
    final transports = trafficRows(
      _snapshot,
      TrafficView.transport,
      terminalMeasured: true,
    );
    expect(_row(transports, 'tailnet').total, 8000);
    expect(transports.first.id, 'lan');
    final links = trafficRows(
      _snapshot,
      TrafficView.link,
      terminalMeasured: true,
    );
    expect(links.any((r) => r.id == 'tsnet'), isFalse);
    expect(_row(links, 'wlan0').label, 'Wi-Fi (wlan0)');
    expect(_row(links, 'rmnet_data2').label, 'Mobile data (rmnet_data2)');
    expect(trafficWire(_snapshot).rx, 5000 + (1 << 20) + 300 + 700);
  });

  test('link names', () {
    expect(linkName('enp3s0').$1, 'Ethernet (enp3s0)');
    expect(linkName('wlp2s0').$1, 'Wi-Fi (wlp2s0)');
    expect(linkName('ap0').$1, 'Hotspot (ap0)');
    expect(linkName('p2p-wlan0-0').$1, 'Wi-Fi Direct (p2p-wlan0-0)');
    expect(linkName('tailscale0').$1, 'Tailscale (tailscale0)');
    expect(linkName('unknown').$1, 'Other');
  });

  testWidgets('the filter switches between services, transports and links', (
    tester,
  ) async {
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: CoveyTrafficCard(snapshot: _snapshot, terminalMeasured: false),
        ),
      ),
    );
    expect(find.text('Covey traffic'), findsOneWidget);
    expect(find.text('SSH'), findsNothing); // part of Terminal
    // Linux without root: the Terminal row totals its SSH bytes only, marked with +.
    expect(find.text('live only'), findsNothing);
    expect(find.textContaining('+'), findsOneWidget);
    await tester.tap(find.text('Transport'));
    await tester.pumpAndSettle();
    expect(find.text('Covey relay'), findsOneWidget);
    expect(find.text('Direct (LAN)'), findsOneWidget);
    await tester.tap(find.text('Link'));
    await tester.pumpAndSettle();
    expect(find.text('Wi-Fi (wlan0)'), findsOneWidget);
    expect(find.text('Mobile data (rmnet_data2)'), findsOneWidget);
  });

  testWidgets('totals cover 24 hours or 7 days, not everything since boot', (
    tester,
  ) async {
    Map window(int rx) => {
      'since': 0,
      'records': [
        {
          'service': 'files',
          'transport': 'lan',
          'link': 'wlan0',
          'rx': rx,
          'tx': 0,
        },
      ],
    };
    final snapshot = {
      ..._snapshot,
      'windows': {'day': window(2048), 'week': window(10 * 1024)},
    };
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: CoveyTrafficCard(snapshot: snapshot, terminalMeasured: true),
        ),
      ),
    );
    expect(find.text('2.0 KiB'), findsOneWidget);
    await tester.tap(find.byKey(const ValueKey('home-traffic-period-week')));
    await tester.pumpAndSettle();
    expect(find.text('10.0 KiB'), findsOneWidget);
    expect(find.text('1.00 MiB'), findsNothing); // the since-boot count
  });

  testWidgets('activity dots show direction, and Terminal opens its screen', (
    tester,
  ) async {
    var opened = 0;
    final snapshot = {
      ..._snapshot,
      'active': [
        {'service': 'ssh', 'direction': 'in', 'peer': 'id-vivo', 'count': 1},
        // The same session reported as Terminal too: listed once.
        {
          'service': 'terminal',
          'direction': 'in',
          'peer': 'id-vivo',
          'count': 1,
        },
        {'service': 'files', 'direction': 'out', 'peer': 'id-poco', 'count': 2},
      ],
    };
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: CoveyTrafficCard(
            snapshot: snapshot,
            terminalMeasured: true,
            peerNames: const {'id-vivo': 'Vivo V50', 'id-poco': 'POCO'},
            onOpenTerminal: () => opened++,
          ),
        ),
      ),
    );
    await tester.tap(
      find.text('Service'),
    ); // the card keeps the last grouping chosen
    await tester.pumpAndSettle();
    expect(
      find.byKey(const ValueKey('home-activity-terminal-in')),
      findsOneWidget,
    );
    expect(
      find.byKey(const ValueKey('home-activity-terminal-out')),
      findsNothing,
    );
    expect(
      find.byKey(const ValueKey('home-activity-files-out')),
      findsOneWidget,
    );
    final dot = tester.widget<ActivityDot>(
      find.byKey(const ValueKey('home-activity-terminal-in')),
    );
    expect(dot.incoming, isTrue);
    expect(dot.flowing, isFalse); // no bytes measured yet: open but quiet
    expect(dot.tooltip, contains('Vivo V50 → this device'));
    expect('→ this device'.allMatches(dot.tooltip).length, 1);
    final files = tester.widget<ActivityDot>(
      find.byKey(const ValueKey('home-activity-files-out')),
    );
    expect(files.tooltip, contains('This device → POCO (2)'));
    await tester.tap(find.byKey(const ValueKey('home-traffic-open-terminal')));
    expect(opened, 1);
  });

  test('terminal programs get rates per connection, busiest first', () {
    final rates = TerminalRates();
    final t0 = DateTime(2026, 12, 10, 12);
    Map listing(int curl, int git, {bool gitOpen = true}) => {
      'socket_access': true,
      'processes': [
        {
          'pid': 10,
          'name': 'curl',
          'group': 'termux',
          'connections': [
            {'peer': '1.1.1.1:443', 'bytes_received': curl, 'bytes_sent': 100},
          ],
        },
        {
          'pid': 11,
          'name': 'git',
          'group': 'termux',
          'connections': [
            if (gitOpen)
              {'peer': '2.2.2.2:443', 'bytes_received': git, 'bytes_sent': 0},
          ],
        },
        {
          'pid': 1,
          'name': 'libcovey_core.so',
          'group': 'app',
          'connections': [
            {'peer': '3.3.3.3:443', 'bytes_received': 999, 'bytes_sent': 999},
          ],
        },
      ],
    };
    expect(rates.update(listing(1000, 5000), t0).map((p) => p.name), [
      'git',
      'curl',
    ]);
    final later = rates.update(
      listing(21000, 0, gitOpen: false),
      t0.add(const Duration(seconds: 2)),
    );
    expect(later.map((p) => p.name), ['curl']); // git closed its connection
    expect(later.single.rxRate, 10000);
    expect(later.single.txRate, 0);
  });

  testWidgets(
    'Terminal has a dot only for an SSH session, and its name stays whole',
    (tester) async {
      // A 360 dp phone: the test font draws every glyph as a full square, about 1.6x real width.
      tester.view.physicalSize = const Size(560, 900);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      Map snap(int terminalBytes, List active) => {
        'since': 0,
        'records': [
          {
            'service': 'terminal',
            'transport': 'internet',
            'link': 'wlan0',
            'rx': terminalBytes,
            'tx': terminalBytes,
          },
        ],
        'active': active,
      };
      Widget card(Map s) => MaterialApp(
        home: Scaffold(
          body: CoveyTrafficCard(
            snapshot: s,
            terminalMeasured: true,
            onOpenTerminal: () {},
          ),
        ),
      );
      await tester.pumpWidget(card(snap(1000, [])));
      await tester.tap(find.text('Service'));
      await tester.pumpAndSettle();
      // Traffic alone (the app's own bytes on Android) is no terminal session.
      await tester.pumpWidget(card(snap(9000000, [])));
      await tester.pump();
      expect(
        find.byKey(const ValueKey('home-activity-terminal-out')),
        findsNothing,
      );
      expect(
        find.byKey(const ValueKey('home-activity-terminal-in')),
        findsNothing,
      );
      expect(
        tester
            .renderObject<RenderParagraph>(find.text('Terminal'))
            .didExceedMaxLines,
        isFalse,
      );
      await tester.pumpWidget(
        card(
          snap(9000000, [
            {
              'service': 'terminal',
              'direction': 'in',
              'peer': 'laptop',
              'count': 1,
            },
          ]),
        ),
      );
      await tester.pump();
      expect(
        find.byKey(const ValueKey('home-activity-terminal-in')),
        findsOneWidget,
      );
      expect(tester.takeException(), isNull);
    },
  );

  testWidgets('totals line up at the right edge with or without a dot', (
    tester,
  ) async {
    final snapshot = {
      ..._snapshot,
      'active': [
        {'service': 'ssh', 'direction': 'out', 'peer': 'id-poco', 'count': 1},
      ],
    };
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: CoveyTrafficCard(
            snapshot: snapshot,
            terminalMeasured: true,
            onOpenTerminal: () {},
          ),
        ),
      ),
    );
    await tester.tap(find.text('Service'));
    await tester.pumpAndSettle();
    expect(
      find.byKey(const ValueKey('home-activity-terminal-out')),
      findsOneWidget,
    );
    final edges = <String, double>{};
    for (final id in ['tsnet', 'covey', 'terminal', 'files']) {
      final total = find.descendant(
        of: find.byKey(ValueKey('home-traffic-service-$id')),
        matching: find.byWidgetPredicate((w) => w is SizedBox && w.width == 72),
      );
      if (total.evaluate().isEmpty) continue;
      edges[id] = tester.getTopRight(total).dx;
    }
    expect(edges.length, greaterThan(2));
    expect(edges.values.toSet(), hasLength(1), reason: '$edges');
  });

  testWidgets('reset asks first and fits a 360 dp card', (tester) async {
    tester.view.physicalSize = const Size(560, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    var resets = 0;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: CoveyTrafficCard(
            snapshot: _snapshot,
            terminalMeasured: true,
            onOpenTerminal: () {},
            onOpenDetails: () {},
            onReset: () async => resets++,
          ),
        ),
      ),
    );
    expect(tester.takeException(), isNull);
    await tester.tap(find.byKey(const ValueKey('home-traffic-reset')));
    await tester.pumpAndSettle();
    expect(find.text('Reset Covey traffic totals?'), findsOneWidget);
    await tester.tap(find.text('Cancel'));
    await tester.pumpAndSettle();
    expect(resets, 0);
    await tester.tap(find.byKey(const ValueKey('home-traffic-reset')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const ValueKey('home-traffic-reset-confirm')));
    await tester.pumpAndSettle();
    expect(resets, 1);
    expect(find.text('Reset Covey traffic totals?'), findsNothing);
  });

  testWidgets('heavy relay traffic on metered data turns the card red', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(560, 900);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final t0 = DateTime(2026, 12, 12, 10);
    var now = t0;
    Map snap(int relayBytes, {bool metered = true}) => {
      'since': 0,
      'metered': metered,
      'records': [
        {
          'service': 'covey',
          'transport': 'relay',
          'link': 'rmnet_data2',
          'rx': relayBytes,
          'tx': 0,
        },
      ],
    };
    Widget card(Map s) => MaterialApp(
      home: Scaffold(
        body: CoveyTrafficCard(
          snapshot: s,
          terminalMeasured: true,
          clock: () => now,
        ),
      ),
    );
    final warning = find.byKey(const ValueKey('home-traffic-relay-warning'));
    Future<void> at(int secs, int bytes, {bool metered = true}) async {
      now = t0.add(Duration(seconds: secs));
      await tester.pumpWidget(card(snap(bytes, metered: metered)));
    }

    // 2 MiB every 3 s is 683 KiB/s; one interval is not enough to warn.
    const step = 2 << 20;
    await at(0, 0);
    await at(3, step);
    expect(warning, findsNothing);
    await at(6, 2 * step);
    expect(warning, findsOneWidget);
    expect(find.text('Relay 683 KiB/s on metered data'), findsOneWidget);
    final red = tester.widget<Card>(
      find.byKey(const ValueKey('home-covey-traffic')),
    );
    expect(red.color, isNotNull);
    expect(
      (red.shape as RoundedRectangleBorder).side.color,
      const Color(0xffb91c1c),
    );
    expect(tester.takeException(), isNull);
    // The same rate on an unmetered network is fine.
    await at(9, 3 * step, metered: false);
    expect(warning, findsNothing);
    // The rate drops: the warning clears once the window has moved past the burst.
    await at(12, 3 * step);
    await at(15, 3 * step);
    await at(18, 3 * step);
    await at(21, 3 * step);
    expect(warning, findsNothing);
    final calm = tester.widget<Card>(
      find.byKey(const ValueKey('home-covey-traffic')),
    );
    expect(calm.color, isNull);
  });

  test('totals keep three significant digits on one short line', () {
    expect(formatBytesCompact(0), '0 B');
    expect(formatBytesCompact(980), '980 B');
    expect(formatBytesCompact(2048), '2.0 KiB');
    expect(formatBytesCompact(797835182), '761 MiB');
    expect(formatBytesCompact(1057665679), '0.99 GiB');
    expect(formatBytesCompact(1024 * 1024), '1.00 MiB');
  });

  testWidgets('shows unified gateway summary row and opens gateway settings', (
    tester,
  ) async {
    var opened = false;
    final snap = {
      ..._snapshot,
      'terminal_measured': true,
      'gateway': {
        'mode': 'filter',
        'active': true,
        'proxy': true,
        'scopes': 2,
        'deny_count': 3,
        'peer_rules': 1,
        'blocked': 4,
      },
    };
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: CoveyTrafficCard(
            snapshot: snap,
            terminalMeasured: true,
            onOpenGateway: () => opened = true,
          ),
        ),
      ),
    );
    expect(find.byKey(const ValueKey('home-traffic-gateway')), findsOneWidget);
    expect(
      find.text(
        'Gateway · Filter sessions · 2 sessions · proxy · 4 blocked · 1 peer rule',
      ),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const ValueKey('home-traffic-gateway')));
    expect(opened, isTrue);
  });
}
