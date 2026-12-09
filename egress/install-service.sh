#!/bin/bash
# Install (or reinstall after an environment replacement wiped /etc) the
# socks5-forwarder systemd service. Idempotent; safe to re-run.
# Usage: ./install-service.sh   (must run as root)
#
# Fills __INSTALL_DIR__ in the unit template with this checkout's egress/
# directory, so the installed unit always points at the real scripts.
set -euo pipefail
DIR="$(cd "$(dirname "$0")" && pwd)"
UNIT_SRC="$DIR/socks5-forwarder.service"
UNIT_TMP="$(mktemp)"
UNIT_DST="/etc/systemd/system/socks5-forwarder.service"

[ "$(id -u)" = 0 ] || { echo "must run as root" >&2; exit 1; }
[ -f "$UNIT_SRC" ] || { echo "unit file missing: $UNIT_SRC" >&2; exit 1; }

trap 'rm -f "$UNIT_TMP"' EXIT
sed "s|__INSTALL_DIR__|$DIR|g" "$UNIT_SRC" > "$UNIT_TMP"
grep -q "__INSTALL_DIR__" "$UNIT_TMP" && { echo "ERROR: placeholder left unfilled" >&2; exit 1; }

cp "$UNIT_TMP" "$UNIT_DST"
systemctl daemon-reload
systemctl enable socks5-forwarder.service
systemctl restart socks5-forwarder.service
sleep 2
systemctl status socks5-forwarder.service --no-pager | head -12
ss -ltn | grep 1080 || { echo "ERROR: nothing listening on 1080" >&2; exit 1; }
echo "OK: socks5-forwarder is up on 127.0.0.1:1080"
