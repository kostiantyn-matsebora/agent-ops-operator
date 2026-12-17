package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Configuration is environment, set by the manager's pod builder, with the
// names the runtime used before this container took the protocol over.
const (
	envControlURL = "CONTROL_URL"
	envConvo      = "CONVO_ID"
	envPod        = "POD_NAME"
	envRunAPI     = "RUN_API_ADDR"
	envRunTimeout = "RUN_TIMEOUT_MS"
	envIdleTTL    = "RUNTIME_IDLE_TTL_M"

	defaultRunAPI     = "127.0.0.1:8090"
	defaultRunTimeout = 3600000
	defaultIdleTTLMin = 10
)

// The report delivery budget is what the runtimes used: sixty attempts ten
// seconds apart, so a manager outage of ten minutes does not discard a result.
const (
	reportTries = 60
	reportDelay = 10 * time.Second
	// The cancel wait is how long a harness may take to stop a cancelled run
	// before it is called deaf. The host answers a cancel it cannot honour by
	// exiting the process, so a live harness stops far sooner than this.
	cancelWait   = 2 * time.Minute
	cancelPoll   = time.Second
	readyPoll    = time.Second
	claimBackoff = 5 * time.Second
)

type config struct {
	controlURL string
	convo      string
	consumer   string // the pod's name, the identity a restart gets its claim back by
	runAPI     string
	runTimeout time.Duration
	idleTTL    time.Duration
}

func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		controlURL: strings.TrimSuffix(getenv(envControlURL), "/"),
		convo:      getenv(envConvo),
		consumer:   getenv(envPod),
		runAPI:     getenv(envRunAPI),
	}
	if c.runAPI == "" {
		c.runAPI = defaultRunAPI
	}
	if err := c.require(); err != nil {
		return config{}, err
	}
	runMs, err := positive(getenv, envRunTimeout, defaultRunTimeout)
	if err != nil {
		return config{}, err
	}
	idleMin, err := positive(getenv, envIdleTTL, defaultIdleTTLMin)
	if err != nil {
		return config{}, err
	}
	c.runTimeout = time.Duration(runMs) * time.Millisecond
	c.idleTTL = time.Duration(idleMin) * time.Minute
	return c, nil
}

func (c config) require() error {
	var missing []string
	for _, e := range []struct{ name, value string }{
		{envControlURL, c.controlURL}, {envConvo, c.convo}, {envPod, c.consumer},
	} {
		if e.value == "" {
			missing = append(missing, e.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s", errMissingEnv, strings.Join(missing, ", "))
	}
	return nil
}

var errMissingEnv = errors.New("required environment is unset")

func positive(getenv func(string) string, name string, def int) (int, error) {
	raw := getenv(name)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s %q must be a positive integer", name, raw)
	}
	return n, nil
}

func (c config) settings() settings {
	return settings{
		RunTimeout: c.runTimeout, IdleTTL: c.idleTTL,
		CancelWait: cancelWait, CancelPoll: cancelPoll, ReadyPoll: readyPoll,
		ClaimBackoff: claimBackoff, ReportDelay: reportDelay, ReportTries: reportTries,
	}
}
