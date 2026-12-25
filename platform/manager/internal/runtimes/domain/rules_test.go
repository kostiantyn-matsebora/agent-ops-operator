package domain

import (
	"testing"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/kernel"
)

func TestResolveClaimChain(t *testing.T) {
	for name, tc := range map[string]struct {
		pipeline string
		b        *ClaimBinding
		want     string
	}{
		"no binding takes the release default":    {"p", nil, "release"},
		"a named claim is mounted as named":       {"p", &ClaimBinding{ClaimName: "mine"}, "mine"},
		"a volume derives the claim":              {"p", &ClaimBinding{VolumeName: "pv"}, "agentops-p-context"},
		"a volume with no route is not derivable": {"", &ClaimBinding{VolumeName: "pv"}, "release"},
		"an empty binding falls through":          {"p", &ClaimBinding{}, "release"},
	} {
		if got := ResolveClaim(tc.pipeline, kernel.VolumeContext, tc.b, "release"); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestContinuityPossible(t *testing.T) {
	for name, tc := range map[string]struct {
		storage, claim string
		want           bool
	}{
		"volume without a claim":    {ContextOnVolume, "", false},
		"volume with a claim":       {ContextOnVolume, "c", true},
		"unset without a claim":     {"", "", false},
		"unset with a claim":        {"", "c", true},
		"external needs no claim":   {ContextExternal, "", true},
		"none is never continuable": {ContextNone, "c", false},
	} {
		if got := ContinuityPossible(tc.storage, tc.claim); got != tc.want {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestHostPortDefaultsThePortFromTheScheme(t *testing.T) {
	for in, want := range map[string]string{
		"http://svc:8080/mcp": "svc:8080",
		"https://svc/mcp":     "svc:443",
		"http://svc":          "svc:80",
		"svc/path":            "svc:80",
		"ftp://svc":           "svc:80",
		"":                    "",
	} {
		if got := HostPort(in); got != want {
			t.Errorf("HostPort(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMCPEndpointsAreSortedAndSkipWhatHasNoHost(t *testing.T) {
	got := MCPEndpoints(map[string]string{"b": "http://b:1", "a": "http://a:2", "none": ""})
	if len(got) != 2 || got[0] != "a=a:2" || got[1] != "b=b:1" {
		t.Fatalf("got %v", got)
	}
}

func TestExcludePortList(t *testing.T) {
	if got := ExcludePortList(nil); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := ExcludePortList([]int32{53, 8443}); got != "53,8443" {
		t.Fatalf("got %q", got)
	}
}

func TestRepoCredSecretKey(t *testing.T) {
	for in, want := range map[string]string{RepoAuthSSH: "sshKey", RepoAuthHTTPS: "token", "carrier-pigeon": "", "": ""} {
		if got := RepoCredSecretKey(in); got != want {
			t.Errorf("RepoCredSecretKey(%q) = %q, want %q", in, got, want)
		}
	}
	if got := RepoCredEnvName(3); got != "REPO_CRED_3" {
		t.Fatalf("got %q", got)
	}
}

func TestMCPEnvNameIsEnvSafe(t *testing.T) {
	if got := MCPEnvName("vm-metrics", "Authorization"); got != "MCP_VM_METRICS_AUTHORIZATION" {
		t.Fatalf("got %q", got)
	}
}

func TestDeriveCoordinatorTokenIsPerCoordinatorAndConversation(t *testing.T) {
	a := DeriveCoordinatorToken("k", "co", "c1")
	if a == "" || a == DeriveCoordinatorToken("k", "co", "c2") || a == DeriveCoordinatorToken("k", "other", "c1") ||
		a == DeriveCoordinatorToken("other", "co", "c1") || a != DeriveCoordinatorToken("k", "co", "c1") {
		t.Fatal("the token must be stable and differ per key, coordinator and conversation")
	}
}

func TestMediationVerdicts(t *testing.T) {
	if v := OpaqueMediation(); v.Enforced || v.Reason != ReasonOpaqueConfig {
		t.Fatalf("raw: %+v", v)
	}
	if v := JudgeEndpoints(map[string]string{"a": "https://x"}); v.Enforced || v.Reason != ReasonEndpointNotEnforceable {
		t.Fatalf("https: %+v", v)
	}
	if v := JudgeEndpoints(map[string]string{"a": "http://x"}); !v.Enforced || v.Reason != ReasonAllEndpointsMediated {
		t.Fatalf("http: %+v", v)
	}
}

func TestLayoutProblemOrderAndCauses(t *testing.T) {
	two := []string{"a", "b"}
	for name, tc := range map[string]struct {
		l      Layout
		reason string
	}{
		"consistent":                 {Layout{Repositories: two}, ""},
		"agentFile needs a repo":     {Layout{Repositories: two, HasAgentFile: true}, ReasonAgentFileRepoRequired},
		"agentFile repo unresolved":  {Layout{Repositories: two, HasAgentFile: true, AgentFileRepo: "z"}, ReasonAgentFileRepoUnresolved},
		"agentFile alone is fine":    {Layout{Repositories: []string{"a"}, HasAgentFile: true}, ""},
		"workingDir needs two":       {Layout{Repositories: []string{"a"}, WorkingDir: "a"}, ReasonWorkingDirNeedsRepositories},
		"workingDir unresolved":      {Layout{Repositories: two, WorkingDir: "z"}, ReasonWorkingDirUnresolved},
		"prompt qualifier dangling":  {Layout{Repositories: two, Prompt: "z:p.md"}, ReasonAgentFileRepoUnresolved},
		"reply qualifier dangling":   {Layout{Repositories: two, ReplyPrompt: "z:p.md"}, ReasonAgentFileRepoUnresolved},
		"unqualified prompt is fine": {Layout{Repositories: two, Prompt: "p.md"}, ""},
		"agentFile reported first":   {Layout{Repositories: two, HasAgentFile: true, WorkingDir: "z"}, ReasonAgentFileRepoRequired},
	} {
		reason, _, ok := LayoutProblem(tc.l)
		if ok != (tc.reason != "") || reason != tc.reason {
			t.Errorf("%s: got %q ok=%v, want %q", name, reason, ok, tc.reason)
		}
	}
}
