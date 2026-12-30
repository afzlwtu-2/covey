#!/usr/bin/env python3
"""Two-process add-on checks on loopback: bare and full devices, an earlier Covey, upgrade and downgrade, recovery, signed packages and idle use.

With --slim FOLDER, NEW is the bare Covey and every add-on comes as a signed package from FOLDER
(scripts/build_addons.sh), served on this computer.

Every device is a temporary identity with its own HOME. sudo, systemctl and other tools that
could change this computer are replaced by commands that fail.
"""
import argparse
import concurrent.futures
import json
import os
from pathlib import Path
import select
import shutil
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
import uuid

BLOCKED = "sudo pkexec doas systemctl loginctl ufw nft iptables firewall-cmd adb ssh tailscale notify-send".split()
ACCESS = "files:read,share:text"
PROGRAMS = set("agents files sync vaults media public share monitor terminal desktop actions tray setup backup developer".split())


class Device:
    def __init__(self, work, stubs, name, core, bare=None, source=None):
        self.dir = work / name
        self.state = self.dir / "state"
        (self.dir / "home").mkdir(parents=True)
        self.core, self.agent, self.name = core, None, name
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            self.port = s.getsockname()[1]
        self.env = {"PATH": f"{stubs}:/usr/bin", "HOME": str(self.dir / "home"), "LANG": "C.UTF-8",
                    "XDG_RUNTIME_DIR": str(self.dir), "DBUS_SESSION_BUS_ADDRESS": "unix:path=/nonexistent"}
        if bare:
            self.run("modules", "bootstrap")
        if source:
            self.run("packages", "source", "any-server", "on", source)
            if not bare:  # what an update to the bare Covey downloads in the background
                for kind in {i.split(".")[0] for i in self.enabled()} & PROGRAMS | {"syncthing", "tailnet", "wireguard"}:
                    self.run("packages", "ensure", kind)
        self.id = self.run("init", name)["id"]
        self.folder = self.dir / "home" / "shared"
        self.folder.mkdir()
        (self.folder / "hello.txt").write_text(f"from {name}\n")
        self.run("export", "shared", str(self.folder))

    def raw(self, *a, data=None, peer=None):
        net = ["--interface", "lo", "--lan-cidr", "127.0.0.1/8"]
        if peer:
            net += ["--endpoint", f"127.0.0.1:{peer.port}"]
        return subprocess.run([str(self.core), "--state", str(self.state), *net, *a], text=True, input=data,
                              capture_output=True, timeout=60, env=self.env)

    def run(self, *a, **kw):
        p = self.raw(*a, **kw)
        if p.returncode:
            raise AssertionError(f"{self.name}: {' '.join(a)}: {p.stderr.strip()[-600:]}")
        return json.loads(p.stdout) if p.stdout.strip() else None

    def refused(self, *a, **kw):
        p = self.raw(*a, **kw)
        if p.returncode == 0:
            raise AssertionError(f"{self.name}: {' '.join(a)} should have been refused, got {p.stdout[:300]}")
        return p.stderr.strip()

    def start(self):
        self.err = (self.dir / "agent.err").open("a")
        self.agent = subprocess.Popen([str(self.core), "agent", "--state", str(self.state), "--interface", "lo",
                                       "--lan-cidr", "127.0.0.1/8", "--port", str(self.port)],
                                      stdout=subprocess.PIPE, stderr=self.err, text=True, env=self.env)
        if not select.select([self.agent.stdout], [], [], 20)[0]:
            raise AssertionError(f"{self.name}: the agent did not start")
        self.agent.stdout.readline()
        return self

    def stop(self):
        if self.agent:
            self.agent.terminate()
            try:
                self.agent.wait(timeout=10)
            except subprocess.TimeoutExpired:
                self.agent.kill()
                self.agent.wait()
            self.agent.stdout.close()
            self.err.close()
            self.agent = None

    def enabled(self):
        return set(self.run("modules", "list")["enabled"])

    def features(self, peer):
        return set(self.run("peer-caps", peer.id, peer=peer)["features"] or [])


