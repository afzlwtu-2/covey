// "Move to project…": picks another folder for a chat, which goes on there with its history, requests and saved answers.
import 'package:material_ui/material_ui.dart';

import 'chat_client.dart';
import 'chat_new.dart' show FolderPicker;
import 'folder_chat_tile.dart' show isHomeDirectory, isQuickChatPath;

/// Background chats belong to their parent's folder, a worktree holds the chat's changes, and a
/// chat that was handed over goes on in its successor.
bool canMoveChat(Map<String, dynamic> info) =>
    ['parent', 'worktree', 'next'].every((k) => '${info[k] ?? ''}'.isEmpty);

/// Throws a [ChatError] the owner can read when the chat cannot move now.
Future<void> moveChatToProject(
  BuildContext context,
  ChatClient client,
  String? host,
  Map<String, dynamic> info,
) async {
  // Said before the owner looks for the folder.
  if (const {'starting', 'working', 'waiting'}.contains(info['status'])) {
    throw ChatError(
      'busy',
      'The chat is still working. Stop it or wait until it has finished, then move it.',
    );
  }
  final overview = await client.overview(host);
  if (!context.mounted) return;
  final home = '${overview['home'] ?? ''}', here = '${info['cwd'] ?? ''}';
  final picked = await showModalBottomSheet<String>(
    context: context,
    isScrollControlled: true,
    showDragHandle: true,
    builder: (_) => FolderPicker(
      client: client,
      host: host,
      homeDir: home.isEmpty ? null : home,
      quick: false,
      title: 'Move to project',
      recent: [
        for (final r in (overview['recent'] as List?) ?? const [])
          if ('$r' != here &&
              !isHomeDirectory('$r', home) &&
              !isQuickChatPath('$r'))
            '$r',
      ],
    ),
  );
  if (picked == null) return;
  try {
    await client.move(host, '${info['id']}', picked);
  } on ChatError catch (e) {
    if (e.code != 'not_found' && e.code != '404') rethrow;
    throw ChatError(
      'old_covey',
      'The chat’s device needs a newer Covey to move chats.',
    );
  }
}
