#!/usr/bin/env bash
# Build for the Pi and install on bookhost:
#   /opt/bookserver/bin/bookserver   the binary
#   /opt/bookserver/data/            all data and settings (never touched by deploys)
#   /opt/bookserver/backups/         database copy taken before each deploy (last 10 kept)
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

echo "==> back up database, install and restart"
ssh "$HOST" 'bash -s' <<'REMOTE'
set -euo pipefail
id bookserver >/dev/null 2>&1 || useradd --system --home-dir /opt/bookserver/data --shell /usr/sbin/nologin bookserver
mkdir -p /opt/bookserver/bin /opt/bookserver/data
chown bookserver:bookserver /opt/bookserver/data
# Back up the database while the server is stopped (database, WAL and SHM
# together are a consistent copy), then install the new binary.
systemctl stop bookserver 2>/dev/null || true
if [ -f /opt/bookserver/data/bookserver.db ]; then
  old="$(/opt/bookserver/bin/bookserver -version 2>&1 || echo unknown)"  # prints to stderr
  dir="/opt/bookserver/backups/$(date -u +%Y%m%d-%H%M%S)-$old"
  mkdir -p "$dir"
  cp -p /opt/bookserver/data/bookserver.db* "$dir/"
  echo "database backed up to $dir"
  ls -1d /opt/bookserver/backups/*/ | head -n -10 | xargs -r rm -rf
fi
install -m 0755 /opt/bookserver/bookserver.new /opt/bookserver/bin/bookserver
rm -f /opt/bookserver/bookserver.new
systemctl daemon-reload
systemctl enable --quiet bookserver
systemctl start bookserver
for i in $(seq 1 30); do
  if curl -fsS http://127.0.0.1:8200/api/health >/dev/null 2>&1; then break; fi
  sleep 0.5
done
curl -fsS http://127.0.0.1:8200/api/health && echo
systemctl --no-pager --lines=5 status bookserver | head -12
REMOTE
