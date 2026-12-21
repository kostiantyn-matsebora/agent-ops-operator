package channelclient

import (
	"testing"
	"time"
)

// The budget is the delivery TTL the acknowledgement started, less a margin that
// still leaves room to report the outcome.
func TestRetryBudgetIsTheDeliveryTTLLessAReportMargin(t *testing.T) {
	cases := []struct {
		ttl  time.Duration
		want time.Duration
	}{
		{10 * time.Minute, 10*time.Minute - maxReportMargin}, // stable
		{2 * time.Minute, 2*time.Minute - 12*time.Second},    // ephemeral
		{5 * time.Minute, 5*time.Minute - maxReportMargin},   // topic operation
		{0, DefaultRetryBudget},                              // an older manager states none
	}
	for _, tc := range cases {
		op := &Op{deliveryTTL: tc.ttl}
		if got := op.RetryBudget(); got != tc.want {
			t.Fatalf("deliveryTTL=%v: budget %v, want %v", tc.ttl, got, tc.want)
		}
		if tc.ttl > 0 && op.RetryBudget() >= tc.ttl {
			t.Fatalf("the budget %v must stay strictly inside the delivery TTL %v", op.RetryBudget(), tc.ttl)
		}
	}
}
