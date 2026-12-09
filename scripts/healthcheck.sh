#!/bin/bash
# healthcheck.sh — read-only health check for the whole login platform.
# Checks: forwarder listening on 1080, all three egress routes answering
# x.com + github, both login-state files present / non-empty / valid JSON.
# Writes nothing, changes nothing. Exit 0 = all green, 1 = something wrong.
#
# Env overrides:
#   FAILOVER_CONFIG   path to config/config.json (default: repo config)
#   XCLI_COOKIES      path to the posting-client cookies file
#   STORAGE_STATE     path to the browser storage-state file
set -u
REPO="$(cd "$(dirname "$0")/.." && pwd)"
CONFIG="${FAILOVER_CONFIG:-$REPO/config/config.json}"
XCLI_COOKIES="${XCLI_COOKIES:-$HOME/workspace/custom-skills/x-cli/cookies.json}"
STORAGE_STATE="${STORAGE_STATE:-$HOME/workspace/turnstile-route/storage_state.json}"
FAIL=0

say() { printf '%s %s\n' "$1" "$2"; }

# 1. forwarder on 1080
if ss -ltn 2>/dev/null | grep -q ':1080 ' || (exec 3<>/dev/tcp/127.0.0.1/1080) 2>/dev/null; then
    say "PASS" "forwarder listening on 127.0.0.1:1080"
else
    say "FAIL" "forwarder NOT listening on 127.0.0.1:1080"
    FAIL=1
fi

# 2. probe each route (proxy settings read from config, no secrets printed)
probe() {
    local name="$1"; shift
    local ok=1
    for url in https://x.com/ https://github.com; do
        code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 15 "$@" "$url" 2>/dev/null || echo 000)"
        [ "$code" = "200" ] || ok=0
    done
    if [ "$ok" = 1 ]; then say "PASS" "route $name: x.com + github 200";
    else say "FAIL" "route $name: probe failed"; FAIL=1; fi
}

if [ -f "$CONFIG" ]; then
    FW_PORT="$(python3 -c "import json;print(json.load(open('$CONFIG')).get('forwarder',{}).get('port',1080))" 2>/dev/null || echo 1080)"
    CAND="$(python3 -c "import json,os;print(os.path.expanduser(json.load(open('$CONFIG')).get('candidate_path','')))" 2>/dev/null || echo "")"
    probe "default"
    probe "taiwan" --proxy "socks5h://127.0.0.1:$FW_PORT"
    if [ -n "$CAND" ] && [ -f "$CAND" ]; then
        UR_URL="$(python3 -c "import json;print(json.load(open('$CAND'))['proxy']['https_proxy_url'])" 2>/dev/null || echo "")"
        if [ -n "$UR_URL" ]; then
            probe "ur" --proxy "$UR_URL"
        else
            say "FAIL" "route ur: candidate file unreadable"; FAIL=1
        fi
    else
        say "FAIL" "route ur: candidate file missing ($CAND)"; FAIL=1
    fi
else
    say "FAIL" "config missing: $CONFIG"; FAIL=1
fi

# 3. login-state files: exist, non-empty, valid JSON (values never printed)
for f in "$XCLI_COOKIES" "$STORAGE_STATE"; do
    if [ ! -f "$f" ]; then say "FAIL" "login state missing: $f"; FAIL=1;
    elif [ ! -s "$f" ]; then say "FAIL" "login state empty: $f"; FAIL=1;
    elif ! python3 -m json.tool "$f" >/dev/null 2>&1; then say "FAIL" "login state not valid JSON: $f"; FAIL=1;
    else say "PASS" "login state OK: $f"; fi
done

if [ "$FAIL" = 0 ]; then echo "HEALTHCHECK: all green"; else echo "HEALTHCHECK: problems found"; fi
exit "$FAIL"
