// Tests for how Covey recognises and labels a Server Agent (a paired agent without a UI) in device pickers.
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_limits_panel.dart';
import 'package:covey/features/device_kind.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  test('the kind comes from the device answer first, then the peers entry', () {
    expect(isServerAgent({'kind': 'server'}), isTrue);
    expect(isServerAgent({'kind': ''}), isFalse);
    expect(isServerAgent(null), isFalse);
    // A fresh answer without the kind wins over a stale peers entry.
    expect(
      isServerAgent(
        {'kind': 'server'},
        reading: {
          'capabilities': {'os': 'linux'},
        },
      ),
      isFalse,
    );
    expect(
      isServerAgent(
        {},
        reading: {
          'capabilities': {'os': 'linux', 'kind': 'server'},
        },
      ),
      isTrue,
    );
    expect(isServerAgent({}, reading: {'kind': 'server'}), isTrue);
    expect(
      ChatHost.peer({'id': 'dubai', 'name': 'dubai', 'kind': 'server'})
          .serverAgent,
      isTrue,
    );
    expect(ChatHost.peer({'id': 'poco', 'name': 'POCO'}).serverAgent, isFalse);
  });

  testWidgets('HostChipStrip marks a Server Agent with the server icon', (
    tester,
  ) async {
    await tester.binding.setSurfaceSize(const Size(360, 640));
    addTearDown(() => tester.binding.setSurfaceSize(null));
    await tester.pumpWidget(
      MaterialApp(
        home: Scaffold(
          body: HostChipStrip(
            hosts: [
              const ChatHost(null, 'This device'),
              ChatHost.peer({'id': 'dubai', 'name': 'dubai', 'kind': 'server'}),
              ChatHost.peer({'id': 'poco', 'name': 'POCO X6 Pro'}),
            ],
            selectedHostId: null,
            onSelect: (_) {},
          ),
        ),
      ),
    );
    expect(find.byIcon(serverAgentIcon), findsOneWidget);
    expect(find.byTooltip('Server Agent'), findsOneWidget);
    expect(
      find.descendant(
        of: find.widgetWithText(ChoiceChip, 'dubai'),
        matching: find.byIcon(serverAgentIcon),
      ),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
  });
}