def eventually(check, what, seconds=8):
    end = time.monotonic() + seconds
    while True:
        try:
            if check():
                return
            last = "still false"
        except AssertionError as e:
            last = str(e)
        if time.monotonic() > end:
            raise AssertionError(f"{what}: {last}")
        time.sleep(.2)


def pair(host, client):
    invitation = host.run("invite", "--manual")
    client.run("pair", "-", data=json.dumps(invitation), peer=host)
    host.run("approve", client.id, "all", "1h")
    client.run("finish", host.id, peer=host)


def connect(a, b):
    """Pairs both agents and lets each open the other's folder."""
    a.start(), b.start()
    pair(a, b)
    if not any(p["id"] == b.id and p["status"] == "paired" for p in a.run("peers")):
        raise AssertionError("the host does not list the paired device")
    for d, peer in ((a, b), (b, a)):
        d.run("access", peer.id, "set", ACCESS)


def text(message="hi"):
    return json.dumps({"id": uuid.uuid4().hex, "text": message})


def bare_bare(make, _):
    a, b = make("bare-a", bare=True), make("bare-b", bare=True)
    assert a.enabled() == b.enabled() == set()
    connect(a, b)
    assert not a.features(b) & {"remote-files-v1", "quick-share-file-v1", "share-text-v1"}, a.features(b)
    for op in (["roots", b.id], ["send-text", b.id, "-"], ["monitor-peer", b.id]):
        a.refused(*op, data=text(), peer=b)
    # The client half alone gets nothing from a device that shares nothing.
    a.run("modules", "enable", "files", "share", "monitor")
    for op in (["roots", b.id], ["send-text", b.id, "-"], ["monitor-peer", b.id]):
        a.refused(*op, data=text(), peer=b)
    b.stop()
    b.start()
    a.features(b)
    b.run("revoke", a.id)
    a.refused("peer-caps", b.id, peer=b)
    return "paired, reconnected and revoked with no service on"


def bare_full(make, _):
    a, b = make("bare", bare=True), make("full")
    connect(a, b)
    a.refused("roots", b.id, peer=b)
    b.refused("roots", a.id, peer=a)
    a.run("modules", "enable", "files")
    a.run("pull", b.id, "shared", "hello.txt", str(a.dir / "got"), peer=b)
    b.refused("roots", a.id, peer=a)
    a.run("modules", "enable", "files.host")
    eventually(lambda: b.run("roots", a.id, peer=a) is not None, "turning on browsing needs no restart")
    b.run("modules", "disable", "files.host")
    eventually(lambda: a.refused("roots", b.id, peer=b), "turning off browsing needs no restart")
    assert "remote-files-v1" not in a.features(b)
    b.run("modules", "enable", "files.host")
    eventually(lambda: a.run("roots", b.id, peer=b) is not None, "the grant returns with the service")
    return "only what both sides turned on and allowed works, live in both directions"


def share_only(make, _):
    a, b = make("sender", bare=True), make("receiver", bare=True)
    a.run("modules", "enable", "share")
    b.run("modules", "enable", "share.receive")
    connect(a, b)
    b.run("access", a.id, "set", "files:read")
    a.refused("send-text", b.id, "-", data=text("no"), peer=b)
    assert "no" not in json.dumps(b.run("share-inbox"))
    b.run("access", a.id, "set", ACCESS)
    message = text("once only")
    a.run("send-text", b.id, "-", data=message, peer=b)
    a.raw("send-text", b.id, "-", data=message, peer=b)
    assert json.dumps(b.run("share-inbox")).count("once only") == 1
    b.run("modules", "disable", "share.receive")
    eventually(lambda: a.refused("send-text", b.id, "-", data=text("late"), peer=b), "receiving text ends at once")
    assert "once only" in json.dumps(b.run("share-inbox"))
    b.refused("roots", a.id, peer=a)
    return "text works without Files; refusals write nothing; the inbox survives"


