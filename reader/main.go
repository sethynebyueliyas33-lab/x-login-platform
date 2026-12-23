// Command reader reads a public X post without any login session.
//
// Why this exists in a login platform: reads are the bulk of traffic, and
// every read through the logged-in session spends account risk (rate
// limits, 226/344 flags) and dies with the egress. Public mirror APIs
// serve the same post with no cookies at all, so the login session is
// reserved for what only it can do: posting, replies, analytics.
//
// Fallback chain (first success wins):
//  1. FxTwitter  api.fxtwitter.com/status/<id>
//  2. VxTwitter  api.vxtwitter.com/Twitter/status/<id>
//  3. oEmbed     publish.twitter.com/oembed?url=... (text only, last resort)
//
// No credentials are read, sent, or stored. Exit code is non-zero only
// when every source fails, so callers can fall back to the login route.
package main

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

type Post struct {
	ID     string `json:"id"`
	Author string `json:"author"`
	Text   string `json:"text"`
	Likes  int    `json:"likes,omitempty"`
	Views  int    `json:"views,omitempty"`
	Source string `json:"source"`
}

// statusIDRe requires "status" and the id each to be a whole path
// segment: a segment merely ending in "status" (xstatus/<id>) is not
// a permalink, and junk glued to the digits (1234567890123abc,
// ...-foo, ....5) is a different segment whose leading digits must
// not be read as the id. A real tail (/photo/1, trailing slash)
// still matches; an overlong digit run cannot match at any length,
// so it is rejected rather than truncated.
var (
	statusIDRe = regexp.MustCompile(`(?:^|/)status/(\d{10,25})(?:/|$)`)
	bareIDRe   = regexp.MustCompile(`^\d{10,25}$`)
)

// statusHosts are the hosts whose /status/<id> URLs name an X post:
// X itself plus the two mirror front-ends this reader already trusts.
// A /status/<id> path on any other host (a lookalike domain, a blog
// permalink) must not be read as a post id.
var statusHosts = map[string]bool{
	"x.com": true, "twitter.com": true,
	"fxtwitter.com": true, "vxtwitter.com": true,
	"fixupx.com": true, "fixvx.com": true,
}

func hostAllowed(host string) bool {
	host = strings.ToLower(host)
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i] // strip port
	}
	host = strings.TrimSuffix(host, ".") // x.com. is x.com
	for _, prefix := range []string{"www.", "mobile.", "api."} {
		host = strings.TrimPrefix(host, prefix)
	}
	return statusHosts[host]
}

// parseID accepts a status URL or a bare id, nothing else. The old
// "first 10-25 digit run anywhere" rule would read the wrong post
// from a URL carrying some other long number before the status id
// (a user id in a profile URL, a timestamp in a share link). A URL
// form must also sit on a known X/mirror host; scheme-less pastes
// ("x.com/i/status/<id>") are accepted, foreign hosts are not.
func parseID(arg string) (string, error) {
	s := strings.TrimSpace(arg)
	if strings.Contains(s, "/") {
		raw := s
		switch {
		case strings.HasPrefix(raw, "//"):
			raw = "https:" + raw // protocol-relative paste
		case !strings.Contains(raw, "://"):
			raw = "https://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
			!hostAllowed(u.Host) {
			return "", fmt.Errorf("not an X post URL: %q", arg)
		}
		s = u.Path
	}
	if m := statusIDRe.FindStringSubmatch(s); m != nil {
		return m[1], nil
	}
	if bareIDRe.MatchString(s) {
		return s, nil
	}
	if strings.Contains(s, "status/") {
		return "", fmt.Errorf("post id too long or too short in %q", arg)
	}
	return "", fmt.Errorf("no post id in %q", arg)
}

// maxBodyBytes caps a mirror API response; a post JSON is a few KB,
// so 4MiB is generous headroom, not a truncation point.
const maxBodyBytes = 4 << 20

type fetcher func(client *http.Client, id string) (*Post, error)

func getJSON(client *http.Client, url string, out any) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxBodyBytes {
		return fmt.Errorf("%s: response exceeds %d bytes", url, maxBodyBytes)
	}
	return json.Unmarshal(body, out)
}

func fromFx(client *http.Client, id string) (*Post, error) {
	var r struct {
		Code  int `json:"code"`
		Tweet struct {
			Text   string `json:"text"`
			Likes  int    `json:"likes"`
			Views  int    `json:"views"`
			Author struct {
				ScreenName string `json:"screen_name"`
			} `json:"author"`
		} `json:"tweet"`
	}
	if err := getJSON(client, "https://api.fxtwitter.com/status/"+id, &r); err != nil {
		return nil, err
	}
	if r.Code != 200 || r.Tweet.Text == "" {
		return nil, fmt.Errorf("fxtwitter: code %d, empty text", r.Code)
	}
	return &Post{ID: id, Author: r.Tweet.Author.ScreenName, Text: r.Tweet.Text,
		Likes: r.Tweet.Likes, Views: r.Tweet.Views, Source: "fxtwitter"}, nil
}

func fromVx(client *http.Client, id string) (*Post, error) {
	var r struct {
		Text           string `json:"text"`
		Likes          int    `json:"likes"`
		UserScreenName string `json:"user_screen_name"`
	}
	if err := getJSON(client, "https://api.vxtwitter.com/Twitter/status/"+id, &r); err != nil {
		return nil, err
	}
	if r.Text == "" {
		return nil, fmt.Errorf("vxtwitter: empty text")
	}
	return &Post{ID: id, Author: r.UserScreenName, Text: r.Text,
		Likes: r.Likes, Source: "vxtwitter"}, nil
}

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)

// oembedText extracts plain text from oEmbed HTML. Tags are stripped
// before unescaping so an escaped "&lt;tag&gt;" in the post body
// survives as literal text, while real entities (&amp;, &quot;,
// &#39;, &nbsp;) decode to the characters the author typed instead
// of leaking markup into the output.
func oembedText(s string) string {
	text := html.UnescapeString(htmlTagRe.ReplaceAllString(s, " "))
	return strings.Join(strings.Fields(text), " ")
}

func fromOEmbed(client *http.Client, id string) (*Post, error) {
	var r struct {
		AuthorName string `json:"author_name"`
		HTML       string `json:"html"`
	}
	url := "https://publish.twitter.com/oembed?omit_script=true&url=https://twitter.com/i/status/" + id
	if err := getJSON(client, url, &r); err != nil {
		return nil, err
	}
	text := oembedText(r.HTML)
	if text == "" {
		return nil, fmt.Errorf("oembed: empty text")
	}
	return &Post{ID: id, Author: r.AuthorName, Text: text, Source: "oembed"}, nil
}

var chain = []fetcher{fromFx, fromVx, fromOEmbed}

func read(client *http.Client, id string) (*Post, []error) {
	var errs []error
	for _, f := range chain {
		p, err := f(client, id)
		if err == nil {
			return p, errs
		}
		errs = append(errs, err)
	}
	return nil, errs
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: reader <post-url-or-id>")
		os.Exit(2)
	}
	id, err := parseID(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	post, errs := read(client, id)
	if post == nil {
		for _, e := range errs {
			fmt.Fprintln(os.Stderr, "source failed:", e)
		}
		fmt.Fprintln(os.Stderr, "all no-login sources failed; fall back to the login route")
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(post, "", "  ")
	fmt.Println(string(out))
}
