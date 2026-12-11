// Tests the agent chat's browser feedback (address, element, console problems since the last send, screenshot path) and Covey keys typing into a page field through a key sink.
import 'package:covey/features/chat/chat_thread.dart';
import 'package:covey/features/covey_keyboard.dart';
import 'package:covey/features/terminal_browser.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';

class _Sink implements CoveyKeySink {
  final log = <String>[];
  @override
  void text(String text) => log.add('text:$text');
  @override
  void key(String key) => log.add('key:$key');
  @override
  void dismissed() => log.add('dismissed');
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();
  const channel = MethodChannel('dev.covey/terminal_browser');

  test(
    'browser feedback carries the page, element, problems and screenshot',
    () async {
      final calls = <MethodCall>[];
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(channel, (call) async {
            calls.add(call);
            switch (call.method) {
              case 'console':
                return [
                  {'level': 'log', 'text': 'ready', 'source': '', 'line': 1},
                  {
                    'level': 'error',
                    'text': 'Uncaught TypeError: x is undefined',
                    'source': 'http://localhost:5173/src/app.js?t=1',
                    'line': 12,
                  },
                  {
                    'level': 'warning',
                    'text': 'slow\nrender',
                    'source': '',
                    'line': 0,
                  },
                ];
              case 'screenshot':
                return '/data/data/com.termux/cache/browser-shots/page-1Z.png';
            }
            return null;
          });
      addTearDown(
        () => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
            .setMockMethodCallHandler(channel, null),
      );
      final browser = TerminalBrowserController()
        ..url = 'http://localhost:5173/login'
        ..title = 'Login';
      addTearDown(browser.dispose);

      final text = await browserFeedback(
        browser,
        element: {
          'selector': 'form > button.primary',
          'text': 'Sign in',
          'html': '<button class="primary">Sign in</button>',
        },
      );
      expect(
        text,
        contains('Browser page: Login · http://localhost:5173/login'),
      );
      expect(text, contains('Element: `form > button.primary` ("Sign in")'));
      expect(
        text,
        contains('```html\n<button class="primary">Sign in</button>\n```'),
      );
      expect(text, contains('Console (2 since the last send):'));
      expect(
        text,
        contains('- error: Uncaught TypeError: x is undefined (app.js:12)'),
      );
      expect(text, contains('- warning: slow render'));
      expect(text, isNot(contains('ready')));
      expect(
        text,
        contains(
          'Screenshot: /data/data/com.termux/cache/browser-shots/page-1Z.png',
        ),
      );
      expect(calls.firstWhere((c) => c.method == 'console').arguments, {
        'clear': true,
      });

      // A chat on another device gets no screenshot path (the file would be on this phone).
      calls.clear();
      final remote = await browserFeedback(browser, screenshot: false);
      expect(remote, isNot(contains('Screenshot')));
      expect(calls.where((c) => c.method == 'screenshot'), isEmpty);
    },
  );

  test(
    'a page pick completes with the tapped element and cancel ends it',
    () async {
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(channel, (call) async => null);
      addTearDown(
        () => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
            .setMockMethodCallHandler(channel, null),
      );
      final browser = TerminalBrowserController();
      addTearDown(browser.dispose);
      final picked = browser.pick();
      await Future<void>.delayed(Duration.zero);
      expect(browser.picking, isTrue);
      await TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .handlePlatformMessage(
            channel.name,
            const StandardMethodCodec().encodeMethodCall(
              const MethodCall('picked', '{"selector":"#go","tag":"a"}'),
            ),
            (_) {},
          );
      expect(await picked, {'selector': '#go', 'tag': 'a'});
      expect(browser.picking, isFalse);

      final cancelled = browser.pick();
      browser.cancelPick();
      expect(await cancelled, isNull);
    },
  );

  test(
    'Covey keys go to a sink while one is set, and a text box takes them back',
    () {
      final service = CoveyKeyboardService.instance;
      final sink = _Sink();
      service.useSink(sink);
      service.insert('hi');
      service.erase();
      service.erase(forward: true);
      service.moveCaret(-1);
      service.moveLine('down');
      service.enter();
      service.copy(cut: true);
      service.selectAll();
      expect(sink.log, [
        'text:hi',
        'key:backspace',
        'key:delete',
        'key:left',
        'key:down',
        'key:enter',
        'key:ctrl-x',
        'key:ctrl-a',
      ]);
      service.hide();
      expect(sink.log.last, 'dismissed');
      expect(service.sink, isNull);
    },
  );
}
