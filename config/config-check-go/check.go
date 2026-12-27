// Command config-check-go validates the platform config files without
// ever printing their values: only field/key names and issue levels are
// reported, so it is safe to run against a filled-in config.json or
// .proxy-env. Exit codes: 0 = no errors (warnings allowed), 1 = at
// least one error-level issue, 2 = usage or read error.
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Issue is one validation finding. Msg never contains config values,
// only field names, route names, or line numbers.
type Issue struct {
	Level string // "error" or "warn"
	Field string
	Msg   string
}

func errIssue(field, msg string) Issue  { return Issue{"error", field, msg} }
func warnIssue(field, msg string) Issue { return Issue{"warn", field, msg} }

// HasErrors reports whether any issue is error-level.
func HasErrors(issues []Issue) bool {
	for _, is := range issues {
		if is.Level == "error" {
			return true
		}
	}
	return false
}

func isPlaceholder(s string) bool {
	return strings.Contains(s, "<") && strings.Contains(s, ">")
}

var knownKeys = map[string]bool{
	"_comment": true, "base_dir": true, "candidate_path": true,
	"cooldown_seconds": true, "default_ok_streak_to_failback": true,
	"fail_strike_to_switch": true, "forwarder": true,
	"install_script": true, "log_path": true, "probe_timeout": true,
	"probe_urls": true, "route_order": true, "routes": true,
	"service_name": true, "state_file": true, "xcli_dir": true,
}

var positiveNumberKeys = []string{
	"probe_timeout", "cooldown_seconds",
}

// Streak thresholds are compared against integer round counters
// (fail_streak / default_ok_streak in failover-check.py), so a
// fractional value like 0.5 silently means "switch on the first
// strike" instead of the configured count. Require whole numbers.
var positiveIntegerKeys = []string{
	"fail_strike_to_switch", "default_ok_streak_to_failback",
}

var placeholderStringKeys = []string{
	"base_dir", "candidate_path", "xcli_dir", "log_path",
	"install_script", "state_file", "service_name",
}

// ValidateConfig checks a config.json document (see ../config.example.json).
func ValidateConfig(data []byte) []Issue {
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil || root == nil {
		return []Issue{errIssue("config", "not a valid JSON object")}
	}
	var issues []Issue

	for k := range root {
		if !knownKeys[k] {
			issues = append(issues, warnIssue(k, "unknown top-level key"))
		}
	}

	// route_order: non-empty, unique, supported routes only, and must
	// include "default" (failover-check.py handles default/taiwan/ur
	// and reads health["default"] unconditionally).
	supportedRoutes := map[string]bool{"default": true, "taiwan": true, "ur": true}
	var order []string
	rawOrder, ok := root["route_order"].([]any)
	if !ok || len(rawOrder) == 0 {
		issues = append(issues, errIssue("route_order", "must be a non-empty array"))
	} else {
		seen := map[string]bool{}
		for _, v := range rawOrder {
			s, isStr := v.(string)
			if !isStr || s == "" {
				issues = append(issues, errIssue("route_order", "entries must be non-empty strings"))
				continue
			}
			if seen[s] {
				issues = append(issues, errIssue("route_order", "duplicate route "+s))
				continue
			}
			seen[s] = true
			if !supportedRoutes[s] {
				issues = append(issues, errIssue("route_order", "unsupported route "+s))
			}
			order = append(order, s)
		}
		if len(order) > 0 && !seen["default"] {
			issues = append(issues, errIssue("route_order", "must include default"))
		}
	}

	// routes: object covering every ordered route; extras warn.
	routes, ok := root["routes"].(map[string]any)
	if !ok {
		issues = append(issues, errIssue("routes", "must be an object"))
	} else {
		inOrder := map[string]bool{}
		for _, name := range order {
			inOrder[name] = true
			if _, present := routes[name]; !present {
				issues = append(issues, errIssue("routes", "missing route "+name))
			}
		}
		for name := range routes {
			if len(order) > 0 && !inOrder[name] {
				issues = append(issues, warnIssue("routes", "route "+name+" not in route_order"))
			}
		}
	}

	// probe_urls: non-empty, https with host.
	rawURLs, ok := root["probe_urls"].([]any)
	if !ok || len(rawURLs) == 0 {
		issues = append(issues, errIssue("probe_urls", "must be a non-empty array"))
	} else {
		for _, v := range rawURLs {
			s, isStr := v.(string)
			if !isStr {
				issues = append(issues, errIssue("probe_urls", "entries must be strings"))
				continue
			}
			u, err := url.Parse(s)
			if err != nil || u.Scheme != "https" || u.Host == "" {
				issues = append(issues, errIssue("probe_urls", "entries must be https URLs with a host"))
			} else if u.User != nil {
				// Probe URLs are passed to curl as argv; embedded
				// credentials would leak into the process list and
				// logs. The value itself is never printed here.
				issues = append(issues, errIssue("probe_urls", "entries must not embed credentials"))
			} else if p := u.Port(); p != "" {
				// url.Parse accepts any numeric port; curl rejects
				// 0 and >65535, so such a probe would fail every
				// round and read as a dead route instead of the
				// config typo it is.
				if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
					issues = append(issues, errIssue("probe_urls", "entries must use a port 1-65535"))
				}
			}
		}
	}

	for _, k := range positiveNumberKeys {
		v, present := root[k]
		if !present {
			issues = append(issues, warnIssue(k, "missing, default applies"))
			continue
		}
		n, isNum := v.(float64)
		if !isNum || n <= 0 {
			issues = append(issues, errIssue(k, "must be a positive number"))
		}
	}

	for _, k := range positiveIntegerKeys {
		v, present := root[k]
		if !present {
			issues = append(issues, warnIssue(k, "missing, default applies"))
			continue
		}
		n, isNum := v.(float64)
		if !isNum || n <= 0 || n != math.Trunc(n) {
			issues = append(issues, errIssue(k, "must be a positive integer"))
		}
	}

	if fw, present := root["forwarder"]; present {
		fwm, isObj := fw.(map[string]any)
		if !isObj {
			issues = append(issues, errIssue("forwarder", "must be an object"))
		} else {
			// Runtime dereferences both fields; a present-but-partial
			// forwarder object crashes instead of using defaults.
			p, hasPort := fwm["port"]
			if !hasPort {
				issues = append(issues, errIssue("forwarder.port", "missing"))
			} else if n, isNum := p.(float64); !isNum || n != float64(int64(n)) || n < 1 || n > 65535 {
				issues = append(issues, errIssue("forwarder.port", "must be an integer 1-65535"))
			}
			h, hasHost := fwm["host"]
			if !hasHost {
				issues = append(issues, errIssue("forwarder.host", "missing"))
			} else if s, isStr := h.(string); !isStr || s == "" {
				issues = append(issues, errIssue("forwarder.host", "must be a non-empty string"))
			}
		}
	}

	for _, k := range placeholderStringKeys {
		v, present := root[k]
		if !present {
			// failover-check.py indexes both unconditionally at
			// startup; missing means a KeyError crash, not a default.
			if k == "candidate_path" || k == "xcli_dir" {
				issues = append(issues, errIssue(k, "missing"))
			}
			continue
		}
		s, isStr := v.(string)
		if !isStr {
			issues = append(issues, errIssue(k, "must be a string"))
		} else if s == "" && (k == "candidate_path" || k == "xcli_dir") {
			issues = append(issues, errIssue(k, "must be a non-empty string"))
		} else if isPlaceholder(s) {
			issues = append(issues, warnIssue(k, "placeholder not filled"))
		}
	}

	sortIssues(issues)
	return issues
}

