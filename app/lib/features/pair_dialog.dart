import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mobile_scanner/mobile_scanner.dart';
import 'package:qr_flutter/qr_flutter.dart';

import '../core/bridge.dart';
import '../core/ui_helpers.dart' show EnterSubmitField, plainError;
import 'tailnet_device_picker.dart';

class PairInvitationDetails {
  const PairInvitationDetails({
    required this.fingerprint,
    required this.expires,
    this.name,
    this.tailnetEndpoint,
    this.hasRelay = false,
  });

  final String fingerprint;
  final DateTime expires;
  final String? name;
  final String? tailnetEndpoint;

  /// The invitation carries a limited relay pass, so it can pair over Covey relay.
  final bool hasRelay;
}

PairInvitationDetails? decodePairInvitation(String text) {
  text = text.trim();
  if (utf8.encode(text).length > 4096) return null;
  try {
    if (text.startsWith('db1-')) {
      return _decodeCompactInvitation(text.substring(4));
    }
    final value = jsonDecode(text);
    if (value is! Map<String, dynamic> ||
        value['version'] != 1 ||
        value['name'] is! String ||
        (value['name'] as String).trim().isEmpty ||
        value['id'] is! String ||
        !RegExp(r'^[a-f0-9]{64}$').hasMatch(value['id'] as String) ||
        value['token'] is! String ||
        !RegExp(r'^[A-Za-z0-9_-]{43}$').hasMatch(value['token'] as String) ||
        value['expires'] is! String) {
      return null;
    }
    final expires = DateTime.tryParse(value['expires'] as String);
    if (expires == null) return null;
    return PairInvitationDetails(
      fingerprint: value['id'] as String,
      expires: expires,
      name: value['name'] as String,
      tailnetEndpoint: switch (value['tailnet_endpoint']) {
        final String endpoint => endpoint,
        _ => null,
      },
      hasRelay: value['relay'] is Map,
    );
  } on FormatException {
    return null;
  }
}

PairInvitationDetails? _decodeCompactInvitation(String encoded) {
  if (encoded.length > 104) return null;
  final payload = base64Url.decode(base64Url.normalize(encoded));
  if (base64Url.encode(payload).split('=').first != encoded) return null;
  const coreBytes = 68; // 32-byte fingerprint, 32-byte secret, 4-byte expiry.
  final footerLength = payload.length - coreBytes;
  if (!const {0, 4, 6, 10}.contains(footerLength)) return null;

  final data = ByteData.sublistView(payload);
  final seconds = data.getUint32(64);
  if (seconds == 0) return null;
  final hasLan = footerLength >= 6;
  if (hasLan) {
    final a = payload[coreBytes];
    final b = payload[coreBytes + 1];
    final privateLan =
        a == 10 || (a == 172 && b >= 16 && b <= 31) || (a == 192 && b == 168);
    if (!privateLan || data.getUint16(coreBytes + 4) == 0) return null;
  }
  final tailnetOffset = coreBytes + (hasLan ? 6 : 0);
  String? tailnetEndpoint;
  if (payload.length == tailnetOffset + 4) {
    final ip = payload.sublist(tailnetOffset);
    if (ip.first != 100 || ip[1] < 64 || ip[1] > 127) return null;
    tailnetEndpoint = '${ip.join('.')}:8731';
  }
  return PairInvitationDetails(
    fingerprint: payload
        .take(32)
        .map((byte) => byte.toRadixString(16).padLeft(2, '0'))
        .join(),
    expires: DateTime.fromMillisecondsSinceEpoch(seconds * 1000, isUtc: true),
    tailnetEndpoint: tailnetEndpoint,
  );
}

/// One invitation as shown to the other device: the text behind the QR and this device's id.
class SharedInvitation {
  const SharedInvitation({required this.text, required this.fingerprint});
  final String text, fingerprint;
}

class SharePairInvitationDialog extends StatefulWidget {
  const SharePairInvitationDialog({
    super.key,
    required this.invitation,
    required this.fingerprint,
    this.relayInvitation,
  });

  final String invitation;
  final String fingerprint;

  /// Creates an invitation that also carries a limited relay pass, when this device owns a
  /// relay setup. Null hides the switch.
  final Future<SharedInvitation> Function()? relayInvitation;

  @override
  State<SharePairInvitationDialog> createState() =>
      _SharePairInvitationDialogState();
}

class _SharePairInvitationDialogState extends State<SharePairInvitationDialog> {
  late String invitation = widget.invitation;
  late String fingerprint = widget.fingerprint;
  bool viaRelay = false, busy = false;
  String? error;

