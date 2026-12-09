#!/usr/bin/env python3
"""Analytics read: hover the Posts/Replies chart bars to read exact daily
values from tooltips, and capture analytics API responses.

READ ONLY: no posts, no likes, no settings changes. Only hovers + reads.
Outputs: tooltip texts + API JSON dumps + screenshot + one JSON line,
all under OUT_DIR (gitignored — never committed).

Configuration (environment, no hardcoded paths or accounts):
  X_HANDLE         the logged-in handle to check for, e.g. @yourhandle
  X_CLI_COOKIES    path to the twikit name->value cookies JSON
                   (default: <repo>/config/cookies.json — never committed)
  CHART_DATE_RE    regex matching the tooltip's date line for "today",
                   e.g. r"12月9日" (default: today's date in "M月D日" form,
                   computed from the local clock)
  CHART_DAY_FRACS  "posts_frac,replies_frac" — horizontal fractions of the
                   chart width where today's blue/green bars sit
                   (default: 0.855,0.895 — rightmost day group)
  ANALYTICS_OUT_DIR where outputs go (default: <repo>/out)

Why hover: the Posts/Replies numbers are not in the DOM text. The chart is
SVG and the values only appear in the hover tooltip, e.g.
"12月9日周三 / 帖子 70 / 回复 402". The GraphQL daily series only goes up
to yesterday, so the tooltip is the only source for today's numbers.

This script only imports cookies — it never saves storage state, never
touches the posting client, never backs anything up. Keepalive is not its
job; see docs/OPERATIONS.md.
"""
import json
import os
import re
import sys
from datetime import datetime, timezone
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
OUT_DIR = Path(os.environ.get("ANALYTICS_OUT_DIR", REPO / "out"))
OUT_DIR.mkdir(parents=True, exist_ok=True)


def load_env(path):
    env = {}
    for line in path.read_text().splitlines():
        line = line.strip()
        if line and "=" in line and not line.startswith("#"):
            k, v = line.split("=", 1)
            env[k.strip()] = v.strip()
    return env


