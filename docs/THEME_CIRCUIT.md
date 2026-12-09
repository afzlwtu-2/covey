# Circuit theme — plan and result

A new appearance, **Circuit**, for people who like tools that feel precise and alive: a dark,
deep-space console with electric accents, live status, crisp type and a tactile response to every
touch. It sits next to System / Light / Dark / AMOLED / Matte and does not change them.

## What the reference (couple-secrets) gets right, and how it maps

| couple-secrets | Why it works | Circuit |
| --- | --- | --- |
| One token palette (`ThemeExtension`) read everywhere | consistency = calm, "designed" feel | `CircuitPalette` extension + full Material `ColorScheme` so existing screens follow without edits |
| Drifting aurora behind every screen | the app feels alive, not static | `CircuitBackdrop`: void gradient, fine dot grid, two slow aurora orbs (cyan / violet) |
| Frosted glass cards, hairline borders | depth without clutter | translucent surfaces, 1 px luminous borders, 20 px radii |
| Every tap scales + haptic | immediate, physical feedback → competence | app-wide haptic ticks on anything clickable; ripple = `InkSparkle` |
| Gradient glowing primary button | one obvious next action | primary buttons with accent glow; a `charge` gradient for hero actions |
| Two bundled fonts (display + body) | personality + legibility | Space Grotesk (display, titles, labels) · Inter (body) · Covey's JetBrainsMono Nerd Font for terminals and data |

## Psychology for a technical audience (and the lines we don't cross)

- **Mastery & control:** state is always visible — online pulse, route badges, counts in tabular
  mono. Nothing hides behind vague copy.
- **Competence feedback:** every touch answers within one frame (haptic tick + spark ripple);
  success gets a firmer "lock-in" haptic, errors a distinct double pulse.
- **Flow:** dark low-glare base, one accent for "the action", quiet secondary UI, fast fade-through
  transitions (no bouncy delays).
- **Identity / craft:** console aesthetics (grid, glow, mono figures) signal "built by and for
  engineers".
- **Not used:** streaks, nags, fake urgency, variable-reward loops, badges for opening the app.
  "Addictive" here means *pleasant to operate*, not compulsive.

## Tokens (night)

| Token | Value | Use |
| --- | --- | --- |
| void / void2 | `#070A12` / `#0C1220` | scaffold gradient |
| surface / surfaceHi | white 5 % / 9 % over void | cards, sheets, inputs |
| border | `#7DF9FF` at 14 % | hairlines |
| text / muted / faint | `#E8F1FF` / `#93A4C3` / `#5B6B88` | AA on void (checked in tests) |
| accent (cyan) | `#3DF5D8` | primary, focus, selected |
| accent2 (violet) | `#8B7CFF` | secondary, gradients |
| signal (lime) | `#B8FF5C` | online / success |
| warn / danger / info | `#FFC046` / `#FF5C7A` / `#4CC3FF` | semantic |

Contrast targets: body text ≥ 7:1, muted ≥ 4.5:1, accent on void ≥ 4.5:1; on-accent text is dark.

## Motion & battery (Covey runs all day in the background)

- Backdrop animates on a 20 fps timer (not vsync), only while the app is **resumed and visible**;
  stops in background, when Android's "remove animations" is on, or when the user turns Motion off
  (Circuit editor). Painted inside a `RepaintBoundary`; no blur filters, no shaders, no images.
- Transitions: fade-through 220 ms; selection pills slide 180 ms.

## Haptics vocabulary (`CoveyHaptics`)

| Event | Haptic |
| --- | --- |
| tap on anything clickable (buttons, tiles, chips, switches, nav) | `selectionClick` |
| primary action committed (send, start, approve) | `lightImpact` |
| success (paired, transfer verified, install done) | `mediumImpact` |
| error / destructive confirm | `heavyImpact` |

App-wide taps come from one root listener: on a short touch tap it hit-tests the point and ticks
only if the target is interactive and enabled (Material widgets mark those with the `click`
mouse cursor). No per-screen wiring, no ticks on scrolls, drags or disabled controls. Haptics can
be turned off in the Circuit editor and follow the system "touch feedback" setting on Android.

## Scope

1. `features/circuit_theme.dart`: palette, `circuitTheme()`, backdrop, haptics helper, root tap
   listener.
2. Fonts: Space Grotesk + Inter (OFL), bundled — no runtime downloads.
3. Wiring: theme menu entry "Circuit", `covey-core` accepts `circuit`, `AppearanceSurface`
   draws the backdrop, Covey mark and terminal colors map to Circuit, launcher icon falls back to
   the dark icon, Agents palette inherits automatically.
4. Circuit editor (small sheet): Motion on/off, Haptics on/off (stored like `matte_night`).
5. Tests: theme builds, contrast ratios, backdrop stops when motion is off, the tap listener
   ticks for enabled buttons and not for disabled ones or drags, store accepts `circuit`.
6. Verify on Waydroid (screenshots of Home, Devices, Agents, Settings, a sheet) before release.

## Also in this pass (user requests, 2026-12-02)

7. **UI cleanup:** walk every screen on Waydroid and remove, shorten or merge redundant text and
   controls (duplicate titles and explanations, repeated status lines, buttons that do the same
   thing) so the app reads as one consistent, organized product. Each change keeps the feature
   reachable; findings and decisions are listed in this file.
8. **Matte Night polish:** not every flower glows. Most flowers stay dark silhouettes; a stable,
   seeded subset carries its own light (and only those attract fireflies).

Later (not in this pass): a Day variant; Circuit-specific hero widgets (live console header on
Home, link-established animation after pairing).

## UI cleanup: what changed (verified on Waydroid, 2026-12-02)

| Where | Was | Now |
| --- | --- | --- |
| Settings top | "Your device. Your rules." hero repeating the mode and Go core version | removed; mode shown once on **Permissions & setup** ("1/6 granted · Standard mode"); Go core version stays in its own section |
| Settings layout | long flat list, mixed order | groups: Behavior · Root · Shizuku · Data · Help · Diagnostics · Go core libraries |
| Settings rows | 3–5 line subtitles | one line each (keyboard, screen sharing, app icon, stay online, battery, Root/Shizuku, backups) |
| Root / Shizuku | section sentence + "(requires Root access above)" | status only; features say "Turn on … first" until enabled |
| Diagnostics | two debug switches, log and battery spread across "App behavior" | one Diagnostics section |
| ACL rules | in Settings and as Devices → ACL & Groups | Devices only |
| Wiki | Home quick button and Settings | Settings → Help only |
| Share tab | "Quick Share" heading under the "Share" title | removed |
| Add Device | sheet titled "Devices" with an "Add Device" item opening a second sheet | one "Add a device" sheet: invitation (scan / show), nearby agent, install over SSH, SSH-only device |
| Devices empty states | long sentences | "No devices yet. Tap Add Device to pair one." |
| Networks | agent card + switch + SSH card each explaining the same thing | "N active connections", "Accept connections from paired devices", "Incoming SSH to this device" |
| Agents tab | "No agents are on" card + "No threads yet" text + two New thread buttons + Manage link | one card with Manage agents; New thread only once agents can run |

Matte Night: about a third of the flowers (stable, seeded) carry their own light with fireflies around
them; the rest are dark silhouettes; loose fireflies reduced to a few.
