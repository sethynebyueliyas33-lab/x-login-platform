# failover-decide-go

Pure decision core of `../failover-check.py`, ported to Go: counter updates,
the 2-strikes switch rule, 3-round auto-failback, hard-limit cooldown,
priority target pick, all-down alert-once, and the timeline-read classifier
(`_timeline_outcome`).

No I/O: probing, config rewriting, forwarder self-heal, and verification
stay in the Python loop, which remains authoritative live. This package
exists so the switching rules are unit-testable in isolation; wiring it in
is a separate side-by-side-verified step.

## Equivalence

| Python (`failover-check.py`) | Go |
| --- | --- |
| counter update in `run()` step 2 | `Decide` prologue |
| healthy current + failback check (step 3) | `ActionHealthy` / `ActionFailback` |
| below strike threshold (step 4) | `ActionDegradedBelowThreshold` |
| cooldown gate (step 5) | `ActionDegradedCooldown` + `CooldownRemaining` |
| first healthy target by `route_order` | `ActionSwitch` + `Target` |
| all-down alert once (step 6) | `ActionAllDown` / `ActionAllDownReported` |
| `_timeline_outcome()` | `TimelineOutcome()` |

One deliberate difference: a route missing from the health map counts as
down here, where Python would raise `KeyError`. The caller probes every
route, so this only hardens bad input. A current route missing from
`route_order` likewise still gets its fail streak counted, so it can
switch away instead of reading below-threshold forever.

## Build / test

```sh
go vet ./...
go test ./...
```

Note: CI's Go step lists modules explicitly (`egress/forwarder-go reader`);
adding `egress/failover-decide-go` there needs a workflow edit, which the
GitHub App token cannot push — do it from the web UI.
