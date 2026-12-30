#!/usr/bin/env bash
# The publisher key that signs Covey's offline packages.
#
# Usage: scripts/addon_key.sh create | public
#   create  generate the private seed once, store it only in the encrypted Agent Hub
#           (covey-addon-publisher) and write the public key to scripts/addon_publisher.pub (commit it)
#   public  print the public key builds must trust (empty while there is none)
# COVEY_ADDON_PUBLIC_KEY overrides the public key for test builds.
# Losing the seed means a new key: apps built before it refuse packages signed with it.
set -euo pipefail
cd "$(dirname "$0")/.."
name=covey-addon-publisher
file=scripts/addon_publisher.pub

case "${1:-}" in
  public)
    key=${COVEY_ADDON_PUBLIC_KEY:-}
    [[ -n "$key" || ! -f "$file" ]] || key=$(tr -d '[:space:]' < "$file")
    [[ -z "$key" || "$key" =~ ^[0-9a-f]{64}$ ]] || { echo "invalid package publisher public key" >&2; exit 2; }
    printf '%s\n' "$key"
    ;;
  create)
    [[ ! -e "$file" ]] || { echo "$file exists: the key was already created" >&2; exit 1; }
    if covey secret list | grep -q "\"$name\"\|^$name\b"; then
      echo "the Agent Hub already has $name; write its public key to $file instead" >&2
      exit 1
    fi
    # The seed only passes through pipes and this process, never a file or an argument.
    COVEY_ADDON_SEED=$(head -c 32 /dev/urandom | od -An -vtx1 | tr -d ' \n')
    export COVEY_ADDON_SEED
    public=$(go run ./cmd/covey-pack public)
    printf 'COVEY_ADDON_SEED=%s\n' "$COVEY_ADDON_SEED" |
      covey secret put "$name" --kind env --note "Signs Covey offline packages (scripts/addon_key.sh)" >/dev/null
    printf '%s\n' "$public" > "$file"
    echo "created $name; commit $file"
    ;;
  *) echo "usage: $0 create|public" >&2; exit 2 ;;
esac
