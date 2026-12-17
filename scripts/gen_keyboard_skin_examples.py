# Writes the bundled example keyboard skins (app/assets/keyboard_skins/*.json and examples.json); run: python3 scripts/gen_keyboard_skin_examples.py app/assets/keyboard_skins
import json, math, random, sys
out = sys.argv[1]
def f(v): return f"{v:.3f}".rstrip('0').rstrip('.') if abs(v) > 1e-9 else "0"

# Spill: liquid waving across each cap with drips; three variants, mirrored per key.
spill_paths = [
 "M -0.05 0.3 C 0.12 0.22 0.22 0.4 0.33 0.33 L 0.33 0.78 A 0.06 0.05 0 0 0 0.45 0.78 L 0.45 0.32 C 0.62 0.24 0.8 0.4 1.05 0.29",
 "M -0.05 0.34 C 0.2 0.26 0.4 0.42 0.58 0.33 L 0.58 0.62 A 0.06 0.05 0 0 0 0.7 0.62 L 0.7 0.31 C 0.82 0.26 0.92 0.36 1.05 0.32",
 "M -0.05 0.28 C 0.08 0.24 0.14 0.36 0.2 0.32 L 0.2 0.55 A 0.05 0.045 0 0 0 0.3 0.55 L 0.3 0.34 C 0.45 0.25 0.6 0.4 0.72 0.3 L 0.72 0.92 A 0.05 0.045 0 0 0 0.82 0.92 L 0.82 0.31 C 0.9 0.27 0.97 0.33 1.05 0.3",
]
wing = "0.2 + 0.8*smoothstep(0, 1, mix(1 - wave(t/0.92 - 0.48*out), wave(t/0.92 - 0.48*out), clamp((0.5 - y)/0.35*0.5 + 0.5, 0, 1)))"
spill = {
 "covey_keyboard_skin": 1, "id": "spill-wings", "name": "Spill wings",
 "description": "Clear dripping keycaps lit from below; wings of light flap up and down.",
 "colors": {"key": "#0a0e12", "action_key": "#080b0f", "space_key": "#0a0e12", "border": "#22303a",
            "label": "#dff8ff", "sub_label": "#7f9aa6", "space_label": "#7f9aa6"},
 "border_width": 1.2, "key_radius": 6,
 "light": {"color": "user", "level": wing, "border": {"gradient": "bottom"},
           "fill": {"strength": 0.28, "from": "bottom", "reach": 0.6}},
 "texture": {"scope": "key", "layers": [{"paths": spill_paths, "vary": True, "stroke": "white",
            "width": 1.0, "alpha": 0.35, "lit": 0.65, "fade": "down", "glow": 3}]},
}

# Spider web across the whole keyboard: spokes and sagging rings, built in a 2:1 space.
rnd = random.Random(7)
A = 2.0
hub = (0.47*A, 0.52)
spokes = 16
angles = [i*2*math.pi/spokes + (rnd.random()-0.5)*0.24 for i in range(spokes)]
def at(a, r): return (hub[0] + math.cos(a)*r, hub[1] + math.sin(a)*r)
def pt(p): return f"{f(p[0]/A)} {f(p[1])}"
d = []
reach = 1.2
for a in angles:
    d.append(f"M {pt(hub)} L {pt(at(a, reach))}")
r = 0.05
while r < reach:
    ring = [at(a, r*(1+(rnd.random()-0.5)*0.16)) for a in angles]
    seg = [f"M {pt(ring[0])}"]
    for i in range(spokes):
        p0, p1 = ring[i], ring[(i+1) % spokes]
        mid = ((p0[0]+p1[0])/2, (p0[1]+p1[1])/2)
        sag = (mid[0] + (hub[0]-mid[0])*0.14, mid[1] + (hub[1]-mid[1])*0.14)
        seg.append(f"Q {pt(sag)} {pt(p1)}")
    d.append(" ".join(seg))
    r *= 1.42
web = {
 "covey_keyboard_skin": 1, "id": "spider-web", "name": "Spider web",
 "description": "One web spun across the keys; the light breathes slowly through it.",
 "colors": {"key": "#0c0c10", "border": "#2a2a33"},
 "light": {"color": "user", "level": "0.35 + 0.65*wave(t/4)", "border": {"gradient": "none"}},
 "texture": {"scope": "board", "layers": [{"paths": d, "stroke": "white", "width": 0.9, "alpha": 0.3, "lit": 0.3}]},
}

# Aurora: slow rainbow drifting across, with a ring from every key press.
aurora = {
 "covey_keyboard_skin": 1, "id": "aurora-ripple", "name": "Aurora ripple",
 "description": "Soft colors drift across the keys and every key press sends a ring.",
 "colors": {"key": "#0b0d14", "border": "#1c2233"},
 "light": {"hue": "t/8 - x*0.6 + y*0.2", "saturation": 0.75,
           "level": "max(0.35 + 0.25*wave(t/3 - x), ripple(0.8, 0.1, 1.4), clamp(1 - press/0.6, 0, 1))",
           "border": {"gradient": "none"}, "fill": {"strength": 0.18, "from": "center", "reach": 0.8}},
}
names = []
for skin in (spill, web, aurora):
    name = skin["id"] + ".json"
    with open(f"{out}/{name}", "w") as fh:
        json.dump(skin, fh, indent=2)
        fh.write("\n")
    names.append(name)
with open(f"{out}/examples.json", "w") as fh:
    json.dump(names, fh, indent=2); fh.write("\n")
print(names)
