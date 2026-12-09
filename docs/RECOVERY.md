# Recovery

When something breaks, work this page top to bottom. Restore from backup
first — do not ask anyone to re-export credentials until both backups
have proven expired.

## 1. Egress down (x.com / github unreachable)

Failover finds it within 10 minutes and switches after 2 consecutive
failed rounds, then verifies with a timeline read. If all three routes
are down, it alerts once. While waiting:

```sh
./scripts/healthcheck.sh        # which routes are actually down
tail -50 <failover log>         # last probes + switches
```

Manual override (testing / emergencies only):

```sh
python3 egress/failover-check.py --force-route taiwan|ur|default
FAILOVER_TEST_FAIL_ROUTE=default python3 egress/failover-check.py
# ^ test hook: pretend a route fails, to verify the 2-strikes rule
#   without touching the real network
```

## 2. Forwarder dead (nothing on 1080)

Failover restarts it automatically before using the residential route;
the morning check restarts it too. By hand:

```sh
systemctl restart socks5-forwarder.service
ss -ltn | grep 1080 || ./egress/install-service.sh   # reinstall if needed
```

If the unit file is gone from `/etc` (environment replacement), the
repo copy + install script restore it in one run — that is why both
live in the repo.

## 3. Login session broken (401 / 403, timeline unreadable)

Restore from backup — no re-export needed:

```sh
./scripts/restore-login-state.sh
```

What it does:

1. Picks the newest backup pair (same day, newest timestamp).
2. Moves the broken files aside as `*.broken-YYYYMMDD` (never
   overwrites them — keep them for diagnosis).
3. Copies the pair in, `chmod 600`.
4. Prints the read-only verification commands — run them yourself:

```sh
cd <x-cli dir> && ./run.sh scripts/x_read.py timeline --count 3
# expect tweets back; 401/403 or empty errors = backup also expired

PROXY_SCHEME=local xvfb-run -a -s "-screen 0 1440x900x24" \
  python3 browser/smoke_x_articles.py
# expect HTTP 200 + logged_in_handle true + no 403
```

- Both checks pass → restored, keep running, log it.
- Either still reports 401/403 → the backups are expired too. Only
  now ask the account owner to re-export cookies (posting client) or
  log in again (browser). Never hand-edit cookies, never ask for a
  password in chat.

Note: the browser storage state is derived from the cookies file.
Restoring cookies first and re-running the smoke test regenerates the
storage state — that path works even if the storage-state backup is
stale.

## 4. Backup proxy candidate expired (edge rotated away)

Failover reads the newest candidate each round; if it still fails, the
route is skipped and the platform stays on the previous route. Refresh
the candidate with the project's own candidate tooling (outside this
repo's scope), then the next round picks it up automatically. There is
a window where the old candidate is dead and the new one is not yet
generated — during it, the backup route is simply unavailable, not
broken.

## 5. Whole environment replaced

`/etc` is wiped, services are gone, `/tmp` is cleared. Recovery order:

1. Reinstall the forwarder: `./egress/install-service.sh` (root).
2. Confirm `ss -ltn | grep 1080` and the residential exit answers.
3. Run `./scripts/healthcheck.sh`.
4. Run one failover round: `python3 egress/failover-check.py`.
5. Run the smoke test to refresh the browser session.
6. Session files live under the workspace (persistent), so they
   survive; if they did not, restore from `backups/` per section 3.

## What has NOT been verified yet

- **Reboot persistence**: the service is enabled and survives
  restart/stop+start, but a full machine reboot has not been tested
  yet. Test in an idle window and check service status + 1080 + a
  probe through it after boot.
- **First real Articles publish**: smoke tests only reach the articles
  list page. The first real publish must walk title/body/cover/publish
  end to end, with screenshots.
- **True all-routes-down**: covered in logic (alert once, no repeat),
  never staged for real.
- **Candidate expiry window**: the read-fresh path works, but the
  "old candidate dead + new candidate not yet generated" window has
  not been observed live.
