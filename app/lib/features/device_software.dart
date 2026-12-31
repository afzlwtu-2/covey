import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'addons.dart';
import 'public_shares.dart' show appPackage;
import 'ssh_hosts.dart';
import '../core/ui_helpers.dart';

/// This device's app and Go core, read once per launch.
class LocalSoftware {
  static Future<Map<String, dynamic>>? _cached;

  static Future<Map<String, dynamic>> read(CoreBridge core) =>
      _cached ??= _read(core);

  /// Forgets the cached versions (tests).
  @visibleForTesting
  static void reset() => _cached = null;

  static Future<Map<String, dynamic>> _read(CoreBridge core) async {
    final out = <String, dynamic>{};
    try {
      final version = await core.run(['version']) as Map;
      out.addAll(Map<String, dynamic>.from(version['software'] as Map? ?? {}));
    } catch (_) {}
    final package = await appPackage();
    if (package != null) {
      out['app'] = package['version'];
      out['app_code'] = package['version_code'];
      out['package'] = package['complete'] == true;
    }
    return out;
  }
}

/// Compares dotted release numbers such as 1.0.12; null when unknown.
int? compareReleases(String? a, String? b) {
  List<int>? parse(String? v) {
    final m = RegExp(r'^(\d+)\.(\d+)\.(\d+)').firstMatch(v ?? '');
    if (m == null) return null;
    return [for (var i = 1; i <= 3; i++) int.parse(m.group(i)!)];
  }

  final x = parse(a), y = parse(b);
  if (x == null || y == null) return null;
  for (var i = 0; i < 3; i++) {
    if (x[i] != y[i]) return x[i].compareTo(y[i]);
  }
  return 0;
}

/// The release a device runs: the installed app, else its agent binaries.
String? releaseOf(Map? sw) {
  if (sw == null) return null;
  final app = '${sw['app'] ?? ''}';
  if (app.isNotEmpty) return app;
  final core = '${sw['core'] ?? ''}';
  return core.isEmpty || core == 'dev' ? null : core;
}

String describeBinary(Map? sw) {
  if (sw == null) return 'unknown';
  final parts = <String>[
    '${sw['core'] ?? '?'}',
    if ('${sw['revision'] ?? ''}'.isNotEmpty)
      '${sw['revision']}'.substring(0, 7.clamp(0, '${sw['revision']}'.length)),
    if ((sw['built_at'] as num?) case final num ms when ms > 0)
      DateTime.fromMillisecondsSinceEpoch(
        ms.toInt(),
        isUtc: true,
      ).toIso8601String().substring(0, 10),
    if (sw['modified'] == true) 'modified',
    '${sw['os'] ?? '?'}/${sw['arch'] ?? '?'}',
  ];
  return parts.join(' · ');
}

/// Versions of both devices, and the upgrade that fits them:
/// - phone to phone: install the newer APK from the peer, or offer ours;
/// - a Linux peer behind this app: reinstall its agent over a saved SSH
///   login with the binaries bundled in this app.
class DeviceSoftwareCard extends StatefulWidget {
  const DeviceSoftwareCard({
    super.key,
    required this.core,
    required this.peer,
    required this.software,
    required this.routeArgs,
    required this.sshHosts,
  });

  final CoreBridge core;
  final Map peer;
  final Map? software;

  /// Connection arguments for the current route, or null when offline.
  final List<String>? Function({bool bulk}) routeArgs;
  final List<Map> sshHosts;

  @override
  State<DeviceSoftwareCard> createState() => _DeviceSoftwareCardState();
}

class _DeviceSoftwareCardState extends State<DeviceSoftwareCard> {
  Map<String, dynamic>? local;
  bool busy = false;
  String? message;

  @override
  void initState() {
    super.initState();
    LocalSoftware.read(widget.core).then((v) {
      if (mounted) setState(() => local = v);
    });
  }

  String get peerId => '${widget.peer['id']}';
  String get peerName => '${widget.peer['name'] ?? 'the device'}';

  Future<void> act(String label, Future<String?> Function() action) async {
    setState(() {
      busy = true;
      message = label;
    });
    try {
      final done = await action();
      if (mounted) setState(() => message = done);
    } on PlatformException catch (e) {
      if (mounted) setState(() => message = e.message ?? '$e');
    } catch (e) {
      if (mounted) setState(() => message = plainError(e));
    }
    if (mounted) setState(() => busy = false);
  }

