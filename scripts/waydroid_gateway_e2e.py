#!/usr/bin/env python3
"""Check outbound rules over direct LAN between two disposable Waydroid profiles."""

import argparse
import ipaddress
import json
import shlex
import subprocess
import time
from contextlib import ExitStack
from pathlib import PurePosixPath

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("first", help="ADB target of the first Waydroid profile")
parser.add_argument("second", help="ADB target of the second Waydroid profile")
args = parser.parse_args()
first, second = args.first, args.second
if first == second:
    parser.error("choose two distinct profiles")

port = "18731"
states = {}
cores = {}
lans = {}


def shell(serial, script, *, data=None, check=True):
    return subprocess.run(
        ["adb", "-s", serial, "shell", "-T", script],
        input=data, text=True, capture_output=True, timeout=25, check=check,
    )


def core(serial, *args, data=None, check=True):
    cmd = shlex.join([cores[serial], "--state", states[serial], *args])
    return shell(serial, cmd, data=data, check=check)


def local_route(serial, other, *args, data=None, check=True):
    return core(serial, "--interface", "eth0", "--lan-cidr", lans[serial],
                "--endpoint", f"{ipaddress.ip_interface(lans[other]).ip}:{port}",
                *args, data=data, check=check)


def if_blocked(result):
    return result.returncode != 0 and "blocked by this device" in result.stdout + result.stderr


with ExitStack() as cleanup:
    for label, serial in (("A", first), ("B", second)):
        product = shell(serial, "getprop ro.product.device").stdout.strip()
        if not product.startswith("waydroid"):
            raise SystemExit(f"{serial} is not a Waydroid device")
        raw = shell(serial, "ip -4 -o addr show dev eth0").stdout.split()
        lans[serial] = str(ipaddress.ip_interface(raw[raw.index("inet") + 1]))
        apk = shell(serial, "pm path com.termux").stdout.splitlines()[0]
        cores[serial] = str(PurePosixPath(apk.removeprefix("package:")).parent /
                            "lib/x86_64/libcovey_core.so")
        path = shell(serial, "umask 077; mktemp -d /data/local/tmp/covey-gateway.XXXXXX").stdout.strip()
        if not path.startswith("/data/local/tmp/covey-gateway."):
            raise RuntimeError(f"{serial} returned an unexpected scratch path")
        states[serial] = path
        quote = shlex.quote(path)
        cleanup.callback(shell, serial, f'd={quote}; '
                         'if test -s "$d/pid"; then kill "$(cat "$d/pid")" 2>/dev/null || true; fi; '
                         'rm -rf "$d"', check=False)
        core(serial, "init", f"Gateway {label}")
        daemon = shlex.join([cores[serial], "agent", "--state", path, "--interface", "eth0",
                             "--lan-cidr", lans[serial], "--port", port])
        shell(serial, f'd={quote}; {daemon} >"$d/agent.log" 2>&1 </dev/null & echo $! >"$d/pid"')
        for _ in range(25):
            if shell(serial, f"grep -q {port} {quote}/agent-status.json", check=False).returncode == 0:
                break
            time.sleep(.25)
        else:
            raise RuntimeError(shell(serial, f"tail -15 {quote}/agent.log").stdout)

    invitation = core(second, "invite", "--relay-class", "off").stdout
    peer_b = json.loads(invitation)["id"]
    peer_a = json.loads(core(first, "identity").stdout)["id"]
    paired = local_route(first, second, "pair", "-", data=invitation)
    if json.loads(paired.stdout)["status"] != "paired":
        raise RuntimeError("direct invitation did not pair the profiles")

    local_route(first, second, "resolve", peer_b)
    local_route(second, first, "resolve", peer_a)
    for serial, peer in ((first, peer_b), (second, peer_a)):
        def status(mode):
            return json.loads(core(serial, "--interface", "eth0", "--lan-cidr", lans[serial],
                                   "peer-status", peer, mode).stdout)
        refreshed = status("refresh")
        if refreshed["transport"] != "lan" or refreshed["interface"] != "eth0":
            raise RuntimeError("targeted status refresh did not use the verified LAN")
        for mode in ("local", "check", "seen"):
            cached = status(mode)
            if (cached["status"] != "sleeping" or cached["last_handshake_transport"] != "lan" or
                    cached["last_handshake_at"] != refreshed["last_handshake_at"] or
                    cached.get("transport") or cached.get("capabilities")):
                raise RuntimeError(f"peer-status {mode} did not use Android handshake history")
    core(first, "network-rule", peer_b, "files", "deny")
    if not if_blocked(local_route(first, second, "speedtest", peer_b, "1", check=False)):
        raise RuntimeError("the file stream was not blocked")
    local_route(first, second, "resolve", peer_b)
    core(first, "network-rule", peer_b, "files", "allow")
    transfer = json.loads(local_route(first, second, "speedtest", peer_b, "1").stdout)
    if transfer["bytes"] <= 0:
        raise RuntimeError("the restored direct stream sent no bytes")
    core(first, "network-rule", peer_b, "all", "deny")
    if not if_blocked(core(first, "--interface", "eth0", "--lan-cidr", lans[first],
                           "peer-status", peer_b, "local", check=False)):
        raise RuntimeError("a whole-device block did not stop the automatic status check")
    if not if_blocked(local_route(first, second, "roots", peer_b, check=False)):
        raise RuntimeError("a whole-device block did not stop the request")
    local_route(second, first, "resolve", peer_a)

print("Waydroid LAN passed: mutual pairing, feature block, restore and one-sided device block.")
