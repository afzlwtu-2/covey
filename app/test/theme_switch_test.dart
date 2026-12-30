// Switching between any two themes, imported ones included, animates without errors.
import 'package:covey/features/appearance.dart';
import 'package:covey/features/theme_plugins.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

void main() {
  ThemeData theme(ThemePlugin p) =>
      p.dark?.call(p.id, AmoledStyleConfig.defaults()) ??
      p.light?.call(true) ??
      ThemeData(
        brightness: p.id == 'light' ? Brightness.light : Brightness.dark,
        useMaterial3: true,
      );

  testWidgets('every theme can follow every other one', (tester) async {
    ThemePlugin.loadPack('{"version":1,"name":"Ocean","seed":"#1E88E5"}');
    addTearDown(() => ThemePlugin.loadPack(null));
    final all = [
      ...ThemePlugin.all,
      ThemePlugin(
        'pack-light',
        '',
        ThemeMode.light,
        light: ThemePlugin.imported!.plugin.light,
      ),
    ];
    Future<void> show(ThemePlugin p) => tester.pumpWidget(
      MaterialApp(
        themeAnimationDuration: Duration.zero,
        theme: theme(p),
        home: Scaffold(
          appBar: AppBar(title: const Text('Title')),
          body: ListView(
            children: [
              const ListTile(title: Text('Row'), subtitle: Text('Detail')),
              FilledButton(onPressed: () {}, child: const Text('Filled')),
              FilledButton.tonal(onPressed: () {}, child: const Text('Tonal')),
              OutlinedButton(onPressed: () {}, child: const Text('Outlined')),
              ElevatedButton(onPressed: () {}, child: const Text('Elevated')),
              TextButton(onPressed: () {}, child: const Text('Text')),
              const Chip(label: Text('Chip')),
              const TextField(decoration: InputDecoration(labelText: 'Label')),
              SwitchListTile(
                value: true,
                onChanged: (_) {},
                title: const Text('Switch'),
              ),
              SegmentedButton(
                segments: const [ButtonSegment(value: 1, label: Text('One'))],
                selected: const {1},
              ),
            ],
          ),
          bottomNavigationBar: NavigationBar(
            destinations: const [
              NavigationDestination(icon: Icon(Icons.home), label: 'Home'),
              NavigationDestination(icon: Icon(Icons.folder), label: 'Files'),
            ],
          ),
        ),
      ),
    );
    final failed = <String>[];
    for (final from in all) {
      for (final to in all) {
        await show(from);
        await tester.pumpAndSettle();
        await show(to);
        for (var i = 0; i < 4; i++) {
          await tester.pump(const Duration(milliseconds: 60));
        }
        await tester.pumpAndSettle();
        if (tester.takeException() != null) failed.add('${from.id} → ${to.id}');
        await tester.pumpWidget(const SizedBox());
        tester.takeException();
      }
    }
    expect(failed, isEmpty);
  });
}
