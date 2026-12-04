// Contract between the Agents tab UI and the agent daemon client.
//
// The daemon is T3 Code (`t3 serve`) on each host. The UI never talks to T3 directly: it uses
// [AgentsBackend], implemented by the T3 protocol client in `t3/`, so screens stay independent
// of T3's wire format and can be tested with a fake. Covey's local gateway carries every request
// (`/d/<device>/...`), locally or to a paired device over LAN, Tailscale, WireGuard or covey-relay.

import 'dart:async';

/// A device that may host agents: `local` (this device) or a paired device ID.
class AgentHost {
  const AgentHost({
    required this.deviceId,
    required this.name,
    this.available = false,
    this.detail,
    this.backend = 'acp',
  });

  final String deviceId;
  final String name;

  /// True when a T3 server answered on this host.
  final bool available;

  /// Why it is unavailable, or its route/version when available.
  final String? detail;

  /// Which daemon serves this host: `acp` (Covey's built-in agent host, docs/AGENTS_ACP.md)
  /// or `t3` (T3 Code on that computer).
  final String backend;

  /// Identifies the host in lists: a device can offer both backends, so T3 hosts get their own
  /// key (`<device>@t3`); the built-in host keeps the device ID.
  String get key => backend == 't3' ? '$deviceId@t3' : deviceId;
}

/// Status of one agent CLI (provider) on a host, e.g. claude, codex, agy.
class AgentProvider {
  const AgentProvider({
    required this.id,
    required this.label,
    required this.installed,
    required this.ready,
    this.version,
    this.models = const [],
    this.defaultModel,
    this.efforts = const [],
    this.usage = const [],
    this.modes = const [],
    this.message,
    this.enabled = true,
  });

  /// Provider kind as T3 names it (for example `claudeAgent`, `codex`, `antigravity`).
  final String id;
  final String label;
  final bool installed;

  /// Installed and signed in, so a thread can start.
  final bool ready;
  final String? version;
  final List<AgentModel> models;
  final String? defaultModel;

  /// Reasoning/effort levels offered for this provider (may be empty).
  final List<String> efforts;
  final List<AgentUsageWindow> usage;

  /// Session modes the agent advertises over ACP (informational; may be empty).
  final List<AgentMode> modes;

  /// Human-readable status (for example "Sign in required").
  final String? message;

  /// Switched on for this device (Manage agents); T3 hosts report every provider as on.
  final bool enabled;
}

class AgentModel {
  const AgentModel({
    required this.id,
    required this.label,
    this.efforts = const [],
  });
  final String id;
  final String label;
  final List<String> efforts;
}

/// A session mode an ACP agent advertises, for example `default` or `plan`.
class AgentMode {
  const AgentMode({required this.id, required this.label});
  final String id;
  final String label;
}

/// One usage-limit window, for example the 5-hour or weekly limit.
class AgentUsageWindow {
  const AgentUsageWindow({
    required this.label,
    this.usedPercent,
    this.resetsAt,
    this.source,
  });

  /// For example "5h" or "Weekly".
  final String label;

  /// 0–100, or null when unknown.
  final double? usedPercent;
  final DateTime? resetsAt;

  /// Where the number came from (for the UI's "as of" note).
  final String? source;
}

/// A workspace folder T3 knows as a project.
class AgentProject {
  const AgentProject({
    required this.id,
    required this.name,
    required this.path,
  });
  final String id;
  final String name;
  final String path;
}

enum AgentThreadStatus { idle, running, waitingApproval, error, archived }

class AgentThreadSummary {
  const AgentThreadSummary({
    required this.id,
    required this.title,
    required this.providerId,
    required this.status,
    this.projectName,
    this.model,
    this.updatedAt,
    this.preview,
    this.muted = false,
    this.mode,
    this.ended = false,
  });

  final String id;
  final String title;
  final String providerId;
  final AgentThreadStatus status;
  final String? projectName;
  final String? model;
  final DateTime? updatedAt;

  /// Last message excerpt.
  final String? preview;

  /// Alerts from this agent are silenced.
  final bool muted;

  /// Permission mode ([kAgentPermissionModes] key) when the host reports one.
  final String? mode;

  /// The agent process was ended; the history stays and the next message may resume it.
  final bool ended;

  AgentThreadSummary withMuted(bool value) => value == muted
      ? this
      : AgentThreadSummary(
          id: id,
          title: title,
          providerId: providerId,
          status: status,
          projectName: projectName,
          model: model,
          updatedAt: updatedAt,
          preview: preview,
          muted: value,
          mode: mode,
          ended: ended,
        );
}

