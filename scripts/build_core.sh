#!/usr/bin/env bash
# Builds the bare Covey and the separate program of every add-on for one target.
#
# Usage: scripts/build_core.sh [linux-x86_64|linux-aarch64|android-aarch64|android-x86_64] [core|programs|all]
#   Linux:   artifacts/linux[-arm64]/covey-core           the slim Covey (no GUI, no add-ons)
#   Android: artifacts/android-ARCH/libcovey_core.so      the same with the built-in terminal
#   both:    <that folder>/programs/ID                    each add-on's program, built with tags slim,ID
set -euo pipefail
cd "$(dirname "$0")/.."
target=${1:-linux-x86_64}
what=${2:-all}
version="$(sed -n 's/^version: \([0-9.]*\)+.*/\1/p' app/pubspec.yaml)"
flags="-s -w -X covey/protocol.AppVersion=$version -X covey/internal/addonpack.Publisher=$(bash scripts/addon_key.sh public)"
programs=(relay tailnet wireguard agents files sync vaults media public share monitor terminal desktop actions tray setup backup developer mcp)
base=slim
args=(-trimpath)
export CGO_ENABLED=1
case "$target" in
  linux-x86_64) out=artifacts/linux core=covey-core; export GOOS=linux GOARCH=amd64 ;;
  linux-aarch64)
    out=artifacts/linux-arm64 core=covey-core
    [[ "$(uname -m)" == aarch64 ]] || CC=${CC:-aarch64-linux-gnu-gcc}
    export GOOS=linux GOARCH=arm64 CC=${CC:-cc}
    command -v "$CC" >/dev/null || { echo "no C compiler for $target ($CC)" >&2; exit 1; }
    ;;
  android-*)
    export COVEY_ANDROID_ARCH=$([[ "$target" == *aarch64 ]] && echo arm64 || echo amd64)
    source scripts/android_target.sh
    out=$android_output core=libcovey_core.so base=slim,terminal
    programs=("${programs[@]/tray}") programs=("${programs[@]/terminal}")
    export GOOS=android GOARCH=$android_arch CC=$compiler
    args+=(-buildmode=pie) flags+=" -extldflags=-Wl,-z,max-page-size=16384"
    ;;
  *) echo "unknown target $target" >&2; exit 2 ;;
esac
mkdir -p "$out/programs"
[[ "$what" == programs ]] || go build "${args[@]}" -tags "$base" -ldflags="$flags" -o "$out/$core" ./cmd/covey-core
[[ "$what" == core ]] ||
  printf '%s\n' "${programs[@]}" | grep . | xargs -P 4 -I{} \
    go build "${args[@]}" -tags "slim,{}" -ldflags="$flags -X covey/internal/selfexe.Program={}" -o "$out/programs/{}" ./cmd/covey-core
