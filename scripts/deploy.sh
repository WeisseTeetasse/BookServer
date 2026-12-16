#!/usr/bin/env bash
# Build for the Pi and install on bookhost:
#   /opt/bookserver/bin/bookserver   the binary
#   /opt/bookserver/data/            all data and settings (never touched by deploys)
#   bookserver.service               systemd unit, runs as user "bookserver", port 8200
# Usage: scripts/deploy.sh [host]
#   host defaults to $BOOKSERVER_DEPLOY_HOST (set it in your local env file), else root@bookhost
set -euo pipefail
source "$(dirname "$0")/lib.sh"
HOST="${1:-${BOOKSERVER_DEPLOY_HOST:-root@bookhost}}"

"$REPO/scripts/build.sh"

echo "==> upload to $HOST"
scp -q "$REPO/dist/bookserver-linux-arm64" "$HOST:/opt/bookserver/bookserver.new" 2>/dev/null || {
  ssh "$HOST" 'mkdir -p /opt/bookserver'
  scp -q "$REPO/dist/bookserver-linux-arm64" "$HOST:/opt/bookserver/bookserver.new"
}
scp -q "$REPO/deploy/bookserver.service" "$HOST:/etc/systemd/system/bookserver.service"

echo "==> install and restart"
ssh "$HOST" 'bash -s' <<'REMOTE'
set -euo pipefail
id bookserver >/dev/null 2>&1 || useradd --system --home-dir /opt/bookserver/data --shell /usr/sbin/nologin bookserver
mkdir -p /opt/bookserver/bin /opt/bookserver/data
chown bookserver:bookserver /opt/bookserver/data
install -m 0755 /opt/bookserver/bookserver.new /opt/bookserver/bin/bookserver
rm -f /opt/bookserver/bookserver.new
systemctl daemon-reload
systemctl enable --quiet bookserver
systemctl restart bookserver
for i in $(seq 1 30); do
  if curl -fsS http://127.0.0.1:8200/api/health >/dev/null 2>&1; then break; fi
  sleep 0.5
done
curl -fsS http://127.0.0.1:8200/api/health && echo
systemctl --no-pager --lines=5 status bookserver | head -12
REMOTE