def monitoring(make, _):
    a, b = make("viewer", bare=True), make("reader", bare=True)
    a.run("modules", "enable", "monitor")
    b.run("modules", "enable", "monitor.host")
    connect(a, b)
    b.run("monitor-access", a.id, "off")
    a.refused("monitor-peer", b.id, peer=b)
    b.run("monitor-access", a.id, "on")
    assert a.run("monitor-peer", b.id, peer=b)
    assert "agents" not in b.enabled() and "agents.host" not in b.enabled()
    b.run("modules", "disable", "monitor.host")
    eventually(lambda: a.refused("monitor-peer", b.id, peer=b), "readings end at once")
    return "readings work without Agents and only with permission"


def upgrade(make, args):
    a, b = make("upgraded", core=args.old), make("peer", core=args.old)
    connect(a, b)
    b.run("pull", a.id, "shared", "hello.txt", str(b.dir / "before"), peer=a)
    before = a.run("peers")
    a.stop()
    a.core = args.new
    a.run("modules", "bootstrap")
    if args.source:
        a.run("packages", "source", "any-server", "on", args.source)
    assert a.run("identity")["id"] == a.id
    assert [(p["id"], p["status"]) for p in a.run("peers")] == [(p["id"], p["status"]) for p in before]
    on = a.enabled()
    assert {"files", "files.host", "sync", "vaults", "agents", "terminal"} <= on and "monitor" not in on, on
    a.start()
    if args.source:  # the programs arrive in the background
        eventually(lambda: "remote-files-v1" in b.features(a), "the add-ons' programs are downloaded", 40)
        eventually(lambda: a.run("roots", b.id, peer=b) is not None, "Files is there", 40)
    b.run("pull", a.id, "shared", "hello.txt", str(b.dir / "after"), peer=a)
    a.run("pull", b.id, "shared", "hello.txt", str(a.dir / "from-old"), peer=b)
    a.run("modules", "disable", "files.host")
    eventually(lambda: b.refused("roots", a.id, peer=a), "an earlier Covey is refused as well")
    a.stop()
    a.core = args.old  # downgrade: the earlier version ignores the choices
    a.start()
    assert a.run("identity")["id"] == a.id
    b.run("roots", a.id, peer=a)
    a.stop()
    a.core = args.new
    a.start()
    assert "files.host" not in a.enabled()
    b.refused("roots", a.id, peer=a)
    return "identity, peers and grants kept through upgrade, downgrade and upgrade"


def recovery(make, _):
    a, b = make("damaged"), make("other")
    connect(a, b)
    a.run("modules", "disable", "vaults")
    wanted = a.enabled()
    a.stop()
    database = next(p for p in a.state.glob("*.db"))
    with sqlite3.connect(database) as db:
        assert db.execute("UPDATE preferences SET value='{\"version\":9' WHERE key='modules.v1'").rowcount == 1
    db.close()
    a.start()
    b.features(a)
    b.refused("roots", a.id, peer=a)
    assert a.raw("modules", "list").returncode != 0
    a.run("modules", "restore")
    assert a.enabled() - wanted <= {"vaults"} and wanted <= a.enabled()
    eventually(lambda: b.run("roots", a.id, peer=a) is not None, "services return after recovery")
    return "an unreadable list turns services off, keeps the connection and can be restored"


