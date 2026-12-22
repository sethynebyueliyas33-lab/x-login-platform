package main

import (
	"slices"
	"testing"
)

func TestStateVerdictStringAndBackup(t *testing.T) {
	tests := []struct {
		name       string
		verdict    StateVerdict
		wantString string
		wantBackup bool
	}{
		{name: "ok", verdict: StateOK, wantString: "ok", wantBackup: true},
		{name: "missing", verdict: StateMissing, wantString: "missing", wantBackup: false},
		{name: "empty", verdict: StateEmpty, wantString: "empty", wantBackup: false},
		{name: "invalid-json", verdict: StateInvalidJSON, wantString: "invalid-json", wantBackup: false},
		{name: "unknown", verdict: StateVerdict(99), wantString: "StateVerdict(99)", wantBackup: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.verdict.String(); got != tc.wantString {
				t.Errorf("String() = %q, want %q", got, tc.wantString)
			}
			if got := ShouldBackup(tc.verdict); got != tc.wantBackup {
				t.Errorf("ShouldBackup(%v) = %v, want %v", tc.verdict, got, tc.wantBackup)
			}
		})
	}
}

func TestValidateState(t *testing.T) {
	tests := []struct {
		name      string
		exists    bool
		size      int64
		validJSON bool
		want      StateVerdict
	}{
		{
			name:      "missing_takes_precedence_over_positive_size_and_valid_json",
			exists:    false,
			size:      1024,
			validJSON: true,
			want:      StateMissing,
		},
		{
			name:      "missing_with_zero_size_and_invalid_json",
			exists:    false,
			size:      0,
			validJSON: false,
			want:      StateMissing,
		},
		{
			name:      "empty_zero_takes_precedence_over_invalid_json",
			exists:    true,
			size:      0,
			validJSON: false,
			want:      StateEmpty,
		},
		{
			name:      "empty_negative_size_with_valid_json",
			exists:    true,
			size:      -10,
			validJSON: true,
			want:      StateEmpty,
		},
		{
			name:      "invalid_json_when_exists_and_non_empty",
			exists:    true,
			size:      42,
			validJSON: false,
			want:      StateInvalidJSON,
		},
		{
			name:      "ok_when_exists_non_empty_and_valid_json",
			exists:    true,
			size:      42,
			validJSON: true,
			want:      StateOK,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ValidateState(tc.exists, tc.size, tc.validJSON)
			if got != tc.want {
				t.Errorf("ValidateState(%v, %d, %v) = %v (%s), want %v (%s)",
					tc.exists, tc.size, tc.validJSON, got, got, tc.want, tc.want)
			}
		})
	}
}

func TestPrunePlan(t *testing.T) {
	tests := []struct {
		name        string
		newestFirst []string
		keep        int
		want        []string
		wantErr     bool
	}{
		{
			name:        "negative_keep_returns_error",
			newestFirst: []string{"c", "b", "a"},
			keep:        -1,
			wantErr:     true,
		},
		{
			name:        "keep_zero_deletes_all",
			newestFirst: []string{"c", "b", "a"},
			keep:        0,
			want:        []string{"c", "b", "a"},
		},
		{
			name:        "keep_zero_on_nil_input_returns_non_nil_empty",
			newestFirst: nil,
			keep:        0,
			want:        []string{},
		},
		{
			name:        "exact_keep_returns_non_nil_empty",
			newestFirst: []string{"b", "a"},
			keep:        2,
			want:        []string{},
		},
		{
			name:        "len_less_than_keep_returns_non_nil_empty",
			newestFirst: []string{"a"},
			keep:        5,
			want:        []string{},
		},
		{
			name:        "nil_input_with_positive_keep_returns_non_nil_empty",
			newestFirst: nil,
			keep:        3,
			want:        []string{},
		},
		{
			name:        "prunes_entries_after_keep_preserving_order",
			newestFirst: []string{"t4", "t3", "t2", "t1"},
			keep:        2,
			want:        []string{"t2", "t1"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PrunePlan(tc.newestFirst, tc.keep)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("PrunePlan(%v, %d) expected error, got nil (res=%v)", tc.newestFirst, tc.keep, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("PrunePlan(%v, %d) unexpected error: %v", tc.newestFirst, tc.keep, err)
			}
			if got == nil {
				t.Fatalf("PrunePlan(%v, %d) returned nil slice, want non-nil empty or populated slice", tc.newestFirst, tc.keep)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("PrunePlan(%v, %d) = %v, want %v", tc.newestFirst, tc.keep, got, tc.want)
			}
		})
	}

	t.Run("no_mutation_or_aliasing", func(t *testing.T) {
		input := []string{"n3", "n2", "n1"}
		origInput := slices.Clone(input)

		got, err := PrunePlan(input, 1)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !slices.Equal(input, origInput) {
			t.Fatalf("input mutated during PrunePlan: got %v, want %v", input, origInput)
		}

		got[0] = "mutated-out"
		if input[1] != "n2" {
			t.Errorf("output aliases input: mutating output changed input[1] to %q", input[1])
		}

		input[2] = "mutated-in"
		if got[1] != "n1" {
			t.Errorf("output aliases input: mutating input changed got[1] to %q", got[1])
		}
	})
}

