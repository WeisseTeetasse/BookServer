# Shared by the scripts. Keeps every cache inside the BookServer folder on the
# Mac (see env.sh in the BookServer folder, found by walking up from the repo,
# so it also works from worktrees/<name>); elsewhere it only sets REPO.
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
_d="$REPO"
while [ "$_d" != "/" ]; do
  _d="$(dirname "$_d")"
  if [ -f "$_d/env.sh" ]; then
    # shellcheck disable=SC1090
    source "$_d/env.sh"
    break
  fi
done
unset _d
