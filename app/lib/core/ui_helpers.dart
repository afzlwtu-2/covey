/// Shared modal sheet, confirmation dialog, text prompt dialog, and auto-dismissing notice helpers enforcing Covey's UI/UX rules in one place.
library;

import 'package:material_ui/material_ui.dart';

/// Shows a brief, self-dismissing notice (never persistent, never carrying an action).
void showCoveyNotice(
  BuildContext context,
  String message, {
  Duration duration = const Duration(seconds: 3),
}) {
  final messenger = ScaffoldMessenger.maybeOf(context);
  if (messenger == null) return;
  messenger.showSnackBar(
    SnackBar(
      content: Text(message),
      duration: duration > const Duration(seconds: 4)
          ? const Duration(seconds: 4)
          : duration,
    ),
  );
}

/// Opens a scrollable modal bottom sheet with consistent drag handle and keyboard insets.
Future<T?> showCoveySheet<T>(
  BuildContext context, {
  required WidgetBuilder builder,
  bool showDragHandle = true,
  bool isScrollControlled = true,
}) => showModalBottomSheet<T>(
  context: context,
  showDragHandle: showDragHandle,
  isScrollControlled: isScrollControlled,
  builder: builder,
);

/// Standard confirmation dialog for destructive or hard-to-reverse actions.
Future<bool> showCoveyConfirm(
  BuildContext context, {
  required String title,
  required String message,
  required String confirmLabel,
  String cancelLabel = 'Cancel',
  bool destructive = false,
  Key? confirmKey,
}) async {
  final ok = await showDialog<bool>(
    context: context,
    builder: (d) {
      final scheme = Theme.of(d).colorScheme;
      return AlertDialog(
        title: Text(title),
        content: Text(message),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(d, false),
            child: Text(cancelLabel),
          ),
          FilledButton(
            key: confirmKey,
            style: destructive
                ? FilledButton.styleFrom(
                    backgroundColor: scheme.error,
                    foregroundColor: scheme.onError,
                  )
                : null,
            onPressed: () => Navigator.pop(d, true),
            child: Text(confirmLabel),
          ),
        ],
      );
    },
  );
  return ok == true;
}

/// Standard single-field text prompt dialog (e.g. new workspace, new profile group, rename).
Future<String?> showCoveyPrompt(
  BuildContext context, {
  required String title,
  String? hintText,
  String? helperText,
  String initialValue = '',
  String confirmLabel = 'Add',
  String cancelLabel = 'Cancel',
  Key? inputKey,
  Key? confirmKey,
}) async {
  final value = await showDialog<String>(
    context: context,
    builder: (d) => _CoveyPromptDialog(
      title: title,
      hintText: hintText,
      helperText: helperText,
      initialValue: initialValue,
      confirmLabel: confirmLabel,
      cancelLabel: cancelLabel,
      inputKey: inputKey,
      confirmKey: confirmKey,
    ),
  );
  if (value == null || value.isEmpty) return null;
  return value;
}

class _CoveyPromptDialog extends StatefulWidget {
  const _CoveyPromptDialog({
    required this.title,
    this.hintText,
    this.helperText,
    required this.initialValue,
    required this.confirmLabel,
    required this.cancelLabel,
    this.inputKey,
    this.confirmKey,
  });

  final String title;
  final String? hintText;
  final String? helperText;
  final String initialValue;
  final String confirmLabel;
  final String cancelLabel;
  final Key? inputKey;
  final Key? confirmKey;

  @override
  State<_CoveyPromptDialog> createState() => _CoveyPromptDialogState();
}

class _CoveyPromptDialogState extends State<_CoveyPromptDialog> {
  late final TextEditingController _ctl = TextEditingController(
    text: widget.initialValue,
  );

  @override
  void dispose() {
    _ctl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text(widget.title),
    content: TextField(
      key: widget.inputKey,
      controller: _ctl,
      autofocus: true,
      decoration: InputDecoration(
        hintText: widget.hintText,
        helperText: widget.helperText,
        helperMaxLines: 2,
      ),
      onSubmitted: (v) => Navigator.pop(context, v.trim()),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: Text(widget.cancelLabel),
      ),
      FilledButton(
        key: widget.confirmKey,
        onPressed: () => Navigator.pop(context, _ctl.text.trim()),
        child: Text(widget.confirmLabel),
      ),
    ],
  );
}
