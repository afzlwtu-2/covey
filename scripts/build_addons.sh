#!/usr/bin/env bash
# Signs the payloads a slim app leaves out as offline packages in artifacts/addons, from the
# binaries already in artifacts/. The seed comes from COVEY_ADDON_SEED (tests) or the Agent Hub.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
version=$(sed -n 's/^version: \([0-9.]*\)+.*/\1/p' app/pubspec.yaml)
out=${COVEY_ADDONS_DIR:-$root/artifacts/addons}
args=()
add() { [[ ! -f "$2" ]] || args+=("$1=$root/$2"); }
add linux-x86_64-core artifacts/linux/covey-core
add linux-x86_64-sync artifacts/linux/covey-sync
add linux-aarch64-core artifacts/linux-arm64/covey-core
add linux-aarch64-sync artifacts/linux-arm64/covey-sync
add android-aarch64-sync artifacts/android-arm64/libcovey_sync.so
add android-x86_64-sync artifacts/android-amd64/libcovey_sync.so
(( ${#args[@]} )) || { echo "no built payloads in artifacts/" >&2; exit 1; }
mkdir -p "$out"
rm -f "$out"/*.coveypack
go build -o "$out/.covey-pack" ./cmd/covey-pack
trap 'rm -f "$out/.covey-pack"' EXIT
cd "$out"
if [[ -n "${COVEY_ADDON_SEED:-}" ]]; then
  public=$(./.covey-pack "$version" "${args[@]}")
else
  public=$(covey secret env covey-addon-publisher -- ./.covey-pack "$version" "${args[@]}")
fi
trusted=$(bash "$root/scripts/addon_key.sh" public)
[[ "$public" == "$trusted" ]] || { echo "signed with a key this build does not trust" >&2; exit 1; }
xxhsum -H1 ./*.coveypack
