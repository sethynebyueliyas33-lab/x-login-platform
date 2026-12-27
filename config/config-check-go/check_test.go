package main

import (
	"strings"
	"testing"
)

const validConfig = `{
  "base_dir": "/srv/platform/egress",
  "candidate_path": "/srv/candidate.json",
  "cooldown_seconds": 3600,
  "default_ok_streak_to_failback": 3,
  "fail_strike_to_switch": 2,
  "forwarder": {"host": "127.0.0.1", "port": 1080},
  "install_script": "/srv/platform/egress/install-service.sh",
  "log_path": "/srv/failover.log",
  "probe_timeout": 15,
  "probe_urls": ["https://x.com/", "https://github.com:443"],
  "route_order": ["default", "taiwan", "ur"],
  "routes": {"default": {}, "taiwan": {}, "ur": {}},
  "service_name": "socks5-forwarder.service",
  "state_file": "failover-state.json",
  "xcli_dir": "/srv/x-cli"
}`

func levels(issues []Issue) (errs, warns int) {
	for _, is := range issues {
		if is.Level == "error" {
			errs++
		} else {
			warns++
		}
	}
	return
}

func TestValidateConfigValid(t *testing.T) {
	issues := ValidateConfig([]byte(validConfig))
	if len(issues) != 0 {
		t.Fatalf("valid config: got %v", issues)
	}
}

func TestValidateConfigErrors(t *testing.T) {
	cases := map[string]string{
		"not json":          `{`,
		"array root":        `[]`,
		"empty order":       `{"route_order": [], "routes": {}, "probe_urls": ["https://x.com"]}`,
		"dup route":         `{"route_order": ["a","a"], "routes": {"a":{}}, "probe_urls": ["https://x.com"]}`,
		"missing route":     `{"route_order": ["a","b"], "routes": {"a":{}}, "probe_urls": ["https://x.com"]}`,
		"http probe":        `{"route_order": ["a"], "routes": {"a":{}}, "probe_urls": ["http://x.com"]}`,
		"no probe urls":     `{"route_order": ["a"], "routes": {"a":{}}}`,
		"zero cooldown":     `{"route_order": ["a"], "routes": {"a":{}}, "probe_urls": ["https://x.com"], "cooldown_seconds": 0}`,
		"string timeout":    `{"route_order": ["a"], "routes": {"a":{}}, "probe_urls": ["https://x.com"], "probe_timeout": "15"}`,
		"port too big":      `{"route_order": ["a"], "routes": {"a":{}}, "probe_urls": ["https://x.com"], "forwarder": {"port": 70000}}`,
		"port fractional":   `{"route_order": ["a"], "routes": {"a":{}}, "probe_urls": ["https://x.com"], "forwarder": {"port": 1080.5}}`,
		"empty host":        `{"route_order": ["a"], "routes": {"a":{}}, "probe_urls": ["https://x.com"], "forwarder": {"host": ""}}`,
		"numeric path":      `{"route_order": ["a"], "routes": {"a":{}}, "probe_urls": ["https://x.com"], "xcli_dir": 42}`,
		"missing paths":     `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://x.com"]}`,
		"empty xcli_dir":    `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://x.com"], "candidate_path": "/c.json", "xcli_dir": ""}`,
		"forwarder empty":   `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://x.com"], "candidate_path": "/c.json", "xcli_dir": "/x", "forwarder": {}}`,
		"forwarder nohost":  `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://x.com"], "candidate_path": "/c.json", "xcli_dir": "/x", "forwarder": {"port": 1080}}`,
		"unsupported route": `{"route_order": ["default","mars"], "routes": {"default":{},"mars":{}}, "probe_urls": ["https://x.com"], "candidate_path": "/c.json", "xcli_dir": "/x"}`,
		"no default route":  `{"route_order": ["taiwan","ur"], "routes": {"taiwan":{},"ur":{}}, "probe_urls": ["https://x.com"], "candidate_path": "/c.json", "xcli_dir": "/x"}`,
		"fractional strike": `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://x.com"], "candidate_path": "/c.json", "xcli_dir": "/x", "fail_strike_to_switch": 0.5}`,
		"fractional streak": `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://x.com"], "candidate_path": "/c.json", "xcli_dir": "/x", "default_ok_streak_to_failback": 2.5}`,
		"probe credentials": `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://user:pass@example.com/"], "candidate_path": "/c.json", "xcli_dir": "/x"}`,
		"probe port big":    `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://example.com:99999/"], "candidate_path": "/c.json", "xcli_dir": "/x"}`,
		"probe port 0":      `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://example.com:0/"], "candidate_path": "/c.json", "xcli_dir": "/x"}`,
	}
	for name, doc := range cases {
		errs, _ := levels(ValidateConfig([]byte(doc)))
		if errs == 0 {
			t.Errorf("%s: expected error, got none", name)
		}
	}
}

