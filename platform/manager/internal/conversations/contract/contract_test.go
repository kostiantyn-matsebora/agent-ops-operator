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
		"Claimant": Claimant{Kind: ClaimantPipeline, Name: "ops"},
		"OriginatingSignal": OriginatingSignal{
			Name: "sig-1", SourceRef: "src", InitiationID: "i-1", Kind: "alert", Title: "disk",
			Severity: "warning", Labels: map[string]string{"team": "ops"}, Reader: "r", Payload: "disk 91%",
		},
		"Originate": Originate{
			Signal:   OriginatingSignal{Name: "sig-1", SourceRef: "src", InitiationID: "i-1", Kind: "alert"},
			Claimant: Claimant{Kind: ClaimantCoordinator, Name: "fleet"},
		},
		"OriginateResult": OriginateResult{Outcome: OutcomeCreated, Conversation: "calm-fox"},
		"BacklogQuery":    BacklogQuery{},
		"Backlog":         Backlog{Full: true},
		"DeliverReply": DeliverReply{
			ConversationID: "c-1", InitiationID: "i-1", Channel: "tg", Payload: "/close", Sender: "person",
		},
		"CreateMember": CreateMember{
			Caller: "root-1", Coordinator: "fleet", Entry: "scout", Task: "look", InitiationID: "invoke:scout",
		},
		"MemberCreated":      MemberCreated{Name: "scout-fox"},
		"CloseConversation":  CloseConversation{Name: "root-1", Reason: "done", Cascade: true},
		"ConversationClosed": ConversationClosed{},
		"AppendInput": AppendInput{
			ConversationID: "uid-1", InputID: "escalate:uid-2", Payload: "result", From: "scout-fox", Entry: "scout",
		},
		"InputAppended": InputAppended{},
		"ReplyResult":   ReplyResult{Reason: ReplyDropSelfInput, Conversation: "calm-fox", Performed: true},
		"Turn":          Turn{Model: "m", TokensIn: i64(10), TokensOut: i64(5), CacheReadTokens: i64(2), CacheCreationTokens: i64(1)},
		"ToolCall":      ToolCall{Tool: "Bash", Server: "srv", DurationMs: i64(12), ResultBytes: i64(300)},
		"WorkDone": WorkDone{
			Convo: "uid-1", RunID: "r-1", Status: "succeeded", ExitCode: func() *int32 { v := int32(0); return &v }(),
			RuntimeContextID: "ctx-1", Turns: []Turn{{Model: "m"}}, ToolCalls: []ToolCall{{Tool: "Read"}},
		},
		"ContextReport": ContextReport{
			Kind: "context.skip", Conversation: "uid-1", Reason: "unchanged", Bytes: 9, Files: 2, Quiesced: true,
			Found: true, DurationMs: 4, Error: "e",
		},
		"ClaimWork":             ClaimWork{Conversation: "uid-1", Pod: "pod-a", WaitSeconds: 20},
		"WorkClaimed":           WorkClaimed{Unit: json.RawMessage(`{"id":"u-1"}`)},
		"WorkRecorded":          WorkRecorded{},
		"OrphanSweep":           OrphanSweep{},
		"InputMigration":        InputMigration{},
		"ReconcileConversation": ReconcileConversation{Name: "calm-fox", Namespace: "agent-ops"},
		"ReconcileResult":       ReconcileResult{Requeue: true, RequeueAfter: 5 * time.Second},
		"TraceEvent": TraceEvent{
			Convo: "uid-1", RunID: "r-1", Seq: 1, Kind: TraceKindToolEnd, Text: "t", ToolCallID: "tc-1",
			Tool: "Bash", Arguments: "{}", Output: "ok", Success: func() *bool { v := true; return &v }(), Truncated: true,
		},
		"TraceBatch":    TraceBatch{Events: []TraceEvent{{Convo: "uid-1", RunID: "r-1", Seq: 1, Kind: TraceKindText}}},
		"TraceAccepted": TraceAccepted{},
	}
}

func i64(v int64) *int64 { return &v }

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
	declared := make([]string, 0, 32)
	for _, name := range []string{"contract.go", "work.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		declared = append(declared, exportedTypes(file)...)
	}
	checkSamples(t, declared)
}

func exportedTypes(file *ast.File) []string {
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
	return declared
}

func checkSamples(t *testing.T, declared []string) {
	t.Helper()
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
