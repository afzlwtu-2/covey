/// Shared modal sheet, confirmation dialog, text prompt dialog, and auto-dismissing notice helpers enforcing Covey's UI/UX rules in one place.
library;

import 'package:flutter/services.dart';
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

/// Shared hardware-keyboard Enter handler for text boxes across Covey:
/// - Plain Enter / Numpad Enter submits via [onSubmit] (unless IME composition is active).
/// - Shift+Enter inserts a newline at the current selection (when [allowNewline] is true).
/// - Ctrl/Alt/Meta combos and Covey's on-screen keyboard text input pass through untouched.
KeyEventResult handleEnterSubmitKey(
  KeyEvent event, {
  required TextEditingController controller,
  required VoidCallback onSubmit,
  bool allowNewline = true,
}) {
  if (event is KeyUpEvent) return KeyEventResult.ignored;
  final key = event.logicalKey;
  if (key != LogicalKeyboardKey.enter &&
      key != LogicalKeyboardKey.numpadEnter) {
    return KeyEventResult.ignored;
  }
  final keys = HardwareKeyboard.instance;
  if (keys.isShiftPressed &&
      !keys.isControlPressed &&
      !keys.isAltPressed &&
      !keys.isMetaPressed) {
    if (!allowNewline) return KeyEventResult.handled;
    final v = controller.value;
    final sel = v.selection.isValid
        ? v.selection
        : TextSelection.collapsed(offset: v.text.length);
    controller.value = v.replaced(
      TextRange(start: sel.start, end: sel.end),
      '\n',
    );
    return KeyEventResult.handled;
  }
  if (keys.isControlPressed || keys.isAltPressed || keys.isMetaPressed) {
    return KeyEventResult.ignored;
  }
  final composing = controller.value.composing;
  if (composing.isValid && !composing.isCollapsed) {
    return KeyEventResult.ignored;
  }
  if (event is KeyDownEvent) onSubmit();
  return KeyEventResult.handled;
}

/// Owns a [FocusNode] wired with [handleEnterSubmitKey] so any multiline or single-line
/// [TextField] submits on hardware Enter and inserts a newline on Shift+Enter.
class EnterSubmitField extends StatefulWidget {
  const EnterSubmitField({
    super.key,
    required this.controller,
    required this.onSubmit,
    required this.builder,
    this.focusNode,
    this.allowNewline = true,
  });

  final TextEditingController controller;
  final VoidCallback onSubmit;
  final Widget Function(BuildContext context, FocusNode focusNode) builder;
  final FocusNode? focusNode;
  final bool allowNewline;

  @override
  State<EnterSubmitField> createState() => _EnterSubmitFieldState();
}

class _EnterSubmitFieldState extends State<EnterSubmitField> {
  FocusNode? _owned;

  FocusNode get _node => widget.focusNode ?? (_owned ??= FocusNode());

  @override
  void initState() {
    super.initState();
    _attach();
  }

  @override
  void didUpdateWidget(covariant EnterSubmitField oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.focusNode != widget.focusNode) {
      oldWidget.focusNode?.onKeyEvent = null;
      _attach();
    }
  }

  void _attach() {
    _node.onKeyEvent = (_, event) => handleEnterSubmitKey(
      event,
      controller: widget.controller,
      onSubmit: widget.onSubmit,
      allowNewline: widget.allowNewline,
    );
  }

  @override
  void dispose() {
    if (widget.focusNode != null) {
      widget.focusNode!.onKeyEvent = null;
    }
    _owned?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => widget.builder(context, _node);
}
