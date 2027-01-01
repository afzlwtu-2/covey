/// One agent chat: its timeline (messages, thoughts, tool steps with diffs, plans), a step viewer (beside the chat on wide screens, a sheet on phones), a dock for the agent's permissions and questions, the header with status, usage and menu, the composer with its compact settings row, and (Android) the browser pane above the timeline with feedback to the chat.
library;

import 'dart:async';
import 'dart:io'
    show
        Directory,
        File,
        FileSystemEntity,
        FileSystemEntityType,
        Platform,
        Process,
        ProcessStartMode;

import 'package:flutter/foundation.dart' show kIsWeb, visibleForTesting;
import 'package:flutter/rendering.dart';
import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../../core/bridge.dart';
import '../../core/debug_trace.dart';
import '../../core/formatters.dart' show shortPath;
import '../../core/ui_helpers.dart'
    show EnterSubmitField, handleEnterSubmitKey, plainError, showCoveyNotice;
import '../covey_keyboard.dart' show CoveyKeySink, CoveyKeyboardService;
import '../local_terminal.dart'
    show TerminalKeyboardConfig, coveyKeyboardKeyInset;
import '../keyboard_decoration.dart' show KeyboardLitBorder;
import '../markdown_viewer.dart';
import '../media_viewer.dart'
    show MediaItem, MediaKind, MediaUrls, mediaKindOf, openMedia;
import '../path_text.dart';
import '../peer_link_badge.dart';
import '../read_aloud.dart';
import '../remote_stream.dart'
    show RemoteFile, RemoteStreamServer, streamKeepDir;
import '../addons.dart';
import '../terminal_voice.dart' show saveVoiceLanguage;
import '../phone_files.dart' show FileManager;
import '../terminal_browser.dart';
import 'accounts_screen.dart' show showSigninDialog;
import 'agent_hub.dart' show HubSection, openAgentHub;
import 'agent_tiles.dart'
    show explicitModeLabel, knownModelsForTarget, mergeKnownModels;
import 'agents_style.dart';
import 'answer_timer.dart';
import 'background_chats.dart';
import 'chat_attachments.dart';
import 'chat_client.dart';
import 'chat_link_target.dart';
import 'chat_move.dart';
import 'chat_processes.dart';
import 'chat_requests.dart';

import 'chat_device_stats.dart';
import 'chat_controls.dart';
import 'chat_files.dart';
import 'chat_limits_panel.dart';
import 'chat_pair_editing.dart';
import 'chat_new.dart' show signinTargets;
import 'chat_queue.dart';
import 'chat_usage_panel.dart';
import 'compact_size.dart';
import '../covey_feedback.dart' show CoveyFeedbackScreen, feedbackMention;
import 'diff_view.dart';
import 'folder_chat_tile.dart' show isQuickChatInfo;
import 'hub_secrets.dart'
    show
        SecretWaitCard,
        credentialKindFor,
        hubErrorText,
        showCredentialEditor,
        unlockHubChat;
import 'live_voice.dart';
import 'markdown.dart';
import 'port_forward.dart';
import 'project_secrets_sheet.dart';
import 'provider_mark.dart';
import 'working_line.dart';
import 'keep_reading_place.dart';

/// Display name of a Covey host (null is this device).
typedef HostName = String Function(String? host);

/// Test hook replacing `xdg-open` when a local file link is tapped in chat on Linux.
@visibleForTesting
Future<void> Function(String path)? chatOpenLocalFileOverride;

/// Unsent messages per chat (host|id), kept while the app runs so switching chats, by tap or
/// by Ctrl+B n/p, never loses what was typed.
final _chatDrafts = <String, String>{};

/// Shows a chat. [onClose] is set when it fills a route; a split view leaves it null.
class ChatThreadView extends StatefulWidget {
  const ChatThreadView({
    super.key,
    this.core,
    required this.thread,
    required this.hostName,
    this.onClose,
    this.onDeleted,
    this.onMissing,
    this.deviceMode,
    this.stepWidth,
    this.onStepWidth,
    this.selfId,
    this.onOpenChat,
    this.fallbackKnownModels = const {},
  });

  /// Opens another chat of the same device (the one a switch to another agent started).
  final ValueChanged<Map<String, dynamic>>? onOpenChat;

  /// Fallback `known_models` merged from paired devices' overviews so sign-in and model
  /// pickers still list models & efforts before this device has run a first chat.
  final Map<String, dynamic> fallbackKnownModels;

  /// This device's ID: pages an agent opens for it (`covey operator open`) open here.
  final String? selfId;

  final ChatThread thread;

  final HostName hostName;

  /// This device's Covey (the browser pane keeps its address and choices in its settings).
  final CoreBridge? core;

  /// The answer mode a device's chats follow by default (attended or unattended), when known.
  final String? Function(String? host)? deviceMode;
  final VoidCallback? onClose;
  final VoidCallback? onDeleted;
  final VoidCallback? onMissing;

  /// The width of the step viewer beside the chat (wide screens), kept by the caller.
  final double? stepWidth;
  final ValueChanged<double>? onStepWidth;

  @override
  State<ChatThreadView> createState() => _ChatThreadViewState();
}

/// Whether wide windows show the requests beside the chat while any is open; the owner's last
/// choice, saved in the app settings (`chat_requests_panel`).
final chatRequestsPanel = ValueNotifier<bool>(true);

Future<void> _saveRequestsPanel(CoreBridge? core, bool on) async {
  chatRequestsPanel.value = on;
  if (core == null) return;
  try {
    await core.appSettings(update: {'chat_requests_panel': on ? '1' : '0'});
  } catch (e) {
    DebugTrace.logError(
      'Settings',
      'Could not save requests panel state',
      error: e,
    );
  }
}

/// Focus mode for every chat on this device: only the conversation, no tool runs, commands
/// or thoughts. Saved in the app settings (`chat_focus_mode`).
final chatFocusMode = ValueNotifier<bool>(false);
bool _chatFocusLoaded = false;

/// Applies saved chat focus and requests-panel settings from an `appSettings` map.
void applyChatThreadSettings(Map<String, dynamic> saved) {
  chatFocusMode.value = saved['chat_focus_mode'] == '1';
  chatRequestsPanel.value = saved['chat_requests_panel'] != '0';
  _chatFocusLoaded = true;
}

Future<void> _loadChatFocus(CoreBridge core) async {
  if (_chatFocusLoaded) return;
  try {
    applyChatThreadSettings(await core.appSettings());
  } catch (_) {}
}

Future<void> _saveChatFocus(CoreBridge? core, bool on) async {
  chatFocusMode.value = on;
  _chatFocusLoaded = true;
  if (core == null) return;
  try {
    await core.appSettings(update: {'chat_focus_mode': on ? '1' : '0'});
  } catch (e) {
    DebugTrace.logError('Settings', 'Could not save chat focus mode', error: e);
  }
}

class _ChatThreadViewState extends State<ChatThreadView> {
  final _input = TextEditingController();
  final _focus = FocusNode();
  // The timeline's scroll: it holds still while the newest turn grows and the owner reads above.
  final _reading = ReadingAnchor();
  ScrollController get _scroll => _reading.controller;
  bool _earlierAutoPaused = false;
  final _expanded = <String>{};
  final _selected = <String, Set<String>>{};
  final _other = <String, TextEditingController>{};
  AlignedTimer? _tick;
  bool _sending = false;
  String? _notice;

  /// Files waiting to go with the next message (uploaded to the chat's device at once).
  final _files = <PendingFile>[];

  /// The @ mention being typed: where its @ is and what follows it.
  ({int start, String query})? _mention;
  List<Map<String, dynamic>> _mentionHits = const [];
  int _mentionIndex = 0;

  /// A mention closed with Escape stays closed until the owner types elsewhere.
  String? _mentionClosed;
  Timer? _mentionTimer;

  /// The tool steps open beside the chat (wide screens): the last is shown, the ones before
  /// it are the subagents it was opened from.
  final _steps = <String>[];
  late double _stepWidth = widget.stepWidth ?? 520;
  late bool _stepSized = widget.stepWidth != null;

  /// Whether the chat is wide enough to show a step beside it.
  bool _sideBySide = false;

  ChatThread get t => widget.thread;
  ChatClient get client => t.client;
  bool get _projectSettings => t.info['project_settings'] == true;

  /// Reads this chat aloud while Read aloud is on for chats (Settings or the menu).
  ChatReader? _reader;

  /// Live mode (hands-free talk), while on.
  LiveVoice? _live;

  void _readAloudChanged() {
    final on =
        addonOn(widget.core, 'voice') &&
        ReadAloud.instance.config.value.chats &&
        _live == null;
    if (on && _reader == null) {
      _reader = ChatReader(t)..start();
    } else if (!on && _reader != null) {
      _reader!.stop();
      _reader = null;
    }
  }

  Future<void> _toggleReadAloud() async {
    final c = ReadAloud.instance.config.value;
    final next = c.copyWith(chats: !c.chats);
    await ReadAloud.instance.save(widget.core, next);
    // Turned on while the agent is idle: its last reply, so the owner hears it works.
    if (next.chats && !t.working) _reader?.readLast();
  }

  Future<void> _startLive() async {
    if (_live != null) return;
    FocusManager.instance.primaryFocus?.unfocus();
    _reader?.stop();
    _reader = null;
    final core = widget.core;
    final live = LiveVoice(
      thread: t,
      ears: liveEarsFor(
        core,
        transcribe: (audio, mime, language) =>
            client.transcribe(t.host, audio, mime: mime, language: language),
      ),
      language: CoveyKeyboardService.instance.keyConfig.value.voiceLanguage,
      onLanguage: core == null
          ? null
          : (code) => unawaited(saveVoiceLanguage(core, code)),
      send: (text) async {
        try {
          await client.prompt(t.host, t.id, text);
          if (mounted && _notice != null) setState(() => _notice = null);
          return true;
        } catch (e) {
          if (mounted) setState(() => _notice = agentsErrorText(e));
          return false;
        }
      },
      answer: _answer,
    );
    setState(() => _live = live);
    await live.begin();
  }

  Future<void> _endLive() async {
    final live = _live;
    if (live == null) return;
    setState(() => _live = null);
    await live.end();
    live.dispose();
    _readAloudChanged();
  }

  /// The sign-in's limits from its device's shared readout, for agents whose chats do not
  /// report them as they go.
  List<Map> _signinLimits = const [];

  /// Every sign-in's readout on the chat's device (the usage card and sign-ins sheet list them).
  List<Map<String, dynamic>> _quotas = const [];
  List<String> _profileGroups = const [];

  /// Whether the device's readout lists this chat's sign-in with its windows.
  bool get _quotasShowSignin => _quotas.any(
    (q) =>
        '${q['provider']}' == '${t.info['provider'] ?? ''}' &&
        '${q['account'] ?? ''}' == '${t.info['account'] ?? ''}' &&
        (q['limits'] as List?)?.isNotEmpty == true,
  );

  /// This chat's sign-in failed its last read with an expired sign-in.
  bool get _signedOut => _quotas.any(
    (q) =>
        q['signin'] == true &&
        '${q['provider']}' == '${t.info['provider'] ?? ''}' &&
        '${q['account'] ?? ''}' == '${t.info['account'] ?? ''}',
  );

  Future<void> _loadSigninLimits({bool refresh = false}) async {
    try {
      final read = await client.quotaRead(t.host, refresh: refresh);
      final quotas = read.quotas;
      if (mounted) {
        setState(() {
          _quotas = quotas;
          if (read.profileGroups.isNotEmpty) {
            _profileGroups = read.profileGroups;
          }
        });
      }
      final provider = '${t.info['provider'] ?? ''}';
      final account = '${t.info['account'] ?? ''}';
      for (final q in quotas) {
        if ('${q['provider']}' == provider &&
            '${q['account'] ?? ''}' == account) {
          final limits = [
            for (final l in (q['limits'] as List?) ?? const [])
              if (l is Map) l,
          ];
          if (mounted) setState(() => _signinLimits = limits);
          return;
        }
      }
    } catch (_) {}
  }

  Future<String?> _addProfileGroup(BuildContext sheetContext) async {
    final res = await ChatProfileActions.addGroup(
      sheetContext,
      client: client,
      host: t.host,
      currentGroups: normalizeProfileGroups(_profileGroups, _quotas),
    );
    if (res == null) return null;
    if (mounted) setState(() => _profileGroups = res.groups);
    return res.name;
  }

  Future<List<String>?> _moveProfileGroup(
    Map<String, dynamic> target,
    String group,
  ) async {
    try {
      final res = await ChatProfileActions.moveGroup(
        client: client,
        host: t.host,
        target: target,
        group: group,
      );
      if (!mounted) return res.profileGroups;
      setState(() {
        if (res.profileGroups.isNotEmpty) _profileGroups = res.profileGroups;
        _quotas = ChatProfileActions.withUpdatedGroup(
          _quotas,
          target,
          res.group,
        );
      });
      return res.profileGroups;
    } catch (e) {
      if (mounted) setState(() => _notice = agentsErrorText(e));
      return null;
    }
  }

  void _focusModeChanged() {
    t.focus = chatFocusMode.value;
    if (mounted) setState(() {});
  }

  @override
  void initState() {
    super.initState();
    final draft = _chatDrafts['${t.host}|${t.id}'];
    if (draft != null) {
      _input.value = TextEditingValue(
        text: draft,
        selection: TextSelection.collapsed(offset: draft.length),
      );
    }
    _typedText[_input] = _input.text;
    _focusComposer();
    t.addListener(_changed);
    t.focus = chatFocusMode.value;
    chatFocusMode.addListener(_focusModeChanged);
    CoveyKeyboardService.instance.keyConfig.addListener(_keyboardChoiceChanged);
    t.start();
    ReadAloud.instance.config.addListener(_readAloudChanged);
    _readAloudChanged();
    final core = widget.core;
    if (core != null) {
      unawaited(ReadAloud.instance.load(core));
      unawaited(_loadChatFocus(core));
      unawaited(loadChatStatsInterval(core));
    }
    _focus.addListener(_focusChanged);
    _focus.onKeyEvent = _composerKey;
    _input.addListener(_mentionChanged);
    _input.addListener(_typed);
    unawaited(_loadSigninLimits());
    _tick = AlignedTimer(const Duration(seconds: 1), () {
      // Countdowns (a waiting retry or quota check) move while idle too.
      final i = t.info;
      final counting =
          ((i['retrying'] as num?)?.toInt() ?? 0) > 0 ||
          ((i['quota_wait'] as num?)?.toInt() ?? 0) > 0;
      if (mounted && (t.working || counting)) setState(() {});
    });
    unawaited(client.action(t.host, t.id, 'read').catchError((_) {}));
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    // ModalRoute.of rebuilds this when another screen or a dialog covers the chat or leaves.
    final route = ModalRoute.of(context);
    t.setView(this, route?.isCurrent ?? true);
    final anim = route?.animation;
    if (!identical(_routeAnimation, anim)) {
      _routeAnimation?.removeStatusListener(_routeAnimationStatus);
      _routeAnimation = anim;
      _routeAnimation?.addStatusListener(_routeAnimationStatus);
    }
    _followHandoff();
  }

  @override
  void didUpdateWidget(ChatThreadView old) {
    super.didUpdateWidget(old);
    if (old.thread != widget.thread) {
      _removingChat = false;
      _woke = false;
      _focusComposer();
      old.thread.removeView(this);
      widget.thread.setView(this, ModalRoute.of(context)?.isCurrent ?? true);
      _earlierAutoPaused = false;
      unawaited(_endLive());
      _reader?.stop();
      _reader = null;
      _readAloudChanged();
      old.thread.removeListener(_changed);
      widget.thread.addListener(_changed);
      widget.thread.start();
      _followHandoff();
    }
  }

  bool _woke = false;
  int _handledComposerFocusRequest = 0;
  Animation<double>? _routeAnimation;

  EditableTextState? _composerEditable() {
    final ctx = _focus.context;
    if (ctx == null) return null;
    if (ctx is StatefulElement && ctx.state is EditableTextState) {
      return ctx.state as EditableTextState;
    }
    return ctx.findAncestorStateOfType<EditableTextState>();
  }

  void _ensureComposerSelection() {
    if (!_input.selection.isValid) {
      _input.selection = TextSelection.collapsed(offset: _input.text.length);
    }
  }

