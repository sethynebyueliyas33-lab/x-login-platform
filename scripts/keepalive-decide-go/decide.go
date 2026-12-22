package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type StateVerdict int

const (
	StateOK StateVerdict = iota
	StateMissing
	StateEmpty
	StateInvalidJSON
)

func (v StateVerdict) String() string {
	switch v {
	case StateOK:
		return "ok"
	case StateMissing:
		return "missing"
	case StateEmpty:
		return "empty"
	case StateInvalidJSON:
		return "invalid-json"
	default:
		return fmt.Sprintf("StateVerdict(%d)", int(v))
	}
}

func ValidateState(exists bool, size int64, validJSON bool) StateVerdict {
	if !exists {
		return StateMissing
	}
	if size <= 0 {
		return StateEmpty
	}
	if !validJSON {
		return StateInvalidJSON
	}
	return StateOK
}

func ShouldBackup(v StateVerdict) bool {
	return v == StateOK
}

func PrunePlan(newestFirst []string, keep int) ([]string, error) {
	if keep < 0 {
		return nil, errors.New("keep must be non-negative")
	}
	if len(newestFirst) <= keep {
		return []string{}, nil
	}
	toDelete := make([]string, len(newestFirst)-keep)
	copy(toDelete, newestFirst[keep:])
	return toDelete, nil
}

func PairComplete(cookies, states []string) bool {
	return len(cookies) > 0 && len(states) > 0
}

func NewestPair(cookies, states []string) (string, string, bool) {
	if !PairComplete(cookies, states) {
		return "", "", false
	}
	return cookies[0], states[0], true
}

func HealthExit(checks []bool) int {
	for _, ok := range checks {
		if !ok {
			return 1
		}
	}
	return 0
}

func ProbeOK(codes ...int) bool {
	if len(codes) == 0 {
		return false
	}
	for _, code := range codes {
		if code != 200 {
			return false
		}
	}
	return true
}

// CLI mirrors the shell call sites so decisions can be checked by hand:
//
//	keepalive-decide validate <exists 0|1> <size> <valid-json 0|1>
//	keepalive-decide prune <keep> <newest-first names...>
//	keepalive-decide pair <cookies-csv> <states-csv>   (empty string = none)
//	keepalive-decide health <pass|fail...>
//	keepalive-decide probe <http-codes...>
//
// Exit codes: 0 = positive verdict, 1 = negative verdict, 2 = usage.
func usage() int {
	fmt.Fprintln(os.Stderr, "usage: keepalive-decide validate|prune|pair|health|probe ...")
	return 2
}

func bit(s string) (bool, bool) {
	switch s {
	case "1":
		return true, true
	case "0":
		return false, true
	}
	return false, false
}

// csv splits a comma list, dropping empty entries: "," or "a,,b"
// must not count as present files (pair "," "," used to report a
// complete blank pair and exit 0).
func csv(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func run(args []string) int {
	if len(args) == 0 {
		return usage()
	}
	switch args[0] {
	case "validate":
		if len(args) != 4 {
			return usage()
		}
		exists, ok1 := bit(args[1])
		validJSON, ok2 := bit(args[3])
		size, err := strconv.ParseInt(args[2], 10, 64)
		if !ok1 || !ok2 || err != nil {
			return usage()
		}
		v := ValidateState(exists, size, validJSON)
		fmt.Println(v)
		if !ShouldBackup(v) {
			return 1
		}
		return 0
	case "prune":
		if len(args) < 2 {
			return usage()
		}
		keep, err := strconv.Atoi(args[1])
		if err != nil {
			return usage()
		}
		del, err := PrunePlan(args[2:], keep)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		for _, name := range del {
			fmt.Println(name)
		}
		return 0
	case "pair":
		if len(args) != 3 {
			return usage()
		}
		c, st, ok := NewestPair(csv(args[1]), csv(args[2]))
		if !ok {
			fmt.Println("incomplete")
			return 1
		}
		fmt.Println(c, st)
		return 0
	case "health":
		// No checks is a usage error, not "all green": a caller
		// that failed to collect checks must not read as healthy
		// (probe with no codes already fails the same way).
		if len(args) < 2 {
			return usage()
		}
		checks := make([]bool, 0, len(args)-1)
		for _, a := range args[1:] {
			if a != "pass" && a != "fail" {
				return usage()
			}
			checks = append(checks, a == "pass")
		}
		code := HealthExit(checks)
		if code == 0 {
			fmt.Println("all green")
		} else {
			fmt.Println("problems found")
		}
		return code
	case "probe":
		codes := make([]int, 0, len(args)-1)
		for _, a := range args[1:] {
			n, err := strconv.Atoi(a)
			if err != nil {
				return usage()
			}
			codes = append(codes, n)
		}
		if ProbeOK(codes...) {
			fmt.Println("ok")
			return 0
		}
		fmt.Println("fail")
		return 1
	default:
		return usage()
	}
}

func main() {
	os.Exit(run(os.Args[1:]))
}
