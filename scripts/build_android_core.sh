#!/usr/bin/env bash
# NDK-built app-private Covey for the APK: the bare core with the built-in terminal. Add-ons are
# packages (scripts/build_core.sh, scripts/build_addons.sh). 32-bit ARM has no packages, so its
# core keeps every add-on inside.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/android_target.sh
mkdir -p "$android_jni" "$android_output"
case "$android_arch" in
  arm64) bash scripts/build_core.sh android-aarch64 core ;;
  amd64) bash scripts/build_core.sh android-x86_64 core ;;
  arm)
    release_version="$(sed -n 's/^version: \([0-9.]*\)+.*/\1/p' app/pubspec.yaml)"
    GOOS=android GOARCH=arm CGO_ENABLED=1 CC="$compiler" go build -trimpath -buildmode=pie -ldflags="-s -w -X covey/protocol.AppVersion=$release_version -extldflags=-Wl,-z,max-page-size=16384" -o "$android_output/libcovey_core.so" ./cmd/covey-core
    ;;
esac
cp "$android_output/libcovey_core.so" "$android_jni/libcovey_core.so"
if [[ "$android_arch" != arm ]]; then
  rm -f "$android_jni"/libcovey_{sync,tailnet,wg}.so # packages of their own
  # Debug builds swap the core without a new APK (GoBinaryManager); releases leave this file out.
  mkdir -p app/assets/bin
  rm -f app/assets/bin/*.gzbin
  gzip -9 -n -c "$android_output/libcovey_core.so" > "app/assets/bin/android-$android_arch-libcovey_core.gzbin"
fi
xxhsum -H1 "$android_output/libcovey_core.so"