func TestValidateConfigWarns(t *testing.T) {
	doc := `{"route_order": ["default"], "routes": {"default":{}, "extra":{}}, "probe_urls": ["https://x.com"],
	         "candidate_path": "<PATH_TO_CANDIDATE>", "xcli_dir": "/srv/x-cli", "bogus_key": 1}`
	issues := ValidateConfig([]byte(doc))
	errs, warns := levels(issues)
	if errs != 0 {
		t.Fatalf("expected warns only, got %v", issues)
	}
	// extra route + placeholder + unknown key + 4 missing numbers
	if warns != 7 {
		t.Fatalf("warns = %d, want 7: %v", warns, issues)
	}
	for _, is := range issues {
		if strings.Contains(is.Msg, "<PATH") {
			t.Fatalf("value leaked into issue: %v", is)
		}
	}
}

const validEnv = "# comment\nPROXY_HOST=proxy.example\nPROXY_PORT=1080\nPROXY_USER=u\nPROXY_PASS=p\n"

func TestValidateEnvValid(t *testing.T) {
	if issues := ValidateEnv([]byte(validEnv)); len(issues) != 0 {
		t.Fatalf("valid env: got %v", issues)
	}
}

func TestValidateEnvIssues(t *testing.T) {
	cases := map[string]struct {
		doc       string
		wantErrs  int
		wantWarns int
	}{
		"empty":        {"", 4, 0},
		"missing pass": {"PROXY_HOST=h\nPROXY_PORT=1\nPROXY_USER=u\n", 1, 0},
		"bad port":     {"PROXY_HOST=h\nPROXY_PORT=abc\nPROXY_USER=u\nPROXY_PASS=p\n", 1, 0},
		"port range":   {"PROXY_HOST=h\nPROXY_PORT=99999\nPROXY_USER=u\nPROXY_PASS=p\n", 1, 0},
		"malformed":    {"PROXY_HOST h\nPROXY_PORT=1\nPROXY_USER=u\nPROXY_PASS=p\n", 2, 0},
		"placeholders": {"PROXY_HOST=<H>\nPROXY_PORT=<P>\nPROXY_USER=<U>\nPROXY_PASS=<PW>\n", 0, 4},
		"duplicate":    {validEnv + "PROXY_HOST=other\n", 0, 1},
		// RFC 1929 one-byte length prefix: 256 bytes cannot be
		// sent, and forwarder-go refuses it at startup.
		"pass too long": {"PROXY_HOST=h\nPROXY_PORT=1\nPROXY_USER=u\nPROXY_PASS=" + strings.Repeat("x", 256) + "\n", 1, 0},
		"user too long": {"PROXY_HOST=h\nPROXY_PORT=1\nPROXY_USER=" + strings.Repeat("x", 256) + "\nPROXY_PASS=p\n", 1, 0},
		// 128 two-byte runes = 256 bytes: byte length counts.
		"pass 256 bytes": {"PROXY_HOST=h\nPROXY_PORT=1\nPROXY_USER=u\nPROXY_PASS=" + strings.Repeat("é", 128) + "\n", 1, 0},
		"pass 255 bytes": {"PROXY_HOST=h\nPROXY_PORT=1\nPROXY_USER=u\nPROXY_PASS=" + strings.Repeat("x", 255) + "\n", 0, 0},
	}
	for name, tc := range cases {
		errs, warns := levels(ValidateEnv([]byte(tc.doc)))
		if errs != tc.wantErrs || warns != tc.wantWarns {
			t.Errorf("%s: errs=%d warns=%d, want %d/%d", name, errs, warns, tc.wantErrs, tc.wantWarns)
		}
	}
}

func TestEnvNeverLeaksValues(t *testing.T) {
	issues := ValidateEnv([]byte("PROXY_HOST=h\nPROXY_PORT=nope\nPROXY_USER=u\nPROXY_PASS=supersecretvalue\n"))
	for _, is := range issues {
		if strings.Contains(is.Msg, "supersecret") || strings.Contains(is.Msg, "nope") {
			t.Fatalf("value leaked: %v", is)
		}
	}
}

func TestProbeCredentialNeverLeaks(t *testing.T) {
	doc := `{"route_order": ["default"], "routes": {"default":{}}, "probe_urls": ["https://user:supersecretvalue@example.com/"], "candidate_path": "/c.json", "xcli_dir": "/x"}`
	for _, is := range ValidateConfig([]byte(doc)) {
		if strings.Contains(is.Msg, "supersecret") || strings.Contains(is.Field, "supersecret") {
			t.Fatalf("credential leaked: %v", is)
		}
	}
}

func TestHasErrors(t *testing.T) {
	if HasErrors(nil) || HasErrors([]Issue{{"warn", "x", "y"}}) {
		t.Fatal("warn-only must not count as error")
	}
	if !HasErrors([]Issue{{"warn", "x", "y"}, {"error", "x", "y"}}) {
		t.Fatal("error must count")
	}
}
