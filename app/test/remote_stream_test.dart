import 'dart:convert';
import 'dart:io';

import 'package:covey/features/remote_stream.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

Map<String, dynamic> _status({
  int size = 100 << 20,
  int cached = 6 << 20,
  int fetched = 6 << 20,
  List<List<int>> ranges = const [],
  Map<String, dynamic> keep = const {'state': 'idle'},
}) => {
  'root': 'media',
  'path': 'Videos/clip.mp4',
  'name': 'clip.mp4',
  'size': size,
  'cached': cached,
  'fetched': fetched,
  'ranges': ranges,
  'keep': keep,
};

class _FakeControl implements StreamControl {
  final calls = <String>[];
  final statuses = <Map<String, dynamic>>[];
  Map<String, dynamic> last = _status();

  @override
  String fileUrl(String root, String path, String name) =>
      'http://127.0.0.1:1/tok/f/$name?root=$root&path=$path';

  @override
  String controlUrl(String op, String root, String path) =>
      'http://127.0.0.1:1/tok/$op?root=$root&path=$path';

  @override
  Future<StreamStatus> status(String root, String path) async {
    calls.add('status $root $path');
    if (statuses.isNotEmpty) last = statuses.removeAt(0);
    return StreamStatus(last);
  }

  @override
  Future<StreamStatus> keep(String root, String path) async {
    calls.add('keep $root $path');
    last = _status(keep: {'state': 'downloading', 'done': 6 << 20});
    return StreamStatus(last);
  }
}

void main() {
  test('the ready line gives a loopback base URL with the token', () {
    expect(
      RemoteStreamServer.parseReady(
        '{"port":40123,"token":"abcdefghijklmnopqrstuvwx","peer":"p"}',
      ),
      'http://127.0.0.1:40123/abcdefghijklmnopqrstuvwx',
    );
    expect(
      () => RemoteStreamServer.parseReady('{"port":1,"token":"short"}'),
      throwsStateError,
    );
    expect(
      () => RemoteStreamServer.parseReady('{"error":"device not found"}'),
      throwsStateError,
    );
  });

  test('status lines describe the buffer and every keep state', () {
    final st = StreamStatus(
      _status(
        ranges: [
          [0, 2 << 20],
          [50 << 20, 56 << 20],
        ],
      ),
    );
    expect(st.bufferLine, 'Buffered 6.0 MiB of 100 MiB · 6.0 MiB received');
    expect(st.ranges, [(0.0, 0.02), (0.5, 0.56)]);
    expect(st.saving, isFalse);
    expect(st.keepLine, isEmpty);
    final saving = StreamStatus(
      _status(keep: {'state': 'downloading', 'done': 25 << 20}),
    );
    expect(saving.saving, isTrue);
    expect(saving.keepLine, startsWith('Saving whole file… 25%'));
    expect(
      StreamStatus(_status(keep: {'state': 'verifying'})).keepLine,
      contains('XXH64'),
    );
    final saved = StreamStatus(
      _status(
        keep: {
          'state': 'saved',
          'path': '/home/u/Downloads/clip.mp4',
          'xxh64': '0123456789abcdef',
        },
      ),
    );
    expect(saved.keptPath, '/home/u/Downloads/clip.mp4');
    expect(saved.keepLine, 'Saved · XXH64 0123456789abcdef matches the source');
    expect(
      StreamStatus(
        _status(keep: {'state': 'failed', 'error': 'XXH64 mismatch'}),
      ).keepLine,
      'Not saved: XXH64 mismatch',
    );
  });

  // The widget binding fakes HttpClient; this test talks to a real loopback server.
  test('the client calls status and keep with escaped paths', () async {
    await HttpOverrides.runWithHttpOverrides(_clientCalls, _RealHttp());
  });

  testWidgets('keep whole file saves while the player keeps playing', (
    tester,
  ) async {
    final control = _FakeControl();
    final launched = <String>[];
    await tester.pumpWidget(
      MaterialApp(
        home: StreamPlayerScreen(
          file: RemoteFile(
            control: control,
            root: 'media',
            path: 'Videos/clip.mp4',
            name: 'clip.mp4',
            device: 'Pixel',
          ),
          launch: (url, title) async => launched.add('$title $url'),
          poll: const Duration(milliseconds: 100),
        ),
      ),
    );
    await tester.pump();
    expect(launched, [
      'clip.mp4 http://127.0.0.1:1/tok/f/clip.mp4?root=media&path=Videos/clip.mp4',
    ]);
    expect(find.textContaining('Streaming from Pixel'), findsOneWidget);
    expect(
      find.text('Buffered 6.0 MiB of 100 MiB · 6.0 MiB received'),
      findsOneWidget,
    );

    control.statuses.addAll([
      _status(
        cached: 60 << 20,
        fetched: 60 << 20,
        keep: {'state': 'downloading', 'done': 60 << 20},
      ),
      _status(
        cached: 100 << 20,
        fetched: 100 << 20,
        keep: {'state': 'verifying', 'done': 100 << 20},
      ),
      _status(
        cached: 100 << 20,
        fetched: 100 << 20,
        keep: {
          'state': 'saved',
          'done': 100 << 20,
          'path': '/home/u/Downloads/clip.mp4',
          'xxh64': '0123456789abcdef',
        },
      ),
    ]);
    await tester.tap(find.byKey(const ValueKey('stream-keep')));
    await tester.pump();
    expect(control.calls, contains('keep media Videos/clip.mp4'));
    expect(find.textContaining('Saving whole file… 6%'), findsOneWidget);
    await tester.pump(const Duration(milliseconds: 100));
    await tester.pump();
    expect(find.textContaining('Saving whole file… 60%'), findsOneWidget);
    expect(
      tester
          .widget<OutlinedButton>(
            find.ancestor(
              of: find.text('Keep whole file'),
              matching: find.byWidgetPredicate((w) => w is OutlinedButton),
            ),
          )
          .onPressed,
      isNull,
      reason: 'a second save cannot start while one runs',
    );
    await tester.pump(const Duration(milliseconds: 100));
    await tester.pump();
    expect(find.text('Checking XXH64 against the source…'), findsOneWidget);
    await tester.pump(const Duration(milliseconds: 100));
    await tester.pump();
    expect(
      find.text('Saved · XXH64 0123456789abcdef matches the source'),
      findsOneWidget,
    );
    expect(find.text('/home/u/Downloads/clip.mp4'), findsOneWidget);
    expect(find.text('Show in folder'), findsOneWidget);
    expect(find.text('Keep whole file'), findsNothing);
    // The player was launched once; saving never restarted it.
    expect(launched, hasLength(1));
    await tester.pumpWidget(const SizedBox());
  });
}

