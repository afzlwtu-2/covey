# Covey keyboard skins (format 1)

A keyboard skin is one small JSON file that restyles Covey's keyboards without an app
update: key, border, label and deck colors, border width and corner radius, an animated
light (on the borders and as a glow inside the keys), and a texture drawn on the keycaps.
Every section is optional; whatever a skin leaves out keeps the user's own settings.

Why JSON and not Lottie: a Lottie file animates one fixed picture, so it cannot follow the
live key layout (keys move between layouts, rows and screen sizes), cannot recolor the keys
themselves, and would add a large renderer to the app. A skin is a few formulas evaluated
for each key and a few vector paths, compiled once when it loads; painting a frame costs
about as much as a built-in effect. It is plain text, so an AI agent can write one.

## Installing a skin

- In the app: Settings → Keyboard decoration → Skin → Import, then paste the JSON (or a
  file). Import checks the skin and says what is wrong in plain words.
- From an agent or a script: write the file as `<id>.json` into the device's skin folder.
  The app picks it up the next time the Keyboard decoration screen or a keyboard opens.
  - Android (in Covey's Terminal): `~/.covey/keyboard-skins/`
    (`/data/data/com.termux/files/home/.covey/keyboard-skins/`)
  - Linux: `~/.local/share/covey/keyboard-skins/`
- `<id>` is the file name without `.json`: lowercase letters, digits and `-`, at most 40
  characters. Importing a skin whose id exists replaces it.
- Choose it under Skin. Decorations must be on (the screen turns them on when you choose).

## The file

```json
{
  "covey_keyboard_skin": 1,
  "id": "spill-wings",
  "name": "Spill wings",
  "description": "Clear dripping keycaps lit from below; wings of light flap up and down.",
  "colors": { "key": "#0b0f14", "border": "#1d2a33", "label": "#e6fbff" },
  "border_width": 1.2,
  "key_radius": 6,
  "light": {
    "color": "user",
    "level": "0.2 + 0.8*smoothstep(0, 1, mix(1 - wave(t/0.92 - 0.48*out), wave(t/0.92 - 0.48*out), clamp((0.5 - y)/0.35*0.5 + 0.5, 0, 1)))",
    "border": { "gradient": "bottom" },
    "fill": { "strength": 0.3, "from": "bottom", "reach": 0.65 }
  },
  "texture": {
    "scope": "key",
    "layers": [
      {
        "paths": [
          "M -0.05 0.32 C 0.15 0.22 0.25 0.42 0.38 0.34 L 0.38 0.78 A 0.06 0.06 0 0 0 0.5 0.78 L 0.5 0.33 C 0.7 0.26 0.85 0.4 1.05 0.3"
        ],
        "vary": true,
        "stroke": "white",
        "width": 1.0,
        "alpha": 0.35,
        "lit": 0.65,
        "fade": "down",
        "glow": 3
      }
    ]
  }
}
```

### Top level

| Key | Type | Meaning |
|---|---|---|
| `covey_keyboard_skin` | `1` | Required. The format version. |
| `id` | string | Required. `[a-z0-9-]{1,40}`; the file name. |
| `name` | string | Required. Shown in the list, at most 40 characters. |
| `description` | string | Optional, at most 120 characters. |
| `colors` | object | Optional palette overrides (below). |
| `border_width` | number | Optional key border width in dp, 0–4. |
| `key_radius` | number | Optional key corner radius in dp, 0–16. |
| `light` | object | Optional animated light (below). Replaces the chosen Effect. |
| `texture` | object | Optional keycap texture (below). Replaces the chosen Key texture. |
| `speed` | number | Optional default animation speed, 0.25–3 (the user can change it). |
| `brightness` | number | Optional default brightness, 0.1–1. |

Unknown keys are ignored, so a newer skin still loads in an older app where it can.

### Colors

A color is `"#RRGGBB"`, `"#AARRGGBB"`, `"theme"` (the app theme's accent) or `"user"` (the
light color picked in Keyboard decoration, the theme accent by default). Keys of `colors`:

| Key | Paints |
|---|---|
| `deck` | the keyboard background behind the keys |
| `key` | letter and symbol keys |
| `action_key` | Shift, Backspace, Enter, Ctrl, layer keys |
| `space_key` | the space bar |
| `active_key` | a latched modifier (Shift, Ctrl on) |
| `pressed_key` | a key while held |
| `border` | key borders at rest |
| `active_border` | the border of a latched modifier |
| `label` | key legends |
| `active_label` | the legend of a latched modifier |
| `locked_label` | the legend while Caps Lock is on |
| `sub_label` | corner (flick) legends |
| `space_label` | the space bar's legend |

### Light

| Key | Type | Meaning |
|---|---|---|
| `level` | expression | Required. Brightness 0–1 of the key's light now (clamped). |
| `color` | color | The light color. Default `"user"`. |
| `colors` | list of 2–8 colors | Optional gradient for `mix`. |
| `mix` | expression | Optional 0–1 position in `colors` (needs `colors`). |
| `hue` | expression | Optional 0–1 rainbow hue; overrides `color` and `mix`. |
| `saturation` | number | Saturation for `hue`, 0–1, default 0.9. |
| `border` | object or `false` | Light the key border: `{ "gradient": "none" \| "bottom" \| "top" }`. `bottom` keeps the bottom edge at full light and the top at 45 %. Default `{ "gradient": "none" }`. |
| `fill` | object | Optional glow inside the key: `strength` 0–1 (alpha at full light), `from` `"bottom"`, `"top"` or `"center"`, `reach` 0.1–1 (how far into the key it fades out). |

The light also lights borders outside the keyboard (the terminal window and the agent
chat's text box) where the user turned that on; there `key` is 0 and `y` is below 0.

### Expressions

An expression is a formula evaluated for every key on every frame. It is compiled once.

- Numbers, `( )`, `+ - * /`, `%` (always ≥ 0 for a positive divisor), `^` (power),
  unary `-` and `!`, comparisons `< <= > >= == !=` (1 or 0), `&&` `||` (non-zero is
  true), and `cond ? a : b`.
- Variables:
  - `t`: animation clock in seconds (already multiplied by the speed setting; pauses when
    the keyboard is hidden).
  - `x`, `y`: the key's center in the keyboard, 0–1, left to right and top to bottom.
    Borders above the keyboard have `y` < 0.
  - `w`, `h`: the key's width and height as a share of the keyboard (0–1).
  - `out`: `abs(x - 0.5) * 2`, 0 at the middle column, 1 at the sides.
  - `i`: the key's index (row by row, from 0); `n`: the number of keys.
  - `r`: a random number 0–1 fixed per key.
  - `key`: 1 on a key, 0 on a border outside the keyboard.
  - `press`: seconds since this key was last pressed (1000 if not recently).
  - `pi`, `tau` (2π), `e`.
- Functions: `sin cos tan asin acos atan atan2(y, x) abs sign floor ceil round fract
  sqrt exp log pow(a, b) min(a, b, …) max(a, b, …) clamp(v, lo, hi) mix(a, b, f)
  step(edge, v) smoothstep(e0, e1, v) mod(a, b)`, and:
  - `wave(v)`: `0.5 + 0.5*cos(tau*v)`; 1 at whole numbers, a smooth beat once per unit.
  - `tri(v)`: a triangle 0→1→0 once per unit (0 at whole numbers).
  - `saw(v)`: `fract(v)`.
  - `pulse(v, duty)`: 1 for the first `duty` share of each unit, else 0.
  - `hash(v)`: a repeatable random 0–1 for `v`.
  - `noise(v)`: smooth random 0–1 along `v`.
  - `dist(x1, y1, x2, y2)`: distance in the keyboard with its real proportions (about
    0–1 across it).
  - `ripple(speed, width, life)`: 0–1, a ring spreading from each recent key press at
    `speed` keyboards per second, `width` wide, fading over `life` seconds.
- Limits: 2000 characters, 400 operations per expression. Errors name the problem and the
  position (for example `light.level: unknown name "spead" at 14`).

### Texture

```json
"texture": { "scope": "key", "layers": [ { "paths": ["M 0 0.3 L 1 0.3"], "stroke": "white" } ] }
```

- `scope`: `"key"` draws each layer inside every key, with coordinates 0–1 across that
  key (x right, y down; a path may run a little outside and is clipped at the key's
  rounded edge). `"board"` draws one picture across the whole keyboard, with
  coordinates 0–1 across the keyboard; each key shows the part under it, so lines run on
  from key to key (like a web or cracked glass).
- `layers`: 1–8 layers, drawn in order. Each layer:

| Key | Type | Meaning |
|---|---|---|
| `paths` | list of strings | 1–64 SVG path strings (`M L H V C S Q T A Z`, upper or lower case). |
| `vary` | bool | Key scope only: each key uses one path chosen by its random number and is mirrored left-right on half of the keys, so keys differ. Default false (all paths on every key). |
| `stroke` | color, `"white"` or `"light"` | Line color. `"light"` is the key's current light color. Default `"white"`. |
| `width` | number | Line width in dp, 0.3–4. Default 1. |
| `alpha` | number | Opacity at rest, 0–1. Default 0.35. |
| `lit` | number | Extra opacity at full light, 0–1; the line also takes the light's color by this much. Default 0. |
| `fade` | `"none"`, `"down"`, `"up"` | `down` draws the lines brighter toward the bottom of the key (lit from below). Default `"none"`. |
| `glow` | number | Width in dp of a soft halo drawn under the line in the light color, 0–8. Default 0. |
| `fill` | color or `null` | Fill closed shapes with this color (its alpha counts). Default none. |

- Limits: 256 KB per file, 4000 path commands in total.

## Writing a skin with an AI agent

Give the agent this file and a description or video of the look you want. Instructions for
the agent:

1. Start from the example above. Keep `covey_keyboard_skin: 1`, pick a new `id` and a short
   `name`.
2. Colors: set only what the look needs. Dark clear keycaps: a near-black `key`, a slightly
   lighter `border`, a pale `label`.
3. Light: write `level` as a function of `t` (seconds) and the key's place (`x`, `y`,
   `out`). Find the period from the reference (frames between two identical peaks ÷ fps).
   Common building blocks:
   - a wave across the keys: `wave(t/2.5 - x)`;
   - from the middle outward: `wave(t/1.5 - out)`;
   - rows alternating up and down (a wing flap): blend `wave(phase)` for upper rows with
     `1 - wave(phase)` for lower rows using `clamp((0.5 - y)/0.35*0.5 + 0.5, 0, 1)`;
   - never fully dark: `0.2 + 0.8*(...)`;
   - sharper beats: `smoothstep(0, 1, v)` or `pow(v, 2)`;
   - twinkle: `pulse(t/3 + r*3, 0.1) * wave(...)`;
   - typing reactions: `max(base, ripple(0.8, 0.1, 1.5))` or `clamp(1 - press/0.8, 0, 1)`.
4. Light the keys from below for a backlit look: `"border": {"gradient": "bottom"}` and
   `"fill": {"strength": 0.3, "from": "bottom", "reach": 0.6}`. Keep `fill.strength`
   at or below 0.4 so legends stay readable.
5. Texture: draw in key coordinates (0–1). Keep lines away from the middle of the key
   (around `0.35 < y < 0.65`, `0.3 < x < 0.7`) where the legend sits, or keep their
   `alpha` low. Use `vary: true` with two or three paths so the keys are not identical.
6. Check the JSON is valid and within the limits, then install it as above. Import shows
   the first error; fix it and import again.

## Examples

The app bundles these skins; their files sit next to this guide in the Covey source
(`app/assets/keyboard_skins/`) and make good starting points:

- `spill-wings.json`: clear dripping keycaps lit from below, wings of light flapping up and
  down (key-scope texture with `vary`, `fill`, bottom border gradient).
- `spider-web.json`: one web across the whole keyboard (board-scope texture) with a slow
  breathing light.
- `aurora-ripple.json`: drifting rainbow (`hue`) with a ring from every key press (`ripple`,
  `press`).
