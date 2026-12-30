#!/usr/bin/env bash
# Builds, verifies and installs a signed local Covey release: laptop (with rollback and an
# agent restart that waits until no chat is working) and every phone on ADB. One command, no
# rediscovery: `scripts/release_local.sh all` after the release commit.
#
# Usage: scripts/release_local.sh [build|laptop|phones|phones-idle|all]   (default: all)
#   build   Go cores, notices, signed arm64 APK + Linux bundle, package/version/signer check
#   laptop  install the built bundle in ~/.local/share/covey (rollback kept), grant the GPU
#           helper CAP_PERFMON; when chats are idle restart the agent and tray and reopen
#           an open Covey window on the new build
#   phones  adb install -r on every ADB device that has Covey (root not needed), then check the version
#   phones-idle  wait until active Covey chats are idle, then run phones
# Env: SKIP_CHECK=1 skips scripts/check.sh (only when it already passed on this commit).
#      COVEY_SLIM=1 leaves the Linux setup files and folder sync engines out of the app and puts
#        them in artifacts/addons as signed packages (needs scripts/addon_key.sh create once).
#      PHONES="serial ..." limits the phones; RESTART_NOW=1 restarts the laptop agent at once.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
step=${1:-all}
version=$(sed -n 's/^version: \([0-9.]*\)+.*/\1/p' app/pubspec.yaml)
code=$(sed -n 's/^version: [0-9.]*+\([0-9]*\).*/\1/p' app/pubspec.yaml)
apk="artifacts/android-arm64/covey-$version-arm64-v8a.apk"
bundle="app/build/linux/x64/release/bundle"
state="$HOME/.local/share/covey"
log() { printf '%s %s\n' "$(date -u +%FT%TZ)" "$*"; }

build() {
  [[ -z "$(git status --porcelain --untracked-files=no)" ]] || { echo "commit first: tracked files changed" >&2; exit 1; }
  source scripts/android_target.sh
  export ANDROID_HOME="$sdk_root"
  local build_tools="$sdk_root/build-tools/36.0.0"
  [[ -x "$build_tools/aapt" && -x "$build_tools/apksigner" ]] || {
    echo "Android build tools 36.0.0 not found at $build_tools" >&2
    exit 1
  }
  [[ "${SKIP_CHECK:-0}" == 1 ]] || bash scripts/check.sh
  # Linux binaries the bundle embeds (CMake installs them from artifacts/linux).
  mkdir -p artifacts/linux
  local slim=() publisher
  publisher=$(bash scripts/addon_key.sh public)
  if [[ "${COVEY_SLIM:-0}" == 1 ]]; then
    slim=(--slim)
    [[ -n "$publisher" ]] || { echo "run scripts/addon_key.sh create first: a slim app needs its packages" >&2; exit 1; }
  fi
  go build -trimpath -ldflags="-X covey/protocol.AppVersion=$version -X covey/internal/addonpack.Publisher=$publisher" -o artifacts/linux/covey-core ./cmd/covey-core
  bash scripts/build_android_core.sh
  bash scripts/build_tsnet.sh
  bash scripts/build_wg.sh
  [[ -f app/android/app/src/main/jniLibs/arm64-v8a/libcovey_sync.so ]] ||
    cp artifacts/android-arm64/libcovey_sync.so app/android/app/src/main/jniLibs/arm64-v8a/ # an earlier slim build removed it
  bash scripts/prepare_bundled_bins.sh
  [[ -z "$publisher" ]] || bash scripts/build_addons.sh
  # License notices the verifier requires (as .github/workflows/release.yml writes them).
  local notices=app/android/app/src/main/assets/covey-notices
  mkdir -p "$notices"
  python3 - "$notices" <<'PY'
import sys
from pathlib import Path
sys.path.insert(0, "scripts")
from go_notices import collect
n = Path(sys.argv[1])
(n / "GO-arm64.txt").write_text(collect([Path("artifacts/android-arm64") / f"libcovey_{r}.so" for r in ("core", "sync", "tailnet", "wg")]))
(n / "GO-amd64.txt").write_text(collect([Path("artifacts/linux") / f"covey-{r}" for r in ("core", "sync", "tailnet", "wg")]))
PY
  cp docs/licenses/{syncthing-v2.1.7,shizuku-api-v13.1.5,litert-1.4.2,parakeet-tdt-0.6b-v3}.txt "$notices/"
  # Release APKs bundle fresh jniLibs; the android-*.gzbin duplicates must not ship.
  rm -f app/assets/bin/android-*.gzbin
  # Flutter prepares a release plugin registry without the debug integration-test plugin.
  (cd app && flutter build apk --release --target-platform android-arm64 && flutter build linux --release)
  rm -rf app/android/app/src/main/assets/covey-notices
  rmdir app/android/app/src/main/assets 2>/dev/null || true
  cp app/build/app/outputs/flutter-apk/app-release.apk "$apk"
  local tmp; tmp=$(mktemp -d)
  cp "$apk" "$tmp/covey-android-arm64-v8a.apk"
  python3 scripts/verify_release_apks.py "$tmp" "$version" "$code" "$build_tools" --only arm64-v8a "${slim[@]}"
  rm -rf "$tmp"
  local stamped; stamped=$("$bundle/covey-core" version | python3 -c 'import json,sys; print(json.load(sys.stdin)["software"]["core"])')
  [[ "$stamped" == "$version" ]] || { echo "bundle covey-core is $stamped, not $version" >&2; exit 1; }
  log "built $version+$code: APK $(xxhsum -H1 "$apk" | cut -d' ' -f1), bundle $bundle"
}

