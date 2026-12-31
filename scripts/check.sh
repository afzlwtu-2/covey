#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
python3 scripts/gen_project_map.py --check
python3 scripts/check_network_gateway.py
test -z "$(gofmt -l cmd internal protocol test)"
go vet ./...
go test -race ./...
bash scripts/build_core.sh "linux-$(uname -m)" core
