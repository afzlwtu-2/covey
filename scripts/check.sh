#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
test -z "$(gofmt -l cmd internal protocol test)"
go vet ./...
go test -race ./...
mkdir -p artifacts/linux
release_version="$(sed -n 's/^version: \([0-9.]*\)+.*/\1/p' app/pubspec.yaml)"
go build -trimpath -ldflags="-X devicebridge/protocol.AppVersion=$release_version" -o artifacts/linux/bridge-agent ./cmd/bridge-agent
go build -trimpath -ldflags="-X devicebridge/protocol.AppVersion=$release_version" -o artifacts/linux/bridge-cli ./cmd/bridge-cli
