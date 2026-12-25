package contract

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"testing"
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