  Future<String?> pullAndInstall() async {
    final args = widget.routeArgs(bulk: true);
    if (args == null) return 'Connect to $peerName first.';
    final dir = await LocalCore.channel.invokeMethod<String>('updateCacheDir');
    final pulled =
        await widget.core.run([...args, 'update-pull', peerId, dir!]) as Map;
    if (mounted) {
      setState(
        () => message = 'Verified (XXH64 ${pulled['xxh64']}). Installing…',
      );
    }
    final installed = await LocalCore.channel.invokeMethod<bool>(
      'installPeerApk',
      {'path': pulled['path']},
    );
    unawaited(widget.core.run(['update-offers', 'dismiss', peerId]));
    return installed == true
        ? 'Installed ${pulled['app']}. Restart Covey if it did not restart.'
        : 'Installation ended without changes.';
  }

  Future<String?> offer() async {
    final args = widget.routeArgs();
    if (args == null) return 'Connect to $peerName first.';
    await widget.core.run([
      ...args,
      'update-offer',
      peerId,
      '${local!['app']}',
      '${local!['app_code']}',
    ]);
    return '$peerName will be asked to install ${local!['app']} from this device.';
  }

  /// Runs peer-maintain over this device's current route (direct or relay).
  Future<String?> maintain(Map<String, dynamic> request) async {
    final args = widget.routeArgs();
    if (args == null) return 'Connect to $peerName first.';
    final raw = await widget.core.run(
      [...args, 'peer-maintain', peerId, '-'],
      input: jsonEncode({
        ...request,
        if (Platform.isLinux)
          'app_bundle_dir': File(Platform.resolvedExecutable).parent.path,
      }),
    );
    final reply = Map<String, dynamic>.from(raw as Map);
    final result = Map<String, dynamic>.from(reply['result'] as Map? ?? {});
    if ('${result['app_error'] ?? ''}'.isNotEmpty) {
      return '${result['app_error']}';
    }
    if (result['restarting'] == true) {
      return reply['restarted'] == true
          ? '$peerName now runs ${releaseOf(local) ?? 'this build'}.'
          : 'Installed on $peerName, but its agent did not come back within a minute.';
    }
    if (result['ghost'] == true) {
      return '$peerName now runs only the agent.';
    }
    if (result['app_installed'] == true) {
      return 'Installed the desktop app on $peerName.';
    }
    return result['access_set'] == true
        ? 'This device has full access on $peerName.'
        : 'Done.';
  }

