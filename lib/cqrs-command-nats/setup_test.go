package nats

import (
	"strings"
	"testing"
)

func TestBackendFromEnv(t *testing.T) {
	for _, tc := range []struct{ name, val, want string }{
		{"unset", "", BackendMemory},
		{"blank", "  ", BackendMemory},
		{"explicit memory", BackendMemory, BackendMemory},
		{"nats", BackendNats, BackendNats},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvBackend, tc.val)
			got, err := BackendFromEnv(1)
			if err != nil || got != tc.want {
				t.Fatalf("got (%q, %v), want (%q, nil)", got, err, tc.want)
			}
		})
	}
}

func TestBackendFromEnvRefusesAnUnknownNameAndNamesIt(t *testing.T) {
	t.Setenv(EnvBackend, "nosuch")
	got, err := BackendFromEnv(1)
	if err == nil || !strings.Contains(err.Error(), `"nosuch"`) {
		t.Fatalf("got (%q, %v), want an error naming nosuch", got, err)
	}
}

func TestBackendFromEnvRefusesMemoryAboveOneReplica(t *testing.T) {
	t.Setenv(EnvBackend, BackendMemory)
	_, err := BackendFromEnv(3)
	if err == nil {
		t.Fatal("want an error, got none")
	}
	for _, want := range []string{BackendMemory, "3"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %q", err, want)
		}
	}
}

func TestBackendFromEnvRefusesTheDefaultAboveOneReplica(t *testing.T) {
	t.Setenv(EnvBackend, "")
	if _, err := BackendFromEnv(2); err == nil {
		t.Fatal("want an error, got none")
	}
}

func TestBackendFromEnvAcceptsMemoryAtOneReplica(t *testing.T) {
	t.Setenv(EnvBackend, BackendMemory)
	got, err := BackendFromEnv(1)
	if err != nil || got != BackendMemory {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, BackendMemory)
	}
}

func TestBackendFromEnvAcceptsNatsAboveOneReplica(t *testing.T) {
	t.Setenv(EnvBackend, BackendNats)
	got, err := BackendFromEnv(3)
	if err != nil || got != BackendNats {
		t.Fatalf("got (%q, %v), want (%q, nil)", got, err, BackendNats)
	}
}

func TestOpenFromEnvOpensMemory(t *testing.T) {
	t.Setenv(EnvBackend, BackendMemory)
	setup, err := OpenFromEnv("agent-ops", 1)
	if err != nil || setup.Transport == nil {
		t.Fatalf("got (%v, %v), want a transport and no error", setup.Transport, err)
	}
	if setup.Conn != nil || setup.Readiness() != nil || setup.Sweep() != nil {
		t.Fatal("the memory backend has no connection, readiness or sweep")
	}
}

func TestOpenFromEnvRefusesAnUnknownBackend(t *testing.T) {
	t.Setenv(EnvBackend, "nosuch")
	if _, err := OpenFromEnv("agent-ops", 1); err == nil || !strings.Contains(err.Error(), `"nosuch"`) {
		t.Fatalf("got %v, want an error naming nosuch", err)
	}
}

func TestOpenFromEnvNatsRequiresTheURL(t *testing.T) {
	t.Setenv(EnvBackend, BackendNats)
	t.Setenv(EnvURL, "")
	if _, err := OpenFromEnv("agent-ops", 1); err == nil || !strings.Contains(err.Error(), EnvURL) {
		t.Fatalf("got %v, want an error naming %s", err, EnvURL)
	}
}

func TestOpenFromEnvNeverReadsTheStateStoresNatsVariables(t *testing.T) {
	t.Setenv(EnvBackend, BackendNats)
	t.Setenv("NATS_URL", "nats://127.0.0.1:1")
	t.Setenv(EnvURL, "")
	if _, err := OpenFromEnv("agent-ops", 1); err == nil || !strings.Contains(err.Error(), EnvURL) {
		t.Fatalf("OpenFromEnv = %v, want a failure naming %s, not NATS_URL", err, EnvURL)
	}
}
