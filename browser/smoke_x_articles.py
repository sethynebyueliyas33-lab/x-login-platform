#!/usr/bin/env python3
"""Smoke test: open the X Articles composer via the residential exit in a
headful patchright Chromium, with the operator's cookies imported.

VERIFY ONLY: no publish click, no draft content typed, no account settings
changed. A screenshot + one JSON result line are the only outputs.

Configuration (environment, no hardcoded paths or accounts):
  X_HANDLE         the logged-in handle to check for, e.g. @yourhandle
  X_CLI_COOKIES    path to the twikit name->value cookies JSON
                   (default: <repo>/config/cookies.json — never committed)
  PROXY_ENV_FILE   path to the upstream proxy env file (0600)
                   (default: <repo>/egress/.proxy-env — never committed)
  PROXY_SCHEME     local (default, via the 127.0.0.1:1080 forwarder) |
                   http | socks5 (see README: http/socks5 are known-bad
                   for Chromium, kept only for diagnosis)
  STORAGE_STATE_OUT path to write the refreshed browser storage state
                   (default: <repo>/config/storage_state.json — never
                   committed). Written only after a logged-in check passes,
                   so the real publish flow can load it first and fall back
                   to the cookies import when it is missing or stale.
  SMOKE_OUT_DIR    where screenshots + results.jsonl go (default: ./out)

Security: proxy credentials come from the env file, cookies from the
cookies file. No credential values are printed or written to the results
file — and the exit IP is never recorded either.
"""
import json
import os
import sys
from datetime import datetime, timezone
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
OUT_DIR = Path(os.environ.get("SMOKE_OUT_DIR", REPO / "out"))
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
    proxy_env_path = Path(os.environ.get(
        "PROXY_ENV_FILE", REPO / "egress" / ".proxy-env"))
    storage_state_path = Path(os.environ.get(
        "STORAGE_STATE_OUT", REPO / "config" / "storage_state.json"))

    env = load_env(proxy_env_path)
    cookies = json.loads(cookies_path.read_text())
    pw_cookies = [
        {"name": n, "value": v, "domain": ".x.com", "path": "/"}
        for n, v in cookies.items()
    ]

    from patchright.sync_api import sync_playwright

    scheme = os.environ.get("PROXY_SCHEME", "local")
    if scheme == "local":
        # No-auth SOCKS5 on loopback -> socks5_forward.py -> upstream auth SOCKS5
        proxy = {"server": "socks5://127.0.0.1:1080"}
    else:
        proxy = {
            "server": f"{scheme}://{env['PROXY_HOST']}:{env['PROXY_PORT']}",
            "username": env["PROXY_USER"],
            "password": env["PROXY_PASS"],
        }

    ts = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    shot = OUT_DIR / f"smoke_compose_articles_{ts}.png"
    result = {
        "ts_utc": ts,
        "proxy_scheme": scheme,
        "url": None,
        "title": None,
        "http_status": None,
        "checks": {},
        "screenshot": str(shot),
    }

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
        try:
            resp = page.goto(
                "https://x.com/compose/articles",
                wait_until="domcontentloaded",
                timeout=90000,
            )
            result["http_status"] = resp.status if resp else None
            # let the SPA boot + any guard settle; wait for the articles UI
            try:
                page.get_by_role("button", name="撰写").first.wait_for(
                    timeout=30000
                )
            except Exception:
                page.wait_for_timeout(15000)
            page.wait_for_timeout(5000)
            result["url"] = page.url
            result["title"] = page.title()
            body = page.locator("body").inner_text(timeout=10000)
            low = body.lower()
            result["checks"] = {
                # sidebar profile block; inner_text() misses it, so use locator
                "logged_in_handle": page.get_by_text(
                    handle, exact=False
                ).count() > 0,
                "login_wall": ("log in to x" in low) or ("sign up" in low and "log in" in low),
                "forbidden_403": "403" in low or "forbidden" in low,
                "error_page": "something went wrong" in low,
                # articles list page: compose button + drafts dropdown
                "articles_ui": ("撰写" in body) and ("草稿" in body),
                "editor_title_field": ("title" in low),
                "editor_cover_button": ("cover" in low),
                "body_len": len(body),
            }
            page.screenshot(path=str(shot), full_page=False)
            print(json.dumps(result, indent=2, ensure_ascii=False))
            # Keep the login session warm across runs: persist the browser's
            # storage state after a successful logged-in check.
            if result["checks"].get("logged_in_handle"):
                ctx.storage_state(path=str(storage_state_path))
        finally:
            ctx.close()
            browser.close()

    (OUT_DIR / "results.jsonl").open("a").write(
        json.dumps(result, ensure_ascii=False) + "\n"
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
