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
		"ReconcileSignal":        ReconcileSignal{Name: "s", Namespace: "ns"},
		"ReconcileSignalSource":  ReconcileSignalSource{Name: "src", Namespace: "ns"},
		"ReconcileSignalAdapter": ReconcileSignalAdapter{Name: "ad", Namespace: "ns"},
		"ReconcileResult":        ReconcileResult{RequeueAfter: 30 * time.Second},
		"NormalizedSignal": NormalizedSignal{
			InitiationID: "i-1", SignalID: "m-1", ConversationIDRaw: json.RawMessage(`"c-1"`),
			Labels: map[string]string{"team": "ops"}, Title: "disk", Payload: "disk 91%",
			Kind: "alert", Severity: "warning", Reader: "reader-key",
		},
		"AcceptInbound": AcceptInbound{
			Source: "src", ScopeAdapter: "ad",
			Signals: []NormalizedSignal{{InitiationID: "i-1", Payload: "x"}},
		},
		"Accepted":     Accepted{InvocationID: "inv", TaskIDs: []string{"t-1", "t-2"}, Filtered: true},
		"IngestSignal": IngestSignal{Source: "src", Signal: NormalizedSignal{InitiationID: "i-1"}, CommandID: "cmd-1"},
		"Ingested":     Ingested{},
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
