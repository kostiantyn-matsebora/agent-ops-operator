package kube

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/state"
)

const (
	leaseTokenField = "leaseToken"
	secretToken     = "bus-claim-credential"
	conversationCRD = "../../../../../chart/crds/agentops.dev_conversations.yaml"
)

// The lease token is the command bus's credential, and a Conversation's status
// is readable by anyone with read access to it: the kube backend must never
// persist it.
func TestKubeBackendNeverPersistsTheLeaseToken(t *testing.T) {
	rec := state.ConversationRecord{Name: "conv-1", Inflight: &state.InflightRun{
		RunID: "run-1", TaskUID: "task-1", LeaseToken: secretToken, Consumer: "pod-1", DispatchedAt: time.Unix(1700000000, 0),
	}}
	conv := &agentopsv1alpha1.Conversation{}
	applyStatus(conv, rec)

	raw, err := json.Marshal(conv.Status)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secretToken) || strings.Contains(string(raw), leaseTokenField) {
		t.Fatalf("stored status carries the lease token: %s", raw)
	}
	if got := toRecord(conv).Inflight; got == nil || got.TaskUID != "task-1" || got.Consumer != "pod-1" || got.LeaseToken != "" {
		t.Fatalf("read-back inflight = %+v, want the claim's uid and consumer and no token", got)
	}
}

func TestConversationCRDHasNoLeaseToken(t *testing.T) {
	raw, err := os.ReadFile(conversationCRD)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(leaseTokenField)) {
		t.Fatal("the Conversation CRD must not declare a leaseToken field")
	}
}