class _RealHttp extends HttpOverrides {}

Future<void> _clientCalls() async {
  final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
  final seen = <String>[];
  server.listen((req) async {
    seen.add('${req.method} ${req.uri.path} ${req.uri.queryParameters}');
    final denied = req.uri.queryParameters['root'] == 'secret';
    req.response.statusCode = denied
        ? 403
        : req.method == 'POST'
        ? 202
        : 200;
    req.response.write(
      jsonEncode(
        denied
            ? {'error': 'remote 403: root_not_authorized'}
            : _status(
                keep: {'state': req.method == 'POST' ? 'downloading' : 'idle'},
              ),
      ),
    );
    await req.response.close();
  });
  final base = 'http://127.0.0.1:${server.port}/tokentokentokentoken';
  final client = RemoteStreamServer(base);
  expect(
    client.fileUrl('media', 'My Videos/a b#1.mp4', 'a b#1.mp4'),
    '$base/f/a%20b%231.mp4?root=media&path=My+Videos%2Fa+b%231.mp4',
  );
  expect((await client.status('media', 'x/y.mp4')).keepState, 'idle');
  expect((await client.keep('media', 'x/y.mp4')).keepState, 'downloading');
  await expectLater(
    client.status('secret', 'a.mp4'),
    throwsA(
      isA<StateError>().having(
        (e) => e.message,
        'message',
        contains('root_not_authorized'),
      ),
    ),
  );
  expect(seen, [
    'GET /tokentokentokentoken/status {root: media, path: x/y.mp4}',
    'POST /tokentokentokentoken/keep {root: media, path: x/y.mp4}',
    'GET /tokentokentokentoken/status {root: secret, path: a.mp4}',
  ]);
  await server.close(force: true);
}
