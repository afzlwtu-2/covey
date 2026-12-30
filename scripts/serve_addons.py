#!/usr/bin/env python3
"""Serves the signed packages in artifacts/addons on this computer, for Covey's developer option.

Usage: scripts/serve_addons.py [--port 8740] [--listen 127.0.0.1] [FOLDER]
Then:  covey packages source any-server on http://localhost:8740
Only the package list and package files are served; Covey checks their signatures itself.
"""
import argparse
import http.server
import pathlib
import re

NAME = re.compile(r"/(covey-packages\.list|[a-z0-9_]+-[a-z0-9_]+-[a-z]+\.coveypack)")


class Handler(http.server.SimpleHTTPRequestHandler):
    def send_head(self):
        if not NAME.fullmatch(self.path):
            self.send_error(404)
            return None
        return super().send_head()


def main():
    parser = argparse.ArgumentParser()
    root = pathlib.Path(__file__).resolve().parent.parent
    parser.add_argument("--port", type=int, default=8740)
    parser.add_argument("--listen", default="127.0.0.1")
    parser.add_argument("folder", nargs="?", default=str(root / "artifacts/addons"))
    args = parser.parse_args()
    if not (pathlib.Path(args.folder) / "covey-packages.list").is_file():
        parser.error(f"{args.folder} has no covey-packages.list (scripts/build_addons.sh)")

    def handler(*a):
        return Handler(*a, directory=args.folder)

    with http.server.ThreadingHTTPServer((args.listen, args.port), handler) as server:
        print(f"Covey packages on http://{args.listen}:{server.server_port}", flush=True)
        server.serve_forever()


if __name__ == "__main__":
    main()
