# x-login-platform

A self-healing login platform for X: multi-egress failover, a SOCKS5
forwarder as a systemd service, and dual session keepalive with verified
backups. **When the network breaks, it switches itself — no human in
the loop.**

## Origin

One afternoon the default egress died. Every client — posting, replies,
reads — timed out at once, and a whole reply round stopped with 0 items
sent. The residential exit saved the day through a local forwarder, but
fixing it by hand works once; the next outage needs the same repair
again. So the repair was automated: three egress routes in a queue, a
checker that probes them every 10 minutes, and a switch that verifies
itself with a real read. The failover logic was proven live the same
day it was built — forced failures, real switches, rollback on a 403,
and failback to the primary.

## How it works

```
clients (posting / replies / reads)
        │ proxy setting in config.json
        ▼
egress/failover-check.py  ── every 10 min ──► probe all 3 routes
        │                                    (x.com + github, 15 s)
        ├── 2 straight failures → switch to next healthy route
        ├── switch → verify with a real timeline read
        ├── 429/226/403 on verify → roll back, 1 h cooldown
        └── primary healthy 3 straight rounds → fail back
```

The browser route (X Articles + analytics) does **not** follow
failover — it always goes through the residential exit via the local
forwarder on `127.0.0.1:1080`, because the browser path is the one that
gets 403'd on datacenter IPs.

## Egress: three routes in the chain, two excluded

| # | Route | Form | x-cli proxy value |
|---|---|---|---|
| 1 · primary | Default egress proxy | from environment `HTTP(S)_PROXY` | `null` |
| 2 · backup 1 | Residential SOCKS5 | via local forwarder `127.0.0.1:1080` | `socks5://127.0.0.1:1080` |
| 3 · backup 2 | Backup HTTPS proxy (edge rotates) | address read fresh from candidate file **every round**, never hardcoded | latest candidate's `https_proxy_url` |

| Excluded | Why |
|---|---|
| Sydney Hysteria2 node (QUIC) | Host blocks UDP outbound — the QUIC handshake never leaves. The node itself is alive; the phone's Clash path is unaffected. |
| Tailscale | Tailnet holds only this host, no exit node, routes no traffic. |

Switching changes exactly one key (`proxy`) in the client's
`config.json`; everything else is untouched. The residential route
requires `socks5h` (remote DNS) — plain `socks5` resolves locally to
dead `198.18.x.x` addresses.

## Login sessions: two, kept separately

| Session | File | Used by | Keepalive |
|---|---|---|---|
| Posting-client cookies | `config/cookies.json` | posting / replies / timeline reads | morning check + afternoon keepalive read it; backed up after each keepalive |
| Browser storage state | `config/storage_state.json` | X Articles + analytics page | smoke run refreshes it whenever the logged-in check passes; backed up after each keepalive |

The browser state is derived from the cookies: restore cookies first,
then re-run the smoke test to regenerate it.

## Failover rules (the whole policy)

- **Probe**: every route, `x.com` + `github`, 15 s timeout, HTTP 200 =
  up; 000 / timeout / 403 / 429 / 226 = down, reason logged.
- **Switch**: current route fails **2 rounds in a row**. A single
  jitter never switches.
- **Failback**: off the primary, and the primary healthy **3 rounds in
  a row** → switch back automatically.
- **Verify after switching**: real timeline read, must return tweet
  content. Empty page → one retry after 60 s (X occasionally serves an
  empty page).
- **Hard limits** (429 / 226 / 403 / ConnectTimeout) during
  verification: roll back to the previous route, **1 h cooldown**, no
  pushing through.
- **All routes down**: alert **once** until recovery; later rounds log
  only.
- **Backup proxy address**: read fresh from the candidate file every
  round. Token subdomains never enter logs — only a token-free label.
- **Healthy rounds**: log only, never alert.

Why 10 minutes: one round is 6 curls (~10 s), cheap. Two strikes to
switch means at most ~20 min from outage to switched route, which fits
an hourly reply rhythm. 5 min would only double the probing; 30 min
would leave an outage unswitched for an hour.

## Keepalive duties (four jobs, no overlap)

