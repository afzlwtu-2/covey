#!/usr/bin/env python3
"""Checks a chat's CPU choice with a real Covey in its own folder and user service: cpu_share_e2e.py CORE (Linux with a systemd user manager, a few seconds)."""
import json, os, pathlib, shutil, subprocess, sys, tempfile, time

AGENT = r'''#!/usr/bin/env python3
# A stand-in agent (ACP): its first prompt starts a child, a detached process and a systemd-run job.
import json, os, subprocess, sys
here = os.path.dirname(os.path.abspath(__file__))
def say(o): print(json.dumps({"jsonrpc": "2.0", **o}), flush=True)
def note(name, pid): open(os.path.join(here, name + ".pid"), "w").write(str(pid))
note("agent", os.getpid())
stubborn = os.path.join(here, 'stubborn')
for line in sys.stdin:
    m = json.loads(line)
    how, i = m.get("method"), m.get("id")
    if i is None: continue
    if how == "initialize": say({"id": i, "result": {"protocolVersion": 1, "agentCapabilities": {"loadSession": True}, "authMethods": []}})
    elif how == "session/new": say({"id": i, "result": {"sessionId": "s1"}})
    elif how == "session/prompt":
        if not os.path.exists(os.path.join(here, "child.pid")):
            note("child", subprocess.Popen(["sleep", "300"]).pid)
            note("detached", subprocess.Popen(["sleep", "300"], start_new_session=True, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).pid)
            subprocess.run(["systemd-run", "--user", "--quiet", "--collect", "--unit=" + os.environ["CPU_E2E_UNIT"], "--setenv=COVEY_CHAT_ID=" + os.environ["COVEY_CHAT_ID"], "sleep", "300"])
        say({"id": i, "result": {"stopReason": "end_turn"}})
    else: say({"id": i, "result": {}})
# The input ended: a real agent ends its own children, not what it detached.
try: os.kill(int(open(os.path.join(here, "child.pid")).read()), 15)
except OSError: pass
if os.path.exists(stubborn):
    import time
    time.sleep(300)
'''

core = str(pathlib.Path(sys.argv[1]).resolve())
U = os.getuid()
base = f"/user.slice/user-{U}.slice/user@{U}.service"
tag = f"covey-cpu-e2e-{os.getpid()}"
job = tag + "-job.service"
d = pathlib.Path(tempfile.mkdtemp(prefix="covey-cpu-"))
state, home = d / "state", d / "home"
state.mkdir(mode=0o700); (state / "agentchat").mkdir(mode=0o700); home.mkdir()
agent = d / "agent.py"; agent.write_text(AGENT); agent.chmod(0o755)
(state / "agentchat" / "providers.json").write_text(json.dumps([{"id": "fake", "name": "Fake", "protocol": "acp", "command": [str(agent)], "env": {"CPU_E2E_UNIT": job}}]))

def run(*a): return subprocess.run(a, capture_output=True, text=True)
def ctl(*a): return run("systemctl", "--user", *a).stdout.strip()
def api(*a):
    r = run(core, "--state", str(state), "chat", *a)
    if r.returncode: raise SystemExit(f"chat {a}: {r.stdout}{r.stderr}")
    return json.loads(r.stdout or "null")
def until(what, f, seconds=20):
    end = time.time() + seconds
    while time.time() < end:
        try:
            v = f()
            if v: return v
        except (OSError, ValueError, KeyError, SystemExit): pass
        time.sleep(0.2)
    raise SystemExit("FAILED: " + what)
def pid(name): return int((d / (name + ".pid")).read_text())
def alive(p): return os.path.exists(f"/proc/{p}") and open(f"/proc/{p}/stat").read().rsplit(")", 1)[1].split()[0] != "Z"
def cg(p): return open(f"/proc/{p}/cgroup").read().strip().split("::")[1]
def idle(path): return open(f"/sys/fs/cgroup{path}/cpu.idle").read().strip() == "1"
def ok(text): print("ok  ", text, flush=True)

chat = ""
try:
    r = subprocess.run([core, "--state", str(state), "init", "cpu-e2e"], capture_output=True, text=True, env={**os.environ, "HOME": str(home)})
    if r.returncode: raise SystemExit(r.stdout + r.stderr)
    r = run("systemd-run", "--user", "--quiet", "--collect", "--unit=" + tag, "-p", "Restart=always", "-p", "RestartSec=1", f"--setenv=HOME={home}", f"--setenv=PATH={os.environ['PATH']}",
            core, "agent", "--state", str(state), "--interface", "lo", "--lan-cidr", "127.0.0.1/8", "--port", "18997")
    if r.returncode: raise SystemExit(r.stderr)
    until("Covey starts", lambda: api("get", "/v1/chat") is not None)
    chat = api("post", "/v1/chat/sessions", json.dumps({"provider": "fake", "cwd": str(home), "prompt": "go"}))["id"]
    jp = until("the job starts", lambda: int(ctl("show", job, "-p", "MainPID", "--value")))
    own = f"{base}/coveyspare.slice/covey-chat-{chat}.scope"
    service = f"{base}/app.slice/{tag}.service"
    names = ("agent", "child", "detached")
    assert all(cg(pid(n)) == service for n in names) and not idle(cg(jp))
    ok("Default: everything runs in Covey's own service, the job as usual")
    info = api("post", f"/v1/chat/sessions/{chat}/config", '{"cpu":"least"}')
    assert info["cpu"] == "least", info
    assert all(cg(pid(n)) == own for n in names), [cg(pid(n)) for n in names]
    assert idle(f"{base}/coveyspare.slice") and idle(cg(jp)) and jp == int(ctl("show", job, "-p", "MainPID", "--value"))
    ok("Least: agent, child and detached process moved at once; the systemd-run job has it in its unit")
    api("post", f"/v1/chat/sessions/{chat}/config", '{"cpu":"default"}')
    assert all(cg(pid(n)) == service for n in names) and not idle(cg(jp))
    ok("back to Default at once")
    api("post", f"/v1/chat/sessions/{chat}/config", '{"cpu":"least"}')
    a, c, det = (pid(n) for n in names)
    ctl("restart", tag)
    until("Covey is back", lambda: api("get", "/v1/chat") is not None)
    until("the agent and its child ended", lambda: not alive(a) and not alive(c))
    assert alive(det) and cg(det) == own and alive(jp) and idle(cg(jp))
    ok("Covey restarted: the agent ended, the detached process and the job go on with spare CPU")
    api("post", f"/v1/chat/sessions/{chat}/prompt", '{"text":"again"}')
    until("the new agent joins", lambda: pid("agent") != a and cg(pid("agent")) == own)
    ok("the next message starts an agent that is on spare CPU from the start")
    a = pid("agent")
    (d / "stubborn").touch()  # an agent that goes on after the end of its input
    run("systemctl", "--user", "kill", "--kill-whom=main", "-s", "KILL", tag)
    time.sleep(0.5)
    assert alive(a), "the agent ended by itself, so this tests nothing"
    until("the agent a crash left behind ends", lambda: not alive(a))
    assert alive(det) and alive(jp)
    ok("Covey crashed: the next one ended the agent left behind, and no job")
    print("all passed")
finally:
    ctl("stop", tag, job)
    if chat: ctl("stop", f"covey-chat-{chat}.scope")
    if "-k" in sys.argv: print("kept", d)
    else: shutil.rmtree(d, ignore_errors=True)
