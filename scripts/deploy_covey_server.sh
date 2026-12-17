#!/usr/bin/env bash
# Deploys covey-core to a Linux server over SSH and makes it a Server Agent that also relays, in one covey-agent.service (covey-core server setup).
#
# A Server Agent is a full Covey agent without a UI (covey-agent.service): SSH, files, projects and
# agents work on it once it is paired, and its 5-hour warm-ups stay off until the owner turns them on
# per account. This script does not pair it; pair it afterwards (see the end of its output).
# Usage: scripts/deploy_covey_server.sh SSH_TARGET RELAY_NAME [FLEET_ID] [LISTEN]
#   SSH_TARGET  ssh destination, for example ubuntu@dubai
#   RELAY_NAME  relay name the devices know it by (dxb, sin)
#   FLEET_ID    owner device ID (default: this laptop's relay fleet)
#   LISTEN      relay address (default 127.0.0.1:4317, behind Caddy)
#
# covey-core needs cgo (SQLite), so the server builds it from the committed tree with its own Go and gcc:
# only the ~1.3 MB source archive crosses the network. The old binary and units are kept for rollback:
#   ~/.local/bin/covey-core.pre-server-<UTC>, ~/.config/systemd/user/<unit>.pre-covey-core-<UTC>
# covey-agent.service is written once (by `server setup`, or earlier by an install over SSH) and
# restarted on later deploys so it runs the new binary; that ends chats running there.
# Rollback: scripts/deploy_covey_server.sh --rollback SSH_TARGET (also stops and removes an
# agent service that a deploy created, marked by covey-agent.service.created-by-deploy).
set -euo pipefail

cd "$(dirname "$0")/.."

remote() { ssh -o ConnectTimeout=15 "$TARGET" 'bash -s' "$@"; }

if [[ "${1:-}" == "--rollback" ]]; then
  TARGET=${2:?SSH_TARGET}
  remote <<'EOF'
set -euo pipefail
cd ~/.config/systemd/user
# The relay runs inside covey-agent.service since 2026-12-17 (the separate unit is kept as
# covey-relay.service.pre-embedded-<UTC>); older deploys kept covey-relay.service.pre-covey-core-<UTC>.
for unit in covey-relay.service covey-push-gateway.service; do
  last=$(ls -1 "$unit".pre-embedded-* "$unit".pre-covey-core-* 2>/dev/null | awk -F- '{print $NF" "$0}' | sort | tail -1 | cut -d" " -f2- || true)
  [[ -n "$last" ]] && cp -p "$last" "$unit" && echo "restored $unit from $last"
done
if [[ -f covey-agent.service.created-by-deploy ]] || ls covey-relay.service.pre-embedded-* >/dev/null 2>&1; then
  # Stop the agent first: it holds the relay port the restored relay unit needs.
  systemctl --user stop covey-agent.service 2>/dev/null || true
fi
if [[ -f covey-agent.service.created-by-deploy ]]; then
  systemctl --user disable --now covey-agent.service 2>/dev/null || true
  rm -f covey-agent.service covey-agent.service.created-by-deploy
  echo "removed the agent service the deploy created"
else
  prev=$(ls -1 covey-agent.service.pre-covey-core-* 2>/dev/null | awk -F- '{print $NF" "$0}' | sort | tail -1 | cut -d" " -f2- || true)
  [[ -n "$prev" ]] && cp -p "$prev" covey-agent.service && echo "restored covey-agent.service from $prev"
fi
systemctl --user daemon-reload
systemctl --user restart covey-relay.service covey-push-gateway.service
systemctl --user start covey-agent.service 2>/dev/null || true
systemctl --user is-active covey-relay.service covey-push-gateway.service
EOF
  exit 0
fi

TARGET=${1:?SSH_TARGET}
NAME=${2:?RELAY_NAME}
FLEET=${3:-}
LISTEN=${4:-127.0.0.1:4317}
if [[ -z "$FLEET" ]]; then
  FLEET=$(covey relay status | python3 -c 'import json,sys; print(json.load(sys.stdin)["settings"]["fleet"])')