var requiredEnvKeys = []string{"PROXY_HOST", "PROXY_PORT", "PROXY_USER", "PROXY_PASS"}

// ValidateEnv checks a .proxy-env document (see ../.env.example).
func ValidateEnv(data []byte) []Issue {
	var issues []Issue
	values := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, found := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !found || k == "" {
			issues = append(issues, errIssue("env", fmt.Sprintf("malformed line %d", i+1)))
			continue
		}
		if _, dup := values[k]; dup {
			issues = append(issues, warnIssue(k, "duplicate key"))
		}
		values[k] = strings.TrimSpace(v)
	}
	for _, k := range requiredEnvKeys {
		v, present := values[k]
		if !present || v == "" {
			issues = append(issues, errIssue(k, "missing or empty"))
			continue
		}
		if isPlaceholder(v) {
			issues = append(issues, warnIssue(k, "placeholder not filled"))
		}
	}
	if v, present := values["PROXY_PORT"]; present && v != "" && !isPlaceholder(v) {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			issues = append(issues, errIssue("PROXY_PORT", "must be an integer 1-65535"))
		}
	}
	// SOCKS5 username/password authentication (RFC 1929) prefixes
	// each credential with a one-byte length; forwarder-go rejects
	// >255 bytes at startup, so a config that passes here must not
	// carry one either. Byte length, not rune count. The value
	// itself is never printed.
	for _, k := range []string{"PROXY_USER", "PROXY_PASS"} {
		if v, present := values[k]; present && !isPlaceholder(v) && len(v) > 255 {
			issues = append(issues, errIssue(k, "must be at most 255 bytes"))
		}
	}
	sortIssues(issues)
	return issues
}

func sortIssues(issues []Issue) {
	sort.SliceStable(issues, func(i, j int) bool {
		if issues[i].Level != issues[j].Level {
			return issues[i].Level == "error"
		}
		return issues[i].Field < issues[j].Field
	})
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: config-check-go <config.json|.proxy-env> [...]")
		return 2
	}
	exit := 0
	for _, path := range args {
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read %s: %v\n", path, err)
			return 2
		}
		var issues []Issue
		base := filepath.Base(path)
		switch {
		case strings.HasSuffix(base, ".json"):
			issues = ValidateConfig(data)
		case strings.Contains(base, "env"):
			issues = ValidateEnv(data)
		default:
			fmt.Fprintf(os.Stderr, "unknown file type: %s\n", path)
			return 2
		}
		if len(issues) == 0 {
			fmt.Printf("%s: OK\n", path)
		}
		for _, is := range issues {
			fmt.Printf("%s: %s %s: %s\n", path, is.Level, is.Field, is.Msg)
		}
		if HasErrors(issues) {
			exit = 1
		}
	}
	return exit
}

func main() { os.Exit(run(os.Args[1:])) }
