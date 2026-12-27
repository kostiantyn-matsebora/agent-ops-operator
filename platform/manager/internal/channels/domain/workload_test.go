package domain

import "testing"

func TestAdapterWorkloadName(t *testing.T) {
	cases := []struct {
		name    string
		adapter string
		labels  map[string]string
		want    string
	}{
		{"an adopter's adapter", "slack", nil, "agentops-adapter-slack"},
		{"an adopter's adapter with other labels", "slack", map[string]string{"team": "ops"}, "agentops-adapter-slack"},
		{"the console, whatever its CR is called", "console", map[string]string{"app.kubernetes.io/name": "agentops-console"}, "agentops-console-backend"},
		{"a renamed console", "my-console", map[string]string{"app.kubernetes.io/name": "agentops-console"}, "agentops-console-backend"},
		{"another product component label", "console", map[string]string{"app.kubernetes.io/name": "agentops-adapter"}, "agentops-adapter-console"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := AdapterWorkloadName(c.adapter, c.labels); got != c.want {
				t.Fatalf("AdapterWorkloadName(%q, %v) = %q, want %q", c.adapter, c.labels, got, c.want)
			}
		})
	}
}