fi
[[ "$FLEET" =~ ^[0-9a-f]{64}$ ]] || { echo "fleet must be a 64-hex device ID" >&2; exit 2; }
[[ "$NAME" =~ ^[A-Za-z0-9._-]{1,32}$ ]] || { echo "relay name: letters, digits, . _ - (max 32)" >&2; exit 2; }
if [[ -n "$(git status --porcelain -- go.mod go.sum cmd internal protocol)" ]]; then
  echo "commit the Go changes first: the server builds HEAD" >&2
  exit 2
fi

echo "== upload source $(git rev-parse --short HEAD) to $TARGET"
git archive --format=tar.gz HEAD -- go.mod go.sum cmd internal protocol |
  ssh -o ConnectTimeout=15 "$TARGET" 'rm -rf ~/.cache/covey-build && mkdir -p ~/.cache/covey-build && tar -xz -C ~/.cache/covey-build'

echo "== build, install and set up"
remote "$NAME" "$FLEET" "$LISTEN" <<'EOF'
set -euo pipefail
NAME=$1 FLEET=$2 LISTEN=$3
export PATH=$PATH:/snap/bin:/usr/local/go/bin
ts=$(date -u +%Y%m%dT%H%M%SZ)
cd ~/.cache/covey-build
CGO_ENABLED=1 go build -trimpath -ldflags "-s -w" -o covey-core.built ./cmd/covey-core
mkdir -p ~/.local/bin
bin=~/.local/bin/covey-core
[[ -f $bin ]] && cp -p "$bin" "$bin.pre-server-$ts"
install -m 755 covey-core.built "$bin.new" && mv "$bin.new" "$bin"
state=~/.local/share/covey
mkdir -p "$state" && chmod 700 "$state"
"$bin" --state "$state" init "$(hostname -s)" >/dev/null
# The Hub reads each seat's limits and runs its chats with the agents' own programs, so a Server
# Agent needs them (user level, no root). Skipped when already there; refresh them with npm.
if command -v npm >/dev/null; then
  npm config set prefix ~/.local >/dev/null
  for pkg in @anthropic-ai/claude-code:claude @openai/codex:codex @qwen-code/qwen-code:qwen; do
    command -v "${pkg##*:}" >/dev/null || npm install -g --allow-scripts="${pkg%%:*}" "${pkg%%:*}" >/dev/null 2>&1 || echo "could not install ${pkg%%:*}" >&2
  done
fi
# An install over SSH looks for the agent here first, so pairing from the app reuses this build.
mkdir -p "$state/bin"
[[ -e "$state/bin/covey-core" ]] || ln -s "$bin" "$state/bin/covey-core"
units=~/.config/systemd/user
had_agent=0
[[ -f $units/covey-agent.service ]] && had_agent=1
"$bin" --state "$state" server setup --relay "$NAME" --fleet "$FLEET" --listen "$LISTEN"
if [[ $had_agent == 0 ]]; then
  touch "$units/covey-agent.service.created-by-deploy"
else
  systemctl --user restart covey-agent.service
fi
echo
sleep 3
systemctl --user is-active covey-agent.service
journalctl --user -u covey-agent.service --since "-30s" --no-pager | grep -i relay | tail -3
EOF

echo "== check this laptop reconnects to $NAME"
for _ in $(seq 1 20); do
  if covey relay status | python3 -c 'import json,sys; d=json.load(sys.stdin); sys.exit(0 if d["agent"]["relays"].get(sys.argv[1])=="connected" else 1)' "$NAME"; then
    echo "$NAME connected"
    echo "Pair the Server Agent: in the app, Devices > Add device > Install over SSH > $TARGET >"
    echo "Ghost mode > Server Agent (leave 'Also relay for my devices' off: it already relays)."
    exit 0
  fi
  sleep 2
done
echo "$NAME not connected after 40 s; roll back with: $0 --rollback $TARGET" >&2
exit 1
