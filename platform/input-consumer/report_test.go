package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestReportDeliveryRetriesOnlyWhatARetryCanChange(t *testing.T) {
	t.Parallel()
	status := func(code int) error { return &StatusError{Path: pathWorkDone, Status: code, Body: "x"} }
	cases := []struct {
		name      string
		errs      []error
		wantCalls int
		wantLog   string
	}{
		{"success is one call", nil, 1, ""},
		{"a transport error is retried", []error{errors.New("connection refused")}, 2, ""},
		{"a 503 is retried", []error{status(503)}, 2, ""},
		{"a 408 is retried", []error{status(408)}, 2, ""},
		{"a 429 is retried", []error{status(429)}, 2, ""},
		{"a 400 is refused permanently", []error{status(400)}, 1, "refused permanently"},
		{"a 409 is refused permanently", []error{status(409)}, 1, "refused permanently"},
		{"a report that is no JSON object is refused permanently", []error{ErrBadReport}, 1, "refused permanently"},
		{"a budget that runs out is logged", []error{status(502), status(502), status(502)}, 3, "undelivered after 3 attempts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logged bytes.Buffer
			r := newRig(t)
			r.c.log = log.New(&logged, "", 0)
			r.mgr.doneErrs = tc.errs

			err := r.c.report(context.Background(), unit("run-1", 9000), outcome{kind: outcomeDone, report: []byte(`{}`)})
			if err != nil {
				t.Fatalf("report = %v: a report that cannot be delivered never stops the loop", err)
			}
			if got := r.rec.count("done"); got != tc.wantCalls {
				t.Fatalf("done called %d times, want %d", got, tc.wantCalls)
			}
			if tc.wantLog == "" && logged.Len() != 0 {
				t.Fatalf("unexpected log %q", logged.String())
			}
			if !strings.Contains(logged.String(), tc.wantLog) {
				t.Fatalf("log %q lacks %q", logged.String(), tc.wantLog)
			}
		})
	}
}

func TestAnUndeliveredReportLogsTheStatusAndBodyWithoutControlCharacters(t *testing.T) {
	t.Parallel()
	var logged bytes.Buffer
	r := newRig(t)
	r.c.log = log.New(&logged, "", 0)
	r.mgr.doneErrs = []error{&StatusError{Path: pathWorkDone, Status: http.StatusBadRequest, Body: sanitize("bad\nfield: turns")}}

	_ = r.c.report(context.Background(), unit("run-1", 9000), outcome{kind: outcomeDone, report: []byte(`{}`)})
	if got := logged.String(); !strings.Contains(got, "400") || !strings.Contains(got, "bad field: turns") || strings.Count(got, "\n") != 1 {
		t.Fatalf("log %q", got)
	}
}

func TestAFailedReportIsDeliveredWithTheSameRule(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.failedErrs = []error{&StatusError{Status: 503}, &StatusError{Status: 409}}
	err := r.c.report(context.Background(), unit("run-1", 9000), outcome{kind: outcomeFail, reason: ReasonTimeout})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.rec.count("failed:timeout"); got != 2 {
		t.Fatalf("failed called %d times, want 2: a 503 retried and a 409 not", got)
	}
}

func TestAnAbandonedRunReportsNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	if err := r.c.report(context.Background(), unit("run-1", 9000), outcome{kind: outcomeAbandon}); err != nil {
		t.Fatal(err)
	}
	if got := r.rec.all(); len(got) != 0 {
		t.Fatalf("events %v", got)
	}
}

func TestStoppingDuringDeliveryIsNotSwallowed(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.mgr.doneErrs = []error{errors.New("down")}
	err := r.c.report(ctx, unit("run-1", 9000), outcome{kind: outcomeDone, report: []byte(`{}`)})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("report = %v", err)
	}
}

func TestTheDeliveryDelayBetweenAttemptsIsTheConfiguredOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.mgr.doneErrs = []error{errors.New("down"), errors.New("down")}
	_ = r.c.report(context.Background(), unit("run-1", 9000), outcome{kind: outcomeDone, report: []byte(`{}`)})
	if got := r.clk.slept(); len(got) != 2 || got[0] != 10*time.Second {
		t.Fatalf("sleeps %v", got)
	}
}
