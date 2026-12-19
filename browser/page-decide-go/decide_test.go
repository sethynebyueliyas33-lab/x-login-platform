package main

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

func TestClassifySmokeBody(t *testing.T) {
	cases := []struct {
		body string
		want SmokeChecks
	}{
		{"撰写 草稿 Title Cover", SmokeChecks{
			ArticlesUI: true, EditorTitleField: true, EditorCoverButton: true, BodyLen: 17}},
		{"Log in to X", SmokeChecks{LoginWall: true, BodyLen: 11}},
		{"Sign up Log in", SmokeChecks{LoginWall: true, BodyLen: 14}},
		{"Sign up only", SmokeChecks{BodyLen: 12}},
		{"403 Forbidden", SmokeChecks{Forbidden403: true, BodyLen: 13}},
		{"Something went wrong", SmokeChecks{ErrorPage: true, BodyLen: 20}},
		{"撰写 only, no drafts word", SmokeChecks{BodyLen: 23}},
		{"", SmokeChecks{}},
		// BodyLen counts code points, not bytes: 3 runes, 9 bytes.
		{"撰写稿", SmokeChecks{BodyLen: 3}},
		// İ lowercases to i+combining-dot in Python: no "title" substring.
		{"TİTLE", SmokeChecks{BodyLen: 5}},
	}
	for _, c := range cases {
		if got := ClassifySmokeBody(c.body); got != c.want {
			t.Errorf("ClassifySmokeBody(%q) = %+v, want %+v", c.body, got, c.want)
		}
	}
}

func TestParseEnv(t *testing.T) {
	got := ParseEnv("# comment\n\nPROXY_HOST = example.invalid \n" +
		"NO_EQUALS_LINE\nPROXY_PORT=8080\nPROXY_PORT=9090\nEMPTY=\n" +
		"  # indented comment\nEQ_IN_VALUE=a=b\n")
	want := map[string]string{
		"PROXY_HOST": "example.invalid", "PROXY_PORT": "9090",
		"EMPTY": "", "EQ_IN_VALUE": "a=b",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseEnv = %v, want %v", got, want)
	}
}

func TestPickChart(t *testing.T) {
	boxes := []Box{
		{X: 100, Y: 900, W: 400, H: 200}, // left column: not a candidate
		{X: 800, Y: 300, W: 400, H: 200},
		{X: 800, Y: 500, W: 400, H: 200}, // lowest right-column: wins
		{X: 900, Y: 500, W: 400, H: 200}, // tie on y: first maximal kept
	}
	if got := PickChart(boxes, &Box{X: 800, Y: 200}); got != 2 {
		t.Errorf("with legend = %d, want 2", got)
	}
	// Legend below every box: no candidate, fall back to lowest/rightmost.
	if got := PickChart(boxes, &Box{X: 800, Y: 9999}); got != 0 {
		t.Errorf("legend below all = %d, want 0 (lowest box overall)", got)
	}
	if got := PickChart(boxes, nil); got != 0 {
		t.Errorf("no legend = %d, want 0", got)
	}
	tie := []Box{{X: 800, Y: 500}, {X: 900, Y: 500}, {X: 900, Y: 500}}
	if got := PickChart(tie, nil); got != 1 {
		t.Errorf("y tie, rightmost first-maximal = %d, want 1", got)
	}
	if got := PickChart(nil, nil); got != -1 {
		t.Errorf("empty = %d, want -1", got)
	}
	if got := PickChart(nil, &Box{}); got != -1 {
		t.Errorf("empty with legend = %d, want -1", got)
	}
}

func TestHoverAndFracs(t *testing.T) {
	x, y := HoverPoint(Box{X: 800, Y: 300, W: 400, H: 200}, 0.855)
	if x != 1142 || y != 390 {
		t.Errorf("HoverPoint = %v,%v want 1142,390", x, y)
	}
	p, r, err := ParseFracs("0.855,0.895,ignored")
	if err != nil || p != 0.855 || r != 0.895 {
		t.Errorf("ParseFracs extra field = %v,%v,%v", p, r, err)
	}
	if _, _, err := ParseFracs("0.855"); err == nil {
		t.Error("ParseFracs single field: want error")
	}
	if _, _, err := ParseFracs("a,b"); err == nil {
		t.Error("ParseFracs non-numeric: want error")
	}
	if DatePattern(12, 9) != "12月9日" {
		t.Error("DatePattern mismatch")
	}
}

func TestTooltipLineMatches(t *testing.T) {
	re := regexp.MustCompile(DatePattern(12, 9))
	if !TooltipLineMatches("12月9日周三 帖子 70", re) {
		t.Error("matching line rejected")
	}
	if TooltipLineMatches("12月8日周二 帖子 70", re) {
		t.Error("wrong-date line accepted")
	}
	if TooltipLineMatches("12月9日周三 其他", re) {
		t.Error("line without 帖子/回复 accepted")
	}
}

