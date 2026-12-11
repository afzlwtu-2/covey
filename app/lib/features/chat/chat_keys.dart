// tmux-style keys for the Agents tab on a hardware keyboard: Ctrl+B prefix commands, Ctrl+D close and the chat picker.

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import 'agents_style.dart';

/// What a key sequence asks the Agents tab to do.
enum ChatKey { next, previous, last, create, pick, close, jump, help }

/// One command, with the chat number for [ChatKey.jump].
class ChatKeyCommand {
  const ChatKeyCommand(this.key, [this.index]);
  final ChatKey key;
  final int? index;

  @override
  String toString() => index == null ? key.name : '${key.name}($index)';
}

/// The commands the prefix offers, for the hint strip and the wiki.
const chatPrefixHelp = [
  ('n', 'next'),
  ('p', 'previous'),
  ('l', 'last'),
  ('c', 'new'),
  ('w', 'chats'),
  ('0–9', 'chat #'),
  ('d', 'close'),
  ('?', 'help'),
];

/// Reads tmux's keys on a hardware keyboard while [active] is true: Ctrl+B arms the prefix,
/// the next key runs its command and never reaches the composer, and Ctrl+D closes the open
/// chat when the focused text box is empty (as it ends a shell on an empty line).
class ChatPrefixKeys {
  ChatPrefixKeys({
    required this.active,
    required this.onCommand,
    required this.chatOpen,
  });

  /// True while the Agents tab, or a chat it opened, is the screen in front.
  final bool Function() active;

  /// True while a chat (or New chat) is open, so Ctrl+D has something to close.
  final bool Function() chatOpen;
  final void Function(ChatKeyCommand) onCommand;

  /// True between Ctrl+B and the next key; the tab shows the hint strip meanwhile.
  final armed = ValueNotifier<bool>(false);

  /// Keys whose press was taken here, so their release is taken too.
  final _taken = <PhysicalKeyboardKey>{};
  bool _attached = false;

  void attach() {
    if (_attached) return;
    _attached = true;
    HardwareKeyboard.instance.addHandler(handle);
  }

  void dispose() {
    if (_attached) HardwareKeyboard.instance.removeHandler(handle);
    _attached = false;
    armed.dispose();
  }

  static final _modifiers = {
    ...LogicalKeyboardKey.expandSynonyms({
      LogicalKeyboardKey.control,
      LogicalKeyboardKey.shift,
      LogicalKeyboardKey.alt,
      LogicalKeyboardKey.meta,
    }),
    LogicalKeyboardKey.control,
    LogicalKeyboardKey.shift,
    LogicalKeyboardKey.alt,
    LogicalKeyboardKey.meta,
    LogicalKeyboardKey.capsLock,
    LogicalKeyboardKey.fn,
  };

  static const _digits = [
    LogicalKeyboardKey.digit0,
    LogicalKeyboardKey.digit1,
    LogicalKeyboardKey.digit2,
    LogicalKeyboardKey.digit3,
    LogicalKeyboardKey.digit4,
    LogicalKeyboardKey.digit5,
    LogicalKeyboardKey.digit6,
    LogicalKeyboardKey.digit7,
    LogicalKeyboardKey.digit8,
    LogicalKeyboardKey.digit9,
  ];

  /// A [HardwareKeyboard] handler (public for tests).
  bool handle(KeyEvent e) {
    if (e is KeyUpEvent) return _taken.remove(e.physicalKey);
    if (_modifiers.contains(e.logicalKey)) return false;
    if (e is KeyRepeatEvent) return _taken.contains(e.physicalKey);
    if (!active()) {
      armed.value = false;
      return false;
    }
    final hw = HardwareKeyboard.instance;
    final ctrlOnly =
        hw.isControlPressed && !hw.isAltPressed && !hw.isMetaPressed;
    final key = e.logicalKey;
    if (armed.value) {
      armed.value = false;
      _taken.add(e.physicalKey);
      final cmd = _command(e);
      if (cmd != null) onCommand(cmd);
      // Like tmux, an unbound key after the prefix does nothing at all.
      return true;
    }
    if (ctrlOnly && !hw.isShiftPressed && key == LogicalKeyboardKey.keyB) {
      _taken.add(e.physicalKey);
      armed.value = true;
      return true;
    }
    if (ctrlOnly &&
        !hw.isShiftPressed &&
        key == LogicalKeyboardKey.keyD &&
        chatOpen() &&
        focusedTextIsEmpty()) {
      _taken.add(e.physicalKey);
      onCommand(const ChatKeyCommand(ChatKey.close));
      return true;
    }
    return false;
  }

