/// The seats a device can own from the seat Hub: the Hub's accounts this device does not hold yet (tagged so the Agents tab and New chat list them next to its own; one an open chat on its owner uses stays there), how old a Hub reading is, and the plain-words reason the Hub did not answer.
library;

import 'agent_tiles.dart' show AgentTarget;
import 'chat_client.dart';
import 'folder_chat_tile.dart' show formatLastWorkedAgo;
import 'hub_card.dart' show SeatHub;

/// The seat Hub as a device sees it: its ID and name.
typedef HubRef = ({String id, String name});

/// The Hub this device borrows from, or null when this device owns the seats or there is none.
HubRef? hubRefOf(SeatHub hub) {
  final id = hub.shownHost;
  return id == null ? null : (id: id, name: hub.shownName);
}

/// The Hub as this device last read it, kept for the life of the app so a screen that opens
/// again shows it at once while it reads again.
class HubSeatsCache {
  HubSeatsCache._();

  static HubRef? ref;
  static List<Map> accounts = const [];
  static DateTime? readAt;

  static void put(HubRef hub, List<Map> list) {
    ref = hub;
    accounts = list;
    readAt = DateTime.now();
  }

  /// The last reading of [hub], or empty.
  static List<Map> of(HubRef hub) => ref?.id == hub.id ? accounts : const [];

  static void clear() {
    ref = null;
    accounts = const [];
    readAt = null;
  }
}

/// How a seat is named to the Hub when borrowing it (the default sign-in has no name).
String hubSeatName(Map seat) {
  final a = '${seat['account'] ?? ''}';
  return a.isEmpty ? '~default' : a;
}

/// The accounts of [hubAccounts] (the Hub's own reading) this device can borrow: every
/// signed-in seat that is not already held here, as copies tagged `hub_seat`, `hub_id` and
/// `hub_name`. A seat this device borrowed from the Hub is already in [local] and is left out.
/// With [signedOut] the Hub's signed-out seats are listed too, so they can be deleted.
List<Map<String, dynamic>> hubOnlySeats({
  required Iterable hubAccounts,
  required Iterable<Map> local,
  required HubRef hub,
  bool signedOut = false,
}) {
  final held = local.where(
    (a) => const {'pending', 'borrowed', 'returning'}.contains(a['hold_state']),
  );
  final heldNames = {
    for (final a in held)
      if (a['peer'] == hub.id) '${a['provider']}/${a['source_account'] ?? ''}',
  };
  final heldIDs = {
    for (final a in held)
      if (a['seat_id'] != null) a['seat_id'],
  };
  return [
    for (final a in hubAccounts)
      if (a is Map &&
          (a['signed_out'] != true || signedOut && !isEmptySignin(a)) &&
          a['seatless'] != true &&
          !const [
            'moving',
            'pending',
            'borrowed',
            'returning',
          ].contains('${a['hold_state'] ?? ''}') &&
          !heldNames.contains('${a['provider']}/${hubSeatName(a)}') &&
          !heldIDs.contains(a['seat_id']))
        {
          for (final e in a.entries) '${e.key}': e.value,
          'hub_seat': true,
          'hub_id': hub.id,
          'hub_name': hub.name,
        },
  ];
}

/// Whether [a] is a device's default slot that holds no sign-in at all (not one whose sign-in
/// expired): it is no profile, so lists leave it out and Add profile signs one in. Agents older
/// than 0.2.73 send no `empty`; their wording for that slot is matched instead.
bool isEmptySignin(Map a) {
  if ('${a['account'] ?? ''}'.isNotEmpty || a['signed_out'] != true) {
    return false;
  }
  if (a['empty'] == true) return true;
  final q = a['quota'];
  return q is Map && '${q['error'] ?? ''}'.startsWith('not signed in to ');
}

