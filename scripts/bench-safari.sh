#!/usr/bin/env bash
# Times the Library in real Safari (Authors <-> Books, scrolling Books) for
# one or more commits, with a production build of each and a made-up library.
# No server, no network. See "Safari benchmark" in docs/testing.md.
#
#   scripts/bench-safari.sh [options] <commit>...     e.g. d25f9e4 main
#   scripts/bench-safari.sh --engine webkit main      try it without a window
#
# Options go to web/bench/run.mjs (--runs, --trips, --authors, --json).
set -euo pipefail
source "$(dirname "$0")/lib.sh"

opts=()
refs=()
while [ $# -gt 0 ]; do
  case "$1" in
  --*) opts+=("$1" "${2:?$1 needs a value}"); shift 2 ;;
  *) refs+=("$1"); shift ;;
  esac
done
[ ${#refs[@]} -gt 0 ] || { sed -n '2,10p' "$0" | sed 's/^# \{0,1\}//'; exit 2; }

[ -d "$REPO/web/node_modules" ] || (cd "$REPO/web" && npm ci --no-fund --no-audit)
out="${TMPDIR:-/tmp}/bookserver-bench"
rm -rf "$out"
mkdir -p "$out"

# Each commit is built from its own clean copy. They share this checkout's
# packages, so only the app's own code differs between the builds.
builds=()
for ref in "${refs[@]}"; do
  sha="$(git -C "$REPO" rev-parse --short "$ref^{commit}")"
  echo "==> build $ref ($sha)" >&2
  mkdir -p "$out/$sha"
  git -C "$REPO" archive "$sha" web | tar -x -C "$out/$sha"
  ln -s "$(cd "$REPO/web/node_modules" && pwd -P)" "$out/$sha/web/node_modules"
  (cd "$out/$sha/web" && npx vite build --logLevel warn >&2)
  builds+=("$sha=$out/$sha/web/dist")
done

cd "$REPO/web"
if [ -z "${PLAYWRIGHT_BROWSERS_PATH:-}" ] && [ -n "${BS_ROOT:-}" ]; then
  export PLAYWRIGHT_BROWSERS_PATH="$BS_ROOT/.cache/ms-playwright" # only for --engine webkit
fi
node bench/run.mjs ${opts[@]+"${opts[@]}"} "${builds[@]}"
