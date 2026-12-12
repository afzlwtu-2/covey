import 'dart:convert';
import 'dart:io';

import 'package:covey/features/chat/agents_style.dart';
import 'package:covey/features/peer_link_badge.dart';
import 'package:covey/features/phone_files.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

import 'widget_test.dart' show FakeCore;

final _peer = 'ab' * 32;

Map<String, PeerLink> _links(String service, Map<String, Object?> json) => {
  service: PeerLink.fromJson(json),
};

const _relay = {
  'transport': 'relay',
  'label': 'Relay',
  'tone': 'relayed',
  'detail': 'Through your Covey relay over the internet',
  'open': true,
};

const _lan = {
  'transport': 'lan',
  'label': 'LAN',
  'tone': 'direct',
  'network': 'ethernet',
  'detail': 'Direct on Ethernet (eth0) · 192.168.233.12:8731',
  'open': true,
};

class _RemoteCore extends FakeCore {
  @override
  Future<dynamic> run(List<String> arguments, {String? input}) async {
    if (arguments.first == 'peers') {
      return [
        {'id': 'laptop', 'name': 'Laptop', 'status': 'paired'},
      ];
    }
    if (arguments.first == 'list') {
      return {
        'entries': [
          {'name': 'Photos', 'path': 'Photos', 'kind': 'directory', 'size': 0},
        ],
      };
    }
    return super.run(arguments, input: input);
  }
}

void main() {
  tearDown(() => PeerLinkBadge.debugReader = null);

  test(
    'reads the agent link files and closes a held link that stopped beating',
    () async {
      final dir = await Directory.systemTemp.createTemp('peer-links');
      addTearDown(() => dir.delete(recursive: true));
      final folder = Directory('${dir.path}/links/$_peer')
        ..createSync(recursive: true);
      final now = DateTime.fromMillisecondsSinceEpoch(10000000);
      File('${folder.path}/ssh.json').writeAsStringSync(
        jsonEncode({..._relay, 'seen': now.millisecondsSinceEpoch - 1000}),
      );
      File('${folder.path}/files.json').writeAsStringSync(
        jsonEncode({..._lan, 'seen': now.millisecondsSinceEpoch - 60000}),
      );
      File('${folder.path}/desktop.json').writeAsStringSync('{not json');

      final links = await readPeerLinks(
        dir.path,
        _peer.toUpperCase(),
        now: now,
      );
      expect(links.keys, unorderedEquals(['ssh', 'files']));
      expect(links['ssh']!.label, 'Relay');
      expect(links['ssh']!.open, isTrue);
      expect(
        links['files']!.open,
        isFalse,
        reason: 'heartbeat older than 45 s',
      );
      expect(links['files']!.icon, Icons.settings_ethernet);
      expect(await readPeerLinks(dir.path, '../x'), isEmpty);
      expect(
        links['files']!.describe(now),
        'Direct on Ethernet (eth0) · 192.168.233.12:8731\nLast used 1 min ago',
      );
    },
  );

  testWidgets(
    'shows the link word in its tone and follows a relay → direct change',
    (tester) async {
      var current = _links('ssh', _relay);
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Center(
              child: PeerLinkBadge(
                peer: _peer,
                service: 'ssh',
                reader: (_) async => current,
              ),
            ),
          ),
        ),
      );
      await tester.pump();
      expect(find.text('Relay'), findsOneWidget);
      final palette = AgentsPalette.of(tester.element(find.text('Relay')));
      final relayText = tester.widget<Text>(find.text('Relay'));
      expect(relayText.style?.color, palette.warning);
      expect(find.bySemanticsLabel('Link: Relay'), findsOneWidget);

      current = _links('ssh', _lan);
      await tester.pump(const Duration(seconds: 3));
      await tester.pump();
      expect(find.text('Relay'), findsNothing);
      expect(find.text('LAN'), findsOneWidget);
      expect(
        tester.widget<Text>(find.text('LAN')).style?.color,
        palette.success,
      );

      // Without a tap action, a tap shows where the link goes.
      await tester.tap(find.text('LAN'));
      await tester.pump(const Duration(milliseconds: 500));
      expect(find.textContaining('Direct on Ethernet (eth0)'), findsOneWidget);
      await tester.pump(const Duration(seconds: 3));
    },
  );

  testWidgets('narrow space keeps a coloured icon instead of a cut word', (
    tester,
  ) async {
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Center(
            child: SizedBox(
              width: 40,
              child: PeerLinkBadge(
                peer: _peer,
                service: 'files',
                reader: (_) async => _links('files', {
                  'transport': 'tailnet',
                  'label': 'Tailscale',
                  'tone': 'overlay',
                }),
              ),
            ),
          ),
        ),
      ),
    );
    await tester.pump();
    expect(find.text('Tailscale'), findsNothing);
    expect(find.byKey(const ValueKey('peer-link-icon')), findsOneWidget);
    expect(find.byIcon(Icons.hub_outlined), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('placeholder until a link is recorded; tap runs the action', (
    tester,
  ) async {
    Map<String, PeerLink> current = const {};
    var taps = 0;
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: Row(
            children: [
              PeerLinkBadge(
                peer: _peer,
                service: 'files',
                reader: (_) async => current,
                onTap: () => taps++,
                placeholder: const Text('no link yet'),
              ),
            ],
          ),
        ),
      ),
    );
    await tester.pump();
    expect(find.text('no link yet'), findsOneWidget);
    current = _links('files', _relay);
    await tester.pump(const Duration(seconds: 3));
    await tester.pump();
    expect(find.text('no link yet'), findsNothing);
    await tester.tap(find.text('Relay'));
    expect(taps, 1);
    expect(tester.takeException(), isNull);
  });

  testWidgets(
    'a remote file pane on a 360 dp phone shows its link beside the device without overflow',
    (tester) async {
      tester.view.physicalSize = const Size(360, 760);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);
      PeerLinkBadge.debugReader = (peer) async =>
          peer == 'laptop' ? _links('files', _relay) : const {};
      await tester.pumpWidget(
        MaterialApp(
          home: FileManager(
            core: _RemoteCore(),
            remotePeer: const {
              'id': 'laptop',
              'name': 'Laptop',
              'status': 'paired',
            },
            remoteRoot: 'home',
          ),
        ),
      );
      await tester.pumpAndSettle();
      final badge = find.byKey(const ValueKey('file-pane-0-link'));
      expect(badge, findsOneWidget);
      // The test font is wide, so the chip may fall back to its icon; either way it says Relay.
      expect(find.bySemanticsLabel('Link: Relay'), findsOneWidget);
      // On the device row, right of the device name, inside the left pane.
      final device = tester.getRect(
        find.byKey(const ValueKey('file-pane-0-device')),
      );
      final chip = tester.getRect(badge);
      expect(chip.left, greaterThan(device.left));
      expect(chip.right, lessThanOrEqualTo(180));
      expect((chip.center.dy - device.center.dy).abs(), lessThan(12));
      // The toolbar no longer repeats the connection button.
      expect(
        find.byKey(const ValueKey('file-pane-0-connection')),
        findsNothing,
      );
      expect(find.byKey(const ValueKey('file-pane-1-link')), findsNothing);
      expect(tester.takeException(), isNull);
    },
  );
}
