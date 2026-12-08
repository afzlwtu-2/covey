#!/usr/bin/env python3
"""Regenerates the file index in docs/PROJECT_MAP.md from the tracked source tree.

Each source file gets one line: its path, the first sentence of its own header or doc
comment, and its main declarations. The hand-written part of the map above the
generated marker is kept as it is. Run with --check to fail when the map is stale
(scripts/check.sh does this; the pre-commit hook in .githooks regenerates and stages it).
"""

from __future__ import annotations

import argparse
import re
import subprocess
import sys
from collections import defaultdict
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
MAP = ROOT / "docs" / "PROJECT_MAP.md"
MARKER = "<!-- generated:index — scripts/gen_project_map.py rewrites everything below -->"

SOURCE_SUFFIXES = {".go", ".dart", ".kt", ".kts", ".rs", ".py", ".sh", ".md", ".yml", ".yaml", ".toml"}
SKIP_PREFIXES = (
    "docs/licenses/",
    "app/linux/flutter/",
    "app/android/gradle/",
    "app/ios/",
    "app/macos/",
    "app/windows/",
    "app/web/",
    "app/test/fixtures/",
)
SKIP_NAMES = {"go.sum", "pubspec.lock", "Cargo.lock", "analysis_options.yaml"}
SUMMARY_LIMIT = 170
SYMBOL_LIMIT = 10


def tracked_files() -> list[str]:
    out = subprocess.run(
        ["git", "ls-files", "-z", "--cached"], cwd=ROOT, check=True, capture_output=True
    ).stdout.decode()
    files = []
    for path in out.split("\0"):
        if not path or not (ROOT / path).is_file():
            continue
        p = Path(path)
        if p.suffix not in SOURCE_SUFFIXES or p.name in SKIP_NAMES:
            continue
        if path.startswith(SKIP_PREFIXES) or path == "docs/PROJECT_MAP.md":
            continue
        files.append(path)
    return sorted(files)


def first_sentence(text: str) -> str:
    text = re.sub(r"\s+", " ", text).strip()
    text = re.sub(r"\[([^\]]+)\]\([^)]*\)", r"\1", text)  # markdown links
    match = re.match(r"(.+?[.!?])(\s|$)", text)
    sentence = match.group(1) if match else text
    if len(sentence) > SUMMARY_LIMIT:
        sentence = sentence[: SUMMARY_LIMIT - 1].rstrip() + "…"
    return sentence.replace("|", "\\|")


def comment_block(lines: list[str], start: int, prefixes: tuple[str, ...]) -> str:
    parts = []
    for line in lines[start:]:
        stripped = line.strip()
        prefix = next((p for p in prefixes if stripped.startswith(p)), None)
        if prefix is None:
            break
        parts.append(stripped[len(prefix):].strip())
    return " ".join(parts)


def block_comment(text: str, start: int) -> str:
    end = text.find("*/", start)
    body = text[start + 3 : end if end != -1 else None]
    return " ".join(line.strip().lstrip("*").strip() for line in body.splitlines())


def go_summary(text: str) -> tuple[str, str]:
    """Returns (package doc, file summary)."""
    lines = text.splitlines()
    package_doc = ""
    file_doc = ""
    for i, line in enumerate(lines):
        if line.startswith("package "):
            j = i - 1
            while j >= 0 and lines[j].startswith("//"):
                j -= 1
            block = comment_block(lines, j + 1, ("//",)) if j + 1 < i else ""
            if block.startswith("Package ") or block.startswith("Command "):
                package_doc = block
            elif block and not block.startswith("go:build") and not block.startswith("+build"):
                file_doc = block
            break
    if not file_doc:
        # The doc comment of the first top-level function or type (then var/const).
        docs: dict[str, str] = {}
        i = 0
        while i < len(lines):
            if lines[i].startswith("// "):
                j = i
                while j < len(lines) and lines[j].startswith("//"):
                    j += 1
                match = re.match(r"(func|type|var|const) ", lines[j]) if j < len(lines) else None
                if match:
                    kind = "decl" if match.group(1) in ("func", "type") else "value"
                    docs.setdefault(kind, comment_block(lines, i, ("//",)))
                i = j
            i += 1
        file_doc = docs.get("decl") or docs.get("value", "")
    return package_doc, file_doc


def go_symbols(text: str) -> list[str]:
    """Top-level types and functions (no methods); unexported ones when nothing is exported."""
    names = []
    for match in re.finditer(r"^(?:type (\w+)|func (\w+))", text, re.M):
        name = match.group(1) or match.group(2)
        if name not in names and name not in ("init", "main"):
            names.append(name)
    exported = [n for n in names if n[0].isupper()]
    return exported or names


def first_doc_comment(text: str, line_prefixes: tuple[str, ...]) -> str:
    """The first comment block after the imports (or the file's opening comment)."""
    lines = text.splitlines()
    for i, line in enumerate(lines):
        stripped = line.strip()
        if not stripped or re.match(r"(package|import|library|part|@file:)\b", stripped):
            continue
        if stripped.startswith("/**") or stripped.startswith("/*"):
            offset = sum(len(l) + 1 for l in lines[:i]) + line.index("/*")
            return block_comment(text, offset)
        prefix = next((p for p in line_prefixes if stripped.startswith(p)), None)
        if prefix:
            block = comment_block(lines, i, line_prefixes)
            if block.lower().startswith(("ignore_for_file", "coverage:", "copyright")):
                continue
            return block
        if stripped.startswith("@"):
            continue
        break
    return ""


