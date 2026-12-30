// Appearance extensions supply the theme picker, palette factory and optional editor in one place.
import 'dart:convert';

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

  static ThemePack? imported;
  static void loadPack(String? raw) {
    imported = null;
    if (raw == null || raw.isEmpty) return;
    try {
      imported = ThemePack.parse(raw);
    } on FormatException {
      /* Use System if a saved theme cannot be read. */
    }
  }

  static List<ThemePlugin> get all => [...builtins, ?imported?.plugin];
  static final builtins = [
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

/// Imported themes are bounded data. They never load code, fonts or network assets.
class ThemePack {
  const ThemePack(this.label, this.seed);
  final String label;
  final Color seed;
  static ThemePack parse(String raw) {
    if (raw.length > 1024) throw const FormatException('Theme is too large.');
    final v = jsonDecode(raw);
    if (v is! Map ||
        v['version'] != 1 ||
        v.length != 3 ||
        v['name'] is! String ||
        v['seed'] is! String) {
      throw const FormatException('Expected a version 1 Covey theme.');
    }
    final name = (v['name'] as String).trim();
    final color = v['seed'] as String;
    if (name.isEmpty ||
        name.length > 32 ||
        RegExp(r'[\x00-\x1F]').hasMatch(name) ||
        !RegExp(r'^#[a-fA-F0-9]{6}$').hasMatch(color)) {
      throw const FormatException(
        'Use a short theme name and a six-digit color.',
      );
    }
    return ThemePack(
      name,
      Color(0xff000000 | int.parse(color.substring(1), radix: 16)),
    );
  }

  ThemePlugin get plugin => ThemePlugin(
    'pack',
    label,
    ThemeMode.system,
    light: (_) => ThemeData(
      colorScheme: ColorScheme.fromSeed(seedColor: seed),
      useMaterial3: true,
    ),
    dark: (_, _) => ThemeData(
      colorScheme: ColorScheme.fromSeed(
        seedColor: seed,
        brightness: Brightness.dark,
      ),
      useMaterial3: true,
    ),
  );
}
