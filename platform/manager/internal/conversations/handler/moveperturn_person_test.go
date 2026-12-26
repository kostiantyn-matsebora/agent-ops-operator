package handler

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

// A chat signal records origin `signal` and the surface the person typed on.
// An alert records no surface. The surface is what separates the two.
func TestAnsweredAPersonCountsAChatSignalByItsSurface(t *testing.T) {
	sig := state.OriginSignal
	cases := []struct {
		name     string
		recorded []state.RecordedInput
		want     bool
	}{
		{"a channel input", []state.RecordedInput{{Origin: state.OriginChannel}}, true},
		{"a chat signal that records its surface", []state.RecordedInput{{Origin: sig, Surface: "home-telegram"}}, true},
		{"an alert with no surface", []state.RecordedInput{{Origin: sig}}, false},
		{"a member result", []state.RecordedInput{{Origin: state.OriginMember}}, false},
		{"the corrective input", []state.RecordedInput{{Origin: state.OriginManager}}, false},
		{"none", nil, false},
	}
	for _, tc := range cases {
		if got := answeredAPerson(tc.recorded); got != tc.want {
			t.Errorf("%s: answeredAPerson = %v, want %v", tc.name, got, tc.want)
		}
	}
}
