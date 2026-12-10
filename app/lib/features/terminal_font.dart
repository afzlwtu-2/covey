// The terminal font: JetBrainsMono Nerd Font, matching the laptop's Alacritty, bundled in Regular, Bold, Italic and Bold Italic, with a symbols fallback.

/// Font family of every Covey terminal and its keyboard labels (see pubspec.yaml).
const String kTerminalFontFamily = 'JetBrainsMono Nerd Font';

/// Symbols JetBrainsMono lacks but coding agents draw (Claude's `⏵⏵`, `✳`, `✻`, `⎿`; Codex's
/// `⏺`, `⧉`): a monospace subset of Adwaita Mono. On the laptop Alacritty borrows them from
/// system fonts; Android's system fonts have none, so they drew as boxes.
const List<String> kTerminalFontFallback = [
  'Covey Terminal Symbols',
  'Noto Sans Symbols 2',
  'Noto Color Emoji',
];
