package controller

import (
	"testing"

	channelsdomain "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/channels/domain"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/runtimepod"
)

// TestDeriveCoordinatorTokenMatchesChatPackage pins runtimepod's DUPLICATED
// derivation against chat's own — chat imports runtimepod, so runtimepod
// cannot import chat back, and this package is the one place that can hold
// both and prove they never drift apart.
func TestDeriveCoordinatorTokenMatchesChatPackage(t *testing.T) {
	got := runtimepod.DeriveCoordinatorToken("master-key", "co-a", "root-1")
	want := channelsdomain.DeriveCoordinatorToken("master-key", "co-a", "root-1")
	if got != want {
		t.Fatalf("runtimepod.DeriveCoordinatorToken diverged from channelsdomain.DeriveCoordinatorToken: got %q, want %q", got, want)
	}
}
