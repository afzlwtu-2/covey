// Which links (ways to reach other devices besides the local network) a device has: Covey's own three when their add-ons are on, and those of plugins with their names. Told by the add-on list.
import 'bridge.dart';

/// Covey's own links that are add-ons.
const addonLinks = ['tailnet', 'wireguard', 'relay'];

class DeviceLinks {
  DeviceLinks._();
  static final _devices = Expando<DeviceLinks>();
  static DeviceLinks of(CoreBridge core) => _devices[core] ??= DeviceLinks._();

  /// The add-ons that are on; null until the list was read, and then nothing is ruled out.
  Set<String>? enabled;

  /// The links of installed plugins: ID to name.
  Map<String, String> plugins = const {};

  bool has(String id) =>
      enabled == null || enabled!.contains(id) || plugins.containsKey(id);
}

final _names = <String, String>{};

/// Remembers what plugins call their links, for screens that only have a link's ID.
void nameLinks(Map<String, String> plugins) => _names.addAll(plugins);

/// What a plugin calls its link; null for Covey's own and unknown ones.
String? pluginLinkName(Object? id) => _names[id];
