# Shared by the scripts. Keeps every cache inside the BookServer folder on the
# Mac (see ../../env.sh); elsewhere it only sets REPO.
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [ -f "$REPO/../env.sh" ]; then
  # shellcheck disable=SC1091
  source "$REPO/../env.sh"
fi
