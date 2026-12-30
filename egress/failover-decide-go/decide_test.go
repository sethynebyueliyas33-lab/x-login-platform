package failoverdecide

import "testing"

func base() Input {
	return Input{
		RouteOrder:                []string{"default", "taiwan", "ur"},
		Current:                   "default",
		Health:                    map[string]bool{"default": true, "taiwan": true, "ur": true},
		FailStreak:                map[string]int{"default": 0, "taiwan": 0, "ur": 0},
		FailStrikeToSwitch:        2,
		DefaultOkStreakToFailback: 3,
		NowUnix:                   1_000_000,
	}
}

func TestDecide(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(*Input)
		wantAction string
		wantTarget string
	}{
		{"all healthy stays", func(in *Input) {}, ActionHealthy, ""},
		{"healthy backup, primary ok 2 of 3, no failback yet", func(in *Input) {
			in.Current = "taiwan"
			in.DefaultOkStreak = 1 // becomes 2 this round
		}, ActionHealthy, ""},
		{"healthy backup, primary ok 3 of 3, failback", func(in *Input) {
			in.Current = "taiwan"
			in.DefaultOkStreak = 2 // becomes 3 this round
		}, ActionFailback, "default"},
		{"primary unhealthy resets ok streak, no failback", func(in *Input) {
			in.Current = "taiwan"
			in.DefaultOkStreak = 5
			in.Health["default"] = false
		}, ActionHealthy, ""},
		{"single jitter never switches", func(in *Input) {
			in.Health["default"] = false
		}, ActionDegradedBelowThreshold, ""},
		{"two strikes switches to first healthy by order", func(in *Input) {
			in.Health["default"] = false
			in.FailStreak["default"] = 1
		}, ActionSwitch, "taiwan"},
		{"two strikes skips unhealthy backup", func(in *Input) {
			in.Health["default"] = false
			in.Health["taiwan"] = false
			in.FailStreak["default"] = 1
		}, ActionSwitch, "ur"},
		{"cooldown blocks switch", func(in *Input) {
			in.Health["default"] = false
			in.FailStreak["default"] = 1
			in.CooldownUntilUnix = in.NowUnix + 600
		}, ActionDegradedCooldown, ""},
		{"expired cooldown allows switch", func(in *Input) {
			in.Health["default"] = false
			in.FailStreak["default"] = 1
			in.CooldownUntilUnix = in.NowUnix - 1
		}, ActionSwitch, "taiwan"},
		{"all down alerts once", func(in *Input) {
			in.Health = map[string]bool{"default": false, "taiwan": false, "ur": false}
			in.FailStreak["default"] = 1
		}, ActionAllDown, ""},
		{"all down already reported stays quiet", func(in *Input) {
			in.Health = map[string]bool{"default": false, "taiwan": false, "ur": false}
			in.FailStreak["default"] = 3
			in.AllDownReported = true
		}, ActionAllDownReported, ""},
		{"missing health entry counts as down", func(in *Input) {
			in.Health = map[string]bool{"taiwan": true}
			in.FailStreak["default"] = 1
		}, ActionSwitch, "taiwan"},
		// A current route dropped from RouteOrder (renamed in
		// config) has no streak entry built by the order loop;
		// without counting it, the verdict stayed
		// degraded-below-threshold forever and never switched
		// to a healthy route.
		{"current route not in order still switches", func(in *Input) {
			in.Current = "removed-route"
			in.FailStreak["removed-route"] = 1
		}, ActionSwitch, "default"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := base()
			tt.mutate(&in)
			d := Decide(in)
			if d.Action != tt.wantAction || d.Target != tt.wantTarget {
				t.Fatalf("got %s/%q want %s/%q", d.Action, d.Target, tt.wantAction, tt.wantTarget)
			}
		})
	}
}