  void _focusComposer() {
    final thread = t;
    _handledComposerFocusRequest = thread.composerFocusRequest;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (!mounted ||
          t != thread ||
          t.openRequest != null ||
          !(ModalRoute.of(context)?.isCurrent ?? true)) {
        return;
      }
      _ensureComposerSelection();
      _focus.requestFocus();
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted && t == thread && _focus.hasFocus) {
          _ensureComposerSelection();
          _composerEditable()?.requestKeyboard();
        }
      });
    });
  }

  void _routeAnimationStatus(AnimationStatus status) {
    if (status == AnimationStatus.completed &&
        mounted &&
        t.openRequest == null &&
        (ModalRoute.of(context)?.isCurrent ?? true) &&
        !_focus.hasFocus) {
      final primary = FocusManager.instance.primaryFocus;
      final otherEditable = primary?.context
          ?.findAncestorStateOfType<EditableTextState>();
      if (otherEditable == null) {
        _focusComposer();
      }
    }
  }

  void _focusChanged() {
    // Covey's keyboard offers its Paste to this box first, for files and images.
    final keys = CoveyKeyboardService.instance;
    if (_focus.hasFocus) {
      keys.pasteFiles = _pasteFiles;
    } else if (keys.pasteFiles == _pasteFiles) {
      keys.pasteFiles = null;
    }
    if (mounted) setState(() {});
  }

  // ---- Browser pane (Android): the Workspace's page, shown above this chat ----

  /// The device's in-app browser exists on Android only.
  static bool get browserSupported => !kIsWeb && Platform.isAndroid;

  TerminalBrowserController? _browser;
  late final _browserKeys = _BrowserKeys(this);

  bool get _browserShown =>
      _browser != null && _browser!.open && !_browser!.hidden;

  TerminalBrowserController _browserController() {
    final existing = _browser;
    if (existing != null) return existing;
    final browser = TerminalBrowserController()..addListener(_browserChanged);
    return _browser = browser;
  }

  /// A keyboard switch (band button, settings, hardware keyboard) reaches the browser page too,
  /// as it does in the terminal: its fields type with the keyboard now in charge.
  void _keyboardChoiceChanged() {
    _browser?.useCoveyKeyboard(
      !CoveyKeyboardService.instance.keyConfig.value.useSystemKeyboard,
    );
  }

  /// Opens the pane (or hides a shown one). With [url] it opens that address.
  Future<void> _toggleBrowser({String? url}) async {
    final core = widget.core;
    if (!browserSupported || core == null) return;
    final browser = _browserController();
    final keys = CoveyKeyboardService.instance;
    browser.useCoveyKeyboard(!keys.useSystemKeyboard);
    if (url == null && _browserShown) {
      browser.hide();
      return;
    }
    final running = browser.open || browser.backgroundPage;
    await browser.show(core);
    if (url == null) return;
    if (!running) {
      // A new page starts at the address.
      browser.startUrl = url;
      return;
    }
    try {
      await browser.load(url);
    } on PlatformException catch (e) {
      _snack(e.message ?? '$e');
    }
  }

  void _browserChanged() {
    final browser = _browser;
    if (browser == null || !mounted) return;
    // Covey keys type into the page's field while it has one.
    final keys = CoveyKeyboardService.instance;
    if (browser.editing && browser.open && !browser.hidden) {
      if (!keys.useSystemKeyboard && !keys.hardwareKeyboard) {
        _focus.unfocus();
        keys.useSink(_browserKeys);
      }
    } else if (keys.sink == _browserKeys) {
      keys.useSink(null);
    }
    setState(() {});
  }

  void _snack(String text) =>
      ScaffoldMessenger.maybeOf(context)
          ?.showSnackBar(SnackBar(content: Text(text)));

  /// A link in the chat: web addresses open in the browser pane on Android.
  /// Opens a Markdown file the chat names (relative to its folder) in the viewer.
  void _openMarkdown(String path) {
    final clean = path.replaceFirst(RegExp(r'^file://'), '').split('#').first;
    final cut = clean.lastIndexOf('/');
    unawaited(
      openMarkdownViewer(
        context,
        title: cut >= 0 ? clean.substring(cut + 1) : clean,
        subtitle: [
          if (cut > 0) markdownFolderLabel(clean.substring(0, cut)),
          if (t.host != null) widget.hostName(t.host),
        ].join(' · '),
        load: () async {
          final f = await client.chatMarkdown(t.host, t.id, clean);
          return (
            text: '${f['text'] ?? ''}',
            truncated: f['truncated'] == true,
          );
        },
        onOpenPath: _openMarkdown,
      ),
    );
  }

  void _openLink(String url) {
    final uri = Uri.tryParse(url);
    final web = uri != null && (uri.scheme == 'http' || uri.scheme == 'https');
    if (!web) {
      _openPath(url);
      return;
    }
    final core = widget.core;
    if (core == null || (!browserSupported && !Platform.isLinux)) {
      unawaited(Clipboard.setData(ClipboardData(text: url)));
      _snack('Link copied: $url');
      return;
    }
    final host = t.host;
    if (isLoopbackUri(uri) && host != null) {
      // The address is on the device the agent runs on: forward its port here.
      unawaited(_openForwarded(core, host, uri));
      return;
    }
    unawaited(_openWeb(uri));
  }

  /// Opens [uri] in the in-app browser (Android) or the system browser (Linux).
  Future<void> _openWeb(Uri uri) async {
    if (browserSupported) {
      await _toggleBrowser(url: uri.toString());
    } else {
      await Process.start('xdg-open', [
        uri.toString(),
      ], mode: ProcessStartMode.detached);
    }
  }

  Future<void> _openForwarded(CoreBridge core, String host, Uri uri) async {
    _snack('Opening ${uri.host}:${uri.port} on ${widget.hostName(host)}…');
    try {
      final local = await PortForwards.localUri(core, host, uri);
      if (mounted) await _openWeb(local);
    } catch (e) {
      if (!mounted) return;
      unawaited(Clipboard.setData(ClipboardData(text: uri.toString())));
      _snack(
        'Could not reach ${uri.host}:${uri.port} on ${widget.hostName(host)} '
        '(${e is StateError ? e.message : e}); link copied.',
      );
    }
  }

  /// A path or credential link the chat names:
  /// - Credential paths/names open Agent Hub → Credentials (prompting for PIN when locked).
  /// - Markdown files open in Covey's Markdown viewer.
  /// - Local files open in their relevant viewer or player (not File Manager); folders open in Files.
  /// - Remote media streams directly in Covey's media viewer/player.
  void _openPath(String raw) => unawaited(_openPathAsync(raw));

  void _openHubCredentials(String? credentialName) {
    if (!mounted) return;
    final host = t.host;
    final hosts = <ChatHost>[
      if (host != null) ChatHost(null, widget.hostName(null)),
      ChatHost(host, widget.hostName(host)),
    ];
    unawaited(
      openAgentHub(
        context,
        client: client,
        hosts: hosts,
        host: host,
        initialSection: HubSection.credentials,
        initialCredential: credentialName,
        promptUnlock: true,
      ),
    );
  }

  /// Checks whether [clean] or [resolvedPath] matches a credential in the chat host's Agent Hub.
  Future<({bool isCredential, String? name})> _matchHubCredential(
    String clean,
    String resolvedPath,
  ) async {
    try {
      final host = t.host;
      final hub = await client.hub(host);
      final secretsDir = '${hub['secrets_dir'] ?? ''}'.trim();
      final names = <String>[
        for (final c in (hub['credentials'] as List?) ?? const [])
          if (c is Map && '${c['name'] ?? ''}'.trim().isNotEmpty)
            '${c['name']}'.trim(),
      ];
      final st = hub['store'] is Map ? hub['store'] as Map : const {};
      if (st['exists'] == true && st['needs_recovery'] != true) {
        try {
          final secrets = await client.hubSecrets(host);
          for (final e in (secrets['entries'] as List?) ?? const []) {
            if (e is Map && '${e['name'] ?? ''}'.trim().isNotEmpty) {
              names.add('${e['name']}'.trim());
            }
          }
        } catch (_) {}
      }
      final matched = matchHubCredentialName(
        clean,
        names,
        secretsDir: secretsDir,
      );
      if (matched != null) return (isCredential: true, name: matched);
      if (secretsDir.isNotEmpty) {
        final dir = secretsDir.replaceFirst(RegExp(r'/+$'), '');
        if (resolvedPath == dir || resolvedPath.startsWith('$dir/')) {
          final rel = resolvedPath == dir
              ? null
              : resolvedPath.substring(dir.length + 1);
          return (
            isCredential: true,
            name: rel == null
                ? null
                : matchHubCredentialName(rel, names) ?? rel,
          );
        }
      }
    } catch (_) {}
    return (isCredential: false, name: null);
  }

  Future<bool> _openLocalFile(String path) async {
    final override = chatOpenLocalFileOverride;
    if (override != null) {
      await override(path);
      return true;
    }
    if (Platform.isLinux) {
      await Process.start('xdg-open', [path], mode: ProcessStartMode.detached);
      return true;
    }
    final core = widget.core;
    if (core == null) return false;
    final kind = mediaKindOf(path);
    if (kind != MediaKind.other) {
      final cut = path.lastIndexOf('/');
      final name = cut >= 0 ? path.substring(cut + 1) : path;
      final media = MediaUrls(core);
      if (!mounted) return true;
      await openMedia(context, [
        MediaItem(name: name, url: () => media.local(path)),
      ], 0);
      return true;
    }
    try {
      final rawRoots = await core.localFiles('roots', {}) as List;
      final roots = rawRoots
          .map((e) => Map<String, dynamic>.from(e as Map))
          .toList();
      final place = fileInRoots(path, roots);
      if (place != null) {
        await core.localFiles('open', {'kind': place.root, 'path': place.path});
        return true;
      }
    } catch (_) {}
    return false;
  }

  Future<bool> _openRemoteMediaFile(
    CoreBridge core,
    String host,
    String path,
  ) async {
    try {
      final rawRemote = await core.run(['roots', host]) as List;
      final remoteRoots = rawRemote
          .map((e) => Map<String, dynamic>.from(e as Map))
          .toList();
      final place = fileInRoots(path, remoteRoots);
      if (place == null) return false;
      final rawLocal = await core.localFiles('roots', {}) as List;
      final localRoots = rawLocal
          .map((e) => Map<String, dynamic>.from(e as Map))
          .toList();
      final keepDir = await streamKeepDir(core, localRoots);
      final server = await RemoteStreamServer.forPeer(core, host, keepDir);
      final cut = place.path.lastIndexOf('/');
      final name = cut >= 0 ? place.path.substring(cut + 1) : place.path;
      final remote = RemoteFile(
        control: server,
        root: place.root,
        path: place.path,
        name: name,
        device: widget.hostName(host),
      );
      if (!mounted) return true;
      await openMedia(context, [
        MediaItem(
          name: name,
          url: () async => remote.url,
          remote: () async => remote,
        ),
      ], 0);
      return true;
    } catch (_) {
      return false;
    }
  }

  Future<void> _openPathAsync(String raw) async {
    final explicitCred = credentialRefFromLink(raw);
    if (explicitCred.isCredential) {
      _openHubCredentials(explicitCred.name);
      return;
    }
    final clean = cleanChatPath(raw);
    if (clean.isEmpty) return;
    if (isMarkdownPath(clean)) {
      _openMarkdown(clean);
      return;
    }
    final host = t.host;
    final path = resolveChatFilePath(
      clean,
      cwd: '${t.info['cwd'] ?? ''}',
      home: host == null ? (Platform.environment['HOME'] ?? '') : '',
    );
    FileSystemEntityType? localType;
    if (host == null && path.startsWith('/')) {
      localType = FileSystemEntity.typeSync(path);
      if (localType == FileSystemEntityType.file) {
        try {
          if (await _openLocalFile(path)) return;
        } catch (e) {
          if (mounted) _snack(plainError(e));
          return;
        }
      } else if (localType == FileSystemEntityType.directory) {
        _openFileManager(path);
        return;
      }
    }
    final hubCred = await _matchHubCredential(clean, path);
    if (!mounted) return;
    if (hubCred.isCredential) {
      _openHubCredentials(hubCred.name);
      return;
    }
    final core = widget.core;
    if (host != null && core != null && mediaKindOf(clean) != MediaKind.other) {
      if (await _openRemoteMediaFile(core, host, path)) return;
    }
    if (host == null && localType == FileSystemEntityType.notFound) {
      final cut = path.lastIndexOf('/');
      final parent = cut > 0 ? path.substring(0, cut) : '';
      if (parent.isEmpty || !Directory(parent).existsSync()) {
        final name = cut >= 0 ? path.substring(cut + 1) : path;
        _snack('File not found: $name');
        return;
      }
    }
    _openFileManager(path);
  }

  void _openFileManager(String path) {
    final core = widget.core;
    if (core == null || !mounted) return;
    if (!hasAddon(core, 'files')) {
      unawaited(openAddons(context, core));
      return;
    }
    final host = t.host;
    unawaited(
      Navigator.of(context).push(
        MaterialPageRoute<void>(
          builder: (_) => FileManager(
            core: core,
            remotePeer: host == null
                ? null
                : {'id': host, 'name': widget.hostName(host)},
            openPath: path,
          ),
        ),
      ),
    );
  }

  /// "Point at an element": the next tap on the page is sent to the composer.
  Future<void> _pointAt() async {
    final browser = _browser;
    if (browser == null) return;
    final picked = await browser.pick();
    if (picked != null && mounted) {
      await _sendPage(element: picked);
      browser.clearPickMark();
    }
  }

  /// Puts what the page shows into the composer for the user's note: its address, the
  /// element pointed at, console errors and warnings since the last send and (for a chat on
  /// this device) a screenshot the agent can open.
  Future<void> _sendPage({Map<String, dynamic>? element}) async {
    final browser = _browser;
    if (browser == null) return;
    final block = await browserFeedback(
      browser,
      element: element,
      screenshot: t.host == null,
    );
    if (!mounted) return;
    final before = _input.text.trimRight();
    final text = before.isEmpty ? '$block\n\n' : '$before\n\n$block\n\n';
    _input.value = TextEditingValue(
      text: text,
      selection: TextSelection.collapsed(offset: text.length),
    );
    _focus.requestFocus();
  }

  @override
  void dispose() {
    final browser = _browser;
    if (browser != null) {
      browser.removeListener(_browserChanged);
      if (CoveyKeyboardService.instance.sink == _browserKeys) {
        CoveyKeyboardService.instance.useSink(null);
      }
      browser.dispose();
    }
    _routeAnimation?.removeStatusListener(_routeAnimationStatus);
    _routeAnimation = null;
    _focus.removeListener(_focusChanged);
    chatFocusMode.removeListener(_focusModeChanged);
    CoveyKeyboardService.instance.keyConfig.removeListener(
      _keyboardChoiceChanged,
    );
    if (CoveyKeyboardService.instance.pasteFiles == _pasteFiles) {
      CoveyKeyboardService.instance.pasteFiles = null;
    }
    _mentionTimer?.cancel();
    for (final f in _files) {
      unawaited(f.local.discard());
    }
    t.removeListener(_changed);
    t.removeView(this);
    ReadAloud.instance.config.removeListener(_readAloudChanged);
    _reader?.stop();
    final live = _live;
    if (live != null) {
      _live = null;
      unawaited(live.end().then((_) => live.dispose()));
    }
    _tick?.cancel();
    final key = '${t.host}|${t.id}';
    if (_input.text.trim().isEmpty) {
      _chatDrafts.remove(key);
    } else {
      _chatDrafts[key] = _input.text;
    }
    _input.dispose();
    _focus.dispose();
    _reading.dispose();
    for (final c in _other.values) {
      c.dispose();
    }
    super.dispose();
  }

  String _lastStatus = '';
  bool _handoffScheduled = false;
  bool _removingChat = false;

  void _followHandoff() {
    final thread = t;
    final next = thread.liveSuccessor;
    if (_removingChat ||
        _handoffScheduled ||
        next == null ||
        next == thread.id ||
        widget.onOpenChat == null) {
      return;
    }
    _handoffScheduled = true;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      _handoffScheduled = false;
      if (!mounted ||
          _removingChat ||
          t != thread ||
          t.liveSuccessor != next ||
          !(ModalRoute.of(context)?.isCurrent ?? true)) {
        return;
      }
      widget.onOpenChat?.call({'id': next, 'cwd': thread.info['cwd']});
    });
  }

  void _changed() {
    if (!mounted) return;
    if (t.gone && !_removingChat && widget.onMissing != null) {
      final thread = t;
      scheduleMicrotask(() {
        if (mounted && t == thread && t.gone && !_removingChat) {
          widget.onMissing?.call();
        }
      });
      return;
    }
    if (_handledComposerFocusRequest != t.composerFocusRequest) {
      _focusComposer();
    }
    _followHandoff();
    // A turn that ends while the chat is open has been seen.
    final status = t.status;
    if (status != 'sleeping') _woke = false;
    if (status != _lastStatus) {
      if (_lastStatus.isNotEmpty && (status == 'idle' || status == 'waiting')) {
        unawaited(client.action(t.host, t.id, 'read').catchError((_) {}));
      }
      _lastStatus = status;
    }
    for (final it in t.takeOpens()) {
      if (_openIsForMe(it)) _openLink('${it['text'] ?? ''}');
    }
    setState(() {});
  }

  /// A compact card under the agent's mark: which agent, sign-in, model, effort and
  /// permissions this chat runs with, and where.
  Future<void> _showAgentCard(BuildContext anchor) async {
    final p = AgentsPalette.of(context);
    final info = t.info;
    String named(String key, String id) {
      for (final m in (info[key] as List?) ?? const []) {
        if (m is Map && m['id'] == id) {
          return key == 'modes' ? explicitModeLabel(m) : '${m['name'] ?? id}';
        }
      }
      return key == 'modes' ? explicitModeLabel({'id': id}) : id;
    }

    final configuredMode = '${info['mode'] ?? ''}';
    final activeMode = '${info['active_mode'] ?? ''}';
    final effectiveMode = activeMode.isEmpty ? configuredMode : activeMode;
    final account = '${info['account_label'] ?? info['account'] ?? ''}';
    final providerName = '${info['provider_name'] ?? info['provider'] ?? ''}';
    final rows = <(String, String)>[
      ('Agent', providerName),
      if (account.isNotEmpty)
        (
          'Sign-in',
          account.toLowerCase() == 'default' ? '$providerName login' : account,
        ),
      if ('${info['model'] ?? ''}'.isNotEmpty)
        ('Model', named('models', '${info['model']}')),
      if ('${info['effort'] ?? ''}'.isNotEmpty) ('Effort', '${info['effort']}'),
      if (effectiveMode.isNotEmpty)
        ('Permissions', named('modes', effectiveMode)),
      if (configuredMode.isNotEmpty && effectiveMode != configuredMode)
        ('Next turn', named('modes', configuredMode)),
      ('Device', widget.hostName(t.host)),
      ('Folder', _shortPath('${info['cwd'] ?? ''}')),
    ].where((r) => r.$2.isNotEmpty).toList();
    final box = anchor.findRenderObject() as RenderBox?;
    final overlay =
        Overlay.of(context).context.findRenderObject() as RenderBox?;
    if (box == null || overlay == null) return;
    final at = box.localToGlobal(Offset(0, box.size.height), ancestor: overlay);
    await showMenu<void>(
      context: context,
      position: RelativeRect.fromLTRB(
        at.dx,
        at.dy + 4,
        overlay.size.width - at.dx,
        0,
      ),
      constraints: const BoxConstraints(minWidth: 220, maxWidth: 320),
      items: [
        PopupMenuItem<void>(
          enabled: false,
          padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 6),
          child: Column(
            key: const ValueKey('chat-agent-card'),
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              for (final (label, value) in rows)
                Padding(
                  padding: const EdgeInsets.symmetric(vertical: 3),
                  child: Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      SizedBox(
                        width: 82,
                        child: Text(
                          label,
                          style: TextStyle(fontSize: 12, color: p.tertiary),
                        ),
                      ),
                      Expanded(
                        child: Text(
                          value,
                          // A folder keeps its last part visible.
                          maxLines: label == 'Folder' ? 2 : 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 13, color: p.foreground),
                        ),
                      ),
                    ],
                  ),
                ),
            ],
          ),
        ),
        const PopupMenuDivider(height: 8),
        PopupMenuItem<void>(
          key: const ValueKey('chat-agent-card-signins'),
          onTap: () => unawaited(_pickSignins()),
          child: Row(
            children: [
              Icon(Icons.manage_accounts_outlined, size: 18, color: p.primary),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  'Switch or add sign-ins…',
                  style: TextStyle(
                    fontSize: 13,
                    fontWeight: FontWeight.w600,
                    color: p.primary,
                  ),
                ),
              ),
              Text(
                _signinState(info),
                style: TextStyle(fontSize: 12, color: p.muted),
              ),
            ],
          ),
        ),
      ],
    );
  }

  /// An open item is for this device when its target is the chat's own device seen from
  /// here (a chat on this device, target empty) or this device's ID.
  bool _openIsForMe(Map<String, dynamic> it) {
    final target = '${it['target'] ?? ''}';
    return t.host == null ? target.isEmpty : target == widget.selfId;
  }

  /// Where an open item was shown, in a few words.
  String _openWhere(Map<String, dynamic> it) {
    if (it['opened'] == 'failed') return 'Could not open in the browser';
    if (_openIsForMe(it)) return 'Opened here';
    final target = '${it['target'] ?? ''}';
    return 'Opened on ${widget.hostName(target.isEmpty ? t.host : target)}';
  }

  Widget _openItem(AgentsPalette p, Map<String, dynamic> it) {
    final url = '${it['text'] ?? ''}';
    return Padding(
      key: ValueKey('open-${it['id']}'),
      padding: const EdgeInsets.only(left: 4),
      child: Row(
        children: [
          Icon(Icons.open_in_browser, size: 18, color: p.muted),
          const SizedBox(width: 8),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(
                  _openWhere(it),
                  style: TextStyle(color: p.tertiary, fontSize: 11),
                ),
                Text(
                  url,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(color: p.foreground, fontSize: 13),
                ),
              ],
            ),
          ),
          TextButton(
            onPressed: () => _openLink(url),
            child: const Text('Open'),
          ),
        ],
      ),
    );
  }

  Future<void> _run(Future<void> Function() fn) async {
    try {
      await fn();
      if (mounted && _notice != null) setState(() => _notice = null);
    } catch (e) {
      if (mounted) setState(() => _notice = agentsErrorText(e));
    }
  }

  /// A hardware keyboard's Enter sends the message and Shift+Enter starts a new line, as in
  /// the agents' terminals. Covey's own keyboard types its Enter as text (a new line), and
  /// an input method still composing a word keeps its Enter. While @ suggestions show, the
  /// arrows move through them, Tab or Enter picks one and Escape closes them. Ctrl+V also
  /// pastes files and images.
  KeyEventResult _composerKey(FocusNode node, KeyEvent event) {
    if (event is KeyUpEvent) return KeyEventResult.ignored;
    final key = event.logicalKey;
    final keys = HardwareKeyboard.instance;
    final enter =
        key == LogicalKeyboardKey.enter ||
        key == LogicalKeyboardKey.numpadEnter;
    if (_mention != null && _mentionHits.isNotEmpty) {
      final n = _mentionHits.length;
      if (key == LogicalKeyboardKey.arrowDown ||
          key == LogicalKeyboardKey.arrowUp) {
        final step = key == LogicalKeyboardKey.arrowDown ? 1 : n - 1;
        setState(() => _mentionIndex = (_mentionIndex + step) % n);
        return KeyEventResult.handled;
      }
      if (key == LogicalKeyboardKey.tab || (enter && !keys.isShiftPressed)) {
        if (event is KeyDownEvent) {
          _pickMention(_mentionHits[_mentionIndex.clamp(0, n - 1)]);
        }
        return KeyEventResult.handled;
      }
      if (key == LogicalKeyboardKey.escape) {
        setState(() {
          _mentionClosed = _mention!.query;
          _mentionHits = const [];
        });
        return KeyEventResult.handled;
      }
    }
    if (key == LogicalKeyboardKey.keyV &&
        (keys.isControlPressed || keys.isMetaPressed) &&
        !keys.isShiftPressed &&
        !keys.isAltPressed) {
      if (event is KeyDownEvent) unawaited(_pasteKey());
      return KeyEventResult.handled;
    }
    if (key == LogicalKeyboardKey.arrowUp &&
        _input.text.isEmpty &&
        !keys.isShiftPressed) {
      // As in the CLIs: Up takes the last queued message back for editing.
      final queued = queuedItems(t.items);
      if (queued.isEmpty) return KeyEventResult.ignored;
      if (event is KeyDownEvent) unawaited(_editQueued(queued.last));
      return KeyEventResult.handled;
    }
    if (!enter) return KeyEventResult.ignored;
    if (keys.isControlPressed && !keys.isShiftPressed && !keys.isAltPressed) {
      // Ctrl+Enter: stop the current step and have the agent read this next.
      if (event is KeyDownEvent) unawaited(_send(now: t.working));
      return KeyEventResult.handled;
    }
    return handleEnterSubmitKey(
      event,
      controller: _input,
      onSubmit: () => unawaited(_send()),
    );
  }

  /// Ctrl+V: files or an image on the clipboard are attached; text is typed.
  Future<void> _pasteKey() async {
    if (await _pasteFiles()) return;
    final text = (await Clipboard.getData(Clipboard.kTextPlain))?.text;
    if (text == null || text.isEmpty || !mounted) return;
    final v = _input.value;
    final sel = v.selection.isValid
        ? v.selection
        : TextSelection.collapsed(offset: v.text.length);
    _input.value = TextEditingValue(
      text: v.text.replaceRange(sel.start, sel.end, text),
      selection: TextSelection.collapsed(offset: sel.start + text.length),
    );
  }

  /// Attaches the clipboard's files or image; false when it holds none. [explicit] (the
  /// attach menu) says why nothing was attached.
  Future<bool> _pasteFiles({bool explicit = false}) async {
    List<LocalFile> files;
    try {
      files = await ChatFiles.clipboard();
    } catch (e) {
      if (explicit && mounted) {
        _snack(e is PlatformException ? (e.message ?? e.code) : plainError(e));
      }
      return false;
    }
    if (files.isEmpty) {
      if (explicit && mounted) _snack('The clipboard has no files or images.');
      return false;
    }
    _attach(files);
    return true;
  }

  /// An image the system keyboard inserted (a sticker, GIF or screenshot).
  Future<void> _inserted(KeyboardInsertedContent content) async {
    final bytes = content.data;
    if (bytes == null || bytes.isEmpty) return;
    _attach([await ChatFiles.saveBytes(bytes, mime: content.mimeType)]);
  }

  void _attach(List<LocalFile> files) {
    final room = 20 - _files.length;
    if (!mounted || room <= 0) {
      for (final f in files) {
        unawaited(f.discard());
      }
      if (mounted) _snack('Attach up to 20 files to a message.');
      return;
    }
    for (final f in files.skip(room)) {
      unawaited(f.discard());
    }
    for (final local in files.take(room)) {
      final f = PendingFile(local);
      setState(() => _files.add(f));
      unawaited(_upload(f));
    }
  }

  Future<void> _upload(PendingFile f) async {
    try {
      final file = File(f.local.path);
      if (await file.length() > 64 << 20) {
        throw ChatError('too_big', 'Attach a file up to 64 MiB.');
      }
      final sent = await client.upload(
        t.host,
        t.id,
        file,
        f.local.name,
        progress: (done, total) {
          if (!mounted || !_files.contains(f)) return;
          final now = total == 0 ? 1.0 : done / total;
          if (now - f.progress >= 0.02 || done == total) {
            setState(() => f.progress = now);
          }
        },
      );
      if (mounted && _files.contains(f)) setState(() => f.sent = sent);
    } catch (e) {
      if (mounted && _files.contains(f)) {
        setState(() => f.error = agentsErrorText(e));
      }
    }
  }

  void _removeFile(PendingFile f) {
    setState(() => _files.remove(f));
    unawaited(f.local.discard());
  }

  /// Says when attached images reach the agent only as paths.
  String? _imageNote() {
    if (!_files.any((f) => f.local.image)) return null;
    final info = t.info;
    final provider = '${info['provider'] ?? ''}';
    Map? model;
    for (final m in (info['models'] as List?) ?? const []) {
      if (m is Map && m['id'] == info['model']) model = m;
    }
    final sees =
        (info['images'] == true ||
            provider == 'claude' ||
            provider == 'codex') &&
        model?['no_images'] != true;
    if (sees) return null;
    return "${info['provider_name'] ?? 'This agent'} does not take images here; it gets each image's path.";
  }

  Future<void> _attachMenu() async {
    final cwd = '${t.info['cwd'] ?? ''}';
    final choice = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (ctx) => SafeArea(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            ListTile(
              key: const ValueKey('attach-pick'),
              leading: const Icon(Icons.upload_file),
              title: const Text('Choose files'),
              subtitle: Text(
                t.host == null
                    ? 'Kept with this chat on this device'
                    : 'Copied to ${widget.hostName(t.host)} for this chat',
              ),
              onTap: () => Navigator.pop(ctx, 'pick'),
            ),
            ListTile(
              key: const ValueKey('attach-paste'),
              leading: const Icon(Icons.content_paste),
              title: const Text('Paste from clipboard'),
              subtitle: const Text('An image or copied files'),
              onTap: () => Navigator.pop(ctx, 'paste'),
            ),
            if (cwd.isNotEmpty)
              ListTile(
                key: const ValueKey('attach-mention'),
                leading: const Icon(Icons.alternate_email),
                title: const Text('Mention a file'),
                subtitle: Text(
                  'From ${tailPath(cwd, 40)}',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                ),
                onTap: () => Navigator.pop(ctx, 'mention'),
              ),
          ],
        ),
      ),
    );
    if (!mounted) return;
    switch (choice) {
      case 'pick':
        try {
          _attach(await ChatFiles.pick());
        } catch (e) {
          if (mounted) {
            _snack(plainError(e));
          }
        }
      case 'paste':
        await _pasteFiles(explicit: true);
      case 'mention':
        final v = _input.value;
        final at = v.selection.isValid ? v.selection.start : v.text.length;
        final end = v.selection.isValid ? v.selection.end : v.text.length;
        final space = at > 0 && v.text[at - 1].trim().isNotEmpty ? ' ' : '';
        _mentionClosed = null;
        _input.value = TextEditingValue(
          text: v.text.replaceRange(at, end, '$space@'),
          selection: TextSelection.collapsed(offset: at + space.length + 1),
        );
        _focus.requestFocus();
    }
  }

  static final _mentionAt = RegExp(r'(?:^|\s)@("?[^\s@"]*)$');

  /// Follows an @ before the cursor and asks the chat's device for matching files.
  /// While the owner types (composer or a question's own answer), the agent hears it at most
  /// every 10 s; the first key while a question counts down stops its timer at once.
  DateTime? _typingSent;
  bool _typingUnsupported = false;
  final _typedText = <Object, String>{};

  void _typed([Object? source, String? text]) {
    final key = source ?? _input;
    final now = text ?? _input.text;
    if (_typedText[key] == now) return; // a caret move, not typing
    _typedText[key] = now;
    if (now.isEmpty) return;
    // Start a sleeping agent once there is a draft to send.
    if (key == _input && t.status == 'sleeping' && !_woke) {
      _woke = true;
      unawaited(client.startChat(t.host, t.id).catchError((_) {}));
    }
    final last = _typingSent;
    if (!_stopAnswerTimer() &&
        last != null &&
        DateTime.now().difference(last) < const Duration(seconds: 10)) {
      return;
    }
    _sendTyping();
  }

  void _sendTyping() {
    if (_typingUnsupported) return;
    _typingSent = DateTime.now();
    final stopped = {..._timerStopped};
    client.typing(t.host, t.id).catchError((Object e) {
      if (e is ChatError && (e.code == 'not_found' || e.code == '404')) {
        _typingUnsupported = true;
      }
      // The agent never heard it: the timer still runs there, so show it and try again.
      if (mounted) setState(() => _timerStopped.removeAll(stopped));
    });
  }

  /// Questions whose timer the owner stopped here, shown so before the agent confirms.
  final _timerStopped = <String>{};

  /// Marks the open question's timer as stopped; false when none was running.
  bool _stopAnswerTimer() {
    final req = t.openRequest;
    final r = req?['request'];
    if (r is! Map || ((r['answer_at'] as num?) ?? 0) <= 0) return false;
    if (_typingUnsupported || !_timerStopped.add('${req!['id']}')) return false;
    if (mounted) setState(() {});
    return true;
  }

  /// The owner picked something or tapped the timer: the question waits for them.
  void _holdQuestion() {
    if (_stopAnswerTimer()) _sendTyping();
  }

  void _mentionChanged() {
    final v = _input.value;
    ({int start, String query})? m;
    final sel = v.selection;
    if (sel.isValid && sel.isCollapsed && sel.baseOffset <= v.text.length) {
      final match = _mentionAt.firstMatch(v.text.substring(0, sel.baseOffset));
      if (match != null) {
        final typed = match.group(1)!;
        m = (
          start: sel.baseOffset - typed.length - 1,
          query: typed.replaceAll('"', ''),
        );
      }
    }
    if (m == null || m.query == _mentionClosed) {
      if (m == null) _mentionClosed = null;
      _mentionTimer?.cancel();
      if (_mention != null || _mentionHits.isNotEmpty) {
        setState(() {
          _mention = null;
          _mentionHits = const [];
        });
      }
      return;
    }
    if (_mention == m) return;
    _mention = m;
    _mentionTimer?.cancel();
    final asked = m;
    _mentionTimer = Timer(const Duration(milliseconds: 120), () async {
      try {
        final (requests, feedback, files) = await (
          _requestHits(asked.query),
          _feedbackHits(asked.query),
          client.files(t.host, t.id, asked.query),
        ).wait;
        final hits = [...requests, ...feedback, ...files];
        if (!mounted || _mention != asked) return;
        setState(() {
          _mentionHits = hits;
          _mentionIndex = 0;
        });
      } catch (_) {
        if (mounted && _mention == asked) {
          setState(() => _mentionHits = const []);
        }
      }
    });
  }

  bool get _isCoveyProject {
    final cwd = '${t.info['cwd'] ?? ''}'.toLowerCase();
    return cwd == 'covey' ||
        cwd.endsWith('/covey') ||
        cwd.contains('/covey/') ||
        cwd.contains('/covey.covey/');
  }

  /// Covey feedback items an @ offers (open first): shown on bare @ in the Covey project,
  /// and in any chat when querying feedback / #id / matching words.
  Future<List<Map<String, dynamic>>> _feedbackHits(String query) async {
    final q = query.trim().toLowerCase();
    if (!_isCoveyProject && q.isEmpty) return const [];
    final all = await CoveyFeedbackScreen.fresh(client, t.host);
    final hits = <Map<String, dynamic>>[];
    for (final f in all) {
      final id = (f['id'] as num?)?.toInt() ?? 0;
      if (id <= 0) continue;
      final hay =
          'feedback #$id ${f['kind'] ?? ''} ${f['project'] ?? ''} ${f['title'] ?? ''}'
              .toLowerCase();
      if (q.isEmpty) {
        if (f['done'] != true) hits.add({'feedback': f});
      } else if (hay.contains(q)) {
        hits.add({'feedback': f});
      }
    }
    final open = hits.where((h) => (h['feedback'] as Map)['done'] != true);
    final done = hits.where((h) => (h['feedback'] as Map)['done'] == true);
    return [...open, ...done].take(4).toList();
  }

  /// The requests and saved answers an @ offers: by number or words, open requests first.
  Future<List<Map<String, dynamic>>> _requestHits(String query) async {
    final counts = chatRequestCounts(t.info);
    if (counts == null) return const [];
    var lists = RequestsPanel.cached(t.host, t.id);
    if (lists == null || lists.rev < counts.rev) {
      try {
        lists = await RequestsPanel.load(client, t.host, t.id);
      } catch (_) {
        return const [];
      }
    }
    final q = query.toLowerCase();
    final hits = [
      for (final r in lists.items)
        if ('request #${r['id']} ${r['title']}'.toLowerCase().contains(q))
          {'request': r},
    ];
    int rank(Map h) => switch ((h['request'] as Map)['status']) {
      'done' || 'dropped' => 1,
      _ => 0,
    };
    final open = hits.where((h) => rank(h) == 0);
    final answers = [
      for (final a in lists.answers.reversed)
        if ('answer #${a['id']} ${a['question']}'.toLowerCase().contains(q))
          {'answer': a},
    ];
    return [
      ...[...open, ...hits.where((h) => rank(h) == 1)].take(4),
      ...answers.take(3),
    ];
  }

  /// Puts the picked path after the @; a folder stays open for its files.
  void _pickMention(Map<String, dynamic> hit) {
    final m = _mention;
    if (m == null) return;
    final path = '${hit['path']}';
    final v = _input.value;
    final end = v.selection.isValid ? v.selection.baseOffset : v.text.length;
    final insert = hit['request'] is Map
        ? requestMention(hit['request'] as Map)
        : hit['answer'] is Map
        ? answerMention(hit['answer'] as Map)
        : hit['feedback'] is Map
        ? feedbackMention(hit['feedback'] as Map)
        : path.contains(' ')
        ? '@"$path" '
        : hit['dir'] == true
        ? '@$path'
        : '@$path ';
    _input.value = TextEditingValue(
      text: v.text.replaceRange(m.start, end, insert),
      selection: TextSelection.collapsed(offset: m.start + insert.length),
    );
    _focus.requestFocus();
  }

  Future<void> _send({bool now = false}) async {
    final text = _input.text.trim();
    if (_sending) return;
    if (_files.any((f) => !f.ready)) {
      _snack(
        _files.any((f) => f.error != null)
            ? 'Remove the file that could not be attached first.'
            : 'Wait for the files to finish uploading.',
      );
      return;
    }
    if (text.isEmpty && _files.isEmpty) return;
    if (text == '/permissions' || text == '/approvals') {
      _input.clear();
      await _openPermissions();
      return;
    }
    setState(() => _sending = true);
    final files = [..._files];
    await _run(() async {
      await client.prompt(
        t.host,
        t.id,
        text,
        files: [for (final f in files) '${f.sent!['path']}'],
        now: now,
      );
      // Remove only what was sent: text typed while the send was on its way stays.
      final after = _input.text.trimLeft();
      if (after.trim() == text) {
        _input.clear();
      } else if (after.startsWith(text)) {
        final rest = after.substring(text.length).trimLeft();
        _input.value = TextEditingValue(
          text: rest,
          selection: TextSelection.collapsed(offset: rest.length),
        );
      }
      if (mounted) setState(() => _files.removeWhere(files.contains));
      for (final f in files) {
        unawaited(f.local.discard());
      }
    });
    if (mounted) setState(() => _sending = false);
  }

  /// What is running and what waits for the agent, above the composer.
  List<Widget> _livePanels(AgentsPalette p) {
    final running = runningItems(t.items);
    final queued = queuedItems(t.items);
    return [
      if (running.isNotEmpty)
        RunningWork(
          items: running,
          icon: _toolIcon,
          onOpen: _openStep,
          onStop: (task) => unawaited(
            _run(() => client.action(t.host, t.id, 'tasks/$task/stop')),
          ),
        ),
      if (queued.isNotEmpty)
        QueuedMessages(
          items: queued,
          // Claude Code takes plain messages at its next tool result; slash commands wait.
          nextStep:
              t.info['provider'] == 'claude' &&
              queued.any(
                (it) => !'${it['text'] ?? ''}'.trimLeft().startsWith('/'),
              ),
          onEdit: (it) => unawaited(_editQueued(it)),
          onSendNow: (it) => unawaited(
            _run(
              () => client.editQueued(t.host, t.id, '${it['id']}', now: true),
            ),
          ),
          onRemove: (it) => unawaited(
            _run(
              () =>
                  client.editQueued(t.host, t.id, '${it['id']}', remove: true),
            ),
          ),
        ),
    ];
  }

  /// Takes a queued message back into the text box (with its files) to edit and send again.
  Future<void> _editQueued(Map<String, dynamic> it) async {
    var ok = false;
    await _run(() async {
      await client.editQueued(t.host, t.id, '${it['id']}', remove: true);
      ok = true;
    });
    if (!ok || !mounted) return;
    final text = '${it['text'] ?? ''}';
    final now = _input.text;
    _input.value = TextEditingValue(
      text: now.isEmpty ? text : '$text\n$now',
      selection: TextSelection.collapsed(offset: text.length),
    );
    for (final f in (it['files'] as List?) ?? const []) {
      if (f is! Map) continue;
      setState(
        () => _files.add(PendingFile.sent(Map<String, dynamic>.from(f))),
      );
    }
    _focus.requestFocus();
  }

  Future<void> _answer(Map<String, dynamic> answer) =>
      _run(() => client.answer(t.host, t.id, answer));

  Future<void> _configure(Map<String, dynamic> change) =>
      _run(() async => client.configure(t.host, t.id, change));

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final req = t.openRequest;
    final chat = Column(
      children: [
        _header(p),
        if (MediaQuery.sizeOf(context).width < 600)
          if ([?_linkChip(), ?_requestsChip()] case final chips
              when chips.isNotEmpty)
            Padding(
              padding: EdgeInsets.symmetric(horizontal: _chatInset(10)),
              child: Row(
                spacing: 8,
                children: [for (final c in chips) Flexible(child: c)],
              ),
            ),
        // The working line above the composer shows the turn; no bar under the header.
        Container(height: 1, color: p.border),
        if (t.error != null)
          _banner(p, t.error!, p.warning, p.warningBg, Icons.cloud_off),
        ..._stateBanners(p),
        Expanded(
          key: const ValueKey('chat-timeline-slot'),
          child: _browser == null
              ? _timeline(p)
              : TerminalBrowserSplit(
                  controller: _browser!,
                  onPointAt: () => unawaited(_pointAt()),
                  onSendPage: () => unawaited(_sendPage()),
                  child: _timeline(p),
                ),
        ),
        if (_notice != null)
          _banner(p, _notice!, p.danger, p.dangerBg, Icons.error_outline),
        ..._livePanels(p),
        if (t.working && req == null) WorkingLine(info: t.info),
        if (t.info['secret_wait'] is Map)
          SecretWaitCard(
            wait: t.info['secret_wait'] as Map,
            agent: '${t.info['provider_name'] ?? 'The agent'}',
            onEnter: () => unawaited(_enterSecretPin()),
          ),
        if (req != null) _dock(p, req),
        if (_live != null)
          LivePanel(
            key: const ValueKey('chat-live-panel'),
            live: _live!,
            onEnd: () => unawaited(_endLive()),
            onStopAgent: () =>
                unawaited(_run(() => client.action(t.host, t.id, 'cancel'))),
          )
        else
          _composer(p, blocked: req != null),
      ],
    );
    return Material(
      color: p.screen,
      child: SafeArea(
        top: widget.onClose != null,
        child: LayoutBuilder(
          builder: (context, c) {
            _sideBySide = c.maxWidth >= 880;
            final step = _steps.isEmpty ? null : t.byId(_steps.last);
            // A step the owner opened takes the place of the requests until it is closed.
            final requests = _requestsShown;
            final showSide = _sideBySide && (step != null || requests);
            final max = c.maxWidth - 420;
            // The list needs less room than a step's output until the owner sizes the panel.
            final width = (step == null && !_stepSized ? 340.0 : _stepWidth)
                .clamp(340.0, max < 340 ? 340.0 : max);
            // Keep the chat in a single stable subtree so opening/closing Requests or a
            // step pane never unmounts the composer, drops focus, or stops cursor blink.
            return Row(
              children: [
                Expanded(
                  child: Center(
                    child: ConstrainedBox(
                      constraints: BoxConstraints(
                        maxWidth: showSide ? double.infinity : 1280,
                      ),
                      child: chat,
                    ),
                  ),
                ),
                if (showSide) ...[
                  PaneResizeHandle(
                    key: const ValueKey('step-resize'),
                    color: p.border,
                    onDrag: (dx) => setState(() {
                      _stepSized = true;
                      _stepWidth = (width - dx).clamp(
                        340.0,
                        max < 340 ? 340.0 : max,
                      );
                    }),
                    onDragEnd: () => widget.onStepWidth?.call(_stepWidth),
                  ),
                  SizedBox(
                    width: width,
                    child: step == null
                        ? _requestsPanel(
                            onClose: () => unawaited(_toggleRequests()),
                          )
                        : _stepPanel(
                            p,
                            step,
                            onClose: () => setState(_steps.clear),
                            onOpen: (id) => setState(() => _steps.add(id)),
                            onBack: _steps.length > 1
                                ? () => setState(_steps.removeLast)
                                : null,
                          ),
                  ),
                ],
              ],
            );
          },
        ),
      ),
    );
  }

  Widget _banner(
    AgentsPalette p,
    String text,
    Color fg,
    Color bg,
    IconData icon,
  ) => Container(
    width: double.infinity,
    color: bg,
    padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
    child: Row(
      children: [
        Icon(icon, size: 16, color: fg),
        const SizedBox(width: 8),
        Expanded(
          child: Text(text, style: TextStyle(color: fg, fontSize: 13)),
        ),
      ],
    ),
  );

  /// Loop, retry and background-work state.
  List<Widget> _stateBanners(AgentsPalette p) {
    final info = t.info;
    final out = <Widget>[];
    final background = (info['background'] as num?)?.toInt() ?? 0;
    // Why a loop stopped is a notice at the end of the chat; no second copy up here.
    final retrying = (info['retrying'] as num?)?.toInt() ?? 0;
    if (retrying > 0) {
      final at = (info['retry_at'] as num?)?.toInt() ?? 0;
      final left = at > 0
          ? DateTime.fromMillisecondsSinceEpoch(at).difference(DateTime.now())
          : Duration.zero;
      final limit = (info['retry_limit'] as num?)?.toInt() ?? kDefaultRetries;
      out.add(
        Container(
          key: const ValueKey('chat-retrying'),
          margin: const EdgeInsets.fromLTRB(12, 6, 12, 0),
          padding: const EdgeInsets.fromLTRB(12, 4, 4, 4),
          decoration: BoxDecoration(
            color: p.warningBg,
            borderRadius: BorderRadius.circular(12),
          ),
          child: Row(
            children: [
              Icon(Icons.autorenew, size: 16, color: p.warning),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  'Service error: retry $retrying of $limit'
                  '${left.inSeconds > 0 ? ' in ${agentsElapsed(left)}' : ''}',
                  style: TextStyle(fontSize: 13, color: p.warning),
                ),
              ),
              TextButton(
                key: const ValueKey('chat-retry-now'),
                onPressed: () => unawaited(
                  _run(() => client.action(t.host, t.id, 'retry-now')),
                ),
                child: const Text('Retry now'),
              ),
              TextButton(
                key: const ValueKey('chat-stop-retry'),
                onPressed: () => unawaited(
                  _run(() => client.action(t.host, t.id, 'stop-retry')),
                ),
                child: const Text('Stop retrying'),
              ),
            ],
          ),
        ),
      );
    }
    // A chat whose agents are all at their limits waits; Covey re-checks every 2 minutes.
    final quotaWait = (info['quota_wait'] as num?)?.toInt() ?? 0;
    if (quotaWait > 0) {
      final left = DateTime.fromMillisecondsSinceEpoch(quotaWait)
          .difference(DateTime.now());
      final why = '${info['quota_why'] ?? ''}';
      out.add(
        Container(
          key: const ValueKey('chat-quota-wait'),
          margin: const EdgeInsets.fromLTRB(12, 6, 12, 0),
          padding: const EdgeInsets.fromLTRB(12, 6, 6, 4),
          decoration: BoxDecoration(
            color: p.warningBg,
            borderRadius: BorderRadius.circular(12),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  Icon(Icons.hourglass_top, size: 16, color: p.warning),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Tooltip(
                      message: why,
                      child: Text(
                        'Waiting for quota · checks again '
                        '${left.inSeconds > 0 ? 'in ${agentsElapsed(left)}' : 'now'}',
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 13, color: p.warning),
                      ),
                    ),
                  ),
                ],
              ),
              Wrap(
                alignment: WrapAlignment.end,
                spacing: 2,
                children: [
                  TextButton(
                    key: const ValueKey('chat-quota-switch'),
                    style: TextButton.styleFrom(
                      visualDensity: VisualDensity.compact,
                    ),
                    onPressed: () => unawaited(_pickSignins()),
                    child: const Text('Switch'),
                  ),
                  TextButton(
                    key: const ValueKey('chat-quota-check'),
                    style: TextButton.styleFrom(
                      visualDensity: VisualDensity.compact,
                    ),
                    onPressed: () => unawaited(
                      _run(() => client.action(t.host, t.id, 'quota-check')),
                    ),
                    child: const Text('Check now'),
                  ),
                  // Taking turns between sign-ins is changed under Switch.
                  if (info['loop'] == true ||
                      (info['wait_quota'] == true && info['failover'] != true))
                    TextButton(
                      key: const ValueKey('chat-quota-stop'),
                      style: TextButton.styleFrom(
                        visualDensity: VisualDensity.compact,
                      ),
                      onPressed: () => unawaited(
                        _run(
                          () => client.configure(t.host, t.id, {
                            if (info['loop'] == true)
                              'loop': false
                            else
                              'wait_quota': false,
                          }),
                        ),
                      ),
                      child: Text(
                        info['loop'] == true ? 'Stop loop' : 'Stop waiting',
                      ),
                    ),
                ],
              ),
            ],
          ),
        ),
      );
    }
    // The agent's own retries of a failed request during the turn (Claude's api_retry).
    final agentRetry = (info['agent_retry'] as num?)?.toInt() ?? 0;
    if (agentRetry > 0 && t.working) {
      final at = (info['agent_retry_at'] as num?)?.toInt() ?? 0;
      final left = at > 0
          ? DateTime.fromMillisecondsSinceEpoch(at).difference(DateTime.now())
          : Duration.zero;
      final of = (info['agent_retry_max'] as num?)?.toInt() ?? 0;
      final why = '${info['agent_retry_why'] ?? ''}';
      final stops = alsoStops(info);
      final retryNow = TextButton(
        key: const ValueKey('chat-agent-retry-now'),
        onPressed: () =>
            unawaited(_run(() => client.action(t.host, t.id, 'retry-now'))),
        child: const Text('Retry now'),
      );
      out.add(
        Container(
          key: const ValueKey('chat-agent-retry'),
          margin: const EdgeInsets.fromLTRB(12, 6, 12, 0),
          padding: const EdgeInsets.fromLTRB(12, 4, 4, 4),
          decoration: BoxDecoration(
            color: p.warningBg,
            borderRadius: BorderRadius.circular(12),
          ),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  Icon(
                    why == 'no connection' ? Icons.wifi_off : Icons.autorenew,
                    size: 16,
                    color: p.warning,
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Text(
                          '${why.isEmpty ? 'Request failed' : why[0].toUpperCase() + why.substring(1)}'
                          ' · retry $agentRetry${of > 0 ? ' of $of' : ''}'
                          '${left.inSeconds > 0 ? ' in ${agentsElapsed(left)}' : ''}',
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 13, color: p.warning),
                        ),
                        if (background > 0)
                          Text(
                            '${helpersText(info)} still working',
                            maxLines: 2,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(fontSize: 12, color: p.muted),
                          ),
                      ],
                    ),
                  ),
                  if (stops.isEmpty) retryNow,
                ],
              ),
              if (stops.isNotEmpty)
                OverflowBar(
                  alignment: MainAxisAlignment.end,
                  overflowAlignment: OverflowBarAlignment.end,
                  children: [
                    TextButton(
                      key: const ValueKey('chat-agent-retry-stop-all'),
                      onPressed: () => unawaited(_stopEverything()),
                      child: const Text('Stop everything…'),
                    ),
                    retryNow,
                  ],
                ),
            ],
          ),
        ),
      );
    }
    // The agent keeps hitting the same failure: a stronger model or effort may get past it.
    if (info['stuck'] case final Map stuck) {
      final count = (stuck['count'] as num?)?.toInt() ?? 0;
      final error = '${stuck['error'] ?? ''}'.trim();
      final models = _chatModels();
      out.add(
        Container(
          key: const ValueKey('chat-stuck'),
          margin: const EdgeInsets.fromLTRB(12, 6, 12, 0),
          padding: const EdgeInsets.fromLTRB(12, 4, 4, 4),
          decoration: BoxDecoration(
            color: p.warningBg,
            borderRadius: BorderRadius.circular(12),
          ),
          child: Row(
            children: [
              Icon(Icons.replay, size: 16, color: p.warning),
              const SizedBox(width: 8),
              Expanded(
                child: Tooltip(
                  message: '${stuck['tool'] ?? ''}: $error',
                  child: Text(
                    'Same error $count times'
                    '${error.isEmpty ? '' : ': $error'}',
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 13, color: p.warning),
                  ),
                ),
              ),
              if (models.isNotEmpty)
                TextButton(
                  key: const ValueKey('chat-stuck-model'),
                  onPressed: () => unawaited(
                    _pickModel(
                      models,
                      '${info['model'] ?? ''}',
                      '${info['effort'] ?? ''}',
                    ),
                  ),
                  child: const Text('Stronger model'),
                ),
            ],
          ),
        ),
      );
    }
    // Running steps and queued messages show above the composer; agents that only count
    // their background work (without items) show the count here, with the processes the
    // chat started (shells, browsers, servers): one line, a tap lists them with their use.
    final showBackground = background > 0 && runningItems(t.items).isEmpty;
    final processes = chatProcessCount(info);
    final hasProcessCount = info.containsKey('processes');
    if (showBackground || hasProcessCount) {
      final text = [
        if (showBackground) backgroundSummary(info, DateTime.now()),
        if (hasProcessCount) processCountLabel(processes),
      ].join(' · ');
      out.add(
        Material(
          color: (showBackground ? p.working : p.muted).withValues(alpha: 0.08),
          child: InkWell(
            key: const ValueKey('chat-processes'),
            onTap: hasProcessCount
                ? () => unawaited(
                    showChatProcesses(context, client, t.host, t.id),
                  )
                : null,
            child: ConstrainedBox(
              constraints: const BoxConstraints(minHeight: 40),
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 16,
                  vertical: 6,
                ),
                child: Row(
                  children: [
                    Icon(
                      showBackground ? Icons.hourglass_top : Icons.memory,
                      size: 16,
                      color: showBackground ? p.working : p.muted,
                    ),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        text,
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          color: showBackground ? p.working : p.muted,
                          fontSize: 13,
                        ),
                      ),
                    ),
                    if (hasProcessCount)
                      Icon(Icons.chevron_right, size: 18, color: p.muted),
                  ],
                ),
              ),
            ),
          ),
        ),
      );
    }
    return out;
  }

  // --- header ---

  Widget _header(AgentsPalette p) {
    final info = t.info;
    final provider = '${info['provider'] ?? ''}';
    final cwd = '${info['cwd'] ?? ''}';
    final status = t.status;
    final statusLabel = switch (status) {
      // What it does and for how long is on the working line; the header only says so.
      'working' => 'Working',
      'waiting' => 'Needs you',
      'starting' => 'Starting',
      'sleeping' => 'Asleep',
      'error' => 'Error',
      'idle' => 'Ready',
      _ => status,
    };
    final statusColor = switch (status) {
      'working' || 'starting' => p.working,
      'waiting' => p.warning,
      'error' => p.danger,
      _ => p.muted,
    };
    final narrow = MediaQuery.sizeOf(context).width < 600;
    final title = '${info['title'] ?? 'Chat'}';
    final isBackground = '${info['parent'] ?? ''}'.isNotEmpty;
    final contextInMenu =
        narrow && (isBackground || backgroundChatCounts(info) != null);
    final stops = alsoStops(info);
    return Padding(
      padding: const EdgeInsets.fromLTRB(4, 6, 4, 6),
      child: Row(
        children: [
          if (widget.onClose != null)
            IconButton(
              tooltip: 'Back',
              icon: const Icon(Icons.arrow_back),
              onPressed: widget.onClose,
            )
          else
            const SizedBox(width: 12),
          Builder(
            builder: (markContext) => InkWell(
              key: const ValueKey('chat-agent-mark'),
              customBorder: const CircleBorder(),
              onTap: () => unawaited(_showAgentCard(markContext)),
              child: Tooltip(
                message: 'Agent, sign-in and model',
                child: Padding(
                  padding: const EdgeInsets.all(4),
                  child: ProviderMark(
                    providerId: provider,
                    size: 22,
                    running: t.working,
                  ),
                ),
              ),
            ),
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Tooltip(
                  message: title,
                  excludeFromSemantics: true,
                  child: Text(
                    title,
                    maxLines: narrow ? 2 : 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontSize: 16,
                      fontWeight: FontWeight.w600,
                      color: p.foreground,
                    ),
                  ),
                ),
                Text(
                  // Phones: the mark names the agent and the folder comes first, so its
                  // name stays visible.
                  (narrow
                          ? [
                              _base(cwd),
                              if (t.host != null) widget.hostName(t.host),
                            ]
                          : [
                              [
                                '${info['provider_name'] ?? provider}',
                                if ('${info['account_label'] ?? info['account'] ?? ''}'
                                    .isNotEmpty)
                                  '${info['account_label'] ?? info['account']}',
                              ].join(' · '),
                              widget.hostName(t.host),
                              _shortPath(cwd),
                            ])
                      .where((s) => s.isNotEmpty)
                      .join(' · '),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: p.muted),
                ),
              ],
            ),
          ),
          // Working and starting show on the working line, and idle or asleep needs no word
          // (a message wakes it). Only what the screen does not say otherwise gets a pill
          // (needs you, error), and only where the header has room.
          if (!narrow && (status == 'waiting' || status == 'error'))
            ConstrainedBox(
              constraints: BoxConstraints(maxWidth: narrow ? 104 : 260),
              child: AgentsPill(label: statusLabel, color: statusColor),
            ),
          if (!narrow) ?_linkChip(),
          if (!narrow)
            if (_requestsChip() case final chip?)
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 6),
                child: chip,
              ),
          if (backgroundChatCounts(info) case final counts?)
            BackgroundChatsButton(
              key: const ValueKey('chat-background-chats'),
              counts: counts,
              onTap: () => unawaited(_openBackgroundChats()),
            ),
          if (isBackground)
            IconButton(
              key: const ValueKey('chat-parent'),
              tooltip: 'Back to the chat that started this one',
              visualDensity: VisualDensity.compact,
              icon: const Icon(Icons.subdirectory_arrow_left, size: 20),
              onPressed: () => widget.onOpenChat?.call({'id': info['parent']}),
            ),
          IconButton(
            key: const ValueKey('chat-alerts-btn'),
            tooltip: _projectSettings
                ? 'Alerts for this project'
                : 'Alerts for this chat',
            visualDensity: VisualDensity.compact,
            icon: Icon(
              _alertsSubscribed(info)
                  ? Icons.notifications_active_outlined
                  : Icons.notifications_off_outlined,
              size: 20,
              color: _alertsSubscribed(info) ? p.primary : p.muted,
            ),
            onPressed: () => unawaited(_openAlerts()),
          ),
          // At most three buttons on a phone: this one makes room in the menu.
          if (!contextInMenu)
            IconButton(
              key: const ValueKey('chat-context'),
              tooltip: 'Instruction files, MCP servers and tools',
              visualDensity: VisualDensity.compact,
              icon: const Icon(Icons.menu_book_outlined, size: 20),
              onPressed: () => unawaited(_openContext(0)),
            ),
          IconButton(
            key: const ValueKey('chat-focus'),
            tooltip: chatFocusMode.value
                ? 'Focus mode on: messages only. Tap to show tools and commands'
                : 'Focus mode: show only the messages',
            visualDensity: VisualDensity.compact,
            isSelected: chatFocusMode.value,
            icon: Icon(Icons.chat_bubble_outline, size: 20, color: p.muted),
            selectedIcon: Icon(Icons.chat_bubble, size: 20, color: p.primary),
            onPressed: () =>
                unawaited(_saveChatFocus(widget.core, !chatFocusMode.value)),
          ),
          PopupMenuButton<String>(
            key: const ValueKey('chat-menu'),
            tooltip: 'More',
            position: PopupMenuPosition.under,
            constraints: const BoxConstraints(minWidth: 250, maxWidth: 320),
            onSelected: (v) => unawaited(_menu(v)),
            itemBuilder: (_) => [
              if (browserSupported && widget.core != null) ...[
                _menuItem(
                  p,
                  'browser',
                  Icons.public,
                  _browserShown ? 'Hide browser' : 'Browser',
                ),
                const PopupMenuDivider(),
              ],
              if (contextInMenu)
                _menuItem(
                  p,
                  'instructions',
                  Icons.menu_book_outlined,
                  'Instruction files, MCP servers and tools',
                ),
              // The retry banner offers it too while it shows.
              if (stops.isNotEmpty &&
                  !(t.working && info['agent_retry'] != null))
                _menuItem(
                  p,
                  'stop-all',
                  Icons.stop_circle_outlined,
                  'Stop everything…',
                ),
              if (isBackground)
                _menuItem(p, 'keep', Icons.playlist_add, 'Keep as normal chat'),
              _menuItem(
                p,
                'hub',
                info['hub_unlocked'] == true
                    ? Icons.lock_outline
                    : Icons.key_outlined,
                info['hub_unlocked'] == true
                    ? 'Lock credentials for this chat'
                    : 'Unlock credentials for this chat',
              ),
              if (!isQuickChatInfo(info) &&
                  '${info['cwd'] ?? ''}'.trim().isNotEmpty)
                _menuItem(
                  p,
                  'project-secrets',
                  Icons.vpn_key_outlined,
                  'Project secrets & env…',
                ),
              if (chatRequestCounts(info) case final c?
                  when c.open == 0 && c.answers == 0)
                _menuItem(p, 'requests', Icons.checklist, 'Finished requests'),
              if (addonOn(widget.core, 'voice'))
                _menuItem(
                  p,
                  'read-aloud',
                  Icons.record_voice_over_outlined,
                  'Read replies aloud',
                  state: ReadAloud.instance.config.value.chats ? 'on' : 'off',
                ),
              _menuItem(
                p,
                'workspace',
                Icons.workspaces_outlined,
                'Move to workspace…',
                state: '${info['workspace'] ?? ''}'.isEmpty
                    ? null
                    : '${info['workspace']}',
              ),
              if (canMoveChat(info))
                _menuItem(
                  p,
                  'project',
                  Icons.drive_file_move_outline,
                  'Move to project…',
                ),
              const PopupMenuDivider(),
              _menuItem(
                p,
                'copy',
                Icons.copy_all_outlined,
                'Copy conversation',
              ),
              if ((info['terminal'] as List?)?.isNotEmpty == true)
                _menuItem(
                  p,
                  'terminal',
                  Icons.terminal,
                  'Copy command to continue in a terminal',
                ),
              _menuItem(p, 'refresh', Icons.refresh, 'Refresh chat'),
              if (info['live'] == true)
                _menuItem(
                  p,
                  'stop',
                  Icons.power_settings_new,
                  'Stop the agent (resume later)',
                ),
              const PopupMenuDivider(),
              _menuItem(
                p,
                'delete',
                Icons.delete_outline,
                'Remove from Covey',
                color: p.danger,
              ),
            ],
          ),
        ],
      ),
    );
  }

  PopupMenuItem<String> _menuItem(
    AgentsPalette p,
    String value,
    IconData icon,
    String label, {
    String? state,
    Color? color,
  }) => PopupMenuItem<String>(
    key: ValueKey('menu-$value'),
    value: value,
    height: 44,
    child: Row(
      children: [
        Icon(icon, size: 20, color: color ?? p.muted),
        const SizedBox(width: 14),
        Expanded(
          child: Text(
            label,
            style: TextStyle(fontSize: 14, color: color ?? p.foreground),
          ),
        ),
        if (state != null) ...[
          const SizedBox(width: 10),
          Text(
            state,
            style: TextStyle(
              fontSize: 12,
              fontWeight: FontWeight.w600,
              color: state == 'off' ? p.tertiary : p.primary,
            ),
          ),
        ],
      ],
    ),
  );

  /// Whether this device currently receives alerts for this chat.
  bool _alertsSubscribed(Map info) {
    final me = widget.selfId ?? '';
    if (info['alerts_set'] == true) {
      final list = (info['alerts_to'] as List?) ?? const [];
      return (t.host == null && list.contains('self')) ||
          (me.isNotEmpty && list.contains(me));
    }
    return t.host == null || (me.isNotEmpty && '${info['origin'] ?? ''}' == me);
  }

  /// Sign-ins in short: how many take turns, else the one the chat runs on.
  String _signinState(Map info) {
    final n =
        (((info['plan'] as Map?)?['targets'] as List?) ?? const []).length;
    if (n > 1) return '$n in turn';
    final a = '${info['account_label'] ?? info['account'] ?? ''}';
    return a.isEmpty || a == 'default' ? 'default' : a;
  }

  /// The chat's sign-ins: switch now, or the ones that take turns at usage limits.
  Future<void> _pickSignins() async {
    final Map<String, dynamic> ov;
    try {
      ov = await client.overview(t.host);
    } catch (e) {
      if (mounted) setState(() => _notice = agentsErrorText(e));
      return;
    }
    if (_quotas.isEmpty) {
      final cached = [
        for (final q in (ov['quotas'] as List?) ?? const [])
          if (q is Map) Map<String, dynamic>.from(q),
      ];
      if (cached.isNotEmpty && mounted) {
        setState(() => _quotas = cached);
        unawaited(_loadSigninLimits());
      } else {
        await _loadSigninLimits();
      }
    }
    final targets = signinTargets(ov);
    final groups = [
      for (final g in (ov['profile_groups'] as List?) ?? const [])
        if ('$g'.trim().isNotEmpty) '$g'.trim(),
    ];
    if (groups.isNotEmpty && mounted) {
      setState(() => _profileGroups = groups);
    }
    if (!mounted) return;
    final change = await showModalBottomSheet<Map<String, dynamic>>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (sheet) => SigninsSheet(
        info: Map<String, dynamic>.from(t.info),
        targets: targets,
        quotas: _quotas,
        knownModels: mergeKnownModels(
          (ov['known_models'] as Map?) ?? const {},
          widget.fallbackKnownModels,
        ),
        lastChoices: (ov['last_choices'] as Map?) ?? const {},
        readModels: (provider, account) =>
            client.profileModels(t.host, provider, account),
        profileGroups: _profileGroups.isNotEmpty
            ? _profileGroups
            : kDefaultProfileGroups,
        onSignIn: (q) async {
          final added = await showSigninDialog(
            sheet,
            client: client,
            host: t.host,
            provider: '${q['provider']}',
            again: '${q['account'] ?? ''}',
          );
          if (added == null) return null;
          await _loadSigninLimits(refresh: true);
          return _quotas;
        },
        onAddGroup: () => _addProfileGroup(sheet),
        onMoveGroup: _moveProfileGroup,
      ),
    );
    if (change == null || !mounted) return;
    await _run(() async {
      final info = await client.configure(t.host, t.id, change);
      if (info['id'] != null && info['id'] != t.id) {
        widget.onOpenChat?.call(info);
      }
    });
  }

  /// Moves this chat to another workspace (Personal, one the owner named, or a new one).
  Future<void> _pickWorkspace() async {
    List<String> workspaces = const ['Personal'];
    try {
      final ov = await client.overview(t.host);
      final raw = ov['workspaces'];
      if (raw is List && raw.isNotEmpty) {
        workspaces = [for (final w in raw) '$w'];
      }
    } catch (_) {}
    if (!mounted) return;
    final chosen = await showMoveToNamedGroupSheet(
      context,
      title: 'Move to workspace',
      current: '${t.info['workspace'] ?? ''}',
      groups: workspaces,
      pickKeyPrefix: 'chat-move-workspace-',
      newKey: const ValueKey('chat-move-workspace-new'),
      newLabel: 'New workspace…',
      onAdd: () async {
        final name = await showAddNamedGroupDialog(
          context,
          title: 'New workspace',
          hintText: 'Workspace name',
          inputKey: const ValueKey('workspace-new-input'),
          saveKey: const ValueKey('workspace-new-save'),
        );
        if (name == null || name.isEmpty) return null;
        if (!workspaces.any((w) => w.toLowerCase() == name.toLowerCase())) {
          try {
            await client.saveWorkspaces(t.host, [...workspaces, name]);
          } catch (_) {}
        }
        return name;
      },
    );
    if (chosen == null || !mounted) return;
    await _configure({'workspace': chosen});
  }

  /// The route this device reaches the chat's device by (LAN, Tailscale, Relay…), as Terminal
  /// and Files show theirs; none for a chat on this device.
  Widget? _linkChip() {
    final host = t.host;
    if (host == null || !t.loaded || t.error != null) return null;
    return PeerLinkBadge(
      key: const ValueKey('chat-link'),
      core: widget.core,
      peer: host,
      service: 'chat',
    );
  }

  /// Something the panel shows by itself: an open request or a saved answer.
  static bool _hasRequests(
    ({int open, int answers, int rev, int active, int blocked, int total})? c,
  ) => c != null && c.open + c.answers > 0;

  /// Opens the owner's requests and answers; nothing while there is neither (More has the
  /// finished ones then).
  Widget? _requestsChip() {
    final c = chatRequestCounts(t.info);
    if (!_hasRequests(c)) return null;
    return RequestsChip(
      key: const ValueKey('chat-requests'),
      open: c!.open,
      blocked: c.blocked,
      answers: c.answers,
      selected: _requestsShown,
      onTap: () => unawaited(_toggleRequests()),
    );
  }

  /// The finished list opened from More, for this visit to the chat only.
  bool _requestsForced = false;

  bool get _requestsShown {
    if (!_sideBySide || _steps.isNotEmpty) return false;
    final c = chatRequestCounts(t.info);
    return _requestsForced || chatRequestsPanel.value && _hasRequests(c);
  }

  Future<void> _toggleRequests() async {
    if (_sideBySide) {
      final on = !_requestsShown;
      setState(() {
        _requestsForced = on;
        if (on) _steps.clear();
      });
      if (_hasRequests(chatRequestCounts(t.info))) {
        await _saveRequestsPanel(widget.core, on);
      }
      if (mounted) setState(() {});
      return;
    }
    await showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (sheet) {
        final keyboard = MediaQuery.viewInsetsOf(sheet).bottom;
        return Padding(
          padding: EdgeInsets.only(bottom: keyboard),
          child: SafeArea(
            child: ConstrainedBox(
              constraints: BoxConstraints(
                maxHeight: (MediaQuery.sizeOf(sheet).height - keyboard) * 0.8,
              ),
              child: ListenableBuilder(
                listenable: t,
                builder: (_, _) => _requestsPanel(
                  onMention: (mention) {
                    Navigator.pop(sheet);
                    _insertMention(mention);
                  },
                ),
              ),
            ),
          ),
        );
      },
    );
  }

  Widget _requestsPanel({
    VoidCallback? onClose,
    void Function(String)? onMention,
  }) => RequestsPanel(
    client: client,
    host: t.host,
    id: t.id,
    rev: chatRequestCounts(t.info)?.rev ?? 0,
    onMention: onMention ?? _insertMention,
    onClose: onClose,
    onLink: _openLink,
    onPath: _openPath,
  );

  /// Puts "request #3 (title)" or "answer #3 (question)" where the owner is writing; the agent
  /// gets its details.
  void _insertMention(String mention) {
    final v = _input.value;
    final at = v.selection.isValid ? v.selection.baseOffset : v.text.length;
    final before = v.text.substring(0, at);
    final insert =
        '${before.isEmpty || before.endsWith(' ') || before.endsWith('\n') ? '' : ' '}'
        '$mention';
    _input.value = TextEditingValue(
      text: before + insert + v.text.substring(at),
      selection: TextSelection.collapsed(offset: at + insert.length),
    );
    _focus.requestFocus();
  }

  /// One small button with tiny rings: the context used up to where the agent compacts by
  /// itself (Claude Code and Codex count it so), then what the sign-in's main windows (5h,
  /// day, week, month) have left. Hovering or long-pressing shows full context and reset
  /// details; tapping opens the usage card.
  Widget? _usageGauge(AgentsPalette p, {required bool wide}) {
    final limits = chatModelLimits(t.info, _limits(t.info));
    final usage = t.info['usage'] is Map ? t.info['usage'] as Map : null;
    final size = (usage?['context_size'] as num?)?.toDouble() ?? 0;
    final limit = chatContextLimit(usage);
    final used = (usage?['context_used'] as num?)?.toDouble() ?? 0;
    final signedOut = _signedOut;
    if (limits.isEmpty && limit <= 0 && !signedOut) {
      return null;
    }
    // One figure per window length, using the tightest limit that applies to this model.
    final main = <String, Map>{};
    for (final l in limits) {
      final base = _windowName('${l['window'] ?? ''}'.split('·').first.trim());
      final had = main[base];
      if (had == null || chatLimitLeft(l) < chatLimitLeft(had)) main[base] = l;
    }
    int rank(String w) => switch (w) {
      '5h' => 0,
      'day' => 1,
      'wk' => 2,
      'mo' => 3,
      _ => 4,
    };
    final windows = main.keys.toList()
      ..sort((a, b) => rank(a).compareTo(rank(b)));
    final now = DateTime.now();
    final ctxUsed = chatContextUsed(usage);
    final tokenLine = chatTokenLine(t.info);
    final worked = chatWorked(t.info, now);
    final tip = [
      if (signedOut) 'This sign-in needs attention',
      if (limit > 0)
        limit < size
            ? 'Context: ${ctxUsed.round()}% used · ${chatTokens(used)} / ${chatTokens(limit)} (compacts at ${chatTokens(limit)} of ${chatTokens(size)})'
            : 'Context: ${ctxUsed.round()}% used · ${chatTokens(used)} / ${chatTokens(limit)}',
      if (tokenLine.isNotEmpty) 'Tokens: $tokenLine',
      if (worked.inSeconds > 0) 'Worked: ${chatDuration(worked)}',
      for (final l in limits)
        () {
          final reset = limitResetShort(l, now);
          final base =
              '${chatWindowTitle('${l['window'] ?? ''}')}: ${chatLimitLeft(l).round()}% left';
          return reset.isEmpty ? base : '$base ($reset)';
        }(),
    ].join('\n');
    // The compact composer keeps the tightest window visible; the details contain the rest.
    final tightest = windows.isEmpty
        ? null
        : windows.reduce(
            (a, b) => chatLimitLeft(main[b]!) < chatLimitLeft(main[a]!) ? b : a,
          );
    final shown = wide || windows.length <= 2
        ? windows
        : windows.take(2).contains(tightest)
        ? windows.take(2).toList()
        : [windows.first, tightest!];
    return Tooltip(
      message: tip,
      waitDuration: const Duration(milliseconds: 250),
      showDuration: const Duration(seconds: 6),
      child: Semantics(
        label: tip,
        button: true,
        excludeSemantics: true,
        child: UsagePill(
          key: const ValueKey('chat-usage'),
          onTap: () => unawaited(_openUsageCard()),
          parts: [
            if (limit > 0)
              UsagePillPart(
                key: const ValueKey('usage-context'),
                fill: ctxUsed,
                text: 'ctx ${ctxUsed.round()}%',
                color: chatLeftColor(p, 100 - ctxUsed),
              ),
            if (!signedOut)
              for (final w in shown)
                UsagePillPart(
                  key: ValueKey('usage-limit-$w'),
                  fill: chatLimitLeft(main[w]!),
                  text: '$w ${chatLimitLeft(main[w]!).round()}',
                  color: chatLeftColor(p, chatLimitLeft(main[w]!)),
                ),
          ],
          trailing: signedOut
              ? Text(
                  'Sign in',
                  key: const ValueKey('usage-signed-out'),
                  style: TextStyle(
                    fontSize: 11,
                    fontWeight: FontWeight.w600,
                    color: p.warning,
                  ),
                )
              : null,
        ),
      ),
    );
  }

  /// Whether the agent has reported context, tokens or cost for this chat yet.
  static bool _hasUsage(Map info) {
    final u = info['usage'] is Map ? info['usage'] as Map : const {};
    return [
      'context_size',
      'input_tokens',
      'cost_usd',
    ].any((k) => ((u[k] as num?) ?? 0) > 0);
  }

  /// Which devices hear about this chat: the one that started it, and any that subscribed.
  /// Any device can remove another; nothing else on the owner's devices rings.
  Future<void> _openAlerts() async {
    List<Map<String, dynamic>>? list;
    String? error;
    var busy = false;
    await showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      builder: (sheet) => StatefulBuilder(
        builder: (sheet, setSheet) {
          final p = AgentsPalette.of(sheet);
          Future<void> run(
            Future<List<Map<String, dynamic>>> Function() f,
          ) async {
            if (!sheet.mounted || busy) return;
            setSheet(() => busy = true);
            try {
              final l = await f();
              if (sheet.mounted) setSheet(() => (list, error) = (l, null));
            } catch (e) {
              if (sheet.mounted) setSheet(() => error = agentsErrorText(e));
            } finally {
              if (sheet.mounted) setSheet(() => busy = false);
            }
          }

          if (list == null && error == null && !busy) {
            WidgetsBinding.instance.addPostFrameCallback((_) {
              if (list == null && error == null) {
                unawaited(run(() => client.chatAlerts(t.host, t.id)));
              }
            });
          }
          final mine = list?.any((d) => d['you'] == true) ?? false;
          return SafeArea(
            child: ListView(
              key: const ValueKey('chat-alerts'),
              padding: EdgeInsets.zero,
              shrinkWrap: true,
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
                  child: Text(
                    _projectSettings
                        ? 'Alerts for this project'
                        : 'Alerts for this chat',
                    style: TextStyle(
                      fontSize: 17,
                      fontWeight: FontWeight.w700,
                      color: p.foreground,
                    ),
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
                  child: Text(
                    _projectSettings
                        ? 'These devices receive alerts from chats in this project. Questions also go to the device operating the chat.'
                        : 'These devices receive chat alerts. Questions also go to the device operating the chat.',
                    style: TextStyle(fontSize: 13, color: p.muted),
                  ),
                ),
                if (error != null)
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 20),
                    child: Text(error!, style: TextStyle(color: p.danger)),
                  ),
                for (final d in list ?? const <Map<String, dynamic>>[])
                  ListTile(
                    key: ValueKey('chat-alert-${d['device']}'),
                    leading: const Icon(Icons.notifications_active_outlined),
                    title: Text(
                      d['you'] == true ? 'This device' : '${d['name']}',
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                    ),
                    trailing: IconButton(
                      key: ValueKey('chat-alert-remove-${d['device']}'),
                      tooltip: 'Stop alerts on ${d['name']}',
                      icon: const Icon(Icons.notifications_off_outlined),
                      onPressed: busy
                          ? null
                          : () => unawaited(
                              run(
                                () => client.setChatAlert(
                                  t.host,
                                  t.id,
                                  device: '${d['device']}',
                                  on: false,
                                ),
                              ),
                            ),
                    ),
                  ),
                if (list != null && list!.isEmpty)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(20, 4, 20, 4),
                    child: Text(
                      'No device gets alerts for this chat.',
                      style: TextStyle(color: p.muted),
                    ),
                  ),
                if (list != null && !mine)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
                    child: FilledButton.icon(
                      key: const ValueKey('chat-alert-subscribe'),
                      onPressed: busy
                          ? null
                          : () => unawaited(
                              run(
                                () =>
                                    client.setChatAlert(t.host, t.id, on: true),
                              ),
                            ),
                      icon: const Icon(Icons.notifications_outlined),
                      label: const Text('Get alerts on this device'),
                    ),
                  ),
                const SizedBox(height: 8),
              ],
            ),
          );
        },
      ),
    );
  }

  /// A compact card: this chat's context, tokens and cost, then every sign-in's windows on the
  /// chat's device with what is left and when each resets. Details opens the full Usage sheet.
  Future<void> _openUsageCard() async {
    unawaited(_loadSigninLimits(refresh: true));
    await showModalBottomSheet<void>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (sheet) => ListenableBuilder(
        listenable: t,
        builder: (sheet, _) => StatefulBuilder(
          builder: (sheet, setSheet) {
            final p = AgentsPalette.of(sheet);
            return SafeArea(
              child: ConstrainedBox(
                constraints: BoxConstraints(
                  maxHeight: MediaQuery.sizeOf(sheet).height * 0.8,
                ),
                child: SingleChildScrollView(
                  key: const ValueKey('usage-card'),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Padding(
                        padding: const EdgeInsets.fromLTRB(16, 0, 8, 0),
                        child: Row(
                          children: [
                            Text(
                              'Usage',
                              style: TextStyle(
                                fontSize: 17,
                                fontWeight: FontWeight.w700,
                                color: p.foreground,
                              ),
                            ),
                            const Spacer(),
                            TextButton(
                              key: const ValueKey('usage-card-details'),
                              onPressed: () {
                                Navigator.pop(sheet);
                                unawaited(_openUsage());
                              },
                              child: const Text('Details'),
                            ),
                          ],
                        ),
                      ),
                      if (_hasUsage(t.info) ||
                          !_quotasShowSignin ||
                          _canSetCompact)
                        Padding(
                          padding: const EdgeInsets.fromLTRB(4, 2, 4, 8),
                          child: AgentsCard(
                            padding: EdgeInsets.zero,
                            child: Column(
                              crossAxisAlignment: CrossAxisAlignment.stretch,
                              children: [
                                ChatUsagePanel(
                                  info: t.info,
                                  title: 'This chat',
                                  // The limits list below shows its sign-in when the
                                  // device read it; until then the chat's own windows.
                                  limits: _quotasShowSignin
                                      ? const []
                                      : _limits(t.info),
                                ),
                                if (_canSetCompact) _compactRow(p, sheet),
                              ],
                            ),
                          ),
                        ),
                      Padding(
                        padding: const EdgeInsets.fromLTRB(4, 0, 4, 8),
                        child: AgentsCard(
                          padding: EdgeInsets.zero,
                          child: AccountLimitsPanel(
                            quotas: _quotas,
                            open: true,
                            foldable: false,
                            topBorder: false,
                            onToggle: () {},
                            title: 'Limits · ${widget.hostName(t.host)}',
                            profileGroups: _profileGroups.isNotEmpty
                                ? _profileGroups
                                : kDefaultProfileGroups,
                            onAddGroup: () async {
                              final added = await _addProfileGroup(sheet);
                              setSheet(() {});
                              return added;
                            },
                            onMoveGroup: (q, g) async {
                              await _moveProfileGroup(q, g);
                              setSheet(() {});
                            },
                            onRefresh: () async {
                              await _loadSigninLimits(refresh: true);
                              setSheet(() {});
                            },
                            onSignIn: (q) async {
                              final added = await showSigninDialog(
                                sheet,
                                client: client,
                                host: t.host,
                                provider: '${q['provider']}',
                                again: '${q['account'] ?? ''}',
                              );
                              if (added == null) return;
                              await _loadSigninLimits(refresh: true);
                              setSheet(() {});
                            },
                            highlight:
                                '${t.info['provider'] ?? ''}/${t.info['account'] ?? ''}',
                            maxHeight: MediaQuery.sizeOf(sheet).height * 0.55,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            );
          },
        ),
      ),
    );
  }

  bool get _canSetCompact =>
      kCompactSizeAgents.contains('${t.info['provider'] ?? ''}');

  Widget _compactRow(AgentsPalette p, BuildContext sheet) => InkWell(
    key: const ValueKey('usage-compact'),
    onTap: () => unawaited(
      showCompactSize(
        sheet,
        client: client,
        host: t.host,
        provider: '${t.info['provider'] ?? ''}',
        account: '${t.info['account'] ?? ''}',
        profile: _profileName,
        info: t.info,
        onChat: (tokens) async {
          final info = await client.configure(t.host, t.id, {
            'compact_tokens': tokens,
          });
          // An older Covey ignores what it does not know and answers all the same.
          if (((info['compact_tokens'] as num?) ?? 0) != tokens) {
            throw ChatError('not_found', '');
          }
        },
      ),
    ),
    child: Padding(
      padding: const EdgeInsets.fromLTRB(14, 0, 8, 0),
      child: SizedBox(
        height: 44,
        child: Row(
          children: [
            Text(
              'Auto-compact at',
              style: TextStyle(fontSize: 13, color: p.foreground),
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Text(
                compactSizeLabel(t.info),
                textAlign: TextAlign.end,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 13, color: p.muted),
              ),
            ),
            Icon(Icons.chevron_right, size: 20, color: p.muted),
          ],
        ),
      ),
    ),
  );

  /// The sign-in's profile as the owner knows it.
  String get _profileName {
    final a = '${t.info['account_label'] ?? t.info['account'] ?? ''}'.trim();
    return a.isEmpty || a == 'default'
        ? '${t.info['provider_name'] ?? 'this profile'}'
        : a;
  }

  Future<void> _openUsage() => showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (_) => UsageSheet(
      limits: _limits(t.info),
      worked: chatWorked(t.info),
      usage: t.info['usage'] is Map ? t.info['usage'] as Map : null,
      provider: '${t.info['provider_name'] ?? ''}',
      account: '${t.info['account'] ?? ''}',
    ),
  );

  Future<void> _openContext(int tab) => showModalBottomSheet<void>(
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    builder: (_) => ChatContextSheet(
      client: client,
      host: t.host,
      id: t.id,
      initialTab: tab,
    ),
  );

  /// The owner's PIN for the credential the agent waits for, or the credential itself when
  /// the Agent Hub does not have it (both kept off the conversation).
  Future<void> _enterSecretPin() async {
    final w = t.info['secret_wait'];
    if (w is! Map) return;
    if (w['add'] == true) {
      final name = '${w['name']}';
      await showCredentialEditor(
        context,
        client: client,
        host: t.host,
        initialName: name,
        initialKind: credentialKindFor(name),
        fixedName: true,
      );
      return;
    }
    final device = '${w['device'] ?? ''}';
    await _unlockChat(
      device: device.isEmpty ? null : device,
      deviceName: device.isEmpty ? null : '${w['device_name'] ?? device}',
      need: '${w['name']}',
    );
  }

  Future<void> _unlockChat({
    String? device,
    String? deviceName,
    String? need,
  }) async {
    try {
      await unlockHubChat(
        context,
        client: client,
        host: t.host,
        hostName: widget.hostName(t.host),
        chat: t.id,
        device: device,
        deviceName: deviceName,
        need: need,
      );
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.maybeOf(context)
            ?.showSnackBar(SnackBar(content: Text(hubErrorText(e))));
      }
    }
  }

  Future<void> _openBackgroundChats() => showBackgroundChats(
    context,
    client: client,
    host: t.host,
    id: t.id,
    onOpen: (info) => widget.onOpenChat?.call(info),
  );

  /// Stops the turn, the agent's helpers and its background chats, once confirmed.
  Future<void> _stopEverything() async {
    if (await confirmStopEverything(context, t.info) && mounted) {
      await _run(() => client.action(t.host, t.id, 'stop-all'));
    }
  }

  Future<void> _menu(String v) async {
    switch (v) {
      case 'browser':
        await _toggleBrowser();
      case 'copy':
        final name = '${t.info['provider_name'] ?? 'Agent'}';
        final parts = <String>[];
        var agentTurn = false; // the agent is named once per turn
        for (final it in t.items) {
          final text = '${it['text'] ?? ''}'.trim();
          if (it['kind'] == 'user') agentTurn = false;
          if (text.isEmpty) continue;
          if (it['kind'] == 'user') parts.add('**You:** $text');
          if (it['kind'] == 'text') {
            parts.add(agentTurn ? text : '**$name:** $text');
            agentTurn = true;
          }
        }
        await Clipboard.setData(ClipboardData(text: parts.join('\n\n')));
        if (mounted) {
          ScaffoldMessenger.maybeOf(
            context,
          )?.showSnackBar(const SnackBar(content: Text('Conversation copied')));
        }
      case 'instructions':
        await _openContext(0);
      case 'mcp':
        await _openContext(1);
      case 'usage':
        await _openUsage();
      case 'alerts':
        await _openAlerts();
      case 'requests':
        await _toggleRequests();
      case 'read-aloud':
        await _toggleReadAloud();
      case 'hub':
        if (t.info['hub_unlocked'] == true) {
          await _run(() => client.lockChatCredentials(t.host, t.id));
        } else {
          await _unlockChat();
        }
      case 'project-secrets':
        final cwd = '${t.info['cwd'] ?? ''}'.trim();
        if (cwd.isNotEmpty && !isQuickChatInfo(t.info)) {
          await showProjectSecretsSheet(
            context,
            client: client,
            hostId: t.host,
            hostName: widget.hostName(t.host),
            folderPath: cwd,
          );
        }
      case 'loop':
        await _pickLoop();
      case 'retry':
        await _pickRetry();
      case 'signins':
        await _pickSignins();
      case 'workspace':
        await _pickWorkspace();
      case 'project':
        await _run(() => moveChatToProject(context, client, t.host, t.info));
      case 'failover':
        await _configure({'failover': t.info['failover'] != true});
      case 'stop':
        await _run(() => client.action(t.host, t.id, 'stop'));
      case 'stop-all':
        await _stopEverything();
      case 'keep':
        await _run(() => client.action(t.host, t.id, 'keep'));
      case 'refresh':
        t.resync();
      case 'terminal':
        final cmd = [
          for (final a in (t.info['terminal'] as List?) ?? const [])
            _shellQuote('$a'),
        ].join(' ');
        final cwd = '${t.info['cwd'] ?? ''}';
        await Clipboard.setData(
          ClipboardData(
            text: cwd.isEmpty ? cmd : 'cd ${_shellQuote(cwd)} && $cmd',
          ),
        );
        if (mounted) {
          ScaffoldMessenger.maybeOf(context)?.showSnackBar(
            const SnackBar(
              content: Text(
                'Copied. Stop the agent here before continuing it in a terminal.',
              ),
            ),
          );
        }
      case 'delete':
        if (_removingChat) return;
        final thread = t;
        _removingChat = true;
        final ok = await confirmChatRemoval(context, thread.info);
        if (!mounted || t != thread) return;
        if (ok != true) {
          _removingChat = false;
          _changed();
          return;
        }
        try {
          await client.delete(thread.host, thread.id);
        } catch (e) {
          if (mounted && t == thread) {
            _removingChat = false;
            showCoveyNotice(
              context,
              'Could not remove the chat. ${agentsErrorText(e)}',
            );
          }
          return;
        }
        if (mounted && t == thread) widget.onDeleted?.call();
    }
  }

  // --- timeline ---

  double _chatInset(double defaultInset) =>
      Theme.of(context).platform == TargetPlatform.android &&
          MediaQuery.sizeOf(context).width < 600
      ? coveyKeyboardKeyInset
      : defaultInset;

  Future<void> _showEarlier() async {
    await _run(() async {
      try {
        await t.loadOlder();
        _earlierAutoPaused = false;
      } catch (_) {
        _earlierAutoPaused = true;
        rethrow;
      }
    });
  }

  Widget _earlierButton() => Center(
    child: TextButton(
      onPressed: t.loadingOlder ? null : () => unawaited(_showEarlier()),
      child: Text(
        t.showOlderLoading
            ? 'Loading earlier messages…'
            : 'Show earlier messages',
      ),
    ),
  );

  Widget _timeline(AgentsPalette p) {
    if (!t.loaded) {
      return const Center(child: CircularProgressIndicator(strokeWidth: 2));
    }
    final blocks = _blocks();
    final extra = t.more ? 1 : 0;
    if (blocks.isEmpty) {
      if (t.more && t.items.isNotEmpty) return _earlierButton();
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(32),
          child: Text(
            t.status == 'starting'
                ? 'Starting the agent…'
                : 'Send a message to start.',
            style: TextStyle(color: p.muted),
          ),
        ),
      );
    }
    final turns = _turns(blocks);
    return SelectionArea(
      child: NotificationListener<ScrollUpdateNotification>(
        onNotification: (scroll) {
          // In the reversed list, moving toward older messages increases the offset.
          if (t.autoOlder &&
              !_earlierAutoPaused &&
              t.more &&
              !t.loadingOlder &&
              scroll.depth == 0 &&
              (scroll.scrollDelta ?? 0) > 0 &&
              scroll.metrics.extentAfter < 144) {
            WidgetsBinding.instance.addPostFrameCallback((_) {
              if (mounted && !_earlierAutoPaused && t.more && !t.loadingOlder) {
                unawaited(_showEarlier());
              }
            });
          }
          return false;
        },
        child: ListView.builder(
          controller: _scroll,
          physics: _reading.physics,
          reverse: true,
          padding: const EdgeInsets.fromLTRB(0, 12, 0, 12),
          itemCount: turns.length + extra,
          itemBuilder: (context, i) {
            if (i == turns.length) {
              // This device's own chat pages by itself: a line only while a page is slow,
              // the button only after a page failed.
              if (t.host == null && !_earlierAutoPaused) {
                return t.showOlderLoading
                    ? Padding(
                        padding: const EdgeInsets.all(12),
                        child: Center(
                          child: Text(
                            'Loading earlier messages…',
                            style: TextStyle(color: p.muted),
                          ),
                        ),
                      )
                    : const SizedBox(height: 48);
              }
              return _earlierButton();
            }
            final turn = turns[turns.length - 1 - i];
            // The newest turn grows as the agent writes; while the owner reads further up,
            // the list holds still instead of shifting with every line.
            return KeepReadingPlace(
              key: ValueKey('chat-turn-${turn.first.first['id']}'),
              anchor: _reading,
              enabled: i == 0,
              child: Padding(
                padding: EdgeInsets.symmetric(
                  horizontal: _chatInset(14),
                  vertical: 5,
                ),
                child: turn.first.first['kind'] == 'user'
                    ? _item(p, turn.first.first)
                    : _turn(p, turn, last: i == 0),
              ),
            );
          },
        ),
      ),
    );
  }

  /// Splits the blocks into your prompts and the agent's turns between them: one turn is
  /// everything the agent did for one prompt.
  List<List<List<Map<String, dynamic>>>> _turns(
    List<List<Map<String, dynamic>>> blocks,
  ) {
    final out = <List<List<Map<String, dynamic>>>>[];
    for (final b in blocks) {
      final user = b.first['kind'] == 'user';
      if (user || out.isEmpty || out.last.first.first['kind'] == 'user') {
        out.add([b]);
      } else {
        out.last.add(b);
      }
    }
    return out;
  }

  /// One agent turn as one piece: its replies, thoughts and steps together, with a single
  /// copy button for the whole reply once the turn has ended.
  Widget _turn(
    AgentsPalette p,
    List<List<Map<String, dynamic>>> blocks, {
    required bool last,
  }) {
    final reply = [
      for (final b in blocks)
        for (final it in b)
          if (it['kind'] == 'text') '${it['text'] ?? ''}'.trim(),
    ].where((s) => s.isNotEmpty).join('\n\n');
    final running = last && (t.status == 'working' || t.status == 'starting');
    final children = <Widget>[
      for (var i = 0; i < blocks.length; i++)
        Padding(
          padding: EdgeInsets.only(top: i == 0 ? 0 : 10),
          child: switch (blocks[i].first['kind']) {
            'tool' => _toolGroup(p, blocks[i]),
            'text' => _reply(p, blocks[i]),
            _ => _item(p, blocks[i].first),
          },
        ),
      if (reply.isNotEmpty && !running)
        Align(
          alignment: Alignment.centerLeft,
          child: Padding(
            padding: const EdgeInsets.only(top: 2),
            // The whole reply: copy it, hear it, or open it as plain text to select any part.
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                CopyButton(
                  key: ValueKey('turn-copy-${blocks.last.last['id']}'),
                  text: reply,
                  tooltip: 'Copy reply',
                ),
                if (addonOn(widget.core, 'voice'))
                  ReadAloudButton(
                    key: ValueKey('turn-speak-${blocks.last.last['id']}'),
                    text: reply,
                  ),
                SelectTextButton(
                  key: ValueKey('turn-select-${blocks.last.last['id']}'),
                  text: reply,
                ),
              ],
            ),
          ),
        ),
    ];
    final body = Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: children,
    );
    // On a theme with its own backdrop (Circuit) the turn sits on one card, so it never runs
    // into the backdrop's lines or your messages.
    if (!p.backdrop) return body;
    return Container(
      key: ValueKey('reply-card-${blocks.first.first['id']}'),
      padding: const EdgeInsets.fromLTRB(14, 10, 14, 6),
      decoration: BoxDecoration(
        color: p.card.withValues(alpha: 0.94),
        borderRadius: BorderRadius.circular(14),
        border: Border.all(color: p.border),
      ),
      child: body,
    );
  }

  /// Consecutive reply texts read as one reply.
  Widget _reply(AgentsPalette p, List<Map<String, dynamic>> texts) =>
      MarkdownView(
        key: ValueKey('reply-${texts.first['id']}'),
        data: [for (final it in texts) '${it['text'] ?? ''}'.trim()]
            .where((s) => s.isNotEmpty)
            .join('\n\n'),
        selectable: false,
        onLinkTap: _openLink,
        onPathTap: _openPath,
        anyPath: true,
      );

  /// Groups consecutive tool steps into one card and consecutive reply texts into one reply.
  List<List<Map<String, dynamic>>> _blocks() {
    final out = <List<Map<String, dynamic>>>[];
    for (final it in t.items) {
      final kind = it['kind'];
      if (kind == 'request' && (it['request'] as Map?)?['state'] == 'open') {
        continue; // shown in the dock
      }
      if (kind == 'user' && it['queued'] == true) {
        continue; // shown above the composer until the agent reads it
      }
      if ('${it['parent'] ?? ''}'.isNotEmpty &&
          t.byId('${it['parent']}') != null) {
        continue; // shown inside its subagent's card
      }
      if ((kind == 'tool' || kind == 'text') &&
          out.isNotEmpty &&
          out.last.first['kind'] == kind) {
        out.last.add(it);
      } else {
        out.add([it]);
      }
    }
    return out;
  }

  Widget _item(AgentsPalette p, Map<String, dynamic> it) {
    final text = '${it['text'] ?? ''}';
    switch (it['kind']) {
      case 'user':
        final files = [
          for (final f in (it['files'] as List?) ?? const [])
            if (f is Map) f,
        ];
        final bubble = text.isEmpty
            ? null
            : Align(
                alignment: Alignment.centerRight,
                child: ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 560),
                  child: Container(
                    key: ValueKey('user-${it['id']}'),
                    padding: const EdgeInsets.symmetric(
                      horizontal: 14,
                      vertical: 10,
                    ),
                    decoration: BoxDecoration(
                      color: p.userBubble,
                      border: Border.all(color: p.userBorder),
                      borderRadius: const BorderRadius.only(
                        topLeft: Radius.circular(18),
                        topRight: Radius.circular(18),
                        bottomLeft: Radius.circular(18),
                        bottomRight: Radius.circular(6),
                      ),
                    ),
                    child: looksLikeMarkdown(text)
                        ? MarkdownView(
                            key: ValueKey('user-md-${it['id']}'),
                            data: text,
                            selectable: false,
                            shrinkWrap: true,
                            baseStyle: TextStyle(
                              color: p.onUserBubble,
                              fontSize: 15,
                              height: 1.4,
                            ),
                            onLinkTap: _openLink,
                            onPathTap: _openPath,
                            anyPath: true,
                          )
                        : Text(
                            text,
                            style: TextStyle(
                              color: p.onUserBubble,
                              fontSize: 15,
                              height: 1.4,
                            ),
                          ),
                  ),
                ).copyable(text, end: true, key: ValueKey('copy-${it['id']}')),
              );
        if (files.isEmpty) return bubble ?? const SizedBox.shrink();
        return Column(
          crossAxisAlignment: CrossAxisAlignment.end,
          mainAxisSize: MainAxisSize.min,
          children: [
            ?bubble,
            if (bubble != null) const SizedBox(height: 6),
            Align(
              alignment: Alignment.centerRight,
              child: ConstrainedBox(
                key: ValueKey('user-files-${it['id']}'),
                constraints: const BoxConstraints(maxWidth: 560),
                child: SentFiles(
                  files: files,
                  cacheKey: '${t.host}|${t.id}',
                  load: (path) => client.attachment(t.host, t.id, path),
                ),
              ),
            ),
          ],
        );
      case 'text':
        return _reply(p, [it]);
      case 'thought':
        return _thought(p, it);
      case 'plan':
        return _plan(p, it);
      case 'request':
        return _answeredRequest(p, it);
      case 'open':
        return _openItem(p, it);
      case 'notice' when it['notice_kind'] != null:
        final (label, icon) = switch (it['notice_kind']) {
          'warning' => ('Warning', Icons.warning_amber_rounded),
          'alert' => ('Alert', Icons.notifications_outlined),
          'tip' => ('Tip', Icons.lightbulb_outline),
          'offer' => ('Offer', Icons.local_offer_outlined),
          _ => ('Notice', Icons.info_outline),
        };
        final urgent = const {'warning', 'alert'}.contains(it['notice_kind']);
        final accent = urgent ? p.warning : p.primary;
        return AgentsCard(
          key: ValueKey("cli-notice-${it['id']}"),
          padding: const EdgeInsets.all(12),
          color: urgent ? p.warningBg : p.subtle,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Icon(icon, size: 17, color: accent),
                  const SizedBox(width: 6),
                  Text(
                    label,
                    style: TextStyle(
                      fontSize: 13,
                      fontWeight: FontWeight.w600,
                      color: accent,
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 4),
              MarkdownView(
                data: text,
                selectable: false,
                baseStyle: TextStyle(fontSize: 14, color: p.foreground),
                onLinkTap: (link) {
                  final uri = Uri.tryParse(link);
                  if (uri != null &&
                      uri.host.isNotEmpty &&
                      uri.userInfo.isEmpty &&
                      (uri.scheme == 'https' || uri.scheme == 'http')) {
                    _openLink(link);
                  }
                },
              ),
            ],
          ),
        );
      case 'error':
        final limitError =
            RegExp(
              r'limit|quota|credit|capacity|rate.?limit',
              caseSensitive: false,
            ).hasMatch(text) &&
            '${t.info['next'] ?? ''}'.isEmpty;
        // Offered while nothing else goes on by itself and this is where the work stopped.
        final canWait =
            limitError &&
            !t.working &&
            t.info['loop'] != true &&
            t.info['failover'] != true &&
            t.info['wait_quota'] != true &&
            t.items.isNotEmpty &&
            t.items.last['id'] == it['id'];
        return AgentsCard(
          color: p.dangerBg,
          borderColor: p.danger.withValues(alpha: 0.3),
          padding: const EdgeInsets.all(12),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Icon(Icons.error_outline, size: 18, color: p.danger),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      text,
                      style: TextStyle(color: p.danger, fontSize: 13),
                    ),
                  ),
                ],
              ),
              if (limitError)
                Padding(
                  padding: const EdgeInsets.only(left: 22, top: 6),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      if (canWait)
                        TextButton.icon(
                          key: const ValueKey('chat-error-wait'),
                          style: TextButton.styleFrom(
                            visualDensity: VisualDensity.compact,
                            padding: const EdgeInsets.symmetric(
                              horizontal: 8,
                              vertical: 4,
                            ),
                          ),
                          icon: const Icon(Icons.hourglass_top, size: 16),
                          label: const Text('Continue when it refreshes'),
                          onPressed: () =>
                              unawaited(_configure({'wait_quota': true})),
                        ),
                      TextButton.icon(
                        key: const ValueKey('chat-error-switch'),
                        style: TextButton.styleFrom(
                          visualDensity: VisualDensity.compact,
                          padding: const EdgeInsets.symmetric(
                            horizontal: 8,
                            vertical: 4,
                          ),
                        ),
                        icon: const Icon(
                          Icons.manage_accounts_outlined,
                          size: 16,
                        ),
                        label: const Text('Continue with another profile'),
                        onPressed: () => unawaited(_pickSignins()),
                      ),
                    ],
                  ),
                ),
            ],
          ),
        );
      default:
        return Center(
          child: Text(text, style: TextStyle(color: p.tertiary, fontSize: 12)),
        );
    }
  }

  Widget _thought(AgentsPalette p, Map<String, dynamic> it) {
    final id = '${it['id']}';
    final text = '${it['text'] ?? ''}'.trim();
    final streaming = it['streaming'] == true;
    final open = _expanded.contains(id);
    final lines = text
        .split('\n')
        .map((l) => l.trim().replaceAll('**', ''))
        .where((l) => l.isNotEmpty)
        .toList();
    final preview = lines.isEmpty ? '' : (streaming ? lines.last : lines.first);
    return InkWell(
      borderRadius: BorderRadius.circular(10),
      mouseCursor: SystemMouseCursors.click,
      onTap: () =>
          setState(() => open ? _expanded.remove(id) : _expanded.add(id)),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 4),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            SelectionContainer.disabled(
              child: Row(
                children: [
                  Icon(Icons.psychology_outlined, size: 16, color: p.tertiary),
                  const SizedBox(width: 6),
                  Text(
                    streaming ? 'Thinking…' : 'Thought',
                    style: TextStyle(
                      fontSize: 13,
                      color: p.tertiary,
                      fontWeight: FontWeight.w500,
                    ),
                  ),
                  Icon(
                    open ? Icons.expand_less : Icons.expand_more,
                    size: 16,
                    color: p.tertiary,
                  ),
                ],
              ),
            ),
            if (open)
              Padding(
                padding: const EdgeInsets.only(left: 22, top: 4),
                child: Text(
                  text,
                  style: TextStyle(fontSize: 13, color: p.muted, height: 1.4),
                ),
              )
            else if (preview.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(left: 22, top: 2),
                child: Text(
                  preview,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 12, color: p.muted, height: 1.35),
                ),
              ),
          ],
        ),
      ),
    );
  }

  Widget _plan(AgentsPalette p, Map<String, dynamic> it) {
    final steps = [
      for (final s in (it['plan'] as List?) ?? const [])
        if (s is Map) s,
    ];
    final done = steps.where((s) => s['status'] == 'completed').length;
    return AgentsCard(
      padding: const EdgeInsets.fromLTRB(14, 12, 14, 10),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(
            'Plan · $done of ${steps.length} done',
            style: TextStyle(
              fontSize: 13,
              fontWeight: FontWeight.w600,
              color: p.foreground,
            ),
          ),
          const SizedBox(height: 6),
          for (final s in steps)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 2),
              child: Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Icon(
                    switch (s['status']) {
                      'completed' => Icons.check_circle,
                      'in_progress' => Icons.radio_button_checked,
                      _ => Icons.radio_button_unchecked,
                    },
                    size: 16,
                    color: switch (s['status']) {
                      'completed' => p.success,
                      'in_progress' => p.working,
                      _ => p.tertiary,
                    },
                  ),
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      '${s['text']}',
                      style: TextStyle(
                        fontSize: 13,
                        color: s['status'] == 'completed'
                            ? p.muted
                            : p.foreground,
                        decoration: s['status'] == 'completed'
                            ? TextDecoration.lineThrough
                            : null,
                      ),
                    ),
                  ),
                ],
              ),
            ),
        ],
      ),
    );
  }

  Widget _answeredRequest(AgentsPalette p, Map<String, dynamic> it) {
    final r = Map<String, dynamic>.from(it['request'] as Map? ?? const {});
    final answer = '${r['answer'] ?? ''}'.trim();
    // Closed without an answer; older chats saved that as an empty answer.
    final dismissed =
        r['state'] == 'dismissed' ||
        r['state'] == 'answered' && r['kind'] == 'question' && answer.isEmpty;
    final answered = r['state'] == 'answered' && !dismissed;
    // What was asked, not only its short label.
    final asked = [
      for (final q in (r['questions'] as List?) ?? const [])
        if (q is Map && '${q['question'] ?? ''}'.trim().isNotEmpty)
          '${q['question']}'.trim(),
    ].join('\n');
    final title = asked.isEmpty ? '${r['title']}' : asked;
    return Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Icon(
          answered ? Icons.check : Icons.block,
          size: 15,
          color: answered ? p.success : p.tertiary,
        ),
        const SizedBox(width: 6),
        Expanded(
          child: Builder(
            builder: (_) {
              final line = answered
                  ? '$title → ${answer.isEmpty ? 'answered' : answer}'
                  : dismissed
                  ? '$title (closed without an answer)'
                  : '$title (no longer needed)';
              final style = TextStyle(fontSize: 12, color: p.muted);
              return looksLikeMarkdown(line)
                  ? Text.rich(
                      markdownPreviewSpan(line, style, p),
                      maxLines: asked.isEmpty ? 2 : 12,
                      overflow: TextOverflow.ellipsis,
                    )
                  : Text(
                      line,
                      maxLines: asked.isEmpty ? 2 : 12,
                      overflow: TextOverflow.ellipsis,
                      style: style,
                    );
            },
          ),
        ),
      ],
    );
  }

  /// Tool groups (keyed by their first step) the user expanded past the collapsed summary.
  final Set<String> _expandedGroups = {};

  /// More steps than this in a row fold into a summary line until tapped.
  static const _foldAfter = 3;

  static String _kindCount(String kind, int n) {
    final (one, many) = switch (kind) {
      'exec' => ('command', 'commands'),
      'edit' => ('edit', 'edits'),
      'read' => ('read', 'reads'),
      'search' => ('search', 'searches'),
      'fetch' => ('fetch', 'fetches'),
      'agent' => ('subagent', 'subagents'),
      _ => ('tool call', 'tool calls'),
    };
    return '$n ${n == 1 ? one : many}';
  }

  Widget _toolGroup(AgentsPalette p, List<Map<String, dynamic>> tools) {
    String status(Map<String, dynamic> it) =>
        '${(it['tool'] as Map?)?['status'] ?? ''}';
    final running = tools.where((t) => status(t) == 'running').length;
    final failed = tools.where((t) => status(t) == 'failed').length;
    final edits = <String>{};
    var added = 0, removed = 0;
    final kinds = <String, int>{};
    for (final it in tools) {
      final kind = '${(it['tool'] as Map?)?['kind'] ?? ''}';
      kinds[kind] = (kinds[kind] ?? 0) + 1;
      for (final d in ((it['tool'] as Map?)?['diffs'] as List?) ?? const []) {
        if (d is Map) {
          edits.add(_base('${d['path']}'));
          added += (d['added'] as num?)?.toInt() ?? 0;
          removed += (d['removed'] as num?)?.toInt() ?? 0;
        }
      }
    }
    final key = '${tools.first['id']}';
    final foldable = tools.length > _foldAfter;
    final expanded = !foldable || _expandedGroups.contains(key);
    final selectedId = _sideBySide && _steps.isNotEmpty ? _steps.last : null;
    // Folded, the group keeps what needs attention in view: the running step (or the
    // last one), failures and the step open beside the chat.
    final shown = expanded
        ? tools
        : [
            for (final (i, it) in tools.indexed)
              if (status(it) == 'running' ||
                  status(it) == 'failed' ||
                  '${it['id']}' == selectedId ||
                  (running == 0 && i == tools.length - 1))
                it,
          ];
    final sorted = kinds.entries.toList()
      ..sort((a, b) => b.value.compareTo(a.value));
    final summary = [
      '${tools.length} step${tools.length == 1 ? '' : 's'}',
      if (foldable && kinds.length > 1)
        sorted.map((e) => _kindCount(e.key, e.value)).join(', ')
      else if (foldable)
        _kindCount(sorted.first.key, sorted.first.value),
      if (running > 0) '$running running',
      if (failed > 0) '$failed failed',
      if (edits.isNotEmpty)
        'edited ${edits.length} file${edits.length == 1 ? '' : 's'} (+$added −$removed)',
    ].join(' · ');
    final allGenericCommands =
        tools.length >= 2 && tools.every(_isGenericCommand);
    final header = Padding(
      padding: EdgeInsets.fromLTRB(14, foldable ? 8 : 6, 10, foldable ? 6 : 2),
      child: Row(
        children: [
          Expanded(
            child: Text(
              summary,
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                fontSize: 11,
                color: p.tertiary,
                fontWeight: FontWeight.w600,
              ),
            ),
          ),
          if (foldable)
            Icon(
              expanded ? Icons.unfold_less : Icons.unfold_more,
              size: 16,
              color: p.tertiary,
            ),
        ],
      ),
    );
    return AgentsCard(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (foldable)
            InkWell(
              key: ValueKey('tool-group-$key'),
              mouseCursor: SystemMouseCursors.click,
              onTap: () => setState(() {
                if (!_expandedGroups.remove(key)) _expandedGroups.add(key);
              }),
              child: SelectionContainer.disabled(child: header),
            )
          else if ((tools.length > 2 && !allGenericCommands) ||
              edits.isNotEmpty)
            header,
          ..._toolRows(p, shown),
          if (!expanded && shown.length < tools.length)
            InkWell(
              mouseCursor: SystemMouseCursors.click,
              onTap: () => setState(() => _expandedGroups.add(key)),
              child: SelectionContainer.disabled(
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(38, 4, 14, 6),
                  child: Text(
                    'Show ${tools.length - shown.length} more',
                    style: TextStyle(
                      fontSize: 12,
                      color: p.primary,
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }

  /// Whether a tool step is a plain "Run a command" shell call whose title repeats across
  /// consecutive steps and can be wrapped under one shared heading.
  static bool _isGenericCommand(Map<String, dynamic> it) {
    final tool = it['tool'] is Map ? it['tool'] as Map : const {};
    if (tool['kind'] != 'exec') return false;
    if (it['agent'] is Map) return false;
    if (((tool['diffs'] as List?) ?? const []).isNotEmpty) return false;
    final title = '${tool['title'] ?? tool['name'] ?? ''}'.trim();
    return title.isEmpty || title == 'Run a command' || title == 'shell';
  }

  /// Renders [tools], wrapping consecutive generic "Run a command" steps under one heading.
  List<Widget> _toolRows(AgentsPalette p, List<Map<String, dynamic>> tools) {
    final out = <Widget>[];
    var i = 0;
    while (i < tools.length) {
      if (_isGenericCommand(tools[i])) {
        var j = i + 1;
        while (j < tools.length && _isGenericCommand(tools[j])) {
          j++;
        }
        if (j - i >= 2) {
          out.add(_commandCluster(p, tools.sublist(i, j)));
          i = j;
          continue;
        }
      }
      out.add(_tool(p, tools[i]));
      i++;
    }
    return out;
  }

  /// One "Run a command" heading with every consecutive command wrapped compactly below it.
  Widget _commandCluster(AgentsPalette p, List<Map<String, dynamic>> commands) {
    final mono = TextStyle(
      fontFamily: kAgentsMono,
      fontSize: 12,
      color: p.muted,
      height: 1.35,
    );
    return Column(
      key: ValueKey('command-cluster-${commands.first['id']}'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(14, 7, 14, 2),
          child: Row(
            children: [
              Icon(Icons.terminal, size: 16, color: p.muted),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  'Run a command',
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(fontSize: 13, color: p.foreground),
                ),
              ),
              Text(
                '${commands.length}',
                style: TextStyle(
                  fontSize: 11,
                  color: p.tertiary,
                  fontFeatures: const [FontFeature.tabularFigures()],
                ),
              ),
            ],
          ),
        ),
        for (final it in commands)
          Builder(
            builder: (context) {
              final id = '${it['id']}';
              final tool = Map<String, dynamic>.from(
                it['tool'] as Map? ?? const {},
              );
              final status = '${tool['status'] ?? ''}';
              final cmd = bareCommand('${tool['input'] ?? ''}');
              final selected =
                  _sideBySide && _steps.isNotEmpty && _steps.last == id;
              return Material(
                color: selected
                    ? p.primary.withValues(alpha: 0.10)
                    : Colors.transparent,
                child: InkWell(
                  key: ValueKey('tool-$id'),
                  mouseCursor: SystemMouseCursors.click,
                  onTap: () => _openStep(id),
                  child: SelectionContainer.disabled(
                    child: Padding(
                      padding: const EdgeInsets.fromLTRB(38, 4, 14, 4),
                      child: Row(
                        children: [
                          Expanded(
                            child: Text(
                              cmd.isEmpty ? 'Run a command' : cmd,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: mono,
                            ),
                          ),
                          const SizedBox(width: 8),
                          _toolStatus(p, status),
                          Padding(
                            padding: const EdgeInsets.only(left: 4),
                            child: Icon(
                              Icons.chevron_right,
                              size: 15,
                              color: p.tertiary,
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
              );
            },
          ),
      ],
    );
  }

  Widget _toolTitle(Map tool, {required TextStyle style, int maxLines = 1}) {
    final title = '${tool['title'] ?? tool['name'] ?? 'Tool'}';
    if ((tool['kind'] == 'read' || tool['kind'] == 'edit') &&
        title.contains('/')) {
      return PathText(title, style: style);
    }
    return Text(
      title,
      maxLines: maxLines,
      overflow: TextOverflow.ellipsis,
      style: style,
    );
  }

  IconData _toolIcon(Map tool) => switch (tool['kind']) {
    'exec' => Icons.terminal,
    'edit' => Icons.edit_outlined,
    'read' => Icons.description_outlined,
    'search' => Icons.search,
    'fetch' => Icons.public,
    'agent' => Icons.account_tree_outlined,
    _ => Icons.build_outlined,
  };

  Widget _toolStatus(AgentsPalette p, String status) => switch (status) {
    'running' => SizedBox.square(
      dimension: 14,
      child: CircularProgressIndicator(strokeWidth: 1.6, color: p.working),
    ),
    'failed' => Icon(Icons.close, size: 16, color: p.danger),
    'declined' => Icon(Icons.block, size: 16, color: p.warning),
    _ => Icon(Icons.check, size: 16, color: p.success),
  };

  /// A subagent's own steps and notes.
  List<Map<String, dynamic>> _childrenOf(String id) => [
    for (final c in t.items)
      if (c['parent'] == id) c,
  ];

  /// One tool step as a row; tapping it opens the step viewer.
  Widget _tool(
    AgentsPalette p,
    Map<String, dynamic> it, {
    ValueChanged<String>? onOpen,
  }) {
    final id = '${it['id']}';
    final tool = Map<String, dynamic>.from(it['tool'] as Map? ?? const {});
    final status = '${tool['status'] ?? ''}';
    // A command's row shows it without the shell wrapper; the step keeps it whole.
    final input = tool['kind'] == 'exec'
        ? bareCommand('${tool['input'] ?? ''}')
        : '${tool['input'] ?? ''}';
    final diffs = [
      for (final d in (tool['diffs'] as List?) ?? const [])
        if (d is Map) d,
    ];
    final mono = TextStyle(
      fontFamily: kAgentsMono,
      fontSize: 12,
      color: p.muted,
      height: 1.35,
    );
    final agent = it['agent'] is Map ? it['agent'] as Map : null;
    final children = agent == null ? const [] : _childrenOf(id);
    final agentStatus = '${agent?['status'] ?? ''}';
    final shownStatus = agentStatus.isNotEmpty ? agentStatus : status;
    final selected = _sideBySide && _steps.isNotEmpty && _steps.last == id;
    return Material(
      color: selected ? p.primary.withValues(alpha: 0.10) : Colors.transparent,
      child: InkWell(
        key: ValueKey('tool-$id'),
        mouseCursor: SystemMouseCursors.click,
        onTap: () => onOpen != null ? onOpen(id) : _openStep(id),
        // Not selectable, so the pointer shows a hand over the whole row.
        child: SelectionContainer.disabled(
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 7),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Row(
                  children: [
                    Icon(_toolIcon(tool), size: 16, color: p.muted),
                    const SizedBox(width: 8),
                    Expanded(
                      child: _toolTitle(
                        tool,
                        style: TextStyle(fontSize: 13, color: p.foreground),
                      ),
                    ),
                    if (diffs.isNotEmpty)
                      Padding(
                        padding: const EdgeInsets.only(right: 6),
                        child: Text.rich(
                          TextSpan(
                            children: [
                              TextSpan(
                                text:
                                    '+${diffs.fold<int>(0, (a, d) => a + ((d['added'] as num?)?.toInt() ?? 0))} ',
                                style: TextStyle(color: p.diffAddFg),
                              ),
                              TextSpan(
                                text:
                                    '−${diffs.fold<int>(0, (a, d) => a + ((d['removed'] as num?)?.toInt() ?? 0))}',
                                style: TextStyle(color: p.diffDelFg),
                              ),
                            ],
                          ),
                          style: const TextStyle(
                            fontSize: 12,
                            fontFamily: kAgentsMono,
                          ),
                        ),
                      ),
                    if (agent != null)
                      Padding(
                        padding: const EdgeInsets.only(right: 6),
                        child: Text(
                          [
                            if ('${agent['type'] ?? ''}'.isNotEmpty)
                              '${agent['type']}',
                            if (agent['background'] == true) 'background',
                            if (children.isNotEmpty) '${children.length} steps',
                          ].join(' · '),
                          style: TextStyle(fontSize: 11, color: p.tertiary),
                        ),
                      ),
                    _toolStatus(p, shownStatus),
                    Padding(
                      padding: const EdgeInsets.only(left: 4),
                      child: Icon(
                        Icons.chevron_right,
                        size: 16,
                        color: p.tertiary,
                      ),
                    ),
                  ],
                ),
                if (input.isNotEmpty && tool['kind'] == 'exec')
                  Padding(
                    padding: const EdgeInsets.only(left: 24, top: 2),
                    child: Text(
                      input,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: mono,
                    ),
                  ),
                if (agent != null && '${agent['summary'] ?? ''}'.isNotEmpty)
                  Padding(
                    padding: const EdgeInsets.only(left: 24, top: 2),
                    child: Text(
                      '${agent['summary']}',
                      maxLines: 2,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 12, color: p.muted),
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  /// Opens a tool step: beside the chat on wide screens, in a sheet on phones. The timeline
  /// never grows or jumps, and the step closes with its own button (or Back).
  void _openStep(String id) {
    if (_sideBySide) {
      setState(() {
        if (_steps.length == 1 && _steps.first == id) {
          _steps.clear();
        } else {
          _steps
            ..clear()
            ..add(id);
        }
      });
      return;
    }
    final trail = [id];
    unawaited(
      showModalBottomSheet<void>(
        context: context,
        isScrollControlled: true,
        useSafeArea: true,
        builder: (sheet) => FractionallySizedBox(
          heightFactor: 0.94,
          child: StatefulBuilder(
            builder: (context, setSheet) => ListenableBuilder(
              listenable: t,
              builder: (context, _) {
                final it = t.byId(trail.last);
                if (it == null) return const SizedBox.shrink();
                return _stepPanel(
                  AgentsPalette.of(context),
                  it,
                  onClose: () => Navigator.pop(sheet),
                  onOpen: (c) => setSheet(() => trail.add(c)),
                  onBack: trail.length > 1
                      ? () => setSheet(trail.removeLast)
                      : null,
                );
              },
            ),
          ),
        ),
      ),
    );
  }

  /// A tool step in full: what it ran, a subagent's steps, the changes and the output, in one
  /// scroll with a fixed header.
  Widget _stepPanel(
    AgentsPalette p,
    Map<String, dynamic> it, {
    required VoidCallback onClose,
    required ValueChanged<String> onOpen,
    VoidCallback? onBack,
  }) {
    final id = '${it['id']}';
    final tool = Map<String, dynamic>.from(it['tool'] as Map? ?? const {});
    final input = '${tool['input'] ?? ''}';
    final output = '${tool['output'] ?? ''}';
    final diffs = [
      for (final d in (tool['diffs'] as List?) ?? const [])
        if (d is Map) d,
    ];
    final agent = it['agent'] is Map ? it['agent'] as Map : null;
    final children = agent == null ? const [] : _childrenOf(id);
    final status = '${agent?['status'] ?? ''}'.isNotEmpty
        ? '${agent!['status']}'
        : '${tool['status'] ?? ''}';
    final mono = TextStyle(
      fontFamily: kAgentsMono,
      fontSize: 12,
      color: p.foreground,
      height: 1.4,
    );
    Widget label(String text) => Padding(
      padding: const EdgeInsets.fromLTRB(0, 14, 0, 6),
      child: Text(
        text,
        style: TextStyle(
          fontSize: 11,
          fontWeight: FontWeight.w700,
          letterSpacing: 0.4,
          color: p.tertiary,
        ),
      ),
    );
    Widget box(String text, {Color? color}) => Container(
      width: double.infinity,
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: p.codeBg,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(color: p.border),
      ),
      child: Text(text, style: mono.copyWith(color: color)),
    );
    return Material(
      key: ValueKey('step-$id'),
      color: p.card,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(4, 6, 4, 6),
            child: Row(
              children: [
                if (onBack != null)
                  IconButton(
                    key: const ValueKey('step-back'),
                    tooltip: 'Back to the subagent',
                    icon: const Icon(Icons.arrow_back, size: 20),
                    onPressed: onBack,
                  )
                else
                  const SizedBox(width: 12),
                Icon(_toolIcon(tool), size: 18, color: p.muted),
                const SizedBox(width: 10),
                Expanded(
                  child: _toolTitle(
                    tool,
                    maxLines: 2,
                    style: TextStyle(
                      fontSize: 14,
                      fontWeight: FontWeight.w600,
                      color: p.foreground,
                    ),
                  ),
                ),
                const SizedBox(width: 8),
                _toolStatus(p, status),
                IconButton(
                  tooltip: 'Copy',
                  icon: const Icon(Icons.copy, size: 18),
                  onPressed: () => unawaited(
                    Clipboard.setData(
                      ClipboardData(
                        text: [
                          if (input.isNotEmpty) input,
                          for (final d in diffs) '${d['patch'] ?? ''}',
                          if (output.trim().isNotEmpty) output.trimRight(),
                        ].join('\n\n'),
                      ),
                    ),
                  ),
                ),
                IconButton(
                  key: const ValueKey('step-close'),
                  tooltip: 'Close',
                  icon: const Icon(Icons.close, size: 20),
                  onPressed: onClose,
                ),
              ],
            ),
          ),
          Container(height: 1, color: p.border),
          Expanded(
            child: SelectionArea(
              child: ListView(
                key: ValueKey('step-scroll-$id'),
                padding: const EdgeInsets.fromLTRB(14, 0, 14, 24),
                children: [
                  if (input.isNotEmpty) ...[
                    label(tool['kind'] == 'exec' ? 'COMMAND' : 'INPUT'),
                    box(input),
                  ],
                  if (agent != null &&
                      '${agent['summary'] ?? ''}'.isNotEmpty) ...[
                    label('SUMMARY'),
                    MarkdownView(
                      data: '${agent['summary']}',
                      selectable: false,
                      onLinkTap: _openLink,
                      onPathTap: _openPath,
                    ),
                  ],
                  if (children.isNotEmpty) ...[
                    label('STEPS · ${children.length}'),
                    AgentsCard(
                      padding: const EdgeInsets.symmetric(vertical: 4),
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.stretch,
                        children: [
                          for (final c in children)
                            c['kind'] == 'tool'
                                ? _tool(p, c, onOpen: onOpen)
                                : Padding(
                                    padding: const EdgeInsets.symmetric(
                                      horizontal: 14,
                                      vertical: 6,
                                    ),
                                    child: Text(
                                      '${c['text'] ?? ''}',
                                      style: TextStyle(
                                        fontSize: 12,
                                        color: p.muted,
                                      ),
                                    ),
                                  ),
                        ],
                      ),
                    ),
                  ],
                  if (diffs.isNotEmpty) label('CHANGES'),
                  for (final d in diffs)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 8),
                      child: DiffView(
                        diff: '${d['patch'] ?? ''}',
                        maxLines: 5000,
                      ),
                    ),
                  if (output.trim().isNotEmpty) ...[
                    label('OUTPUT'),
                    box(output.trimRight(), color: p.muted),
                  ],
                  if (input.isEmpty &&
                      output.trim().isEmpty &&
                      diffs.isEmpty &&
                      children.isEmpty)
                    Padding(
                      padding: const EdgeInsets.only(top: 20),
                      child: Text(
                        status == 'running'
                            ? 'Running…'
                            : 'This step reported no details.',
                        style: TextStyle(color: p.muted),
                      ),
                    ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _codeBox(AgentsPalette p, String text, TextStyle style) => Container(
    margin: const EdgeInsets.only(top: 6),
    padding: const EdgeInsets.all(10),
    constraints: const BoxConstraints(maxHeight: 280),
    decoration: BoxDecoration(
      color: p.codeBg,
      borderRadius: BorderRadius.circular(10),
      border: Border.all(color: p.border),
    ),
    child: SingleChildScrollView(child: Text(text, style: style)),
  );

  // --- dock: the agent waits for an answer ---

  Widget _dock(AgentsPalette p, Map<String, dynamic> item) {
    final id = '${item['id']}';
    final r = Map<String, dynamic>.from(item['request'] as Map);
    final questions = [
      for (final q in (r['questions'] as List?) ?? const [])
        if (q is Map) Map<String, dynamic>.from(q),
    ];
    final choices = [
      for (final c in (r['choices'] as List?) ?? const [])
        if (c is Map) c,
    ];
    final diffs = [
      for (final d in (r['diffs'] as List?) ?? const [])
        if (d is Map) d,
    ];
    final detail = '${r['detail'] ?? ''}'.trim();
    // A question's title is only its short label: the question itself is the headline.
    final asked = questions.length == 1
        ? '${questions.first['question'] ?? ''}'.trim()
        : '';
    final title = questions.length > 1
        ? '${questions.length} questions'
        : '${r['title'] ?? ''}'.trim();
    final header = asked.isEmpty
        ? ''
        : '${questions.first['header'] ?? ''}'.trim();
    final label = header.isNotEmpty
        ? header
        : title != asked
        ? title
        : '';
    return Container(
      constraints: BoxConstraints(
        maxHeight: MediaQuery.sizeOf(context).height * 0.55,
      ),
      margin: EdgeInsets.fromLTRB(_chatInset(10), 6, _chatInset(10), 4),
      decoration: BoxDecoration(
        color: p.card,
        borderRadius: BorderRadius.circular(kAgentsCardRadius),
        border: Border.all(color: p.warning.withValues(alpha: 0.6), width: 1.4),
      ),
      child: SingleChildScrollView(
        padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Icon(
                  questions.isNotEmpty
                      ? Icons.help_outline
                      : Icons.shield_outlined,
                  size: 18,
                  color: p.warning,
                ),
                const SizedBox(width: 8),
                Expanded(
                  child: questions.isEmpty || questions.length > 1
                      ? Text(
                          title.isEmpty ? 'The agent needs you' : title,
                          style: TextStyle(
                            fontSize: 15,
                            fontWeight: FontWeight.w600,
                            color: p.foreground,
                          ),
                        )
                      : Text(
                          label.isEmpty ? 'Question' : label,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 12,
                            fontWeight: FontWeight.w600,
                            color: p.muted,
                          ),
                        ),
                ),
                if (questions.isNotEmpty)
                  // Large text shrinks here instead of pushing the label out.
                  ConstrainedBox(
                    constraints: BoxConstraints(
                      maxWidth: MediaQuery.sizeOf(context).width * 0.62,
                    ),
                    child: FittedBox(
                      fit: BoxFit.scaleDown,
                      child: AnswerTimer(
                        key: ValueKey('answer-timer-$id'),
                        answerAt: (r['answer_at'] as num?)?.toInt() ?? 0,
                        held:
                            r['answer_held'] == true ||
                            _timerStopped.contains(id),
                        onStop: _holdQuestion,
                      ),
                    ),
                  ),
              ],
            ),
            if (asked.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 8, bottom: 4),
                child: looksLikeMarkdown(asked)
                    ? MarkdownView(
                        key: const ValueKey('question-text'),
                        data: asked,
                        selectable: false,
                        baseStyle: TextStyle(
                          fontSize: 15,
                          height: 1.35,
                          fontWeight: FontWeight.w600,
                          color: p.foreground,
                        ),
                        onLinkTap: _openLink,
                        onPathTap: _openPath,
                        anyPath: true,
                      )
                    : Text(
                        asked,
                        key: const ValueKey('question-text'),
                        style: TextStyle(
                          fontSize: 15,
                          height: 1.35,
                          fontWeight: FontWeight.w600,
                          color: p.foreground,
                        ),
                      ),
              ),
            if (detail.isNotEmpty && questions.isEmpty)
              _codeBox(
                p,
                detail,
                TextStyle(
                  fontFamily: kAgentsMono,
                  fontSize: 12,
                  color: p.foreground,
                ),
              ),
            for (final d in diffs)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: DiffView(diff: '${d['patch'] ?? ''}', maxLines: 80),
              ),
            if (questions.isNotEmpty)
              ..._questions(p, id, questions)
            else ...[
              const SizedBox(height: 10),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                alignment: WrapAlignment.end,
                children: [
                  for (final c in choices)
                    switch (c['kind']) {
                      'allow' => FilledButton(
                        onPressed: () => unawaited(
                          _answer({'request': id, 'choice': c['id']}),
                        ),
                        child: Text('${c['label']}'),
                      ),
                      'allow_always' => FilledButton.tonal(
                        onPressed: () => unawaited(
                          _answer({'request': id, 'choice': c['id']}),
                        ),
                        child: Text('${c['label']}'),
                      ),
                      _ => OutlinedButton(
                        onPressed: () => unawaited(
                          _answer({'request': id, 'choice': c['id']}),
                        ),
                        child: Text('${c['label']}'),
                      ),
                    },
                ],
              ),
            ],
          ],
        ),
      ),
    );
  }

  List<Widget> _questions(
    AgentsPalette p,
    String id,
    List<Map<String, dynamic>> qs,
  ) {
    // Choosing only marks an option (and stops the timer); Answer sends. For one choice the
    // latest of an option and the typed answer counts.
    void submit() {
      final answers = <String, List<String>>{};
      for (final q in qs) {
        final key = '$id|${q['id']}';
        final v = [...?_selected[key]];
        final typed = _other[key]?.text.trim() ?? '';
        if (typed.isNotEmpty && (q['multi'] == true || v.isEmpty)) v.add(typed);
        if (v.isNotEmpty) answers['${q['id']}'] = v;
      }
      if (answers.isEmpty) return;
      unawaited(_answer({'request': id, 'answers': answers}));
    }

    final out = <Widget>[];
    for (final q in qs) {
      final qid = '${q['id']}';
      final key = '$id|$qid';
      final sel = _selected.putIfAbsent(key, () => <String>{});
      final other = _other.putIfAbsent(key, () {
        final c = TextEditingController();
        var was = '';
        c.addListener(() {
          _typed(c, c.text);
          if (c.text == was) return; // a caret move
          was = c.text;
          if (q['multi'] != true && was.trim().isNotEmpty && mounted) {
            final picked = _selected[key];
            if (picked?.isNotEmpty ?? false) setState(picked!.clear);
          }
        });
        return c;
      });
      final multi = q['multi'] == true;
      if (qs.length > 1) {
        final header = '${q['header'] ?? ''}'.trim();
        out.add(
          Padding(
            padding: const EdgeInsets.only(top: 14, bottom: 2),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                if (header.isNotEmpty)
                  Text(
                    header,
                    style: TextStyle(
                      fontSize: 12,
                      color: p.muted,
                      fontWeight: FontWeight.w600,
                    ),
                  ),
                if (looksLikeMarkdown('${q['question'] ?? ''}'))
                  MarkdownView(
                    data: '${q['question'] ?? ''}',
                    selectable: false,
                    baseStyle: TextStyle(
                      fontSize: 14,
                      height: 1.35,
                      color: p.foreground,
                      fontWeight: FontWeight.w600,
                    ),
                    onLinkTap: _openLink,
                    onPathTap: _openPath,
                    anyPath: true,
                  )
                else
                  Text(
                    '${q['question'] ?? ''}',
                    style: TextStyle(
                      fontSize: 14,
                      height: 1.35,
                      color: p.foreground,
                      fontWeight: FontWeight.w600,
                    ),
                  ),
              ],
            ),
          ),
        );
      }
      for (final o in (q['options'] as List?) ?? const []) {
        if (o is! Map) continue;
        final label = '${o['label']}';
        final on = sel.contains(label);
        out.add(
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: OutlinedButton(
              style: OutlinedButton.styleFrom(
                alignment: Alignment.centerLeft,
                minimumSize: const Size.fromHeight(48),
                padding: const EdgeInsets.symmetric(
                  horizontal: 14,
                  vertical: 10,
                ),
                backgroundColor: on ? p.primary.withValues(alpha: 0.12) : null,
                side: BorderSide(color: on ? p.primary : p.border),
                shape: RoundedRectangleBorder(
                  borderRadius: BorderRadius.circular(14),
                ),
              ),
              onPressed: () {
                _holdQuestion();
                setState(() {
                  if (multi) {
                    on ? sel.remove(label) : sel.add(label);
                  } else {
                    sel
                      ..clear()
                      ..add(label);
                  }
                });
              },
              child: Row(
                children: [
                  Icon(
                    multi
                        ? (on ? Icons.check_box : Icons.check_box_outline_blank)
                        : (on
                              ? Icons.radio_button_checked
                              : Icons.radio_button_unchecked),
                    size: 18,
                    color: p.primary,
                  ),
                  const SizedBox(width: 10),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          label,
                          style: TextStyle(
                            fontSize: 14,
                            color: p.foreground,
                            fontWeight: FontWeight.w500,
                          ),
                        ),
                        if ('${o['description'] ?? ''}'.isNotEmpty)
                          Text(
                            '${o['description']}',
                            style: TextStyle(fontSize: 12, color: p.muted),
                          ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
        );
      }
      if (q['other'] == true || ((q['options'] as List?)?.isEmpty ?? true)) {
        out.add(
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: EnterSubmitField(
              controller: other,
              onSubmit: submit,
              builder: (context, focusNode) => TextField(
                controller: other,
                focusNode: focusNode,
                minLines: 1,
                maxLines: 4,
                textInputAction: TextInputAction.newline,
                decoration: InputDecoration(
                  isDense: true,
                  hintText: 'Or type your own answer',
                  border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(14),
                  ),
                ),
              ),
            ),
          ),
        );
      }
    }
    out.add(
      Padding(
        padding: const EdgeInsets.only(top: 10),
        child: Row(
          mainAxisAlignment: MainAxisAlignment.end,
          children: [
            TextButton(
              onPressed: () => unawaited(_answer({'request': id})),
              child: const Text('Dismiss'),
            ),
            const SizedBox(width: 8),
            FilledButton(
              key: const ValueKey('question-answer'),
              onPressed: submit,
              child: const Text('Answer'),
            ),
          ],
        ),
      ),
    );
    return out;
  }

  // --- composer ---

  /// The models the chat's agent offers, or the ones it reported last time before it answers.
  List<Map> _chatModels() {
    final info = t.info;
    final reportedModels = [
      for (final m in (info['models'] as List?) ?? const [])
        if (m is Map) m,
    ];
    return reportedModels.isNotEmpty || widget.fallbackKnownModels.isEmpty
        ? reportedModels
        : [
            for (final m
                in (knownModelsForTarget(widget.fallbackKnownModels, {
                          'provider': info['provider'],
                          'account': info['account'],
                        })['models']
                        as List?) ??
                    const [])
              if (m is Map) m,
          ];
  }

  Widget _composer(AgentsPalette p, {required bool blocked}) {
    final info = t.info;
    final models = _chatModels();
    final modes = [
      for (final m in (info['modes'] as List?) ?? const [])
        if (m is Map) m,
    ];
    final model = '${info['model'] ?? ''}';
    final resolvedModel = '${info['resolved_model'] ?? ''}';
    final mode = '${info['mode'] ?? ''}';
    final effort = '${info['effort'] ?? ''}';
    final modelName = resolvedModel.isNotEmpty
        ? resolvedModel
        : switch (model) {
            '' || 'default' => 'Model',
            _ => model,
          };
    final switched = info['model_switch'] is Map;
    final modeName = modes.firstWhere(
      (m) => m['id'] == mode,
      orElse: () => {'name': mode},
    )['name'];
    final yolo = isYolo(mode, '$modeName');
    final activeMode = '${info['active_mode'] ?? ''}';
    final changesNextTurn = activeMode.isNotEmpty && activeMode != mode;
    final working = t.working;
    final focused = _focus.hasFocus;
    final loopOn = info['loop'] == true;
    final retrying = ((info['retrying'] as num?)?.toInt() ?? 0) > 0;
    final retries = (info['retry_limit'] as num?)?.toInt() ?? kDefaultRetries;
    final unattended = _answerMode() == 'unattended';
    return LayoutBuilder(
      key: const ValueKey('chat-composer'),
      builder: (context, c) {
        // Give the model its own line on phones so an exact ID can stay visible.
        final wide = c.maxWidth >= 640;
        final modelChip = _chip(
          p,
          key: const ValueKey('pill-model'),
          icon: switched ? Icons.swap_horiz : Icons.auto_awesome,
          color: switched ? p.warning : null,
          label: [modelName, if (effort.isNotEmpty && wide) effort].join(' · '),
          tooltip: [
            modelName,
            if (effort.isNotEmpty) effort,
            if (switched) 'switched by the agent',
          ].join(' · '),
          maxWidth: wide ? 260 : (c.maxWidth - 76).clamp(0, 300).toDouble(),
          onTap: models.isEmpty
              ? null
              : () => unawaited(_pickModel(models, model, effort)),
        );
        final enrolledCount =
            (((info['plan'] as Map?)?['targets'] as List?) ?? const []).length;
        final failoverOn = info['failover'] == true || enrolledCount > 1;
        final hasGauge = _usageGauge(p, wide: wide) != null;
        final settings = [
          if (wide) modelChip,
          _chip(
            p,
            key: const ValueKey('pill-signins'),
            icon: Icons.manage_accounts_outlined,
            label: _signinState(info),
            tooltip: 'Switch or manage sign-ins (${_signinState(info)})',
            color: (enrolledCount > 1 || failoverOn) ? p.primary : null,
            onTap: () => unawaited(_pickSignins()),
          ),
          if (!hasGauge)
            _chip(
              p,
              key: const ValueKey('chat-usage'),
              icon: Icons.speed,
              label: wide ? 'Usage' : null,
              tooltip: 'Usage and limits',
              onTap: () => unawaited(_openUsageCard()),
            ),
          // Permissions are chosen when the chat starts or with /permissions, not from
          // a button; full access stays visible.
          if (yolo)
            _chip(
              p,
              key: const ValueKey('pill-yolo'),
              icon: Icons.bolt,
              label: changesNextTurn ? 'YOLO next turn' : 'YOLO',
              tooltip: changesNextTurn
                  ? 'The running turn keeps its current permissions.'
                  : 'Full access. Type /permissions to change it.',
              color: p.danger,
              onTap: null,
            ),
          _chip(
            p,
            key: const ValueKey('pill-answers'),
            icon: unattended ? Icons.smart_toy_outlined : Icons.person_outline,
            label: wide ? _answerLabel() : null,
            tooltip: 'Questions: ${_answerLabel()}',
            onTap: () => unawaited(_pickInteraction()),
          ),
          _chip(
            p,
            key: const ValueKey('pill-loop'),
            icon: Icons.all_inclusive,
            label: wide ? (loopOn ? 'Loop on' : 'Loop off') : null,
            tooltip: loopOn ? 'Loop is on' : 'Loop is off',
            color: loopOn ? p.primary : null,
            onTap: () => unawaited(_pickLoop()),
          ),
          // Missing where the device cannot do it, or has an older Covey.
          if (_cpu().isNotEmpty)
            _chip(
              p,
              key: const ValueKey('pill-cpu'),
              icon: Icons.memory,
              label: wide
                  ? (_cpu() == 'least' ? 'CPU least' : 'CPU default')
                  : null,
              tooltip: _cpu() == 'least'
                  ? 'CPU: least, only what nothing else needs'
                  : 'CPU: default',
              color: _cpu() == 'least' ? p.primary : null,
              onTap: () => unawaited(_pickCpu()),
            ),
          _chip(
            p,
            key: const ValueKey('pill-retry'),
            icon: Icons.autorenew,
            label: wide
                ? (retrying
                      ? 'Retrying'
                      : retries == 0
                      ? 'No retries'
                      : 'Retries $retries×')
                : (retrying ? null : (retries == 0 ? 'off' : '$retries')),
            tooltip: retrying
                ? 'Retrying after a service error'
                : 'On errors: ${retries == 0 ? 'no retries' : 'retry $retries×'}',
            color: retrying ? p.warning : null,
            onTap: () => unawaited(_pickRetry()),
          ),
        ];
        return Padding(
          padding: EdgeInsets.fromLTRB(_chatInset(10), 4, _chatInset(10), 8),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              ValueListenableBuilder<TextEditingValue>(
                valueListenable: _input,
                builder: (context, v, _) =>
                    _mention != null && _mentionHits.isNotEmpty
                    ? MentionList(
                        hits: _mentionHits,
                        selected: _mentionIndex,
                        onPick: _pickMention,
                      )
                    : _slashSuggestions(p, v.text),
              ),
              KeyboardLitBorder(
                key: const ValueKey('chat-box'),
                radius: 22,
                active: true,
                // The resting border, as for the keys: breathing fades to it between breaths.
                borderColor: p.border,
                center: const Offset(0.45, -0.3),
                builder: (context, plain) => Container(
                  decoration: BoxDecoration(
                    color: p.card,
                    borderRadius: BorderRadius.circular(22),
                    border: Border.all(
                      width: 1.5,
                      color: !plain
                          ? Colors.transparent
                          : focused
                          ? p.primary.withValues(alpha: 0.75)
                          : p.border,
                    ),
                  ),
                  padding: const EdgeInsets.fromLTRB(4, 2, 6, 6),
                  child: Column(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      if (_files.isNotEmpty)
                        AttachmentStrip(
                          files: _files,
                          onRemove: _removeFile,
                          note: _imageNote(),
                        ),
                      TextField(
                        key: const ValueKey('chat-input'),
                        controller: _input,
                        focusNode: _focus,
                        showCursor: true,
                        minLines: 1,
                        maxLines: 6,
                        textInputAction: TextInputAction.newline,
                        enabled: !blocked,
                        inputFormatters: const [ChatPairEditing()],
                        contentInsertionConfiguration:
                            ContentInsertionConfiguration(
                              onContentInserted: (c) => unawaited(_inserted(c)),
                            ),
                        decoration: InputDecoration(
                          isDense: true,
                          // The hint fades out on the first character and back in once
                          // the message is sent; beside it, the chat device's CPU, RAM and GPU.
                          hintFadeDuration: const Duration(milliseconds: 180),
                          hint: ChatDeviceStatsHint(
                            client: client,
                            host: t.host,
                            input: _input,
                            hint: blocked
                                ? 'Answer the agent above first'
                                : working
                                ? (Platform.isAndroid ||
                                          MediaQuery.sizeOf(context).width < 600
                                      ? 'Queue a message'
                                      : 'Queue a message · Ctrl+Enter sends it now')
                                : Platform.isAndroid ||
                                      MediaQuery.sizeOf(context).width < 600
                                ? 'Message'
                                : 'Message · / commands · @ files',
                            hintStyle: TextStyle(color: p.muted),
                            foreground: p.foreground,
                            muted: p.muted,
                            accent: p.primary,
                          ),
                          border: InputBorder.none,
                          enabledBorder: InputBorder.none,
                          focusedBorder: InputBorder.none,
                          disabledBorder: InputBorder.none,
                          filled: false,
                          contentPadding: const EdgeInsets.fromLTRB(
                            12,
                            12,
                            12,
                            6,
                          ),
                        ),
                        onSubmitted: (_) => unawaited(_send()),
                      ),
                      if (!wide)
                        Padding(
                          padding: const EdgeInsets.fromLTRB(4, 0, 12, 2),
                          child: LayoutBuilder(
                            builder: (context, c) => Row(
                              children: [
                                Expanded(
                                  child: Align(
                                    alignment: AlignmentDirectional.centerStart,
                                    child: modelChip,
                                  ),
                                ),
                                if (_usageGauge(p, wide: false)
                                    case final gauge?) ...[
                                  const SizedBox(width: 6),
                                  ConstrainedBox(
                                    constraints: BoxConstraints(
                                      maxWidth: (c.maxWidth - 88.0)
                                          .clamp(0.0, c.maxWidth)
                                          .toDouble(),
                                    ),
                                    child: SingleChildScrollView(
                                      scrollDirection: Axis.horizontal,
                                      child: gauge,
                                    ),
                                  ),
                                ],
                              ],
                            ),
                          ),
                        ),
                      Row(
                        children: [
                          _chip(
                            p,
                            key: const ValueKey('chat-attach'),
                            icon: Icons.attach_file,
                            tooltip: 'Attach files, paste an image or mention a file',
                            onTap: blocked
                                ? null
                                : () => unawaited(_attachMenu()),
                          ),
                          if (Platform.isAndroid &&
                              !CoveyKeyboardService.instance.hardwareKeyboard)
                            ValueListenableBuilder<TerminalKeyboardConfig>(
                              valueListenable:
                                  CoveyKeyboardService.instance.keyConfig,
                              // The only keyboard switch on this screen: the band below
                              // Covey's text keyboard has none (one control, one place).
                              builder: (context, cfg, _) => _chip(
                                p,
                                key: const ValueKey('chat-keyboard-switch'),
                                icon: cfg.useSystemKeyboard
                                    ? Icons.keyboard_alt_outlined
                                    : Icons.keyboard_outlined,
                                tooltip: cfg.useSystemKeyboard
                                    ? 'Switch to the Covey keyboard'
                                    : 'Switch to the system keyboard',
                                onTap: () {
                                  if (!_focus.hasFocus) {
                                    _focus.requestFocus();
                                  }
                                  unawaited(
                                    CoveyKeyboardService.instance
                                        .switchKeyboard(),
                                  );
                                },
                              ),
                            ),
                          Expanded(
                            child: SingleChildScrollView(
                              key: const ValueKey('chat-settings'),
                              scrollDirection: Axis.horizontal,
                              child: Row(children: settings),
                            ),
                          ),
                          if (wide)
                            if (_usageGauge(p, wide: true) case final gauge?)
                              Padding(
                                padding: const EdgeInsets.only(left: 6),
                                child: gauge,
                              ),
                          if (working)
                            Padding(
                              padding: const EdgeInsets.only(left: 6),
                              child: _roundButton(
                                p,
                                key: const ValueKey('chat-stop'),
                                tooltip: 'Stop',
                                icon: Icons.stop,
                                background: p.danger,
                                foreground: p.dark
                                    ? Colors.black
                                    : Colors.white,
                                onPressed: () => unawaited(
                                  _run(
                                    () => client.action(t.host, t.id, 'cancel'),
                                  ),
                                ),
                              ),
                            ),
                          ValueListenableBuilder<TextEditingValue>(
                            valueListenable: _input,
                            builder: (context, v, _) {
                              final empty =
                                  v.text.trim().isEmpty && _files.isEmpty;
                              final live =
                                  empty &&
                                  !_sending &&
                                  !blocked &&
                                  addonOn(widget.core, 'voice') &&
                                  liveVoiceSupported;
                              if (working && empty && !_sending && !live) {
                                return const SizedBox.shrink();
                              }
                              final canSend = !blocked && !empty;
                              final active = live || canSend || _sending;
                              return Padding(
                                padding: const EdgeInsets.only(left: 6),
                                child: KeyboardLitBorder(
                                  radius: 19,
                                  active: active,
                                  borderColor: p.border,
                                  center: const Offset(0.92, -0.2),
                                  builder: (context, plain) => _roundButton(
                                    p,
                                    key: live
                                        ? const ValueKey('chat-live')
                                        : const ValueKey('chat-send'),
                                    tooltip: live
                                        ? 'Live: talk hands-free'
                                        : 'Send',
                                    icon: live
                                        ? Icons.graphic_eq
                                        : Icons.arrow_upward,
                                    busy: _sending,
                                    background: p.dark
                                        ? Colors.white
                                        : Colors.black,
                                    foreground: p.dark
                                        ? Colors.black
                                        : Colors.white,
                                    border: plain
                                        ? (active
                                              ? p.primary.withValues(alpha: 0.9)
                                              : p.border)
                                        : Colors.transparent,
                                    onPressed: live
                                        ? () => unawaited(_startLive())
                                        : canSend
                                        ? () => unawaited(_send())
                                        : null,
                                  ),
                                ),
                              );
                            },
                          ),
                        ],
                      ),
                    ],
                  ),
                ),
              ),
            ],
          ),
        );
      },
    );
  }

  /// A round composer action with a contrasting icon or progress indicator.
  Widget _roundButton(
    AgentsPalette p, {
    required Key key,
    required String tooltip,
    required IconData icon,
    required Color background,
    required VoidCallback? onPressed,
    Color foreground = Colors.white,
    Color border = Colors.transparent,
    bool busy = false,
  }) => Tooltip(
    message: tooltip,
    child: Material(
      key: key,
      color: onPressed == null && !busy ? p.subtle : background,
      shape: CircleBorder(side: BorderSide(color: border, width: 1.5)),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: busy ? null : onPressed,
        child: SizedBox.square(
          dimension: 38,
          child: Center(
            child: busy
                ? SizedBox.square(
                    dimension: 16,
                    child: CircularProgressIndicator(
                      strokeWidth: 2,
                      color: foreground,
                    ),
                  )
                : Icon(
                    icon,
                    size: 20,
                    color: onPressed == null ? p.tertiary : foreground,
                  ),
          ),
        ),
      ),
    ),
  );

  /// A compact setting in the composer: an icon, an optional short label, a tooltip.
  Widget _chip(
    AgentsPalette p, {
    required Key key,
    required IconData icon,
    required String tooltip,
    String? label,
    Color? color,
    double maxWidth = 200,
    VoidCallback? onTap,
  }) {
    final c = color ?? p.muted;
    return Padding(
      padding: const EdgeInsets.only(right: 4),
      child: Tooltip(
        message: tooltip,
        child: Material(
          key: key,
          color: color == null ? Colors.transparent : c.withValues(alpha: 0.13),
          shape: StadiumBorder(
            side: BorderSide(
              color: color == null ? p.border : c.withValues(alpha: 0.45),
            ),
          ),
          clipBehavior: Clip.antiAlias,
          child: InkWell(
            onTap: onTap,
            child: Padding(
              padding: EdgeInsets.symmetric(horizontal: label == null ? 7 : 9),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  const SizedBox(height: 30),
                  Icon(icon, size: 15, color: c),
                  if (label != null) ...[
                    const SizedBox(width: 5),
                    Flexible(
                      child: ConstrainedBox(
                        constraints: BoxConstraints(maxWidth: maxWidth),
                        child: Text(
                          label,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 12,
                            color: color ?? p.foreground,
                            fontWeight: FontWeight.w500,
                          ),
                        ),
                      ),
                    ),
                  ],
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }

  /// Slash commands matching what is typed ("/co" → /compact).
  Widget _slashSuggestions(AgentsPalette p, String text) {
    if (!text.startsWith('/') || text.contains(' ') || text.contains('\n')) {
      return const SizedBox.shrink();
    }
    final q = text.substring(1).toLowerCase();
    final cmds = [
      if ('permissions'.startsWith(q) &&
          ((t.info['modes'] as List?) ?? const []).isNotEmpty)
        const {
          'name': 'permissions',
          'description': 'Choose what the agent may do without asking (Covey)',
        },
      for (final c in (t.info['commands'] as List?) ?? const [])
        if (c is Map &&
            '${c['name']}' != 'permissions' &&
            '${c['name']}'.toLowerCase().startsWith(q))
          c,
    ];
    if (cmds.isEmpty) return const SizedBox.shrink();
    return ConstrainedBox(
      constraints: const BoxConstraints(maxHeight: 220),
      child: Material(
        type: MaterialType.transparency,
        child: ListView(
          shrinkWrap: true,
          padding: const EdgeInsets.only(top: 4),
          children: [
            for (final c in cmds.take(30))
              ListTile(
                key: ValueKey('slash-${c['name']}'),
                dense: true,
                visualDensity: VisualDensity.compact,
                title: Text(
                  '/${c['name']}${'${c['hint'] ?? ''}'.isEmpty ? '' : ' ${c['hint']}'}',
                  style: const TextStyle(fontFamily: kAgentsMono, fontSize: 13),
                ),
                subtitle: '${c['description'] ?? ''}'.isEmpty
                    ? null
                    : Text(
                        '${c['description']}',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                onTap: () {
                  if (c['name'] == 'permissions') {
                    _input.clear();
                    unawaited(_openPermissions());
                    return;
                  }
                  _input.text = '/${c['name']} ';
                  _input.selection = TextSelection.collapsed(
                    offset: _input.text.length,
                  );
                  _focus.requestFocus();
                },
              ),
          ],
        ),
      ),
    );
  }

  /// The mode questions follow now: the chat's own, or its device's.
  String _answerMode() {
    final own = '${t.info['interaction'] ?? ''}';
    if (own == 'attended' || own == 'unattended') return own;
    return widget.deviceMode?.call(t.host) ?? '';
  }

  String _answerLabel() {
    final own = '${t.info['interaction'] ?? ''}';
    final mode = _answerMode();
    final name = switch (mode) {
      'attended' => 'Attended',
      'unattended' => 'Unattended',
      _ => 'Answers',
    };
    return own.isEmpty ? '$name · device' : name;
  }

  Future<void> _pickLoop() async {
    final change = await showModalBottomSheet<Map<String, dynamic>>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (_) => LoopSheet(info: t.info),
    );
    if (change != null) await _configure(change);
  }

  /// This chat's share of its device's CPU: default, least or empty (not available).
  String _cpu() => '${t.info['cpu'] ?? ''}';

  Future<void> _pickCpu() async {
    final cur = _cpu();
    final picked = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (_) => CpuSheet(current: cur),
    );
    if (picked != null && picked != cur) await _configure({'cpu': picked});
  }

  Future<void> _pickRetry() async {
    final change = await showModalBottomSheet<Map<String, dynamic>>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (_) => RetrySheet(info: t.info),
    );
    if (change == null) return;
    if (change['stop'] == true) {
      await _run(() => client.action(t.host, t.id, 'stop-retry'));
      return;
    }
    await _configure(change);
  }

  /// The sign-in's limit windows: what the chat reported over its sign-in's last readout.
  List<Map> _limits(Map info) => chatLimitsOf(info, _signinLimits);

  Future<void> _pickInteraction() async {
    final cur = '${t.info['interaction'] ?? ''}';
    final project = _projectSettings;
    final device = widget.deviceMode?.call(t.host) ?? '';
    final picked = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (c) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          padding: EdgeInsets.zero,
          children: [
            if (project)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
                child: Text(
                  'Interaction mode for this project',
                  style: Theme.of(c).textTheme.titleMedium,
                ),
              ),
            for (final (v, title, sub) in const [
              (
                '',
                'Follow the device',
                'Use the device\'s mode, like terminal agents (Agents → settings).',
              ),
              (
                'attended',
                'Attended',
                'Wait two minutes for your answer, then pick the recommended option.',
              ),
              (
                'unattended',
                'Unattended',
                'Answer questions at once with the recommended option.',
              ),
            ])
              ListTile(
                leading: Icon(
                  v == cur
                      ? Icons.radio_button_checked
                      : Icons.radio_button_off,
                ),
                title: Text(
                  v.isEmpty && device.isNotEmpty
                      ? '$title (now ${device == 'unattended' ? 'unattended' : 'attended'})'
                      : title,
                ),
                subtitle: Text(sub),
                onTap: () => Navigator.pop(c, v),
              ),
            const Padding(
              padding: EdgeInsets.fromLTRB(16, 4, 16, 12),
              child: Text('Permissions always wait for you unless YOLO is on.'),
            ),
          ],
        ),
      ),
    );
    if (picked != null && (picked != cur || project)) {
      await _configure({'interaction': picked});
    }
  }

  Future<void> _pickModel(
    List<Map> models,
    String chosen,
    String effort,
  ) async {
    // An agent can leave the chosen model by itself. A lasting switch is what the chat is on,
    // so choosing the old model again is a change to send.
    final sw = t.info['model_switch'];
    final model = sw is Map && sw['turn'] != true ? '${sw['to']}' : chosen;
    final r = await showModalBottomSheet<Map<String, String>>(
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      builder: (c) => ModelSheet(
        models: model == chosen
            ? models
            : [
                // Long lists would hide the model that is answering now: it leads.
                models.firstWhere(
                  (m) => m['id'] == model,
                  orElse: () => {'id': model, 'name': model},
                ),
                ...models.where((m) => m['id'] != model),
              ],
        model: model,
        effort: effort,
        note: sw is Map ? modelSwitchNote(sw, chosen, models) : '',
      ),
    );
    if (r == null) return;
    await _configure({
      if (r['model'] != model) 'model': r['model'],
      if ((r['effort'] ?? '') != effort && (r['effort'] ?? '').isNotEmpty)
        'effort': r['effort'],
    });
  }

  /// /permissions: the chat's permission mode. Claude Code switches at once; Codex fixes a
  /// turn's permissions when it starts, so a change there applies from its next turn.
  Future<void> _openPermissions() async {
    final modes = [
      for (final m in (t.info['modes'] as List?) ?? const [])
        if (m is Map) m,
    ];
    if (modes.isEmpty) {
      _snack('This agent has no permission modes to choose from.');
      return;
    }
    await _pickMode(modes, '${t.info['mode'] ?? ''}');
  }

  Future<void> _pickMode(List<Map> modes, String mode) async {
    final picked = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (c) => ModeSheet(
        modes: modes,
        mode: mode,
        title: _projectSettings
            ? 'Project permissions for ${t.info['provider_name'] ?? 'this agent'}'
            : 'Permissions',
      ),
    );
    if (picked != null && (picked != mode || _projectSettings)) {
      await _configure({'mode': picked});
    }
  }
}