  Future<void> _setRelay(bool on) async {
    if (!on) {
      setState(() {
        viaRelay = false;
        invitation = widget.invitation;
        error = null;
      });
      return;
    }
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final next = await widget.relayInvitation!();
      if (!mounted) return;
      setState(() {
        viaRelay = true;
        invitation = next.text;
        fingerprint = next.fingerprint;
      });
    } catch (e) {
      if (mounted) setState(() => error = 'No relay pass: ${plainError(e)}');
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('Invite another device'),
    content: SizedBox(
      width: 360,
      child: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            const Text(
              'On the other device, open Add Device → Scan or enter invitation and scan this QR or paste the code. The invitation pairs the devices right away and expires in five minutes.',
            ),
            const SizedBox(height: 12),
            Center(
              child: ConstrainedBox(
                constraints: const BoxConstraints(maxWidth: 252),
                child: QrImageView(
                  key: const ValueKey('pair-invitation-qr'),
                  data: invitation,
                  backgroundColor: Colors.white,
                  semanticsLabel: 'Covey pairing QR code',
                ),
              ),
            ),
            if (widget.relayInvitation != null) ...[
              const SizedBox(height: 4),
              SwitchListTile(
                key: const ValueKey('pair-invitation-relay'),
                contentPadding: EdgeInsets.zero,
                title: const Text('Allow pairing over a relay'),
                subtitle: Text(
                  error ??
                      (viaRelay
                          ? 'The new device gets limited relay access, so it can pair even when no direct connection works. The QR is denser.'
                          : 'Give the new device limited relay access so it can pair even when no direct connection works.'),
                ),
                value: viaRelay,
                onChanged: busy ? null : _setRelay,
              ),
            ],
            const SizedBox(height: 12),
            const Text('This device’s fingerprint'),
            SelectableText(fingerprint, textAlign: TextAlign.center),
          ],
        ),
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Clipboard.setData(ClipboardData(text: invitation)),
        child: const Text('Copy code'),
      ),
      FilledButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Done'),
      ),
    ],
  );
}

class PairInvitationResult {
  const PairInvitationResult(
    this.invite, {
    this.tailnetEndpoint,
    this.relay = false,
  });
  final String invite;
  final String? tailnetEndpoint;

  /// Send the pairing request through the relay named in the invitation.
  final bool relay;
}

/// The controller belongs to the route. Disposing it when showDialog's result
/// completes is too early: the outgoing route still animates and reads it.
class PairInvitationDialog extends StatefulWidget {
  const PairInvitationDialog({
    super.key,
    required this.core,
    this.peerName,
    this.agent = false,
    this.directAllowed = true,
    this.tailnetAllowed = true,
    this.relayAllowed = true,
  });
  final CoreBridge core;
  final String? peerName;
  final bool agent, directAllowed, tailnetAllowed, relayAllowed;
  @override
  State<PairInvitationDialog> createState() => _PairInvitationDialogState();
}

class _PairInvitationDialogState extends State<PairInvitationDialog> {
  final controller = TextEditingController();
  final endpoint = TextEditingController();

  /// `direct`, `tailnet` or `relay`. Covey relay uses the invitation's relay pass, so only
  /// an invitation that carries one can use it.
  late String via = widget.directAllowed
      ? 'direct'
      : widget.tailnetAllowed
      ? 'tailnet'
      : widget.relayAllowed
      ? 'relay'
      : '';
  bool get _anyRoute =>
      widget.directAllowed || widget.tailnetAllowed || widget.relayAllowed;
  bool get useTailnet => via == 'tailnet';
  String? error;

  void _review(String invitation) {
    final decoded = decodePairInvitation(invitation);
    // Said here, beside the code, rather than in a notice after the dialog closes.
    if (decoded == null) {
      setState(
        () => error = invitation.trim().isEmpty
            ? 'Paste the invitation code or scan its QR.'
            : 'This is not a Covey invitation code. Copy it again from the other device.',
      );
      return;
    }
    if (!DateTime.now().isBefore(decoded.expires)) {
      setState(
        () => error =
            'This invitation expired. Create a fresh one on the other device.',
      );
      return;
    }
    if (via == 'relay' && !decoded.hasRelay) {
      setState(
        () => error = 'This invitation has no relay pass. On the inviting device turn on Allow pairing over a relay, or pick Direct or Tailscale.',
      );
      return;
    }
    final hint = decoded.tailnetEndpoint;
    final advertised = hint != null && hint.endsWith(':8731')
        ? hint.substring(0, hint.length - ':8731'.length)
        : '';
    final entered = endpoint.text.trim();
    final address = InternetAddress.tryParse(
      entered.isEmpty ? advertised : entered,
    );
    if (useTailnet &&
        (address == null ||
            address.type != InternetAddressType.IPv4 ||
            address.rawAddress[0] != 100 ||
            address.rawAddress[1] < 64 ||
            address.rawAddress[1] > 127)) {
      setState(() => error = 'Enter the receiver’s Tailscale IPv4 address.');
      return;
    }
    FocusScope.of(context).unfocus();
    Navigator.pop(
      context,
      PairInvitationResult(
        invitation,
        tailnetEndpoint: useTailnet ? '${address!.address}:8731' : null,
        relay: via == 'relay',
      ),
    );
  }

  Future<void> _scan() async {
    FocusScope.of(context).unfocus();
    final value = await Navigator.of(context).push<String>(
      MaterialPageRoute(builder: (_) => const _ScanPairInvitation()),
    );
    if (mounted && value != null) _review(value);
  }

