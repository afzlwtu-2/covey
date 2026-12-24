// Shows the question box, the requests panel and the compact size on a device without an agent: flutter run -t tool/chat_requests_preview.dart (each row opens a chat).
import 'package:covey/features/chat/accounts_screen.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/chat_thread.dart';
import 'package:material_ui/material_ui.dart';

import '../test/fake_requests_client.dart';

void main() => runApp(
  MaterialApp(
    theme: ThemeData(colorSchemeSeed: const Color(0xFF3F7D58)),
    darkTheme: ThemeData(
      colorSchemeSeed: const Color(0xFF3F7D58),
      brightness: Brightness.dark,
    ),
    home: const _Scenes(),
  ),
);

class _Scenes extends StatelessWidget {
  const _Scenes();

  @override
  Widget build(BuildContext context) {
    void open(FakeRequestsClient client) => Navigator.push(
      context,
      MaterialPageRoute<void>(
        builder: (c) => Scaffold(
          body: ChatThreadView(
            thread: ChatThread(client, null, 'c1'),
            hostName: (_) => 'laptop',
            onClose: () => Navigator.pop(c),
          ),
        ),
      ),
    );
    return Scaffold(
      body: SafeArea(
        child: ListView(
          children: [
            ListTile(
              title: const Text('Question'),
              onTap: () => open(
                FakeRequestsClient()
                  ..extra = {'requests': fakeRequestCounts, 'status': 'waiting'}
                  ..items = [fakeAsk()],
              ),
            ),
            for (final waiting in [false, true])
              ListTile(
                title: Text(waiting ? 'Waiting for the limit' : 'Limit hit'),
                onTap: () => open(
                  FakeRequestsClient()
                    ..extra = {
                      'status': 'idle',
                      if (waiting) 'wait_quota': true,
                      if (waiting)
                        'quota_wait': DateTime.now()
                            .add(const Duration(minutes: 2))
                            .millisecondsSinceEpoch,
                    }
                    ..items = [
                      {
                        'id': 'e1',
                        'kind': 'error',
                        'text': "You've hit your session limit · resets 3am",
                      },
                    ],
                ),
              ),
            ListTile(
              title: const Text('Switched model'),
              onTap: () => open(
                FakeRequestsClient()
                  ..items = []
                  ..extra = {
                    'model': 'opus',
                    'effort': 'high',
                    'resolved_model': 'claude-opus-4-8',
                    'model_switch': {
                      'from': 'claude-opus-5-6',
                      'to': 'claude-opus-4-8',
                      'why':
                          'A safety check flagged a message. The chat stays on '
                          'this model until you pick another.',
                    },
                    'models': [
                      for (final (id, name) in [
                        ('default', 'Default (recommended)'),
                        ('opus', 'Opus 5.6'),
                        ('sonnet', 'Sonnet 5.6'),
                        ('fable', 'Fable 5.2'),
                        ('haiku', 'Haiku 5.5'),
                        ('claude-opus-4-8', 'Opus 4.8'),
                      ])
                        {
                          'id': id,
                          'name': name,
                          'description': 'For complex work and everyday tasks',
                          'efforts': ['low', 'medium', 'high', 'xhigh', 'max'],
                        },
                    ],
                  },
              ),
            ),
            ListTile(
              title: const Text('Several choices'),
              onTap: () =>
                  open(FakeRequestsClient()..items = [fakeAsk(multi: true)]),
            ),
            ListTile(
              title: const Text('Profiles'),
              onTap: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => AccountsScreen(
                    client: FakeRequestsClient(),
                    host: null,
                    hostName: 'laptop',
                  ),
                ),
              ),
            ),
            ListTile(
              title: const Text('Requests'),
              onTap: () => open(
                FakeRequestsClient()
                  ..extra = {'requests': fakeRequestCounts}
                  ..items = [
                    {'id': 'u1', 'kind': 'user', 'text': 'Fix all of these.'},
                    {'id': 't1', 'kind': 'text', 'text': 'On it.'},
                  ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}
