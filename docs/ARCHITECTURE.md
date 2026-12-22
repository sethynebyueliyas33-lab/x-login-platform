# Architecture

One idea drives the whole design: **when the network breaks, the platform
switches itself. No human in the loop, no repeated manual repair.**

## The problem it solves

A single egress + a single login session is a single point of failure.
When the default egress died, every client (posting, replies, reads)
timed out at once and a whole reply round stopped with 0 items sent.
Repairing it by hand works once; the next outage needs the same repair
again. The login platform exists so the second outage repairs itself.

## Components

```
                    ┌─────────────────────────────────────────┐
                    │  clients: posting / replies / reads     │
                    │  (x-cli over twikit API)                │
                    └───────────────┬─────────────────────────┘
                                    │ proxy setting in config.json
                    ┌───────────────▼─────────────────────────┐
                    │  egress/failover-check.py  (every 10m)  │
                    │  probe all 3 routes → streaks → switch  │
                    │  → verify with a real timeline read     │
                    │  → roll back + 1h cooldown on 429/226/  │
                    │    403 / ConnectTimeout                 │
                    └───────┬───────────────┬─────────────────┘
                            │               │
              ┌─────────────▼──────┐  ┌─────▼──────────────────┐
              │ default egress     │  │ residential SOCKS5     │
              │ (env HTTP(S)_PROXY)│  │ via local forwarder    │
              └────────────────────┘  │ 127.0.0.1:1080         │
                                      │ egress/socks5_forward  │
                                      │ .py → upstream auth    │
                                      │ SOCKS5 (residential)   │
                                      └──────────┬─────────────┘
                                                 │
                                      ┌────────────▼───────────┐
                                      │ backup HTTPS proxy     │
                                      │ address read fresh     │
                                      │ from candidate file    │
                                      │ every round, never     │
                                      │ hardcoded              │
                                      └────────────────────────┘

  browser side (fixed route, does NOT follow failover):
  browser/smoke_x_articles.py ──► headful Chromium ──► 127.0.0.1:1080
  browser/read_analytics_hover.py ──► account analytics page, hover tooltips

  no-login reads (no session, no egress dependency):
  reader/ ──► public mirror APIs (FxTwitter → VxTwitter → oEmbed);
              login session is spent only when every mirror fails
```

## Why the forwarder exists

Two facts force the extra hop:

1. Chromium cannot do SOCKS5 proxy authentication.
2. The upstream HTTP proxy resets Chromium's CONNECT (curl through the
   same proxy works fine).

So the browser talks no-auth SOCKS5 to a loopback forwarder, and the
forwarder speaks authenticated SOCKS5 upstream. The forwarder is
stdlib-only Python, so it runs on the system interpreter with no venv.

## Why the browser route is fixed

The browser route (X Articles + analytics page) always goes through the
residential exit via `127.0.0.1:1080`. It does not follow failover: the
browser path is what gets 403'd on datacenter IPs, and the residential
exit is the one proven to pass it. The API path (x-cli) is the one that
fails over across all three routes.

## Why `socks5h`, not `socks5`

With plain `socks5://`, the local resolver turns hostnames into
`198.18.x.x` dead addresses: CONNECT succeeds and then zero bytes flow.
`socks5h://` (remote DNS) is mandatory for every hop through the
forwarder. Playwright/Chromium SOCKS5 already resolves remotely.

## State, not magic

Failover is a state machine, not a guess:

- `failover-state.json`: per-route fail streaks, primary healthy streak,
  all-down already-reported flag, hard-limit cooldown timestamp.
- Logs: one line per probe and switch. Healthy rounds log only.
- Switching rewrites exactly one key (`proxy`) in the client's
  `config.json`, atomically (write temp file + rename). Everything else
  in that file is untouched.
- Verification is a real read (`timeline --count 3`), judged on content:
  tweet links + exit 0 = up. A bare number in tweet text never counts
  as a 403/226. X occasionally serves an empty page (exit 0, no output);
  that gets one retry after 60 s before it counts as failure.

## Two sessions, kept separately

| Session | File | Used by | Kept alive by |
| --- | --- | --- | --- |
| Posting-client cookies (twikit) | `config/cookies.json` | posting / replies / timeline reads | morning check + afternoon keepalive read it; backed up after each keepalive |
| Browser storage state (patchright) | `config/storage_state.json` | X Articles + analytics page | smoke run refreshes it whenever the logged-in check passes; backed up after each keepalive |

The browser state is derived from the cookies: restore cookies first,
then re-run the smoke test to regenerate the storage state.

## What is NOT in the chain — and why

| Excluded | Reason |
| --- | --- |
| Sydney Hysteria2 node (QUIC) | The host blocks UDP outbound, so the QUIC handshake never leaves. The node itself is alive; the phone's Clash path is unaffected. |
| Tailscale | The tailnet contains only this host, no exit node, so it routes no traffic. |

## References

Architecture ideas borrowed from (not copied from — no code, no
credentials, no cloning):

- [zxcloli666/AI-Worker-Proxy](https://github.com/zxcloli666/AI-Worker-Proxy) — AI proxy with automatic failover and token rotation; the "switch on failure, verify after switching" shape.
- [yukkcat/socks5-proxy](https://github.com/yukkcat/socks5-proxy) — self-rotating SOCKS5 pool with auto-failover, health checks, and a dashboard; the probe-then-switch loop.
- [SenseUnit/dumbproxy](https://github.com/SenseUnit/dumbproxy) — simple, scriptable, secure HTTP/SOCKS5 forward proxy; the minimal-forwarder philosophy.
- [ihciah/socks5-forwarder](https://github.com/ihciah/socks5-forwarder) — a SOCKS5 forwarder in Rust; the same "local no-auth front, authenticated upstream" split.
