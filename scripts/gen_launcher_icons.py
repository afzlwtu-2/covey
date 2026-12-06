#!/usr/bin/env python3
"""Generate Covey's theme launcher icons (Android adaptive vectors + SVG previews).

The terminal prompt and cursor sit inside the Android adaptive icon safe zone.
The same shapes are used in the branding SVG and small Android icons.

  python3 scripts/gen_launcher_icons.py               # vectors and branding SVG
  python3 scripts/gen_launcher_icons.py --raster      # also refresh tracked PNGs (requires rsvg-convert)
  python3 scripts/gen_launcher_icons.py --preview DIR # render theme previews
"""

from __future__ import annotations

import argparse
import os
import subprocess
from dataclasses import dataclass

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RES = os.path.join(ROOT, "app", "android", "app", "src", "main", "res")

FRAME = "M34,32 H74 Q83,32 83,41 V67 Q83,76 74,76 H34 Q25,76 25,67 V41 Q25,32 34,32 Z"
PROMPT = "M38,45 L48,54 L38,63"
CURSOR = "M56,63 H69"
GLYPH_WIDTH = 5.8
WHITE = "#FFFFFFFF"


def circle_path(cx: float, cy: float, r: float) -> str:
    return (f"M{cx - r:.2f},{cy:.2f} A{r:.2f},{r:.2f} 0 1,0 {cx + r:.2f},{cy:.2f} "
            f"A{r:.2f},{r:.2f} 0 1,0 {cx - r:.2f},{cy:.2f} Z")


@dataclass
class Grad:
    kind: str  # "linear" | "radial"
    stops: list[tuple[float, str]]  # (offset, #AARRGGBB)
    # linear: x1,y1,x2,y2 ; radial: cx,cy,r
    geom: tuple[float, ...]


@dataclass
class Shape:
    path: str
    fill: str | Grad | None = None
    stroke: str | None = None
    stroke_width: float = 0.0


@dataclass
class Variant:
    name: str
    label: str
    background: list[Shape]
    foreground: list[Shape]


def argb(c: str) -> tuple[str, float]:
    """#AARRGGBB -> (#RRGGBB, alpha)."""
    c = c.lstrip("#")
    if len(c) == 6:
        return "#" + c, 1.0
    return "#" + c[2:], int(c[:2], 16) / 255.0


def glyph(prompt: str, cursor: str) -> list[Shape]:
    return [Shape(PROMPT, stroke=prompt, stroke_width=GLYPH_WIDTH),
            Shape(CURSOR, stroke=cursor, stroke_width=GLYPH_WIDTH)]


def mark(panel: str, frame: str, prompt: str, cursor: str) -> list[Shape]:
    return [Shape(FRAME, panel, frame, 2.6), *glyph(prompt, cursor)]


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


def variants() -> list[Variant]:
    return [
        Variant("matte", "Matte", [
            Shape(FULL, Grad("linear", [(0, "#FFD4DC91"), (1, "#FF778647")], (28, 18, 82, 92))),
        ], mark("#FF232B19", "#FF546438", "#FFF5F2D9", "#FFCBE87A")),
        Variant("night", "Matte night", [
            Shape(FULL, Grad("linear", [(0, "#FF234335"), (1, "#FF081611")], (24, 18, 82, 90))),
        ], mark("#FF0E1F17", "#FF42745D", "#FFDFF8E7", "#FF9FE8D0")),
        Variant("light", "Light", [
            Shape(FULL, Grad("linear", [(0, WHITE), (1, "#FFB2D7D0")], (20, 18, 88, 90))),
        ], mark("#FF16332F", "#FF4C8279", "#FFEFFFFB", "#FF80EBD6")),
        Variant("dark", "Dark", [
            Shape(FULL, Grad("linear", [(0, "#FF29423E"), (1, "#FF101917")], (20, 18, 88, 90))),
        ], mark("#FF101B19", "#FF3C6B63", "#FFE1F8F3", "#FF48D4BF")),
        Variant("amoled", "AMOLED", [
            Shape(FULL, "#FF000000"),
        ], mark("#FF101010", "#FF515151", WHITE, "#FFB6B6B6")),
        Variant("green", "AMOLED green", [
            Shape(FULL, Grad("radial", [(0, "#FF12321F"), (1, "#FF000000")], (54, 54, 47))),
        ], mark("#FF07140D", "#FF258649", "#FFB6FFD1", "#FF39FF88")),
        Variant("red", "AMOLED red", [
            Shape(FULL, Grad("radial", [(0, "#FF39161B"), (1, "#FF000000")], (54, 54, 47))),
        ], mark("#FF1B0C0F", "#FFA73842", "#FFFFC8CC", "#FFFF4D5A")),
        Variant("circuit", "Circuit", [
            Shape(FULL, Grad("linear", [(0, "#FF12343C"), (1, "#FF211B3E")], (18, 18, 90, 90))),
            grid("#337DF9FF"),
        ], mark("#FF0E1726", "#FF587BA2", "#FF63F4DF", "#FFAD9BFF")),
    ]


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
    sw = (f' android:strokeWidth="{s.stroke_width}" android:strokeLineJoin="round"'
          ' android:strokeLineCap="round"') if s.stroke else ""
    body = f'<path{fa}{sa}{sw} android:pathData="{s.path}"'
    body += (">" + (fc + sc).replace("\n", "\n" + indent) + "\n" + indent + "</path>") if (fc or sc) else " />"
    return indent + body