| Job | Cadence | Does | Does NOT do |
|---|---|---|---|
| Egress failover | every 10 min | probe all 3 routes, auto-switch, verify | touch login state, post |
| Login morning check | daily 09:12 | full exam: timeline + mentions, session tokens present, forwarder restart if dead, smoke run refreshes storage state | switch routes |
| Login afternoon keepalive | daily 15:30 | read-only timeline (3 items), smoke run, then back up both session files | switch routes |
| Analytics reads | every 2 h (09–19) + ~21:00 final | read the analytics page only, log numbers, set the day's target at 21:00 | refresh storage state, touch the posting client, back up |

Why this cadence: the session token is a long-lived cookie, not an
hourly-expiring one. Morning + afternoon keepalive caps the longest
idle stretch at ~18 h (overnight), so a dead session is found the same
day. Probing every hour would only burn API calls and grow the 429
exposure.

## Who covers what when it breaks

1. **Egress down**: failover finds it within 10 min, switches after 2
   straight failures, timeline verification must pass; all three down
   alerts once.
2. **Forwarder dead** (nothing on 1080): failover restarts it before
   using the residential route; the morning check restarts it too.
   Service source + reinstall script live in this repo, so an
   environment replacement that wipes `/etc` is fixed by one run of
   `egress/install-service.sh`.
3. **Session broken** (401/403, timeline unreadable): restore from
   backup first (see [Recovery](docs/RECOVERY.md)) — no re-export
   needed. Only if both backups are expired does anyone need to
   re-export cookies or log in again.
4. **Backup candidate expired** (edge rotated away): failover reads the
   newest candidate and skips the route if it still fails, staying on
   the previous route; refresh the candidate and the next round picks
   it up.

## Backups

- One directory only, mode 700; `cookies-YYYYMMDD-HHMM.json` and
  `storage_state-YYYYMMDD-HHMM.json`, one copy per keepalive run, mode
  600, latest **7** per kind.
- Before copying, each source is validated: exists, non-empty, valid
  JSON. Failed validation backs up nothing and overwrites nothing.
- Credential values never enter logs, chat, or any file body — only
  filenames and commands.

```sh
./scripts/backup-login-state.sh    # after a keepalive run
./scripts/restore-login-state.sh   # when a session is broken
./scripts/healthcheck.sh           # read-only: forwarder + routes + sessions
```

## Quickstart

```sh
git clone https://github.com/sethynebyueliyas33-lab/x-login-platform.git
cd x-login-platform

# 1. config: copy the templates, fill in YOUR paths and placeholders
cp config/config.example.json config/config.json
cp config/.env.example egress/.proxy-env   # chmod 600, real values
chmod 600 egress/.proxy-env

# 2. forwarder service (root): installs the unit, enables, starts, verifies 1080
./egress/install-service.sh

# 3. one failover round by hand, then the smoke test
python3 egress/failover-check.py
X_HANDLE=@yourhandle PROXY_SCHEME=local \
  xvfb-run -a -s "-screen 0 1440x900x24" \
  python3 browser/smoke_x_articles.py

# 4. schedule the 10-minute checker (cron/systemd timer of your choice)
#    */10 * * * * python3 /path/to/x-login-platform/egress/failover-check.py
```

Full configuration reference: [`config/config.example.json`](config/config.example.json).
Architecture notes: [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md).
Daily operations: [`docs/OPERATIONS.md`](docs/OPERATIONS.md).
Recovery playbook: [`docs/RECOVERY.md`](docs/RECOVERY.md).

## Layout

```
README.md                  this file — the master table
LICENSE                    MIT
egress/
  failover-check.py        route probing, switching, verification, rollback
  socks5_forward.py        loopback no-auth SOCKS5 → upstream auth SOCKS5
  forwarder-go/            Go implementation of the forwarder (same wire
                           behaviour, single static binary; Python version
                           stays deployed until the Go one has soaked)
  socks5-forwarder.service systemd unit template (__INSTALL_DIR__ filled at install)
  install-service.sh       install / reinstall the service (root, idempotent)
reader/
  main.go                  no-login public post reader (mirror fallback
                           chain; see reader/README.md)
browser/
  smoke_x_articles.py      verify-only Articles composer check (headful Chromium)
  read_analytics_hover.py  read Posts/Replies from chart hover tooltips (read-only)
scripts/
  backup-login-state.sh    validate + copy both sessions, keep latest 7
  restore-login-state.sh   restore newest pair, move broken files aside
  healthcheck.sh           read-only: forwarder + routes + session files
config/
  config.example.json      all failover settings (placeholders only)
  .env.example             upstream proxy credentials (placeholders only)
docs/
  ARCHITECTURE.md          why it is built this way
  OPERATIONS.md            the four jobs, service, smoke test, backups
  RECOVERY.md              what to do when each part breaks
.github/workflows/ci.yml  py_compile + bash -n + config JSON + .gitignore check
```

