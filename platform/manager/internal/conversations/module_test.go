package conversations_test

import (
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/inputqueue"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/foundation/state/kube"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/test/modtest"
)

const moduleNS = "agent-ops"

func deps(t *testing.T, h *modtest.Host) conversations.Deps {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&agentopsv1alpha1.Conversation{}).Build()
	convs, err := kube.Open(c, moduleNS, kube.ConversationLayout())
	if err != nil {
		t.Fatal(err)
	}
	runs, err := kube.OpenAppended(c, moduleNS, kube.RunsLayout())
	if err != nil {
		t.Fatal(err)
	}
	blobs := kube.OpenBlobs(c, moduleNS)
	return conversations.Deps{
		Client: c, Reader: c, Scheme: scheme,
		Namespaces:    kernel.Namespaces{Control: moduleNS, Conversations: moduleNS},
		Conversations: convs, Runs: runs, Blobs: blobs,
		Inputs:    &inputqueue.Queue{Bus: h.Env().Bus, Conversations: convs},
		MaxQueued: 2, MaxActiveConversations: 5, MaxActiveMembers: 5,
	}
}

func composed(t *testing.T) *modtest.Host {
	t.Helper()
	h := modtest.New(t)
	h.Compose(conversations.Name, conversations.Entry(deps(t, h)))
	return h
}

func TestTheConversationsModuleStartsAloneAndAnswersTheBacklog(t *testing.T) {
	h := composed(t)
	got, err := modtest.Ask[contract.BacklogQuery, contract.Backlog](h, conversations.Name, contract.BacklogQuery{})
	if err != nil {
		t.Fatalf("an empty store has no backlog to ask about: %v", err)
	}
	if got.Data.Full {
		t.Fatal("no pending conversation, so the backlog is not full")
	}
}

func TestTheConversationsModuleRefusesAClaimantThatNoLongerExists(t *testing.T) {
	h := composed(t)
	_, err := modtest.Send[contract.Originate, contract.OriginateResult](h, conversations.Name, contract.Originate{
		Signal:   contract.OriginatingSignal{Name: "sig-1", SourceRef: "src", InitiationID: "i-1", Kind: "alert", Payload: "x"},
		Claimant: contract.Claimant{Kind: contract.ClaimantPipeline, Name: "gone"},
	})
	if err == nil {
		t.Fatal("a claimant deleted between claim and origination must be refused, not routed to nothing")
	}
}

func TestAnAbsentConversationsModuleRefuses(t *testing.T) {
	h := modtest.New(t) // nothing composed
	_, err := modtest.Send[contract.CloseConversation, contract.ConversationClosed](h, conversations.Name, contract.CloseConversation{Name: "c"})
	if !errors.Is(err, kernel.ErrModuleAbsent) {
		t.Fatalf("a call to an absent module must refuse with ErrModuleAbsent, got %v", err)
	}
}

func TestTheConversationsModuleRefusesToComposeWithoutItsDependencies(t *testing.T) {
	if _, err := conversations.Entry(conversations.Deps{})(modtest.New(t).Env()); err == nil {
		t.Fatal("an entry missing its client, state and queue must fail at composition, not at the first call")
	}
}

func TestTheConversationsModuleClosesANamedConversationThatIsGone(t *testing.T) {
	h := composed(t)
	if _, err := modtest.Send[contract.CloseConversation, contract.ConversationClosed](h, conversations.Name,
		contract.CloseConversation{Name: "never-existed", Reason: "done"}); err != nil {
		t.Fatalf("a conversation that is gone is already closed: %v", err)
	}
}
