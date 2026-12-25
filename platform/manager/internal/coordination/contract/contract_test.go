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
	projection := Projection{
		Name: "root-1", Title: "t", Brief: "b", Phase: "Idle", Pipeline: "fleet", CloseReason: "done",
	}
	return map[string]any{
		"AuthenticateCaller":        AuthenticateCaller{ConversationID: "uid-1", Token: "tok", Reach: ReachActing},
		"Caller":                    Caller{Name: "root-1"},
		"AuthenticateChannelReader": AuthenticateChannelReader{Channel: "desk", Token: "tok"},
		"ChannelReader":             ChannelReader{Name: "desk"},
		"InvokeMember":              InvokeMember{Caller: "root-1", Agent: "scout", Task: "look"},
		"MemberInvoked":             MemberInvoked{Member: "scout-fox", Created: true},
		"CloseCoordinated":          CloseCoordinated{Conversation: "member-1", Caller: "root-1", Reason: "done"},
		"CoordinatedClosed":         CoordinatedClosed{},
		"Escalate":                  Escalate{Conversation: "root-1", Reason: "help"},
		"Escalated":                 Escalated{},
		"StampMove":                 StampMove{Conversation: "root-1"},
		"MoveStamped":               MoveStamped{},
		"Projection":                projection,
		"ReadQuery":                 ReadQuery{Caller: "root-1", Channel: "desk", Target: "member-1"},
		"Read":                      Read{Conversations: []Projection{projection}, Conversation: &projection},
		"ListAgents":                ListAgents{Caller: "root-1"},
		"AgentEntry":                AgentEntry{Name: "scout", Description: "looks"},
		"Agents":                    Agents{Agents: []AgentEntry{{Name: "scout", Description: "looks"}}},
		"ReadTree":                  ReadTree{Caller: "root-1", Target: "member-1"},
		"TreeNode":                  TreeNode{Projection: projection, Members: []*TreeNode{{Projection: Projection{Name: "m"}}}},
		"ListOpenRoots":             ListOpenRoots{Caller: "root-1"},
		"OpenRoot":                  OpenRoot{Name: "r", Title: "t", Brief: "b", Phase: "Idle", Members: []string{"scout"}},
		"OpenRoots":                 OpenRoots{Roots: []OpenRoot{{Name: "r"}}},
		"ReconcileCoordinator":      ReconcileCoordinator{Name: "fleet", Namespace: "agent-ops"},
		"ReconcileResult":           ReconcileResult{RequeueAfter: 30 * time.Second},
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
