#!/usr/bin/env bash
# Build the web UI and a single server binary with the UI embedded.
#   scripts/build.sh            -> dist/bookserver-linux-arm64 (for bookhost)
#   GOOS=darwin GOARCH=arm64 scripts/build.sh -> a Mac binary
set -euo pipefail
source "$(dirname "$0")/lib.sh"

GOOS="${GOOS:-linux}"
GOARCH="${GOARCH:-arm64}"
# The commit, also once releases are tagged; the release is server/VERSION.
VERSION="$(git -C "$REPO" describe --always --dirty --exclude='*' 2>/dev/null || echo dev)"

echo "==> web"
cd "$REPO/web"
[ -d node_modules ] || npm ci --no-fund --no-audit
npm run build --silent

echo "==> embed"
UI="$REPO/server/internal/webui/dist"
find "$UI" -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
cp -R "$REPO/web/dist/." "$UI/"
find "$UI" -name '*.map' -delete

echo "==> server ($GOOS/$GOARCH, $VERSION)"
mkdir -p "$REPO/dist"
cd "$REPO/server"
CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" \
  -o "$REPO/dist/bookserver-$GOOS-$GOARCH" ./cmd/bookserver
ls -lh "$REPO/dist/bookserver-$GOOS-$GOARCH"