/// Whether a permission mode approves everything (Claude's bypassPermissions, Codex's and
/// ACP agents' YOLO).
bool isYolo(String id, String name) =>
    id == 'covey-yolo' ||
    id == 'yolo' ||
    id == 'bypassPermissions' ||
    name.toLowerCase().contains('yolo');

/// [isYolo] for a mode map with an id and a name.
bool isYoloMode(Map m) => isYolo('${m['id'] ?? ''}', '${m['name'] ?? ''}');

/// Short names for limit windows: 5h, wk, mo, and the model group when there is one.
String _windowName(String w) {
  final lower = w.toLowerCase();
  final group = w.contains('·') ? ' ${w.split('·').last.trim()}' : '';
  if (lower.startsWith('5h') || lower.startsWith('5-hour')) return '5h$group';
  if (lower.startsWith('week')) return 'wk$group';
  if (lower.startsWith('month')) return 'mo$group';
  if (lower.startsWith('day')) return 'day$group';
  return w;
}

String _base(String path) {
  final i = path.lastIndexOf('/');
  return i >= 0 ? path.substring(i + 1) : path;
}

String _shortPath(String path) => shortPath(path, segments: 2);

String _shellQuote(String s) => RegExp(r'^[A-Za-z0-9_./=:@%+-]+$').hasMatch(s)
    ? s
    : "'${s.replaceAll("'", "'\\''")}'";