func TestDecideCountersAndPurity(t *testing.T) {
	in := base()
	in.Health["taiwan"] = false
	in.FailStreak = map[string]int{"default": 4, "taiwan": 2, "ur": 0}
	in.DefaultOkStreak = 1
	d := Decide(in)
	if d.FailStreak["default"] != 0 || d.FailStreak["taiwan"] != 3 || d.FailStreak["ur"] != 0 {
		t.Fatalf("counters wrong: %v", d.FailStreak)
	}
	if d.DefaultOkStreak != 2 {
		t.Fatalf("defaultOkStreak=%d want 2", d.DefaultOkStreak)
	}
	if in.FailStreak["default"] != 4 || in.FailStreak["taiwan"] != 2 {
		t.Fatalf("input mutated: %v", in.FailStreak)
	}

	in2 := base()
	in2.Health["default"] = false
	in2.FailStreak["default"] = 1
	in2.CooldownUntilUnix = in2.NowUnix + 600
	if d2 := Decide(in2); d2.CooldownRemaining != 600 {
		t.Fatalf("cooldownRemaining=%d want 600", d2.CooldownRemaining)
	}

	in3 := base()
	in3.Health = map[string]bool{}
	in3.FailStreak["default"] = 1
	if d3 := Decide(in3); d3.Action != ActionAllDown || !d3.AllDownReported {
		t.Fatalf("all-down flag not set: %+v", d3)
	}

	// Recovery clears the alert-once flag: otherwise a second
	// all-down episode after a healthy round stays silent forever
	// ("alerts once until recovery").
	in4 := base()
	in4.AllDownReported = true
	d4 := Decide(in4)
	if d4.Action != ActionHealthy || d4.AllDownReported {
		t.Fatalf("recovery must clear all-down flag: %+v", d4)
	}
	in5 := base()
	in5.Health = map[string]bool{"default": false, "taiwan": false, "ur": false}
	in5.FailStreak["default"] = 1
	in5.AllDownReported = d4.AllDownReported
	if d5 := Decide(in5); d5.Action != ActionAllDown {
		t.Fatalf("second all-down episode must alert again: %+v", d5)
	}
}

func TestTimelineOutcome(t *testing.T) {
	tests := []struct {
		name     string
		out      string
		rc       int
		wantOK   bool
		wantHard bool
		wantKind string
	}{
		{"real tweets", "hello https://x.com/a/status/1", 0, true, false, TimelineOK},
		{"tweet text with 403 still ok", "error 403 lol https://x.com/a/status/1", 0, true, false, TimelineOK},
		{"empty", "  \n", 0, false, false, TimelineEmpty},
		{"hard limit 429", "HTTP 429 Too Many Requests", 1, false, true, TimelineError},
		{"hard limit forbidden", "Forbidden", 1, false, true, TimelineError},
		{"soft connect timeout", "ConnectTimeout", 1, false, false, TimelineError},
		{"soft unauthorized", "Unauthorized", 1, false, false, TimelineError},
		{"unexpected", "something else entirely", 2, false, false, TimelineUnexpected},
		{"links but nonzero exit, no markers", "https://x.com/a/status/1", 1, false, false, TimelineUnexpected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, hard, kind := TimelineOutcome(tt.out, tt.rc)
			if ok != tt.wantOK || hard != tt.wantHard || kind != tt.wantKind {
				t.Fatalf("got %v/%v/%s want %v/%v/%s", ok, hard, kind, tt.wantOK, tt.wantHard, tt.wantKind)
			}
		})
	}
}

func TestDecideZeroThresholdsUseDefaults(t *testing.T) {
	// Zero-value thresholds: no failback to a down primary.
	in := base()
	in.Current = "taiwan"
	in.Health["default"] = false
	in.FailStrikeToSwitch = 0
	in.DefaultOkStreakToFailback = 0
	if d := Decide(in); d.Action != ActionHealthy {
		t.Fatalf("zero thresholds, primary down: got %s want %s", d.Action, ActionHealthy)
	}
	// And no switch on a single jitter.
	in2 := base()
	in2.Health["default"] = false
	in2.FailStrikeToSwitch = -1
	in2.DefaultOkStreakToFailback = -1
	if d := Decide(in2); d.Action != ActionDegradedBelowThreshold {
		t.Fatalf("negative thresholds, first failure: got %s want %s", d.Action, ActionDegradedBelowThreshold)
	}
	// Corrupt negative prior counters do not delay the switch.
	in3 := base()
	in3.Health["default"] = false
	in3.FailStreak["default"] = -5
	d3 := Decide(in3)
	if d3.FailStreak["default"] != 1 {
		t.Fatalf("negative prior streak: got %d want 1", d3.FailStreak["default"])
	}
}
