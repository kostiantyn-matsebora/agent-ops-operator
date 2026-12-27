package selfexclude

import "testing"

func TestOwnedName(t *testing.T) {
	cases := []struct {
		name, want string
		ok         bool
	}{
		{"agentops-conv-quiet-fox-1", "agentops-conv-", true},
		{"agentops-mcp-conv-x", "agentops-mcp-conv-", true},
		{"agentops-adapter-slack-abc", "agentops-adapter-", true},
		{"agentops-console-backend-abc", "agentops-console-", true},
		{"agentops-console-frontend-abc", "agentops-console-", true},
		{"agentops-signal-cron-abc", "agentops-signal-", true},
		{"agentops-housekeeping-123", "agentops-housekeeping-", true},
		{"agentops-context-probe-1", "agentops-context-probe-", true},
		{"agentops-manager-abc", "", false},
		{"api-7d9", "", false},
		{"", "", false},
		{"x-agentops-conv-1", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := OwnedName(c.name)
			if got != c.want || ok != c.ok {
				t.Fatalf("OwnedName(%q) = (%q,%v), want (%q,%v)", c.name, got, ok, c.want, c.ok)
			}
		})
	}
}

func TestNamePrefixCustom(t *testing.T) {
	if p, ok := NamePrefix("foo-1", []string{"bar-", "foo-"}); !ok || p != "foo-" {
		t.Fatalf("NamePrefix = (%q,%v)", p, ok)
	}
	if _, ok := NamePrefix("foo-1", nil); ok {
		t.Fatal("nil prefixes matched")
	}
}

func TestMarker(t *testing.T) {
	markers := []string{"agentops", "agent-ops", "agent_ops"}
	cases := []struct {
		name  string
		texts []string
		want  string
		ok    bool
	}{
		{"in first", []string{"custom_components.agentops", "x"}, "agentops", true},
		{"case-insensitive", []string{"Agent-Ops did it"}, "agent-ops", true},
		{"underscore", []string{"a", "my agent_ops script"}, "agent_ops", true},
		{"none", []string{"zwave_js", "failed"}, "", false},
		{"no texts", nil, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := Marker(markers, c.texts...)
			if got != c.want || ok != c.ok {
				t.Fatalf("Marker = (%q,%v), want (%q,%v)", got, ok, c.want, c.ok)
			}
		})
	}
}

func TestOwnedLabels(t *testing.T) {
	cases := []struct {
		name   string
		labels map[string]string
		want   bool
	}{
		{"nil", nil, false},
		{"owned app", map[string]string{AppLabelKey: "agentops-runtime"}, true},
		{"foreign app", map[string]string{AppLabelKey: "nginx"}, false},
		{"own key prefix", map[string]string{"agentops.dev/conversation": "x"}, true},
		{"similar key", map[string]string{"agentops.devx/y": "x"}, false},
		{"unrelated", map[string]string{"tier": "web"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := OwnedLabels(c.labels); got != c.want {
				t.Fatalf("OwnedLabels = %v, want %v", got, c.want)
			}
		})
	}
}

func TestInConversationsNamespace(t *testing.T) {
	cases := []struct {
		name                   string
		ns, conversations, own string
		want                   bool
	}{
		{"split, in conversations", "convs", "convs", "control", true},
		{"split, elsewhere", "other", "convs", "control", false},
		{"single namespace", "control", "control", "control", false},
		{"unset", "convs", "", "control", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := InConversationsNamespace(c.ns, c.conversations, c.own); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestInOwnNamespace(t *testing.T) {
	cases := []struct {
		ns, own string
		want    bool
	}{
		{"control", "control", true},
		{"other", "control", false},
		{"", "", false},
		{"x", "", false},
	}
	for _, c := range cases {
		if got := InOwnNamespace(c.ns, c.own); got != c.want {
			t.Fatalf("InOwnNamespace(%q,%q) = %v, want %v", c.ns, c.own, got, c.want)
		}
	}
}