/// Says which model answers in place of the chosen one, and why (the agent's model_switch).
String modelSwitchNote(Map sw, String chosen, List<Map> models) {
  String name(String id) {
    for (final m in models) {
      if (m['id'] == id && '${m['name'] ?? ''}'.isNotEmpty) {
        return explicitModeLabel(m);
      }
    }
    return id;
  }

  final to = '${sw['to']}';
  // An ACP agent's change is the chat's model already; the one it left is `from`.
  final left = chosen == to ? '${sw['from'] ?? ''}' : chosen;
  final why = '${sw['why'] ?? ''}';
  return [
    left.isEmpty
        ? '${name(to)} is answering.'
        : '${name(to)} is answering instead of ${name(left)}.',
    if (why.isNotEmpty) why,
  ].join(' ');
}

/// Picks a model and, when the model offers them, an effort.
class ModelSheet extends StatefulWidget {
  const ModelSheet({
    super.key,
    required this.models,
    required this.model,
    required this.effort,
    this.title = 'Model',
    this.note = '',
    this.offerDefault = false,
    this.defaultModel = '',
    this.offerCustom = false,
    this.requireModel = false,
  });

  final List<Map> models;
  final String model;
  final String effort;
  final String title;

  /// Shown under the title, e.g. that the agent switched the model by itself.
  final String note;

