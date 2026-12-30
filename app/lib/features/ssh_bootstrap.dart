import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import 'device_groups.dart';
import 'network_rules.dart';
import 'ssh_key_picker.dart';
import 'ssh_credentials_fields.dart';
import 'ssh_transport_picker.dart';
import 'tailnet_device_picker.dart';

enum SshAgentMaintenance { reinstall, uninstall }

/// Uses a verified SSH account to set up or maintain a managed agent.
class SshBootstrapDialog extends StatefulWidget {
  const SshBootstrapDialog({
    super.key,
    required this.core,
    this.initialHost,
    this.compactSetup = false,
    this.initialServiceUser,
    this.initialPort,
    this.initialUser,
    this.initialExpectedHostKey,
    this.initialTransport,
    this.initialPassword,
    this.initialPrivateKeyPem,
    this.initialKeyPassphrase,
    this.associateSshHostId,
    this.maintenance,
    this.autoProbe = false,
    this.termuxCompanion = false,
    this.tailscaleSsh = false,
    this.uninstallPeerId,
    this.deviceName,
  });

  final CoreBridge core;
  final String? initialHost, initialServiceUser;
  final bool compactSetup;
  final int? initialPort;
  final String? initialUser;
  final String? initialExpectedHostKey;
  final String? initialTransport;
  final String? initialPassword;
  final String? initialPrivateKeyPem;
  final String? initialKeyPassphrase;
  final String? associateSshHostId;
  final SshAgentMaintenance? maintenance;
  final bool autoProbe;
  final bool termuxCompanion;
  final bool tailscaleSsh;
  final String? uninstallPeerId, deviceName;

  @override
  State<SshBootstrapDialog> createState() => _SshBootstrapDialogState();
}

class _SshBootstrapDialogState extends State<SshBootstrapDialog> {
  late final TextEditingController hostCtrl;
  late final TextEditingController portCtrl;
  final userCtrl = TextEditingController();
  final passCtrl = TextEditingController();
  final keyCtrl = TextEditingController();
  final sudoCtrl = TextEditingController();
  late final serviceUserCtrl = TextEditingController(
    text: widget.initialServiceUser,
  );
  final keyPassphraseCtrl = TextEditingController();

  bool installSystemd = true;
  bool openFirewall = true;
  bool autoPair = true;
  bool updateBinaries = true;
  bool allowSyncControl = false;
  bool allowTermuxFiles = false;
  String _transport = 'auto';
  // Relays are opt-in: none is selected unless the user picks one.
  List<String> _ownerRelays = const [];
  final Set<String> _relays = {};
  String _relayClass = 'limited';
  String _deviceTag = '';
  // Non-interactive setup choices: the target runs the daemon alone unless the app is asked for.
  bool _installApp = false;

  /// Ghost mode: agent only, every access for this device, all owner relays.
  bool _ghost = false;

  /// A ghost install as a Server Agent: a full Covey agent without a UI (terminal, files,
  /// projects and agents all work) whose 5-hour warm-ups stay off until turned on per account,
  /// and which can relay for the owner's devices.
  bool _server = false;
  bool _serverRelay = false;
  final relayNameCtrl = TextEditingController();
  bool _installTray = false;
  String _group = 'owner';
  DeviceGroups? _groups;
  NetworkRules _rules = const NetworkRules();
  Map<String, dynamic> _runtime = {};
  bool busy = false;
  String? hostFingerprint;
  String? hostKeyType;
  String? resolvedHost;
  bool viaTailnet = false;
  String? error;
  Map<String, dynamic>? result;
  bool get uninstallSaved =>
      widget.maintenance == SshAgentMaintenance.uninstall;
  bool get reinstall => widget.maintenance == SshAgentMaintenance.reinstall;
  bool get uninstall => uninstallSaved || widget.uninstallPeerId != null;
  bool get savedTarget => widget.associateSshHostId != null;
  bool get upgrade => savedTarget && widget.maintenance == null;
  bool get compact =>
      (widget.compactSetup || upgrade) &&
      !uninstall &&
      !reinstall &&
      !widget.termuxCompanion;
  bool get tailnet => _transport == 'tailnet';

  String _friendlyError(Object e) {
    final s = e.toString();
    final match = RegExp(r'"message":"([^"]+)"').firstMatch(s);
    if (match != null) {
      return match.group(1)!;
    }
    return s;
  }

  Future<void> _loadGroups() async {
    try {
      final g = await DeviceGroups.load(widget.core);
      if (mounted) setState(() => _groups = g);
    } catch (_) {}
  }

  Future<void> _loadRelays() async {
    try {
      final res = Map<String, dynamic>.from(
        await widget.core.run(['relay', 'settings']) as Map,
      );
      final settings = Map<String, dynamic>.from(
        res['settings'] as Map? ?? const {},
      );
      if (res['owner'] != true || settings['enabled'] != true) return;
      final names = [
        for (final r in settings['relays'] as List? ?? const [])
          if ((r as Map)['name'] case final String name) name,
      ];
      if (mounted) setState(() => _ownerRelays = names);
    } catch (_) {
      // No relays configured: the option is simply not shown.
    }
  }

