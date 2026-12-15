#!/usr/bin/env bash
# Regenerate code from the contracts: Go API types/handlers and TS client
# types from api/openapi.yaml, Go queries from server/internal/store/queries.
set -euo pipefail
source "$(dirname "$0")/lib.sh"

cd "$REPO/server/internal/api"
go tool -modfile=../../tools/go.mod oapi-codegen -config oapi.yaml ../../../api/openapi.yaml
cd "$REPO/server"
go tool -modfile=tools/go.mod sqlc generate
cd "$REPO/web"
npx openapi-typescript ../api/openapi.yaml -o src/api/schema.d.ts
echo "generated"
