// Shows the Agents tab's seats, Delete seat, Export agents and Import agents on a device without an agent or a Hub: flutter run -t tool/seats_preview.dart (canned accounts; deleting removes the row).
import 'package:covey/core/bridge.dart';
import 'package:covey/features/chat/accounts_screen.dart';
import 'package:covey/features/chat/chat_client.dart';
import 'package:material_ui/material_ui.dart';

void main() => runApp(
  MaterialApp(
    theme: ThemeData(colorSchemeSeed: const Color(0xFF3F7D58)),
    darkTheme: ThemeData(
      colorSchemeSeed: const Color(0xFF3F7D58),
      brightness: Brightness.dark,
    ),
    home: Scaffold(
      body: SafeArea(
        child: AccountsScreen(
          client: _SeatsClient(),
          host: null,
          hostName: 'This device',
          embedded: true,
          core: _FilesCore(),
          hub: (id: 'hub', name: 'dubai'),
        ),
      ),
    ),
  ),
);

/// One folder with one export in it, for the pickers.
class _FilesCore extends LocalCore {
  @override
  Future<dynamic> localFiles(
    String operation,
    Map<String, dynamic> arguments,
  ) async => operation == 'roots'
      ? [
          {
            'id': 'phone',
            'name': 'Phone storage',
            'available': true,
            'native_path': '/storage/emulated/0',
          },
        ]
      : {
          'entries': [
            {'name': 'Download', 'path': 'Download', 'kind': 'directory'},
            {
              'name': 'covey-agents-20261231T060000Z.coveyagents',
              'path': 'covey-agents-20261231T060000Z.coveyagents',
              'kind': 'file',
            },
          ],
        };
}

class _SeatsClient extends ChatClient {
  _SeatsClient() : super('/nonexistent');

  final _deleted = <String>{};

  Map<String, dynamic> _seat(
    String provider,
    String account,
    String label,
    String id, {
    int seat = 1,
    int seats = 1,
    Map<String, dynamic> more = const {},
  }) => {
    'provider': provider,
    'account': account,
    'name': label,
    'seat_account': label,
    'seat_id': id,
    'seat': seat,
    'seats': seats,
    'quota': {
      'provider': provider,
      'limits': [
        {'window': '5h', 'used_percent': 30},
        {'window': 'week', 'used_percent': 55},
      ],
    },
    ...more,
  };

  static const _held = {
    'hold_state': 'borrowed',
    'assigned': true,
    'borrowed_from': 'dubai',
    'peer': 'hub',
    'can_terminal': true,
  };

  List<Map<String, dynamic>> get _here => [
    _seat(
      'codex',
      'borrower-1',
      'hrm',
      'h1',
      more: {
        ..._held,
        'source_account': 'hrm',
        'signed_out': true,
        'quota': {'provider': 'codex', 'error': '401 Unauthorized'},
      },
    ),
    _seat(
      'codex',
      'borrower-2',
      'hrm',
      'h2',
      seat: 2,
      seats: 2,
      more: {..._held, 'source_account': 'hrm-2'},
    ),
    _seat('agy', 'gymfi', 'gymfi', 'h3', more: {'covey': true}),
  ];

  static const _free = {'covey': true, 'lendable': true, 'assignable': true};

  List<Map<String, dynamic>> get _onHub => [
    _seat('claude', 'work', 'work', 'h4', seats: 2, more: _free),
    _seat(
      'claude',
      'work-2',
      'work',
      'h5',
      seat: 2,
      seats: 2,
      more: {..._free, 'signed_out': true},
    ),
    _seat(
      'codex',
      'osama',
      'osama',
      'h6',
      more: {..._free, 'lent_to': 'POCO X6 Pro 5G', 'hold_state': 'lent'},
    ),
  ];

  @override
  Future<dynamic> request(
    String method,
    String? host,
    String path, {
    Object? body,
    Map<String, String>? query,
    Duration timeout = const Duration(seconds: 40),
  }) async {
    if (path == '/seats/delete') {
      _deleted.add('${(body as Map)['seat_id']}');
      return {'removed': 1};
    }
    if (path == '/hub/store') return {'exists': true};
    if (path == '/agents/export') {
      return {
        'path': '/storage/emulated/0/covey-agents-20261231T060000Z.coveyagents',
        'seats': ['codex/hrm', 'codex/hrm-2', 'agy/gymfi'],
        'skipped': ['claude/work: it is on another device now'],
        'credentials': 95,
      };
    }
    if (path == '/agents/import') {
      if ((body as Map)['passphrase'] == 'wrong') {
        throw ChatError(
          'bad_request',
          'wrong passphrase, or the file is damaged',
        );
      }
      return {
        'seats': ['claude/work', 'agy/gymfi'],
        'skipped': ['codex/hrm: it is here already'],
        'credentials': 0,
        'needs_store': true,
      };
    }
    if (path == '/accounts') {
      return {
        'settings': <String, dynamic>{},
        'accounts': [
          for (final a in host == null ? _here : _onHub)
            if (!_deleted.contains(a['seat_id'])) a,
        ],
      };
    }
    return <String, dynamic>{};
  }
}
