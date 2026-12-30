#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
bash scripts/check.sh
bash scripts/build_android_core.sh
bash scripts/build_syncthing.sh
bash scripts/build_tsnet.sh
bash scripts/build_wg.sh
bash scripts/build_core.sh linux-x86_64 all
bash scripts/build_core.sh android-aarch64 programs
cd app
flutter analyze
flutter test
flutter build linux --release
flutter build apk --debug --target-platform android-arm64
if [[ "${COVEY_BUILD_RELEASE:-0}" == "1" ]]; then
  # The debug hot-swap copy of the core must not ship.
  rm -f assets/bin/android-*.gzbin
  flutter build apk --release --target-platform android-arm64
fi
cd ..
cp app/build/app/outputs/flutter-apk/app-debug.apk artifacts/android-arm64/covey-debug.apk
xxhsum -H1 app/build/app/outputs/flutter-apk/app-debug.apk | sed 's|app/build/app/outputs/flutter-apk/app-debug.apk|artifacts/android-arm64/covey-debug.apk|' | xxhsum -H1 --check --strict
python3 scripts/package_artifacts.py
