package consumer

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// The standard environment variables sizing every consumer pool, identical in
// every application using this transport.
const (
	// EnvConcurrency sizes every Pool one process runs — one knob for all of
	// them.
	EnvConcurrency = "COMMANDBUS_CONSUMER_CONCURRENCY"
	// EnvHandlerTimeout bounds how long one message may be processed by a
	// pool. At the deadline the handler's context is cancelled and the attempt
	// failed with a retryable code, so a message is never processed forever.
	EnvHandlerTimeout = "COMMANDBUS_HANDLER_TIMEOUT"

	// DefaultConcurrency is a small, safe starting point.
	DefaultConcurrency = 4
)

// ConcurrencyFromEnv resolves the per-pool concurrency, falling back to
// DefaultConcurrency when unset or unparseable.
func ConcurrencyFromEnv() int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(EnvConcurrency)))
	if err != nil || n <= 0 {
		return DefaultConcurrency
	}
	return n
}

// HandlerTimeoutFromEnv resolves the per-message handler timeout, falling back
// to DefaultHandlerTimeout when unset or unparseable.
func HandlerTimeoutFromEnv() time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(os.Getenv(EnvHandlerTimeout)))
	if err != nil || d <= 0 {
		return DefaultHandlerTimeout
	}
	return d
}
