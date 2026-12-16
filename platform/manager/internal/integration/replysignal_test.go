// TestAddressedReplyBypassesCooldownWhileAnUnaddressedRepeatStillCoolsDown
// is the one reply-lane scenario (channel-output-only, section 3.3) that
// genuinely needs the real SignalReconciler running (through
// drainIngestTasks' own consumeNewSignals stand-in) rather than a bare
// httpapi.Server: proving the CONTRAST between an addressed reply (never
// cooldown-checked — httpapi/replysignal.go never calls signalroute at all)
// and an unaddressed chat signal repeating the same initiationId (routed
// through the UNCHANGED signalroute/cooldown.go) needs that second path
// actually running.
package integration

import (
	"context"
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

func TestAddressedReplyBypassesCooldownWhileAnUnaddressedRepeatStillCoolsDown(t *testing.T) {
	mkProfile(t, "prof-replycool")
	mkChannel(t, "chan-replycool", "telegram")
	// A chat source defaults its cooldown OFF (internal/signalroute/cooldown.go's
	// recoverCooldown) — the contrast this test proves needs an EXPLICIT
	// non-zero value, unlike mkChatSource's own fixture.
	src := &agentopsv1alpha1.SignalSource{}
	src.Name, src.Namespace = "src-replycool", ns
	src.Spec.Adapter = "telegram"
	src.Spec.Config = &runtime.RawExtension{Raw: []byte(`{"chatId":"-100","channel":"chan-replycool"}`)}
	src.Spec.CooldownHours = 6
	if err := k8sClient.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	mkPipeline(t, "replycool-pipe", []string{"src-replycool"}, []string{"chan-replycool"}, "prof-replycool")
	reconcilePipeline(t, "replycool-pipe")
	srv := apiServer()

	// Open the conversation with a fresh, unaddressed chat origination.
	rec := chatSignal(t, srv, "src-replycool", "chan-replycool", "first question")
	if rec.Code != 202 {
		t.Fatalf("origination: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	convs := convsBoundTo(t, "chan-replycool")
	if len(convs) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(convs))
	}
	conv := convs[0]
	convID, correlationID := string(conv.UID), conv.Spec.CorrelationID
	if correlationID == "" {
		t.Fatal("the opened conversation must carry a correlationId to reply against")
	}
	t.Cleanup(func() { cleanupConversation(t, conv.Name) })
	key := types.NamespacedName{Namespace: ns, Name: conv.Name}

	// Two quick ADDRESSED replies both land — cooldown is never consulted
	// for them (httpapi/replysignal.go bypasses signalroute entirely).
	for i, text := range []string{"reply one", "reply two"} {
		replyRec := adapterReq(srv, "POST", "/signal/inbound", map[string]any{
			"source": "src-replycool",
			"signals": []map[string]any{{
				"initiationId": correlationID, "conversationId": convID, "kind": "chat",
				"payload": text, "signalId": fmt.Sprintf("replycool-%d", i),
				"labels": map[string]string{"agentops.dev/channel": "chan-replycool"},
			}},
		}, testMasterToken)
		if replyRec.Code != 202 {
			t.Fatalf("reply %d: %d %s", i, replyRec.Code, replyRec.Body.String())
		}
	}
	drainIngestTasks(t)
	var reloaded agentopsv1alpha1.Conversation
	if err := k8sClient.Get(context.Background(), key, &reloaded); err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Spec.Inputs) != 3 { // 1 origination + 2 replies
		t.Fatalf("both quick replies must land, want 3 inputs, got %d: %+v", len(reloaded.Spec.Inputs), reloaded.Spec.Inputs)
	}

	// A further UNADDRESSED chat signal repeating the SAME initiationId
	// takes the pre-existing, unmodified cooldown path — it must still cool
	// down, exactly as before this change.
	rec = adapterReq(srv, "POST", "/signal/inbound", map[string]any{
		"source": "src-replycool",
		"signals": []map[string]any{{
			"initiationId": correlationID, "kind": "chat", "payload": "same question again",
			"labels": map[string]string{"agentops.dev/channel": "chan-replycool"},
		}},
	}, testMasterToken)
	if rec.Code != 202 {
		t.Fatalf("repeat origination: %d %s", rec.Code, rec.Body.String())
	}
	drainIngestTasks(t)
	if err := k8sClient.Get(context.Background(), key, &reloaded); err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Spec.Inputs) != 3 {
		t.Fatalf("a cooled-down repeat must append no input, want 3, got %d: %+v", len(reloaded.Spec.Inputs), reloaded.Spec.Inputs)
	}
	if n := len(convsBoundTo(t, "chan-replycool")); n != 1 {
		t.Fatalf("a cooled-down repeat must open no second conversation, got %d", n)
	}
}
