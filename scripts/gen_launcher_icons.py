#!/usr/bin/env python3
"""Generate Covey's theme launcher icons (Android adaptive vectors + SVG previews).

One set of shapes per variant is written twice: as Android VectorDrawables (background and
foreground layers of an adaptive icon, gradients via aapt:attr) and as an SVG used only for
previews. Every variant keeps the same composition, the Covey sun (or moon) and a rising flock of
three birds, inside the adaptive-icon safe zone.

  python3 scripts/gen_launcher_icons.py            # write res/ files
  python3 scripts/gen_launcher_icons.py --preview DIR   # also write SVG/PNG previews
"""

from __future__ import annotations

import argparse
import math
import os
import subprocess
from dataclasses import dataclass, field

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RES = os.path.join(ROOT, "app", "android", "app", "src", "main", "res")

BIRD = ("M -1,-0.22 C -0.66,-0.80 -0.24,-0.78 0,-0.18 C 0.24,-0.78 0.66,-0.80 1,-0.22 "
        "C 0.58,-0.40 0.24,-0.20 0,0.42 C -0.24,-0.20 -0.58,-0.40 -1,-0.22 Z")
SUN = (60.0, 48.0, 24.0)
# (x, y, scale) of the three birds, largest first.
FLOCK = [(63.0, 45.0, 17.0), (45.0, 62.0, 12.0), (32.0, 74.0, 8.5)]
TILT = -12.0
# The mark is drawn at 80 % around the centre so the sun and the small bird clear round masks.
MARK_SCALE = 0.8


def circle_path(cx: float, cy: float, r: float) -> str:
    return (f"M{cx - r:.2f},{cy:.2f} A{r:.2f},{r:.2f} 0 1,0 {cx + r:.2f},{cy:.2f} "
            f"A{r:.2f},{r:.2f} 0 1,0 {cx - r:.2f},{cy:.2f} Z")


@dataclass
class Grad:
    kind: str  # "linear" | "radial"
    stops: list[tuple[float, str]]  # (offset, #AARRGGBB)
    # linear: x1,y1,x2,y2 ; radial: cx,cy,r
    geom: tuple[float, ...]


Paint = "str | Grad | None"


@dataclass
class Shape:
    path: str
    fill: object = None  # "#AARRGGBB" | Grad | None
    stroke: str | None = None
    stroke_width: float = 0.0
    # group transform (translate x,y, rotation, scale)
    transform: tuple[float, float, float, float] | None = None


@dataclass
class Variant:
    name: str
    label: str
    background: list[Shape]
    foreground: list[Shape] = field(default_factory=list)


def argb(c: str) -> tuple[str, float]:
    """#AARRGGBB -> (#RRGGBB, alpha)."""
    c = c.lstrip("#")
    if len(c) == 6:
        return "#" + c, 1.0
    return "#" + c[2:], int(c[:2], 16) / 255.0


def mark(sun_fill, sun_stroke, sun_stroke_w, halo, birds, shadow, extra=()):
    """Halo, sun and flock. birds: [(fill, stroke, stroke_w)] largest first."""
    cx, cy, r = SUN
    out: list[Shape] = []
    if halo:
        out.append(Shape(circle_path(cx, cy, r + 13), Grad("radial", halo, (cx, cy, r + 13))))
    out.append(Shape(circle_path(cx, cy, r), sun_fill, sun_stroke, sun_stroke_w))
    if shadow:
        for (x, y, s) in FLOCK:
            out.append(Shape(BIRD, shadow, transform=(x + 2.2, y + 2.2, TILT, s)))
    for (x, y, s), (fill, stroke, sw) in zip(FLOCK, birds):
        out.append(Shape(BIRD, fill, stroke, sw, transform=(x, y, TILT, s)))
    out.extend(extra)
    return out


def glow_dot(x, y, color_glow, color_core, r=1.1):
    return [
        Shape(circle_path(x, y, r * 3.4), Grad("radial", [(0, color_glow), (1, "#00" + color_glow[3:])], (x, y, r * 3.4))),
        Shape(circle_path(x, y, r), color_core),
    ]


def grid(color: str, step: float = 9.0, r: float = 0.55) -> Shape:
    parts = []
    y = step / 2
    while y < 108:
        x = step / 2
        while x < 108:
            parts.append(circle_path(x, y, r))
            x += step
        y += step
    return Shape(" ".join(parts), color)


FULL = "M0,0 H108 V108 H0 Z"
INK = "#FF1B1E14"


