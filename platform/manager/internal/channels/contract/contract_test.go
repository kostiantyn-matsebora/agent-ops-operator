package contract

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"testing"
	"time"
)

// samples holds one populated value per exported contract type. The coverage
// test below fails when a type is added without a sample, so a new contract
// type cannot skip the round trip.
func samples() map[string]any {
	return map[string]any{
		"ChannelQuery":  ChannelQuery{Name: "tg"},
		"ChannelExists": ChannelExists{Exists: true},
		"ChatTextQuery": ChatTextQuery{Text: "/ops check"},
		"ChatText":      ChatText{Addressed: true, Target: "ops", Task: "check", AnswersInPlace: true},
		"Choice":        Choice{Label: "ops", Command: "/ops"},
		"Notify":        Notify{Channel: "tg", InReplyTo: "m-1", Text: "unwired", Choices: []Choice{{Label: "a", Command: "/a"}}},
		"Notified":      Notified{},
		"AnswerCommand": AnswerCommand{Channel: "tg", Text: "/help", Sender: "p", Message: "m-1", Reader: "r"},
		"Answered":      Answered{Outcome: OutcomeAnswered},

		"ReconcileChannel":        ReconcileChannel{Name: "tg", Namespace: "agent-ops"},
		"ReconcileChannelAdapter": ReconcileChannelAdapter{Name: "telegram", Namespace: "agent-ops"},
		"ReconcileResult":         ReconcileResult{RequeueAfter: 30 * time.Second},
		"AcknowledgeOp":           AcknowledgeOp{Adapter: "telegram", ID: "input:c1:in-1:tg"},
		"OpAcknowledged":          OpAcknowledged{Consumed: false, DeliveryTTLSeconds: 600},
		"CompleteOp":              CompleteOp{ID: "topic:c1:uid:tg", ThreadID: "t-1", Error: "rate limited"},
		"OpCompleted":             OpCompleted{},
		"SetChannelStatus":        SetChannelStatus{Channel: "tg", Ready: true, Reason: "AdapterReady", Message: "ok"},
		"ChannelStatusSet":        ChannelStatusSet{},
		"FanOutThread":            FanOutThread{Conversation: "conv-1"},
		"ThreadFannedOut":         ThreadFannedOut{Owed: []string{"tg"}},
		"ConversationRef":         ConversationRef{Name: "fox-1", ID: "uid-1", CorrelationID: "init-1", Title: "t", Reopens: 2},
		"EnqueueOp": EnqueueOp{
			Kind: EnqueueMessage, Channel: "tg", Adapter: "telegram", Conversation: &ConversationRef{Name: "fox-1"},
			ThreadID: ptr("t-1"), Message: &Message{Kind: MsgAnswer, Body: "done"}, Topic: &TopicDescriptor{Conversation: "fox-1"},
		},
		"OpEnqueued":            OpEnqueued{},
		"DeleteOpPending":       DeleteOpPending{Conversation: "fox-1", ConversationID: "uid-1", Channel: "tg"},
		"DeleteOpPendingAnswer": DeleteOpPendingAnswer{Pending: true},
	}
}

func TestEveryContractTypeSurvivesAnEncodeAndDecode(t *testing.T) {
	for name, in := range samples() {
		t.Run(name, func(t *testing.T) {
			raw, err := json.Marshal(in)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			out := reflect.New(reflect.TypeOf(in))
			if err := json.Unmarshal(raw, out.Interface()); err != nil {
				t.Fatalf("decode %s: %v", raw, err)
			}
			if !reflect.DeepEqual(in, out.Elem().Interface()) {
				t.Fatalf("round trip changed the value:\n in  %#v\n out %#v\n wire %s", in, out.Elem().Interface(), raw)
			}
		})
	}
}

func TestEveryExportedContractTypeHasASample(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "contract.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var declared []string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			if ts := spec.(*ast.TypeSpec); ts.Name.IsExported() {
				declared = append(declared, ts.Name.Name)
			}
		}
	}
	sampled := make([]string, 0, len(declared))
	for name := range samples() {
		sampled = append(sampled, name)
	}
	sort.Strings(declared)
	sort.Strings(sampled)
	if !reflect.DeepEqual(declared, sampled) {
		t.Fatalf("contract types %v, round-trip samples %v: every exported type needs a sample", declared, sampled)
	}
}

func ptr(s string) *string { return &s }
