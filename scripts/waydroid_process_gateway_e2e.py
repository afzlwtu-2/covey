#!/usr/bin/env python3
"""Verify Android process traffic and isolation in a disposable Waydroid instance."""

import argparse
from contextlib import contextmanager
import ipaddress
import json
import shlex
import socketserver
import subprocess
import threading
import time
from pathlib import PurePosixPath

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("adb", help="the disposable Waydroid ADB target")
parser.add_argument("lxc_path", help="the Waydroid profile's LXC directory")
parser.add_argument("container", help="the Waydroid profile's verified container name")
parser.add_argument("host", type=ipaddress.IPv4Address, help="the laptop's address on the Waydroid bridge")
parser.add_argument("mode", choices=["vpn", "root"])
parser.add_argument("--responder-adb", help="serve the fixture on another Waydroid profile instead of the laptop")
parser.add_argument("--allow-asymmetric-routes", action="store_true",
                    help="temporarily use loose reverse-path filtering in the disposable VPN profile")
args = parser.parse_args()


def adb(*command):
    return subprocess.check_output(["adb", "-s", args.adb, "shell", *command], text=True).strip()


if not adb("getprop", "ro.product.device").startswith("waydroid"):
    raise SystemExit("the target is not Waydroid")
if not args.lxc_path.startswith("/run/wmctl-") or not args.container.startswith("wd"):
    raise SystemExit("choose the disposable profile's wmctl LXC container")
attach = ["sudo", "-n", "lxc-attach", "-P", args.lxc_path, "-n", args.container]


def inside(argv, *, uid=None, data=None, check=True):
    command = attach[:]
    if uid is not None:
        command += [f"--uid={uid}", "--gid=3003"]
    return subprocess.run(command + ["--", *argv], input=data, capture_output=True,
                          text=True, timeout=30, check=check)


if str(ipaddress.IPv4Address(args.adb.split(":")[0])) + "/" not in inside(
    ["/system/bin/ip", "-4", "-o", "addr", "show", "dev", "eth0"],
).stdout:
    raise SystemExit("LXC instance and ADB address differ")
state = "/data/user/0/com.termux/files/covey"
uid = int(inside(["/system/bin/toybox", "stat", "-c", "%u", state]).stdout)
apk = adb("pm", "path", "com.termux").splitlines()[0].removeprefix("package:")
binary = str(PurePosixPath(apk).parent / "lib/x86_64/libcovey_core.so")
cli = [binary, "--state", state, "network-process"]
saved = inside(cli + ["config"], uid=uid).stdout
base = json.loads(saved)
if args.mode == "vpn":
    if not json.loads(inside(cli + ["status"], uid=uid).stdout)["vpn"] or base["android"] != "vpn":
        raise SystemExit("enable Covey VPN in the disposable profile before testing")
elif base["android"] == "vpn":
    raise SystemExit("turn off the profile's VPN before testing the Root backend")


class Echo(socketserver.BaseRequestHandler):
    def handle(self):
        self.request.settimeout(4)
        if self.request.recv(32):
            self.request.sendall(b"covey-network-ok\n")


@contextmanager
def use_vpn_routes():
    if args.mode != "vpn" or not args.allow_asymmetric_routes:
        yield
        return
    pid = subprocess.check_output(
        ["sudo", "-n", "lxc-info", "-P", args.lxc_path, "-n", args.container, "-pH"], text=True,
    ).strip()
    if not pid.isdecimal():
        raise RuntimeError("the disposable profile is not running")
    ns = ["sudo", "-n", "nsenter", "-t", pid, "-n"]
    keys = [f"net.ipv4.conf.{iface}.rp_filter" for iface in ("all", "eth0", "tun0")]
    saved_values = [subprocess.check_output(ns + ["sysctl", "-n", key], text=True).strip() for key in keys]
    try:
        subprocess.run(ns + ["sysctl", "-q", "-w", *[f"{key}=2" for key in keys]], check=True)
        yield
    finally:
        subprocess.run(
            ns + ["sysctl", "-q", "-w", *[f"{key}={value}" for key, value in zip(keys, saved_values)]],
            check=True,
        )


def vpn_status():
    return json.loads(inside(cli + ["status"], uid=uid).stdout)["vpn"]


@contextmanager
def serve():
    if args.responder_adb:
        responder = ["adb", "-s", args.responder_adb, "shell"]
        product = subprocess.check_output(responder + ["getprop", "ro.product.device"], text=True)
        if not product.strip().startswith("waydroid") or args.responder_adb.split(":")[0] != str(args.host):
            raise RuntimeError("the responder must be the specified disposable Waydroid address")
        port = 18747
        command = "/system/bin/toybox nc -L -p 18747 /system/bin/toybox echo covey-network-ok"
        with subprocess.Popen(responder + [command], stdout=subprocess.DEVNULL, stderr=subprocess.PIPE) as child:
            try:
                time.sleep(.3)
                if child.poll() is not None:
                    raise RuntimeError(f"the responder did not start: {child.stderr.read().decode()}")
                yield port
            finally:
                child.terminate()
                child.wait(timeout=5)
    else:
        with socketserver.TCPServer((str(args.host), 0), Echo) as server:
            worker = threading.Thread(target=server.serve_forever, daemon=True)
            worker.start()
            try:
                yield server.server_address[1]
            finally:
                server.shutdown()
                worker.join(timeout=2)


with use_vpn_routes(), serve() as port:
    request = ["sh", "-c", "/system/bin/toybox printf fixture | /system/bin/toybox nc -w 3 "
               + shlex.join([str(args.host), str(port)])]

    def request_as(who):
        return inside(["/system/bin/" + request[0], *request[1:]], uid=who, check=False)

    try:
        policy = {**base, "android": args.mode, "deny": []}
        inside(cli + ["config", "-"], uid=uid, data=json.dumps(policy))
        before = vpn_status() if args.mode == "vpn" else None
        allowed = request_as(uid)
        if "covey-network-ok" not in allowed.stdout:
            outside = request_as(2000)
            raise RuntimeError(f"expected app traffic: result {allowed.returncode}, {allowed.stderr!r}, outside {outside.stdout!r} {outside.stderr!r}")
        policy["deny"] = [str(args.host) + "/32"]
        inside(cli + ["config", "-"], uid=uid, data=json.dumps(policy))
        if args.mode == "root":
            inside(cli + ["root", str(uid), "on"])
        assert "covey-network-ok" not in request_as(uid).stdout, "app destination deny failed"
        assert "covey-network-ok" in request_as(2000).stdout, "app rule affected another UID"
        if before is not None:
            for _ in range(10):
                status = vpn_status()
                if (status["received_bytes"] > before["received_bytes"]
                        and status["blocked_connections"] > before["blocked_connections"]):
                    break
                time.sleep(.2)
            else:
                raise RuntimeError(f"the VPN did not report a forwarded response and a deny: {status}")
    finally:
        if args.mode == "root":
            inside(cli + ["root", str(uid), "off"])
        inside(cli + ["config", "-"], uid=uid, data=saved)

print(f"Waydroid {args.mode} passed: allowed traffic, denied traffic and other UID isolation.")