  Future<void> confirmGhost() async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('Ghost mode on $peerName?'),
        content: const Text(
          'Removes the Covey desktop app, its launcher and panel icon there. '
          'The agent keeps running, and this device gets full access, so '
          'nothing needs approving on that screen.',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: const Text('Cancel'),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: const Text('Switch'),
          ),
        ],
      ),
    );
    if (ok == true) {
      await act(
        'Switching $peerName to ghost mode…',
        () => maintain({
          'ghost': true,
          'access': ['all'],
        }),
      );
    }
  }

  Future<void> upgradeOverSsh(Map host) => Navigator.push<void>(
    context,
    MaterialPageRoute(
      builder: (_) => SshHostScreen(
        core: widget.core,
        host: Map<String, dynamic>.from(host),
        startReinstall: true,
      ),
    ),
  );

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final peer = widget.software;
    final mine = local;
    final peerRelease = releaseOf(peer);
    final myRelease = releaseOf(mine);
    final order = compareReleases(myRelease, peerRelease);
    final bothAndroid = peer?['os'] == 'android' && Platform.isAndroid;
    final myCode = (mine?['app_code'] as num?)?.toInt() ?? 0;
    final peerCode = (peer?['app_code'] as num?)?.toInt() ?? 0;
    final online = widget.routeArgs() != null;
    final actions = <Widget>[];
    // Its program sends agents, apps and access changes to a Linux device.
    final setup = hasAddon(widget.core, 'setup');
    String? hint;

    if (peer != null && mine != null) {
      if (bothAndroid && peerCode > myCode && peer['package'] == true) {
        actions.add(
          FilledButton.icon(
            key: const ValueKey('software-update-from-peer'),
            onPressed: busy || !online
                ? null
                : () => act('Downloading from $peerName…', pullAndInstall),
            icon: const Icon(Icons.system_update),
            label: Text('Update this device to ${peer['app']}'),
          ),
        );
      } else if (bothAndroid && myCode > peerCode && peerCode > 0) {
        actions.add(
          FilledButton.tonalIcon(
            key: const ValueKey('software-offer-update'),
            onPressed: busy || !online
                ? null
                : () => act('Sending the offer…', offer),
            icon: const Icon(Icons.upgrade),
            label: Text('Upgrade $peerName to ${mine['app']}'),
          ),
        );
        hint = '$peerName installs it from this phone after its owner agrees.';
      } else if (peer['os'] == 'linux' &&
          (order == 1 || (order == null && peer['core'] == 'dev'))) {
        final hosts = widget.sshHosts
            .where((h) => h['agent_peer_id'] == widget.peer['id'])
            .toList();
        if (!setup) {
          hint =
              '$peerName runs an older release. Update it there, or add “Set up over SSH” in Settings → Add-ons to do it from here.';
        } else if (peer['arch'] != 'amd64') {
          hint =
              'This app bundles agent binaries for x86_64 Linux only; update $peerName from a release package.';
        } else {
          actions.add(
            FilledButton.tonalIcon(
              key: const ValueKey('software-upgrade-covey'),
              onPressed: busy || !online
                  ? null
                  : () => act(
                      'Upgrading $peerName…',
                      () => maintain({'core': true}),
                    ),
              icon: const Icon(Icons.upgrade),
              label: Text('Upgrade agent to ${myRelease ?? 'this build'}'),
            ),
          );
          if (hosts.isNotEmpty) {
            actions.add(
              TextButton(
                key: const ValueKey('software-upgrade-ssh'),
                onPressed: busy ? null : () => upgradeOverSsh(hosts.first),
                child: const Text('Over SSH instead'),
              ),
            );
          }
          hint =
              'Sends the agent over this connection (direct or relay), checks it with XXH64 on $peerName '
              'and restarts it there. Needs Terminal and commands on $peerName.';
        }
      } else if (order == -1 || (bothAndroid && peerCode > myCode)) {
        hint = peer['package'] == true
            ? null
            : '$peerName runs a newer release. Update this app from Settings → Check for updates.';
      }
    }

    if (peer?['os'] == 'linux' && mine != null && setup) {
      actions.add(
        PopupMenuButton<String>(
          key: const ValueKey('software-linux-more'),
          enabled: !busy && online,
          tooltip: 'Manage $peerName',
          icon: const Icon(Icons.more_horiz),
          onSelected: (choice) => switch (choice) {
            'app' => act(
              'Installing the desktop app on $peerName…',
              () => maintain({'app': true}),
            ),
            'ghost' => confirmGhost(),
            _ => act(
              'Updating access…',
              () => maintain({
                'access': ['all'],
              }),
            ),
          },
          itemBuilder: (_) => [
            if (Platform.isLinux)
              const PopupMenuItem(
                value: 'app',
                child: Text('Install or update the desktop app'),
              ),
            const PopupMenuItem(
              value: 'ghost',
              child: Text('Ghost mode (agent only)'),
            ),
            const PopupMenuItem(
              value: 'access',
              child: Text('Give this device full access'),
            ),
          ],
        ),
      );
    }

    return Card(
      key: const ValueKey('device-software-card'),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                const Icon(Icons.info_outline, size: 20),
                const SizedBox(width: 8),
                Text('Software', style: theme.textTheme.titleMedium),
              ],
            ),
            const SizedBox(height: 8),
            _row(
              context,
              peerName,
              peer == null
                  ? (online
                        ? 'Not reported (agent too old)'
                        : 'Connect to read')
                  : [
                      if ('${peer['app'] ?? ''}'.isNotEmpty)
                        'App ${peer['app']}',
                      'Binary ${describeBinary(peer)}',
                    ].join('\n'),
            ),
            _row(
              context,
              'This device',
              mine == null
                  ? '…'
                  : [
                      if ('${mine['app'] ?? ''}'.isNotEmpty)
                        'App ${mine['app']}',
                      'Binary ${describeBinary(mine)}',
                    ].join('\n'),
            ),
            if (actions.isNotEmpty) ...[
              const SizedBox(height: 8),
              Wrap(spacing: 8, runSpacing: 8, children: actions),
            ],
            if (hint != null)
              Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Text(hint, style: theme.textTheme.bodySmall),
              ),
            if (busy) const LinearProgressIndicator(),
            if (message != null)
              Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Text(message!),
              ),
          ],
        ),
      ),
    );
  }

  Widget _row(BuildContext context, String label, String value) => Padding(
    padding: const EdgeInsets.symmetric(vertical: 3),
    child: Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        SizedBox(
          width: 110,
          child: Text(label, style: Theme.of(context).textTheme.labelLarge),
        ),
        Expanded(child: SelectableText(value)),
      ],
    ),
  );
}