/// One entry in a thread's timeline.
sealed class AgentItem {
  const AgentItem({required this.id, this.at});
  final String id;
  final DateTime? at;
}

class AgentUserMessage extends AgentItem {
  const AgentUserMessage({required super.id, super.at, required this.text});
  final String text;
}

class AgentAssistantMessage extends AgentItem {
  const AgentAssistantMessage({
    required super.id,
    super.at,
    required this.markdown,
    this.streaming = false,
  });
  final String markdown;
  final bool streaming;
}

class AgentReasoning extends AgentItem {
  const AgentReasoning({
    required super.id,
    super.at,
    required this.text,
    this.streaming = false,
  });
  final String text;
  final bool streaming;
}

enum AgentToolKind { shell, edit, read, search, web, mcp, other }

enum AgentToolStatus { running, done, failed }

class AgentToolCall extends AgentItem {
  const AgentToolCall({
    required super.id,
    super.at,
    required this.kind,
    required this.title,
    required this.status,
    this.input,
    this.output,
    this.diff,
  });
  final AgentToolKind kind;
  final String title;
  final AgentToolStatus status;
  final String? input;
  final String? output;

  /// Unified diff, when the tool changed files.
  final String? diff;
}

class AgentApprovalOption {
  const AgentApprovalOption({
    required this.id,
    required this.label,
    this.allow = true,
  });
  final String id;
  final String label;
  final bool allow;
}

class AgentApprovalRequest extends AgentItem {
  const AgentApprovalRequest({
    required super.id,
    super.at,
    required this.requestId,
    required this.summary,
    this.detail,
    this.options = const [],
    this.resolved,
  });
  final String requestId;
  final String summary;
  final String? detail;
  final List<AgentApprovalOption> options;

  /// The chosen option ID once answered.
  final String? resolved;
}

/// One choice of an agent's question.
class AgentQuestionOption {
  const AgentQuestionOption({
    required this.label,
    this.description,
    this.value,
  });
  final String label;
  final String? description;

  /// What is sent back when chosen; the label when the agent gave no value.
  final String? value;
  String get answer => value ?? label;
}

/// One question an agent asks the user (T3 `user_input_request`).
class AgentQuestion {
  const AgentQuestion({
    required this.id,
    required this.question,
    this.header,
    this.options = const [],
    this.multiSelect = false,
    this.allowCustomAnswer = true,
    this.initialAnswer,
    this.required = true,
  });
  final String id;
  final String question;
  final String? header;
  final List<AgentQuestionOption> options;
  final bool multiSelect;
  final bool allowCustomAnswer;
  final String? initialAnswer;
  final bool required;
}

/// The agent is waiting for answers to one or more questions.
class AgentUserInputRequest extends AgentItem {
  const AgentUserInputRequest({
    required super.id,
    super.at,
    required this.requestId,
    required this.questions,
    this.answered,
    this.answerByMessage = false,
  });
  final String requestId;
  final List<AgentQuestion> questions;

  /// The answers once given (question ID → answer text), or a status such as
  /// "dismissed"/"expired"; null while pending.
  final Map<String, String>? answered;

  /// The agent takes the answer as an ordinary follow-up message instead.
  final bool answerByMessage;
}

class AgentPlan extends AgentItem {
  const AgentPlan({required super.id, super.at, required this.steps});
  final List<({String text, bool done})> steps;
}

class AgentNotice extends AgentItem {
  const AgentNotice({
    required super.id,
    super.at,
    required this.text,
    this.error = false,
  });
  final String text;
  final bool error;
}

/// Full state of one thread; emitted again on every change.
class AgentThreadState {
  const AgentThreadState({
    required this.summary,
    required this.items,
    this.cwd,
    this.effort,
    this.models,
    this.effortChoices,
    this.usageCommand,
    this.canConfigure = true,
    this.canResume = false,
    this.tokenUsage,
    this.earlierCount = 0,
  });
  final AgentThreadSummary summary;
  final List<AgentItem> items;

  /// Messages before the first one in [items] that are not loaded yet (see
  /// [AgentsBackend.loadEarlier]).
  final int earlierCount;
  final String? cwd;
  final String? effort;

  /// Session-advertised choices. Null uses the host’s provider catalog.
  final List<AgentModel>? models;
  final Map<String, String>? effortChoices;
  final String? usageCommand;
  final bool canConfigure;
  final bool canResume;

