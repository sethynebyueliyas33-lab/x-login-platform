#!/bin/bash
# backup-login-state.sh — back up both login sessions after a keepalive run.
#
# Validates each source before copying: must exist, be non-empty, and be
# valid JSON. A source that fails validation is NOT backed up and does NOT
# overwrite older backups. Backups are 0600, one directory only, latest 7
# copies kept per kind.
#
# Env overrides (defaults are the standard layout):
#   XCLI_COOKIES        path to the posting-client cookies file
#   STORAGE_STATE       path to the browser storage-state file
#   BACKUP_DIR          backup directory (mode 700)
#   KEEP                copies to keep per kind (default 7)
set -euo pipefail

XCLI_COOKIES="${XCLI_COOKIES:-$HOME/workspace/custom-skills/x-cli/cookies.json}"
STORAGE_STATE="${STORAGE_STATE:-$HOME/workspace/turnstile-route/storage_state.json}"
BACKUP_DIR="${BACKUP_DIR:-$HOME/workspace/turnstile-route/backups}"
KEEP="${KEEP:-7}"

mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR"

validate_json() {
    local f="$1"
    [ -f "$f" ] || { echo "SKIP $f: missing" >&2; return 1; }
    [ -s "$f" ] || { echo "SKIP $f: empty" >&2; return 1; }
    python3 -m json.tool "$f" >/dev/null 2>&1 || { echo "SKIP $f: not valid JSON" >&2; return 1; }
    return 0
}

backup_one() {
    local src="$1" prefix="$2"
    validate_json "$src" || return 0
    local ts dst
    ts="$(date -u +%Y%m%d-%H%M)"
    dst="$BACKUP_DIR/${prefix}-${ts}.json"
    cp "$src" "$dst"
    chmod 600 "$dst"
    echo "OK $dst"
    # prune: keep only the newest $KEEP
    # shellcheck disable=SC2012
    ls -t "$BACKUP_DIR"/"${prefix}"-*.json 2>/dev/null | tail -n +"$((KEEP + 1))" | xargs -r rm -f
}

backup_one "$XCLI_COOKIES" "cookies"
backup_one "$STORAGE_STATE" "storage_state"
echo "backup done: $(ls "$BACKUP_DIR" | wc -l) files in $BACKUP_DIR"