def server(make, _):
    """A bare server gains and loses services with the add-ons of two devices, also after being offline."""
    host, a, b = make("server"), make("laptop", bare=True), make("phone", bare=True)
    host.run("server", "setup", "--no-start")
    assert host.enabled() == set(), host.enabled()
    host.start(), a.start(), b.start()
    for d in (a, b):
        pair(host, d)
        host.run("access", d.id, "set", ACCESS + ",ssh,sync")

    def follows(want, what):
        def check():
            now = host.enabled()
            assert now == set(want), sorted(now)
            return True
        eventually(check, what, 12)
    caps = a.features(host)
    assert "server-addons-v1" in caps and not caps & {"remote-files-v1", "agent-chat-v1"}, caps
    b.features(host)
    a.refused("roots", host.id, peer=host)
    a.run("modules", "enable", "files", "monitor")
    everything = {"files", "files.host", "files.receive", "monitor", "monitor.host"}
    follows(everything, "Files and Monitoring reach the server")
    a.run("pull", host.id, "shared", "hello.txt", str(a.dir / "got"), peer=host)
    eventually(lambda: a.run("monitor-peer", host.id, peer=host), "its program arrives", 20)
    b.run("modules", "enable", "files", "agents")
    follows(everything | {"agents", "agents.host"}, "Agents of the second device")
    eventually(lambda: "agent-chat-v1" in b.features(host), "the sign-in service is offered")
    a.run("modules", "disable", "files", "monitor")
    follows({"files", "files.host", "files.receive", "agents", "agents.host"}, "readings leave, files stay for the other device")
    host.stop()
    b.run("modules", "disable", "files", "agents")
    eventually(lambda: b.run("server-addons")["servers"][0].get("problem") == "offline", "the change waits", 40)
    host.start()
    b.features(host)  # what the app does when it refreshes Home
    follows(set(), "the waiting removal arrives")
    b.refused("roots", host.id, peer=host)
    assert host.run("monitor-access", b.id)["allowed"] is False
    # The owner's own choice on the server is left alone.
    a.run("server-addons", host.id, "on", "terminal", peer=host)
    a.run("modules", "enable", "terminal")
    a.run("modules", "disable", "terminal")
    time.sleep(3)
    follows({"terminal"}, "a service the owner added stays")
    a.run("server-addons", host.id, "off", "terminal", peer=host)
    host.run("access", b.id, "set", ACCESS)
    b.refused("server-addons", host.id, "on", "terminal", peer=host)
    b.run("modules", "enable", "sync")
    eventually(lambda: b.run("server-addons")["servers"][0].get("problem") == "denied", "a device without Terminal access changes nothing", 12)
    assert host.enabled() == set()
    a.run("modules", "enable", "files")
    follows({"files", "files.host", "files.receive"}, "files again")
    host.run("revoke", a.id)
    follows(set(), "a removed device leaves nothing behind")
    # An existing full installation that becomes a server, or is one already, keeps its services.
    old = make("old-server")
    connect(old, b)
    old.run("server", "setup", "--no-start")
    assert "vaults" in old.enabled()
    return "bare at first; services follow the devices' add-ons both ways, wait while it is offline and stop at the owner's own choices"