  final ({int input, int cachedInput, int output})? tokenUsage;

  bool get hasPendingApproval =>
      items.any((i) => i is AgentApprovalRequest && i.resolved == null);

  bool get hasPendingQuestion =>
      items.any((i) => i is AgentUserInputRequest && i.answered == null);
}

/// T3 permission modes (runtime modes), strictest first.
const kAgentPermissionModes = <String, ({String label, String detail})>{
  'approval-required': (
    label: 'Supervised',
    detail: 'Asks before running commands and changing files.',
  ),
  'auto-accept-edits': (
    label: 'Auto-accept edits',
    detail: 'Edits go ahead; commands and other actions may still ask.',
  ),
  'auto': (
    label: 'Auto',
    detail: "The agent's own review allows routine actions and asks about risky ones.",
  ),
  'full-access': (
    label: 'Full access',
    detail: 'Runs commands and edits without asking (YOLO).',
  ),
};

class AgentStartRequest {
  const AgentStartRequest({
    required this.providerId,
    required this.cwd,
    required this.prompt,
    this.model,
    this.effort,
    this.projectId,
    this.permissionMode,
  });
  final String providerId;
  final String cwd;
  final String prompt;
  final String? model;
  final String? effort;
  final String? projectId;

  /// Permission mode for the thread: [kAgentPermissionModes] key, or null for the host's
  /// default.
  final String? permissionMode;
}

/// Thrown when the host's T3 speaks a protocol version this Covey build does not support.
class AgentProtocolMismatch implements Exception {
  const AgentProtocolMismatch(this.serverVersion, this.supportedVersion);
  final int serverVersion;
  final int supportedVersion;
  @override
  String toString() =>
      'Agent server protocol $serverVersion, this app supports $supportedVersion';
}

/// One connection to the agent daemon on one host.
abstract class AgentsBackend {
  /// Connects and checks the protocol version (throws [AgentProtocolMismatch]).
  Future<void> connect();

  Future<List<AgentProvider>> providers({bool refresh = false});
  Future<List<AgentProject>> projects();

  /// Child directories of [path] on the host (for the folder picker); [path] null = home.
  Future<({String path, List<String> directories})> listDirectories(
    String? path,
  );

  /// Live list of threads, newest first; re-emitted on every change.
  Stream<List<AgentThreadSummary>> threads();

  /// Live state of one thread; replays the full state first, then changes.
  Stream<AgentThreadState> watchThread(String threadId);

  /// Starts a new thread and its first turn; returns the thread ID.
  Future<String> startThread(AgentStartRequest request);

  /// Sends a follow-up prompt in an existing thread (resumes, never restarts).
  Future<void> sendMessage(String threadId, String text);

  Future<void> respondToApproval(
    String threadId,
    String requestId,
    String optionId,
  );

  /// Answers an agent's questions: question ID → a string, or a list of strings for
  /// multiple-choice questions. Optional questions may be left out.
  Future<void> answerQuestions(
    String threadId,
    String requestId,
    Map<String, Object> answers,
  );

  /// Declines to answer; the agent continues without the answers.
  Future<void> dismissQuestions(String threadId, String requestId);
  Future<void> interrupt(String threadId);

  /// Silences (or restores) alerts from one agent.
  Future<void> setMuted(String threadId, bool muted);

  /// Loads the next page of older messages of a thread that opened with only its latest ones.
  Future<void> loadEarlier(String threadId);

  /// False while the Agents tab is out of sight (the app in the background): live streams stop
  /// and pick up again from where they were when it comes back, so nothing is sent meanwhile.
  void setActive(bool active);

  Future<void> close();
}

/// Backends that can change a running thread's permission mode and end its agent process.
/// A host runs a limited number of agent processes at once, and an idle thread keeps its
/// process, so ending one is how a new thread gets room.
abstract class AgentSessionControl {
  /// [mode] is a [kAgentPermissionModes] key.
  Future<void> setMode(String threadId, String mode);

  /// Reopens a session for editing its settings without sending a message.
  Future<void> resumeSession(String threadId);

  /// Ends the agent process; the history stays.
  Future<void> endSession(String threadId);
}

enum AgentSelection { model, effort }

/// Backends that can change the model or effort of an existing conversation.
abstract class AgentSelectionControl {
  Future<void> setSelection(String threadId, AgentSelection kind, String value);
}

