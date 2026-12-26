// Tests for contractOK's one-release grace (design D-f, channel-output-
// only): wire contract "3" is accepted beside "4" while
// Server.RetiredRoutesGraceOver is false (the default), and refused with
// the existing 400 once it is set — "4" is always accepted, and an absent
// or unrecognised value is always refused.
package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestContractOKAcceptsBothValuesDuringGraceAndOnlyTheCurrentOneAfter(t *testing.T) {
	cases := []struct {
		name      string
		contract  string
		graceOver bool
		wantOK    bool
	}{
		{"current value, grace active", "4", false, true},
		{"current value, grace over", "4", true, true},
		{"previous value, grace active", "3", false, true},
		{"previous value, grace over", "3", true, false},
		{"unknown value, grace active", "99", false, false},
		{"unknown value, grace over", "99", true, false},
		{"absent value, grace active", "", false, false},
		{"absent value, grace over", "", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{RetiredRoutesGraceOver: tc.graceOver}
			req := httptest.NewRequestWithContext(context.Background(), "GET", "/channel/ops?adapter=slack&contract="+tc.contract, http.NoBody)
			rec := httptest.NewRecorder()
			got := s.contractOK(rec, req)
			if got != tc.wantOK {
				t.Fatalf("contractOK(contract=%q, graceOver=%v) = %v, want %v",
					tc.contract, tc.graceOver, got, tc.wantOK)
			}
			if !got && rec.Code != 400 {
				t.Fatalf("a refusal must answer 400, got %d: %s", rec.Code, rec.Body.String())
			}
			if !got && tc.contract == "3" && tc.graceOver && !strings.Contains(rec.Body.String(), `\"4\"`) {
				t.Fatalf("a refused %q past the grace must name %q to build against, got %s", tc.contract, "4", rec.Body.String())
			}
		})
	}
}
