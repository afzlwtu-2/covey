#!/usr/bin/env bash
# Signs everything a slim Covey downloads on demand as packages in artifacts/addons, with the
# signed list a download server needs: each add-on's program, the sync, Tailscale, WireGuard and
# GPU helpers, the bare Covey for other computers and the desktop app. Uses the binaries already
# in artifacts/ (scripts/build_core.sh, build_syncthing.sh, build_tsnet.sh, build_wg.sh) and the
# app bundle made by `flutter build linux --release`.
#
# Usage: scripts/build_addons.sh [TARGET…]   (default: every target with built programs)
# The seed comes from COVEY_ADDON_SEED (tests) or the encrypted Agent Hub (asks for its PIN).
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
version=$(sed -n 's/^version: \([0-9.]*\)+.*/\1/p' app/pubspec.yaml)
out=${COVEY_ADDONS_DIR:-$root/artifacts/addons}
targets=("$@")
(( ${#targets[@]} )) || targets=(linux-x86_64 linux-aarch64 android-aarch64 android-x86_64)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
args=()
add() { [[ ! -e "$2" ]] || args+=("$1=$(realpath "$2")"); }
for target in "${targets[@]}"; do
  prefix=covey- suffix=
  case "$target" in
    linux-x86_64) dir=artifacts/linux ;;
    linux-aarch64) dir=artifacts/linux-arm64 ;;
    android-aarch64) dir=artifacts/android-arm64 prefix=libcovey_ suffix=.so ;;
    android-x86_64) dir=artifacts/android-amd64 prefix=libcovey_ suffix=.so ;;
    *) echo "unknown target $target" >&2; exit 2 ;;
  esac
  for program in "$dir"/programs/*; do
    [[ ! -f "$program" ]] || add "$target-$(basename "$program")" "$program"
  done
  add "$target-syncthing" "$dir/${prefix}sync$suffix"
  add "$target-tailnet" "$dir/${prefix}tailnet$suffix"
  add "$target-wireguard" "$dir/${prefix}wg$suffix"
  case "$target" in # what SSH setup puts on a computer or in Termux
    linux-*) add "$target-core" "$dir/covey-core" ;;
    android-aarch64) add "$target-core" "$dir/libcovey_core.so" ;;
  esac
  [[ "$target" != linux-x86_64 ]] || add "$target-gpu" "$dir/covey-gpu-pmu"
done
bundle=app/build/linux/x64/release/bundle
if [[ " ${targets[*]} " == *" linux-x86_64 "* && -x "$bundle/covey" ]]; then
  # The app alone: Covey and its helpers are already there or are packages of their own.
  mkdir "$tmp/gui"
  cp -a "$bundle/." "$tmp/gui/"
  rm -f "$tmp/gui"/covey-*
  add linux-x86_64-gui "$tmp/gui"
fi
(( ${#args[@]} )) || { echo "no built programs in artifacts/ (scripts/build_core.sh)" >&2; exit 1; }
mkdir -p "$out"
rm -f "$out"/*.coveypack "$out/covey-packages.list"
go build -o "$tmp/covey-pack" ./cmd/covey-pack
cd "$out"
if [[ -n "${COVEY_ADDON_SEED:-}" ]]; then
  public=$("$tmp/covey-pack" "$version" "${args[@]}")
else
  public=$(covey secret env covey-addon-publisher -- "$tmp/covey-pack" "$version" "${args[@]}")
fi
trusted=$(bash "$root/scripts/addon_key.sh" public)
[[ "$public" == "$trusted" ]] || { echo "signed with a key this build does not trust" >&2; exit 1; }
xxhsum -H1 ./*.coveypack
