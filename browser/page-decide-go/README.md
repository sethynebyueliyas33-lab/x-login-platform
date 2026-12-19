# page-decide-go

Pure decision core of the browser scripts (`../smoke_x_articles.py`,
`../read_analytics_hover.py`), ported to Go: smoke-check
classification, analytics chart picking and hover points, tooltip
parsing, the replies/posts ratio block, the API-capture filter, and
the shared `.proxy-env` line parser (`load_env`, duplicated in both
scripts).

No I/O beyond stdin/args and no session access: launching Chromium,
importing cookies, hovering, and screenshotting stay in the Python
scripts, which remain authoritative live. This package exists so the
page-reading rules are unit-testable in isolation; wiring it in is a
separate side-by-side-verified step. It never sees cookie or proxy
credential values — the `env-keys` subcommand prints key names only.

## Equivalence

| Python | Go |
| --- | --- |
| smoke `checks` substring rules + `len(body)` | `ClassifySmokeBody` (code-point length) |
| `load_env()` in both scripts | `ParseEnv` |
| chart pick: below legend, `x > 700`, lowest; else lowest/rightmost | `PickChart` (first-maximal ties, as `max()`) |
| hover `x + w*frac`, `y + h*0.45` | `HoverPoint` |
| `CHART_DAY_FRACS` split + `float()` | `ParseFracs` (extra fields ignored) |
| tooltip regex `帖子…([\d,]+)…回复…([\d,]+)` | `ParseTooltip` / `ParseTooltips` (ordered groups) |
| `ratio` / `target_replies_8x` / `gap_to_8x` | `Ratio` (round-half-even, as `round(x, 2)`) |
| `on_response` capture filter | `ShouldCaptureAPI` |
| `PROXY_SCHEME == "local"` branch | `IsLocalScheme` |

Deliberate differences (hardening, Python unchanged):

- **Zero-post day**: Python's `if result["posts_today"] and ...`
  guard is falsy when posts == 0, silently dropping
  `target_replies_8x`/`gap_to_8x` even when replies were read.
  `Ratio(0, r)` returns target 0, gap `-r`, and a nil ratio.
- A commas-only count group (`帖子\n,\n回复\n5`) crashes Python with
  `ValueError`; `ParseTooltip` skips that match and keeps searching.
  Counts overflowing int64 are skipped the same way.
- Tooltip digits are ASCII `[0-9,]`; Python's `\d` also matches other
  Unicode digits, which the zh-TW tooltip does not render.
- `ParseFracs` returns an error instead of crashing on a missing or
  non-numeric field.
- Non-finite geometry (`NaN`/`±Inf` in `chart`/`hover` args or
  fracs) is a usage error (exit 2): an Inf-y box would always win
  chart picking and a NaN legend would silently disable the legend
  branch. Stdin subcommands cap input at 16 MiB, exit 2 over it.

## CLI

```sh
page-decide-go smoke-checks < body.txt        # JSON checks
page-decide-go tooltip < tooltip.txt          # "posts replies", exit 1 if none
page-decide-go env-keys < .proxy-env          # key names only, never values
page-decide-go chart 800,200 800,300,400,200  # picked box index, -1 if none
page-decide-go ratio 70 402                   # JSON ratio block
page-decide-go capture <url> <content-type> <body-len>
page-decide-go hover 800 300 400 200 0.855
```

## Build / test

```sh
go vet ./...
go test ./...
```

CI's Go step lists modules explicitly and includes
`browser/page-decide-go` (vet + test + build on every push/PR).
