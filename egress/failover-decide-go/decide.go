// Package failoverdecide is the pure decision core of egress/failover-check.py,
// ported to Go so the switching rules can be unit-tested without touching the
// network, the client config, or systemd.
//
// It mirrors run() steps 2-6 and _timeline_outcome() exactly:
//   - counters update first (healthy resets a route's fail streak),
//   - a healthy current route only considers auto-failback to the primary
//     after DefaultOkStreakToFailback straight healthy primary rounds,
//   - a failing current route switches only at FailStrikeToSwitch straight
//     failures, never on a single jitter,
//   - a hard-limit cooldown blocks switching until it expires,
//   - the switch target is the first healthy route by priority order,
//   - all-routes-down alerts once until recovery.
//
// Deliberate difference from the Python original: a route missing from the
// health map counts as down here, where Python would raise KeyError. The
// caller probes every route in RouteOrder, so this only hardens bad input.
//
// Nothing here performs I/O. Wiring this into the live failover loop is a
// separate, side-by-side-verified step; failover-check.py stays authoritative
// until then.
package failoverdecide

import "strings"

// Action values returned by Decide.
const (
	ActionHealthy                = "healthy"
	ActionFailback               = "failback"
	ActionDegradedBelowThreshold = "degraded-below-threshold"
	ActionDegradedCooldown       = "degraded-cooldown"
	ActionSwitch                 = "switch"
	ActionAllDown                = "all-down"
	ActionAllDownReported        = "all-down-reported"
)

// Input is one failover round's worth of facts.
type Input struct {
	// RouteOrder is priority order; "default" is the primary route.
	RouteOrder []string
	// Current is the route the client config currently points at.
	Current string
	// Health is this round's probe result per route (true = up).
	Health map[string]bool
	// FailStreak is the prior per-route consecutive-failure count.
	FailStreak map[string]int
	// DefaultOkStreak is the prior consecutive-healthy-primary count.
	DefaultOkStreak int
	// FailStrikeToSwitch: straight failures before switching (Python default 2).
	FailStrikeToSwitch int
	// DefaultOkStreakToFailback: straight healthy primary rounds before
	// auto-failback (Python default 3).
	DefaultOkStreakToFailback int
	// CooldownUntilUnix is the hard-limit cooldown deadline, 0 = none.
	CooldownUntilUnix int64
	// NowUnix is the current time, seconds since epoch.
	NowUnix int64
	// AllDownReported records that the all-down alert already fired.
	AllDownReported bool
}

// Decision is the round's verdict plus the counters to persist.
type Decision struct {
	Action string
	// Target is set for ActionSwitch and ActionFailback ("default").
	Target string
	// FailStreak and DefaultOkStreak are the updated counters to save.
	FailStreak      map[string]int
	DefaultOkStreak int
	// AllDownReported is the flag to save (set when ActionAllDown fires).
	AllDownReported bool
	// CooldownRemaining is seconds left when ActionDegradedCooldown fires.
	CooldownRemaining int64
}