/// Whether another device owns this Hub seat now.
bool hubSeatTaken(Map seat) =>
    '${seat['lent_to'] ?? ''}'.isNotEmpty || '${seat['hold_state']}' == 'lent';

/// Whether this device can take ownership of a Hub seat: the Hub moves seats between owners,
/// and a seat an open chat on its owner uses stays there (`in_chat`).
bool hubSeatOwnable(Map seat) =>
    seat['hub_seat'] == true &&
    seat['lendable'] == true &&
    seat['assignable'] == true &&
    seat['in_chat'] != true &&
    seat['signed_out'] != true &&
    (seat['quota'] is! Map || (seat['quota'] as Map)['signin'] != true);

/// "Read 12m ago by probook" for a limits reading the Hub serves (a borrower read it and
/// reported it), "No reading yet" when none came, null for a live reading with nothing to say.
String? quotaReadLine(Map? quota, DateTime now, {bool always = false}) {
  if (quota == null) return always ? 'No reading yet' : null;
  final updated = (quota['updated'] as num?)?.toInt() ?? 0;
  final by = '${quota['reported_by_name'] ?? ''}';
  final stale = quota['stale'] == true;
  if (updated <= 0) {
    return stale || always ? 'No reading yet' : null;
  }
  if (!stale && !always && by.isEmpty) return null;
  final age = formatLastWorkedAgo(updated * 1000, now);
  return 'Read ${age == 'just now' ? 'just now' : age}${by.isEmpty ? '' : ' by $by'}';
}

/// A Hub seat as a New chat target: ownership is claimed automatically when the chat starts
/// (if idle or its current owner is offline). [account] is a stand-in until then.
AgentTarget hubSeatTarget(Map seat, {required String name}) => {
  'provider': '${seat['provider']}',
  'account': 'hub:${hubSeatName(seat)}',
  'name': name,
  if ('${seat['seat_account'] ?? ''}'.isNotEmpty)
    'seat_account': '${seat['seat_account']}',
  if ('${seat['group'] ?? ''}'.isNotEmpty) 'group': '${seat['group']}',
  if (seat['assignable'] != true) 'borrowed_from': '${seat['hub_name']}',
  if (seat['assignable'] == true) 'assignable': true,
  if (seat['assignable'] == true && '${seat['lent_to'] ?? ''}'.isNotEmpty)
    'owner_name': '${seat['lent_to']}',
  if (hubSeatTaken(seat) && seat['assignable'] != true)
    'lent_to': '${seat['lent_to']}'.isEmpty
        ? 'another device'
        : '${seat['lent_to']}',
  'hub_seat': true,
  'hub_id': '${seat['hub_id']}',
  'hub_name': '${seat['hub_name']}',
  'hub_account': hubSeatName(seat),
};

/// The limits row of a Hub seat shaped as `GET /quota` rows are, under its stand-in account.
Map<String, dynamic>? hubSeatQuota(Map seat, AgentTarget target) {
  final q = seat['quota'];
  if (q is! Map) return null;
  return {
    for (final e in q.entries)
      if (seat['assignable'] != true ||
          !const {'lent_to', 'hold_state'}.contains(e.key))
        '${e.key}': e.value,
    'provider': target['provider'],
    'account': target['account'],
    'name': target['name'],
    if ('${target['group'] ?? ''}'.isNotEmpty) 'group': target['group'],
  };
}

/// Why the Hub's seats could not be read, in plain words: no codes or device IDs.
String hubReadErrorText(String hubName, Object error) {
  final code = error is ChatError ? error.code : '';
  return switch (code) {
    'ssh_approval_required' =>
      '$hubName does not share its seats with this device yet. On $hubName, open Devices, '
          'select this device and turn on Terminal and commands.',
    'chat_unavailable' || 'not_found' || 'too_old' =>
      'Covey on $hubName is too old to share seats. Update Covey there.',
    _ =>
      '$hubName did not answer. Showing its seats as last read; trying again.',
  };
}