  ChatKeyCommand? _command(KeyEvent e) {
    final key = e.logicalKey;
    final ch = e.character;
    if (ch == '?' ||
        (key == LogicalKeyboardKey.slash &&
            HardwareKeyboard.instance.isShiftPressed)) {
      return const ChatKeyCommand(ChatKey.help);
    }
    final digit = _digits.indexOf(key);
    if (digit >= 0) return ChatKeyCommand(ChatKey.jump, digit);
    final numpad = key.keyId - LogicalKeyboardKey.numpad0.keyId;
    if (numpad >= 0 && numpad <= 9) return ChatKeyCommand(ChatKey.jump, numpad);
    return switch (key) {
      LogicalKeyboardKey.keyN => const ChatKeyCommand(ChatKey.next),
      LogicalKeyboardKey.keyP => const ChatKeyCommand(ChatKey.previous),
      LogicalKeyboardKey.keyL => const ChatKeyCommand(ChatKey.last),
      LogicalKeyboardKey.keyC => const ChatKeyCommand(ChatKey.create),
      LogicalKeyboardKey.keyW => const ChatKeyCommand(ChatKey.pick),
      LogicalKeyboardKey.keyS => const ChatKeyCommand(ChatKey.pick),
      LogicalKeyboardKey.keyD => const ChatKeyCommand(ChatKey.close),
      LogicalKeyboardKey.keyX => const ChatKeyCommand(ChatKey.close),
      _ => null,
    };
  }

  /// True unless a text box with text in it has the focus.
  static bool focusedTextIsEmpty() {
    final ctx = FocusManager.instance.primaryFocus?.context;
    if (ctx == null) return true;
    final editable = ctx is StatefulElement && ctx.state is EditableTextState
        ? ctx.state as EditableTextState
        : ctx.findAncestorStateOfType<EditableTextState>();
    return editable == null || editable.textEditingValue.text.isEmpty;
  }
}

/// The strip shown while the prefix waits for its key.
class ChatPrefixHint extends StatelessWidget {
  const ChatPrefixHint({super.key, required this.armed, this.bottom = 12});
  final ValueListenable<bool> armed;

  /// Room left below the strip (the list keeps its New chat button clear).
  final double bottom;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return ValueListenableBuilder<bool>(
      valueListenable: armed,
      builder: (context, on, _) {
        if (!on) return const SizedBox.shrink();
        return Align(
          alignment: Alignment.bottomCenter,
          child: Padding(
            padding: EdgeInsets.fromLTRB(12, 0, 12, bottom),
            child: Material(
              key: const ValueKey('chat-prefix-hint'),
              elevation: 6,
              color: p.card,
              shape: RoundedRectangleBorder(
                borderRadius: BorderRadius.circular(10),
                side: BorderSide(color: p.primary.withValues(alpha: 0.6)),
              ),
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 8,
                ),
                child: Text.rich(
                  TextSpan(
                    children: [
                      TextSpan(
                        text: 'Ctrl+B  ',
                        style: TextStyle(
                          color: p.primary,
                          fontWeight: FontWeight.w700,
                        ),
                      ),
                      for (final (i, (k, what)) in chatPrefixHelp.indexed) ...[
                        if (i > 0)
                          TextSpan(
                            text: '  ·  ',
                            style: TextStyle(color: p.tertiary),
                          ),
                        TextSpan(
                          text: k,
                          style: TextStyle(
                            color: p.foreground,
                            fontWeight: FontWeight.w700,
                            fontFamily: 'monospace',
                          ),
                        ),
                        TextSpan(
                          text: ' $what',
                          style: TextStyle(color: p.muted),
                        ),
                      ],
                    ],
                  ),
                  style: const TextStyle(fontSize: 12.5),
                  textAlign: TextAlign.center,
                ),
              ),
            ),
          ),
        );
      },
    );
  }
}

/// A chat the picker offers.
class ChatPickEntry {
  const ChatPickEntry({
    required this.title,
    required this.detail,
    required this.status,
    this.current = false,
  });
  final String title;
  final String detail;
  final String status;
  final bool current;
}

/// tmux's choose-tree for chats: type to filter, arrows and Enter (or a tap) to open, 0–9 when
/// the filter is empty. Returns the index into [entries], or null.
Future<int?> showChatPicker(BuildContext context, List<ChatPickEntry> entries) {
  return showDialog<int>(
    context: context,
    builder: (_) => _ChatPicker(entries: entries),
  );
}

class _ChatPicker extends StatefulWidget {
  const _ChatPicker({required this.entries});
  final List<ChatPickEntry> entries;

  @override
  State<_ChatPicker> createState() => _ChatPickerState();
}

class _ChatPickerState extends State<_ChatPicker> {
  final _filter = TextEditingController();
  final _scroll = ScrollController();
  late int _at = widget.entries.indexWhere((e) => e.current).clamp(0, 1 << 30);

