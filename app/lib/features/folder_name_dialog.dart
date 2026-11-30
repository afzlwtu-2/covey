import 'package:material_ui/material_ui.dart';

class FolderNameDialog extends StatefulWidget {
  const FolderNameDialog({super.key});
  @override
  State<FolderNameDialog> createState() => _FolderNameDialogState();
}

class _FolderNameDialogState extends State<FolderNameDialog> {
  final controller = TextEditingController();
  String? error;
  @override
  void dispose() {
    controller.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: const Text('New folder'),
    content: TextField(
      controller: controller,
      autofocus: true,
      decoration: InputDecoration(labelText: 'Folder name', errorText: error),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        onPressed: () {
          final name = controller.text.trim();
          if (name.isEmpty ||
              name == '.' ||
              name == '..' ||
              name.contains(RegExp(r'[/\\\x00]'))) {
            setState(
              () => error = 'Enter a folder name without path separators',
            );
            return;
          }
          Navigator.pop(context, name);
        },
        child: const Text('Create'),
      ),
    ],
  );
}

/// A one-field prompt that owns its controller, so the field stays valid
/// through the dialog's closing animation. Pops the trimmed text or null.
class TextPromptDialog extends StatefulWidget {
  const TextPromptDialog({
    super.key,
    required this.title,
    required this.label,
    this.initial = '',
    this.action = 'OK',
    this.selectStem = false,
    this.allowEmpty = false,
  });
  final String title, label, initial, action;

  /// Preselect the name before its extension, as file managers do.
  final bool selectStem;

  /// Pop an empty string for an empty field; Cancel still pops null.
  final bool allowEmpty;

  @override
  State<TextPromptDialog> createState() => _TextPromptDialogState();
}

class _TextPromptDialogState extends State<TextPromptDialog> {
  late final controller = TextEditingController(text: widget.initial);

  @override
  void initState() {
    super.initState();
    final dot = widget.initial.lastIndexOf('.');
    controller.selection = TextSelection(
      baseOffset: 0,
      extentOffset: widget.selectStem && dot > 0 ? dot : widget.initial.length,
    );
  }

  @override
  void dispose() {
    controller.dispose();
    super.dispose();
  }

  void submit() {
    final value = controller.text.trim();
    Navigator.pop(context, value.isEmpty && !widget.allowEmpty ? null : value);
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text(widget.title),
    content: TextField(
      key: const ValueKey('file-name-field'),
      controller: controller,
      autofocus: true,
      decoration: InputDecoration(labelText: widget.label),
      onSubmitted: (_) => submit(),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: const Text('Cancel'),
      ),
      FilledButton(
        key: const ValueKey('file-name-ok'),
        onPressed: submit,
        child: Text(widget.action),
      ),
    ],
  );
}
