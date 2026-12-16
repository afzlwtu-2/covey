/// The kind a paired device reports (a Server Agent: a full Covey agent without a UI that may also relay) and the label and icon Covey shows for it.
library;

import 'package:material_ui/material_ui.dart';

/// `kind` in a device's capabilities, `peers` entry or `peer-status` reading for a Server Agent
/// (Go `protocol.DeviceKindServer`).
const serverAgentKind = 'server';

const serverAgentLabel = 'Server Agent';

const IconData serverAgentIcon = Icons.dns_outlined;

/// Whether [peer] (a `peers` entry) or its latest [reading] (`peer-status`) is a Server Agent.
/// The reading wins when it carries the device's own answer, so a device that stops being a
/// Server Agent loses the label as soon as it is read again.
bool isServerAgent(Map? peer, {Map? reading}) {
  final caps = reading?['capabilities'];
  if (caps is Map) return caps['kind'] == serverAgentKind;
  final kind = reading?['kind'] ?? peer?['kind'];
  return kind == serverAgentKind;
}
