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
func usage() {
	fmt.Fprintln(os.Stderr, "usage: keepalive-decide validate|prune|pair|health|probe ...")
	os.Exit(2)
}

func bit(s string) bool {
	if s == "1" {
		return true
	}
	if s == "0" {
		return false
	}
	usage()
	return false
}

func csv(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		usage()
	}
	switch args[0] {
	case "validate":
		if len(args) != 4 {
			usage()
		}
		size, err := strconv.ParseInt(args[2], 10, 64)
		if err != nil {
			usage()
		}
		v := ValidateState(bit(args[1]), size, bit(args[3]))
		fmt.Println(v)
		if !ShouldBackup(v) {
			os.Exit(1)
		}
	case "prune":
		if len(args) < 2 {
			usage()
		}
		keep, err := strconv.Atoi(args[1])
		if err != nil {
			usage()
		}
		del, err := PrunePlan(args[2:], keep)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		for _, name := range del {
			fmt.Println(name)
		}
	case "pair":
		if len(args) != 3 {
			usage()
		}
		c, st, ok := NewestPair(csv(args[1]), csv(args[2]))
		if !ok {
			fmt.Println("incomplete")
			os.Exit(1)
		}
		fmt.Println(c, st)
	case "health":
		checks := make([]bool, 0, len(args)-1)
		for _, a := range args[1:] {
			if a != "pass" && a != "fail" {
				usage()
			}
			checks = append(checks, a == "pass")
		}
		code := HealthExit(checks)
		if code == 0 {
			fmt.Println("all green")
		} else {
			fmt.Println("problems found")
		}
		os.Exit(code)
	case "probe":
		codes := make([]int, 0, len(args)-1)
		for _, a := range args[1:] {
			n, err := strconv.Atoi(a)
			if err != nil {
				usage()
			}
			codes = append(codes, n)
		}
		if ProbeOK(codes...) {
			fmt.Println("ok")
		} else {
			fmt.Println("fail")
			os.Exit(1)
		}
	default:
		usage()
	}
}