  /// New chat: "Agent's default" (an empty model) leads the list; [defaultModel] is the model
  /// it would be (from the sign-in's last chat), whose efforts are offered.
  final bool offerDefault;
  final String defaultModel;

  /// New chat: any model ID the agent accepts, for an agent that has not listed its models yet.
  final bool offerCustom;
  final bool requireModel;

  @override
  State<ModelSheet> createState() => _ModelSheetState();
}

class _ModelSheetState extends State<ModelSheet> {
  late String model = widget.model;
  late String effort = widget.effort;
  late final custom = TextEditingController(
    text: widget.models.any((m) => m['id'] == widget.model) ? '' : widget.model,
  );

  @override
  void dispose() {
    custom.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final shown = model.isEmpty ? widget.defaultModel : model;
    final current = widget.models.firstWhere(
      (m) => m['id'] == shown,
      orElse: () =>
          !widget.requireModel &&
              (shown.isEmpty || shown == 'default') &&
              widget.models.isNotEmpty
          ? widget.models.first
          : const {},
    );
    final efforts = [
      for (final e in (current['efforts'] as List?) ?? const [])
        // "default" (Claude over ACP) is the Default chip already.
        if ('$e' != 'default') '$e',
    ];
    final defaultName = widget.models.firstWhere(
      (m) => m['id'] == widget.defaultModel,
      orElse: () => const {},
    )['name'];
    return SafeArea(
      minimum: EdgeInsets.only(bottom: MediaQuery.viewInsetsOf(context).bottom),
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.8,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
              child: Text(
                widget.title,
                style: Theme.of(context).textTheme.titleMedium,
              ),
            ),
            if (widget.note.isNotEmpty)
              Padding(
                key: const ValueKey('model-switch-note'),
                padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Icon(Icons.swap_horiz, size: 18, color: p.warning),
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        widget.note,
                        style: TextStyle(color: p.muted, fontSize: 13),
                      ),
                    ),
                  ],
                ),
              ),
            Flexible(
              child: ListView(
                shrinkWrap: true,
                children: [
                  if (widget.offerDefault)
                    ListTile(
                      key: const ValueKey('model-default'),
                      dense: true,
                      selected: model.isEmpty,
                      leading: Icon(
                        model.isEmpty
                            ? Icons.radio_button_checked
                            : Icons.radio_button_unchecked,
                      ),
                      title: const Text("Agent's default"),
                      subtitle: Text(
                        defaultName != null
                            ? 'Last time: $defaultName'
                            : widget.models.isEmpty
                            ? 'Its models show here after its first chat on this device'
                            : 'What the agent is set to use',
                      ),
                      onTap: () => setState(() {
                        model = '';
                        custom.clear();
                      }),
                    ),
                  for (final m in widget.models)
                    if (!widget.requireModel ||
                        (m['id'] is String &&
                            (m['id'] as String).trim().isNotEmpty &&
                            (m['id'] as String).trim().toLowerCase() !=
                                'default' &&
                            '${m['name'] ?? ''}'.trim().toLowerCase() !=
                                'default'))
                      ListTile(
                        dense: true,
                        selected: m['id'] == model,
                        leading: Icon(
                          m['id'] == model
                              ? Icons.radio_button_checked
                              : Icons.radio_button_unchecked,
                        ),
                        title: Text(explicitModeLabel(m)),
                        subtitle: '${m['description'] ?? ''}'.isEmpty
                            ? null
                            : Text(
                                '${m['description']}',
                                maxLines: 2,
                                overflow: TextOverflow.ellipsis,
                              ),
                        onTap: () => setState(() {
                          model = '${m['id']}';
                          custom.clear();
                        }),
                      ),
                  if (widget.offerCustom)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 4, 16, 4),
                      child: TextField(
                        key: const ValueKey('model-custom'),
                        controller: custom,
                        decoration: const InputDecoration(
                          isDense: true,
                          labelText: 'Other model ID',
                          prefixIcon: Icon(Icons.edit_outlined, size: 18),
                        ),
                        onChanged: (v) => setState(() {
                          final t = v.trim();
                          model = t;
                          if (t.isNotEmpty) effort = '';
                        }),
                      ),
                    ),
                ],
              ),
            ),
            if (efforts.isNotEmpty) ...[
              Padding(
                padding: const EdgeInsets.fromLTRB(20, 8, 20, 6),
                child: Text(
                  'Effort',
                  style: TextStyle(color: p.muted, fontSize: 12),
                ),
              ),
              Padding(
                padding: const EdgeInsets.symmetric(horizontal: 16),
                child: Wrap(
                  spacing: 6,
                  children: [
                    if (widget.offerDefault)
                      ChoiceChip(
                        key: const ValueKey('effort-default'),
                        label: const Text('default'),
                        selected: effort.isEmpty,
                        onSelected: (_) => setState(() => effort = ''),
                      ),
                    for (final e in efforts)
                      ChoiceChip(
                        key: ValueKey('effort-$e'),
                        label: Text(e),
                        selected: e == effort,
                        onSelected: (_) => setState(() => effort = e),
                      ),
                  ],
                ),
              ),
            ],
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
              child: FilledButton(
                key: const ValueKey('model-use'),
                onPressed:
                    widget.requireModel &&
                        (model.isEmpty || model.toLowerCase() == 'default')
                    ? null
                    : () => Navigator.pop(context, {
                        'model': model,
                        // An effort the chosen model does not offer is dropped.
                        'effort': efforts.contains(effort) ? effort : '',
                      }),
                child: const Text('Use'),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Picks a permission mode; YOLO is marked in the danger colour.
class ModeSheet extends StatelessWidget {
  const ModeSheet({
    super.key,
    required this.modes,
    required this.mode,
    this.title = 'Permissions',
  });

  final List<Map> modes;
  final String mode;
  final String title;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return SafeArea(
      child: ListView(
        shrinkWrap: true,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
            child: Text(title, style: Theme.of(context).textTheme.titleMedium),
          ),
          for (final m in modes)
            ListTile(
              selected: m['id'] == mode,
              leading: Icon(
                isYolo('${m['id']}', '${m['name']}')
                    ? Icons.bolt
                    : Icons.shield_outlined,
                color: isYolo('${m['id']}', '${m['name']}') ? p.danger : null,
              ),
              title: Text(explicitModeLabel(m)),
              subtitle: '${m['description'] ?? ''}'.isEmpty
                  ? null
                  : Text('${m['description']}'),
              trailing: m['id'] == mode ? const Icon(Icons.check) : null,
              onTap: () => Navigator.pop(context, '${m['id']}'),
            ),
        ],
      ),
    );
  }
}