laptop() {
  [[ -x "$bundle/covey" && -x "$bundle/covey-core" ]] || { echo "build first" >&2; exit 1; }
  local rb; rb=$(mktemp -d "$state/.release-$version.rollback.XXXXXX")
  # Swap whole directories by rename so the running GUI keeps its open files.
  cp -a "$bundle" "$state/app.new"
  mv "$state/app" "$rb/app"
  mv "$state/app.new" "$state/app"
  cp -a "$state/bin/covey-core" "$rb/covey-core"
  cp "$state/app/covey-core" "$state/bin/covey-core.new"
  mv -f "$state/bin/covey-core.new" "$state/bin/covey-core"
  if [[ -f "$apk" ]]; then
    mkdir -p "$state/releases"
    local apk_sum
    apk_sum=$(xxhsum -H1 "$apk" | awk '{print $1}')
    cp "$apk" "$state/releases/covey-arm64-v8a.apk.new"
    mv -f "$state/releases/covey-arm64-v8a.apk.new" "$state/releases/covey-arm64-v8a.apk"
    printf '{"version":"%s","xxh64":"%s"}\n' "$version" "$apk_sum" > "$state/releases/covey-arm64-v8a.apk.json"
  fi
  log "laptop files installed ($version), rollback $rb"
  # Intel GPU meter: refresh the CAP_PERFMON helper from the new bundle (sudo -n; no prompt).
  log "GPU access: $("$state/bin/covey-core" --state "$state" gpu-access on 2>&1 | tail -1)"
  local restart="$state/.restart-$version.sh"
  cat > "$restart" <<EOF
#!/usr/bin/env bash
# Restarts the agent and tray (and reopens an old open window) for Covey $version once no chat is starting, working or waiting
# and no agent runs background shells, subagents or background chats (counted on their parent): a restart ends them, so it waits for as
# long as they run (never a time limit; a looping chat resumes by itself after the restart).
# While it waits it logs the chats that hold it every 30 minutes; "now" as the argument restarts at once.
set -euo pipefail
state="$state"; cli="\$state/bin/covey-core"; log="\$state/.restart-after-idle.log"
chats() { "\$cli" --state "\$state" chat get /v1/chat 2>/dev/null; }
# A stopped agent answers nothing and runs nothing: it starts at once instead of never.
idle() { systemctl --user is-active --quiet covey-agent.service || return 0; chats | jq -e '(.sessions|type=="array") and all(.sessions[]; .status!="starting" and .status!="working" and .status!="waiting" and ((.live!=true) or ((.background//0)==0)) and ((.children.working//0)+(.children.waiting//0)==0))' >/dev/null; }
busy() { chats | jq -r '[.sessions[]|select(.status=="starting" or .status=="working" or .status=="waiting" or (.live==true and (.background//0)>0) or ((.children.working//0)+(.children.waiting//0)>0))|"\((.title//"untitled")|.[0:40]) (\(.status), \(.background//0) background)"]|join("; ")' 2>/dev/null; }
wait_idle() {
  local next=0
  until idle; do
    if (( SECONDS >= next )); then
      printf '%s Covey $version restart waiting for: %s\n' "\$(date -u +%FT%TZ)" "\$(busy)" >> "\$log"
      next=\$(( SECONDS + 1800 ))
    fi
    sleep 15
  done
}
if [[ "\${1:-}" != now ]]; then
  wait_idle; sleep 20; wait_idle
fi
systemctl --user restart covey-agent.service
systemctl --user is-active --quiet 'app-covey\x2dtray@autostart.service' && systemctl --user restart 'app-covey\x2dtray@autostart.service' || true
# An open window still runs the build it started with (its binary now sits in a rollback
# folder): close it and open the installed one, so the owner sees the release. No window
# open means none is opened. The new window gets its own unit so it outlives this job.
old=()
for p in \$(pgrep -x covey); do
  exe=\$(readlink "/proc/\$p/exe" 2>/dev/null) || continue
  [[ "\$exe" == "\$state"/* && "\$exe" != "\$state/app/covey" ]] && old+=("\$p")
done
if (( \${#old[@]} )); then
  # Ask the running Covey window to show its pausable restart countdown first so the owner
  # can save work or pause/defer the restart. Fall back to direct relaunch only for older
  # builds that do not acknowledge restart-pending.json.
  sig="\$state/restart-pending.json"
  now_ms=\$(date +%s%3N)
  printf '{"version":"%s","reason":"Covey %s is installed and ready.","executable":"%s","seconds":15,"state":"pending","created_ms":%s}\n' \
    "$version" "$version" "\$state/app/covey" "\$now_ms" > "\$sig.tmp" && mv -f "\$sig.tmp" "\$sig"
  ack=0
  for _ in \$(seq 12); do
    st=\$(jq -r '.state // ""' "\$sig" 2>/dev/null || true)
    if [[ "\$st" == "acknowledged" || "\$st" == "paused" || "\$st" == "cancelled" ]] || ! kill -0 "\${old[@]}" 2>/dev/null; then
      ack=1
      break
    fi
    sleep 0.5
  done
  if (( ack )); then
    while kill -0 "\${old[@]}" 2>/dev/null; do
      st=\$(jq -r '.state // ""' "\$sig" 2>/dev/null || true)
      if [[ "\$st" == "cancelled" ]]; then
        rm -f "\$sig"
        printf '%s Covey $version window restart deferred by user\n' "\$(date -u +%FT%TZ)" >> "\$log"
        exit 0
      fi
      [[ -f "\$sig" ]] || break
      sleep 1
    done
  else
    rm -f "\$sig"
    kill -TERM "\${old[@]}" 2>/dev/null || true
    for _ in \$(seq 20); do kill -0 "\${old[@]}" 2>/dev/null || break; sleep 0.5; done
    kill -KILL "\${old[@]}" 2>/dev/null || true
    systemd-run --user --quiet --collect --slice app.slice --unit "app-covey-release-\$(date +%s)" "\$state/app/covey" || true
  fi
fi
printf '%s restarted Covey $version%s\n' "\$(date -u +%FT%TZ)" "\${old:+ and reopened its window}" >> "\$log"
EOF
  chmod 700 "$restart"
  if [[ "${RESTART_NOW:-0}" == 1 ]]; then
    "$restart" now
  else
    # One pending restart only: an older release's job would restart the agent again.
    systemctl --user list-units --plain --no-legend 'covey-restart-*.service' |
      awk '{print $1}' | xargs -r systemctl --user stop 2>/dev/null || true
    systemd-run --user --unit "covey-restart-${version//./}" --collect "$restart" >/dev/null
    log "agent restart queued as covey-restart-${version//./} (waits for idle chats; log $state/.restart-after-idle.log)"
  fi
}

phones() {
  [[ -f "$apk" ]] || { echo "build first: $apk missing" >&2; exit 1; }
  # Phones change Wi-Fi addresses with the network: ask Covey where each paired phone is now
  # (it wakes them and runs adb connect), as well as the phones ADB already knows.
  local serials=${PHONES:-}
  if [[ -z "$serials" ]]; then
    local found
    found=$(timeout 300 python3 scripts/find_phones_adb.py "$state/bin/covey-core" "$state" 2> >(while read -r l; do log "not reachable for ADB: $l" >&2; done) || true)
    serials=$( { adb devices | awk 'NR>1 && $2=="device" {print $1}'; echo "$found"; } | awk 'NF' | sort -u)
  fi
  [[ -n "$serials" ]] || { log "no phone reachable over ADB (Covey could not find any on this network); install later with: PHONES=serial $0 phones"; return; }
  for s in $serials; do
    [[ "$(adb -s "$s" shell getprop ro.product.cpu.abi | tr -d '\r')" == arm64-v8a ]] || { log "$s: not arm64, skipped"; continue; }
    # A TV or test device may be on ADB too: only update devices that already have Covey,
    # unless PHONES names the device.
    if [[ -z "${PHONES:-}" ]] && ! adb -s "$s" shell pm path com.termux </dev/null | grep -q '^package:'; then
      log "$s: $(adb -s "$s" shell getprop ro.product.model </dev/null | tr -d '\r') has no Covey, skipped"
      continue
    fi
    log "$s: installing $apk"
    local focus
    focus=$(adb -s "$s" shell dumpsys window | sed -n '/mCurrentFocus=/p')
    adb -s "$s" install -r "$apk"
    local got; got=$(adb -s "$s" shell dumpsys package com.termux | sed -n 's/.*versionName=\([^ ]*\).*/\1/p' | head -1 | tr -d '\r')
    [[ "$got" == "$version" ]] && log "$s: Covey $got installed" || { log "$s: version is $got, expected $version"; exit 1; }
    # Launcher aliases change with the icon theme: ask Android for the enabled one. Never use
    # monkey here: it turns the owner's rotation lock off.
    local act; act=$(adb -s "$s" shell cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER com.termux | tail -1 | tr -d '\r')
    if [[ "$focus" == *com.termux/* && "$act" == com.termux/* ]]; then
      adb -s "$s" shell am start -n "$act" >/dev/null 2>&1 || true
    fi
  done
}

chats_idle() {
  "$state/bin/covey-core" --state "$state" chat get /v1/chat 2>/dev/null |
    jq -e '(.sessions | type == "array") and all(.sessions[]; .status != "starting" and .status != "working" and .status != "waiting" and ((.live != true) or ((.background // 0) == 0)) and ((.children.working // 0) + (.children.waiting // 0) == 0))' >/dev/null
}

phones_idle() {
  log "waiting for active Covey chats before installing on ADB"
  until chats_idle; do sleep 15; done
  sleep 15
  until chats_idle; do sleep 15; done
  phones
}

case "$step" in
  build) build ;;
  laptop) laptop ;;
  phones) phones ;;
  phones-idle) phones_idle ;;
  all) build; laptop; phones ;;
  *) echo "usage: $0 [build|laptop|phones|phones-idle|all]" >&2; exit 2 ;;
esac
