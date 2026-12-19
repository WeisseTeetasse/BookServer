#!/usr/bin/env bash
# Checks that live tests (real Hardcover API) are only found with the build
# tag "live": a token in the environment must not be enough. It only lists
# tests, never runs them, and no request could leave: the token is a dummy
# and the proxies point nowhere.
set -euo pipefail
source "$(dirname "$0")/lib.sh"
cd "$REPO/server"

export HARDCOVER_TOKEN=dummy
export HTTP_PROXY=http://127.0.0.1:9 HTTPS_PROXY=http://127.0.0.1:9
export http_proxy="$HTTP_PROXY" https_proxy="$HTTPS_PROXY" GOPROXY=off

fail() { echo "offline check FAILED: $*" >&2; exit 1; }

# "package test" lines, sorted. Only live_test.go files may hold the tag, so
# the tagged listing is the plain one plus the live tests.
list() {
  local out
  out="$(go test "$@" -json -list '^Test' ./...)" || { printf '%s\n' "$out" >&2; return 1; }
  printf '%s\n' "$out" |
    sed -nE 's/.*"Action":"output","Package":"([^"]+)".*"Output":"(Test[^"\\]*)\\n".*/\1 \2/p' | LC_ALL=C sort
}

plain="$(list)" || fail "listing the tests"
tagged="$(list -tags live)" || fail "listing the tests with -tags live"
[ -n "$plain" ] || fail "no tests found at all"

live="$(LC_ALL=C comm -13 <(printf '%s\n' "$plain") <(printf '%s\n' "$tagged"))"
want="bookserver/internal/hardcover TestLive"
grep -qxF "$want" <<<"$live" || fail "'$want' is not found with -tags live, or also without it"

# A test that reads the token belongs behind the tag, whatever its name.
while IFS= read -r f; do
  grep -qx '//go:build live' "$f" || fail "$f reads HARDCOVER_TOKEN but has no '//go:build live' line"
done < <(grep -rl --include='*_test.go' 'HARDCOVER_TOKEN' .)

echo "offline check ok: $(wc -l <<<"$plain" | tr -d ' ') tests in a plain run, none live; only with -tags live:"
sed 's/^/  /' <<<"$live"
