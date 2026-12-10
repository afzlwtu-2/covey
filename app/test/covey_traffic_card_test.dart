// Tests the Home traffic card: Covey-only rows by service, transport and link, and the filter.
import 'package:covey/features/covey_traffic_card.dart';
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
    expect(rows.map((r) => r.id), [
      'tsnet',
      'covey',
      'terminal',
      'files',
      'ssh',
    ]);
    expect(_row(rows, 'ssh').total, 6000);
    expect(_row(rows, 'tsnet').total, 8000);
    expect(_row(rows, 'terminal').total, 750);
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
    expect(find.text('SSH'), findsOneWidget);
    expect(find.text('not measured'), findsOneWidget);
    await tester.tap(find.text('Transport'));
    await tester.pumpAndSettle();
    expect(find.text('Covey relay'), findsOneWidget);
    expect(find.text('Direct (LAN)'), findsOneWidget);
    await tester.tap(find.text('Link'));
    await tester.pumpAndSettle();
    expect(find.text('Wi-Fi (wlan0)'), findsOneWidget);
    expect(find.text('Mobile data (rmnet_data2)'), findsOneWidget);
  });
}