/// The chat agent's MCP servers, with switches where the agent lets Covey change them.
class McpSheet extends StatefulWidget {
  const McpSheet({
    super.key,
    required this.client,
    required this.host,
    required this.id,
    this.embedded = false,
  });

  final ChatClient client;
  final String? host;
  final String id;

  /// Shown inside the Context sheet's tab: no title, the tab's height.
  final bool embedded;

  @override
  State<McpSheet> createState() => _McpSheetState();
}

class _McpSheetState extends State<McpSheet> {
  Map<String, dynamic>? list;
  String? error;
  final busy = <String>{};

  /// Servers whose tool list is open.
  final open = <String>{};

  @override
  void initState() {
    super.initState();
    unawaited(_loadProject());
    unawaited(_load());
  }

  /// What the project can use through Covey; null on a device whose Covey does not know it.
  Map<String, dynamic>? project;

  Future<void> _loadProject() async {
    try {
      final v = await widget.client.projectMcp(widget.host, widget.id);
      if (mounted) setState(() => project = v);
    } catch (_) {
      // An older Covey: the agent's own servers are all there is to show.
    }
  }

  Future<void> _setProject(String name, bool on) async {
    setState(() => busy.add('project $name'));
    try {
      final v = await widget.client.setProjectMcp(
        widget.host,
        widget.id,
        name,
        on,
      );
      if (mounted) setState(() => project = v);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => busy.remove('project $name'));
    }
  }

  List<Widget> _projectServers(AgentsPalette p) {
    final servers = [
      for (final s in (project?['servers'] as List?) ?? const [])
        if (s is Map && s['loaded'] != true) s,
    ];
    if (project == null) return const [];
    final small = TextStyle(fontSize: 12, height: 1.35, color: p.muted);
    Widget title(String text) => Padding(
      padding: const EdgeInsets.fromLTRB(20, 12, 20, 2),
      child: Text(
        text,
        style: TextStyle(
          fontSize: 14,
          fontWeight: FontWeight.w700,
          color: p.foreground,
        ),
      ),
    );
    Widget row(String name, String label, String about, bool on) =>
        SwitchListTile(
          key: ValueKey('project-mcp-$name'),
          dense: true,
          contentPadding: const EdgeInsets.symmetric(horizontal: 20),
          title: Text(label),
          subtitle: about.isEmpty
              ? null
              : Text(
                  about,
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                  style: small,
                ),
          value: on,
          onChanged: busy.contains('project $name')
              ? null
              : (v) => unawaited(_setProject(name, v)),
        );
    return [
      title('Always ready in this project'),
      Padding(
        padding: const EdgeInsets.fromLTRB(20, 0, 20, 4),
        child: Text(
          'Agents can use every server here when a task needs it. Switch on '
          'the ones this project always needs.',
          style: small,
        ),
      ),
      for (final s in servers)
        row(
          '${s['name']}',
          '${s['name']}',
          [
            if ('${s['about'] ?? ''}'.isNotEmpty) '${s['about']}',
            if (((s['tools'] as num?) ?? 0) > 0) '${s['tools']} tools',
          ].join(' · '),
          s['on'] == true,
        ),
      row(
        'claude.ai',
        'Claude.ai connectors',
        'Gmail, Calendar and others of your Claude account, for Claude Code',
        project?['connectors'] == true,
      ),
      title('Loaded by the agent'),
    ];
  }

  Future<void> _load() async {
    try {
      final l = await widget.client.mcp(widget.host, widget.id);
      if (mounted) setState(() => list = l);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    }
  }

  Future<void> _set(String name, bool on) async {
    setState(() => busy.add(name));
    try {
      final l = await widget.client.setMcp(widget.host, widget.id, name, on);
      if (mounted) setState(() => list = l);
    } catch (e) {
      if (mounted) setState(() => error = agentsErrorText(e));
    } finally {
      if (mounted) setState(() => busy.remove(name));
    }
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    final l = list;
    final servers = [
      for (final s in (l?['servers'] as List?) ?? const [])
        if (s is Map) s,
    ];
    final canToggle = l?['can_toggle'] == true;
    final active = servers.where((s) => s['enabled'] == true).toList();
    final toolCount = active.fold<int>(
      0,
      (n, s) => n + ((s['tools'] as List?)?.length ?? 0),
    );
    final body = ListView(
      shrinkWrap: true,
      children: [
        if (!widget.embedded)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 0, 20, 8),
            child: Text(
              'MCP servers',
              style: Theme.of(context).textTheme.titleLarge,
            ),
          ),
        ..._projectServers(p),
        if (servers.isNotEmpty)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 4, 20, 4),
            child: Text(
              '${active.length} of ${servers.length} servers on'
              '${toolCount > 0 ? ' · $toolCount tools' : ''}. Tap a server\'s tool count to list them.',
              key: const ValueKey('mcp-summary'),
              style: TextStyle(fontSize: 12, color: p.muted),
            ),
          ),
        if (error != null)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 20),
            child: Text(error!, style: TextStyle(color: p.danger)),
          ),
        if (l == null && error == null)
          const Padding(
            padding: EdgeInsets.all(24),
            child: Center(child: CircularProgressIndicator(strokeWidth: 2)),
          ),
        if (l != null && servers.isEmpty)
          Padding(
            padding: const EdgeInsets.all(20),
            child: Text(
              'No MCP servers configured.',
              style: TextStyle(color: p.muted),
            ),
          ),
        for (final s in servers) ...[
          SwitchListTile(
            key: ValueKey('mcp-${s['name']}'),
            value: s['enabled'] == true,
            onChanged: !canToggle || busy.contains('${s['name']}')
                ? null
                : (v) => unawaited(_set('${s['name']}', v)),
            secondary: Icon(
              switch ('${s['status']}') {
                'connected' => Icons.check_circle,
                'failed' => Icons.error_outline,
                'needs-auth' => Icons.key,
                'disabled' => Icons.pause_circle_outline,
                _ => Icons.circle_outlined,
              },
              color: switch ('${s['status']}') {
                'connected' => p.success,
                'failed' => p.danger,
                'needs-auth' => p.warning,
                _ => p.muted,
              },
            ),
            title: Text('${s['name']}'),
            subtitle: Text(
              [
                '${s['status']}',
                if ('${s['transport'] ?? ''}'.isNotEmpty) '${s['transport']}',
                if ('${s['scope'] ?? ''}'.isNotEmpty) '${s['scope']}',
                if ((s['tools'] as List?)?.isNotEmpty == true)
                  '${(s['tools'] as List).length} tools',
                if ('${s['error'] ?? ''}'.isNotEmpty) '${s['error']}',
              ].join(' · '),
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
            ),
          ),
          if ((s['tools'] as List?)?.isNotEmpty == true)
            Padding(
              padding: const EdgeInsets.fromLTRB(64, 0, 16, 6),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  InkWell(
                    key: ValueKey('mcp-tools-${s['name']}'),
                    borderRadius: BorderRadius.circular(8),
                    onTap: () => setState(() {
                      final n = '${s['name']}';
                      if (!open.remove(n)) open.add(n);
                    }),
                    child: Padding(
                      padding: const EdgeInsets.symmetric(vertical: 4),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Icon(
                            open.contains('${s['name']}')
                                ? Icons.expand_less
                                : Icons.expand_more,
                            size: 16,
                            color: p.primary,
                          ),
                          const SizedBox(width: 4),
                          Text(
                            '${(s['tools'] as List).length} tools',
                            style: TextStyle(
                              fontSize: 12,
                              color: p.primary,
                              fontWeight: FontWeight.w600,
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                  if (open.contains('${s['name']}'))
                    Wrap(
                      spacing: 6,
                      runSpacing: 6,
                      children: [
                        for (final tool in s['tools'] as List)
                          Container(
                            padding: const EdgeInsets.symmetric(
                              horizontal: 8,
                              vertical: 3,
                            ),
                            decoration: BoxDecoration(
                              color: p.subtle,
                              borderRadius: BorderRadius.circular(6),
                            ),
                            child: Text(
                              '$tool',
                              style: TextStyle(
                                fontFamily: kAgentsMono,
                                fontSize: 11,
                                color: p.foreground,
                              ),
                            ),
                          ),
                      ],
                    ),
                ],
              ),
            ),
        ],
        if ('${l?['note'] ?? ''}'.isNotEmpty)
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 8, 20, 12),
            child: Text(
              '${l!['note']}',
              style: TextStyle(fontSize: 12, color: p.muted),
            ),
          ),
      ],
    );
    if (widget.embedded) return body;
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.8,
        ),
        child: body,
      ),
    );
  }
}

