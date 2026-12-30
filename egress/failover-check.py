#!/usr/bin/env python3
"""Egress auto-failover: default egress -> residential SOCKS5 -> backup HTTPS proxy.

One idea: when the network breaks, the platform switches itself. No human
in the loop, no repeated manual repair.

Rules (fixed 2026-12-09, proven live the same day):
- Each round probes every route: curl x.com + github, 15 s timeout each.
  HTTP 200 counts as up; 000/timeout/403/429/226 count as down, with the
  reason recorded.
- The current route must fail 2 rounds in a row before switching. A single
  jitter (one 000) never switches.
- Switching rewrites the client's proxy setting to follow the new route,
  then immediately verifies the new route with a real read (timeline).
- Failback: when off the primary route and the primary has been healthy
  for 3 straight rounds, switch back automatically.
- Every round (not only when switching), confirm the local forwarder is
  listening on 127.0.0.1:1080 and still managed by its systemd service;
  an unmanaged listener (unit wiped by an environment replacement) is
  migrated back under systemd, a dead one is restarted/reinstalled, and
  a detached fallback process is the last resort. Checking only at
  switch time let a dead forwarder silently disable the backup route
  while the current route stayed healthy (field fix 2026-12-12).
- The backup proxy address is read fresh from a candidate file every
  round, never hardcoded; credential material (token subdomains, auth
  values) never enters logs — only a token-free label.
- On 429/226/403/ConnectTimeout during verification: roll back to the
  previous route, cool down for 1 hour, do not push through it.
- Healthy rounds only write to the log, never alert. Switches, failed
  verifications with rollback, and all-routes-down are the only alerts
  (all-down alerts once until recovery).

Everything deployment-specific lives in config/config.json (see
config/config.example.json). No addresses, credentials, or absolute
operator paths are hardcoded here. Override the config path with
--config or the FAILOVER_CONFIG environment variable.

State: failover-state.json next to the config (fail streaks, primary
healthy streak, all-down already-reported flag, rate-limit cooldown).
Log: one line per probe/switch, path from config.

Usage:
  failover-check.py                          normal round (for cron)
  failover-check.py --force-route taiwan|ur|default
                                             manually force a route and
                                             verify it (end-to-end test)
  FAILOVER_TEST_FAIL_ROUTE=default failover-check.py
                                             test hook: pretend the named
                                             routes fail this round, to
                                             verify the 2-strikes rule
                                             without touching the network
"""
import argparse
import json
import os
import socket
import subprocess
import sys
import time
from datetime import datetime, timezone

# Config resolution: --config flag > FAILOVER_CONFIG env > config/config.json
# relative to the repository root (parent of egress/).
HERE = os.path.dirname(os.path.abspath(__file__))
DEFAULT_CONFIG = os.path.join(os.path.dirname(HERE), "config", "config.json")


def load_config(path):
    with open(path) as f:
        cfg = json.load(f)
    cfg.setdefault("probe_urls", ["https://x.com/", "https://github.com"])
    cfg.setdefault("probe_timeout", 15)
    cfg.setdefault("fail_strike_to_switch", 2)
    cfg.setdefault("default_ok_streak_to_failback", 3)
    cfg.setdefault("route_order", ["default", "taiwan", "ur"])
    cfg.setdefault("cooldown_seconds", 3600)
    cfg.setdefault("forwarder", {"host": "127.0.0.1", "port": 1080})
    cfg.setdefault("service_name", "socks5-forwarder.service")
    cfg.setdefault("install_script", os.path.join(HERE, "install-service.sh"))
    return cfg


# Test hook: comma-separated route names; this round those routes' probes
# are recorded as failed without touching the real network.
TEST_FAIL_ROUTES = set(
    r.strip() for r in os.environ.get("FAILOVER_TEST_FAIL_ROUTE", "").split(",") if r.strip()
)