  @override
  void initState() {
    super.initState();
    unawaited(_loadRelays());
    unawaited(_loadGroups());
    if (reinstall) autoPair = false;
    if (compact) _transport = 'direct';
    if (widget.termuxCompanion) {
      installSystemd = false;
      openFirewall = false;
    }
    if (widget.initialTransport != null &&
        widget.initialTransport!.isNotEmpty) {
      _transport = widget.initialTransport!;
    } else if (widget.tailscaleSsh) {
      _transport = 'tailnet';
    }
    if ((widget.initialUser ?? '').trim().isNotEmpty) {
      userCtrl.text = widget.initialUser!.trim();
    }
    if ((widget.initialPassword ?? '').isNotEmpty) {
      passCtrl.text = widget.initialPassword!;
    }
    if ((widget.initialPrivateKeyPem ?? '').trim().isNotEmpty) {
      keyCtrl.text = widget.initialPrivateKeyPem!.trim();
    }
    keyPassphraseCtrl.text = widget.initialKeyPassphrase ?? '';
    hostCtrl = TextEditingController(text: widget.initialHost ?? '');
    portCtrl = TextEditingController(text: '${widget.initialPort ?? 22}');
    if ((widget.initialExpectedHostKey ?? '').trim().isNotEmpty) {
      hostFingerprint = widget.initialExpectedHostKey!.trim();
      viaTailnet = _transport == 'tailnet';
    }
    hostCtrl.addListener(_invalidateProbe);
    portCtrl.addListener(_invalidateProbe);
    _loadProviders();
    if (widget.uninstallPeerId != null) {
      _loadSavedHostSsh(hostCtrl.text.trim(), peerId: widget.uninstallPeerId);
    } else if (!savedTarget && !compact) {
      _loadSavedHostSsh(hostCtrl.text.trim());
    }
    if (widget.autoProbe && (widget.initialHost ?? '').trim().isNotEmpty) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) {
          probeHostKey();
        }
      });
    }
  }

  Future<void> _loadProviders() async {
    try {
      final rules = await NetworkRules.load(widget.core);
      final runtime = await widget.core.runtimeStatus();
      if (mounted) {
        setState(() {
          _rules = rules;
          _runtime = runtime;
        });
      }
    } catch (_) {}
  }

  Future<void> _loadSavedHostSsh(String host, {String? peerId}) async {
    if (host.isEmpty && peerId == null) return;
    try {
      Object? raw;
      if (peerId != null) {
        final accounts = await widget.core.run(['ssh-hosts']);
        if (accounts is List) {
          final associated = accounts
              .whereType<Map>()
              .where((account) => account['agent_peer_id'] == peerId)
              .toList();
          if (associated.length == 1) raw = associated.single;
        }
      }
      raw ??= await widget.core.run(
        peerId == null ? ['host-ssh', host] : ['peer-ssh', peerId],
      );
      if (!mounted || raw is! Map || raw.isEmpty) return;
      final m = Map<String, dynamic>.from(raw);
      if (hostCtrl.text.trim() != host) return;
      final savedHost = '${m['host'] ?? ''}'.trim();
      final savedPort = (m['port'] as num?)?.toInt() ?? 0;
      setState(() {
        if (peerId != null && savedHost.isNotEmpty) {
          hostCtrl.text = savedHost;
          if (savedPort > 0) portCtrl.text = '$savedPort';
          final transport = m['transport'] as String?;
          _transport =
              transport ?? (m['via_tailnet'] == true ? 'tailnet' : 'auto');
          viaTailnet = _transport == 'tailnet';
        }
        if (hostCtrl.text.trim() != savedHost ||
            int.tryParse(portCtrl.text.trim()) != savedPort) {
          return;
        }
        final u = '${m['user'] ?? ''}'.trim();
        if (userCtrl.text.trim().isEmpty && u.isNotEmpty) {
          userCtrl.text = u;
        }
        final fk = '${m['expected_host_key'] ?? ''}'.trim();
        if ((hostFingerprint ?? '').isEmpty && fk.isNotEmpty) {
          hostFingerprint = fk;
        }
      });
    } catch (_) {}
  }

  void _invalidateProbe() {
    if (hostFingerprint != null || resolvedHost != null || viaTailnet) {
      setState(() {
        hostFingerprint = null;
        hostKeyType = null;
        resolvedHost = null;
        viaTailnet = false;
      });
    }
  }

  /// The relay's name: what the owner typed, or the host's first label (dubai.example.com → dubai).
  String _relayName() {
    final typed = relayNameCtrl.text.trim();
    if (typed.isNotEmpty) return typed;
    final host = (resolvedHost ?? hostCtrl.text).trim();
    final label = host.split('.').first;
    final ok = RegExp(r'^[A-Za-z][A-Za-z0-9-]{0,31}$').hasMatch(label);
    return ok ? label.toLowerCase() : 'relay';
  }

  /// Server Agent choices under Ghost mode.
  List<Widget> _serverOptions() => [
    CheckboxListTile(
      key: const ValueKey('ssh-covey-server'),
      contentPadding: EdgeInsets.zero,
      value: _server,
      onChanged: busy
          ? null
          : (v) => setState(() {
              _server = v ?? false;
              if (!_server) _serverRelay = false;
            }),
      title: const Text('Server Agent'),
      subtitle: const Text(
        'An always-on Covey with no screen. It starts with connections only and gets the '
        'services your devices\' add-ons need. It can keep your agent sign-ins but runs no agents.',
      ),
    ),
    if (_server)
      CheckboxListTile(
        key: const ValueKey('ssh-server-relay'),
        contentPadding: EdgeInsets.zero,
        value: _serverRelay,
        onChanged: busy
            ? null
            : (v) => setState(() => _serverRelay = v ?? false),
        title: const Text('Also relay for my devices'),
        subtitle: const Text(
          'Your devices reach each other through it when they are on different networks (TCP 4317).',
        ),
      ),
    if (_server && _serverRelay)
      Padding(
        padding: const EdgeInsets.only(bottom: 8),
        child: TextField(
          key: const ValueKey('ssh-relay-name'),
          controller: relayNameCtrl,
          enabled: !busy,
          decoration: InputDecoration(
            labelText: 'Relay name',
            hintText: _relayName(),
          ),
        ),
      ),
  ];

  @override
  void dispose() {
    hostCtrl.removeListener(_invalidateProbe);
    portCtrl.removeListener(_invalidateProbe);
    hostCtrl.dispose();
    portCtrl.dispose();
    userCtrl.dispose();
    passCtrl.dispose();
    keyCtrl.dispose();
    sudoCtrl.dispose();
    serviceUserCtrl.dispose();
    keyPassphraseCtrl.dispose();
    relayNameCtrl.dispose();
    super.dispose();
  }

  Future<void> probeHostKey() async {
    final host = hostCtrl.text.trim();
    final port = portCtrl.text.trim().isEmpty ? '22' : portCtrl.text.trim();
    if (_setupError() case final String message) {
      setState(() => error = message);
      return;
    }
    if (host.isEmpty) {
      setState(() => error = 'Enter target host / Tailscale hostname / LAN IP');
      return;
    }
    setState(() {
      busy = true;
      error = null;
      hostFingerprint = null;
      resolvedHost = null;
      viaTailnet = false;
    });
    try {
      final res = await widget.core.run([
        'ssh-probe',
        host,
        port,
        if (_transport != 'auto') ...['--transport', _transport],
      ]) as Map;
      if (mounted) {
        setState(() {
          hostFingerprint = res['host_key_sha256'] as String?;
          hostKeyType = res['key_type'] as String?;
          resolvedHost = res['resolved_host'] as String?;
          viaTailnet = res['via_tailnet'] == true;
        });
        if (!compact && !uninstall && !upgrade) await _loadSavedHostSsh(host);
      }
    } catch (e) {
      if (mounted) {
        setState(() => error = _friendlyError(e));
      }
    } finally {
      if (mounted) {
        setState(() => busy = false);
      }
    }
  }

  Future<String> _prepareBundledArtifacts() =>
      prepareBundledArtifacts(widget.core, termuxOnly: widget.termuxCompanion);

  Future<void> removeLocallyOnly() async {
    final peerId = widget.uninstallPeerId;
    if (peerId == null) return;
    setState(() {
      busy = true;
      error = null;
    });
    try {
      await widget.core.run(['remove', peerId]);
      if (mounted) Navigator.pop(context, true);
    } catch (e) {
      if (mounted) {
        setState(() => error = _friendlyError(e));
      }
    } finally {
      if (mounted) {
        setState(() => busy = false);
      }
    }
  }

  String? _setupError() {
    if (!compact) return null;
    final port = int.tryParse(portCtrl.text.trim());
    if (hostCtrl.text.trim().isEmpty || userCtrl.text.trim().isEmpty) {
      return 'Enter the SSH host and username.';
    }
    if (port == null || port < 1 || port > 65535) {
      return 'Enter a valid SSH port.';
    }
    if (!tailnet && passCtrl.text.isEmpty && keyCtrl.text.trim().isEmpty) {
      return 'Direct SSH requires a password or private key.';
    }
    if (userCtrl.text.trim() == 'root' && serviceUserCtrl.text.trim().isEmpty) {
      return 'Enter an existing unprivileged Linux account to run the agent.';
    }
    return null;
  }

  Future<void> runBootstrap() async {
    if (_setupError() case final String message) {
      setState(() => error = message);
      return;
    }
    if (hostFingerprint == null || hostFingerprint!.isEmpty) {
      await probeHostKey();
      return;
    }
    final host = hostCtrl.text.trim();
    final user = userCtrl.text.trim();
    final port = int.tryParse(portCtrl.text.trim()) ?? 22;
    if (host.isEmpty || user.isEmpty) {
      setState(() => error = 'Host and username are required');
      return;
    }
    setState(() {
      busy = true;
      error = null;
    });
    try {
      if (uninstall) {
        await widget.core.run(
          [
            uninstallSaved ? 'ssh-uninstall-host' : 'ssh-uninstall',
            (uninstallSaved
                ? widget.associateSshHostId
                : widget.uninstallPeerId)!,
            '-',
          ],
          input: jsonEncode({
            'host': host,
            'port': port,
            'user': user,
            'expected_host_key': hostFingerprint,
            if (passCtrl.text.isNotEmpty) 'password': passCtrl.text,
            if (keyCtrl.text.trim().isNotEmpty)
              'private_key_pem': keyCtrl.text.trim(),
            if (keyPassphraseCtrl.text.isNotEmpty)
              'key_passphrase': keyPassphraseCtrl.text,
            if (sudoCtrl.text.isNotEmpty) 'sudo_password': sudoCtrl.text,
            if (_transport != 'auto') 'transport': _transport,
          }),
        );
        if (mounted) Navigator.pop(context, true);
        return;
      }
      final localArtifacts = await _prepareBundledArtifacts();
      final payload = {
        'host': host,
        'port': port,
        'user': user,
        if (passCtrl.text.isNotEmpty) 'password': passCtrl.text,
        if (keyCtrl.text.trim().isNotEmpty)
          'private_key_pem': keyCtrl.text.trim(),
        'expected_host_key': hostFingerprint,
        if (keyPassphraseCtrl.text.isNotEmpty)
          'key_passphrase': keyPassphraseCtrl.text,
        if (savedTarget) 'ssh_host_id': widget.associateSshHostId,
        if (reinstall) 'reinstall': true,
        if (compact) 'privileged_setup': true,
        if (compact && user == 'root')
          'service_user': serviceUserCtrl.text.trim(),
        if (sudoCtrl.text.isNotEmpty) 'sudo_password': sudoCtrl.text,
        if (_transport != 'auto') 'transport': _transport,
        'open_firewall': openFirewall,
        'install_systemd': installSystemd,
        'auto_pair': autoPair,
        if (autoPair && _deviceTag.isNotEmpty) 'tags': [_deviceTag],
        if (autoPair && !uninstall && !reinstall && !upgrade) 'group': _group,
        if (_ghost && !widget.termuxCompanion && !uninstall) 'ghost': true,
        if (_ghost && _server && !widget.termuxCompanion && !uninstall) ...{
          'server': true,
          if (_serverRelay) 'relay_name': _relayName(),
        },
        if (_installApp &&
            !_ghost &&
            !widget.termuxCompanion &&
            !uninstall) ...{
          'install_app': true,
          if (_installTray) 'install_tray': true,
          if (Platform.isLinux)
            'app_bundle_dir': File(Platform.resolvedExecutable).parent.path,
        },
        if (autoPair && _relays.isNotEmpty) 'relays': _relays.toList(),
        if (autoPair && _relays.isNotEmpty) 'relay_class': _relayClass,
        if (widget.termuxCompanion) 'termux_companion': true,
        if (widget.termuxCompanion)
          'allow_termux_files': autoPair && allowTermuxFiles,
        'update_binaries': updateBinaries,
        'allow_sync_control': autoPair && allowSyncControl,
        'bridge_port': 8731,
        if (localArtifacts.isNotEmpty) 'local_artifacts': localArtifacts,
      };
      final res = await widget.core.run([
        'ssh-bootstrap',
        '-',
      ], input: jsonEncode(payload));
      final parsed = Map<String, dynamic>.from(res as Map);
      if (mounted &&
          compact &&
          parsed['setup_error'] == null &&
          parsed['server_error'] == null &&
          parsed['relay_error'] == null &&
          parsed['association_error'] == null &&
          parsed['paired_peer_id'] is String) {
        Navigator.pop(context, true);
        return;
      }
      if (mounted) {
        setState(() {
          result = parsed;
          if (parsed['setup_error'] case final String message) {
            error =
                'The agent is available. Pairing or setup could not finish. $message';
          } else if (parsed['server_error'] case final String message) {
            error =
                'Agent installed. Could not make it a Server Agent. $message';
          } else if (parsed['association_error'] case final String message) {
            error = 'Agent paired. Could not link the SSH account. $message';
          } else if (parsed['relay_error'] case final String message) {
            error = 'Agent paired. Could not join the relay. $message';
          } else if (parsed['tags_error'] case final String message) {
            error = 'Agent paired. Could not set the device tag. $message';
          }
        });
      }
    } catch (e) {
      if (mounted) {
        setState(() => error = _friendlyError(e));
      }
    } finally {
      if (mounted) {
        setState(() => busy = false);
      }
    }
  }

  Future<void> _importFromSshDir() async {
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final keys = await widget.core.listSshKeys();
      if (!mounted) return;
      if (keys.isEmpty) {
        setState(
          () => error = 'No private keys found in ~/.ssh. Use Browse key file to select a key.',
        );
        return;
      }
      setState(() => busy = false);
      final chosen = await showDialog<Map<String, String>>(
        context: context,
        builder: (ctx) => SimpleDialog(
          title: const Text('Select private key (.ssh)'),
          children: [
            for (final k in keys)
              SimpleDialogOption(
                onPressed: () => Navigator.pop(ctx, k),
                child: Text(k['name'] ?? k['path'] ?? 'key'),
              ),
          ],
        ),
      );
      if (chosen == null) return;
      final pem = await widget.core.readSshKey(chosen);
      if (!mounted) return;
      if (pem == null || pem.trim().isEmpty) {
        setState(() => error = 'Selected key file is empty or unreadable.');
        return;
      }
      setState(() {
        keyCtrl.text = pem.trim();
        error = null;
      });
    } catch (e) {
      if (mounted) {
        setState(() => error = _friendlyError(e));
      }
    } finally {
      if (mounted) {
        setState(() => busy = false);
      }
    }
  }

  Future<void> _browseKeyFile() async {
    setState(() {
      busy = true;
      error = null;
    });
    try {
      final pem = await pickSshPrivateKey(context, widget.core);
      if (!mounted) return;
      if (pem != null && pem.trim().isNotEmpty) {
        setState(() {
          keyCtrl.text = pem.trim();
          error = null;
        });
      }
    } catch (e) {
      if (mounted) {
        setState(() => error = _friendlyError(e));
      }
    } finally {
      if (mounted) {
        setState(() => busy = false);
      }
    }
  }

  Widget _compactSetup(BuildContext context) {
    final root = userCtrl.text.trim() == 'root';
    return AlertDialog(
      insetPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 24),
      title: const Text('Install over SSH'),
      content: SizedBox(
        width: 440,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (busy) const LinearProgressIndicator(),
              if (!savedTarget)
                SshTransportSelector(
                  transport: _transport,
                  rules: _rules,
                  runtime: _runtime,
                  compact: true,
                  allowAuto: false,
                  enabled: !busy,
                  onTransportChanged: (value) {
                    setState(() => _transport = value);
                    _invalidateProbe();
                  },
                ),
              if (tailnet && !savedTarget)
                TailnetDevicePicker(
                  core: widget.core,
                  enabled: !busy,
                  onSelected: (ip) => hostCtrl.text = ip,
                ),
              Row(
                children: [
                  Expanded(
                    flex: 3,
                    child: TextField(
                      key: const ValueKey('ssh-agent-host'),
                      controller: hostCtrl,
                      enabled: !busy,
                      readOnly: savedTarget,
                      decoration: InputDecoration(
                        labelText: tailnet ? 'Tailscale host' : 'SSH host',
                      ),
                    ),
                  ),
                  const SizedBox(width: 12),
                  SizedBox(
                    width: 76,
                    child: TextField(
                      key: const ValueKey('ssh-agent-port'),
                      controller: portCtrl,
                      enabled: !busy,
                      readOnly: savedTarget,
                      keyboardType: TextInputType.number,
                      decoration: const InputDecoration(labelText: 'Port'),
                    ),
                  ),
                ],
              ),
              TextField(
                key: const ValueKey('ssh-agent-user'),
                controller: userCtrl,
                enabled: !busy,
                readOnly: savedTarget,
                onChanged: (_) => setState(() {}),
                decoration: const InputDecoration(labelText: 'SSH username'),
              ),
              const SizedBox(height: 12),
              SshCredentialsFields(
                password: passCtrl,
                passphrase: keyPassphraseCtrl,
                hasKey: keyCtrl.text.isNotEmpty,
                chooseKey: _browseKeyFile,
                enabled: !busy,
                tailnet: tailnet,
              ),
              if (root)
                TextField(
                  controller: serviceUserCtrl,
                  enabled: !busy,
                  decoration: const InputDecoration(
                    labelText: 'Run agent as Linux user',
                  ),
                )
              else
                TextField(
                  controller: sudoCtrl,
                  enabled: !busy,
                  obscureText: true,
                  decoration: const InputDecoration(
                    labelText: 'Sudo password (optional)',
                  ),
                ),
              if (!uninstall && !upgrade && _groups != null) ...[
                const SizedBox(height: 8),
                DropdownButtonFormField<String>(
                  key: const ValueKey('ssh-device-group'),
                  isExpanded: true,
                  initialValue: _groups!.byId(_group) != null
                      ? _group
                      : _groups!.groups.first.id,
                  decoration: const InputDecoration(
                    labelText: 'Place this device in group',
                  ),
                  items: [
                    for (final g in _groups!.groups)
                      DropdownMenuItem(
                        value: g.id,
                        child: Text(g.name, overflow: TextOverflow.ellipsis),
                      ),
                  ],
                  onChanged: busy
                      ? null
                      : (v) => setState(() => _group = v ?? _group),
                ),
              ],
              if (!uninstall && !upgrade) ...[
                CheckboxListTile(
                  key: const ValueKey('ssh-ghost-mode'),
                  contentPadding: EdgeInsets.zero,
                  value: _ghost,
                  onChanged: busy
                      ? null
                      : (v) => setState(() {
                          _ghost = v ?? false;
                          if (_ghost) {
                            _installApp = _installTray = false;
                            _relays
                              ..clear()
                              ..addAll(_ownerRelays);
                          }
                        }),
                  title: const Text('Ghost mode (agent only)'),
                  subtitle: const Text(
                    'No app or panel icon on the machine. This device gets full access '
                    'there and it joins your relays, so nothing needs approving on its screen.',
                  ),
                ),
                if (_ghost) ..._serverOptions(),
                if (!_ghost)
                  CheckboxListTile(
                    key: const ValueKey('ssh-install-app'),
                    contentPadding: EdgeInsets.zero,
                    value: _installApp,
                    onChanged: busy
                        ? null
                        : (v) => setState(() {
                            _installApp = v ?? false;
                            if (!_installApp) _installTray = false;
                          }),
                    title: const Text('Also install the Covey app (desktop)'),
                    subtitle: const Text(
                      'Off installs only the background agent, right for servers and VMs with no display. Applies to Linux x86_64 targets.',
                    ),
                  ),
                if (_installApp)
                  CheckboxListTile(
                    key: const ValueKey('ssh-install-tray'),
                    contentPadding: EdgeInsets.zero,
                    value: _installTray,
                    onChanged: busy
                        ? null
                        : (v) => setState(() => _installTray = v ?? false),
                    title: const Text('Start the panel icon at login'),
                  ),
              ],
              const SizedBox(height: 10),
              const Text(
                'Pairs the existing Covey app on Android. Linux setup uses sudo or a root login to enable the user service.',
              ),
              if (hostFingerprint case final String fingerprint) ...[
                const SizedBox(height: 8),
                const Text(
                  'Compare the SSH host fingerprint before installing.',
                ),
                SelectableText(fingerprint),
              ],
              if (error case final String message)
                Text(
                  message,
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: busy ? null : () => Navigator.pop(context),
          child: const Text('Cancel'),
        ),
        FilledButton(
          onPressed: busy ? null : runBootstrap,
          child: Text(
            hostFingerprint == null ? 'Verify host key' : 'Install and pair',
          ),
        ),
      ],
    );
  }

  @override
  Widget build(BuildContext context) {
    if (compact) return _compactSetup(context);
    final isTailnet = viaTailnet || widget.tailscaleSsh;
    final dialog = AlertDialog(
      insetPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 24),
      title: Text(
        uninstallSaved
            ? 'Uninstall Covey agent?'
            : reinstall
            ? 'Reinstall Covey agent'
            : uninstall
            ? 'Remove ${widget.deviceName ?? 'laptop'}?'
            : widget.termuxCompanion
            ? 'Set up Termux folder sync'
            : 'Setup & auto-pair via SSH',
      ),
      content: SizedBox(
        width: 480,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (busy) const LinearProgressIndicator(),
              if (uninstallSaved)
                Text(
                  'Uninstall the managed Linux agent on ${widget.initialHost}? This stops the service and deletes its Covey configuration, pairing identity, and grants for every paired device. The saved SSH account remains available.',
                )
              else if (reinstall)
                const Text(
                  'Replace Covey binaries and restart the managed Linux agent. Existing pairings and settings stay in place. An older system service is moved to the SSH user and may require sudo.',
                )
              else if (uninstall)
                const Text(
                  'Remove this pairing from this device only (for offline, wiped, or uninstalled devices), or verify SSH below to also stop and uninstall the Covey daemon, binaries, and configuration on the remote device.',
                )
              else if (widget.termuxCompanion)
                const Text(
                  'Installs and starts the companion and its bundled Syncthing engine over SSH. The companion runs as the Termux app user. Pair this phone to browse and sync Termux Home.',
                  style: TextStyle(fontSize: 12),
                )
              else
                const Text(
                  'Installs the Covey agent (covey-core) for the SSH account and can schedule it as a systemd user service. Credentials are held for this setup session.',
                  style: TextStyle(fontSize: 12),
                ),
              if (!widget.termuxCompanion) ...[
                const SizedBox(height: 12),
                SshTransportSelector(
                  transport: _transport,
                  rules: _rules,
                  runtime: _runtime,
                  allowAuto: true,
                  enabled: !busy && widget.maintenance == null,
                  onTransportChanged: (value) {
                    setState(() => _transport = value);
                    if (!savedTarget) _invalidateProbe();
                  },
                ),
              ],
              const SizedBox(height: 12),
              Row(
                children: [
                  Expanded(
                    flex: 3,
                    child: TextField(
                      controller: hostCtrl,
                      readOnly: savedTarget,
                      decoration: const InputDecoration(
                        labelText: 'Host / Tailscale hostname / IP',
                        hintText: 'probook or 10.100.102.69',
                      ),
                    ),
                  ),
                  const SizedBox(width: 8),
                  SizedBox(
                    width: 76,
                    child: TextField(
                      controller: portCtrl,
                      readOnly: savedTarget,
                      keyboardType: TextInputType.number,
                      decoration: const InputDecoration(labelText: 'Port'),
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 8),
              TextField(
                controller: userCtrl,
                readOnly: savedTarget,
                decoration: const InputDecoration(
                  labelText: 'SSH username',
                  hintText: 'afzl',
                ),
              ),
              const SizedBox(height: 8),
              TextField(
                controller: passCtrl,
                obscureText: true,
                decoration: InputDecoration(
                  labelText: isTailnet
                      ? 'SSH password (optional for Tailscale SSH)'
                      : 'SSH password (optional if using key)',
                ),
              ),
              const SizedBox(height: 8),
              TextField(
                controller: keyCtrl,
                maxLines: 3,
                decoration: InputDecoration(
                  labelText: isTailnet
                      ? 'Private key PEM (optional for Tailscale SSH)'
                      : 'Private key PEM (optional)',
                ),
              ),
              const SizedBox(height: 6),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  OutlinedButton.icon(
                    onPressed: busy ? null : _importFromSshDir,
                    icon: const Icon(Icons.vpn_key_outlined, size: 18),
                    label: const Text('Import from .ssh'),
                  ),
                  OutlinedButton.icon(
                    onPressed: busy ? null : _browseKeyFile,
                    icon: const Icon(Icons.folder_open, size: 18),
                    label: const Text('Browse key file'),
                  ),
                ],
              ),
              const SizedBox(height: 8),
              if (!uninstall && !widget.termuxCompanion) ...[
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  value: installSystemd,
                  onChanged: reinstall
                      ? null
                      : (v) => setState(() => installSystemd = v ?? true),
                  title: const Text('Run the Covey agent as a systemd service'),
                ),
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  value: openFirewall,
                  onChanged: (v) => setState(() => openFirewall = v ?? true),
                  title: const Text(
                    'Open TCP 8731 in the firewall (UFW, firewalld, iptables) for all addresses',
                  ),
                ),
              ],
              TextField(
                controller: keyPassphraseCtrl,
                obscureText: true,
                decoration: const InputDecoration(
                  labelText: 'SSH key passphrase (if required)',
                ),
              ),
              if (uninstall || reinstall || openFirewall)
                TextField(
                  controller: sudoCtrl,
                  obscureText: true,
                  decoration: const InputDecoration(
                    labelText: 'Sudo password for this operation (if required)',
                  ),
                ),
              if (!uninstall && !reinstall)
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  value: autoPair,
                  onChanged: upgrade
                      ? null
                      : (v) => setState(() => autoPair = v ?? true),
                  title: Text(
                    widget.termuxCompanion
                        ? 'Pair and grant Termux Home access'
                        : 'Auto-pair with full storage access',
                  ),
                ),
              if (!uninstall && !reinstall && autoPair) ...[
                const SizedBox(height: 4),
                DropdownButtonFormField<String>(
                  key: const ValueKey('ssh-device-tag'),
                  initialValue: _deviceTag,
                  decoration: const InputDecoration(labelText: 'Device tag'),
                  items: const [
                    DropdownMenuItem(value: '', child: Text('None')),
                    DropdownMenuItem(value: 'trusted', child: Text('trusted')),
                    DropdownMenuItem(value: 'guest', child: Text('guest')),
                  ],
                  onChanged: (v) => setState(() {
                    _deviceTag = v ?? '';
                    _relayClass = _deviceTag == 'trusted'
                        ? 'trusted'
                        : 'limited';
                  }),
                ),
                if (!upgrade && _groups != null) ...[
                  const SizedBox(height: 8),
                  DropdownButtonFormField<String>(
                    key: const ValueKey('ssh-device-group'),
                    isExpanded: true,
                    initialValue: _groups!.byId(_group) != null
                        ? _group
                        : _groups!.groups.first.id,
                    decoration: const InputDecoration(
                      labelText: 'Place this device in group',
                    ),
                    items: [
                      for (final g in _groups!.groups)
                        DropdownMenuItem(
                          value: g.id,
                          child: Text(g.name, overflow: TextOverflow.ellipsis),
                        ),
                    ],
                    onChanged: (v) => setState(() => _group = v ?? _group),
                  ),
                ],
                if (!widget.termuxCompanion) ...[
                  CheckboxListTile(
                    key: const ValueKey('ssh-ghost-mode-full'),
                    contentPadding: EdgeInsets.zero,
                    value: _ghost,
                    onChanged: busy
                        ? null
                        : (v) => setState(() {
                            _ghost = v ?? false;
                            if (_ghost) {
                              _installApp = _installTray = false;
                              _relays
                                ..clear()
                                ..addAll(_ownerRelays);
                            }
                          }),
                    title: const Text('Ghost mode (agent only)'),
                    subtitle: const Text(
                      'No app or panel icon on the machine. This device gets full access '
                      'there and it joins your relays, so nothing needs approving on its screen.',
                    ),
                  ),
                  if (_ghost) ..._serverOptions(),
                  if (!_ghost)
                    CheckboxListTile(
                      key: const ValueKey('ssh-install-app'),
                      contentPadding: EdgeInsets.zero,
                      value: _installApp,
                      onChanged: (v) => setState(() {
                        _installApp = v ?? false;
                        if (!_installApp) _installTray = false;
                      }),
                      title: const Text('Also install the Covey app (desktop)'),
                      subtitle: const Text(
                        'Off installs only the background agent, right for servers and VMs with no display. Applies to Linux x86_64 targets.',
                      ),
                    ),
                  if (_installApp)
                    CheckboxListTile(
                      key: const ValueKey('ssh-install-tray'),
                      contentPadding: EdgeInsets.zero,
                      value: _installTray,
                      onChanged: (v) =>
                          setState(() => _installTray = v ?? false),
                      title: const Text('Start the panel icon at login'),
                    ),
                ],
                if (_ownerRelays.isNotEmpty) ...[
                  const SizedBox(height: 12),
                  Text(
                    'Covey relay (optional)',
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                  Text(
                    'Off unless you choose one. Without a relay Covey uses only '
                    'direct, Tailscale and WireGuard routes.',
                    style: Theme.of(context).textTheme.bodySmall,
                  ),
                  const SizedBox(height: 6),
                  Wrap(
                    spacing: 8,
                    runSpacing: 4,
                    children: [
                      for (final name in _ownerRelays)
                        FilterChip(
                          key: ValueKey('ssh-relay-$name'),
                          label: Text(name),
                          selected: _relays.contains(name),
                          onSelected: (on) => setState(
                            () => on ? _relays.add(name) : _relays.remove(name),
                          ),
                        ),
                    ],
                  ),
                  if (_relays.isNotEmpty) ...[
                    const SizedBox(height: 8),
                    SegmentedButton<String>(
                      key: const ValueKey('ssh-relay-class'),
                      segments: const [
                        ButtonSegment(
                          value: 'limited',
                          label: Text('Sees only this device'),
                        ),
                        ButtonSegment(
                          value: 'trusted',
                          label: Text('Sees all relay devices'),
                        ),
                      ],
                      selected: {_relayClass},
                      onSelectionChanged: (s) =>
                          setState(() => _relayClass = s.first),
                    ),
                  ],
                ],
              ],
              if (!uninstall && !reinstall)
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  value: updateBinaries,
                  onChanged: (v) => setState(() => updateBinaries = v ?? true),
                  title: const Text('Install or update Covey binaries'),
                  subtitle: const Text(
                    'Includes the folder sync engine on supported machines, in Covey-owned storage.',
                  ),
                ),
              if (widget.termuxCompanion && autoPair)
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  value: allowTermuxFiles,
                  onChanged: (value) =>
                      setState(() => allowTermuxFiles = value ?? false),
                  title: const Text('Allow copying and moving Termux files'),
                  subtitle: const Text(
                    'This phone can create files and remove verified move sources within the granted Home.',
                  ),
                ),
              if (!uninstall && autoPair)
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  value: allowSyncControl,
                  onChanged: (v) =>
                      setState(() => allowSyncControl = v ?? false),
                  title: const Text('Allow this device to manage folder sync'),
                  subtitle: const Text(
                    'Includes updating selected destination folders within granted storage. Transfers go directly between the selected endpoints.',
                  ),
                ),
              if (hostFingerprint != null) ...[
                const SizedBox(height: 8),
                Card(
                  child: Padding(
                    padding: const EdgeInsets.all(10),
                    child: SelectableText(
                      'SSH Host Key${hostKeyType == null ? '' : ' ($hostKeyType)'}'
                      '${viaTailnet ? ' · via Tailscale${resolvedHost == null ? '' : ' ($resolvedHost)'}' : ''}:\n'
                      '$hostFingerprint',
                      style: const TextStyle(fontSize: 12),
                    ),
                  ),
                ),
              ],
              if (result != null) ...[
                const SizedBox(height: 8),
                Card(
                  child: Padding(
                    padding: const EdgeInsets.all(10),
                    child: SelectableText(
                      'Target: ${result!['remote_hostname']}\n'
                      'Service: ${result!['systemd_status']}\n'
                      'Firewall: ${result!['firewall_status']}\n'
                      '${reinstall ? 'Existing pairing state retained' : "Paired: ${result!['paired_route'] ?? '—'} (${result!['paired_endpoint'] ?? '—'})"}',
                      style: const TextStyle(fontSize: 12),
                    ),
                  ),
                ),
              ],
              if (error != null) ...[
                const SizedBox(height: 8),
                SelectableText(error!, style: const TextStyle(fontSize: 12)),
              ],
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: busy
              ? null
              : () => Navigator.pop(
                  context,
                  result != null &&
                      (!upgrade || result!['paired_peer_id'] != null),
                ),
          child: Text(result != null ? 'Done' : 'Cancel'),
        ),
        if (widget.uninstallPeerId != null && result == null)
          OutlinedButton(
            onPressed: busy ? null : removeLocallyOnly,
            child: const Text('Remove locally only'),
          ),
        if (hostFingerprint == null)
          FilledButton(
            onPressed: busy ? null : probeHostKey,
            child: const Text('Verify Host Key'),
          )
        else if (result == null)
          FilledButton(
            onPressed: busy ? null : runBootstrap,
            child: Text(
              uninstallSaved
                  ? 'Uninstall agent'
                  : reinstall
                  ? 'Reinstall agent'
                  : uninstall
                  ? 'Remove and uninstall'
                  : 'Run Setup',
            ),
          ),
      ],
    );
    return PopScope(canPop: !busy, child: dialog);
  }
}

