import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../core/bridge.dart';
import '../core/linux_shell.dart';
import 'changelog.dart';
import '../core/ui_helpers.dart';

class AppUpdates {
  static bool _checking = false;

  static Future<String?> version() =>
      LocalCore.channel.invokeMethod<String>('appVersion');

  /// Checks GitHub Releases and offers the update. On Linux [core] runs
  /// `covey-core app-update`, which replaces this bundle.
  static Future<String?> check(
    BuildContext context, {
    bool manual = false,
    CoreBridge? core,
  }) async {
    if (_checking) return 'An update check is already in progress.';
    _checking = true;
    try {
      if (Platform.isLinux && core != null) {
        return await _checkLinux(context, core, manual);
      }
      final release = await LocalCore.channel.invokeMapMethod<String, dynamic>(
        'checkAppUpdate',
        {'manual': manual},
      );
      if (!context.mounted) return null;
      if (release == null) return manual ? 'Covey is up to date.' : null;
      final notes = await _notes(release);
      if (!context.mounted) return null;
      await showDialog<void>(
        context: context,
        barrierDismissible: false,
        builder: (_) => _UpdateDialog(
          version: release['version'] as String,
          bytes: release['bytes'] as int,
          notes: notes,
          install: () async =>
              await LocalCore.channel.invokeMethod<bool>('downloadAppUpdate', {
                'version': release['version'],
              }) ==
              true,
        ),
      );
      return null;
    } on PlatformException catch (error) {
      if (manual) throw error.message ?? 'Could not check for updates.';
      return null;
    } finally {
      _checking = false;
    }
  }

  static Future<String?> _checkLinux(
    BuildContext context,
    CoreBridge core,
    bool manual,
  ) async {
    Map<String, dynamic> result;
    try {
      result = await LinuxShell.checkUpdate(core);
    } catch (error) {
      if (manual) throw 'Could not check for updates: ${plainError(error)}';
      return null;
    }
    final available = result['available'];
    if (available is! Map) {
      return manual ? 'Covey ${result['installed']} is up to date.' : null;
    }
    final version = '${available['version']}';
    if (result['installable'] != true) {
      return manual
          ? 'Covey $version is available. ${result['reason'] ?? ''}'.trim()
          : null;
    }
    final text = available['changelog'];
    final notes = text is String
        ? Changelog.between(
            Changelog.parse(text),
            after: '${result['installed']}',
            upTo: version,
          )
        : const <ChangelogRelease>[];
    if (!context.mounted) return null;
    await showDialog<void>(
      context: context,
      barrierDismissible: false,
      builder: (_) => _UpdateDialog(
        version: version,
        bytes: (available['bytes'] as num?)?.toInt() ?? 0,
        notes: notes,
        progress: 'Downloading, verifying and installing. Covey restarts when it is done…',
        install: () async {
          await LinuxShell.installUpdateAndRestart(core, version);
          return true;
        },
      ),
    );
    return null;
  }

  /// Changelog sections newer than the installed version, up to the offer.
  static Future<List<ChangelogRelease>> _notes(Map release) async {
    final text = release['changelog'];
    if (text is! String) return const [];
    String? installed;
    try {
      installed = (await version())?.split(' ').first;
    } on PlatformException {
      installed = null;
    }
    return Changelog.between(
      Changelog.parse(text),
      after: installed,
      upTo: release['version'] as String,
    );
  }
}

class _UpdateDialog extends StatefulWidget {
  const _UpdateDialog({
    required this.version,
    required this.bytes,
    required this.install,
    this.notes = const [],
    this.progress = 'Downloading, verifying, and opening the installation…',
  });

  final String version;
  final int bytes;
  final List<ChangelogRelease> notes;
  final Future<bool> Function() install;
  final String progress;

  @override
  State<_UpdateDialog> createState() => _UpdateDialogState();
}

class _UpdateDialogState extends State<_UpdateDialog> {
  bool _installing = false;
  String? _message;

  Future<void> _download() async {
    setState(() => _installing = true);
    try {
      final installed = await widget.install();
      if (mounted) {
        setState(() {
          _installing = false;
          _message = installed
              ? 'Update installed.'
              : 'Installation ended. You can try again from Settings.';
        });
      }
    } on PlatformException catch (error) {
      if (!mounted) return;
      setState(() {
        _installing = false;
        _message = error.message ?? 'Could not install the update.';
      });
    } catch (error) {
      if (!mounted) return;
      setState(() {
        _installing = false;
        _message = 'Could not install the update: ${plainError(error)}';
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    final size = (widget.bytes / (1024 * 1024)).toStringAsFixed(1);
    return PopScope(
      canPop: !_installing,
      child: AlertDialog(
        title: Text('Covey ${widget.version} is available'),
        content: _installing
            ? Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(widget.progress),
                  const SizedBox(height: 12),
                  const LinearProgressIndicator(),
                ],
              )
            : _message != null || widget.notes.isEmpty
            ? Text(_message ?? 'Download and install the $size MiB update?')
            : SizedBox(
                width: 420,
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text('Download and install the $size MiB update?'),
                    const SizedBox(height: 8),
                    Flexible(
                      key: const ValueKey('update-release-notes'),
                      child: ChangelogView(
                        releases: widget.notes,
                        shrink: true,
                      ),
                    ),
                  ],
                ),
              ),
        actions: [
          if (!_installing)
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: Text(_message == null ? 'Later' : 'Close'),
            ),
          if (!_installing && _message == null)
            FilledButton(
              onPressed: _download,
              child: const Text('Download and install'),
            ),
        ],
      ),
    );
  }
}
