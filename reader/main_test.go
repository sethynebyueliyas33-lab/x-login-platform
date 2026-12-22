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
