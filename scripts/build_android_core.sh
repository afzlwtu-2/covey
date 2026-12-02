#!/usr/bin/env bash
# NDK-built app-private executable. No gomobile dependency, Termux or root needed
# by the installed app. APK execution still requires separate device acceptance.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/android_target.sh
mkdir -p "$android_jni" "$android_output"
release_version="$(sed -n 's/^version: \([0-9.]*\)+.*/\1/p' app/pubspec.yaml)"
GOOS=android GOARCH="$android_arch" CGO_ENABLED=1 CC="$compiler" go build -trimpath -buildmode=pie -ldflags="-s -w -X covey/protocol.AppVersion=$release_version -extldflags=-Wl,-z,max-page-size=16384" -o "$android_output/libcovey_core.so" ./cmd/covey-core
"$compiler" -shared -fPIC -O2 -Wl,-s -Wl,-z,max-page-size=16384 -ldl internal/bootstrap/termux_adapt/covey_termux_adapt.c -o "$android_output/libcovey_termux_adapt.so"
cp "$android_output/libcovey_core.so" "$android_jni/libcovey_core.so"
cp "$android_output/libcovey_termux_adapt.so" "$android_jni/libcovey_termux_adapt.so"
mkdir -p app/assets/bin
gzip -9 -n -c "$android_output/libcovey_core.so" > "app/assets/bin/android-$android_arch-libcovey_core.gzbin"
xxhsum -H1 "$android_output/libcovey_core.so"