/// A prompt you can copy: with a mouse a copy button shows beside it on hover (so nothing
/// moves); on a touch screen a long press copies it. Agent replies have one copy button at the
/// end of their turn instead.
extension CopyableMessage on Widget {
  Widget copyable(String text, {bool end = false, Key? key}) =>
      _Copyable(key: key, text: text, end: end, child: this);
}

class _Copyable extends StatefulWidget {
  const _Copyable({
    super.key,
    required this.text,
    required this.end,
    required this.child,
  });

  final String text;
  final bool end;
  final Widget child;

  @override
  State<_Copyable> createState() => _CopyableState();
}

class _CopyableState extends State<_Copyable> {
  bool hover = false;

  Future<void> _longPress() async {
    await Clipboard.setData(ClipboardData(text: widget.text));
    unawaited(HapticFeedback.selectionClick());
    if (!mounted) return;
    ScaffoldMessenger.maybeOf(context)
      ?..hideCurrentSnackBar()
      ..showSnackBar(
        const SnackBar(
          content: Text('Copied'),
          duration: Duration(milliseconds: 1200),
        ),
      );
  }

  @override
  Widget build(BuildContext context) {
    if (widget.text.trim().isEmpty) return widget.child;
    final mouse = RendererBinding.instance.mouseTracker.mouseIsConnected;
    if (!mouse) {
      // A long press copies the whole prompt rather than selecting a word of it.
      return SelectionContainer.disabled(
        child: GestureDetector(
          key: const ValueKey('copy-press'),
          onLongPress: () => unawaited(_longPress()),
          child: widget.child,
        ),
      );
    }
    final button = Visibility.maintain(
      visible: hover,
      child: CopyButton(text: widget.text, key: const ValueKey('copy-button')),
    );
    return MouseRegion(
      onEnter: (_) => setState(() => hover = true),
      onExit: (_) => setState(() => hover = false),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: widget.end
            ? [button, Flexible(child: widget.child)]
            : [Flexible(child: widget.child), button],
      ),
    );
  }
}

