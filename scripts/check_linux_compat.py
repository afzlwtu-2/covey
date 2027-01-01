#!/usr/bin/env python3
"""Fails when a built Linux app needs functions newer than Ubuntu 22.04 has (glibc 2.35, libstdc++ 12, GLib 2.72).

Usage: scripts/check_linux_compat.py BUNDLE_FOLDER

It reads what every program and library in the folder asks for: versioned symbols (glibc,
libstdc++) by their version, GLib's by the AVAILABLE_IN marks in the installed headers.
"""
import re
import subprocess
import sys
from pathlib import Path

LIMITS = {"GLIBC": (2, 35), "GLIBCXX": (3, 4, 30), "CXXABI": (1, 3, 13), "GCC": (12, 0)}
GLIB = (2, 72)


def version(text):
    return tuple(int(n) for n in text.split("."))


def glib_since():
    """The GLib version each function came with, from the headers."""
    folders = [Path(f[2:]) for f in subprocess.run(
        ["pkg-config", "--cflags-only-I", "gio-2.0", "gio-unix-2.0"], check=True, capture_output=True, text=True).stdout.split()]
    since = {}
    mark = re.compile(r"\b[A-Z]+_AVAILABLE_IN_(\d+)_(\d+)\b([^;{]*?)\b(g_\w+)\s*\(")
    for folder in folders:
        if "glib-2.0" not in str(folder):
            continue
        for header in folder.rglob("*.h"):
            for m in mark.finditer(header.read_text(errors="replace")):
                since.setdefault(m[4], (int(m[1]), int(m[2])))
    return since


def too_new(file, since):
    out = subprocess.run(["nm", "-D", "--undefined-only", str(file)], capture_output=True, text=True)
    for line in out.stdout.splitlines():
        kind, name = line.split()[-2:]
        if kind not in "Uu":  # a weak symbol may be missing
            continue
        name, _, ver = name.partition("@")
        m = re.fullmatch(r"@?([A-Z]+)_([\d.]+)", ver)
        if m and m[1] in LIMITS and version(m[2]) > LIMITS[m[1]]:
            yield f"{name} ({m[1]} {m[2]})"
        elif not ver and since.get(name, (0,)) > GLIB:
            yield f"{name} (GLib {'.'.join(map(str, since[name]))})"


def main():
    folder = Path(sys.argv[1])
    files = [f for f in folder.rglob("*") if f.is_file() and not f.is_symlink() and f.open("rb").read(4) == b"\x7fELF"]
    if not files:
        sys.exit(f"no programs in {folder}")
    since = glib_since()
    if since.get("g_once_init_enter_pointer", (2, 80)) != (2, 80) or len(since) < 500:
        sys.exit("could not read the GLib headers")
    bad = [f"{f.relative_to(folder)}: {s}" for f in files for s in too_new(f, since)]
    if bad:
        sys.exit("needs more than Ubuntu 22.04 has:\n  " + "\n  ".join(bad))
    print(f"{len(files)} programs and libraries run on Ubuntu 22.04 and newer")


if __name__ == "__main__":
    main()