/// Writes the Covey binaries this app carries for each target platform to a
/// folder and returns it ("" when there are none), for installs and upgrades.
Future<String> prepareBundledArtifacts(
  CoreBridge core, {
  bool termuxOnly = false,
}) async {
  final baseDir = Directory('${File(core.downloads).parent.path}/bundled-bin');
  const targets = ['linux-x86_64', 'linux-aarch64', 'android-aarch64'];
  const binaries = ['covey-core', 'covey-sync'];
  final nativeArm64Paths = <String, String>{};
  if (Platform.isAndroid) {
    try {
      final status = await core.goBinariesStatus();
      final topArch = '${status['arch'] ?? ''}';
      final libs = status['libraries'];
      if (libs is List) {
        for (final raw in libs) {
          if (raw is! Map) continue;
          final role = '${raw['role'] ?? ''}';
          final path = '${raw['path'] ?? ''}';
          final arch = '${raw['arch'] ?? topArch}';
          if (raw['available'] == true &&
              arch == 'android/arm64' &&
              path.isNotEmpty) {
            final bin = switch (role) {
              'core' => 'covey-core',
              'sync' => 'covey-sync',
              _ => null,
            };
            if (bin != null) nativeArm64Paths[bin] = path;
          }
        }
      }
    } catch (_) {}
  }
  var anyReady = false;
  for (final plat in targets) {
    if (termuxOnly && plat != 'android-aarch64') continue;
    for (final bin in binaries) {
      final outFile = File('${baseDir.path}/$plat/$bin');
      try {
        outFile.parent.createSync(recursive: true);
        final nativePath = plat == 'android-aarch64'
            ? nativeArm64Paths[bin]
            : null;
        if (nativePath != null && File(nativePath).existsSync()) {
          final tmp = File('${outFile.path}.tmp');
          await File(nativePath).copy(tmp.path);
          await tmp.rename(outFile.path);
          anyReady = true;
          continue;
        }
        // Fall back to compressed assets if native libraries do not match target ABI.
        final asset = switch (plat) {
          'android-aarch64' =>
            'android-arm64-lib${bin.replaceAll('-', '_')}.gzbin',
          'linux-aarch64' => 'linux-arm64-$bin.gzbin',
          _ => '$plat-$bin.gzbin',
        };
        final data = await rootBundle.load('assets/bin/$asset');
        final gzBytes = data.buffer.asUint8List(
          data.offsetInBytes,
          data.lengthInBytes,
        );
        final decoded = gzip.decode(gzBytes);
        final tmp = File('${outFile.path}.tmp');
        await tmp.writeAsBytes(decoded, flush: true);
        await tmp.rename(outFile.path);
        anyReady = true;
      } catch (_) {
        if (outFile.existsSync() && outFile.lengthSync() > 0) anyReady = true;
      }
    }
  }
  if (anyReady) {
    return baseDir.path;
  }
  if (!Platform.isAndroid) {
    final exeDir = File(Platform.resolvedExecutable).parent.path;
    if (File('$exeDir/covey-core').existsSync()) {
      return exeDir;
    }
  }
  return '';
}