/// A small copy icon that turns into a check for a moment once copied.
class CopyButton extends StatefulWidget {
  const CopyButton({super.key, required this.text, this.tooltip = 'Copy'});

  final String text;
  final String tooltip;

  @override
  State<CopyButton> createState() => _CopyButtonState();
}

class _CopyButtonState extends State<CopyButton> {
  bool copied = false;

  Future<void> _copy() async {
    await Clipboard.setData(ClipboardData(text: widget.text));
    if (!mounted) return;
    setState(() => copied = true);
    await Future<void>.delayed(const Duration(milliseconds: 1400));
    if (mounted) setState(() => copied = false);
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return SizedBox(
      height: 28,
      width: 32,
      child: IconButton(
        padding: EdgeInsets.zero,
        iconSize: 15,
        tooltip: copied ? 'Copied' : widget.tooltip,
        icon: Icon(
          copied ? Icons.check : Icons.copy_rounded,
          color: copied ? p.success : p.muted,
        ),
        onPressed: () => unawaited(_copy()),
      ),
    );
  }
}

/// Reads one message aloud with the chat voice; tap again to stop. Turns back when done.
class ReadAloudButton extends StatefulWidget {
  const ReadAloudButton({super.key, required this.text});

  final String text;

  @override
  State<ReadAloudButton> createState() => _ReadAloudButtonState();
}

class _ReadAloudButtonState extends State<ReadAloudButton> {
  /// The one button that is speaking, so starting another resets the first.
  static final speaking = ValueNotifier<Object?>(null);
  final _token = Object();
  Timer? _poll;

  @override
  void initState() {
    super.initState();
    speaking.addListener(_changed);
  }

  @override
  void dispose() {
    speaking.removeListener(_changed);
    _poll?.cancel();
    super.dispose();
  }

  void _changed() {
    if (speaking.value != _token) _poll?.cancel();
    if (mounted) setState(() {});
  }

  bool get _on => speaking.value == _token;

  Future<void> _toggle() async {
    if (_on) {
      speaking.value = null;
      await ReadAloud.instance.stop();
      return;
    }
    speaking.value = _token;
    await ReadAloud.instance.speak(spokenText(widget.text), flush: true);
    _poll?.cancel();
    // Speech runs on its own; look every second whether it is still talking.
    _poll = Timer.periodic(const Duration(seconds: 1), (timer) async {
      if (!_on) return timer.cancel();
      if (!await ReadAloud.instance.busy() && _on) {
        timer.cancel();
        speaking.value = null;
      }
    });
  }

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return SizedBox(
      height: 28,
      width: 32,
      child: IconButton(
        padding: EdgeInsets.zero,
        iconSize: 16,
        tooltip: _on ? 'Stop reading' : 'Read aloud',
        icon: Icon(
          _on ? Icons.stop_circle_outlined : Icons.volume_up_outlined,
          color: _on ? p.primary : p.muted,
        ),
        onPressed: () => unawaited(_toggle()),
      ),
    );
  }
}

/// Opens a message as plain text, where every part (code, tables, lists) can be selected.
class SelectTextButton extends StatelessWidget {
  const SelectTextButton({super.key, required this.text});

  final String text;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return SizedBox(
      height: 28,
      width: 32,
      child: IconButton(
        padding: EdgeInsets.zero,
        iconSize: 16,
        tooltip: 'Select text',
        icon: Icon(Icons.text_fields, color: p.muted),
        onPressed: () => Navigator.of(context).push(
          MaterialPageRoute<void>(builder: (_) => SelectTextPage(text: text)),
        ),
      ),
    );
  }
}

/// A whole message as selectable plain text, with Copy all.
class SelectTextPage extends StatelessWidget {
  const SelectTextPage({super.key, required this.text});

  final String text;

  @override
  Widget build(BuildContext context) {
    final p = AgentsPalette.of(context);
    return Scaffold(
      appBar: AppBar(
        title: const Text('Select text'),
        actions: [
          Padding(
            padding: const EdgeInsets.only(right: 8),
            child: CopyButton(
              key: const ValueKey('select-text-copy'),
              text: text,
              tooltip: 'Copy all',
            ),
          ),
        ],
      ),
      body: SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
          child: SelectableText(
            text,
            key: const ValueKey('select-text-body'),
            style: TextStyle(fontSize: 15, height: 1.45, color: p.foreground),
          ),
        ),
      ),
    );
  }
}

/// Covey keys typing into a field of the chat's browser page.
class _BrowserKeys implements CoveyKeySink {
  _BrowserKeys(this._chat);
  final _ChatThreadViewState _chat;

  @override
  void text(String text) =>
      unawaited(_chat._browser?.input('text', text: text));

  @override
  void key(String key) => unawaited(_chat._browser?.input(key));

  @override
  void dismissed() => _chat._browser?.dismissKeyboard();
}

/// Where a console line came from, short: ` (app.js:12)`, or ` (localhost:5173:3)` for a
/// script in the page itself.
String _consoleSource(Map<String, dynamic> line) {
  final raw = '${line['source'] ?? ''}';
  if (raw.isEmpty) return '';
  final uri = Uri.tryParse(raw);
  final file = uri?.pathSegments.where((s) => s.isNotEmpty).lastOrNull;
  final name =
      file ??
      (uri == null || uri.host.isEmpty
          ? raw
          : uri.hasPort
          ? '${uri.host}:${uri.port}'
          : uri.host);
  return ' ($name:${line['line'] ?? 0})';
}

/// The text an agent chat gets about the browser page: title and address, the element the
/// user pointed at, console errors and warnings since the last send (which it clears) and,
/// with [screenshot], the path of a picture of the page.
Future<String> browserFeedback(
  TerminalBrowserController browser, {
  Map<String, dynamic>? element,
  bool screenshot = true,
}) async {
  final title = browser.title.trim();
  final url = browser.url;
  final lines = <String>[
    'Browser page: ${title.isEmpty || title == url ? url : '$title · $url'}',
  ];
  if (element != null) {
    final text = '${element['text'] ?? ''}'.trim();
    lines.add(
      'Element: `${element['selector'] ?? element['tag'] ?? ''}`'
      '${text.isEmpty ? '' : ' ("${text.length > 120 ? '${text.substring(0, 120)}…' : text}")'}',
    );
    final html = '${element['html'] ?? ''}'.trim();
    if (html.isNotEmpty) lines.add('```html\n$html\n```');
  }
  final console = await browser.console(clear: true);
  final problems = [
    for (final l in console)
      if (l['level'] == 'error' || l['level'] == 'warning') l,
  ];
  if (problems.isNotEmpty) {
    lines.add('Console (${problems.length} since the last send):');
    for (final l in problems.skip(
      problems.length > 8 ? problems.length - 8 : 0,
    )) {
      var text = '${l['text'] ?? ''}'.replaceAll('\n', ' ').trim();
      if (text.length > 300) text = '${text.substring(0, 300)}…';
      final at = _consoleSource(l);
      lines.add('- ${l['level']}: $text$at');
    }
  }
  if (screenshot) {
    final shot = await browser.screenshot();
    if (shot != null) lines.add('Screenshot: $shot');
  }
  return lines.join('\n');
}