// Decide applies one round of failover rules. It never mutates its input.
// Non-positive thresholds fall back to the Python defaults (2 strikes,
// 3 ok rounds): a zero-value Input must not fail back to a down primary
// (streak 0 >= threshold 0) or switch on the first jitter.
func Decide(in Input) Decision {
	if in.FailStrikeToSwitch <= 0 {
		in.FailStrikeToSwitch = 2
	}
	if in.DefaultOkStreakToFailback <= 0 {
		in.DefaultOkStreakToFailback = 3
	}
	failStreak := make(map[string]int, len(in.RouteOrder))
	for _, route := range in.RouteOrder {
		if in.Health[route] {
			failStreak[route] = 0
		} else {
			// Clamp corrupt negative priors: they would otherwise
			// delay a needed switch by that many rounds.
			failStreak[route] = max(0, in.FailStreak[route]) + 1
		}
	}
	// A current route missing from RouteOrder (renamed in config)
	// still needs its streak counted: the loop above never creates
	// its entry, so the failing branch read 0 and stayed
	// degraded-below-threshold forever instead of switching to a
	// healthy route.
	if _, ok := failStreak[in.Current]; !ok && in.Current != "" {
		if in.Health[in.Current] {
			failStreak[in.Current] = 0
		} else {
			failStreak[in.Current] = max(0, in.FailStreak[in.Current]) + 1
		}
	}
	defaultOkStreak := 0
	if in.Health["default"] {
		defaultOkStreak = max(0, in.DefaultOkStreak) + 1
	}

	// Any healthy route ends the all-down episode: clear the
	// alert-once flag so the next episode alerts again instead of
	// staying silent forever after one recovery.
	anyHealthy := in.Health[in.Current]
	for _, route := range in.RouteOrder {
		anyHealthy = anyHealthy || in.Health[route]
	}
	d := Decision{
		FailStreak:      failStreak,
		DefaultOkStreak: defaultOkStreak,
		AllDownReported: in.AllDownReported && !anyHealthy,
	}

	// Current route healthy: only consider auto-failback to primary.
	if in.Health[in.Current] {
		if in.Current != "default" && defaultOkStreak >= in.DefaultOkStreakToFailback {
			d.Action = ActionFailback
			d.Target = "default"
			return d
		}
		d.Action = ActionHealthy
		return d
	}

	// Current route failing: below the strike threshold, never switch.
	if failStreak[in.Current] < in.FailStrikeToSwitch {
		d.Action = ActionDegradedBelowThreshold
		return d
	}

	// Hard-limit cooldown: do not push through it.
	if in.CooldownUntilUnix != 0 && in.NowUnix < in.CooldownUntilUnix {
		d.Action = ActionDegradedCooldown
		d.CooldownRemaining = in.CooldownUntilUnix - in.NowUnix
		return d
	}

	// First healthy route by priority order, skipping current.
	for _, target := range in.RouteOrder {
		if target != in.Current && in.Health[target] {
			d.Action = ActionSwitch
			d.Target = target
			return d
		}
	}

	// All routes down: alert once until recovery.
	if !in.AllDownReported {
		d.Action = ActionAllDown
		d.AllDownReported = true
		return d
	}
	d.Action = ActionAllDownReported
	return d
}

// Timeline outcome kinds returned by TimelineOutcome.
const (
	TimelineOK         = "ok"
	TimelineEmpty      = "empty"
	TimelineError      = "error"
	TimelineUnexpected = "unexpected"
)

var timelineErrMarkers = []string{
	"Traceback", "Forbidden", "Unauthorized", "Too Many Requests",
	"rate limit", "Rate limit", "HTTP 403", "HTTP 429", "HTTP 401",
	"status code 403", "status code 429", "status 403", "status 429",
	"CouldNotTweet", "ConnectTimeout", "Server disconnected",
}

var timelineHardMarkers = []string{
	"Forbidden", "Too Many Requests", "rate limit", "Rate limit",
	"HTTP 403", "HTTP 429", "status code 403", "status code 429",
	"status 403", "status 429", "CouldNotTweet",
}

// TimelineOutcome judges one timeline read, mirroring _timeline_outcome().
// Tweet text itself can contain numbers like 403/226, so only "no tweet
// content AND error markers present" counts as hitting a limit; real tweet
// links plus exit 0 means the route works. hardLimit marks the errors that
// trigger rollback plus a 1-hour cooldown instead of pushing through.
func TimelineOutcome(out string, returncode int) (ok bool, hardLimit bool, kind string) {
	out = strings.TrimSpace(out)
	if returncode == 0 && out != "" && strings.Contains(out, "https://x.com/") {
		return true, false, TimelineOK
	}
	if out == "" {
		return false, false, TimelineEmpty
	}
	for _, m := range timelineErrMarkers {
		if strings.Contains(out, m) {
			for _, h := range timelineHardMarkers {
				if strings.Contains(out, h) {
					return false, true, TimelineError
				}
			}
			return false, false, TimelineError
		}
	}
	return false, false, TimelineUnexpected
}
