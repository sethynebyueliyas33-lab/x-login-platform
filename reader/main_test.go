package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// rewriteTransport redirects the three public hosts to a test server so
// the fallback chain can be exercised without the network.
type rewriteTransport struct{ base string }

func (t rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req2 := req.Clone(req.Context())
	req2.URL.Scheme = "http"
	req2.URL.Host = strings.TrimPrefix(t.base, "http://")
	return http.DefaultTransport.RoundTrip(req2)
}

func TestParseID(t *testing.T) {
	for in, want := range map[string]string{
		"2132469842816966902": "2132469842816966902",
		"https://twitter.com/fzc8848848/status/2132469842816966902": "2132469842816966902",
		"https://x.com/i/status/1234567890123?s=46":                 "1234567890123",
	} {
		got, err := parseID(in)
		if err != nil || got != want {
			t.Errorf("parseID(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := parseID("no id here"); err == nil {
		t.Error("parseID accepted garbage")
	}
}

func TestParseIDHostAllowlist(t *testing.T) {
	for in, want := range map[string]string{
		"x.com/i/status/1234567890123":                         "1234567890123",
		"https://www.twitter.com/someone/status/1234567890123": "1234567890123",
		"https://mobile.x.com/i/status/1234567890123":          "1234567890123",
		"https://fxtwitter.com/someone/status/1234567890123":   "1234567890123",
		"https://fixupx.com/someone/status/1234567890123":      "1234567890123",
	} {
		got, err := parseID(in)
		if err != nil || got != want {
			t.Errorf("parseID(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// A /status/<id> path on a foreign or lookalike host is not a post.
	for _, in := range []string{
		"https://evil.example/status/1234567890123",
		"https://x.com.evil.example/i/status/1234567890123",
		"https://x.com@evil.example/i/status/1234567890123",
		"blog.example/posts/status/1234567890123",
	} {
		if got, err := parseID(in); err == nil {
			t.Errorf("parseID(%q) = %q, want error", in, got)
		}
	}
}

func TestChainFallsThroughToVx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/status/"): // fxtwitter down
			w.WriteHeader(http.StatusBadGateway)
		case strings.HasPrefix(r.URL.Path, "/Twitter/status/"):
			fmt.Fprint(w, `{"text":"hello","likes":7,"user_screen_name":"someone"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	client := &http.Client{Transport: rewriteTransport{srv.URL}}
	post, errs := read(client, "2132469842816966902")
	if post == nil || post.Source != "vxtwitter" || post.Text != "hello" || post.Author != "someone" {
		t.Fatalf("post = %+v, errs = %v", post, errs)
	}
	if len(errs) != 1 {
		t.Fatalf("want 1 recorded failure before success, got %v", errs)
	}
}

func TestChainAllFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	client := &http.Client{Transport: rewriteTransport{srv.URL}}
	post, errs := read(client, "2132469842816966902")
	if post != nil || len(errs) != 3 {
		t.Fatalf("post = %+v, errs = %v; want nil post, 3 errors", post, errs)
	}
}

func TestParseIDRejectsOverlongDigitRun(t *testing.T) {
	for _, in := range []string{
		"12345678901234567890123456", // 26 digits: must not truncate to 25
		"https://x.com/i/status/12345678901234567890123456",
	} {
		if got, err := parseID(in); err == nil {
			t.Errorf("parseID(%q) = %q, want error", in, got)
		}
	}
	if got, err := parseID("1234567890123456789012345"); err != nil || len(got) != 25 {
		t.Errorf("25-digit id = %q, %v; want accepted", got, err)
	}
}

func TestGetJSONRejectsOversizeBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"text":"`+strings.Repeat("a", maxBodyBytes)+`"}`)
	}))
	defer srv.Close()
	var out struct {
		Text string `json:"text"`
	}
	err := getJSON(srv.Client(), srv.URL, &out)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversize body err = %v, want exceeds-cap error", err)
	}
}

func TestParseIDRejectsForeignDigitRuns(t *testing.T) {
	// A long number that is not the status id must not be read as one.
	for _, in := range []string{
		"https://x.com/i/user/1234567890123456789",
		"see 1234567890123456789 for details",
		"123456789", // 9 digits: too short for a post id
	} {
		if got, err := parseID(in); err == nil {
			t.Errorf("parseID(%q) = %q, want error", in, got)
		}
	}
	// The status id wins even when another long number precedes it.
	got, err := parseID("https://x.com/i/user/1234567890123456789/status/2132469842816966902")
	if err != nil || got != "2132469842816966902" {
		t.Errorf("status id after user id = %q, %v", got, err)
	}
}

func TestOembedTextUnescapesEntities(t *testing.T) {
	in := `<blockquote><p>fish &amp; chips &quot;quoted&quot; it&#39;s &lt;notatag&gt;&nbsp;end</p></blockquote>`
	want := `fish & chips "quoted" it's <notatag> end`
	if got := oembedText(in); got != want {
		t.Errorf("oembedText(%q) = %q, want %q", in, got, want)
	}
}

func TestChainFallsThroughToOEmbed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/oembed") {
			fmt.Fprint(w, `{"author_name":"someone","html":"<p>a &amp; b</p>"}`)
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	client := &http.Client{Transport: rewriteTransport{srv.URL}}
	post, errs := read(client, "2132469842816966902")
	if post == nil || post.Source != "oembed" || post.Text != "a & b" {
		t.Fatalf("post = %+v, errs = %v", post, errs)
	}
	if len(errs) != 2 {
		t.Fatalf("want 2 recorded failures before success, got %v", errs)
	}
}

func TestParseIDStatusSegmentBoundary(t *testing.T) {
	// "status" must be a whole path segment: a segment that merely
	// ends in "status" (xstatus, mystatus) is not a post permalink.
	for _, in := range []string{
		"https://x.com/foo/xstatus/1234567890123",
		"https://x.com/mystatus/1234567890123",
	} {
		if got, err := parseID(in); err == nil {
			t.Errorf("parseID(%q) = %q, want error", in, got)
		}
	}
	// A trailing-dot FQDN is the same host (browsers accept x.com.).
	if got, err := parseID("https://x.com.:443/i/status/1234567890123"); err != nil || got != "1234567890123" {
		t.Errorf("trailing-dot host = %q, %v; want id accepted", got, err)
	}
	// ...but a trailing dot must not launder a lookalike host.
	if got, err := parseID("https://x.com.evil.example./i/status/1234567890123"); err == nil {
		t.Errorf("parseID lookalike trailing-dot = %q, want error", got)
	}
}

func TestParseIDSegmentSuffixAndScheme(t *testing.T) {
	// The id must be the whole path segment: junk glued to the digits
	// (letters, a dash suffix, a decimal point) is a different segment,
	// not a permalink whose id can be read off the front.
	for _, in := range []string{
		"https://x.com/i/status/1234567890123abc",
		"https://x.com/i/status/1234567890123-foo",
		"https://x.com/i/status/1234567890123.5",
		"ftp://x.com/i/status/1234567890123",
	} {
		if got, err := parseID(in); err == nil {
			t.Errorf("parseID(%q) = %q, want error", in, got)
		}
	}
	// Real permalink tails and protocol-relative pastes still work.
	for in, want := range map[string]string{
		"https://x.com/someone/status/1234567890123/photo/1": "1234567890123",
		"https://x.com/someone/status/1234567890123/":        "1234567890123",
		"//x.com/i/status/1234567890123":                     "1234567890123",
	} {
		if got, err := parseID(in); err != nil || got != want {
			t.Errorf("parseID(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}