func TestParseTooltip(t *testing.T) {
	cases := []struct {
		text    string
		posts   int64
		replies int64
		ok      bool
	}{
		{"12月9日周三\n帖子\n70\n回复\n402", 70, 402, true},
		{"帖子 1,234 回复 5,678", 1234, 5678, true},
		{"帖子\n0\n回复\n12", 0, 12, true},
		{"帖子 70, 回复 402", 70, 402, true}, // trailing comma, as Python
		{"no counts here", 0, 0, false},
		{"回复\n402\n帖子\n70", 0, 0, false}, // order matters
		// Commas-only group crashes Python; here it is skipped and a
		// later well-formed tooltip in the same text still parses.
		{"帖子\n,\n回复\n5 帖子\n3\n回复\n9", 3, 9, true},
		{"帖子\n,\n回复\n5", 0, 0, false},
	}
	for _, c := range cases {
		p, r, ok := ParseTooltip(c.text)
		if p != c.posts || r != c.replies || ok != c.ok {
			t.Errorf("ParseTooltip(%q) = %d,%d,%v want %d,%d,%v",
				c.text, p, r, ok, c.posts, c.replies, c.ok)
		}
	}
	groups := []TooltipGroup{
		{Name: "posts_blue", Texts: []string{"nothing"}},
		{Name: "posts_blue_node", Texts: []string{"帖子\n7\n回复\n8"}},
		{Name: "replies_green_node", Texts: []string{"帖子\n1\n回复\n1"}},
	}
	if p, r, ok := ParseTooltips(groups); !ok || p != 7 || r != 8 {
		t.Errorf("ParseTooltips = %d,%d,%v want 7,8,true", p, r, ok)
	}
}

func TestRatio(t *testing.T) {
	b := Ratio(70, 402)
	if b.Ratio == nil || *b.Ratio != 5.74 || b.TargetReplies8 != 560 || b.GapTo8 != 158 {
		t.Errorf("Ratio(70,402) = %+v", b)
	}
	// The zero-post bug fix: target/gap survive, ratio is nil.
	b = Ratio(0, 12)
	if b.Ratio != nil || b.TargetReplies8 != 0 || b.GapTo8 != -12 {
		t.Errorf("Ratio(0,12) = %+v, want nil ratio, target 0, gap -12", b)
	}
	// Round-half-even, as Python round(): 2.5/… cases at 2 decimals.
	if b = Ratio(8, 1); *b.Ratio != 0.12 { // 0.125 -> 0.12
		t.Errorf("Ratio(8,1) ratio = %v, want 0.12", *b.Ratio)
	}
	if b = Ratio(8, 3); *b.Ratio != 0.38 { // 0.375 -> 0.38
		t.Errorf("Ratio(8,3) ratio = %v, want 0.38", *b.Ratio)
	}
}

func TestShouldCaptureAPI(t *testing.T) {
	cases := []struct {
		url, ct string
		n       int
		want    bool
	}{
		{"https://x.com/i/api/graphql/abc", "application/json", 201, true},
		{"https://x.com/i/api/graphql/abc", "application/json", 200, false},
		{"https://x.com/i/api/graphql/abc", "application/json", 1_999_999, true},
		{"https://x.com/i/api/graphql/abc", "application/json", 2_000_000, false},
		{"https://x.com/home", "application/json", 5000, false},
		{"https://x.com/analytics/x", "text/html", 5000, false},
		{"https://x.com/i/api/1.1/x", "application/json; charset=utf-8", 5000, true},
	}
	for _, c := range cases {
		if got := ShouldCaptureAPI(c.url, c.ct, c.n); got != c.want {
			t.Errorf("ShouldCaptureAPI(%q,%q,%d) = %v, want %v", c.url, c.ct, c.n, got, c.want)
		}
	}
	if !IsLocalScheme("local") || IsLocalScheme("socks5") || IsLocalScheme("") {
		t.Error("IsLocalScheme mismatch")
	}
}

func TestParseFiniteFloatAndFracsRejectNonFinite(t *testing.T) {
	for _, s := range []string{"NaN", "nan", "+Inf", "-Inf", "Infinity"} {
		if _, err := parseFiniteFloat(s); err == nil {
			t.Errorf("parseFiniteFloat(%q): want error", s)
		}
		if _, _, err := ParseFracs(s + ",0.5"); err == nil {
			t.Errorf("ParseFracs(%q,0.5): want error", s)
		}
		if _, _, err := ParseFracs("0.5," + s); err == nil {
			t.Errorf("ParseFracs(0.5,%q): want error", s)
		}
	}
	if v, err := parseFiniteFloat("-1.5e3"); err != nil || v != -1500 {
		t.Errorf("parseFiniteFloat(-1.5e3) = %v,%v", v, err)
	}
}

func TestReadStdinCap(t *testing.T) {
	if s, err := readStdinFrom(strings.NewReader("hello")); err != nil || s != "hello" {
		t.Errorf("small stdin = %q,%v", s, err)
	}
	atCap := strings.Repeat("a", maxStdinBytes)
	if s, err := readStdinFrom(strings.NewReader(atCap)); err != nil || len(s) != maxStdinBytes {
		t.Errorf("at-cap stdin len=%d err=%v", len(s), err)
	}
	if _, err := readStdinFrom(strings.NewReader(atCap + "a")); err == nil {
		t.Error("over-cap stdin: want error")
	}
}
