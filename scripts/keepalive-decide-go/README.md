# keepalive-decide-go

Pure decision core of the keepalive shell scripts, ported to Go:
login-state validation, backup gating, backup pruning, restore-pair
completeness, healthcheck aggregation, and route-probe verdicts.

No I/O and no session access: file reads, JSON parsing, copying, and
probing stay in `../backup-login-state.sh`, `../restore-login-state.sh`,
and `../healthcheck.sh`, which remain authoritative live. This package
exists so the rules are unit-testable in isolation; wiring it in is a
separate side-by-side-verified step. It never sees cookie or token
values — only existence, size, and validity flags.

## Equivalence

| Shell | Go |
| --- | --- |
| `validate_json`: `-f`, then `-s`, then `json.tool` | `ValidateState` (same precedence) |
| invalid source is skipped, never overwrites older backups | `ShouldBackup` (only `StateOK`) |
| `ls -t ... \| tail -n +$((KEEP+1))` prune | `PrunePlan` (newest-first input) |
| restore needs newest cookie + newest state | `PairComplete` / `NewestPair` |
| healthcheck `FAIL` aggregation, exit 0/1 | `HealthExit` |
| probe passes only if x.com and github both 200 | `ProbeOK` |

Deliberate hardening: `ProbeOK()` with no codes is false (the shell
loop would vacuously pass); negative `keep` is an error instead of
deleting unpredictably.

## CLI

```sh
keepalive-decide validate <exists 0|1> <size> <valid-json 0|1>
keepalive-decide prune <keep> <newest-first names...>
keepalive-decide pair <cookies-csv> <states-csv>
keepalive-decide health <pass|fail...>
keepalive-decide probe <http-codes...>
```

Exit codes: 0 positive verdict, 1 negative verdict, 2 usage.

## Build / test

```sh
go vet ./...
go test ./...
```

Note: CI's Go step lists modules explicitly; adding
`scripts/keepalive-decide-go` there needs a workflow edit, which the
GitHub App token cannot push — do it from the web UI.
