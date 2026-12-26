package expectedrefs

import (
	"reflect"
	"testing"
)

func TestCollectNamesEveryReferenceKindSortedAndDeduplicated(t *testing.T) {
	secrets, configMaps := Collect(Sources{
		RepoAuthSecret: "repo-key",
		Env: [][]EnvRef{
			{{Secret: "profile-secret"}, {ConfigMap: "profile-configmap"}, {}},
			{{Secret: "model-credential"}, {Secret: "profile-secret"}},
			{{Secret: "mcp-secret"}},
		},
		RawConfigMap: "raw-mcp-configmap",
	})
	if want := []string{"mcp-secret", "model-credential", "profile-secret", "repo-key"}; !reflect.DeepEqual(secrets, want) {
		t.Fatalf("secrets = %v, want %v", secrets, want)
	}
	if want := []string{"profile-configmap", "raw-mcp-configmap"}; !reflect.DeepEqual(configMaps, want) {
		t.Fatalf("configMaps = %v, want %v", configMaps, want)
	}
}

func TestCollectNamesARawSecretAsASecret(t *testing.T) {
	secrets, configMaps := Collect(Sources{RawSecret: "raw-mcp-secret"})
	if len(configMaps) != 0 || !reflect.DeepEqual(secrets, []string{"raw-mcp-secret"}) {
		t.Fatalf("secrets = %v, configMaps = %v", secrets, configMaps)
	}
}

func TestCollectNamesNothingForABareConversation(t *testing.T) {
	secrets, configMaps := Collect(Sources{})
	if len(secrets) != 0 || len(configMaps) != 0 {
		t.Fatalf("secrets = %v, configMaps = %v", secrets, configMaps)
	}
}

func TestMessageNamesTheNamespaceAndBothHalves(t *testing.T) {
	got, ok := Message("convs", []string{"a", "b"}, []string{"c"})
	want := `expected in the conversations namespace "convs" (not read, not verified): secrets: a, b; configmaps: c`
	if !ok || got != want {
		t.Fatalf("Message = %q, %v", got, ok)
	}
	if _, ok := Message("convs", nil, nil); ok {
		t.Fatal("nothing to name sets no condition")
	}
}