/// A session an agent keeps outside Covey (started in a terminal or another app). Covey cannot
/// join the process that runs it, but it can continue the conversation in a thread of its own.
class AgentExternalSession {
  const AgentExternalSession({
    required this.providerId,
    required this.sessionId,
    required this.cwd,
    this.title,
    this.updatedAt,
    this.active = false,
  });
  final String providerId;
  final String sessionId;
  final String cwd;
  final String? title;
  final DateTime? updatedAt;

  /// Changed in the last few minutes: probably still open where it was started.
  final bool active;
}

/// Backends that can list the agents' own sessions and continue one.
abstract class AgentExternalSessions {
  /// One provider's sessions outside Covey, newest first. Null when the agent cannot list them.
  Future<List<AgentExternalSession>?> externalSessions(String providerId);

  /// Continues [session] in a thread here and returns the thread ID (the same thread when it
  /// was continued before).
  Future<String> continueExternal(AgentExternalSession session);
}

/// Finds hosts and opens backends; implemented on top of Covey's gateway.
abstract class AgentsDirectory {
  Future<List<AgentHost>> hosts();
  AgentsBackend open(AgentHost host);
}

/// Directories whose connection can change underneath the tab: the Covey agent restarted with a
/// new gateway address and token, so backends opened before no longer work. [epoch] changes
/// after [AgentsDirectory.hosts] notices.
abstract class AgentsDirectoryEpoch {
  int get epoch;
}

// ---------------------------------------------------------------------------------------------
// Per-device agent setup (Covey's built-in host only; docs/AGENTS_ACP.md §Setup)
// ---------------------------------------------------------------------------------------------

/// The latest install attempt of one provider on a host.
class AgentInstallJob {
  const AgentInstallJob({required this.state, this.step, this.log, this.error});

  /// `queued`, `running`, `done` or `failed`.
  final String state;
  final String? step;
  final String? log;
  final String? error;

  bool get active => state == 'queued' || state == 'running';
  bool get failed => state == 'failed';
}

class AgentProviderSetup {
  const AgentProviderSetup({
    required this.id,
    required this.label,
    required this.enabled,
    required this.installed,
    required this.installable,
    this.note,
    this.job,
    this.launchTool,
    this.launchCommand,
    this.launchSuggestion,
    this.launchEditable = false,
  });

  final String id;
  final String label;
  final bool enabled;
  final bool installed;

  /// The command-line tool (`claude`, `codex`) a launch command replaces; null when the agent
  /// has none.
  final String? launchTool;

  /// The command that runs [launchTool] on the host (a proxy, gateway or login wrapper).
  final String? launchCommand;

  /// How the host user's login shell runs [launchTool], when the shell wraps it.
  final String? launchSuggestion;

  /// Only the host's own app may change the launch command.
  final bool launchEditable;

  /// Covey can install it on this host when switched on.
  final bool installable;

  /// Why it cannot be installed, or what happens first.
  final String? note;
  final AgentInstallJob? job;
}

class AgentSetup {
  const AgentSetup({
    required this.enabled,
    required this.os,
    required this.terminalReady,
    required this.providers,
  });

  /// Agents are on for this host.
  final bool enabled;

  /// Host platform (`android`, `linux`, ...).
  final String os;

  /// Android: Covey's Termux base is installed (installs need it).
  final bool terminalReady;
  final List<AgentProviderSetup> providers;

  bool get installing => providers.any((p) => p.job?.active ?? false);
}

/// Backends whose host can be set up from the app: agents on/off, providers on/off, and
/// automatic installs when a provider is switched on.
abstract class AgentSetupApi {
  Future<AgentSetup> setup();

  /// [launch]: provider ID → launch command ("" clears it).
  Future<AgentSetup> updateSetup({
    bool? enabled,
    Map<String, bool>? providers,
    Map<String, String>? launch,
  });
  Future<AgentSetup> install(String providerId);
}

/// Directories that can say whether this device lets paired devices use its agents. Turning
/// it on also switches this device's own agent host on, so no other device ever tells the user
/// to run a command here.
abstract class AgentsSharing {
  Future<bool> sharing();
  Future<void> setSharing(bool on);
}

/// Directories that can prepare this device's terminal (Covey's Termux) before an install.
abstract class AgentsTerminalPreparer {
  /// Whether [host] is this device.
  bool isLocal(AgentHost host);
  Future<void> prepareLocalTerminal();
}
