#!/usr/bin/env bash
# Runs BookServer's tests. Run only what your change touches; the whole
# suite is for when it is asked for (see docs/testing.md).
#
#   scripts/test.sh go [packages...]     Go tests, e.g. go ./internal/kobo/...  (default: all)
#   scripts/test.sh race [packages...]   Go tests with the race detector
#   scripts/test.sh run <package> <regexp> [count]
#                                        one Go test (or a few), repeated count times (flakiness)
#   scripts/test.sh web [files...]       web tests (Vitest), e.g. web src/search
#   scripts/test.sh cover                Go coverage per package, plus web coverage
#   scripts/test.sh contract             the API contract test (every endpoint against api/openapi.yaml)
#   scripts/test.sh live                 read-only checks against the real Hardcover API (needs a token)
#   scripts/test.sh all                  everything except live: race + web
set -euo pipefail
source "$(dirname "$0")/lib.sh"

target="${1:-help}"
[ $# -gt 0 ] && shift

go_pkgs() { if [ $# -eq 0 ]; then echo ./...; else printf '%s\n' "$@"; fi; }

case "$target" in
go)
  cd "$REPO/server"
  go test -count=1 $(go_pkgs "$@")
  ;;
race)
  cd "$REPO/server"
  go test -count=1 -race $(go_pkgs "$@")
  ;;
run)
  [ $# -ge 2 ] || { echo "usage: scripts/test.sh run <package> <regexp> [count]" >&2; exit 2; }
  cd "$REPO/server"
  go test -race -count="${3:-1}" -run "$2" "$1"
  ;;
contract)
  cd "$REPO/server"
  go test -count=1 -run 'TestAPIContract|TestEventStream|TestUnknownAndMalformed|TestSpecIsServed' ./internal/api/
  ;;
web)
  cd "$REPO/web"
  [ -d node_modules ] || npm ci
  npx vitest run "$@"
  ;;
cover)
  out="${TMPDIR:-/tmp}/bookserver-cover"
  mkdir -p "$out"
  cd "$REPO/server"
  # A failing test fails the run: coverage of a broken suite means nothing.
  # Both halves still run, so one report is there even if the other failed.
  rc=0
  go test -count=1 -coverprofile="$out/go.out" ./... > "$out/go.log" 2>&1 || rc=1
  grep -v 'no test files' "$out/go.log" || true   # grep finding nothing is fine
  if [ -s "$out/go.out" ]; then
    go tool cover -func="$out/go.out" | tail -1
    echo "HTML report: go tool cover -html=$out/go.out"
  fi
  cd "$REPO/web"
  [ -d node_modules ] || npm ci
  npx vitest run --coverage --coverage.reportsDirectory="$out/web" || rc=1
  [ "$rc" -eq 0 ] || echo "cover: some tests FAILED (see above)" >&2
  exit "$rc"
  ;;
live)
  # Read-only, about ten requests of the daily allowance. The token comes
  # from HARDCOVER_TOKEN or, on the development machine, from the secrets
  # folder next to the repository (never from git).
  if [ -z "${HARDCOVER_TOKEN:-}" ]; then
    f="${BOOKSERVER_SECRETS:-${BS_ROOT:-/nonexistent}/.secrets}/hardcover.token"
    [ -f "$f" ] || { echo "set HARDCOVER_TOKEN (or put the token in $f)" >&2; exit 2; }
    HARDCOVER_TOKEN="$(tr -d '[:space:]' < "$f")"
    export HARDCOVER_TOKEN
  fi
  cd "$REPO/server"
  go test -count=1 -run 'Live' -v ./internal/hardcover/
  ;;
all)
  "$0" race
  "$0" web
  ;;
*)
  sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'
  [ "$target" = help ] || exit 2
  ;;
esac