def variants() -> list[Variant]:
    v: list[Variant] = []

    # Matte (day): sage paper with a lighter centre, golden sun, ink flock.
    v.append(Variant("matte", "Matte", [
        Shape(FULL, Grad("radial", [(0, "#FFC9D173"), (0.55, "#FFA3AD4C"), (1, "#FF7A8533")], (50, 40, 86))),
    ], mark(
        Grad("radial", [(0, "#FFFFE7A0"), (0.6, "#FFF2C14E"), (1, "#FFDB9B2C")], (54, 38, 30)),
        INK, 1.6,
        [(0, "#66FFF2B0"), (1, "#00FFF2B0")],
        [(INK, None, 0), ("#FFF7F3DD", INK, 0.12), ("#FF5C7E22", INK, 0.12)],
        "#381B1E14",
    )))

    # Matte night: jungle night, a pale moon, a moonlit flock and two fireflies.
    v.append(Variant("night", "Matte night", [
        Shape(FULL, Grad("linear", [(0, "#FF07100B"), (1, "#FF143020")], (54, 0, 54, 108))),
        Shape(FULL, Grad("radial", [(0, "#38CFE8D2"), (1, "#00CFE8D2")], (60, 44, 58))),
    ], mark(
        Grad("radial", [(0, "#FFFAFFF2"), (0.7, "#FFDCEBD3"), (1, "#FFB9D1B4")], (54, 40, 28)),
        None, 0,
        [(0, "#55E8F7DC"), (1, "#00E8F7DC")],
        [("#FF0A140D", "#FF9FE8D0", 0.09), ("#FF16291C", "#FF9FE8D0", 0.1), ("#FF1F3A27", "#FF9FE8D0", 0.12)],
        None,
        extra=[*glow_dot(30, 40, "#99DFF77A", "#FFF6FFC8"), *glow_dot(80, 80, "#80DFF77A", "#FFF6FFC8", 0.9)],
    )))

    # Light: airy mist, warm sun, crisp ink and teal flock.
    v.append(Variant("light", "Light", [
        Shape(FULL, Grad("linear", [(0, "#FFFFFFFF"), (1, "#FFDDE9E5")], (20, 0, 88, 108))),
    ], mark(
        Grad("radial", [(0, "#FFFFE08A"), (0.65, "#FFF7B84A"), (1, "#FFE8962C")], (54, 38, 30)),
        None, 0,
        [(0, "#66FFC65A"), (1, "#00FFC65A")],
        [("#FF172120", None, 0), ("#FFFFFFFF", "#FF172120", 0.12), ("#FF1F8C7A", "#FF172120", 0.12)],
        "#26172120",
    )))

    # Dark: charcoal-teal depth, gold sun, flock with teal accent.
    v.append(Variant("dark", "Dark", [
        Shape(FULL, Grad("radial", [(0, "#FF22312D"), (0.6, "#FF121A18"), (1, "#FF080B0A")], (54, 40, 90))),
    ], mark(
        Grad("radial", [(0, "#FFFFE08A"), (0.65, "#FFF2B84A"), (1, "#FFD08E26")], (54, 38, 30)),
        None, 0,
        [(0, "#55F2C14E"), (1, "#00F2C14E")],
        [("#FF07090A", "#FF000000", 0.1), ("#FFF3EFDA", "#FF000000", 0.12), ("#FF41C6B5", "#FF000000", 0.12)],
        "#66000000",
    )))

    # AMOLED: true black, glowing gold sun, silver flock.
    v.append(Variant("amoled", "AMOLED", [
        Shape(FULL, "#FF000000"),
    ], mark(
        Grad("radial", [(0, "#FFFFE7A3"), (0.7, "#FFF0B448"), (1, "#FFB97A1A")], (54, 38, 30)),
        None, 0,
        [(0, "#66F2B448"), (0.6, "#22F2B448"), (1, "#00F2B448")],
        [("#FF000000", "#FFE6E6E6", 0.09), ("#FFE6E6E6", None, 0), ("#FF8C8C8C", None, 0)],
        None,
    )))

    # AMOLED green / red: black, a neon ring sun, flock in the accent.
    for name, label, accent, deep, mid in [
        ("green", "AMOLED green", "39FF88", "0B2416", "1FA35A"),
        ("red", "AMOLED red", "FF4D5A", "2A0A0D", "B8323C"),
    ]:
        v.append(Variant(name, label, [
            Shape(FULL, "#FF000000"),
            Shape(FULL, Grad("radial", [(0, f"#30{accent}"), (1, f"#00{accent}")], (60, 48, 52))),
        ], mark(
            Grad("radial", [(0, f"#FF{deep}"), (1, "#FF000000")], (60, 48, 24)),
            f"#FF{accent}", 2.4,
            [(0, f"#00{accent}"), (0.62, f"#66{accent}"), (1, f"#00{accent}")],
            [("#FF000000", f"#FF{accent}", 0.1), (f"#FF{accent}", None, 0), (f"#FF{mid}", None, 0)],
            None,
        )))

    # Circuit: deep-space void, a fine grid, cyan→violet sun, cyan-rimmed flock.
    v.append(Variant("circuit", "Circuit", [
        Shape(FULL, Grad("linear", [(0, "#FF0E1526"), (1, "#FF06090F")], (54, 0, 54, 108))),
        Shape(FULL, Grad("radial", [(0, "#383DF5D8"), (1, "#003DF5D8")], (26, 24, 56))),
        Shape(FULL, Grad("radial", [(0, "#448B7CFF"), (1, "#008B7CFF")], (90, 90, 62))),
        grid("#1F7DF9FF"),
    ], mark(
        Grad("linear", [(0, "#FF3DF5D8"), (1, "#FF8B7CFF")], (42, 28, 80, 70)),
        None, 0,
        [(0, "#553DF5D8"), (0.6, "#228B7CFF"), (1, "#008B7CFF")],
        [("#FF070A12", "#FF3DF5D8", 0.09), ("#FFE8F1FF", None, 0), ("#FF8B7CFF", None, 0)],
        "#66000000",
    )))
    return v