  @override
  void dispose() {
    controller.dispose();
    endpoint.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: Text(widget.agent ? 'Add running agent' : 'Pair with a device'),
      content: SizedBox(
        width: 440,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(
                widget.peerName == null
                    ? 'Create an invitation on your other device, then scan its QR or paste its code.'
                    : 'Create an invitation on ${widget.peerName}, then scan its QR or paste its code.',
              ),
              const SizedBox(height: 12),
              if (_anyRoute)
                DropdownButtonFormField<String>(
                  key: const ValueKey('invitation-transport'),
                  initialValue: via,
                  decoration: const InputDecoration(labelText: 'Connect via'),
                  items: [
                    if (widget.directAllowed)
                      const DropdownMenuItem(
                        value: 'direct',
                        child: Text('Direct'),
                      ),
                    if (widget.tailnetAllowed)
                      const DropdownMenuItem(
                        value: 'tailnet',
                        child: Text('Tailscale'),
                      ),
                    if (widget.relayAllowed)
                      const DropdownMenuItem(
                        value: 'relay',
                        child: Text('Covey relay'),
                      ),
                  ],
                  onChanged: (value) => setState(() {
                    via = value ?? via;
                    error = null;
                  }),
                )
              else
                const Text(
                  'Direct, Tailscale and Covey relay are all turned off in Networks.',
                ),
              if (via == 'direct' && widget.relayAllowed)
                const Padding(
                  padding: EdgeInsets.only(top: 6),
                  child: Text(
                    'Falls back to Covey relay when the invitation carries a relay pass and no direct route works.',
                    style: TextStyle(fontSize: 12),
                  ),
                ),
              if (via == 'relay')
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Text(
                    error ?? 'Needs an invitation created with Allow pairing over a relay on the inviting device.',
                    style: TextStyle(
                      fontSize: 12,
                      color: error == null
                          ? null
                          : Theme.of(context).colorScheme.error,
                    ),
                  ),
                ),
              if (useTailnet) ...[
                TailnetDevicePicker(
                  core: widget.core,
                  onSelected: (ip) => endpoint.text = ip,
                ),
                TextField(
                  controller: endpoint,
                  keyboardType: TextInputType.url,
                  decoration: InputDecoration(
                    labelText: 'Tailscale IPv4 address',
                    helperText: 'Optional when included in the invitation',
                    errorText: error,
                  ),
                ),
              ],
              const SizedBox(height: 12),
              if (Platform.isAndroid) ...[
                OutlinedButton.icon(
                  onPressed: _anyRoute ? _scan : null,
                  icon: const Icon(Icons.qr_code_scanner),
                  label: const Text('Scan QR code'),
                ),
                const SizedBox(height: 12),
              ],
              EnterSubmitField(
                controller: controller,
                onSubmit: () {
                  if (_anyRoute) _review(controller.text);
                },
                builder: (context, focusNode) => TextField(
                  controller: controller,
                  focusNode: focusNode,
                  maxLines: 5,
                  textInputAction: TextInputAction.newline,
                  autocorrect: false,
                  enableSuggestions: false,
                  decoration: const InputDecoration(
                    labelText: 'Invitation code',
                    border: OutlineInputBorder(),
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('Cancel'),
        ),
        FilledButton(
          onPressed: _anyRoute ? () => _review(controller.text) : null,
          child: const Text('Review'),
        ),
      ],
    );
  }
}

class _ScanPairInvitation extends StatefulWidget {
  const _ScanPairInvitation();

  @override
  State<_ScanPairInvitation> createState() => _ScanPairInvitationState();
}

class _ScanPairInvitationState extends State<_ScanPairInvitation> {
  bool _completed = false;
  bool _invalidCode = false;

  void _detect(BarcodeCapture capture) {
    if (!mounted || _completed) return;
    for (final barcode in capture.barcodes) {
      final value = barcode.rawValue;
      if (barcode.format != BarcodeFormat.qrCode || value == null) continue;
      if (decodePairInvitation(value) == null) {
        if (!_invalidCode) setState(() => _invalidCode = true);
        continue;
      }
      _completed = true;
      Navigator.pop(context, value);
      return;
    }
  }

  @override
  Widget build(BuildContext context) => Scaffold(
    appBar: AppBar(title: const Text('Scan pairing QR')),
    body: Column(
      children: [
        Expanded(
          child: MobileScanner(
            onDetect: _detect,
            errorBuilder: (context, error) => const Center(
              child: Padding(
                padding: EdgeInsets.all(24),
                child: Text(
                  'Camera unavailable. Allow camera access or go back and paste the invitation code.',
                  textAlign: TextAlign.center,
                ),
              ),
            ),
          ),
        ),
        SafeArea(
          top: false,
          child: Padding(
            padding: const EdgeInsets.all(16),
            child: Text(
              _invalidCode
                  ? 'That QR is not a Covey invitation.'
                  : 'Point the camera at the invitation on your other device.',
            ),
          ),
        ),
      ],
    ),
  );
}
