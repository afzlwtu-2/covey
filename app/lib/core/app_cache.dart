// What the app last showed, kept by the Covey agent (`covey-core app-cache`) so a freshly started app shows its devices, routes and status at once and refreshes them behind.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'bridge.dart';

/// Reads the agent's copy once per process and batches writes to it.
class AppCache {
  AppCache._(this.core);

  final CoreBridge core;
  static final _byCore = Expando<AppCache>('appCache');

  static AppCache of(CoreBridge core) =>
      _byCore[core] ?? (_byCore[core] = AppCache._(core));

  Future<Map<String, dynamic>>? _read;
  final _pending = <String, Object?>{};
  bool _queued = false;

  /// Every remembered value by key (empty when the agent has none or is too old).
  Future<Map<String, dynamic>> read() => _read ??= () async {
    // The file itself first: no process to start, and no wait for a starting agent.
    final c = core;
    if (c is LocalCore) {
      try {
        await c.prepare();
        final raw = jsonDecode(
          await File('${c.stateDir}/cache/app-cache.json').readAsString(),
        );
        if (raw is Map) {
          return <String, dynamic>{
            for (final e in raw.entries)
              if (e.value is Map) '${e.key}': (e.value as Map)['value'],
          };
        }
      } catch (_) {}
    }
    try {
      final r = await core.run(['app-cache']);
      if (r is! Map) return <String, dynamic>{};
      return <String, dynamic>{
        for (final e in r.entries)
          if (e.value is Map) '${e.key}': (e.value as Map)['value'],
      };
    } catch (_) {
      return <String, dynamic>{};
    }
  }();

  /// Remembers [value] under [key]; the values put in one go are sent together.
  void put(String key, Object? value) {
    _pending[key] = value;
    if (_queued) return;
    _queued = true;
    scheduleMicrotask(() => unawaited(flush()));
  }

  Future<void> flush() async {
    _queued = false;
    if (_pending.isEmpty) return;
    final batch = Map<String, Object?>.from(_pending);
    _pending.clear();
    try {
      await core.run(['app-cache', 'put', '-'], input: jsonEncode(batch));
    } catch (_) {
      // An older agent has no cache: the app just loads as before.
    }
  }
}
