#!/usr/bin/env bash
# Local development: the Go server on :8200 (data in repo/data) and Vite on
# :5173 with hot reload, proxying /api to the server.
set -euo pipefail
source "$(dirname "$0")/lib.sh"

cd "$REPO/server"
go run ./cmd/bookserver -addr 127.0.0.1:8200 -data "$REPO/data" -ui-dir - -debug &
SERVER=$!
trap 'kill $SERVER 2>/dev/null' EXIT
cd "$REPO/web"
npx vite
