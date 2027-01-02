// Trace events are a read-only tap (design runtime-trace, RT-8): they must
// never change what the model is asked, what tool arguments execute, the
// reply, or the completion report. These tests drive the SAME script with
// tracing off (a nil Agent.Trace) and tracing live, and assert the parts of
// the result RT-8 protects stay byte-for-byte equal.
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/lib/workclient"
)

// liveTracer starts a TraceSender against a server that accepts every
// batch, ticking on demand rather than a real clock.
func liveTracer(t *testing.T, convo string) *workclient.TraceSender {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	control := &workclient.Control{BaseURL: srv.URL, Convo: convo, HTTP: &http.Client{Timeout: 2 * time.Second}}
	return workclient.NewTraceSender(ctx, control, make(chan time.Time)) // never ticks: nothing a test needs to wait on.
}

func TestTracingNeverChangesTheReportOrTheReply(t *testing.T) {
	unit := workclient.WorkUnit{RunID: "r1", Convo: "c", PromptText: "q", AllowedTools: "Read"}

	withoutTrace, _ := newAgent(t, &scripted{replies: []Message{
		toolCall("Read", `{"path":"f.txt"}`), text("it says contents"),
	}})
	resWithout := withoutTrace.Run(context.Background(), unit)

	withTrace, _ := newAgent(t, &scripted{replies: []Message{
		toolCall("Read", `{"path":"f.txt"}`), text("it says contents"),
	}})
	withTrace.Trace = liveTracer(t, "c")
	resWith := withTrace.Run(context.Background(), unit)

	if resWithout.Status != resWith.Status || resWithout.Result != resWith.Result || resWithout.Brief != resWith.Brief {
		t.Errorf("status/result/brief differ:\nwithout=%+v\nwith=%+v", resWithout, resWith)
	}
	if !reflect.DeepEqual(resWithout.Turns, resWith.Turns) {
		t.Errorf("turns differ:\nwithout=%+v\nwith=%+v", resWithout.Turns, resWith.Turns)
	}
	if !reflect.DeepEqual(resWithout.ToolCalls, resWith.ToolCalls) {
		t.Errorf("toolCalls differ:\nwithout=%+v\nwith=%+v", resWithout.ToolCalls, resWith.ToolCalls)
	}
}

func TestTracingNeverChangesWhatIsSentToTheModel(t *testing.T) {
	unit := workclient.WorkUnit{RunID: "r1", Convo: "c", PromptText: "q", AllowedTools: "Read"}

	withoutTrace, _ := newAgent(t, &scripted{replies: []Message{
		toolCall("Read", `{"path":"f.txt"}`), text("it says contents"),
	}})
	withoutTrace.Run(context.Background(), unit)
	sentWithout := withoutTrace.Chat.(*scripted).sent

	withTrace, _ := newAgent(t, &scripted{replies: []Message{
		toolCall("Read", `{"path":"f.txt"}`), text("it says contents"),
	}})
	withTrace.Trace = liveTracer(t, "c")
	withTrace.Run(context.Background(), unit)
	sentWith := withTrace.Chat.(*scripted).sent

	if !reflect.DeepEqual(sentWithout, sentWith) {
		t.Errorf("messages sent to the model differ:\nwithout=%+v\nwith=%+v", sentWithout, sentWith)
	}
}

func TestTraceToolCallIDFallsBackToACounterWhenTheVendorSendsNone(t *testing.T) {
	rs := &runState{}
	first := traceToolCallID(ToolCall{}, rs)
	second := traceToolCallID(ToolCall{}, rs)
	if first == second {
		t.Errorf("fallback ids must be distinct per call: both %q", first)
	}

	withID := traceToolCallID(ToolCall{ID: "vendor-id"}, rs)
	if withID != "vendor-id" {
		t.Errorf("a vendor-supplied id must win: got %q", withID)
	}
}
