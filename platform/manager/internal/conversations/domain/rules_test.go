package domain

import "testing"

func TestOnlyAChatOrATaskIsAOneShotRequest(t *testing.T) {
	for kind, want := range map[string]bool{KindChat: true, KindTask: true, KindJob: false, KindAlert: false, "": false} {
		if got := OneShot(kind); got != want {
			t.Errorf("OneShot(%q) = %v, want %v", kind, got, want)
		}
	}
}

func TestANameKindFollowsTheSignalKindAndDefaultsToAlert(t *testing.T) {
	for kind, want := range map[string]string{KindChat: "chat", KindTask: "task", KindJob: "job", KindAlert: "alert", "other": "alert"} {
		if got := NameKind(kind); got != want {
			t.Errorf("NameKind(%q) = %q, want %q", kind, got, want)
		}
	}
}

func TestTheMCPConfigMapIsNamedForItsConversation(t *testing.T) {
	if got := MCPConfigMapName("fox-1"); got != "agentops-mcp-conv-fox-1" {
		t.Fatalf("got %q", got)
	}
}

func TestBoundedCutsOnlyWhatExceedsTheLimit(t *testing.T) {
	if got := Bounded("abcdef", 3); got != "abc" {
		t.Fatalf("got %q", got)
	}
	if got := Bounded("ab", 3); got != "ab" {
		t.Fatalf("got %q", got)
	}
}
