#!/usr/bin/env python3
"""Keep Covey-owned Go TCP, UDP, TLS and system DNS calls behind the gateway."""

import re
from pathlib import Path

root = Path(__file__).resolve().parent.parent
gateway = root / "internal/netgw/socket/socket.go"
selectors = {
    "net": r"Dial(?:er|Timeout|TCP|UDP|IP)?|DefaultResolver|Lookup\w+|Resolve(?:TCP|UDP|IP)Addr",
    "crypto/tls": r"Dial(?:er|WithDialer)?",
    "net/http": r"DefaultClient|DefaultTransport|Get|Head|Post|PostForm",
}
violations = []
for area in ("cmd", "internal", "spikes"):
    for path in (root / area).rglob("*.go"):
        if path == gateway or path.name.endswith("_test.go"):
            continue
        source = path.read_text()
        for package, names in selectors.items():
            imported = re.search(rf'^\s*(?:(\w+)\s+)?"{package}"\s*$', source, re.M)
            if not imported:
                continue
            alias = imported.group(1) or package.rsplit("/", 1)[-1]
            pattern = re.compile(rf'(?<![\w.]){alias}\.(?:{names})\b')
            for n, line in enumerate(source.splitlines(), 1):
                if not line.lstrip().startswith("//") and pattern.search(line):
                    violations.append(f"{path.relative_to(root)}:{n}: use internal/netgw/socket")
if violations:
    raise SystemExit("\n".join(violations))
