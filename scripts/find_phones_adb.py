#!/usr/bin/env python3
# Finds every paired Android phone at its current Wi-Fi address (waking it, following network and IP changes) through the Covey MCP adb_connect tool and prints the ADB serials that connected; phones it cannot reach are named on stderr.
import json, subprocess, sys
cli, state = sys.argv[1], sys.argv[2]
p = subprocess.Popen([cli, "--state", state, "mcp"], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
def call(i, method, params=None):
    p.stdin.write(json.dumps({"jsonrpc": "2.0", "id": i, "method": method, "params": params or {}}) + "\n"); p.stdin.flush()
    while True:
        line = p.stdout.readline()
        if not line: return None
        m = json.loads(line)
        if m.get("id") == i: return m
call(1, "initialize", {"protocolVersion": "2024-11-05", "capabilities": {}, "clientInfo": {"name": "release", "version": "1"}})
p.stdin.write(json.dumps({"jsonrpc": "2.0", "method": "notifications/initialized"}) + "\n"); p.stdin.flush()
def tool(i, name, args):
    r = call(i, "tools/call", {"name": name, "arguments": args}) or {}
    res = r.get("result") or {}
    text = "".join(c.get("text", "") for c in res.get("content", []))
    try: return json.loads(text), res.get("isError")
    except Exception: return text, True
devs, _ = tool(2, "devices_list", {})
for n, d in enumerate(devs.get("devices", []) if isinstance(devs, dict) else []):
    if d.get("this") or "adb" not in d: continue
    out, err = tool(10 + n, "adb_connect", {"device": d["id"]})
    if not err and isinstance(out, dict) and out.get("state") == "device":
        print(out["serial"])
    else:
        print(f"{d.get('name')}: {out if isinstance(out, str) else json.dumps(out)}", file=sys.stderr)
p.stdin.close(); p.wait(timeout=10)
