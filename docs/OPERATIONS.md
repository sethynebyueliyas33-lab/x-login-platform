# Operations

Daily operation is four scheduled jobs with non-overlapping duties.
Healthy runs only write to the log — they never alert.

## The four jobs

| Job | Cadence | Does | Does NOT do |
| --- | --- | --- | --- |
| Egress failover (`egress/failover-check.py`) | every 10 min | probe all 3 routes, auto-switch, verify with a timeline read | touch login state, post anything |
| Login morning check | daily 09:12 | full exam: timeline + mentions read, storage state has its session tokens, forwarder restart if dead, smoke run to refresh storage state | switch routes |
| Login afternoon keepalive | daily 15:30 | read-only timeline (3 items), smoke run, then back up both session files | switch routes |
| Analytics reads | every 2 h (09–19) + ~21:00 final | read the analytics page only, log the numbers, set the day's target at 21:00 | refresh storage state, touch the posting client, back up |

Why this cadence: the session token is a long-lived cookie, not an
hourly-expiring one. Morning check + afternoon keepalive caps the
longest idle stretch at ~18 h (overnight), so a dead session is found
the same day. Probing every hour would only burn API calls and grow the
429 exposure. Two smoke runs a day (09:12 + 15:30) means a failed
morning run is retried the same afternoon, not 24 h later.

## Failover rules (the whole policy)

- Probe: every route, `x.com` + `github`, 15 s timeout, HTTP 200 = up.
  000 / timeout / 403 / 429 / 226 = down, reason logged.
- Switch: current route must fail **2 rounds in a row**. One jitter
  never switches.
- Failback: off the primary route, and the primary healthy **3 rounds
  in a row** → switch back automatically.
- Verify after switching: real timeline read, must return tweet content.
  Empty page → one retry after 60 s.
- Hard limits (429 / 226 / 403 / ConnectTimeout) during verification:
  roll back to the previous route, **1 h cooldown**, no pushing through.
- All routes down: alert **once** until recovery; later rounds log only.
- Backup proxy address: read fresh from the candidate file every round,
  never hardcoded. Token subdomains never enter logs — only a token-free
  edge label.

Why 10 minutes: one round is 6 curls (~10 s), cheap. 2 strikes to
switch means at most ~20 min from outage to switched route, which fits
an hourly reply rhythm. 5 min would only double the probing; 30 min
would leave an outage unswitched for an hour.

## Forwarder service

`egress/socks5-forwarder.service` is a systemd unit: `enable` (start on
boot) + `Restart=always` (3 s delay). It used to be a bare `setsid`
process — when it died, nobody restarted it.

```sh
systemctl status socks5-forwarder.service --no-pager
systemctl restart socks5-forwarder.service
journalctl -u socks5-forwarder.service -n 50 --no-pager
ss -ltn | grep 1080
curl -s --max-time 15 --proxy socks5h://127.0.0.1:1080 https://ipinfo.io/json
# expect the residential exit — if it is wrong, stop, do not burn the account
```

Install / reinstall (after an environment replacement wipes `/etc`):

```sh
./egress/install-service.sh   # must run as root; idempotent
```

Why a system unit, not a user unit or `@reboot` cron: user systemd is
unavailable on this host (no logind bus), and there is no cron daemon.
The unit's one weakness is that environment replacement clears `/etc`
— the countermeasure is that the unit file + install script live in
this repo, so one run restores it.

## Smoke test (browser route)

```sh
PROXY_SCHEME=local xvfb-run -a -s "-screen 0 1440x900x24" \
  python3 browser/smoke_x_articles.py
# expect: http_status 200, logged_in_handle true,
#         login_wall / forbidden_403 false, articles_ui true
```

Verify only: no publish click, no draft typed, no settings changed.
`PROXY_SCHEME`: `local` (recommended, via the forwarder), `http`
(Chromium CONNECT gets reset — known-bad), `socks5` (Chromium cannot
do authenticated SOCKS5 — known-bad).

## Analytics read

```sh
python3 browser/read_analytics_hover.py
```

The Posts/Replies numbers are not in the DOM — the chart is SVG and the
values only appear in the hover tooltip. The script hovers the
rightmost (today's) bars and parses the tooltip. The GraphQL daily
series only reaches yesterday, so the tooltip is the only source for
today's numbers. This script never saves storage state and never backs
anything up.

## Backups

- Location: one directory only, mode 700 (see `BACKUP_DIR` in
  `scripts/backup-login-state.sh`).
- Contents: `cookies-YYYYMMDD-HHMM.json`,
  `storage_state-YYYYMMDD-HHMM.json`, one copy per keepalive run,
  mode 600, latest **7** per kind.
- Before copying, each source is validated: exists, non-empty, valid
  JSON. A failed validation backs up nothing and overwrites nothing.
- Credential values never enter logs, chat, or any file body — only
  filenames and commands.

```sh
./scripts/backup-login-state.sh
```

## Health check

```sh
./scripts/healthcheck.sh
# read-only: forwarder on 1080, all 3 routes probe x.com + github,
# both session files exist / non-empty / valid JSON. Exit 0 = green.
```

## Hard lines

- Read-only unless the job says otherwise: never post, like, or change
  settings from a check or keepalive.
- On 429 / 226 / 403: stop immediately, no retry, no pushing through.
  A transport jitter (ConnectTimeout, server disconnect) gets exactly
  one retry after 60 s; if it still fails, record "unclear", do not
  declare the session broken.
- Never print or log a credential value, token, or real exit IP.
