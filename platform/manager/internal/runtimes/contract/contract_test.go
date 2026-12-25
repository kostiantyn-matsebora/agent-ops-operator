package contract

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// samples holds one populated value per exported contract type. The coverage
// test below fails when a type is added without a sample, so a new contract
// type cannot skip the round trip.
func samples() map[string]any {
	backend := Backend{
		Image: "runtime:1", ServiceAccount: "agentops-runtime", ControlURL: "http://manager:8080",
		IdleTTLMinutes: 5, ContextClaim: "agentops-context", WorkspaceClaim: "agentops-workspace",
		ContextStorage: "volume", ContinuityPossible: true, ContextSync: true, EgressMediation: true,
		ActingCoordinator: "fleet",
	}
	binding := PersistenceBinding{ClaimName: "mine", VolumeName: "pv"}
	return map[string]any{
		"ResolveRuntime":     ResolveRuntime{ConversationID: "uid-1"},
		"Backend":            backend,
		"PersistenceBinding": binding,
		"SnapshotExecution": SnapshotExecution{
			Pipeline: "ha-ops", RuntimeRef: "default", ProfileName: "ops", ServiceAccountName: "ops-sa",
			Context: &binding, Workspace: &PersistenceBinding{VolumeName: "pv"},
		},
		"ExecutionSnapshot": ExecutionSnapshot{
			RuntimeRef: "default", ServiceAccountName: "ops-sa", ContextClaim: "c", WorkspaceClaim: "w",
		},
		"BuildPod": BuildPod{ConversationID: "uid-1", MCPConfigMap: "agentops-mcp-conv-x", ContextLost: true},
		"PodBuilt": PodBuilt{
			Manifest: []byte(`{"kind":"Pod"}`), Name: "agentops-conv-x", Backend: backend,
			Mediation: &Mediation{Enforced: true, Reason: "AllEndpointsMediated", Message: "1 enforced"},
		},
		"Mediation":    Mediation{Enforced: false, Reason: "OpaqueConfig", Message: "raw"},
		"EnvRef":       EnvRef{Secret: "model-credential"},
		"CompileBound": CompileBound{MCPConfigs: []string{"mcp-a", "mcp-b"}},
		"CompiledMCP": CompiledMCP{
			JSON: `{}`, EnvRefs: []EnvRef{{Secret: "s"}, {ConfigMap: "c"}}, RawConfigMap: "raw",
			Conflict: ConflictRawNotExclusive, Message: "raw beside others",
		},
		"ClassifyPod":  ClassifyPod{Pod: []byte(`{"kind":"Pod"}`), Deadline: 15 * time.Minute, Now: time.Unix(1700000000, 0).UTC()},
		"StartFailure": StartFailure{Reason: "Unschedulable", Message: "no nodes", Storage: true},
		"PodClassification": PodClassification{
			Started: false, Overdue: true, WorkerEverRan: true, Failure: StartFailure{Reason: "ImagePullBackOff"},
		},
		"StartBackoff":      StartBackoff{Failures: 3},
		"StartBackoffWait":  StartBackoffWait{Wait: 40 * time.Second},
		"ReleaseIfDraining": ReleaseIfDraining{Conversation: "fox-1", Pod: []byte(`{"kind":"Pod"}`)},
		"DrainReleased":     DrainReleased{Released: true},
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

// The contract names no ConversationRecord and no CRD type, and imports nothing
// of Kubernetes: a conversation is named by its ID, and the pod comes back
// serialized (task 9.1).
func TestTheContractImportsNothingOfTheManagerOrKubernetes(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "contract.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range file.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if strings.Contains(path, ".") {
			t.Errorf("the contract imports %q: it carries plain data only", path)
		}
	}
	src, err := parser.ParseFile(token.NewFileSet(), "contract.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	ast.Inspect(src, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && (id.Name == "ConversationRecord" || strings.HasPrefix(id.Name, "corev1")) {
			t.Errorf("the contract names %s", id.Name)
		}
		return true
	})
}
