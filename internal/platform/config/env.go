package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// text is a setting, or def when it is empty or not set.
func text(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// address is a setting that holds a URL, without the slash at its end.
func address(key string) string { return strings.TrimRight(os.Getenv(key), "/") }

// yes is a setting that is true or false, or def when it is empty or not set.
func yes(key string, def bool) (bool, error) {
	v, err := strconv.ParseBool(text(key, strconv.FormatBool(def)))
	if err != nil {
		return false, fmt.Errorf("%s must be true or false, not %q", key, os.Getenv(key))
	}
	return v, nil
}

// number is a setting that holds a number ok accepts; want says which those
// are, for the operator.
func number(key string, def int, ok func(int) bool, want string) (int, error) {
	n, err := strconv.Atoi(text(key, strconv.Itoa(def)))
	if err != nil || !ok(n) {
		return 0, fmt.Errorf("%s must be %s", key, want)
	}
	return n, nil
}

func atLeast(least int) func(int) bool { return func(n int) bool { return n >= least } }

func between(least, most int) func(int) bool {
	return func(n int) bool { return n >= least && n <= most }
}