## Verification record (launch day)

- Baseline round: all three routes up; no switch; client config stayed
  on the primary.
- Forced failure (test hook): 1st failure no switch; 2nd failure
  auto-switched to the residential route, timeline read passed.
- Auto-failback: primary healthy 3 straight rounds → switch attempted;
  timeline verification hit one transient 403, rolled back to the
  residential route with a 1 h cooldown; manual re-check showed the
  primary timeline fine (transient X-side 403, not the route). The
  verification judge was tightened after this: tweet content + exit 0
  counts as up, a bare number never counts as a limit.
- Backup route forced switch: switched, timeline passed (first read an
  empty page, retry after 60 s passed — known X behavior).
- Restored to primary, timeline passed, baseline round all-green,
  state reset. Conclusion: all three routes proven usable as exits;
  auto-switch + auto-failback + verify-and-roll-back all exercised.

Not yet verified (see [`docs/RECOVERY.md`](docs/RECOVERY.md)): full
machine reboot persistence, first real Articles publish end to end,
true all-routes-down, backup-candidate expiry window.

## How to play X: exposure playbook

Keeping the login alive is half the job; the other half is whether anyone
sees the posts. [`docs/EXPOSURE-PLAYBOOK.md`](docs/EXPOSURE-PLAYBOOK.md)
is the measured playbook from 2026-12-11 to 2026-12-19 of real posting:
50+ posts/day without quality collapse (mix inversion, not niche stacking),
~800 replies/24h and ~250k total daily impressions including replies as
reference directions — not quotas — first line = result/conflict, wash the
structure not the sentence, real screenshots only (no AI images), links in
the middle never piled at the tail, judge slow burners at 24h not 1h, and
when suspected of being AI: like only, never reply. Includes the 24-hour
post-mortem table of six borrowed-format posts (661 / 357 / 393 / 186 /
855 / 372 views) and what each one proved. Section 10 (2026-12-18 evening
to 12-19) supersedes earlier volume guidance: a 150-views-in-1h gate
before releasing the next post, schedule-first for every post, timeliness
classes for scheduled posts (news within 24h, never beyond 48h), Beijing
08:00/20:00 peak windows, full-bleed 3840x4800 images, yellow-face-only
emoji, an AI-tone gate under 40%, an echo gate against paraphrase replies,
like+repost+reply together, and hourly sweeps of unreplied comments under
own posts.

## Security

- This repo contains **no credentials, no session tokens, no real IP
  addresses**. Every address and secret is a `<PLACEHOLDER>`.
- `.gitignore` blocks `.proxy-env`, `.env`, `config.json`,
  `cookies.json`, `storage_state.json`, `backups/`, logs, screenshots,
  and all runtime outputs. CI verifies the ignore rules on every push.
- Session files are 0600, backup directory 0700, one location only.
- Logs carry route labels and exit labels, never token subdomains,
  auth values, or real exit IPs.

## References

Architecture ideas borrowed from (no code, no credentials, no cloning):

- [zxcloli666/AI-Worker-Proxy](https://github.com/zxcloli666/AI-Worker-Proxy) — AI proxy with automatic failover and token rotation.
- [yukkcat/socks5-proxy](https://github.com/yukkcat/socks5-proxy) — self-rotating SOCKS5 pool with auto-failover, health checks, dashboard.
- [SenseUnit/dumbproxy](https://github.com/SenseUnit/dumbproxy) — simple, scriptable, secure HTTP/SOCKS5 forward proxy.
- [ihciah/socks5-forwarder](https://github.com/ihciah/socks5-forwarder) — SOCKS5 forwarder; the same local no-auth front / authenticated upstream split.