def packages(make, args):
    if not args.package:
        return "skipped (no --package)"
    a, b = make("source", bare=True), make("target", bare=True)
    connect(a, b)
    a.run("packages", "install", str(args.package))
    offered = b.run("packages-offered", a.id, peer=a)["packages"]
    ident = (offered[0] if isinstance(offered, list) else next(iter(offered.values())))["id"]
    got = b.run("packages-pull", a.id, ident, peer=a)["packages"]
    assert ident in got, got
    damaged = b.dir / f"{ident}.coveypack"
    data = bytearray(args.package.read_bytes())
    data[len(data) // 2] ^= 1
    damaged.write_bytes(data)
    b.refused("packages", "install", str(damaged))
    assert b.run("packages", "list")["packages"][ident] == got[ident]
    out = b.dir / "out"
    out.mkdir()
    b.run("packages", "export", ident, str(out))
    b.run("packages", "remove", ident)
    assert not b.run("packages", "list")["packages"]
    b.run("packages", "install", str(next(out.iterdir())))
    return f"{ident} went from file to device to device to file; a damaged one was refused"


def sync_engine(make, args):
    """A core with no engine beside it finds the one from an installed package, and loses it again."""
    if not args.sync_package:
        return "skipped (no --sync-package)"
    a = make("engine")
    alone = a.dir / "bin" / "covey-core"
    alone.parent.mkdir()
    shutil.copy2(args.new, alone)
    a.core = alone
    assert not a.run("syncthing", "status")["installed"]
    installed = a.run("packages", "install", str(args.sync_package))["packages"]
    status = a.run("syncthing", "status")
    assert status["installed"] and status["version"], status
    a.run("packages", "remove", next(iter(installed)))
    assert not a.run("syncthing", "status")["installed"]
    return f"engine {status['version']} came from the package"


def child_pids(d):
    # Each thread lists only the processes it started itself.
    return [pid for f in Path(f"/proc/{d.agent.pid}/task").glob("*/children") for pid in f.read_text().split()]


def children(d, program=None):
    """The agent's separate programs: {add-on: pid}."""
    out = {}
    for pid in child_pids(d):
        try:
            line = Path(f"/proc/{pid}/cmdline").read_text().split("\0")
        except FileNotFoundError:
            continue
        if "agent-program" in line:
            out[line[line.index("agent-program") + 1]] = int(pid)
    return out if program is None else out.get(program)


def shell(d, peer, command):
    return json.dumps(d.run("agent-ssh-run", "-", data=json.dumps({"peer_id": peer.id, "command": command}), peer=peer))


def programs(make, args):
    """Separate programs: downloaded with the add-on, started for a request, restarted, stopped, deleted."""
    if not args.source:
        return "skipped (no --slim)"
    a, b = make("client", bare=True), make("host", bare=True)
    assert "not installed" in a.refused("vault", "list")
    a.run("packages", "source", "any-server", "off")
    a.refused("install", "vaults")
    assert a.enabled() == set(), "an add-on that could not be downloaded is off"
    a.run("packages", "source", "any-server", "on", args.source)
    a.run("install", "vaults", "terminal", "agents")
    a.run("vault", "list")
    b.run("install", "files.host", "terminal", "sync", "Device actions", "desktop", "agents.host")
    connect(a, b)
    assert not children(b).keys() - {"agents"}, children(b)
    b.run("access", a.id, "set", ACCESS + ",ssh,sync")
    caps = a.features(b)
    assert {"remote-files-v1", "agent-ssh-v1", "agent-chat-v1", "device-ring-v1"} <= caps, caps
    out = shell(a, b, "echo $HOME")
    assert str(b.dir / "home") in out, out
    pid = children(b, "terminal")
    assert pid, children(b)
    os.kill(pid, 9)
    eventually(lambda: str(b.dir) in shell(a, b, "echo $HOME"), "a killed program starts again")
    assert children(b, "terminal") not in (None, pid)
    eventually(lambda: a.run("chat", "get", f"/peer/{b.id}/v1/chat") is not None, "chats of the other device", 15)
    agents = children(b, "agents")
    os.kill(agents, 9)
    eventually(lambda: children(b, "agents") not in (None, agents), "chats run again after a crash", 10)
    a.run("pull", b.id, "shared", "hello.txt", str(a.dir / "nothing"), peer=b) if "files" in a.enabled() else a.refused("roots", b.id, peer=b)
    b.run("remove", "terminal")
    a.refused("agent-ssh-run", "-", data=json.dumps({"peer_id": b.id, "command": "true"}), peer=b)
    assert "agent-ssh-v1" not in a.features(b)
    left = {i.split("-", 2)[2] for i in b.run("packages", "list")["packages"]}
    assert "terminal" not in left and {"files", "sync", "syncthing", "actions", "agents"} <= left, left
    eventually(lambda: children(b, "terminal") is None, "a removed program ends", 90)
    b.run("install", "terminal")
    assert str(b.dir) in shell(a, b, "echo $HOME"), "back without a restart"
    kids = children(b)
    b.stop()
    time.sleep(.5)
    assert not [p for p in kids.values() if Path(f"/proc/{p}").exists()], "programs end with the agent"
    return "download, on-demand start, restart after a crash, removal and return"


def idle(make, _):
    """CPU time, memory and children of a bare and a full agent over the same 20 s."""
    out = []
    devices = [make("idle-bare", bare=True).start(), make("idle-full").start()]
    time.sleep(8)

    def cpu(d):
        total = 0
        for pid in [d.agent.pid, *child_pids(d)]:
            f = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()
            total += int(f[11]) + int(f[12])
        return total / os.sysconf("SC_CLK_TCK")

    def memory(pid):
        status = Path(f"/proc/{pid}/status").read_text()
        return next(int(line.split()[1]) for line in status.splitlines() if line.startswith("VmRSS"))
    before = [cpu(d) for d in devices]
    time.sleep(20)
    for d, start in zip(devices, before):
        kids = child_pids(d)
        rss = sum(memory(pid) for pid in [d.agent.pid, *kids])
        used = cpu(d) - start
        assert used < 1, f"{d.name} used {used:.2f} s of CPU while idle"
        out.append(f"{d.name}: {used:.2f} s CPU in 20 s, {rss // 1024} MiB, {len(kids)} child processes")
    return "; ".join(out)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("new", type=Path, help="covey-core of this tree")
    p.add_argument("old", type=Path, help="covey-core of the previous release")
    p.add_argument("--package", type=Path, help="a .coveypack signed with the key NEW trusts")
    p.add_argument("--sync-package", type=Path, help="the same for this computer's folder sync engine")
    p.add_argument("--slim", type=Path, help="NEW is the bare Covey; its packages are in this folder")
    p.add_argument("--only", nargs="*", default=[])
    args = p.parse_args()
    for name in ("new", "old", "package", "sync_package", "slim"):
        if getattr(args, name):
            setattr(args, name, getattr(args, name).resolve(strict=True))
    cases = [bare_bare, bare_full, share_only, monitoring, upgrade, recovery, server, packages, sync_engine, programs, idle]
    cases = [c for c in cases if not args.only or c.__name__ in args.only]
    failed = 0
    args.source, web = None, None
    if args.slim:
        web = subprocess.Popen([sys.executable, str(Path(__file__).with_name("serve_addons.py")), "--port", "0", str(args.slim)],
                               stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True)
        args.source = web.stdout.readline().split()[-1]
    with tempfile.TemporaryDirectory(prefix="covey-addons-") as tmp:
        stubs = Path(tmp) / "stubs"
        stubs.mkdir()
        for tool in BLOCKED:
            (stubs / tool).write_text("#!/bin/sh\nexit 1\n")
            (stubs / tool).chmod(0o755)

        def work(case):
            made = []
            folder = Path(tmp) / case.__name__
            folder.mkdir()

            def make(name, core=None, bare=None):
                d = Device(folder, stubs, name, core or args.new, bare, args.source if core is None else None)
                made.append(d)
                return d
            try:
                return "PASS", case(make, args)
            except Exception as e:  # report every case, then fail
                logs = "\n".join(f"  [{d.name}] {(d.dir / 'agent.err').read_text()[-500:]}"
                                 for d in made if (d.dir / "agent.err").exists())
                return "FAIL", f"{type(e).__name__}: {e} (line {e.__traceback__.tb_next.tb_lineno})\n{logs}"
            finally:
                for d in made:
                    d.stop()
        with concurrent.futures.ThreadPoolExecutor(4) as pool:
            for case, (result, note) in zip(cases, pool.map(work, cases)):
                failed += result == "FAIL"
                print(f"{result} {case.__name__}: {note}", flush=True)
    if web:
        web.terminate()
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