def dart_symbols(text: str) -> list[str]:
    names = []
    pattern = r"^(?:abstract |sealed |final |base |interface )*(?:class|enum|mixin|extension|typedef) (\w+)"
    for match in re.finditer(pattern, text, re.M):
        if match.group(1) not in names and match.group(1) != "on":
            names.append(match.group(1))
    public = [n for n in names if not n.startswith("_")]
    return public or names


def kotlin_symbols(text: str) -> list[str]:
    names = []
    pattern = r"^(?:(?:private|internal|public|data|sealed|abstract|open|enum|inner|annotation) )*(?:class|object|interface) (\w+)"
    for match in re.finditer(pattern, text, re.M):
        if match.group(1) not in names:
            names.append(match.group(1))
    return names


def rust_symbols(text: str) -> list[str]:
    return list(dict.fromkeys(re.findall(r"^pub (?:struct|enum|fn|trait) (\w+)", text, re.M)))


def python_summary(text: str) -> str:
    match = re.match(r'(?:#[^\n]*\n|\s)*(?:"""|\'\'\')(.*?)(?:"""|\'\'\')', text, re.S)
    if match:
        return match.group(1)
    return shell_summary(text)


def shell_summary(text: str) -> str:
    lines = text.splitlines()
    start = 1 if lines and lines[0].startswith("#!") else 0
    while start < len(lines) and (not lines[start].strip() or lines[start].startswith("set -")):
        start += 1
    return comment_block(lines, start, ("#",))


def markdown_summary(text: str) -> str:
    for line in text.splitlines():
        if line.startswith("# "):
            return line[2:].strip()
    return ""


def yaml_summary(text: str) -> str:
    match = re.search(r"^name:\s*(.+)$", text, re.M)
    comment = comment_block(text.splitlines(), 0, ("#",))
    return comment or (match.group(1).strip() if match else "")


def describe(path: str) -> tuple[str, list[str], str]:
    """Returns (summary, symbols, Go package doc)."""
    text = (ROOT / path).read_text(errors="replace")
    suffix = Path(path).suffix
    if suffix == ".go":
        package_doc, summary = go_summary(text)
        return summary, go_symbols(text), package_doc
    if suffix == ".dart":
        return first_doc_comment(text, ("///", "//")), dart_symbols(text), ""
    if suffix in (".kt", ".kts"):
        return first_doc_comment(text, ("//",)), kotlin_symbols(text), ""
    if suffix == ".rs":
        summary = comment_block(text.splitlines(), 0, ("//!",)) or first_doc_comment(text, ("///", "//"))
        return summary, rust_symbols(text), ""
    if suffix == ".py":
        return python_summary(text), [], ""
    if suffix == ".sh":
        return shell_summary(text), [], ""
    if suffix == ".md":
        return markdown_summary(text), [], ""
    if suffix in (".yml", ".yaml", ".toml"):
        return yaml_summary(text), [], ""
    return "", [], ""


def group_of(path: str) -> str:
    parent = str(Path(path).parent)
    return "(repository root)" if parent == "." else parent


def is_test(path: str) -> bool:
    name = Path(path).name
    return name.endswith(("_test.go", "_test.dart", "Test.kt")) or path.startswith("app/test/")


def render() -> str:
    files = tracked_files()
    groups: dict[str, list[str]] = defaultdict(list)
    for path in files:
        groups[group_of(path)].append(path)

    out = [
        MARKER,
        "",
        "## File index",
        "",
        "One line per tracked source file: the first sentence of its header comment, then its",
        "main declarations. Go tests are counted per package. `(no header)` marks a file whose",
        "first comment does not describe it yet; adding one improves this map.",
        "",
    ]
    missing = 0
    for group in sorted(groups):
        entries = groups[group]
        lines = []
        package_doc = ""
        tests: list[str] = []
        for path in entries:
            name = Path(path).name
            if is_test(path) and not path.startswith("app/test/fakes/"):
                tests.append(name)
                continue
            summary, symbols, pkg = describe(path)
            package_doc = package_doc or pkg
            text = first_sentence(summary) if summary else ""
            if not text:
                missing += 1
                text = "(no header)"
            line = f"- `{name}` — {text}"
            if symbols:
                shown = ", ".join(symbols[:SYMBOL_LIMIT])
                more = f" +{len(symbols) - SYMBOL_LIMIT}" if len(symbols) > SYMBOL_LIMIT else ""
                line += f" · {shown}{more}"
            lines.append(line)
        out.append(f"### `{group}/`" if group != "(repository root)" else f"### {group}")
        out.append("")
        if package_doc:
            out.append(first_sentence(package_doc))
            out.append("")
        out.extend(lines)
        if tests:
            out.append("- tests: " + ", ".join(f"`{t}`" for t in tests))
        out.append("")
    out.append(f"_{len(files)} files indexed, {missing} without a descriptive header._")
    out.append("")
    return "\n".join(out)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--check", action="store_true", help="exit 1 if the map is out of date")
    args = parser.parse_args()

    current = MAP.read_text() if MAP.exists() else ""
    if MARKER not in current:
        print(f"{MAP.relative_to(ROOT)} lacks the generated marker line", file=sys.stderr)
        return 1
    manual = current.split(MARKER, 1)[0]
    updated = manual + render()
    if args.check:
        if updated != current:
            print(
                "docs/PROJECT_MAP.md is out of date: run python3 scripts/gen_project_map.py",
                file=sys.stderr,
            )
            return 1
        return 0
    if updated != current:
        MAP.write_text(updated)
        print("docs/PROJECT_MAP.md updated")
    return 0


if __name__ == "__main__":
    sys.exit(main())
