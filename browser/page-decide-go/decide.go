// Command page-decide-go is the pure decision core of the browser
// scripts (../smoke_x_articles.py and ../read_analytics_hover.py),
// ported to Go: smoke-check classification, analytics chart picking,
// tooltip parsing, the replies/posts ratio block, the API-capture
// filter, and the shared .proxy-env line parser.
//
// No I/O beyond stdin/args and no session access: launching Chromium,
// importing cookies, hovering, and screenshotting stay in the Python
// scripts, which remain authoritative live. This package exists so the
// page-reading rules are unit-testable in isolation; wiring it in is a
// separate side-by-side-verified step. It never sees cookie or proxy
// credential values — the env subcommand prints key names only.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SmokeChecks mirrors the "checks" dict in smoke_x_articles.py, minus
// logged_in_handle (a DOM locator count, not body text).
type SmokeChecks struct {
	LoginWall         bool `json:"login_wall"`
	Forbidden403      bool `json:"forbidden_403"`
	ErrorPage         bool `json:"error_page"`
	ArticlesUI        bool `json:"articles_ui"`
	EditorTitleField  bool `json:"editor_title_field"`
	EditorCoverButton bool `json:"editor_cover_button"`
	BodyLen           int  `json:"body_len"`
}

// ClassifySmokeBody applies the exact substring rules of
// smoke_x_articles.py to the page body text. BodyLen counts Unicode
// code points, matching Python's len(str).
func ClassifySmokeBody(body string) SmokeChecks {
	// Python str.lower() maps İ (U+0130) to "i" + combining dot above,
	// so "TİTLE" does not contain "title"; Go's simple case mapping
	// would fold it to plain "i" and invent the substring.
	low := strings.ToLower(strings.ReplaceAll(body, "İ", "i\u0307"))
	return SmokeChecks{
		LoginWall: strings.Contains(low, "log in to x") ||
			(strings.Contains(low, "sign up") && strings.Contains(low, "log in")),
		Forbidden403:      strings.Contains(low, "403") || strings.Contains(low, "forbidden"),
		ErrorPage:         strings.Contains(low, "something went wrong"),
		ArticlesUI:        strings.Contains(body, "撰写") && strings.Contains(body, "草稿"),
		EditorTitleField:  strings.Contains(low, "title"),
		EditorCoverButton: strings.Contains(low, "cover"),
		BodyLen:           utf8.RuneCountInString(body),
	}
}

// ParseEnv mirrors load_env() (duplicated in both browser scripts):
// strip each line, skip blanks and #-comments, split on the first '=',
// strip key and value, later duplicates win. Lines without '=' are
// ignored. Callers must not print the values.
func ParseEnv(text string) map[string]string {
	env := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		env[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return env
}

// Box is one chart SVG bounding box, already filtered by the in-page
// JS (width > 300, height > 120) exactly as read_analytics_hover.py
// receives it.
type Box struct {
	X, Y, W, H float64
}

// PickChart mirrors the chart selection in read_analytics_hover.py:
// with a legend box, candidates below it in the right column
// (y > legend.y, x > 700), the lowest one wins; otherwise the lowest,
// then rightmost, box wins. Ties keep the first maximal box, matching
// Python's max(). Returns -1 when there is nothing to pick.
func PickChart(boxes []Box, legend *Box) int {
	if legend != nil {
		best := -1
		for i, b := range boxes {
			if b.Y > legend.Y && b.X > 700 && (best < 0 || b.Y > boxes[best].Y) {
				best = i
			}
		}
		if best >= 0 {
			return best
		}
	}
	best := -1
	for i, b := range boxes {
		if best < 0 || b.Y > boxes[best].Y ||
			(b.Y == boxes[best].Y && b.X > boxes[best].X) {
			best = i
		}
	}
	return best
}

// HoverPoint is where read_analytics_hover.py moves the mouse for a
// day-group fraction: x across the chart, y at 45% of its height.
func HoverPoint(chart Box, frac float64) (x, y float64) {
	return chart.X + chart.W*frac, chart.Y + chart.H*0.45
}

// parseFiniteFloat is strconv.ParseFloat plus a finiteness check:
// ParseFloat accepts "NaN" and "+Inf", which would silently poison
// chart picking (an Inf-y box always wins, a NaN legend disables the
// legend branch) and hover coordinates. Geometry from the page is
// always finite, so non-finite input is a usage error.
func parseFiniteFloat(s string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("non-finite number %q", s)
	}
	return v, nil
}

