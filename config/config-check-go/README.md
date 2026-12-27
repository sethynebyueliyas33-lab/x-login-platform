# config-check-go

Validates the platform's two config files — `../config.json` (from
`config.example.json`) and `../../egress/.proxy-env` (from
`../.env.example`) — **without ever printing their values**. Issues
name only the field/key, so it is safe to run against filled-in files
that contain real paths and proxy credentials.

Go, stdlib only, single static binary: config validation is exactly
the kind of small, must-not-leak checker that benefits from typed
parsing and table tests instead of another inline `python3 -c`.

## Checks

Config (`*.json`):

- `route_order` non-empty, unique, supported routes only
  (`default`/`taiwan`/`ur`) and must include `default`; `routes`
  covers every ordered route (extras warn)
- `candidate_path` and `xcli_dir` present and non-empty (the runtime
  indexes both unconditionally, so missing is an error, not a warn)
- `probe_urls` non-empty, all `https://` with a host, no embedded
  credentials, explicit port (if any) within 1-65535
- `probe_timeout`, `cooldown_seconds`, `fail_strike_to_switch`,
  `default_ok_streak_to_failback` positive numbers (missing warns)
- `forwarder`, when present, must carry both `host` (non-empty) and
  `port` (integer 1–65535); a partial object errors
- `<...>` placeholders left in path fields warn; unknown top-level
  keys warn

Env (`*env*`):

- `PROXY_HOST` / `PROXY_PORT` / `PROXY_USER` / `PROXY_PASS` present
  and non-empty; port integer 1–65535; user/pass at most 255 bytes
  (RFC 1929 one-byte length prefix, same limit forwarder-go enforces
  at startup)
- placeholders and duplicate keys warn; malformed lines error with
  the line number only

## Use

```sh
go build -o config-check-go .
./config-check-go ../config.json ../../egress/.proxy-env
# exit 0 = no errors (warnings allowed), 1 = errors, 2 = usage/read
```

The example files in this repo intentionally warn (placeholders not
filled) but must not error:

```sh
./config-check-go ../config.example.json ../.env.example
```

## Build / test

```sh
go vet ./...
go test ./...
```

Note: CI's Go step lists modules explicitly; adding
`config/config-check-go` there needs a workflow edit, which the
GitHub App token cannot push — do it from the web UI.
