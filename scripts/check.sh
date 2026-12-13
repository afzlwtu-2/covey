#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
python3 scripts/gen_project_map.py --check
python3 scripts/check_network_gateway.py
test -z "$(gofmt -l cmd internal protocol test)"
go vet ./...
go test -race ./...
mkdir -p artifacts/linux
release_version="$(sed -n 's/^version: \([0-9.]*\)+.*/\1/p' app/pubspec.yaml)"
go build -trimpath -ldflags="-X covey/protocol.AppVersion=$release_version" -o artifacts/linux/covey-core ./cmd/covey-core
