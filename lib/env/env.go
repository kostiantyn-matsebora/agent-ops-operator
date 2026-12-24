// Package env holds the environment-variable readers every component's main
// duplicated: a required string, an optional string and an optional int.
package env

import (
	"log"
	"os"
	"strconv"
)

// fatalf is log.Fatalf; a test swaps it to observe the failure without exiting.
var fatalf = log.Fatalf //nolint:gochecknoglobals // test seam: a test swaps it to observe the failure without exiting

// Must returns the value of the required variable key, and exits the process
// through log.Fatalf when it is unset or empty.
func Must(key string) string {
	v := os.Getenv(key)
	if v == "" {
		fatalf("missing required env %s", key)
	}
	return v
}

// Or returns the value of key, or def when it is unset or empty.
func Or(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Int returns key parsed as a base-10 int, or fallback when it is unset,
// empty or unparseable. Any parsed value is kept, zero and negatives included.
func Int(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}
