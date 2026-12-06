/// What a screen last loaded, kept per core while the app runs.
///
/// A screen opens with this and refreshes quietly behind it. Progress
/// indicators are for work the user started: a manual connection, a saved
/// change, a transfer, a backup or a restore.
class ScreenCache {
  static final _values = Expando<Map<String, Object>>('screenCache');

  static T? read<T extends Object>(Object core, String key) {
    final value = _values[core]?[key];
    return value is T ? value : null;
  }

  static void write(Object core, String key, Object value) =>
      (_values[core] ??= {})[key] = value;
}