class Failover:
    def __init__(self, cfg):
        self.cfg = cfg
        self.base = os.path.expanduser(cfg.get("base_dir", HERE))
        self.xcli_dir = os.path.expanduser(cfg["xcli_dir"])
        self.config_path = os.path.join(self.xcli_dir, "config.json")
        self.candidate_path = os.path.expanduser(cfg["candidate_path"])
        self.state_path = os.path.join(self.base, cfg.get("state_file", "failover-state.json"))
        self.log_path = os.path.expanduser(cfg.get("log_path", os.path.join(self.base, "x-failover.log")))
        self.routes = cfg["route_order"]
        self.routes_cfg = cfg.get("routes", {})

    def now(self):
        return datetime.now(timezone.utc).astimezone().strftime("%Y-%m-%d %H:%M:%S %Z")

    def log(self, msg):
        line = f"{self.now()} {msg}"
        print(line, flush=True)
        try:
            with open(self.log_path, "a") as f:
                f.write(line + "\n")
        except OSError as e:
            print(f"{self.now()} WARN log write failed: {e}", flush=True)

    # -- state ---------------------------------------------------------
    def load_state(self):
        try:
            with open(self.state_path) as f:
                st = json.load(f)
            st.setdefault("fail_streak", {r: 0 for r in self.routes})
            st.setdefault("default_ok_streak", 0)
            st.setdefault("all_down_reported", False)
            return st
        except (OSError, ValueError):
            return {"fail_streak": {r: 0 for r in self.routes},
                    "default_ok_streak": 0, "all_down_reported": False}

    def save_state(self, st):
        tmp = self.state_path + ".tmp"
        with open(tmp, "w") as f:
            json.dump(st, f, indent=2)
        os.replace(tmp, self.state_path)

    # -- client config ---------------------------------------------------
    def read_config(self):
        with open(self.config_path) as f:
            return json.load(f)

    def write_config(self, cfg):
        tmp = self.config_path + ".tmp"
        with open(tmp, "w") as f:
            json.dump(cfg, f, indent=4)
            f.write("\n")
        os.replace(tmp, self.config_path)

    def current_route_from_config(self, cfg):
        proxy = cfg.get("proxy")
        if not proxy:
            return "default"
        if proxy.startswith("socks5://127.0.0.1:1080"):
            return "taiwan"
        return "ur"

    # -- routes ------------------------------------------------------------
    def ur_proxy_url(self):
        """Read the newest candidate every time. Returns (url, log-safe label).

        The label carries only a token-free edge name, port, and exit IPs —
        never the token subdomain or any credential value.
        """
        with open(self.candidate_path) as f:
            cand = json.load(f)
        proxy = cand["proxy"]
        url = proxy["https_proxy_url"]
        host = proxy.get("proxy_host", "?")  # token-free hostname, log-safe
        edge = host.split(".")[0] if host else "?"
        label = f"ur:{edge}:{proxy.get('https_proxy_port', '?')} exit={','.join(cand.get('ips', []))}"
        return url, label

    def forwarder_alive(self):
        fw = self.cfg["forwarder"]
        try:
            with socket.create_connection((fw["host"], fw["port"]), timeout=3):
                return True
        except OSError:
            return False

    def _service_active(self):
        try:
            r = subprocess.run(["systemctl", "is-active", self.cfg["service_name"]],
                               capture_output=True, text=True, timeout=15)
            return r.stdout.strip() == "active"
        except Exception:
            return False

    def _kill_unmanaged_listener(self):
        """Kill only the exact PID listening on the forwarder port, and
        only after verifying its cmdline is the forwarder script.
        Never pattern-kill."""
        fw = self.cfg["forwarder"]
        try:
            r = subprocess.run(["ss", "-ltnp"], capture_output=True, text=True, timeout=15)
            for line in r.stdout.splitlines():
                if f"{fw['host']}:{fw['port']}" in line and "pid=" in line:
                    pid = int(line.split("pid=")[1].split(",")[0])
                    with open(f"/proc/{pid}/cmdline", "rb") as f:
                        cmd = f.read().decode(errors="ignore")
                    if "socks5_forward.py" in cmd:
                        self.log(f"FORWARDER port {fw['port']} held by unmanaged "
                                 f"pid={pid}, stopping it to migrate back to systemd")
                        os.kill(pid, 15)
                        time.sleep(2)
                        return True
        except Exception as e:
            self.log(f"FORWARDER unmanaged-listener cleanup failed: {type(e).__name__}")
        return False

    def ensure_forwarder(self):
        """Confirm the forwarder is alive AND systemd-managed, every round.

        Returns True = usable, False = skip the residential route.
        """
        svc = self.cfg["service_name"]
        unit_path = os.path.join("/etc/systemd/system", svc)
        unit_exists = os.path.exists(unit_path)
        if self.forwarder_alive() and unit_exists and self._service_active():
            return True
        if self.forwarder_alive():
            # Alive but unmanaged: environment replacement wiped /etc and
            # something relaunched it detached. Migrate back under systemd
            # so the next replacement does not silently kill the backup.
            self.log("FORWARDER alive but unit missing/service inactive, "
                     "migrating back to systemd")
            self._kill_unmanaged_listener()
        if not self.forwarder_alive():
            if unit_exists:
                self.log(f"FORWARDER {self.cfg['forwarder']['port']} not listening, "
                         f"systemctl restart {svc}")
                subprocess.run(["systemctl", "restart", svc],
                               capture_output=True, timeout=60)
                time.sleep(3)
            if not self.forwarder_alive():
                self.log("FORWARDER still down, reinstalling via install-service.sh")
                r = subprocess.run([self.cfg["install_script"]],
                                   capture_output=True, text=True, timeout=120)
                time.sleep(2)
                if not self.forwarder_alive():
                    self.log(f"FORWARDER reinstall failed (install exit={r.returncode}), "
                             "detached fallback launch")
                    try:
                        with open(os.path.join(HERE, "forwarder.log"), "ab") as lf:
                            subprocess.Popen(
                                ["python3", "-u", os.path.join(HERE, "socks5_forward.py")],
                                cwd=HERE, stdout=lf, stderr=lf,
                                start_new_session=True, close_fds=True)
                        time.sleep(3)
                    except Exception as e:
                        self.log(f"FORWARDER fallback launch failed: {type(e).__name__}")
        ok = self.forwarder_alive()
        self.log(f"FORWARDER ensure result: {'listening' if ok else 'still down'} "
                 f"unit={'present' if os.path.exists(unit_path) else 'missing'} "
                 f"service={'active' if self._service_active() else 'inactive'}")
        return ok

    def probe_route(self, route):
        """Probe one route: each probe URL once. Returns (ok, detail)."""
        if route in TEST_FAIL_ROUTES:
            return False, "TEST-HOOK forced fail"
        timeout = self.cfg["probe_timeout"]
        if route == "default":
            proxy_args, label = [], "default egress (env proxy)"
        elif route == "taiwan":
            fw = self.cfg["forwarder"]
            proxy_args = ["--proxy", f"socks5h://{fw['host']}:{fw['port']}"]
            label = f"taiwan socks5h://{fw['host']}:{fw['port']}"
        elif route == "ur":
            try:
                url, ulabel = self.ur_proxy_url()
            except (OSError, ValueError, KeyError) as e:
                return False, f"candidate read failed: {e}"
            proxy_args, label = ["--proxy", url], ulabel
        else:
            return False, f"unknown route {route}"

        results = []
        for url in self.cfg["probe_urls"]:
            try:
                r = subprocess.run(
                    ["curl", "-s", "-o", "/dev/null", "-w", "%{http_code} %{time_total}",
                     "--max-time", str(timeout)] + proxy_args + [url],
                    capture_output=True, text=True, timeout=timeout + 5)
                code, secs = r.stdout.strip().split()
                ok = code == "200"
                results.append((url, ok, code, secs))
            except (subprocess.TimeoutExpired, ValueError):
                results.append((url, False, "000/timeout", "?"))
        ok = all(x[1] for x in results)
        detail = f"{label} | " + ", ".join(
            f"{u.split('/')[2]}:{'OK ' + c + ' ' + s + 's' if o else 'FAIL ' + c}" for u, o, c, s in results)
        return ok, detail

    # -- verification ------------------------------------------------------
    def _timeline_outcome(self, out, returncode):
        """Judge one timeline read. Returns (ok, summary, hit_hard_limit).

        Key: tweet text itself can contain numbers like 403/226, so only
        "no tweet content AND error markers present" counts as hitting a
        limit. Real tweet links + exit 0 means the route works.
        """
        out = out.strip()
        has_tweets = "https://x.com/" in out
        if returncode == 0 and out and has_tweets:
            return True, f"timeline OK ({len(out)} chars)", False
        if not out:
            return False, "timeline empty output", False
        err_markers = ["Traceback", "Forbidden", "Unauthorized", "Too Many Requests",
                       "rate limit", "Rate limit", "HTTP 403", "HTTP 429", "HTTP 401",
                       "status code 403", "status code 429", "status 403", "status 429",
                       "CouldNotTweet", "ConnectTimeout", "Server disconnected"]
        hard_markers = ["Forbidden", "Too Many Requests", "rate limit", "Rate limit",
                        "HTTP 403", "HTTP 429", "status code 403", "status code 429",
                        "status 403", "status 429", "CouldNotTweet"]
        if any(m in out for m in err_markers):
            hard = any(m in out for m in hard_markers)
            snippet = out[-200:].replace("\n", " ")
            return False, f"timeline error: {snippet}", hard
        return False, f"timeline exit={returncode} unexpected output: {out[-200:]}", False

    def _run_timeline_once(self):
        r = subprocess.run(
            [os.path.join(self.xcli_dir, "run.sh"), "scripts/x_read.py", "timeline", "--count", "3"],
            cwd=self.xcli_dir, capture_output=True, text=True, timeout=120,
            env={k: v for k, v in os.environ.items() if k not in ("NO_PROXY", "no_proxy")})
        return r.returncode, r.stdout + r.stderr

    def verify_timeline(self):
        """Verify the new route with a real timeline read after switching."""
        try:
            rc, out = self._run_timeline_once()
        except subprocess.TimeoutExpired:
            return False, "timeline timed out after 120s", False
        ok, summary, hard = self._timeline_outcome(out, rc)
        if ok:
            return True, summary, False
        if "empty output" in summary:
            # X occasionally serves an empty page (seen twice live, exit 0,
            # normal again on retry) — one retry after 60 s, then judge.
            time.sleep(60)
            try:
                rc2, out2 = self._run_timeline_once()
            except subprocess.TimeoutExpired:
                return False, "timeline retry timed out after 120s", False
            ok2, summary2, hard2 = self._timeline_outcome(out2, rc2)
            if ok2:
                return True, "timeline OK (first read empty, retry after 60s OK)", False
            return False, "timeline empty twice (possible transient X empty page), verification failed", False
        return ok, summary, hard

    # -- switching ---------------------------------------------------------
    def set_route(self, route):
        """Rewrite the client proxy setting to follow the route."""
        cfg = self.read_config()
        if route == "default":
            cfg["proxy"] = None
            desc = "proxy=null (default egress)"
        elif route == "taiwan":
            fw = self.cfg["forwarder"]
            cfg["proxy"] = f"socks5://{fw['host']}:{fw['port']}"
            desc = f"proxy=socks5://{fw['host']}:{fw['port']}"
        elif route == "ur":
            url, label = self.ur_proxy_url()
            cfg["proxy"] = url
            desc = "proxy=https://<redacted-token>@<candidate-host>"
        self.write_config(cfg)
        return desc

    def switch_to(self, target, reason, state):
        """Switch routes + verify. Returns (RESULT, detail).

        On verification hitting a hard limit, rolls back to the previous
        route and cools down for 1 hour instead of pushing through.
        """
        cfg_before = self.read_config()
        prev = self.current_route_from_config(cfg_before)
        if target == "taiwan" and not self.ensure_forwarder():
            return "no-switch", f"residential forwarder unavailable, staying on {prev} this round"
        desc = self.set_route(target)
        self.log(f"SWITCH {prev} -> {target} ({reason}), config {desc}")
        ok, summary, hard_limit = self.verify_timeline()
        if ok:
            state["fail_streak"] = {r: 0 for r in self.routes}
            state["default_ok_streak"] = 0
            state["all_down_reported"] = False
            self.log(f"SWITCH-OK {target}: {summary}")
            return "switched", f"switched from {prev} to {target} ({reason}). {summary}"
        self.log(f"SWITCH-VERIFY-FAIL {target}: {summary}, rolling back to {prev}")
        self.write_config(cfg_before)
        if hard_limit:
            state["hard_limit_cooldown_until"] = time.time() + self.cfg["cooldown_seconds"]
            return "switched-verify-blocked", (
                f"timeline hit a hard limit after switching to {target}, rolled back to {prev}, "
                f"no further switch attempts for 1 hour. {summary}")
        return "switched-verify-failed", (
            f"timeline verification failed after switching to {target}, rolled back to {prev}. {summary}")

    # -- main round ----------------------------------------------------------
    def run(self, force_route=None):
        state = self.load_state()
        cfg = self.read_config()
        current = self.current_route_from_config(cfg)
        self.log(f"ROUND start current={current}" + (f" force={force_route}" if force_route else ""))

        # Forwarder self-heal runs every round, not only on switch:
        # otherwise a dead backup stays invisible while current is healthy.
        self.ensure_forwarder()

        if force_route:
            target = force_route
            if target == current:
                ok, summary, _ = self.verify_timeline()
                self.log(f"FORCE already on {target}: {summary}")
                print(f"RESULT: no-switch already-on-{target} | {summary}")
                return 0
            result, detail = self.switch_to(target, "manual force", state)
            self.save_state(state)
            self.log(f"ROUND end RESULT={result}")
            print(f"RESULT: {result} | {detail}")
            return 0

        # 1. Probe every route.
        health = {}
        for route in self.routes:
            ok, detail = self.probe_route(route)
            health[route] = ok
            self.log(f"PROBE {detail}")

        # 2. Update counters.
        for route in self.routes:
            if health[route]:
                state["fail_streak"][route] = 0
            else:
                state["fail_streak"][route] += 1
        if health["default"]:
            state["default_ok_streak"] += 1
        else:
            state["default_ok_streak"] = 0
        # Any healthy route ends the all-down episode: clear the
        # alert-once flag so the next episode alerts again.
        if any(health.values()):
            state["all_down_reported"] = False

        # 3. Current route healthy: only consider auto-failback to primary.
        if health[current]:
            if current != "default" and state["default_ok_streak"] >= self.cfg["default_ok_streak_to_failback"]:
                result, detail = self.switch_to(
                    "default",
                    f"primary healthy for {state['default_ok_streak']} straight rounds, auto-failback",
                    state)
                self.save_state(state)
                self.log(f"ROUND end RESULT={result}")
                print(f"RESULT: {result} | {detail}")
                return 0
            self.save_state(state)
            self.log(f"ROUND end healthy current={current} "
                     f"fail_streak={state['fail_streak']} default_ok_streak={state['default_ok_streak']}")
            print(f"RESULT: healthy | current={current} all-probes-ok="
                  f"{all(health.values())} default_ok_streak={state['default_ok_streak']}")
            return 0

        # 4. Current route failing.
        streak = state["fail_streak"][current]
        self.log(f"FAIL current={current} failing {streak} straight rounds "
                 f"({self.cfg['fail_strike_to_switch']} to switch)")
        if streak < self.cfg["fail_strike_to_switch"]:
            self.save_state(state)
            self.log("ROUND end no-switch (below strike threshold)")
            print(f"RESULT: healthy-degraded | current={current} fail_streak={streak} below threshold, no switch")
            return 0

        # 5. Threshold met: find the next healthy route by priority.
        cooldown_until = state.get("hard_limit_cooldown_until", 0)
        if cooldown_until and time.time() < cooldown_until:
            self.save_state(state)
            self.log(f"ROUND end no-switch (hard-limit cooldown, {int(cooldown_until - time.time())}s left)")
            print("RESULT: healthy-degraded | hard-limit cooldown active, no switch this round")
            return 0
        for target in self.routes:
            if target != current and health[target]:
                result, detail = self.switch_to(
                    target, f"current route failed {streak} straight rounds", state)
                self.save_state(state)
                self.log(f"ROUND end RESULT={result}")
                print(f"RESULT: {result} | {detail}")
                return 0

        # 6. All routes down.
        self.save_state(state)
        if not state["all_down_reported"]:
            state["all_down_reported"] = True
            self.save_state(state)
            self.log("ROUND end ALL-DOWN all routes failed probes, alerting once")
            print("RESULT: all-down | all route probes failed (x.com+github), needs a human")
        else:
            self.log("ROUND end ALL-DOWN (already alerted, log only)")
            print("RESULT: all-down-reported | all routes still down, already alerted, not repeating")
        return 0


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--config", default=None,
                    help="path to config.json (default: FAILOVER_CONFIG or config/config.json)")
    ap.add_argument("--force-route", choices=["default", "taiwan", "ur"],
                    help="force-switch to a route and verify it (end-to-end test)")
    args = ap.parse_args()

    cfg_path = args.config or os.environ.get("FAILOVER_CONFIG") or DEFAULT_CONFIG
    cfg = load_config(cfg_path)
    return Failover(cfg).run(force_route=args.force_route)


if __name__ == "__main__":
    sys.exit(main())