# ----------------------------------------------------------------------------------------------
# Android VectorDrawable
# ----------------------------------------------------------------------------------------------

def vd_paint(attr: str, paint) -> tuple[str, str]:
    """Returns (attribute text, child element text)."""
    if paint is None:
        return "", ""
    if isinstance(paint, str):
        return f' android:{attr}="{paint}"', ""
    g: Grad = paint
    items = "".join(f'\n                <item android:offset="{o}" android:color="{c}" />' for o, c in g.stops)
    if g.kind == "linear":
        geo = (f'android:type="linear" android:startX="{g.geom[0]}" android:startY="{g.geom[1]}" '
               f'android:endX="{g.geom[2]}" android:endY="{g.geom[3]}"')
    else:
        geo = (f'android:type="radial" android:centerX="{g.geom[0]}" android:centerY="{g.geom[1]}" '
               f'android:gradientRadius="{g.geom[2]}"')
    child = (f'\n        <aapt:attr name="android:{attr}">\n            <gradient {geo}>{items}\n'
             f'            </gradient>\n        </aapt:attr>')
    return "", child


def vd_shape(s: Shape, indent: str) -> str:
    fa, fc = vd_paint("fillColor", s.fill)
    sa, sc = vd_paint("strokeColor", s.stroke)
    sw = f' android:strokeWidth="{s.stroke_width}" android:strokeLineJoin="round"' if s.stroke else ""
    body = f'<path{fa}{sa}{sw} android:pathData="{s.path}"'
    body += (">" + (fc + sc).replace("\n", "\n" + indent) + "\n" + indent + "</path>") if (fc or sc) else " />"
    if s.transform:
        x, y, rot, sc_ = s.transform
        return (f'{indent}<group android:translateX="{x}" android:translateY="{y}" android:rotation="{rot}" '
                f'android:scaleX="{sc_}" android:scaleY="{sc_}">\n{indent}    {body}\n{indent}</group>')
    return indent + body


def vector(shapes: list[Shape], comment: str, scale: float = 1.0) -> str:
    inner = "\n".join(vd_shape(s, "        " if scale != 1 else "    ") for s in shapes)
    if scale != 1:
        inner = (f'    <group android:pivotX="54" android:pivotY="54" android:scaleX="{scale}" '
                 f'android:scaleY="{scale}">\n{inner}\n    </group>')
    return (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        f"<!-- {comment} Generated by scripts/gen_launcher_icons.py; edit that instead. -->\n"
        '<vector xmlns:android="http://schemas.android.com/apk/res/android"\n'
        '    xmlns:aapt="http://schemas.android.com/aapt"\n'
        '    android:width="108dp" android:height="108dp"\n'
        '    android:viewportWidth="108" android:viewportHeight="108">\n'
        f"{inner}\n</vector>\n"
    )


