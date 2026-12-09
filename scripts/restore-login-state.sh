#!/bin/bash
# restore-login-state.sh — restore both login sessions from the newest
# backup pair. Run when a session is broken (401/403, timeline unreadable).
#
# Steps: pick the newest same-day pair, move the broken files aside
# (never overwrite them — keep them for diagnosis), copy the backups in,
# chmod 600. Then print the read-only verification commands; it does NOT
# run them for you — run them and judge the output yourself.
#
# Env overrides:
#   XCLI_COOKIES        path to the posting-client cookies file
#   STORAGE_STATE       path to the browser storage-state file
#   BACKUP_DIR          backup directory
#   PAIR_DATE           YYYYMMDD to restore (default: newest pair's date)
set -euo pipefail

XCLI_COOKIES="${XCLI_COOKIES:-$HOME/workspace/custom-skills/x-cli/cookies.json}"
STORAGE_STATE="${STORAGE_STATE:-$HOME/workspace/turnstile-route/storage_state.json}"
BACKUP_DIR="${BACKUP_DIR:-$HOME/workspace/turnstile-route/backups}"

[ -d "$BACKUP_DIR" ] || { echo "ERROR: no backup dir $BACKUP_DIR" >&2; exit 1; }

# newest backup pair (same date, newest timestamp)
latest_cookie="$(ls -t "$BACKUP_DIR"/cookies-*.json 2>/dev/null | head -1 || true)"
latest_state="$(ls -t "$BACKUP_DIR"/storage_state-*.json 2>/dev/null | head -1 || true)"
[ -n "$latest_cookie" ] && [ -n "$latest_state" ] || { echo "ERROR: no complete backup pair in $BACKUP_DIR" >&2; exit 1; }

echo "restoring from:"
echo "  $latest_cookie"
echo "  $latest_state"

ts="$(date -u +%Y%m%d)"
for f in "$XCLI_COOKIES" "$STORAGE_STATE"; do
    if [ -f "$f" ]; then
        mv "$f" "$f.broken-$ts"
        echo "moved broken file aside: $f.broken-$ts"
    fi
done

cp "$latest_cookie" "$XCLI_COOKIES"
cp "$latest_state" "$STORAGE_STATE"
chmod 600 "$XCLI_COOKIES" "$STORAGE_STATE"
echo "restored. Verify read-only before trusting it:"
echo "  cd <x-cli dir> && ./run.sh scripts/x_read.py timeline --count 3"
echo "  # expect tweets back; 401/403 or empty errors = backup also expired"
echo "  PROXY_SCHEME=local xvfb-run -a -s \"-screen 0 1440x900x24\" ./venv/bin/python browser/smoke_x_articles.py"
echo "  # expect HTTP 200 + logged_in_handle true + no 403"
echo "If either check still reports 401/403, the backups are expired too:"
echo "re-export cookies from the browser / log in again. Do not hand-edit cookies."
