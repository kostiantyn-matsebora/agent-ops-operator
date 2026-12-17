package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Unit is one claimed input as the manager handed it over. Raw is forwarded to
// the harness exactly as received: the manager owns the unit's shape, and this
// container interprets only the two fields it supervises by.
type Unit struct {
	RunID   string
	LeaseMs int
	Raw     json.RawMessage
}

// parseUnit reads the supervision fields out of a work unit and refuses one
// that cannot be supervised, rather than guessing a lease.
func parseUnit(raw []byte) (Unit, error) {
	var head struct {
		RunID   string `json:"runId"`
		LeaseMs int    `json:"leaseMs"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return Unit{}, fmt.Errorf("decode work unit: %w", err)
	}
	if head.RunID == "" {
		return Unit{}, errors.New("work unit carries no runId")
	}
	if head.LeaseMs <= 0 {
		return Unit{}, fmt.Errorf("work unit %s carries no positive leaseMs", head.RunID)
	}
	return Unit{RunID: head.RunID, LeaseMs: head.LeaseMs, Raw: json.RawMessage(raw)}, nil
}

// FailReason is the reason `POST /work/failed` carries. The manager owns the
// vocabulary; a harness may also supply its own on a `failed` status.
type FailReason string

const (
	ReasonTimeout       FailReason = "timeout"
	ReasonHarnessExited FailReason = "harness-exited"
	ReasonStartFailed   FailReason = "start-failed"
	reasonUnspecified   FailReason = "failed"
)

var controlChars = regexp.MustCompile(`[\x00-\x1f\x7f]+`)

// sanitize strips control characters from text that came from a peer, so it
// cannot forge a log line.
func sanitize(s string) string {
	return controlChars.ReplaceAllString(s, " ")
}
