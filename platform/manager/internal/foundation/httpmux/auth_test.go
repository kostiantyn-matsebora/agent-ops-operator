package httpmux

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	agentopsv1alpha1 "github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/api/v1alpha1"
)

const master = "master-token"

func channelToken(m, name string) string { return "ch:" + m + ":" + name }
func signalToken(m, name string) string  { return "sig:" + m + ":" + name }

// newAuth builds an Auth over a fake cluster holding one channel adapter
// "tg" (no state access), one with it "console", and one signal adapter "cron".
func newAuth(t *testing.T, s Settings) Auth {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := agentopsv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	meta := func(n string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: n, Namespace: "ctl"} }
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&agentopsv1alpha1.ChannelAdapter{ObjectMeta: meta("tg")},
		&agentopsv1alpha1.ChannelAdapter{ObjectMeta: meta("console"), Spec: agentopsv1alpha1.ChannelAdapterSpec{StateAccess: true}},
		&agentopsv1alpha1.SignalAdapter{ObjectMeta: meta("cron")},
	).Build()
	s.Client, s.Control = c, "ctl"
	return Auth{Settings: func() Settings { return s }, ChannelToken: channelToken, SignalToken: signalToken}
}

// call runs the wrapped handler and reports the status and the scope it saw.
func call(wrap func(http.HandlerFunc) http.HandlerFunc, token string) (status int, scope string, reached bool) {
	h := wrap(func(w http.ResponseWriter, r *http.Request) {
		reached, scope = true, ScopeFrom(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	req := newReq(http.MethodGet, "/x", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec.Code, scope, reached
}

func TestAdapterAuth(t *testing.T) {
	a := newAuth(t, Settings{AdapterToken: master})
	cases := []struct {
		name, token string
		status      int
		scope       string
	}{
		{"master has full scope", master, 200, ""},
		{"a derived channel token is scoped to its adapter", channelToken(master, "tg"), 200, "tg"},
		{"a signal adapter's token opens no channel surface", signalToken(master, "cron"), 401, ""},
		{"an unknown token", "nope", 401, ""},
		{"no token", "", 401, ""},
	}
	for _, c := range cases {
		status, scope, reached := call(a.Adapter, c.token)
		if status != c.status || scope != c.scope || reached != (c.status == 200) {
			t.Errorf("%s: status %d scope %q reached %v", c.name, status, scope, reached)
		}
	}
}

func TestEveryWrapperRefusesAnUnconfiguredCredential(t *testing.T) {
	a := newAuth(t, Settings{})
	for name, wrap := range map[string]func(http.HandlerFunc) http.HandlerFunc{
		"adapter": a.Adapter, "signal": a.Signal, "state": a.State, "any": a.AnyAdapter, "command": a.Command,
	} {
		if status, _, reached := call(wrap, ""); status != 503 || reached {
			t.Errorf("%s: status %d reached %v, want 503 and not reached", name, status, reached)
		}
	}
}

func TestSignalAuth(t *testing.T) {
	a := newAuth(t, Settings{AdapterToken: master})
	if status, scope, _ := call(a.Signal, signalToken(master, "cron")); status != 200 || scope != "cron" {
		t.Errorf("derived signal token: %d %q", status, scope)
	}
	if status, scope, _ := call(a.Signal, master); status != 200 || scope != "" {
		t.Errorf("master: %d %q", status, scope)
	}
	if status, _, _ := call(a.Signal, channelToken(master, "tg")); status != 401 {
		t.Errorf("a channel token opens no signal surface: %d", status)
	}
}

func TestCommandAuthUsesItsOwnCredentialAlone(t *testing.T) {
	a := newAuth(t, Settings{AdapterToken: master, CommandToken: "cmd", StateReadToken: "st"})
	if status, _, _ := call(a.Command, "cmd"); status != 200 {
		t.Errorf("command token: %d", status)
	}
	for _, other := range []string{master, "st", channelToken(master, "tg")} {
		if status, _, _ := call(a.Command, other); status != 401 {
			t.Errorf("%q reaches /command: %d", other, status)
		}
	}
}

func TestStateAuth(t *testing.T) {
	a := newAuth(t, Settings{AdapterToken: master, StateReadToken: "st"})
	cases := []struct {
		name, token string
		status      int
		scope       string
	}{
		{"master", master, 200, ""},
		{"the state-read token", "st", 200, ""},
		{"a granted adapter", channelToken(master, "console"), 200, "console"},
		{"a derived token whose CR grants no stateAccess", channelToken(master, "tg"), 403, ""},
		{"a signal adapter without the grant", signalToken(master, "cron"), 403, ""},
		{"nothing recognisable", "nope", 401, ""},
	}
	for _, c := range cases {
		status, scope, _ := call(a.State, c.token)
		if status != c.status || scope != c.scope {
			t.Errorf("%s: status %d scope %q", c.name, status, scope)
		}
	}
}

func TestAnyAdapterAuthAcceptsEitherKind(t *testing.T) {
	a := newAuth(t, Settings{AdapterToken: master})
	for token, scope := range map[string]string{
		master:                      "",
		channelToken(master, "tg"):  "tg",
		signalToken(master, "cron"): "cron",
	} {
		if status, got, _ := call(a.AnyAdapter, token); status != 200 || got != scope {
			t.Errorf("%q: %d scope %q, want 200 scope %q", token, status, got, scope)
		}
	}
	if status, _, _ := call(a.AnyAdapter, "nope"); status != 401 {
		t.Errorf("unknown token: %d", status)
	}
}

func TestSettingsAreReadPerRequest(t *testing.T) {
	s := Settings{CommandToken: ""}
	a := newAuth(t, s)
	live := Settings{}
	a.Settings = func() Settings { return live }
	if status, _, _ := call(a.Command, "later"); status != 503 {
		t.Fatalf("before the credential is set: %d", status)
	}
	live.CommandToken = "later"
	if status, _, _ := call(a.Command, "later"); status != 200 {
		t.Fatalf("a credential set after the wrapper was built must be the one checked: %d", status)
	}
}

func TestScopeRoundTrip(t *testing.T) {
	if got := ScopeFrom(context.Background()); got != "" {
		t.Fatalf("no scope = %q", got)
	}
	if got := ScopeFrom(WithScope(context.Background(), "tg")); got != "tg" {
		t.Fatalf("scope = %q", got)
	}
}