// ParseFracs mirrors CHART_DAY_FRACS parsing ("posts,replies"): extra
// fields are ignored, as in Python; missing or non-numeric fields are
// an error instead of an IndexError/ValueError crash. Non-finite
// fields (Python float() would accept "nan"/"inf") are rejected too.
func ParseFracs(s string) (posts, replies float64, err error) {
	parts := strings.Split(s, ",")
	if len(parts) < 2 {
		return 0, 0, errors.New("want \"posts_frac,replies_frac\"")
	}
	if posts, err = parseFiniteFloat(strings.TrimSpace(parts[0])); err != nil {
		return 0, 0, err
	}
	if replies, err = parseFiniteFloat(strings.TrimSpace(parts[1])); err != nil {
		return 0, 0, err
	}
	return posts, replies, nil
}

// DatePattern is the default CHART_DATE_RE: today's "M月D日".
func DatePattern(month, day int) string {
	return fmt.Sprintf("%d月%d日", month, day)
}

// TooltipLineMatches mirrors the body-line filter: the line must match
// the date pattern and mention 帖子 or 回复.
func TooltipLineMatches(line string, dateRe *regexp.Regexp) bool {
	return dateRe.MatchString(line) &&
		(strings.Contains(line, "帖子") || strings.Contains(line, "回复"))
}

