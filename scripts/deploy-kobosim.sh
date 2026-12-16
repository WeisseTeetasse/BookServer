#!/usr/bin/env bash
# Build the pretend Kobo (kobosim) for the Pi, install it on bookhost and
# (re)start it in the tmux session "kobosim". Watch it with:
#   ssh -t root@bookhost tmux attach -t kobosim      (detach: Ctrl-b d)
# Drive it from a shell on bookhost:
#   /opt/bookserver/bin/kobosim cmd sync
# Usage: scripts/deploy-kobosim.sh [host]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
HOST="${1:-${BOOKSERVER_DEPLOY_HOST:-root@bookhost}}"
VERSION="$(git -C "$REPO" describe --always --dirty --tags 2>/dev/null || echo dev)"

echo "==> kobosim (linux/arm64, $VERSION)"
mkdir -p "$REPO/dist"
cd "$REPO/server"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" -o "$REPO/dist/kobosim-linux-arm64" ./cmd/kobosim

echo "==> upload to $HOST"
scp -q "$REPO/dist/kobosim-linux-arm64" "$HOST:/opt/bookserver/kobosim.new"
ssh "$HOST" 'bash -s' <<'REMOTE'
set -euo pipefail
command -v tmux >/dev/null || { echo "tmux is missing on this host"; exit 1; }
mkdir -p /opt/bookserver/bin /opt/bookserver/kobosim
install -m 0755 /opt/bookserver/kobosim.new /opt/bookserver/bin/kobosim
rm -f /opt/bookserver/kobosim.new
tmux kill-session -t kobosim 2>/dev/null || true
tmux new-session -d -s kobosim -x 150 -y 45 \
  '/opt/bookserver/bin/kobosim -data /opt/bookserver/kobosim; echo "kobosim stopped. Press Enter to close."; read'
sleep 1
tmux has-session -t kobosim && echo "kobosim running in tmux session \"kobosim\""
/opt/bookserver/bin/kobosim cmd status
REMOTE
