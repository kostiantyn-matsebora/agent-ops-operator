// createForList is shared by the layout-specific tests that still build
// several conversations to check against (cachedlists_test.go). The index
// behavior itself — every declared index returns exactly its matching set,
// an undeclared one is refused — is now the generic suite's
// (internal/foundation/state/conformance), driven by conversationFixture's own pool.
package kube

import (
	"context"
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state"
)

func createForList(t *testing.T, ctx context.Context, s state.Stores, name, correlationID, pipelineRef, phase string) {
	t.Helper()
	rec := fixtureRecord(name)
	rec.CorrelationID = correlationID
	rec.PipelineRef = pipelineRef
	rec.Phase = phase
	if _, _, err := s.Conversations.Create(ctx, state.Key(name), rec); err != nil {
		t.Fatalf("Create %q: %v", name, err)
	}
}
