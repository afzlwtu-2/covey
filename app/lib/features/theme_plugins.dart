// Appearance extensions supply the theme picker, palette factory and optional editor in one place.
import 'package:material_ui/material_ui.dart';

import 'appearance.dart';
import 'amoled_editor.dart';
import 'matte_editor.dart';
import 'circuit_theme.dart';

typedef ThemeEditor = Future<void> Function(BuildContext, ThemeBindings);

class ThemeBindings {
  const ThemeBindings({
    required this.matteItems,
    required this.matteNight,
    required this.amoled,
    required this.circuit,
    required this.saveMatte,
    required this.saveAmoled,
    required this.saveCircuit,
  });
  final List<MatteArtItem> matteItems;
  final bool matteNight;
  final AmoledStyleConfig amoled;
  final CircuitConfig circuit;
  final Future<void> Function(List<MatteArtItem>, bool) saveMatte;
  final Future<void> Function(AmoledStyleConfig) saveAmoled;
  final ValueChanged<CircuitConfig> saveCircuit;
}

class ThemePlugin {
  const ThemePlugin(
    this.id,
    this.label,
    this.mode, {
    this.editor,
    this.light,
    this.dark,
  });
  final String id, label;
  final ThemeMode mode;
  final ThemeEditor? editor;
  final ThemeData Function(bool night)? light;
  final ThemeData Function(String id, AmoledStyleConfig config)? dark;

  static final all = [
    const ThemePlugin('system', 'System theme', ThemeMode.system),
    const ThemePlugin('light', 'Light', ThemeMode.light),
    const ThemePlugin('dark', 'Dark', ThemeMode.dark),
    ThemePlugin(
      'amoled',
      'AMOLED',
      ThemeMode.dark,
      dark: (id, config) => amoledTheme(id, config: config),
      editor: (context, b) => Navigator.of(context).push<void>(
        MaterialPageRoute(
          builder: (_) =>
              AmoledThemeEditor(initialConfig: b.amoled, onSave: b.saveAmoled),
        ),
      ),
    ),
    ThemePlugin(
      'matte',
      'Matte',
      ThemeMode.light,
      light: (night) => mattePaperTheme(night: night),
      editor: (context, b) => Navigator.of(context).push<void>(
        MaterialPageRoute(
          builder: (_) => MatteThemeEditor(
            initialItems: b.matteItems,
            initialNight: b.matteNight,
            onSave: b.saveMatte,
          ),
        ),
      ),
    ),
    ThemePlugin(
      circuitAppearance,
      'Circuit',
      ThemeMode.dark,
      dark: (_, _) => circuitTheme(),
      editor: (context, b) async {
        await showCircuitOptions(
          context,
          config: b.circuit,
          onChanged: b.saveCircuit,
        );
      },
    ),
  ];

  static ThemePlugin resolve(String? id) => all.firstWhere(
    (plugin) => plugin.id == (id != null && isAmoledTheme(id) ? 'amoled' : id),
    orElse: () => all.first,
  );
}