def main():
    handle = os.environ.get("X_HANDLE")
    if not handle:
        print("X_HANDLE is required (e.g. @yourhandle)", file=sys.stderr)
        return 2
    cookies_path = Path(os.environ.get(
        "X_CLI_COOKIES", REPO / "config" / "cookies.json"))

    today = datetime.now().astimezone()
    date_re = os.environ.get(
        "CHART_DATE_RE", rf"{today.month}月{today.day}日")
    fracs = os.environ.get("CHART_DAY_FRACS", "0.855,0.895").split(",")
    posts_frac, replies_frac = float(fracs[0]), float(fracs[1])

    cookies = json.loads(cookies_path.read_text())
    pw_cookies = [
        {"name": n, "value": v, "domain": ".x.com", "path": "/"}
        for n, v in cookies.items()
    ]

    from patchright.sync_api import sync_playwright

    proxy = {"server": "socks5://127.0.0.1:1080"}
    ts = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    api_dir = OUT_DIR / f"analytics_api_{ts}"
    api_dir.mkdir(exist_ok=True)
    url_log = OUT_DIR / f"analytics_urls_{ts}.txt"
    shot = OUT_DIR / f"analytics_hover_{ts}.png"
    result = {
        "ts_utc": ts,
        "tooltips": {},
        "api_files": [],
        "posts_today": None,
        "replies_today": None,
        "screenshot": str(shot),
    }
    api_n = [0]

    with sync_playwright() as p:
        browser = p.chromium.launch(
            headless=False,
            args=["--no-sandbox", "--disable-dev-shm-usage"],
        )
        ctx = browser.new_context(
            proxy=proxy,
            timezone_id="Asia/Taipei",
            locale="zh-TW",
            viewport={"width": 1440, "height": 900},
            user_agent=(
                "Mozilla/5.0 (Windows NT 10.0; Win64; x64) "
                "AppleWebKit/537.36 (KHTML, like Gecko) "
                "Chrome/139.0.0.0 Safari/537.36"
            ),
        )
        ctx.add_cookies(pw_cookies)
        page = ctx.new_page()

        def on_response(resp):
            try:
                url = resp.url
                with open(url_log, "a") as f:
                    f.write(
                        f"{resp.status} "
                        f"{resp.headers.get('content-type', '')} {url}\n"
                    )
                if ("graphql" in url or "analytics" in url
                        or "/i/api/" in url):
                    ct = resp.headers.get("content-type", "")
                    if "json" in ct:
                        body = resp.text()
                        if len(body) > 200 and len(body) < 2_000_000:
                            api_n[0] += 1
                            fn = api_dir / f"resp_{api_n[0]:02d}.json"
                            fn.write_text(
                                json.dumps(
                                    {"url": url, "body": body},
                                    ensure_ascii=False,
                                ),
                                encoding="utf-8",
                            )
                            result["api_files"].append(str(fn))
            except Exception:
                pass

        page.on("response", on_response)
        try:
            page.goto(
                "https://x.com/i/account_analytics",
                wait_until="domcontentloaded",
                timeout=90000,
            )
            # wait for the charts to actually render, not just the skeleton:
            # the Posts/Replies legend button appears only with the chart
            try:
                page.locator('button[aria-label="回复"]').first.wait_for(
                    state="visible", timeout=90000
                )
            except Exception:
                page.wait_for_timeout(20000)
            page.wait_for_timeout(5000)
            # find the Posts/Replies chart SVG: the panel whose legend has the
            # 回复 button; its chart sits below the legend in the right column
            legend = page.locator('button[aria-label="回复"]').first
            legend_box = legend.bounding_box()
            print("legend box:", json.dumps(legend_box), file=sys.stderr)
            boxes = page.locator("svg").evaluate_all(
                "els => els.filter(e => { const r = e.getBoundingClientRect();"
                " return r.width > 300 && r.height > 120; })"
                ".map(e => { const r = e.getBoundingClientRect();"
                " return {x: r.x, y: r.y, w: r.width, h: r.height}; })"
            )
            print("chart svg boxes:", json.dumps(boxes), file=sys.stderr)
            chart = None
            if legend_box:
                # chart below the legend, right column
                cands = [
                    b for b in boxes
                    if b["y"] > legend_box["y"] and b["x"] > 700
                ]
                if cands:
                    chart = max(cands, key=lambda b: b["y"])
            if chart is None and boxes:
                chart = max(boxes, key=lambda b: (b["y"], b["x"]))
            print("picked chart:", json.dumps(chart), file=sys.stderr)
            if chart:
                # today is the rightmost day group; blue (posts) bar sits
                # just left of group center, green (replies) just right
                for name, frac in [("posts_blue", posts_frac),
                                   ("replies_green", replies_frac)]:
                    x = chart["x"] + chart["w"] * frac
                    y = chart["y"] + chart["h"] * 0.45
                    page.mouse.move(x, y)
                    page.wait_for_timeout(1500)
                    body = page.locator("body").inner_text(timeout=10000)
                    for line in body.splitlines():
                        if re.search(date_re, line) and (
                            "帖子" in line or "回复" in line
                        ):
                            result["tooltips"].setdefault(name, []).append(
                                line.strip()
                            )
                    tips = page.locator(
                        '[role="tooltip"], [class*="tooltip"],'
                        ' [class*="Tooltip"]'
                    ).all_inner_texts()
                    for t in tips:
                        if t.strip():
                            result["tooltips"].setdefault(
                                f"{name}_node", []
                            ).append(t.strip())
                    page.screenshot(
                        path=str(OUT_DIR / f"analytics_hover_{ts}_{name}.png"),
                        full_page=False,
                    )
                    print(f"hover {name}:",
                          json.dumps(result["tooltips"].get(name, []),
                                     ensure_ascii=False),
                          file=sys.stderr)
                # final hover on today (rightmost), then screenshot
                page.mouse.move(
                    chart["x"] + chart["w"] * replies_frac,
                    chart["y"] + chart["h"] * 0.45,
                )
                page.wait_for_timeout(1200)
            # parse today's Posts/Replies out of the tooltip texts:
            # "12月9日周三\n帖子\n70\n回复\n402"
            for key, lines in result["tooltips"].items():
                for t in lines:
                    m = re.search(
                        r"帖子\s*\n?\s*([\d,]+)\s*\n?\s*回复\s*\n?\s*([\d,]+)",
                        t,
                    )
                    if m:
                        result["posts_today"] = int(m.group(1).replace(",", ""))
                        result["replies_today"] = int(
                            m.group(2).replace(",", "")
                        )
                        break
                if result["posts_today"] is not None:
                    break
            if result["posts_today"] and result["replies_today"] is not None:
                p = result["posts_today"]
                r = result["replies_today"]
                result["ratio"] = round(r / p, 2) if p else None
                result["target_replies_8x"] = p * 8
                result["gap_to_8x"] = p * 8 - r
            page.screenshot(path=str(shot), full_page=False)
            print(json.dumps(result, indent=2, ensure_ascii=False))
        finally:
            ctx.close()
            browser.close()

    (OUT_DIR / "analytics_results.jsonl").open("a").write(
        json.dumps(result, ensure_ascii=False) + "\n"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