  List<int> get _shown {
    final q = _filter.text.trim().toLowerCase();
    return [
      for (var i = 0; i < widget.entries.length; i++)
        if (q.isEmpty ||
            widget.entries[i].title.toLowerCase().contains(q) ||
            widget.entries[i].detail.toLowerCase().contains(q))
          i,
    ];
  }

  @override
  void dispose() {
    _filter.dispose();
    _scroll.dispose();
    super.dispose();
  }

  KeyEventResult _key(FocusNode _, KeyEvent e) {
    if (e is KeyUpEvent) return KeyEventResult.ignored;
    final shown = _shown;
    final pos = shown.indexOf(_at);
    void move(int by) {
      if (shown.isEmpty) return;
      final next =
          ((pos < 0 ? 0 : pos + by) % shown.length + shown.length) %
          shown.length;
      setState(() => _at = shown[next]);
      _reveal(next);
    }

    switch (e.logicalKey) {
      case LogicalKeyboardKey.arrowDown:
        move(1);
        return KeyEventResult.handled;
      case LogicalKeyboardKey.arrowUp:
        move(-1);
        return KeyEventResult.handled;
      case LogicalKeyboardKey.enter || LogicalKeyboardKey.numpadEnter:
        if (pos >= 0) {
          Navigator.pop(context, _at);
        } else if (shown.isNotEmpty) {
          Navigator.pop(context, shown.first);
        }
        return KeyEventResult.handled;
    }
    if (_filter.text.isEmpty) {
      final d = (e.character ?? '').codeUnits;
      if (d.length == 1 && d[0] >= 0x30 && d[0] <= 0x39) {
        final i = d[0] - 0x30;
        if (i < widget.entries.length) Navigator.pop(context, i);
        return KeyEventResult.handled;
      }
    }
    return KeyEventResult.ignored;
  }

  void _reveal(int row) {
    if (!_scroll.hasClients) return;
    const h = 56.0;
    final top = row * h;
    final pos = _scroll.position;
    if (top < pos.pixels) {
      _scroll.jumpTo(top);
    } else if (top + h > pos.pixels + pos.viewportDimension) {
      _scroll.jumpTo(top + h - pos.viewportDimension);
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final shown = _shown;
    return Dialog(
      key: const ValueKey('chat-picker'),
      insetPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 24),
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 560, maxHeight: 520),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 4),
              child: Focus(
                onKeyEvent: _key,
                child: TextField(
                  key: const ValueKey('chat-picker-filter'),
                  controller: _filter,
                  autofocus: true,
                  decoration: const InputDecoration(
                    hintText: 'Find a chat',
                    prefixIcon: Icon(Icons.search),
                    isDense: true,
                  ),
                  onChanged: (_) => setState(() {
                    final s = _shown;
                    if (!s.contains(_at) && s.isNotEmpty) _at = s.first;
                  }),
                ),
              ),
            ),
            Flexible(
              child: shown.isEmpty
                  ? Padding(
                      padding: const EdgeInsets.all(24),
                      child: Text(
                        widget.entries.isEmpty
                            ? 'No chats yet.'
                            : 'No chat matches.',
                        textAlign: TextAlign.center,
                        style: TextStyle(color: p.muted),
                      ),
                    )
                  : ListView.builder(
                      controller: _scroll,
                      shrinkWrap: true,
                      itemExtent: 56,
                      itemCount: shown.length,
                      itemBuilder: (context, row) {
                        final i = shown[row];
                        final e = widget.entries[i];
                        final at = i == _at;
                        return ListTile(
                          key: ValueKey('chat-picker-$i'),
                          dense: true,
                          selected: at,
                          selectedTileColor: p.primary.withValues(alpha: 0.12),
                          leading: SizedBox(
                            width: 22,
                            child: Text(
                              i < 10 ? '$i' : '',
                              textAlign: TextAlign.right,
                              style: TextStyle(
                                fontFamily: 'monospace',
                                fontWeight: FontWeight.w700,
                                color: p.tertiary,
                              ),
                            ),
                          ),
                          minLeadingWidth: 22,
                          title: Text(
                            e.title,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(
                              fontWeight: e.current
                                  ? FontWeight.w700
                                  : FontWeight.w500,
                            ),
                          ),
                          subtitle: Text(
                            e.detail,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          trailing: e.status.isEmpty
                              ? null
                              : Text(
                                  e.status,
                                  style: TextStyle(
                                    fontSize: 11.5,
                                    color: e.status == 'waiting'
                                        ? p.warning
                                        : e.status == 'error'
                                        ? p.danger
                                        : p.tertiary,
                                  ),
                                ),
                          onTap: () => Navigator.pop(context, i),
                        );
                      },
                    ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 10),
              child: Text(
                '↑↓ move · Enter open · 0–9 jump · Esc close',
                style: TextStyle(fontSize: 11.5, color: p.tertiary),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