def vector(shapes: list[Shape], comment: str, *, status: bool = False) -> str:
    inner = "\n".join(vd_shape(s, "        " if status else "    ") for s in shapes)
    dp, viewport = (24, 46) if status else (108, 108)
    if status:
        inner = ('    <group android:translateX="-31" android:translateY="-31">\n'
                 f'{inner}\n    </group>')
    return (
        '<?xml version="1.0" encoding="utf-8"?>\n'
        f"<!-- {comment} Generated by scripts/gen_launcher_icons.py. -->\n"
        '<vector xmlns:android="http://schemas.android.com/apk/res/android"\n'
        '    xmlns:aapt="http://schemas.android.com/aapt"\n'
        f'    android:width="{dp}dp" android:height="{dp}dp"\n'
        f'    android:viewportWidth="{viewport}" android:viewportHeight="{viewport}">\n'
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
        stroke = (f' stroke="{rgb}" stroke-opacity="{a:.3f}" stroke-width="{s.stroke_width}"'
                  ' stroke-linejoin="round" stroke-linecap="round"')
    return f'<path d="{s.path}" fill="{fill}"{stroke}/>'


def svg(v: Variant, mask: str, size: int) -> str:
    defs: list[str] = []
    bg = "\n".join(svg_shape(s, defs, f"{v.name}b") for s in v.background)
    fg = "\n".join(svg_shape(s, defs, f"{v.name}f") for s in v.foreground)
    clip = {
        "circle": '<circle cx="54" cy="54" r="36"/>',
        "squircle": '<rect x="18" y="18" width="72" height="72" rx="20"/>',
    }[mask]
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="18 18 72 72" width="{size}" height="{size}">\n'
            f'<defs>{"".join(defs)}<clipPath id="m">{clip}</clipPath></defs>\n'
            f'<g clip-path="url(#m)">\n{bg}\n{fg}\n</g>\n</svg>\n')


def render_png(source: str, path: str) -> None:
    subprocess.run(["rsvg-convert", "-o", path], input=source.encode(), check=True)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--preview", help="directory for SVG/PNG previews")
    ap.add_argument("--raster", action="store_true", help="refresh tracked PNGs")
    args = ap.parse_args()
    vs = variants()
    for v in vs:
        with open(os.path.join(RES, "drawable", f"covey_icon_bg_{v.name}.xml"), "w") as f:
            f.write(vector(v.background, f"Covey icon background, {v.label}."))
        with open(os.path.join(RES, "drawable", f"covey_icon_fg_{v.name}.xml"), "w") as f:
            f.write(vector(v.foreground, f"Covey terminal mark, {v.label}."))
        name = "ic_launcher" if v.name == "matte" else f"ic_launcher_{v.name}"
        with open(os.path.join(RES, "mipmap-anydpi-v26", f"{name}.xml"), "w") as f:
            f.write(adaptive(v.name))
    mono = [Shape(FRAME, stroke=WHITE, stroke_width=3.4), *glyph(WHITE, WHITE)]
    with open(os.path.join(RES, "drawable", "covey_mark_monochrome.xml"), "w") as f:
        f.write(vector(mono, "Single-color layer for Android themed icons."))
    with open(os.path.join(RES, "drawable", "ic_stat_covey.xml"), "w") as f:
        f.write(vector(glyph(WHITE, WHITE), "Covey status and notification icon.", status=True))

    matte = vs[0]
    branding = os.path.join(ROOT, "docs", "branding")
    with open(os.path.join(branding, "covey-icon.svg"), "w") as f:
        f.write(svg(matte, "squircle", 512))
    if args.raster:
        render_png(svg(matte, "squircle", 512), os.path.join(branding, "covey-icon-512.png"))
        render_png(svg(matte, "squircle", 192), os.path.join(ROOT, "internal", "linuxtray", "covey.png"))
        for density, size in [("mdpi", 48), ("hdpi", 72), ("xhdpi", 96), ("xxhdpi", 144), ("xxxhdpi", 192)]:
            render_png(svg(matte, "squircle", size), os.path.join(RES, f"mipmap-{density}", "ic_launcher.png"))

    if args.preview:
        os.makedirs(args.preview, exist_ok=True)
        for v in vs:
            for mask in ("circle", "squircle"):
                p = os.path.join(args.preview, f"{v.name}-{mask}.svg")
                source = svg(v, mask, 216)
                with open(p, "w") as f:
                    f.write(source)
                render_png(source, p[:-4] + ".png")
    print("\n".join(v.name for v in vs))


if __name__ == "__main__":
    main()
