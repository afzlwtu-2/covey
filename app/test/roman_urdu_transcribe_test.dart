// Tests Roman Urdu voice messages: the chat client tries the chat's device, then this one, for a device with a Gemini key; a recording becomes a final result (or a clear error) and its file is removed; Live mode shows "Writing it down…" meanwhile.
import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:covey/features/chat/chat_client.dart';
import 'package:covey/features/chat/live_voice.dart';
import 'package:covey/features/read_aloud.dart';
import 'package:flutter_test/flutter_test.dart';

class _Ears implements LiveEars {
  final ctl = StreamController<dynamic>.broadcast();
  @override
  Stream<dynamic> get events => ctl.stream;
  @override
  Future<Map<String, dynamic>> start(
    String language, {
    required bool romanUrdu,
  }) async => {'ok': true};
  @override
  Future<void> stop({bool cancel = true}) async {}
}

void main() {
  test('transcribe falls back from the chat device to this one', () async {
    final dir = await Directory.systemTemp.createTemp('covey-stt');
    addTearDown(() => dir.delete(recursive: true));
    final path = '${dir.path}/chat.sock';
    final server = await HttpServer.bind(
      InternetAddress(path, type: InternetAddressType.unix),
      0,
    );
    addTearDown(() => server.close(force: true));
    final seen = <String>[];
    server.listen((req) async {
      seen.add(req.uri.path);
      final body = jsonDecode(await utf8.decodeStream(req)) as Map;
      req.response.headers.contentType = ContentType.json;
      if (req.uri.path.startsWith('/peer/laptop/')) {
        req.response.statusCode = 404;
        req.response.write(
          jsonEncode({'code': 'no_transcribe_key', 'message': 'no key'}),
        );
      } else {
        expect(base64Decode('${body['audio']}'), [1, 2, 3]);
        expect(body['language'], 'roman');
        req.response.write(jsonEncode({'text': 'tests chala ke batao'}));
      }
      await req.response.close();
    });
    final client = ChatClient(path);
    addTearDown(client.close);
    final text = await client.transcribe(
      'laptop',
      Uint8List.fromList([1, 2, 3]),
    );
    expect(text, 'tests chala ke batao');
    expect(seen, [
      '/peer/laptop/v1/chat/transcribe',
      '/v1/chat/transcribe',
    ]);
  });

  test('a recording becomes a final result and its file is removed', () async {
    final dir = await Directory.systemTemp.createTemp('covey-rec');
    addTearDown(() => dir.delete(recursive: true));
    final f = File('${dir.path}/m.aac')..writeAsBytesSync([9, 9]);
    final ok = await AndroidEars.transcribed(
      {'type': 'recorded', 'path': f.path, 'mime': 'audio/aac'},
      (audio, mime, language) async {
        expect(audio, [9, 9]);
        expect(mime, 'audio/aac');
        expect(language, 'roman');
        return ' theek hai \n';
      },
    );
    expect(ok, {'type': 'final', 'text': 'theek hai'});
    await Future<void>.delayed(const Duration(milliseconds: 50));
    expect(f.existsSync(), isFalse);

    final g = File('${dir.path}/n.aac')..writeAsBytesSync([1]);
    final bad = await AndroidEars.transcribed(
      {'type': 'recorded', 'path': g.path},
      (a, m, l) async => throw ChatError('no_transcribe_key', 'Needs a key.'),
    );
    expect(bad['type'], 'error');
    expect(bad['message'], 'Needs a key.');
  });

  test('Live shows writing it down, then sends the text', () async {
    final client = ChatClient('/nonexistent/covey-stt.sock');
    addTearDown(client.close);
    final thread = ChatThread(client, null, 'c1')..loaded = true;
    ReadAloud.instance.debugSpeak = (_, _) {};
    ReadAloud.instance.debugBusy = () => false;
    addTearDown(() {
      ReadAloud.instance.debugSpeak = null;
      ReadAloud.instance.debugBusy = null;
    });
    final ears = _Ears();
    final sent = <String>[];
    final live = LiveVoice(
      thread: thread,
      ears: ears,
      language: 'ur-PK-x-roman',
      send: (t) async {
        sent.add(t);
        return true;
      },
      answer: (_) async {},
    );
    addTearDown(live.dispose);
    await live.begin();
    ears.ctl.add({'type': 'processing'});
    await Future<void>.delayed(Duration.zero);
    expect(live.transcribing, isTrue);
    ears.ctl.add({'type': 'final', 'text': 'commit kar do'});
    for (var i = 0; i < 50 && sent.isEmpty; i++) {
      await Future<void>.delayed(const Duration(milliseconds: 10));
    }
    expect(sent, ['commit kar do']);
    expect(live.transcribing, isFalse);
  });
}
