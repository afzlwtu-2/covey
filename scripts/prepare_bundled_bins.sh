#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p artifacts/linux app/assets/bin

host_arch=$(uname -m)
case "$host_arch" in
  x86_64|amd64) linux_key=linux-x86_64 ;;
  aarch64|arm64) linux_key=linux-arm64 ;;
  *) linux_key="linux-$host_arch" ;;
esac

# Build stripped Linux binaries for bundling inside Flutter apps (SSH bootstrap target upload).
release_version="$(sed -n 's/^version: \([0-9.]*\)+.*/\1/p' app/pubspec.yaml)"
publisher=$(bash scripts/addon_key.sh public)
go build -trimpath -ldflags="-s -w -X covey/protocol.AppVersion=$release_version -X covey/internal/addonpack.Publisher=$publisher" -o artifacts/linux/covey-core ./cmd/covey-core
# The Intel GPU helper the bundle installs beside covey-core (granted CAP_PERFMON by gpu-access on).
go build -trimpath -ldflags="-s -w" -o artifacts/linux/covey-gpu-pmu ./cmd/covey-gpu-pmu

rm -f app/assets/bin/*.gz "app/assets/bin/${linux_key}-"*.gzbin app/assets/bin/*bridge*.gzbin app/assets/bin/android-aarch64-*.gzbin
if [[ "${COVEY_SLIM:-0}" == 1 ]]; then
  echo "slim build: Linux setup files and sync engines ship as packages (scripts/build_addons.sh)"
  rm -f app/assets/bin/*.gzbin app/android/app/src/main/jniLibs/*/libcovey_sync.so
  exit 0
fi
gzip -9 -n -c artifacts/linux/covey-core > "app/assets/bin/${linux_key}-covey-core.gzbin"
if [[ -x artifacts/linux/covey-sync ]]; then
  gzip -9 -n -c artifacts/linux/covey-sync > "app/assets/bin/${linux_key}-covey-sync.gzbin"
fi

# The SSH installer reuses the Android arm64 executables from these same assets during debug hot-swap.
if [[ "${COVEY_SKIP_ANDROID_ASSETS:-0}" != "1" && -f artifacts/android-arm64/libcovey_core.so ]]; then
  gzip -9 -n -c artifacts/android-arm64/libcovey_core.so > app/assets/bin/android-arm64-libcovey_core.gzbin
fi

ls -lh app/assets/bin/*.gzbin
