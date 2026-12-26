package capability

import (
	"reflect"
	"strings"
	"testing"
)

func existing(names ...string) Exists {
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}
	return func(kind Kind, name string) bool { return set[string(kind)+"/"+name] }
}

func TestMissingNamesEveryDanglingRefInOrder(t *testing.T) {
	refs := Refs{
		Profile: "prof", Runtime: "rt",
		Toolsets: []string{"ts-ok", "ts-gone"}, MCPConfigs: []string{"mc-gone", "mc-ok"},
	}
	got := Missing(refs, existing("agentruntime/rt", "mcptoolset/ts-ok", "mcpconfig/mc-ok"))
	want := []string{"agentprofile/prof", "mcptoolset/ts-gone", "mcpconfig/mc-gone"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Missing = %v, want %v", got, want)
	}
}

func TestMissingIgnoresARefTheCapabilityNeverWrote(t *testing.T) {
	// An unnamed runtime resolves to the default through the precedence
	// chain; probing for it would validate a name nobody wrote.
	asked := false
	got := Missing(Refs{}, func(Kind, string) bool { asked = true; return false })
	if len(got) != 0 || asked {
		t.Fatalf("no refs named: missing = %v, asked = %v", got, asked)
	}
}

func TestJudgeIsReadyOnlyWhenNothingIsMissing(t *testing.T) {
	if v := Judge(nil); !v.Ready || v.Reason != ReasonWiringValid || v.Message != "" {
		t.Fatalf("no misses: %+v", v)
	}
	v := Judge([]string{"agentprofile/a", "channel/b"})
	if v.Ready || v.Reason != ReasonMissingReferences ||
		v.Message != "unresolved references: agentprofile/a, channel/b" {
		t.Fatalf("misses: %+v", v)
	}
	if !strings.HasPrefix(v.Message, "unresolved references: ") {
		t.Fatal("the message prefix is the wire form the console shows")
	}
}

func TestRuntimeNameFollowsThePrecedenceChain(t *testing.T) {
	for _, tc := range []struct{ name, fromCapability, fromProfile, want string }{
		{"capability wins", "cap-rt", "profile-rt", "cap-rt"},
		{"deprecated profile ref next", "", "profile-rt", "profile-rt"},
		{"default last", "", "", DefaultRuntime},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RuntimeName(tc.fromCapability, tc.fromProfile); got != tc.want {
				t.Fatalf("RuntimeName = %q, want %q", got, tc.want)
			}
		})
	}
}