def adaptive(name: str) -> str:
    return (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        "<!-- Generated by scripts/gen_launcher_icons.py. -->\n"
        '<adaptive-icon xmlns:android="http://schemas.android.com/apk/res/android">\n'
        f'    <background android:drawable="@drawable/covey_icon_bg_{name}" />\n'
        f'    <foreground android:drawable="@drawable/covey_icon_fg_{name}" />\n'
        '    <monochrome android:drawable="@drawable/covey_mark_monochrome" />\n'
        "</adaptive-icon>\n"
    )


# ----------------------------------------------------------------------------------------------
# SVG preview
# ----------------------------------------------------------------------------------------------

def svg_paint(paint, defs: list[str], prefix: str) -> str:
    if paint is None:
        return "none"
    if isinstance(paint, str):
        rgb, a = argb(paint)
        return f'{rgb}" fill-opacity="{a:.3f}' if a < 1 else rgb
    g: Grad = paint
    gid = f"{prefix}{len(defs)}"
    stops = "".join(
        f'<stop offset="{o}" stop-color="{argb(c)[0]}" stop-opacity="{argb(c)[1]:.3f}"/>' for o, c in g.stops)
    if g.kind == "linear":
        defs.append(f'<linearGradient id="{gid}" gradientUnits="userSpaceOnUse" x1="{g.geom[0]}" y1="{g.geom[1]}" '
                    f'x2="{g.geom[2]}" y2="{g.geom[3]}">{stops}</linearGradient>')
    else:
        defs.append(f'<radialGradient id="{gid}" gradientUnits="userSpaceOnUse" cx="{g.geom[0]}" cy="{g.geom[1]}" '
                    f'r="{g.geom[2]}">{stops}</radialGradient>')
    return f"url(#{gid})"


def svg_shape(s: Shape, defs: list[str], prefix: str) -> str:
    fill = svg_paint(s.fill, defs, prefix)
    stroke = ""
    if s.stroke:
        rgb, a = argb(s.stroke)
        stroke = f' stroke="{rgb}" stroke-opacity="{a:.3f}" stroke-width="{s.stroke_width}" stroke-linejoin="round"'
    el = f'<path d="{s.path}" fill="{fill}"{stroke}/>'
    if s.transform:
        x, y, rot, sc = s.transform
        el = f'<g transform="translate({x} {y}) rotate({rot}) scale({sc})">{el}</g>'
    return el


def svg(v: Variant, mask: str) -> str:
    defs: list[str] = []
    bg = "".join(svg_shape(s, defs, f"{v.name}b") for s in v.background)
    fg = "".join(svg_shape(s, defs, f"{v.name}f") for s in v.foreground)
    clip = {
        "circle": '<circle cx="54" cy="54" r="36"/>',
        "squircle": '<rect x="18" y="18" width="72" height="72" rx="22"/>',
    }[mask]
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="18 18 72 72" width="216" height="216">'
            f'<defs>{"".join(defs)}<clipPath id="m">{clip}</clipPath></defs>'
            f'<g clip-path="url(#m)">{bg}<g transform="translate(54 54) scale({MARK_SCALE}) translate(-54 -54)">'
            f"{fg}</g></g></svg>")


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--preview", help="directory for SVG/PNG previews")
    args = ap.parse_args()
    vs = variants()
    for v in vs:
        with open(os.path.join(RES, "drawable", f"covey_icon_bg_{v.name}.xml"), "w") as f:
            f.write(vector(v.background, f"Covey icon background, {v.label}."))
        with open(os.path.join(RES, "drawable", f"covey_icon_fg_{v.name}.xml"), "w") as f:
            f.write(vector(v.foreground, f"Covey mark, {v.label}.", MARK_SCALE))
        name = "ic_launcher" if v.name == "matte" else f"ic_launcher_{v.name}"
        with open(os.path.join(RES, "mipmap-anydpi-v26", f"{name}.xml"), "w") as f:
            f.write(adaptive(v.name))
    if args.preview:
        os.makedirs(args.preview, exist_ok=True)
        for v in vs:
            for mask in ("circle", "squircle"):
                p = os.path.join(args.preview, f"{v.name}-{mask}.svg")
                with open(p, "w") as f:
                    f.write(svg(v, mask))
                subprocess.run(["rsvg-convert", "-w", "216", "-h", "216", p, "-o", p[:-4] + ".png"], check=True)
    print("\n".join(v.name for v in vs))


if __name__ == "__main__":
    main()