func TestPairCompleteAndNewestPair(t *testing.T) {
	tests := []struct {
		name       string
		cookies    []string
		states     []string
		wantOK     bool
		wantCookie string
		wantState  string
	}{
		{
			name:    "both_nil",
			cookies: nil,
			states:  nil,
			wantOK:  false,
		},
		{
			name:    "both_empty",
			cookies: []string{},
			states:  []string{},
			wantOK:  false,
		},
		{
			name:    "cookies_empty_states_present",
			cookies: []string{},
			states:  []string{"s1"},
			wantOK:  false,
		},
		{
			name:    "cookies_present_states_empty",
			cookies: []string{"c1"},
			states:  nil,
			wantOK:  false,
		},
		{
			name:       "single_pair",
			cookies:    []string{"c1"},
			states:     []string{"s1"},
			wantOK:     true,
			wantCookie: "c1",
			wantState:  "s1",
		},
		{
			name:       "multiple_picks_first_newest",
			cookies:    []string{"c_newest", "c_older"},
			states:     []string{"s_newest", "s_mid", "s_oldest"},
			wantOK:     true,
			wantCookie: "c_newest",
			wantState:  "s_newest",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if gotComplete := PairComplete(tc.cookies, tc.states); gotComplete != tc.wantOK {
				t.Errorf("PairComplete(%v, %v) = %v, want %v", tc.cookies, tc.states, gotComplete, tc.wantOK)
			}
			gotCookie, gotState, gotOK := NewestPair(tc.cookies, tc.states)
			if gotOK != tc.wantOK || gotCookie != tc.wantCookie || gotState != tc.wantState {
				t.Errorf("NewestPair(%v, %v) = (%q, %q, %v), want (%q, %q, %v)",
					tc.cookies, tc.states, gotCookie, gotState, gotOK, tc.wantCookie, tc.wantState, tc.wantOK)
			}
		})
	}
}

func TestHealthExit(t *testing.T) {
	tests := []struct {
		name   string
		checks []bool
		want   int
	}{
		{name: "nil_slice", checks: nil, want: 0},
		{name: "empty_slice", checks: []bool{}, want: 0},
		{name: "single_true", checks: []bool{true}, want: 0},
		{name: "all_true", checks: []bool{true, true, true}, want: 0},
		{name: "single_false", checks: []bool{false}, want: 1},
		{name: "mixed_first_false", checks: []bool{false, true, true}, want: 1},
		{name: "mixed_middle_false", checks: []bool{true, false, true}, want: 1},
		{name: "mixed_last_false", checks: []bool{true, true, false}, want: 1},
		{name: "all_false", checks: []bool{false, false}, want: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := HealthExit(tc.checks); got != tc.want {
				t.Errorf("HealthExit(%v) = %d, want %d", tc.checks, got, tc.want)
			}
		})
	}
}

func TestProbeOK(t *testing.T) {
	tests := []struct {
		name  string
		codes []int
		want  bool
	}{
		{name: "empty_no_args", codes: nil, want: false},
		{name: "empty_slice", codes: []int{}, want: false},
		{name: "single_200", codes: []int{200}, want: true},
		{name: "multiple_200", codes: []int{200, 200, 200}, want: true},
		{name: "200_and_000", codes: []int{200, 0}, want: false},
		{name: "000_and_200", codes: []int{0, 200}, want: false},
		{name: "single_201", codes: []int{201}, want: false},
		{name: "200_and_201", codes: []int{200, 201}, want: false},
		{name: "200_and_500", codes: []int{200, 500}, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ProbeOK(tc.codes...); got != tc.want {
				t.Errorf("ProbeOK(%v...) = %v, want %v", tc.codes, got, tc.want)
			}
		})
	}
}

func TestCSV(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{in: "", want: nil},
		{in: ",", want: nil},
		{in: ",,", want: nil},
		{in: "a", want: []string{"a"}},
		{in: "a,b", want: []string{"a", "b"}},
		{in: "a,,b", want: []string{"a", "b"}},
		{in: ",a,", want: []string{"a"}},
	}
	for _, tc := range tests {
		if got := csv(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("csv(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestRunCLI(t *testing.T) {
	tests := []struct {
		args []string
		want int
	}{
		{args: nil, want: 2},
		{args: []string{"bogus"}, want: 2},
		// No checks collected must not read as healthy.
		{args: []string{"health"}, want: 2},
		{args: []string{"health", "pass", "pass"}, want: 0},
		{args: []string{"health", "pass", "fail"}, want: 1},
		{args: []string{"health", "maybe"}, want: 2},
		// Empty csv entries are not files: no blank complete pair.
		{args: []string{"pair", ",", ","}, want: 1},
		{args: []string{"pair", "", "state.json"}, want: 1},
		{args: []string{"pair", "cookies.json", "state.json"}, want: 0},
		{args: []string{"probe"}, want: 1},
		{args: []string{"probe", "200", "200"}, want: 0},
		{args: []string{"probe", "200", "403"}, want: 1},
		{args: []string{"validate", "1", "10", "1"}, want: 0},
		{args: []string{"validate", "0", "10", "1"}, want: 1},
		{args: []string{"validate", "2", "10", "1"}, want: 2},
		{args: []string{"prune", "-1", "a"}, want: 2},
		{args: []string{"prune", "1", "a", "b"}, want: 0},
	}
	for _, tc := range tests {
		if got := run(tc.args); got != tc.want {
			t.Errorf("run(%v) = %d, want %d", tc.args, got, tc.want)
		}
	}
}
