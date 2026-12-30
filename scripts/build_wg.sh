#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../spikes/wireguard"
target=${COVEY_BUILD_TARGET:-both}
if [[ "$target" != android ]]; then
  mkdir -p ../../artifacts/linux
go build -trimpath -ldflags='-s -w' -o ../../artifacts/linux/covey-wg .
fi
if [[ "$target" == linux ]]; then exit 0; fi
source ../../scripts/android_target.sh
mkdir -p "../../$android_output" "../../$android_jni"

GOOS=android GOARCH="$android_arch" CGO_ENABLED=1 CC="$compiler" go build -trimpath -buildmode=pie -ldflags='-s -w -extldflags=-Wl,-z,max-page-size=16384' -o "../../$android_output/libcovey_wg.so" .
# The APK carries it only for 32-bit ARM, which has no packages.
[[ "$android_arch" != arm ]] || cp "../../$android_output/libcovey_wg.so" "../../$android_jni/libcovey_wg.so"
xxhsum -H1 "../../$android_output/libcovey_wg.so"
