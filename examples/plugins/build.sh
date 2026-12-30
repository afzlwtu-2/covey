#!/usr/bin/env bash
# Builds the sample plugins and signs them into a repository folder that any web server can offer.
#
# Usage: examples/plugins/build.sh KEYFILE FOLDER [TARGET…]   (default target: linux-x86_64)
# KEYFILE is created when it does not exist. Keep it: updates must be signed with the same key.
set -euo pipefail
key=$(realpath -m "$1") out=$(realpath -m "$2")
shift 2
cd "$(dirname "$0")/../.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
targets=("${@:-linux-x86_64}")
for target in "${targets[@]}"; do
  case "$target" in
    linux-x86_64) export GOOS=linux GOARCH=amd64 ;;
    linux-aarch64) export GOOS=linux GOARCH=arm64 ;;
    android-aarch64) export GOOS=android GOARCH=arm64 ;;
    *) echo "unknown target $target" >&2; exit 2 ;;
  esac
  for plugin in hello tcplink; do
    CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o "$tmp/bin/$target/$plugin" "./examples/plugins/$plugin"
  done
done
unset GOOS GOARCH
# Only the targets that were built.
python3 - "$tmp" "${targets[@]}" <<'PY'
import json, sys
repo = json.load(open("examples/plugins/repo.json"))
for plugin in repo["plugins"]:
    plugin["files"] = {t: f for t, f in plugin["files"].items() if t in sys.argv[2:]}
json.dump(repo, open(sys.argv[1] + "/repo.json", "w"))
PY
[[ -e "$key" ]] || go run ./cmd/covey-pack key "$key" >/dev/null
go run ./cmd/covey-pack repo "$tmp/repo.json" "$key" "$out"