// pySpace is Python's re \s for str patterns (Unicode whitespace).
const pySpace = `[\t\n\v\f\r \x1c-\x1f\x85\xa0\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

var tooltipRe = regexp.MustCompile(
	`帖子` + pySpace + `*\n?` + pySpace + `*([0-9,]+)` + pySpace + `*\n?` + pySpace +
		`*回复` + pySpace + `*\n?` + pySpace + `*([0-9,]+)`)

// ParseTooltip extracts (posts, replies) from one tooltip text like
// "12月9日周三\n帖子\n70\n回复\n402", mirroring the regex in
// read_analytics_hover.py (ASCII digits: the zh-TW tooltip renders
// ASCII numerals; Python's \d would also accept other Unicode digits).
//
// Deliberate hardening: a match whose digit group is commas only
// (e.g. "帖子\n,\n回复\n5") crashes Python with ValueError; here such
// a match is skipped and the search continues after it. Counts that
// overflow int64 are skipped the same way.
func ParseTooltip(text string) (posts, replies int64, ok bool) {
	for _, m := range tooltipRe.FindAllStringSubmatch(text, -1) {
		p, errP := parseCount(m[1])
		r, errR := parseCount(m[2])
		if errP == nil && errR == nil {
			return p, r, true
		}
	}
	return 0, 0, false
}

func parseCount(s string) (int64, error) {
	s = strings.ReplaceAll(s, ",", "")
	if s == "" {
		return 0, errors.New("no digits")
	}
	return strconv.ParseInt(s, 10, 64)
}

// TooltipGroup is one named tooltip-text list, in the insertion order
// read_analytics_hover.py builds result["tooltips"].
type TooltipGroup struct {
	Name  string
	Texts []string
}

// ParseTooltips returns the first parseable (posts, replies) scanning
// groups and texts in order, as the Python loop does.
func ParseTooltips(groups []TooltipGroup) (posts, replies int64, ok bool) {
	for _, g := range groups {
		for _, t := range g.Texts {
			if p, r, found := ParseTooltip(t); found {
				return p, r, true
			}
		}
	}
	return 0, 0, false
}

// RatioBlock is the derived analytics block: replies/posts ratio
// (2 decimals, round-half-even like Python's round), the 8x reply
// target, and the gap to it.
type RatioBlock struct {
	Ratio          *float64 `json:"ratio"`
	TargetReplies8 int64    `json:"target_replies_8x"`
	GapTo8         int64    `json:"gap_to_8x"`
}

// Ratio computes the block whenever both counts are known.
//
// Deliberate bug fix vs read_analytics_hover.py: its guard
// `if result["posts_today"] and ...` is falsy when posts == 0, so a
// zero-post day silently lost target/gap even though replies were
// read. Here posts == 0 still yields target 0 and gap -replies; only
// the ratio itself is undefined (nil) then.
func Ratio(posts, replies int64) RatioBlock {
	b := RatioBlock{TargetReplies8: posts * 8, GapTo8: posts*8 - replies}
	if posts != 0 {
		// FormatFloat rounds half-even on the exact binary value,
		// matching Python round(x, 2).
		r, _ := strconv.ParseFloat(
			strconv.FormatFloat(float64(replies)/float64(posts), 'f', 2, 64), 64)
		b.Ratio = &r
	}
	return b
}

// ShouldCaptureAPI mirrors the on_response filter in
// read_analytics_hover.py: analytics-ish URL, JSON content type, and
// 200 < body length < 2_000_000. bodyLen is a character count
// (Python len(str)), not bytes.
func ShouldCaptureAPI(url, contentType string, bodyLen int) bool {
	if !strings.Contains(url, "graphql") && !strings.Contains(url, "analytics") &&
		!strings.Contains(url, "/i/api/") {
		return false
	}
	return strings.Contains(contentType, "json") && bodyLen > 200 && bodyLen < 2_000_000
}

// IsLocalScheme mirrors smoke_x_articles.py's PROXY_SCHEME branch:
// "local" uses the loopback forwarder, anything else is passed
// through as an upstream scheme.
func IsLocalScheme(scheme string) bool { return scheme == "local" }

func usage() {
	fmt.Fprintln(os.Stderr, "usage: page-decide-go <smoke-checks|tooltip|env-keys> (stdin) | "+
		"chart <legend-x,legend-y|-> <x,y,w,h>... | ratio <posts> <replies> | "+
		"capture <url> <content-type> <body-len> | hover <x> <y> <w> <h> <frac>")
	os.Exit(2)
}

// maxStdinBytes caps stdin for the smoke-checks/tooltip/env-keys
// subcommands. Real inputs are a page body, a tooltip, or an env
// file — all far below this — so anything bigger is a wiring mistake
// and must fail closed instead of being swallowed whole.
const maxStdinBytes = 16 << 20

func readStdinFrom(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxStdinBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxStdinBytes {
		return "", fmt.Errorf("stdin exceeds %d bytes", maxStdinBytes)
	}
	return string(data), nil
}

func readStdin() string {
	s, err := readStdinFrom(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	return s
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		usage()
	}
	switch args[0] {
	case "smoke-checks":
		out, _ := json.Marshal(ClassifySmokeBody(readStdin()))
		fmt.Println(string(out))
	case "tooltip":
		p, r, ok := ParseTooltip(readStdin())
		if !ok {
			fmt.Println("not found")
			os.Exit(1)
		}
		fmt.Println(p, r)
	case "env-keys":
		// Key names only: values may be proxy credentials.
		keys := make([]string, 0)
		for k := range ParseEnv(readStdin()) {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Println(strings.Join(keys, " "))
	case "chart":
		if len(args) < 2 {
			usage()
		}
		var legend *Box
		if args[1] != "-" {
			xy := strings.Split(args[1], ",")
			if len(xy) != 2 {
				usage()
			}
			lx, err1 := parseFiniteFloat(xy[0])
			ly, err2 := parseFiniteFloat(xy[1])
			if err1 != nil || err2 != nil {
				usage()
			}
			legend = &Box{X: lx, Y: ly}
		}
		var boxes []Box
		for _, a := range args[2:] {
			f := strings.Split(a, ",")
			if len(f) != 4 {
				usage()
			}
			var b Box
			vals := []*float64{&b.X, &b.Y, &b.W, &b.H}
			for i, s := range f {
				v, err := parseFiniteFloat(s)
				if err != nil {
					usage()
				}
				*vals[i] = v
			}
			boxes = append(boxes, b)
		}
		fmt.Println(PickChart(boxes, legend))
	case "ratio":
		if len(args) != 3 {
			usage()
		}
		p, err1 := strconv.ParseInt(args[1], 10, 64)
		r, err2 := strconv.ParseInt(args[2], 10, 64)
		if err1 != nil || err2 != nil {
			usage()
		}
		out, _ := json.Marshal(Ratio(p, r))
		fmt.Println(string(out))
	case "capture":
		if len(args) != 4 {
			usage()
		}
		n, err := strconv.Atoi(args[3])
		if err != nil {
			usage()
		}
		if ShouldCaptureAPI(args[1], args[2], n) {
			fmt.Println("capture")
		} else {
			fmt.Println("skip")
			os.Exit(1)
		}
	case "hover":
		if len(args) != 6 {
			usage()
		}
		var v [5]float64
		for i, s := range args[1:] {
			f, err := parseFiniteFloat(s)
			if err != nil {
				usage()
			}
			v[i] = f
		}
		x, y := HoverPoint(Box{X: v[0], Y: v[1], W: v[2], H: v[3]}, v[4])
		fmt.Println(strconv.FormatFloat(x, 'g', -1, 64),
			strconv.FormatFloat(y, 'g', -1, 64))
	default:
		usage()
	}
}
