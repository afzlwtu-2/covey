#!/usr/bin/env python3
"""Exercise Linux systemd session accounting and nftables filtering against a local server."""

import argparse
import http.server
import json
import os
from pathlib import Path
import subprocess
import tempfile
import threading
import time

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("core", type=Path, help="path to a freshly built covey-core")
parser.add_argument("--filter", action="store_true", help="also exercise a temporary nftables rule in the test scope")
args = parser.parse_args()
core = args.core.resolve()
with tempfile.TemporaryDirectory(prefix="covey-process-network-") as state:
    command = [str(core), "--state", state, "network-process"]

    def run(*args, **kw):
        return subprocess.run(command + list(args), text=True, capture_output=True,
                              timeout=20, check=True, **kw)

    def set_policy(mode, deny):
        run("config", "-", input=json.dumps({
            "version": 1, "linux": mode, "android": "off", "proxy": False, "deny": deny,
        }))

    set_policy("observe", [])
    with subprocess.Popen(command + ["run", "--", "/usr/bin/sleep", "3"]) as sleeper:
        for i in range(25):
            sessions = json.loads(run("status").stdout)["sessions"]
            if any(s["Id"].startswith("covey-net-") for s in sessions):
                break
            time.sleep(.1)
        else:
            raise RuntimeError("the process never appeared in a dedicated systemd scope")
        sleeper.wait(timeout=5)
        if sleeper.returncode != 0:
            raise RuntimeError(f"the scoped command exited with {sleeper.returncode}")

    if args.filter:
        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b"ok")
            def log_message(self, *args):
                pass

        with http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
            worker = threading.Thread(target=server.serve_forever, daemon=True)
            worker.start()
            curl = ["/usr/bin/curl", "-fsS", "--noproxy", "*", "--max-time", "2",
                    f"http://127.0.0.1:{server.server_address[1]}"]
            try:
                assert run("run", "--", *curl).stdout == "ok"
                set_policy("filter", ["127.0.0.1/32"])
                filtered = subprocess.run(command + ["run", "--", *curl], text=True,
                                          capture_output=True, timeout=15, check=False)
                if filtered.returncode == 0 or "apply scoped network rules" in filtered.stderr:
                    raise RuntimeError(f"expected nftables to block only the managed curl: {filtered.stderr}")
                assert subprocess.check_output(curl, text=True, timeout=5) == "ok"
            finally:
                server.shutdown()
                worker.join(timeout=2)

print("Process gateway checks passed.")
